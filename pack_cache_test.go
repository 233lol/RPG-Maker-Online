package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type localCacheCountingSource struct {
	*localPackSource
	mu      sync.Mutex
	lengths []int64
}

func (c *localCacheCountingSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	c.mu.Lock()
	c.lengths = append(c.lengths, length)
	c.mu.Unlock()
	return c.localPackSource.OpenRange(ctx, off, length)
}

func (c *localCacheCountingSource) takeLengths() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]int64(nil), c.lengths...)
	c.lengths = nil
	return out
}

func TestLocalPackDecodedFileCache(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", []byte(`{"name":"local-cache","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	for i := 0; i < 6; i++ {
		rel := filepath.ToSlash(filepath.Join("www", "data", "Map00"+string(rune('0'+i))+".json"))
		body := bytes.Repeat([]byte(`{"id":1,"name":"Map","events":[{"note":"same repeated data"}]}`+"\n"), 120)
		write(rel, body)
	}
	out := filepath.Join(t.TempDir(), "local-cache.rmopk")
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "all"}, Force: true, DisableDictionary: true,
	}); err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	cfg := Config{S3CacheMB: 4, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5}
	cache := newPackRuntimeCache(cfg)
	src := &localCacheCountingSource{localPackSource: newLocalPackSource(out)}
	gfs := newPackGameFS(src, cache, "", cfg.s3CacheEntryLimit())
	ctx := context.Background()
	idx, err := loadPackIndex(ctx, src, cache)
	if err != nil {
		t.Fatal(err)
	}
	rel := "www/data/Map000.json"
	e, ok := idx.Lookup(rel)
	if !ok {
		t.Fatal("missing entry")
	}
	want, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	_ = src.takeLengths()
	got, err := gfs.ReadFile(ctx, rel, cfg.s3CacheEntryLimit())
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("first ReadFile: len=%d err=%v", len(got), err)
	}
	first := src.takeLengths()
	if len(first) != 1 || first[0] != e.CompSize {
		t.Fatalf("first local read ranges = %v, want single exact compressed range %d", first, e.CompSize)
	}
	// Second read is served from the decoded cache without reopening the pack.
	got, err = gfs.ReadFile(ctx, rel, cfg.s3CacheEntryLimit())
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("cached ReadFile: len=%d err=%v", len(got), err)
	}
	if lengths := src.takeLengths(); len(lengths) != 0 {
		t.Fatalf("cached read hit source again: ranges=%v", lengths)
	}
	// Cache keys are normalized: an equivalent path reuses the same entry.
	got, err = gfs.ReadFile(ctx, "./"+rel, cfg.s3CacheEntryLimit())
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("normalized ReadFile: len=%d err=%v", len(got), err)
	}
	if lengths := src.takeLengths(); len(lengths) != 0 {
		t.Fatalf("normalized path missed cache: ranges=%v", lengths)
	}
}

func TestLocalPackCacheHonorsLimit(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", []byte(`{"name":"limit","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	write("www/data/big.json", bytes.Repeat([]byte("0123456789abcdef"), 128<<10))
	out := filepath.Join(t.TempDir(), "limit.rmopk")
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		t.Fatal(err)
	}
	cfg := Config{S3CacheMB: 4, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5}
	cache := newPackRuntimeCache(cfg)
	src := &localCacheCountingSource{localPackSource: newLocalPackSource(out)}
	gfs := newPackGameFS(src, cache, "", 1<<10)
	ctx := context.Background()
	if _, err := gfs.ReadFile(ctx, "www/data/big.json", cfg.s3CacheEntryLimit()); err != nil {
		t.Fatal(err)
	}
	_ = src.takeLengths()
	if _, err := gfs.ReadFile(ctx, "www/data/big.json", cfg.s3CacheEntryLimit()); err != nil {
		t.Fatal(err)
	}
	if lengths := src.takeLengths(); len(lengths) == 0 {
		t.Fatal("file larger than per-entry cache limit should be re-read from source")
	}
}

func TestPackIndexCacheCostIncludesEntryOverhead(t *testing.T) {
	idx := &packIndex{
		Entries:  []packEntry{{Name: "www/data/Map001.json"}},
		RawBytes: 100,
		Dict:     []byte("dict"),
	}
	cost := packIndexCacheCost(idx)
	if cost < int64(64+len("www/data/Map001.json")+len("dict")) {
		t.Fatalf("index cache cost = %d, expected entry struct overhead included", cost)
	}
	if packIndexCacheCost(nil) != 0 {
		t.Fatal("nil index cost should be 0")
	}
}

func TestLocalPackVersionMismatchRejected(t *testing.T) {
	out := filepath.Join(t.TempDir(), "replace.rmopk")
	w, err := newPackWriter(out, packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add("a.txt", time.Unix(1700000000, 0), 5, bytes.NewReader([]byte("first"))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	src := newLocalPackSource(out)
	ver, err := src.CacheVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Replace the pack with a different size/content after the version was read.
	w2, err := newPackWriter(out, packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w2.Add("a.txt", time.Unix(1700000000, 0), 6, bytes.NewReader([]byte("second"))); err != nil {
		t.Fatal(err)
	}
	if err := w2.Add("b.txt", time.Unix(1700000000, 0), 1, bytes.NewReader([]byte("x"))); err != nil {
		t.Fatal(err)
	}
	if err := w2.Close(); err != nil {
		t.Fatal(err)
	}
	if rc, err := src.OpenRangeVersion(context.Background(), 0, 8, ver); !errors.Is(err, errPackCorrupt) {
		if rc != nil {
			rc.Close()
		}
		t.Fatalf("stale version open error = %v, want errPackCorrupt", err)
	}
	newVer, err := src.CacheVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rc, err := src.OpenRangeVersion(context.Background(), 0, 8, newVer)
	if err != nil {
		t.Fatalf("current version open: %v", err)
	}
	rc.Close()
}
