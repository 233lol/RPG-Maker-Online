package packfmt

import (
	"bytes"
	"hash/crc32"
	"path/filepath"
	"testing"
	"time"
)

func TestDedupTargetDigestCacheAndCollisionRejection(t *testing.T) {
	out := filepath.Join(t.TempDir(), "dedup-digest.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	mt := time.Unix(1700000000, 0)
	dataA := bytes.Repeat([]byte(`{"id":1,"name":"repeated large map content","events":[]}`+"\n"), 2000)
	enc, err := w.NewEntryEncoder()
	if err != nil {
		t.Fatal(err)
	}
	prep := w.PrepareEntry(enc, "a.json", mt, dataA)
	w.ReleaseEntryEncoder(enc)
	if err := w.AddPrepared(prep); err != nil {
		t.Fatal(err)
	}
	size := int64(len(dataA))
	crc := crc32.ChecksumIEEE(dataA)
	targets := w.dedup[packDedupKey{size: size, crc: crc}]
	if len(targets) != 1 {
		t.Fatalf("dedup targets = %d, want 1", len(targets))
	}
	if targets[0].digestSet {
		t.Fatal("target digest should be computed lazily on first comparison")
	}
	// Different bytes with the same size/CRC key must not be treated as a
	// duplicate; the comparison computes and caches the target digest.
	dataB := append([]byte(nil), dataA...)
	dataB[len(dataB)-1] ^= 0xff
	if _, dup, err := w.findDuplicateData(size, crc, dataB); err != nil {
		t.Fatal(err)
	} else if dup {
		t.Fatal("colliding content was incorrectly deduplicated")
	}
	if !targets[0].digestSet {
		t.Fatal("target digest was not cached after comparison")
	}
	// A real duplicate reuses the cached digest and aliases the first entry.
	dupPrep := prep
	dupPrep.Name = "b.json"
	if err := w.AddPrepared(dupPrep); err != nil {
		t.Fatal(err)
	}
	if len(w.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(w.Entries))
	}
	if w.Entries[0].Offset != w.Entries[1].Offset || w.Entries[0].CompSize != w.Entries[1].CompSize {
		t.Fatalf("duplicate did not share target: a=%+v b=%+v", w.Entries[0], w.Entries[1])
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTestPackIndex(out); err != nil {
		t.Fatal(err)
	}
}
