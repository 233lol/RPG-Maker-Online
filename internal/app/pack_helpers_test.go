package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestPackLocalSourceOpenRangeEdges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.bin")
	if err := os.WriteFile(path, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := newLocalPackSource(path)
	ctx := context.Background()

	if _, err := src.ReadMeta(ctx); err != nil {
		t.Fatalf("ReadMeta: %v", err)
	}
	// Missing and non-regular paths map to file-not-found.
	if _, err := newLocalPackSource(filepath.Join(dir, "missing")).OpenRange(ctx, 0, 1); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("missing OpenRange error = %v", err)
	}
	if _, err := newLocalPackSource(dir).OpenRange(ctx, 0, 1); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("directory OpenRange error = %v", err)
	}
	if _, err := newLocalPackSource(filepath.Join(dir, "missing")).OpenRangeVersion(ctx, 0, 1, ""); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("missing OpenRangeVersion error = %v", err)
	}
	if _, err := newLocalPackSource(dir).OpenRangeVersion(ctx, 0, 1, ""); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("directory OpenRangeVersion error = %v", err)
	}

	cases := []struct {
		name   string
		off    int64
		length int64
		want   string
	}{
		{"negative offset", -5, 3, "012"},
		{"zero length", 0, 0, ""},
		{"past end", 100, 5, ""},
		{"negative length reads to end", 3, -1, "3456789"},
		{"clamped length", 8, 100, "89"},
	}
	for _, tc := range cases {
		rc, err := src.OpenRange(ctx, tc.off, tc.length)
		if err != nil {
			t.Fatalf("%s OpenRange: %v", tc.name, err)
		}
		data, err := io.ReadAll(rc)
		if closeErr := rc.Close(); err != nil || closeErr != nil {
			t.Fatalf("%s read=%v close=%v", tc.name, err, closeErr)
		}
		if string(data) != tc.want {
			t.Errorf("%s OpenRange = %q, want %q", tc.name, data, tc.want)
		}
	}

	ver, err := src.CacheVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := src.OpenRangeVersion(ctx, 0, 4, ver)
	if err != nil {
		t.Fatalf("OpenRangeVersion: %v", err)
	}
	data, _ := io.ReadAll(rc)
	rc.Close()
	if string(data) != "0123" {
		t.Fatalf("OpenRangeVersion data = %q", data)
	}
	if _, err := src.OpenRangeVersion(ctx, 0, 4, "stale-version"); !errors.Is(err, errPackChanged) {
		t.Fatalf("stale OpenRangeVersion error = %v", err)
	}
}

func TestPackDescriptionStatsAndStreamHelpers(t *testing.T) {
	path, files := buildVerifyTestPack(t, "all", nil)
	count, total, stored, err := packIndexDescription(path)
	if err != nil {
		t.Fatal(err)
	}
	if count != len(files) || total <= 0 || stored <= 0 {
		t.Fatalf("packIndexDescription = %d,%d,%d err=%v", count, total, stored, err)
	}
	if _, _, _, err := packIndexDescription(filepath.Join(t.TempDir(), "missing.rmopk")); err == nil {
		t.Fatal("packIndexDescription missing path succeeded")
	}
	if f, totalBytes, storedBytes := packIndexStats(nil); f != 0 || totalBytes != 0 || storedBytes != 0 {
		t.Fatalf("packIndexStats(nil) = %d,%d,%d", f, totalBytes, storedBytes)
	}

	dir := t.TempDir()
	// newLocalPackSourceFile validates regular files.
	if _, err := newLocalPackSourceFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing source file accepted")
	}
	if _, err := newLocalPackSourceFile(dir); err == nil {
		t.Fatal("directory accepted as source file")
	}
	if src, err := newLocalPackSourceFile(path); err != nil || src == nil {
		t.Fatalf("valid source file = %v, %v", src, err)
	}

	// Gzip helper opens valid streams, rejects corrupt data, and reports missing files.
	gzPath := filepath.Join(dir, "data.gz")
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte("hello gzip"))
	_ = gw.Close()
	if err := os.WriteFile(gzPath, gzBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	rc, err := openGzipStream(gzPath)
	if err != nil {
		t.Fatalf("openGzipStream: %v", err)
	}
	data, _ := io.ReadAll(rc)
	if err := rc.Close(); err != nil || string(data) != "hello gzip" {
		t.Fatalf("gzip read = %q close=%v", data, err)
	}
	if _, err := openGzipStream(filepath.Join(dir, "missing.gz")); err == nil {
		t.Fatal("missing gzip accepted")
	}
	badPath := filepath.Join(dir, "bad.gz")
	if err := os.WriteFile(badPath, []byte("not gzip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := openGzipStream(badPath); err == nil {
		t.Fatal("corrupt gzip accepted")
	}

	// Zstd helper opens valid streams and reports missing files.
	zstPath := filepath.Join(dir, "data.zst")
	var zstBuf bytes.Buffer
	zw, err := zstd.NewWriter(&zstBuf)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = zw.Write([]byte("hello zstd"))
	_ = zw.Close()
	if err := os.WriteFile(zstPath, zstBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	rc, err = openZstdStream(zstPath)
	if err != nil {
		t.Fatalf("openZstdStream: %v", err)
	}
	data, err = io.ReadAll(rc)
	closeErr := rc.Close()
	if err != nil || closeErr != nil || string(data) != "hello zstd" {
		t.Fatalf("zstd read = %q err=%v close=%v", data, err, closeErr)
	}
	if _, err := openZstdStream(filepath.Join(dir, "missing.zst")); err == nil {
		t.Fatal("missing zstd accepted")
	}

	// Bzip2 helper reports missing files and surfaces decode errors lazily.
	if _, err := openBzip2Stream(filepath.Join(dir, "missing.bz2")); err == nil {
		t.Fatal("missing bzip2 accepted")
	}
	badBz2 := filepath.Join(dir, "bad.bz2")
	if err := os.WriteFile(badBz2, []byte("not bzip2"), 0o644); err != nil {
		t.Fatal(err)
	}
	rc, err = openBzip2Stream(badBz2)
	if err != nil {
		t.Fatalf("openBzip2Stream bad data: %v", err)
	}
	if _, err := io.ReadAll(rc); err == nil {
		t.Fatal("corrupt bzip2 stream decoded")
	}
	_ = rc.Close()
}
