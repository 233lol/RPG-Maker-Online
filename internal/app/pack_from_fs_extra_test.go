package app

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rpgmaker-online/internal/diskfree"
)

type scriptedGameFS struct {
	identity string
	entries  map[string][]gameDirEntry
	files    map[string]string
	listErr  error
	statErr  error
	openErr  error
	readErr  error
	openSize int64 // when >0, Open reports this size instead of actual data
}

func (f *scriptedGameFS) Identity() string { return f.identity }
func (f *scriptedGameFS) Stat(_ context.Context, rel string) (gameFileInfo, error) {
	if f.statErr != nil {
		return gameFileInfo{}, f.statErr
	}
	data, ok := f.files[rel]
	if !ok {
		return gameFileInfo{}, errGameFileNotFound
	}
	return gameFileInfo{Size: int64(len(data)), ModTime: time.Unix(1700000000, 0)}, nil
}
func (f *scriptedGameFS) Open(_ context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	if f.openErr != nil {
		return nil, gameFileInfo{}, f.openErr
	}
	if f.readErr != nil {
		return &fakeReadCloser{Reader: strings.NewReader(""), readErr: f.readErr}, gameFileInfo{Size: 1}, nil
	}
	data, ok := f.files[rel]
	if !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	info := gameFileInfo{Size: int64(len(data)), ModTime: time.Unix(1700000000, 0)}
	if f.openSize > 0 {
		info.Size = f.openSize
	}
	if offset > int64(len(data)) {
		offset = int64(len(data))
	}
	data = data[offset:]
	if length >= 0 && length < int64(len(data)) {
		data = data[:length]
	}
	return io.NopCloser(strings.NewReader(data)), info, nil
}
func (f *scriptedGameFS) ReadFile(_ context.Context, rel string, limit int64) ([]byte, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	data, ok := f.files[rel]
	if !ok {
		return nil, errGameFileNotFound
	}
	if limit > 0 && int64(len(data)) > limit {
		data = data[:limit]
	}
	return []byte(data), nil
}
func (f *scriptedGameFS) List(_ context.Context, rel string) ([]gameDirEntry, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	entries, ok := f.entries[rel]
	if !ok {
		return nil, errGameFileNotFound
	}
	return entries, nil
}

func TestPackGameFSToFileBranches(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if _, err := PackGameFSToFile(ctx, &scriptedGameFS{}, filepath.Join(dir, "x.rmopk"), packBuildOptions{Write: packWriteOptions{Compress: "bogus"}}); err == nil {
		t.Fatal("invalid compression accepted")
	}
	if _, err := PackGameFSToFile(ctx, &scriptedGameFS{}, "  ", packBuildOptions{Write: packWriteOptions{Compress: "none"}}); err == nil {
		t.Fatal("blank output path accepted")
	}
	existing := filepath.Join(dir, "exists.rmopk")
	if err := os.WriteFile(existing, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PackGameFSToFile(ctx, &scriptedGameFS{}, existing, packBuildOptions{Write: packWriteOptions{Compress: "none"}}); err == nil {
		t.Fatal("existing output accepted without Force")
	}

	srcDir := writePackFixtureDir(t)
	gfs := newLocalGameFS(srcDir, "")
	out := filepath.Join(dir, "from-fs.rmopk")
	res, err := PackGameFSToFile(ctx, gfs, out, packBuildOptions{
		Write: packWriteOptions{Compress: "none"}, PrefetchWorkers: 2, PrefetchMaxFile: 1,
	})
	if err != nil {
		t.Fatalf("PackGameFSToFile: %v", err)
	}
	if res.InputFormat != "gamefs" || res.Files == 0 || res.Engine != "mv" || res.WebPrefix != "www" {
		t.Fatalf("PackGameFSToFile result = %+v", res)
	}
	if _, err := VerifyPackFile(ctx, out, false, nil); err != nil {
		t.Fatalf("packed gamefs failed verification: %v", err)
	}
	// Force allows overwriting.
	if _, err := PackGameFSToFile(ctx, gfs, out, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		t.Fatalf("PackGameFSToFile force: %v", err)
	}

	empty := &scriptedGameFS{identity: "empty", entries: map[string][]gameDirEntry{"": {}}, files: map[string]string{}}
	if _, err := PackGameFSToFile(ctx, empty, filepath.Join(dir, "empty.rmopk"), packBuildOptions{Write: packWriteOptions{Compress: "none"}}); !errors.Is(err, errPackNoGame) {
		t.Fatalf("empty gamefs error = %v", err)
	}
	listFail := &scriptedGameFS{identity: "fail", listErr: errors.New("list boom")}
	if _, err := PackGameFSToFile(ctx, listFail, filepath.Join(dir, "fail.rmopk"), packBuildOptions{Write: packWriteOptions{Compress: "none"}}); err == nil || !strings.Contains(err.Error(), "list boom") {
		t.Fatalf("collect error = %v", err)
	}
}

func TestCollectAndPrefetchPackFSBranches(t *testing.T) {
	ctx := context.Background()
	gfs := &scriptedGameFS{
		identity: "fake",
		entries: map[string][]gameDirEntry{
			"":       {{Name: ".git", IsDir: true}, {Name: "www", IsDir: true}, {Name: "save", IsDir: true}, {Name: "package.json"}, {Name: "thumbs.db"}, {Name: ".hidden"}},
			"www":    {{Name: "js", IsDir: true}, {Name: "index.html"}, {Name: "desktop.ini"}},
			"www/js": {{Name: "rpg_core.js"}},
			"save":   {{Name: "file1.rpgsave"}},
		},
		files: map[string]string{"package.json": "{}", "www/index.html": "<html></html>", "www/js/rpg_core.js": "// core"},
	}
	files, err := collectPackFSFiles(ctx, gfs)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(files))
	for i := range files {
		names[i] = files[i].name
	}
	want := []string{"package.json", "www/index.html", "www/js/rpg_core.js"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("collected files = %v, want %v", names, want)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := collectPackFSFiles(canceled, gfs); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled collect error = %v", err)
	}
	listFail := &scriptedGameFS{listErr: errors.New("boom")}
	if _, err := collectPackFSFiles(ctx, listFail); err == nil {
		t.Fatal("collect list error not propagated")
	}

	// fetchPackFSFile variants.
	boom := errors.New("boom")
	checks := []struct {
		name   string
		gfs    *scriptedGameFS
		max    int64
		big    bool
		errSub string
	}{
		{"stat error", &scriptedGameFS{statErr: boom}, 100, false, "boom"},
		{"stat too big", &scriptedGameFS{files: map[string]string{"a": "12345"}}, 2, true, ""},
		{"open error", &scriptedGameFS{files: map[string]string{"a": "12345"}, openErr: boom}, 100, false, "boom"},
		{"opened too big", &scriptedGameFS{files: map[string]string{"a": "12345"}, openSize: 10}, 2, true, ""},
		{"read error", &scriptedGameFS{files: map[string]string{"a": "12345"}, readErr: boom}, 100, false, "boom"},
		{"missing file", &scriptedGameFS{files: map[string]string{}}, 100, false, "not found"},
	}
	for _, tc := range checks {
		res := fetchPackFSFile(ctx, tc.gfs, packFSFile{rel: "a", name: "a"}, 0, tc.max)
		if tc.big != res.big {
			t.Errorf("%s big = %v, want %v", tc.name, res.big, tc.big)
		}
		if tc.errSub == "" && res.err != nil {
			t.Errorf("%s unexpected error: %v", tc.name, res.err)
		}
		if tc.errSub != "" && (res.err == nil || !strings.Contains(res.err.Error(), tc.errSub)) {
			t.Errorf("%s error = %v, want substring %q", tc.name, res.err, tc.errSub)
		}
	}
	ok := fetchPackFSFile(ctx, gfs, packFSFile{rel: "www/index.html", name: "www/index.html"}, 0, 100)
	if ok.err != nil || ok.big || string(ok.data) != "<html></html>" {
		t.Fatalf("fetch success = %+v", ok)
	}
	// Reported size larger than the returned bytes is detected as a change.
	shortGfs := &scriptedGameFS{files: map[string]string{"a": "abc"}, openSize: 5}
	// Open overrides info.Size to 5 while returning 3 bytes; maxFile large enough.
	changed := fetchPackFSFile(ctx, shortGfs, packFSFile{rel: "a", name: "a"}, 0, 100)
	if changed.err == nil {
		t.Fatalf("size change not detected: %+v", changed)
	}
}

func TestPackFSConcurrentAndDiskSpace(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// Direct call with empty list.
	w, err := newPackWriter(filepath.Join(dir, "empty.rmopk"), packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := addPackFSFilesConcurrent(ctx, &scriptedGameFS{}, w, nil, 2, 100); err != nil {
		t.Fatalf("empty concurrent add = %v", err)
	}
	w.Abort()

	// Error from a failing file propagates and aborts the writer.
	wErr, err := newPackWriter(filepath.Join(dir, "err.rmopk"), packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	gfs := &scriptedGameFS{files: map[string]string{"a": "12345"}, openErr: errors.New("open boom")}
	files := []packFSFile{{rel: "a", name: "a"}}
	if err := addPackFSFilesConcurrent(ctx, gfs, wErr, files, 2, 100); err == nil {
		t.Fatal("concurrent add did not propagate error")
	}
	wErr.Abort()
	// Canceled context stops before writing files.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	w2, err := newPackWriter(filepath.Join(dir, "canceled.rmopk"), packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w2.Abort)
	if err := addPackFSFilesConcurrent(canceled, &scriptedGameFS{statErr: context.Canceled}, w2, files, 1, 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled concurrent add = %v", err)
	}
	w2.Abort()

	// writePrefetchedPackFile: prepared and big paths plus error branches.
	w3, err := newPackWriter(filepath.Join(dir, "prefetched.rmopk"), packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := w3.NewEntryEncoder()
	if err != nil {
		t.Fatal(err)
	}
	prep := w3.PrepareEntry(enc, "a", time.Unix(1700000000, 0), []byte("hello"))
	enc.Close()
	if err := writePrefetchedPackFile(ctx, gfs, w3, packFSFile{rel: "a", name: "a"}, packPrefetchResult{prepared: prep}); err != nil {
		t.Fatalf("write prepared = %v", err)
	}
	bigGfs := &scriptedGameFS{files: map[string]string{"b": "big data"}}
	if err := writePrefetchedPackFile(ctx, bigGfs, w3, packFSFile{rel: "b", name: "b"}, packPrefetchResult{big: true, rel: "b"}); err != nil {
		t.Fatalf("write big = %v", err)
	}
	if err := writePrefetchedPackFile(ctx, &scriptedGameFS{openErr: errors.New("open boom")}, w3, packFSFile{rel: "c", name: "c"}, packPrefetchResult{big: true, rel: "c"}); err == nil {
		t.Fatal("write big open error not propagated")
	}
	if err := writePrefetchedPackFile(ctx, &scriptedGameFS{files: map[string]string{"d": "abc"}, openSize: 10}, w3, packFSFile{rel: "d", name: "d"}, packPrefetchResult{big: true, rel: "d"}); err == nil {
		t.Fatal("write big size mismatch not propagated")
	}
	_ = w3.Close()

	// ensureDiskSpace boundaries.
	if err := ensureDiskSpace(dir, 0); err != nil {
		t.Fatalf("ensureDiskSpace(0) = %v", err)
	}
	_, canQueryFree := diskfree.FreeBytes(dir)
	err = ensureDiskSpace(dir, math.MaxInt64)
	if canQueryFree && err == nil {
		t.Fatal("ensureDiskSpace accepted impossibly large requirement")
	}
	if !canQueryFree && err != nil {
		t.Fatalf("ensureDiskSpace failed when free space is unknown: %v", err)
	}
}

func TestFetchPackFSFileUsesListedSizeWithoutExtraStat(t *testing.T) {
	ctx := context.Background()
	gfs := &scriptedGameFS{
		statErr: errors.New("stat should not be called"),
		files:   map[string]string{"a": "12345"},
	}
	res := fetchPackFSFile(ctx, gfs, packFSFile{rel: "a", name: "a", size: 5, sizeKnown: true}, 0, 100)
	if res.err != nil || res.big || string(res.data) != "12345" {
		t.Fatalf("known-size fetch = %+v", res)
	}

	// A listed oversized file is classified as big without opening it during
	// prefetch; the writer streams it in order later.
	bigGfs := &scriptedGameFS{
		statErr: errors.New("stat should not be called"),
		openErr: errors.New("open should not be called"),
		files:   map[string]string{"b": strings.Repeat("x", 10)},
	}
	bigRes := fetchPackFSFile(ctx, bigGfs, packFSFile{rel: "b", name: "b", size: 10, sizeKnown: true}, 0, 5)
	if bigRes.err != nil || !bigRes.big {
		t.Fatalf("known-size big prefetch = %+v", bigRes)
	}
}
