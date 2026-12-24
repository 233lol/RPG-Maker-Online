package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type fakeReadCloser struct {
	io.Reader
	closeErr error
	readErr  error
}

func (r *fakeReadCloser) Read(p []byte) (int, error) {
	if r.readErr != nil {
		return 0, r.readErr
	}
	return r.Reader.Read(p)
}

func (r *fakeReadCloser) Close() error { return r.closeErr }

type fakePackSource struct {
	meta     packSourceMeta
	metaErr  error
	data     []byte
	openErr  error
	closeErr error
	readErr  error
	open     func(off, length int64) (io.ReadCloser, error)
	opens    atomic.Int64
}

func (f *fakePackSource) Identity() string                             { return "fakepack" }
func (f *fakePackSource) CacheVersion(context.Context) (string, error) { return "v1", nil }
func (f *fakePackSource) CacheFiles() bool                             { return false }
func (f *fakePackSource) ReadAheadBlocks() bool                        { return false }
func (f *fakePackSource) ReadMeta(context.Context) (packSourceMeta, error) {
	if f.metaErr != nil {
		return packSourceMeta{}, f.metaErr
	}
	m := f.meta
	if m.Size == 0 {
		m.Size = int64(len(f.data))
	}
	return m, nil
}
func (f *fakePackSource) OpenRange(_ context.Context, off, length int64) (io.ReadCloser, error) {
	f.opens.Add(1)
	if f.open != nil {
		return f.open(off, length)
	}
	if f.openErr != nil {
		return nil, f.openErr
	}
	if off < 0 || off > int64(len(f.data)) {
		return nil, io.ErrUnexpectedEOF
	}
	end := int64(len(f.data))
	if length >= 0 && off+length < end {
		end = off + length
	}
	return &fakeReadCloser{Reader: bytes.NewReader(f.data[off:end]), closeErr: f.closeErr, readErr: f.readErr}, nil
}

func TestVerifyPackSourceNonLocalAndFakeSourceErrors(t *testing.T) {
	path, files := buildVerifyTestPack(t, "all", nil)
	raw, err := readFileBytes(path)
	if err != nil {
		t.Fatal(err)
	}
	src := &fakePackSource{meta: packSourceMeta{Size: int64(len(raw))}, data: raw}
	res, err := VerifyPackSource(context.Background(), src, "fake://pack", false, nil)
	if err != nil {
		t.Fatalf("verify non-local source: %v", err)
	}
	if res.Entries != len(files) || res.FileBytes != int64(len(raw)) {
		t.Fatalf("non-local verify result = %+v", res)
	}
	if _, err := VerifyPackSource(context.Background(), src, "fake://pack", true, nil); err != nil {
		t.Fatalf("quick verify non-local source: %v", err)
	}

	boom := errors.New("boom")
	if _, err := VerifyPackSource(context.Background(), &fakePackSource{metaErr: boom}, "fake", true, nil); !errors.Is(err, boom) {
		t.Fatalf("ReadMeta error = %v", err)
	}
	if _, err := VerifyPackSource(context.Background(), &fakePackSource{data: raw[:10]}, "fake", true, nil); !errors.Is(err, errPackCorrupt) {
		t.Fatalf("short file error = %v", err)
	}
	if _, err := VerifyPackSource(context.Background(), &fakePackSource{data: raw, openErr: boom}, "fake", true, nil); !errors.Is(err, boom) {
		t.Fatalf("header open error = %v", err)
	}
	// Header read error beyond EOF (data truncated at range level).
	shortSrc := &fakePackSource{meta: packSourceMeta{Size: int64(len(raw))}, data: raw, open: func(off, length int64) (io.ReadCloser, error) {
		return &fakeReadCloser{Reader: bytes.NewReader(raw[off : off+1])}, nil
	}}
	if _, err := VerifyPackSource(context.Background(), shortSrc, "fake", true, nil); !errors.Is(err, errPackCorrupt) {
		t.Fatalf("truncated range error = %v", err)
	}
	// Corrupt header magic.
	badHeader := append([]byte(nil), raw...)
	badHeader[0] = 'X'
	if _, err := VerifyPackSource(context.Background(), &fakePackSource{data: badHeader}, "fake", true, nil); err == nil {
		t.Fatal("corrupt header accepted")
	}
	// Footer consistency mismatch (mutate a footer byte to hit parse error or
	// consistency failure).
	badFooter := append([]byte(nil), raw...)
	badFooter[len(badFooter)-packFooterSize] = 'X'
	if _, err := VerifyPackSource(context.Background(), &fakePackSource{data: badFooter}, "fake", true, nil); err == nil {
		t.Fatal("corrupt footer accepted")
	}
	// Read error during footer range.
	footerErrSrc := &fakePackSource{meta: packSourceMeta{Size: int64(len(raw))}, data: raw, open: func(off, length int64) (io.ReadCloser, error) {
		if off == 0 {
			return &fakeReadCloser{Reader: bytes.NewReader(raw[:length])}, nil
		}
		return nil, boom
	}}
	if _, err := VerifyPackSource(context.Background(), footerErrSrc, "fake", true, nil); !errors.Is(err, boom) {
		t.Fatalf("footer read error = %v", err)
	}
	// Close error while reading header range.
	closeErrSrc := &fakePackSource{meta: packSourceMeta{Size: int64(len(raw))}, data: raw, closeErr: boom}
	if _, err := VerifyPackSource(context.Background(), closeErrSrc, "fake", true, nil); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("range close error = %v", err)
	}
	// Non-EOF read error while reading header range.
	readErrSrc := &fakePackSource{meta: packSourceMeta{Size: int64(len(raw))}, data: raw, readErr: boom}
	if _, err := VerifyPackSource(context.Background(), readErrSrc, "fake", true, nil); !errors.Is(err, boom) {
		t.Fatalf("range read error = %v", err)
	}
	// Payload corruption on non-local source is reported as entry corruption.
	badPayload := append([]byte(nil), raw...)
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(path), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range idx.Entries {
		e := idx.Entries[i]
		if e.CompSize > 0 {
			badPayload[e.Offset] ^= 0xff
			break
		}
	}
	if _, err := VerifyPackSource(context.Background(), &fakePackSource{data: badPayload}, "fake", false, nil); err == nil || !errors.Is(err, errPackCorrupt) {
		t.Fatalf("corrupt payload non-local error = %v", err)
	}
}

func readFileBytes(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func TestPackSourceReaderAt(t *testing.T) {
	src := &fakePackSource{data: []byte("hello world")}
	r := &packSourceReaderAt{ctx: context.Background(), src: src}
	if n, err := r.ReadAt(nil, 0); n != 0 || err != nil {
		t.Fatalf("empty ReadAt = %d,%v", n, err)
	}
	if src.opens.Load() != 0 {
		t.Fatal("empty ReadAt opened a range")
	}
	p := make([]byte, 5)
	if n, err := r.ReadAt(p, 6); n != 5 || err != nil || string(p) != "world" {
		t.Fatalf("ReadAt = %d,%q,%v", n, p, err)
	}
	// Truncated read returns UnexpectedEOF.
	if n, err := r.ReadAt(make([]byte, 10), 6); n != 5 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated ReadAt = %d,%v", n, err)
	}
	// OpenRange error propagated.
	boom := errors.New("boom")
	if _, err := (&packSourceReaderAt{ctx: context.Background(), src: &fakePackSource{openErr: boom}}).ReadAt(p, 0); !errors.Is(err, boom) {
		t.Fatalf("open error = %v", err)
	}
	// Non-EOF read error propagated.
	readErr := errors.New("read boom")
	if _, err := (&packSourceReaderAt{ctx: context.Background(), src: &fakePackSource{readErr: readErr}}).ReadAt(p, 0); !errors.Is(err, readErr) {
		t.Fatalf("read error = %v", err)
	}
	// Close error propagated only when read succeeds.
	closeErr := errors.New("close boom")
	if _, err := (&packSourceReaderAt{ctx: context.Background(), src: &fakePackSource{data: []byte("hello"), closeErr: closeErr}}).ReadAt(p, 0); !errors.Is(err, closeErr) {
		t.Fatalf("close error = %v", err)
	}
}

func TestVerifyPackEntryValidationBranches(t *testing.T) {
	if err := verifyPackEntry(nil, &packEntry{Method: packMethodStore, CompSize: 2, Size: 1}, strings.NewReader("x")); err == nil || !strings.Contains(err.Error(), "stored size mismatch") {
		t.Fatalf("stored size mismatch error = %v", err)
	}
	if err := verifyPackEntry(nil, &packEntry{Method: 9, CompSize: 1, Size: 1}, strings.NewReader("x")); !errors.Is(err, errPackCorrupt) {
		t.Fatalf("invalid method error = %v", err)
	}
	if err := verifyPackEntry(nil, &packEntry{Method: packMethodStore, CompSize: 2, Size: 2, CRC32: 0}, strings.NewReader("x")); err == nil || !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("short stored data error = %v", err)
	}
	if err := verifyPackEntry(nil, &packEntry{Method: packMethodStore, CompSize: 1, Size: 1, CRC32: 0}, strings.NewReader("x")); err == nil || !strings.Contains(err.Error(), "CRC32 mismatch") {
		t.Fatalf("bad store crc error = %v", err)
	}
	if err := verifyPackEntry(&packIndex{}, &packEntry{Method: packMethodZstd, Size: 10, ChunkSize: 0, Chunks: nil}, strings.NewReader("x")); !errors.Is(err, errPackCorrupt) {
		t.Fatalf("bad zstd chunk table error = %v", err)
	}
	// Valid zstd entry with wrong CRC is detected after decoding.
	dir := t.TempDir()
	path := filepath.Join(dir, "z.rmopk")
	if _, err := PackToFile(context.Background(), writePackFixtureDir(t), path, packBuildOptions{Write: packWriteOptions{Compress: "all"}, Force: true}); err != nil {
		t.Fatal(err)
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(path), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := readFileBytes(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range idx.Entries {
		e := idx.Entries[i]
		r := bytes.NewReader(raw[e.Offset : e.Offset+e.CompSize])
		if err := verifyPackEntry(idx, &e, r); err != nil {
			t.Fatalf("verify entry %s: %v", e.Name, err)
		}
		bad := e
		bad.CRC32 ^= 1
		if err := verifyPackEntry(idx, &bad, bytes.NewReader(raw[e.Offset:e.Offset+e.CompSize])); err == nil || !strings.Contains(err.Error(), "CRC32 mismatch") {
			t.Fatalf("bad crc entry %s error = %v", e.Name, err)
		}
	}
}

func writePackFixtureDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("package.json", `{"name":"z","version":"1.0.0"}`)
	writeFile("www/index.html", "<html></html>")
	writeFile("www/js/rpg_core.js", strings.Repeat("window.RPGMAKER_NAME='MV';\n", 100))
	return dir
}
