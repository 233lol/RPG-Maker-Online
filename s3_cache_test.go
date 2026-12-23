package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
)

func newTestS3FS(t *testing.T) (*fakeS3, *s3GameFS) {
	t.Helper()
	fake, srv := newFakeS3(t, "cache-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "cache-bucket", S3Prefix: "rmo/cache",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return fake, newS3GameFS(svc, "cache-bucket", "rmo/cache", "")
}

func TestS3MetadataAndNegativeCache(t *testing.T) {
	fake, fs := newTestS3FS(t)
	ctx := context.Background()
	key := "rmo/cache/js/app.js"
	fake.put(key, []byte("console.log('cached');"))

	for i := 0; i < 2; i++ {
		info, err := fs.Stat(ctx, "js/app.js")
		if err != nil || info.Size != int64(len("console.log('cached');")) {
			t.Fatalf("stat #%d: info=%+v err=%v", i, info, err)
		}
	}
	if got := fake.keyRequestCount(key); got != 1 {
		t.Fatalf("repeated stat hit S3: requests=%d, want 1", got)
	}

	data, err := fs.ReadFile(ctx, "js/app.js", 1<<20)
	if err != nil || string(data) != "console.log('cached');" {
		t.Fatalf("read file: %q err=%v", data, err)
	}
	data, err = fs.ReadFile(ctx, "js/app.js", 1<<20)
	if err != nil || string(data) != "console.log('cached');" {
		t.Fatalf("cached read file: %q err=%v", data, err)
	}
	if got := fake.keyRequestCount(key); got != 2 {
		t.Fatalf("cached file read hit S3: requests=%d, want 2 (HEAD+GET)", got)
	}

	missingKey := "rmo/cache/js/missing.js"
	for i := 0; i < 3; i++ {
		if _, err := fs.Stat(ctx, "js/missing.js"); !errors.Is(err, errGameFileNotFound) {
			t.Fatalf("missing stat #%d err=%v", i, err)
		}
	}
	if got := fake.keyRequestCount(missingKey); got != 1 {
		t.Fatalf("negative cache missed: requests=%d, want 1", got)
	}

	// Explicit cache clearing drops both metadata and negative entries.
	fs.svc.clearCaches()
	if _, err := fs.Stat(ctx, "js/app.js"); err != nil {
		t.Fatalf("stat after clear: %v", err)
	}
	if got := fake.keyRequestCount(key); got != 3 {
		t.Fatalf("stat after clear did not refetch: requests=%d, want 3", got)
	}
	if _, err := fs.Stat(ctx, "js/missing.js"); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("missing stat after clear err=%v", err)
	}
	if got := fake.keyRequestCount(missingKey); got != 2 {
		t.Fatalf("negative entry survived clear: requests=%d, want 2", got)
	}
}

func TestS3OpenUsesCachedMetadata(t *testing.T) {
	fake, fs := newTestS3FS(t)
	ctx := context.Background()
	key := "rmo/cache/big.bin"
	content := bytes.Repeat([]byte("0123456789abcdef"), 8192)
	fake.put(key, content)

	if _, err := fs.Stat(ctx, "big.bin"); err != nil {
		t.Fatal(err)
	}
	base := fake.keyRequestCount(key)
	body, info, err := fs.Open(ctx, "big.bin", -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, readErr := io.ReadAll(body)
	body.Close()
	if readErr != nil || !bytes.Equal(got, content) || info.Size != int64(len(content)) {
		t.Fatalf("open content len=%d info=%+v err=%v", len(got), info, readErr)
	}
	if delta := fake.keyRequestCount(key) - base; delta != 1 {
		t.Fatalf("Open after Stat made %d S3 requests, want 1 (GET only)", delta)
	}
}

func TestS3ConcurrentStatAndReadCoalescing(t *testing.T) {
	fake, fs := newTestS3FS(t)
	ctx := context.Background()
	key := "rmo/cache/img/slow.png"
	content := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	fake.put(key, content)

	const n = 16
	errs := make(chan error, n)
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			info, err := fs.Stat(ctx, "img/slow.png")
			if err != nil {
				errs <- err
				return
			}
			if info.Size != int64(len(content)) {
				errs <- errors.New("unexpected size")
			}
		}()
	}
	close(barrier)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := fake.keyRequestCount(key); got != 1 {
		t.Fatalf("concurrent Stat requests=%d, want 1", got)
	}

	fs.svc.clearCaches()
	baseRequests := fake.keyRequestCount(key)
	errs = make(chan error, n)
	barrier = make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			data, err := fs.ReadFile(ctx, "img/slow.png", 1<<20)
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(data, content) {
				errs <- errors.New("content mismatch")
			}
		}()
	}
	close(barrier)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := fake.keyRequestCount(key) - baseRequests; got != 2 {
		t.Fatalf("concurrent ReadFile requests=%d, want 2 (one HEAD + one GET)", got)
	}
}
