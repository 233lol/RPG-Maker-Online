package app

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPackPrefetchConfig(t *testing.T) {
	cfg := Config{}
	if got := cfg.EffectivePackPrefetchWorkers(); got != 0 {
		t.Fatalf("default workers = %d, want auto (0)", got)
	}
	if got := cfg.PackPrefetchMaxFile(); got != defaultPackPrefetchMaxFile {
		t.Fatalf("default max file = %d", got)
	}
	if got := (Config{PackPrefetchWorkers: 2}).EffectivePackPrefetchWorkers(); got != 2 {
		t.Fatalf("configured workers = %d", got)
	}
	if got := (Config{PackPrefetchWorkers: 100}).EffectivePackPrefetchWorkers(); got != 32 {
		t.Fatalf("clamped workers = %d", got)
	}
	if got := (Config{PackPrefetchMaxMB: 16}).PackPrefetchMaxFile(); got != 16<<20 {
		t.Fatalf("configured max file = %d", got)
	}
	if got := (Config{PackPrefetchMaxMB: 1000}).PackPrefetchMaxFile(); got != 256<<20 {
		t.Fatalf("clamped max file = %d", got)
	}
	if got := (Config{}).PackReadAheadBlockSize(); got != 256<<10 {
		t.Fatalf("default readahead = %d", got)
	}
	if got := (Config{PackReadAheadKB: 64}).PackReadAheadBlockSize(); got != 64<<10 {
		t.Fatalf("configured readahead = %d", got)
	}
	if got := (Config{PackReadAheadKB: 1}).PackReadAheadBlockSize(); got != 16<<10 {
		t.Fatalf("clamped low readahead = %d", got)
	}
	if got := (Config{PackReadAheadKB: 9999}).PackReadAheadBlockSize(); got != 4096<<10 {
		t.Fatalf("clamped high readahead = %d", got)
	}
	if got := (Config{}).PackMaxCompressBytes(); got != 0 {
		t.Fatalf("default max compress = %d", got)
	}
	if got := (Config{PackMaxCompressMB: 256}).PackMaxCompressBytes(); got != 256<<20 {
		t.Fatalf("configured max compress = %d", got)
	}
	if got := (Config{PackMaxCompressMB: 1 << 20}).PackMaxCompressBytes(); got != int64(maxPackCompressMB)<<20 {
		t.Fatalf("clamped max compress = %d", got)
	}
}

type blockingPrefetchFS struct {
	opened    atomic.Int32
	started   chan struct{}
	release   chan struct{}
	startOnce sync.Once
	bodySize  int64
}

func (b *blockingPrefetchFS) fileSize(rel string) int64 {
	if b.bodySize > 0 {
		return b.bodySize
	}
	return int64(len(rel) + 16)
}

func (b *blockingPrefetchFS) Identity() string { return "blocking-prefetch" }
func (b *blockingPrefetchFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	return nil, errGameFileNotFound
}
func (b *blockingPrefetchFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	return gameFileInfo{Size: b.fileSize(rel)}, nil
}
func (b *blockingPrefetchFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	return []byte(strings.Repeat("x", int(b.fileSize(rel)))), nil
}
func (b *blockingPrefetchFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	b.opened.Add(1)
	if rel == "f000" {
		b.startOnce.Do(func() { close(b.started) })
		<-b.release
	}
	body := strings.Repeat("x", int(b.fileSize(rel)))
	return io.NopCloser(strings.NewReader(body)), gameFileInfo{Size: int64(len(body))}, nil
}

func TestPackPrefetchMemoryIsBounded(t *testing.T) {
	const workers = 2
	const files = 20
	list := make([]packFSFile, 0, files)
	for i := 0; i < files; i++ {
		rel := fmt.Sprintf("f%03d", i)
		list = append(list, packFSFile{rel: rel, name: rel})
	}
	out := filepath.Join(t.TempDir(), "bounded.rmopk")
	w, err := newPackWriter(out, packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	gfs := &blockingPrefetchFS{started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- addPackFSFilesConcurrent(context.Background(), gfs, w, list, workers, 1<<20)
	}()
	select {
	case <-gfs.started:
	case <-time.After(3 * time.Second):
		t.Fatal("first fetch did not start")
	}
	// Give workers time to try prefetching everything they can. The window
	// must keep opened files bounded by the worker count.
	time.Sleep(100 * time.Millisecond)
	if got := gfs.opened.Load(); got > workers {
		close(gfs.release)
		<-done
		t.Fatalf("prefetch opened %d files while head blocked, want <= %d", got, workers)
	}
	close(gfs.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("addPackFSFilesConcurrent: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("addPackFSFilesConcurrent did not finish")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := len(w.Entries); got != files {
		t.Fatalf("entries = %d, want %d", got, files)
	}
}

func runBlockingPrefetchWindowCase(t *testing.T, workers int, maxFile, bodySize int64, wantMin, wantMax int32) {
	t.Helper()
	const files = 20
	list := make([]packFSFile, 0, files)
	for i := 0; i < files; i++ {
		rel := fmt.Sprintf("f%03d", i)
		list = append(list, packFSFile{rel: rel, name: rel, size: bodySize, sizeKnown: true})
	}
	out := filepath.Join(t.TempDir(), "window.rmopk")
	w, err := newPackWriter(out, packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	gfs := &blockingPrefetchFS{started: make(chan struct{}), release: make(chan struct{}), bodySize: bodySize}
	done := make(chan error, 1)
	go func() {
		done <- addPackFSFilesConcurrent(context.Background(), gfs, w, list, workers, maxFile)
	}()
	select {
	case <-gfs.started:
	case <-time.After(3 * time.Second):
		t.Fatal("first fetch did not start")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if gfs.opened.Load() >= wantMin {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Let workers reach the window limit; a little extra time also catches
	// overshooting the bound.
	time.Sleep(50 * time.Millisecond)
	got := gfs.opened.Load()
	close(gfs.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("addPackFSFilesConcurrent: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("addPackFSFilesConcurrent did not finish")
	}
	if got < wantMin || got > wantMax {
		t.Fatalf("opened %d files while head blocked, want [%d, %d]", got, wantMin, wantMax)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := len(w.Entries); got != files {
		t.Fatalf("entries = %d, want %d", got, files)
	}
}

func TestPackPrefetchWindowLookaheadBoundedByBytes(t *testing.T) {
	// Known small files can fill the extra item window beyond worker count.
	maxItems, _ := packPendingWindowLimits(2, 1<<20)
	runBlockingPrefetchWindowCase(t, 2, 1<<20, 1024, int32(maxItems), int32(maxItems))
	// Large files consume most of the byte budget, so only one per worker fits.
	runBlockingPrefetchWindowCase(t, 2, 1<<20, 700<<10, 2, 2)
}

func TestPackPendingWindowLimits(t *testing.T) {
	items, bytes := packPendingWindowLimits(4, 8<<20)
	if items <= 4 || items > packPendingMaxItems {
		t.Fatalf("items = %d, want > workers and <= %d", items, packPendingMaxItems)
	}
	if bytes != 4*(8<<20) {
		t.Fatalf("bytes = %d, want %d", bytes, 4*(8<<20))
	}
	if w := packPendingItemWeight(100, true, 1<<20); w != 100 {
		t.Fatalf("known small weight = %d", w)
	}
	if w := packPendingItemWeight(0, false, 1<<20); w != 1<<20 {
		t.Fatalf("unknown size weight = %d", w)
	}
	if w := packPendingItemWeight(2<<20, true, 1<<20); w != 1 {
		t.Fatalf("big file weight = %d", w)
	}
}

func TestResolvePackPrefetchWorkersAuto(t *testing.T) {
	const maxFile = 8 << 20
	cases := []struct {
		name       string
		configured int
		files      int
		avg        int64
		known      bool
		procs      int
		want       int
	}{
		{"explicit wins", 3, 100, 1024, true, 16, 3},
		{"auto small on 8 cores", 0, 100, 4096, true, 8, 8},
		{"auto single core", 0, 100, 4096, true, 1, 1},
		{"auto caps cpus", 0, 100, 4096, true, 32, maxAutoPackPrefetchWorkers},
		{"auto medium files cap 4", 0, 100, maxFile / 3, true, 8, 4},
		{"auto large files cap 2", 0, 100, maxFile / 2, true, 8, 2},
		{"auto fewer files", 0, 3, 4096, true, 8, 3},
		{"auto unknown sizes", 0, 100, 0, false, 6, 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolvePackPrefetchWorkersFor(tc.configured, tc.files, maxFile, tc.avg, tc.known, tc.procs); got != tc.want {
				t.Fatalf("workers = %d, want %d", got, tc.want)
			}
		})
	}
}
