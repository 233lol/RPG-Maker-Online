package packfmt

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriterIncrementalVerifyDuringWrite(t *testing.T) {
	out := filepath.Join(t.TempDir(), "verified.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto", VerifyWrite: true})
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1700000000, 0)
	body := bytes.Repeat([]byte("incremental verification payload\n"), 1000)
	if err := w.Add("a.txt", mt, int64(len(body)), bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	// Duplicate content shares one verification target; unique content is
	// verified as well before Close/Finalize returns.
	if err := w.Add("b.txt", mt, int64(len(body)), bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	enc, err := w.NewEntryEncoder()
	if err != nil {
		t.Fatal(err)
	}
	prep := w.PrepareEntry(enc, "c.json", mt, []byte(`{"ok":true}`))
	w.ReleaseEntryEncoder(enc)
	if err := w.AddPrepared(prep); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close with incremental verify: %v", err)
	}
	if _, err := loadTestPackIndex(out); err != nil {
		t.Fatal(err)
	}

	// A bad CRC passed via a manually constructed PreparedEntry is caught by
	// the write-time verification before the pack is committed.
	badOut := filepath.Join(t.TempDir(), "bad-verify.rmopk")
	bw, err := NewWriter(badOut, WriteOptions{Compress: "none", VerifyWrite: true})
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("payload with wrong crc")
	if err := bw.AddPrepared(PreparedEntry{
		Name: "bad.txt", ModTime: mt, Size: int64(len(data)), CRC32: 0x12345678,
		Method: MethodStore, Data: data,
	}); err != nil {
		t.Fatal(err)
	}
	err = bw.Finalize()
	if err == nil || !strings.Contains(err.Error(), "pack verification failed") || !strings.Contains(err.Error(), "CRC32 mismatch") {
		bw.Abort()
		t.Fatalf("Finalize with bad CRC error = %v", err)
	}
	bw.Abort()
}
