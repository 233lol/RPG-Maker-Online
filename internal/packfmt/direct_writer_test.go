package packfmt

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

type memOutputFile struct {
	data   []byte
	offset int64
	closed bool
	syncs  int
}

func (f *memOutputFile) ensure(n int) {
	if len(f.data) < n {
		f.data = append(f.data, make([]byte, n-len(f.data))...)
	}
}

func (f *memOutputFile) Write(p []byte) (int, error) {
	if f.closed {
		return 0, errors.New("closed")
	}
	end := int(f.offset) + len(p)
	f.ensure(end)
	copy(f.data[f.offset:], p)
	f.offset += int64(len(p))
	return len(p), nil
}

func (f *memOutputFile) WriteAt(p []byte, off int64) (int, error) {
	if f.closed {
		return 0, errors.New("closed")
	}
	end := int(off) + len(p)
	f.ensure(end)
	copy(f.data[off:], p)
	return len(p), nil
}

func (f *memOutputFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *memOutputFile) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = f.offset + offset
	case io.SeekEnd:
		next = int64(len(f.data)) + offset
	default:
		return 0, errors.New("bad whence")
	}
	if next < 0 {
		return 0, errors.New("negative offset")
	}
	f.offset = next
	return next, nil
}

func (f *memOutputFile) Truncate(size int64) error {
	if size < 0 {
		return errors.New("negative size")
	}
	if int64(len(f.data)) > size {
		f.data = f.data[:size]
	} else {
		f.data = append(f.data, make([]byte, int(size)-len(f.data))...)
	}
	return nil
}

func (f *memOutputFile) Sync() error  { f.syncs++; return nil }
func (f *memOutputFile) Close() error { f.closed = true; return nil }

func TestWriterNoSyncStillSyncsDirectOutput(t *testing.T) {
	mem := &memOutputFile{}
	w, err := NewWriterToFile(mem, WriteOptions{Compress: "none", NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add("a.txt", time.Unix(1700000000, 0), 3, bytes.NewReader([]byte("abc"))); err != nil {
		t.Fatal(err)
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	if mem.syncs != 1 {
		t.Fatalf("direct output sync calls = %d, want 1", mem.syncs)
	}
	// Local temporary output with NoSync remains a valid pack.
	out := filepath.Join(t.TempDir(), "nosync.rmopk")
	lw, err := NewWriter(out, WriteOptions{Compress: "auto", NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := lw.Add("a.txt", time.Unix(1700000000, 0), 3, bytes.NewReader([]byte("abc"))); err != nil {
		t.Fatal(err)
	}
	if err := lw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
}

func TestNewWriterToFileWritesDirectlyWithoutTempPath(t *testing.T) {
	mem := &memOutputFile{}
	w, err := NewWriterToFile(mem, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if w.TmpPath != "" {
		t.Fatalf("direct writer has temp path %q", w.TmpPath)
	}
	mt := time.Unix(1700000000, 0)
	small := []byte(`{"name":"hero"}`)
	if err := w.Add("data/Actors.json", mt, int64(len(small)), bytes.NewReader(small)); err != nil {
		t.Fatalf("add small: %v", err)
	}
	big := bytes.Repeat([]byte("compressible content;"), 300000) // > 4 MiB direct streaming path
	if err := w.Add("js/big.js", mt, int64(len(big)), bytes.NewReader(big)); err != nil {
		t.Fatalf("add big: %v", err)
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	data := mem.data
	if len(data) < HeaderSize+FooterSize {
		t.Fatalf("output too small: %d", len(data))
	}
	header, err := ParseHeader(data[:HeaderSize])
	if err != nil {
		t.Fatal(err)
	}
	footer, err := ParseFooter(data[len(data)-FooterSize:])
	if err != nil {
		t.Fatal(err)
	}
	if footer.IndexOffset != header.IndexOffset || footer.IndexSize != header.IndexSize {
		t.Fatalf("header/footer mismatch: %+v %+v", header, footer)
	}
	rawIndex := data[header.IndexOffset : header.IndexOffset+header.IndexSize]
	if header.Flags&FlagIndexZstd != 0 {
		dec, err := zstd.NewReader(bytes.NewReader(rawIndex))
		if err != nil {
			t.Fatal(err)
		}
		rawIndex, err = io.ReadAll(dec)
		if err != nil {
			t.Fatal(err)
		}
	}
	idx, err := ParseIndexStream(
		bytes.NewReader(rawIndex),
		header.IndexRaw,
		HeaderSize+int64(header.DictSize),
		header.IndexOffset,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(idx.Entries))
	}
	byName := map[string]Entry{}
	for _, e := range idx.Entries {
		byName[e.Name] = e
	}
	if e := byName["data/Actors.json"]; e.Method != MethodStore || e.Size != int64(len(small)) {
		t.Fatalf("small entry = %+v", e)
	}
	bigEntry := byName["js/big.js"]
	if bigEntry.Method != MethodZstd || bigEntry.Size != int64(len(big)) {
		t.Fatalf("big entry = %+v", bigEntry)
	}
	chunkData := data[bigEntry.Offset : bigEntry.Offset+bigEntry.CompSize]
	cr, err := NewChunkedReader(bytes.NewReader(chunkData), bigEntry.Chunks, bigEntry.ChunkSize, bigEntry.Size, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(cr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, big) {
		t.Fatalf("big entry decoded %d bytes, want %d", len(got), len(big))
	}
}
