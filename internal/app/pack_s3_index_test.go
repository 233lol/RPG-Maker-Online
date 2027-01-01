package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestS3PackIndexPrefixCoversDictionary(t *testing.T) {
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
	write("package.json", []byte(`{"name":"s3-index-prefix","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	for i := 0; i < 24; i++ {
		body := fmt.Sprintf(`{"id":%d,"name":"Map %d","events":[%s]}`+"\n", i, i,
			strings.Repeat(fmt.Sprintf(`{"code":101,"indent":0,"parameters":["Text %d %d"]},`, i, i%7), 120))
		write(fmt.Sprintf("www/data/Map%03d.json", i), []byte(body))
	}
	noise := make([]byte, 128<<10)
	for i := range noise {
		noise[i] = byte((i*131 + i/7*17) & 0xff)
	}
	write("www/img/noise.png", noise)
	samples := make([][]byte, 0, 128)
	rng := rand.New(rand.NewSource(7))
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	for i := 0; i < 128; i++ {
		var b strings.Builder
		fmt.Fprintf(&b, `{"id":%d,"name":"Map %d","note":"`, i, i)
		for j := 0; j < 1200; j++ {
			b.WriteByte(alphabet[rng.Intn(len(alphabet))])
		}
		b.WriteString(`","events":[{"code":101,"indent":0,"parameters":["Text event"]}]}`)
		samples = append(samples, []byte(b.String()))
	}
	var history bytes.Buffer
	for _, sample := range samples {
		if history.Len()+len(sample) > 64<<10 {
			break
		}
		history.Write(sample)
	}
	dict, err := zstd.BuildDict(zstd.BuildDictOptions{ID: 1, Contents: samples, History: history.Bytes(), Level: zstd.SpeedDefault})
	if err != nil || len(dict) == 0 {
		t.Fatalf("BuildDict: len=%d err=%v", len(dict), err)
	}
	out := filepath.Join(t.TempDir(), "dict-prefix.rmopk")
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto", Dict: dict}, Force: true,
	}); err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	header, err := parsePackHeader(raw[:packHeaderSize])
	if err != nil {
		t.Fatal(err)
	}
	if header.DictSize == 0 {
		t.Fatal("test pack did not get a dictionary")
	}
	fake, srv := newFakeS3(t, "bucket")
	const key = "game.rmopk"
	fake.put(key, raw)
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "bucket",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 8, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	gfs := newPackGameFS(newS3PackSource(svc, "bucket", key), newPackRuntimeCache(cfg), "", cfg.S3CacheEntryLimit())
	ctx := context.Background()
	if _, err := gfs.Stat(ctx, "package.json"); err != nil {
		t.Fatal(err)
	}
	if heads := fake.keyMethodCount(key, http.MethodHead); heads != 0 {
		t.Fatalf("index load issued %d HEAD requests, want 0", heads)
	}
	// One prefix GET covers header + dictionary; one combined index GET follows
	// because the index sits past the prefix in this pack.
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 2 {
		t.Fatalf("initial load GET requests = %d, want 2 (prefix + combined index)", gets)
	}
	want, err := os.ReadFile(filepath.Join(dir, "www/data/Map000.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := gfs.ReadFile(ctx, "www/data/Map000.json", 1<<20)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadFile Map000 len=%d err=%v", len(got), err)
	}
}

func TestS3PackIndexSingleRangeFetch(t *testing.T) {
	pack := filepath.Join(t.TempDir(), "many.rmopk")
	w, err := newPackWriter(pack, packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	const count = 20000
	content := []byte("{}")
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("www/data/entries/item-%05d-with-a-reasonably-long-entry-name-for-index-chunking.json", i)
		if err := w.Add(name, time.Unix(1700000000, 0), int64(len(content)), bytes.NewReader(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pack)
	if err != nil {
		t.Fatal(err)
	}
	header, err := parsePackHeader(raw[:packHeaderSize])
	if err != nil {
		t.Fatal(err)
	}
	if header.IndexSize <= packIndexChunkSize {
		t.Fatalf("test pack stored index = %d bytes, want > chunk size %d", header.IndexSize, packIndexChunkSize)
	}
	fake, srv := newFakeS3(t, "bucket")
	const key = "many.rmopk"
	fake.put(key, raw)
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "bucket",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 8, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := loadPackIndex(context.Background(), newS3PackSource(svc, "bucket", key), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != count {
		t.Fatalf("entries = %d, want %d", len(idx.Entries), count)
	}
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 2 {
		t.Fatalf("S3 index load GETs = %d, want 2 (prefix + single combined index range)", gets)
	}
}

func TestS3PackCompressedEntryParallelPrefetch(t *testing.T) {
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
	write("package.json", []byte(`{"name":"parallel-pack","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	// 8 MiB incompressible + 8 MiB compressible pattern: keeps the stored zstd
	// index entry well above the 4 MiB prefetch chunk threshold.
	big := make([]byte, 16<<20)
	for i := 0; i < 8<<20; i++ {
		big[i] = byte(i % 251)
	}
	rng := rand.New(rand.NewSource(42))
	if _, err := rng.Read(big[8<<20:]); err != nil {
		t.Fatal(err)
	}
	write("www/data/big.txt", big)
	out := filepath.Join(t.TempDir(), "parallel.rmopk")
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "all"}, Force: true,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	fake, srv := newFakeS3(t, "bucket")
	const key = "parallel.rmopk"
	fake.put(key, raw)
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "bucket",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 8, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cache := newPackRuntimeCache(cfg)
	src := newS3PackSource(svc, "bucket", key)
	idx, err := loadPackIndex(context.Background(), src, cache)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("www/data/big.txt")
	if !ok || e.Method != packMethodZstd || e.CompSize <= packChunkPrefetchChunkSize {
		t.Fatalf("big entry method=%d comp=%d, want large zstd entry", e.Method, e.CompSize)
	}
	before := fake.keyMethodCount(key, http.MethodGet)
	gfs := newPackGameFS(src, cache, "", cfg.S3CacheEntryLimit())
	got, err := gfs.ReadFile(context.Background(), "www/data/big.txt", int64(len(big)))
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("parallel pack read len=%d err=%v", len(got), err)
	}
	delta := fake.keyMethodCount(key, http.MethodGet) - before
	want := int((e.CompSize + packChunkPrefetchChunkSize - 1) / packChunkPrefetchChunkSize)
	if delta != want {
		t.Fatalf("compressed entry GETs=%d, want %d parallel prefetch chunks", delta, want)
	}
}

func TestS3PackCacheVersionFollowsETag(t *testing.T) {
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
	write("package.json", []byte(`{"name":"etag","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	write("www/version.txt", []byte("first"))
	outDir := t.TempDir()
	pack1 := filepath.Join(outDir, "v1.rmopk")
	if _, err := PackToFile(context.Background(), dir, pack1, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		t.Fatal(err)
	}
	write("www/version.txt", []byte("second-version"))
	pack2 := filepath.Join(outDir, "v2.rmopk")
	if _, err := PackToFile(context.Background(), dir, pack2, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		t.Fatal(err)
	}
	raw1, _ := os.ReadFile(pack1)
	raw2, _ := os.ReadFile(pack2)
	fake, srv := newFakeS3(t, "bucket")
	const key = "same.rmopk"
	fake.put(key, raw1)
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "bucket",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 4, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cache := newPackRuntimeCache(cfg)
	gfs := newPackGameFS(newS3PackSource(svc, "bucket", key), cache, "", cfg.S3CacheEntryLimit())
	ctx := context.Background()
	got, err := gfs.ReadFile(ctx, "www/version.txt", 1<<20)
	if err != nil || string(got) != "first" {
		t.Fatalf("v1 read = %q err=%v", got, err)
	}
	fake.put(key, raw2)
	// Simulate the version cache TTL expiring while the decoded file cache is
	// still populated under the old version.
	cache.sourceVersions.Clear()
	gfs2 := newPackGameFS(newS3PackSource(svc, "bucket", key), cache, "", cfg.S3CacheEntryLimit())
	got, err = gfs2.ReadFile(ctx, "www/version.txt", 1<<20)
	if err != nil || string(got) != "second-version" {
		t.Fatalf("v2 read = %q err=%v (stale cache returned?)", got, err)
	}
}

func TestS3PackReadVersionMismatchRejected(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"name":"s3-version","version":"1.0.0"}`)
	write("www/index.html", `<html><body><script src="js/rpg_core.js"></script></body></html>`)
	write("www/js/rpg_core.js", "window.RPGMAKER_NAME='MV';")
	write("www/data/Map.json", strings.Repeat(`{"d":"v1"}`, 200))
	outDir := t.TempDir()
	p1 := filepath.Join(outDir, "v1.rmopk")
	if _, err := PackToFile(context.Background(), dir, p1, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		t.Fatal(err)
	}
	write("www/data/Map.json", strings.Repeat(`{"d":"v2"}`, 200))
	p2 := filepath.Join(outDir, "v2.rmopk")
	if _, err := PackToFile(context.Background(), dir, p2, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		t.Fatal(err)
	}
	raw1, _ := os.ReadFile(p1)
	raw2, _ := os.ReadFile(p2)
	fake, srv := newFakeS3(t, "bucket")
	const key = "replace.rmopk"
	fake.put(key, raw1)
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "bucket",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 4, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cache := newPackRuntimeCache(cfg)
	gfs := newPackGameFS(newS3PackSource(svc, "bucket", key), cache, "", cfg.S3CacheEntryLimit())
	ctx := context.Background()
	// Warm the index version without caching the file data.
	if _, err := gfs.Stat(ctx, "www/data/Map.json"); err != nil {
		t.Fatal(err)
	}
	fake.put(key, raw2)
	got, err := gfs.ReadFile(ctx, "www/data/Map.json", 1<<20)
	if err != nil || !bytes.Equal(got, []byte(strings.Repeat(`{"d":"v2"}`, 200))) {
		t.Fatalf("read after S3 replacement = %d bytes err=%v", len(got), err)
	}
	// Direct versioned open with a stale version still reports a conflict.
	cache.sourceVersions.Clear()
	idx, err := loadPackIndex(ctx, newS3PackSource(svc, "bucket", key), cache)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("www/data/Map.json")
	if !ok {
		t.Fatal("entry missing")
	}
	if rc, err := newS3PackSource(svc, "bucket", key).OpenRangeVersion(ctx, e.Offset, 10, "s3pack|bucket|"+key+"|stale"); !errors.Is(err, errPackChanged) {
		if rc != nil {
			rc.Close()
		}
		t.Fatalf("stale version open error = %v, want errPackChanged", err)
	}
}
