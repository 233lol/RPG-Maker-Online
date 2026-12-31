package packfmt

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestWriterAdaptiveAutoEncoderLevel(t *testing.T) {
	out := filepath.Join(t.TempDir(), "adaptive.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	textSample := []byte("{\"id\":1,\"name\":\"text\"}\n")
	binarySample := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	if got := w.entryEncoderLevel(1<<20, textSample); got != zstd.SpeedDefault {
		t.Fatalf("small entry level = %v, want SpeedDefault", got)
	}
	if got := w.entryEncoderLevel(autoFastLevelBytes, textSample); got != zstd.SpeedDefault {
		t.Fatalf("large text entry level = %v, want SpeedDefault", got)
	}
	if got := w.entryEncoderLevel(autoFastLevelBytes, binarySample); got != zstd.SpeedFastest {
		t.Fatalf("large binary entry level = %v, want SpeedFastest", got)
	}
	explicit, err := NewWriter(filepath.Join(t.TempDir(), "explicit.rmopk"), WriteOptions{Compress: "auto", Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer explicit.Abort()
	wantExplicit := zstd.EncoderLevelFromZstd(3)
	if got := explicit.entryEncoderLevel(autoFastLevelBytes*4, binarySample); got != wantExplicit {
		t.Fatalf("explicit level = %v, want %v", got, wantExplicit)
	}

	// Exercise the large streaming/chunked path with Compress all.
	largeOut := filepath.Join(t.TempDir(), "large.rmopk")
	lw, err := NewWriter(largeOut, WriteOptions{Compress: "all", ChunkSize: 256 << 10})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("large compressible adaptive-level payload\n"), 260000)
	if int64(len(data)) < autoFastLevelBytes {
		t.Fatalf("test payload too small: %d", len(data))
	}
	if err := lw.Add("big.txt", time.Unix(1700000000, 0), int64(len(data)), bytes.NewReader(data)); err != nil {
		lw.Abort()
		t.Fatal(err)
	}
	if err := lw.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(largeOut)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("big.txt")
	if !ok || e.Method != MethodZstd || e.Size != int64(len(data)) {
		t.Fatalf("large entry = %+v ok=%v", e, ok)
	}
}
