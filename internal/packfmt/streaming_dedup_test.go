package packfmt

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStreamingWriterDeduplicatesPreparedAndBufferedEntries(t *testing.T) {
	var stream bytes.Buffer
	w, err := NewStreamWriter(&stream, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1700000000, 0)
	dataA := bytes.Repeat([]byte(`{"id":1,"name":"stream duplicate map","events":[]}`+"\n"), 4000)
	enc, err := w.NewEntryEncoder()
	if err != nil {
		t.Fatal(err)
	}
	prep := w.PrepareEntry(enc, "a.json", mt, dataA)
	w.ReleaseEntryEncoder(enc)
	if err := w.AddPrepared(prep); err != nil {
		t.Fatal(err)
	}
	dup := prep
	dup.Name = "b.json"
	if err := w.AddPrepared(dup); err != nil {
		t.Fatal(err)
	}
	dataC := bytes.Repeat([]byte(`{"id":2,"name":"buffered duplicate"}`+"\n"), 30)
	if err := w.Add("c.json", mt, int64(len(dataC)), bytes.NewReader(dataC)); err != nil {
		t.Fatal(err)
	}
	if err := w.Add("d.json", mt, int64(len(dataC)), bytes.NewReader(dataC)); err != nil {
		t.Fatal(err)
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	header := w.FinalHeader()
	if len(header) != HeaderSize {
		t.Fatalf("FinalHeader len = %d", len(header))
	}
	out := append([]byte(nil), stream.Bytes()...)
	copy(out[:HeaderSize], header)
	outPath := filepath.Join(t.TempDir(), "streamed-dedup.rmopk")
	if err := os.WriteFile(outPath, out, 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(outPath)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Entry{}
	for _, e := range idx.Entries {
		byName[e.Name] = e
	}
	if len(byName) != 4 {
		t.Fatalf("entries = %+v", byName)
	}
	a, b := byName["a.json"], byName["b.json"]
	if a.Offset != b.Offset || a.CompSize != b.CompSize || a.Method != b.Method {
		t.Fatalf("prepared duplicate did not share data: a=%+v b=%+v", a, b)
	}
	c, d := byName["c.json"], byName["d.json"]
	if c.Offset != d.Offset || c.CompSize != d.CompSize || c.Method != d.Method {
		t.Fatalf("buffered duplicate did not share data: c=%+v d=%+v", c, d)
	}
	// The unique entries must be contiguous after the first copy; b/d add no
	// bytes to the forwarded stream. Entries are sorted by name in the index.
	if c.Offset != a.Offset+a.CompSize {
		t.Fatalf("duplicate wrote extra data: a end=%d c offset=%d", a.Offset+a.CompSize, c.Offset)
	}
}
