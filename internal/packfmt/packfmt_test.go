package packfmt

import (
	"bytes"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestWriterRoundTripAndIndexParsing(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "game.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "all"})
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1700000000, 0)
	files := map[string]string{
		"www/data/a.json": "{\"name\":\"hero\"}",
		"www/index.html":  "<html><body>game</body></html>",
	}
	for name, body := range files {
		if err := w.Add(name, mt, int64(len(body)), bytes.NewBufferString(body)); err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	hdrBuf := make([]byte, HeaderSize)
	if _, err := io.ReadFull(f, hdrBuf); err != nil {
		t.Fatal(err)
	}
	h, err := ParseHeader(hdrBuf)
	if err != nil {
		t.Fatal(err)
	}
	if h.DictSize != 0 || h.IndexOffset < HeaderSize {
		t.Fatalf("unexpected header: %+v", h)
	}
	if _, err := f.Seek(-FooterSize, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	ftrBuf := make([]byte, FooterSize)
	if _, err := io.ReadFull(f, ftrBuf); err != nil {
		t.Fatal(err)
	}
	ftr, err := ParseFooter(ftrBuf)
	if err != nil {
		t.Fatal(err)
	}
	if ftr.IndexOffset != h.IndexOffset || ftr.IndexSize != h.IndexSize || ftr.IndexRaw != h.IndexRaw {
		t.Fatalf("footer mismatch: header=%+v footer=%+v", h, ftr)
	}

	storedIndex := make([]byte, h.IndexSize)
	if _, err := f.ReadAt(storedIndex, h.IndexOffset); err != nil {
		t.Fatal(err)
	}
	rawIndex := storedIndex
	if h.Flags&FlagIndexZstd != 0 {
		dec, err := zstd.NewReader(bytes.NewReader(storedIndex))
		if err != nil {
			t.Fatal(err)
		}
		rawIndex, err = io.ReadAll(dec)
		dec.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if int64(len(rawIndex)) != h.IndexRaw {
		t.Fatalf("raw index len = %d, want %d", len(rawIndex), h.IndexRaw)
	}
	idx, err := ParseIndexStream(bytes.NewReader(rawIndex), h.IndexRaw, HeaderSize+int64(h.DictSize), h.IndexOffset)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != len(files) {
		t.Fatalf("entries = %d, want %d", len(idx.Entries), len(files))
	}
	for name, body := range files {
		e, ok := idx.Lookup(name)
		if !ok || e.Size != int64(len(body)) {
			t.Fatalf("lookup %s = %+v ok=%v", name, e, ok)
		}
	}
	if _, ok := idx.Lookup("missing"); ok {
		t.Fatal("unexpected lookup of missing entry")
	}
	if _, err := ParseHeader(make([]byte, HeaderSize)); !errors.Is(err, ErrFormat) {
		t.Fatalf("zero header error = %v", err)
	}
}

func TestIndexLookupFallsBackToCaseInsensitiveMatch(t *testing.T) {
	idx := &Index{Entries: []Entry{
		{Name: "img/titles1/Book2.png_", Size: 123},
		{Name: "www/data/System.json", Size: 45},
	}}
	e, ok := idx.Lookup("img/titles1/Book2.png_")
	if !ok || e != &idx.Entries[0] {
		t.Fatalf("exact lookup = %+v ok=%v", e, ok)
	}
	e, ok = idx.Lookup("img/titles1/book2.png_")
	if !ok || e != &idx.Entries[0] {
		t.Fatalf("case-insensitive lookup = %+v ok=%v", e, ok)
	}
	if _, ok := idx.Lookup("img/titles1/missing.png_"); ok {
		t.Fatal("unexpected lookup of missing entry")
	}
}

func TestNormalizeEntryNameAndValidation(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"./www\\data/a.json", "www/data/a.json", true},
		{"a//b", "", false},
		{"../a", "", false},
		{"/abs", "", false},
		{"dir/", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeEntryName(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("NormalizeEntryName(%q) = %q,%v want %q,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if !ValidName("www/a.json") || ValidName("../evil") || ValidName("") {
		t.Fatal("ValidName contract broken")
	}
	if NormalizeCompress("store") != "none" || NormalizeCompress("zstd") != "all" || NormalizeCompress("bogus") != "" {
		t.Fatal("NormalizeCompress contract broken")
	}
	if got := EntryETag(&Entry{CRC32: 0x1234, Size: 9}); got != `W/"p-00001234-9"` {
		t.Fatalf("EntryETag = %q", got)
	}
	if got := DictEncoderLevel(0); got != zstd.SpeedFastest {
		t.Fatalf("DictEncoderLevel(0) = %v, want SpeedFastest", got)
	}
	if got := DictEncoderLevel(-3); got != zstd.SpeedFastest {
		t.Fatalf("DictEncoderLevel(-3) = %v, want SpeedFastest", got)
	}
	if got, want := DictEncoderLevel(9), zstd.EncoderLevelFromZstd(9); got != want {
		t.Fatalf("DictEncoderLevel(9) = %v, want %v", got, want)
	}
	if got, want := DictEncoderLevel(99), zstd.EncoderLevelFromZstd(22); got != want {
		t.Fatalf("DictEncoderLevel(99) = %v, want %v", got, want)
	}
}

func TestMaxEntryNameLengthRoundTrips(t *testing.T) {
	if MaxNameBytes != 65535 {
		t.Fatalf("MaxNameBytes = %d, want 65535 so uint16 nameLen cannot overflow", MaxNameBytes)
	}
	maxName := strings.Repeat("a", MaxNameBytes)
	if !ValidName(maxName) {
		t.Fatal("maximum-length name should be valid")
	}
	if ValidName(maxName + "a") {
		t.Fatal("name above uint16 limit must be rejected")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "maxname.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add(maxName+"a", time.Unix(1700000000, 0), 1, strings.NewReader("x")); err == nil {
		t.Fatal("Add accepted a name longer than MaxNameBytes")
	}
	if err := w.Add(maxName, time.Unix(1700000000, 0), 1, strings.NewReader("x")); err != nil {
		t.Fatalf("Add max name: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup(maxName)
	if !ok || e.Name != maxName {
		t.Fatalf("max-length name lookup failed: ok=%v len=%d", ok, len(e.Name))
	}
}

func loadTestPackIndex(path string) (*Index, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	hdr := make([]byte, HeaderSize)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return nil, err
	}
	h, err := ParseHeader(hdr)
	if err != nil {
		return nil, err
	}
	stored := make([]byte, h.IndexSize)
	if _, err := f.ReadAt(stored, h.IndexOffset); err != nil {
		return nil, err
	}
	raw := stored
	if h.Flags&FlagIndexZstd != 0 {
		dec, err := zstd.NewReader(bytes.NewReader(stored))
		if err != nil {
			return nil, err
		}
		raw, err = io.ReadAll(dec)
		dec.Close()
		if err != nil {
			return nil, err
		}
	}
	return ParseIndexStream(bytes.NewReader(raw), h.IndexRaw, HeaderSize+int64(h.DictSize), h.IndexOffset)
}

func TestWriterBufferedEntryValidatesDeclaredSize(t *testing.T) {
	out := filepath.Join(t.TempDir(), "size.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1700000000, 0)
	if err := w.Add("short.txt", mt, 3, strings.NewReader("ab")); err == nil {
		t.Fatal("Add accepted truncated entry")
	}
	if err := w.Add("long.txt", mt, 2, strings.NewReader("abc")); err == nil {
		t.Fatal("Add accepted oversized entry")
	}
	if err := w.Add("ok.txt", mt, 2, strings.NewReader("ab")); err != nil {
		t.Fatalf("Add valid entry: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := idx.Lookup("ok.txt"); !ok || len(idx.Entries) != 1 {
		t.Fatalf("entries = %+v", idx.Entries)
	}
}

func TestWriterPrepareEntryConcurrentAddPrepared(t *testing.T) {
	out := filepath.Join(t.TempDir(), "prepared.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	const count = 12
	prepared := make([]PreparedEntry, count)
	errs := make([]error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			enc, err := w.NewEntryEncoder()
			if err != nil {
				errs[i] = err
				return
			}
			defer enc.Close()
			name := filepath.ToSlash(filepath.Join("www", "data", "Map"+string(rune('A'+i))+".json"))
			body := []byte(strings.Repeat(`{"id":1,"name":"prepared entry","events":[1,2,3]}`+"\n", 200+i))
			prepared[i] = w.PrepareEntry(enc, name, time.Unix(1700000000, 0), body)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("prepare %d: %v", i, err)
		}
	}
	// Duplicate the first entry's content to exercise dedup on the prepared path.
	dupEnc, err := w.NewEntryEncoder()
	if err != nil {
		t.Fatal(err)
	}
	dup := w.PrepareEntry(dupEnc, "www/data/Dup.json", time.Unix(1700000000, 0), prepared[0].Data)
	dupEnc.Close()
	for i := range prepared {
		if err := w.AddPrepared(prepared[i]); err != nil {
			t.Fatalf("AddPrepared %d: %v", i, err)
		}
	}
	if err := w.AddPrepared(dup); err != nil {
		t.Fatalf("AddPrepared dup: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != count+1 {
		t.Fatalf("entries = %d, want %d", len(idx.Entries), count+1)
	}
	first, ok := idx.Lookup(prepared[0].Name)
	if !ok || first.Method != MethodZstd {
		t.Fatalf("first entry = %+v ok=%v", first, ok)
	}
	dupEntry, ok := idx.Lookup("www/data/Dup.json")
	if !ok || dupEntry.Offset != first.Offset || dupEntry.CompSize != first.CompSize {
		t.Fatalf("dup entry = %+v first=%+v", dupEntry, first)
	}
}

func TestChunkedZstdEntryRoundTripAndValidation(t *testing.T) {
	data := []byte(strings.Repeat(`{"id":1,"name":"chunked","events":[1,2,3,4,5]}`+"\n", 9000))
	out := filepath.Join(t.TempDir(), "chunked.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add("www/data/Big.json", time.Unix(1700000000, 0), int64(len(data)), strings.NewReader(string(data))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("www/data/Big.json")
	if !ok || e.Method != MethodZstd {
		t.Fatalf("entry = %+v ok=%v, want chunked zstd", e, ok)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	comp := make([]byte, e.CompSize)
	if _, err := f.ReadAt(comp, e.Offset); err != nil {
		t.Fatal(err)
	}
	if e.ChunkSize == 0 || len(e.Chunks) == 0 {
		t.Fatalf("chunk metadata missing: %+v", e)
	}
	cr, err := NewChunkedReader(bytes.NewReader(comp), e.Chunks, e.ChunkSize, e.Size, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(cr)
	cr.Close()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("decoded chunked len=%d err=%v", len(got), err)
	}
	if _, err := NewChunkedReader(bytes.NewReader(comp), nil, e.ChunkSize, e.Size, nil); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("empty chunk table error = %v", err)
	}
	bad := append([]byte(nil), comp...)
	bad[0] ^= 0xff
	if cr, err := NewChunkedReader(bytes.NewReader(bad), e.Chunks, e.ChunkSize, e.Size, nil); err == nil {
		_, err = io.ReadAll(cr)
		cr.Close()
		if !errors.Is(err, ErrCorrupt) {
			t.Fatalf("corrupt frame error = %v", err)
		}
	}
	badChunks := append([]uint32(nil), e.Chunks...)
	badChunks[0] = 0
	if _, err := NewChunkedReader(bytes.NewReader(comp), badChunks, e.ChunkSize, e.Size, nil); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("bad chunk table error = %v", err)
	}
}

func TestWriterCustomChunkSize(t *testing.T) {
	out := filepath.Join(t.TempDir(), "chunk-size.rmopk")
	const chunk = 64 << 10
	w, err := NewWriter(out, WriteOptions{Compress: "all", ChunkSize: chunk})
	if err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("chunk size test payload line\n", 8000)
	if err := w.Add("big.txt", time.Unix(1700000000, 0), int64(len(data)), strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("big.txt")
	if !ok || e.Method != MethodZstd {
		t.Fatalf("entry = %+v ok=%v", e, ok)
	}
	wantCount := int((e.Size + chunk - 1) / chunk)
	if e.ChunkSize != chunk || len(e.Chunks) != wantCount {
		t.Fatalf("chunk metadata = size %d count %d, want size=%d count=%d", e.ChunkSize, len(e.Chunks), chunk, wantCount)
	}
}

func TestWriterCompressionLevel(t *testing.T) {
	if NormalizeLevel(0) != 0 || NormalizeLevel(99) != 22 || NormalizeLevel(-1) != 0 {
		t.Fatal("NormalizeLevel contract broken")
	}
	out := filepath.Join(t.TempDir(), "level.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto", Level: 9})
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat(`{"id":1,"text":"compression level test"}`, 200)
	if err := w.Add("www/data/a.json", time.Unix(1700000000, 0), int64(len(body)), strings.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("www/data/a.json")
	if !ok || e.Method != MethodZstd {
		t.Fatalf("entry = %+v ok=%v", e, ok)
	}
}

func TestPrepareEntrySkipsCompressionForCommittedDuplicate(t *testing.T) {
	out := filepath.Join(t.TempDir(), "dedup-prepare.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := w.NewEntryEncoder()
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	data := []byte(strings.Repeat(`{"id":1,"name":"duplicate","note":"compressible payload"}`, 400))
	mt := time.Unix(1700000000, 0)
	first := w.PrepareEntry(enc, "a.json", mt, data)
	if first.Method != MethodZstd {
		t.Fatalf("first method = %d, want zstd", first.Method)
	}
	if err := w.AddPrepared(first); err != nil {
		t.Fatal(err)
	}
	second := w.PrepareEntry(enc, "b.json", mt, data)
	if second.Method != MethodStore || second.Compressed != nil {
		t.Fatalf("duplicate PrepareEntry should skip compression: method=%d comp=%d", second.Method, len(second.Compressed))
	}
	if err := w.AddPrepared(second); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := idx.Lookup("a.json")
	b, _ := idx.Lookup("b.json")
	if a == nil || b == nil || a.Method != MethodZstd || b.Method != MethodZstd || a.Offset != b.Offset || a.CompSize != b.CompSize {
		t.Fatalf("dedup entries a=%+v b=%+v", a, b)
	}
}

func TestWriterAutoChunkSizeByEntrySize(t *testing.T) {
	out := filepath.Join(t.TempDir(), "auto-chunk.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "all"})
	if err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("auto chunk payload line\n", 30000) // ~750 KiB
	if err := w.Add("auto.txt", time.Unix(1700000000, 0), int64(len(data)), strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("auto.txt")
	if !ok || e.Method != MethodZstd {
		t.Fatalf("entry = %+v ok=%v", e, ok)
	}
	if e.ChunkSize != 64<<10 {
		t.Fatalf("auto chunk size = %d, want 64 KiB for ~750 KiB entry", e.ChunkSize)
	}
}

func TestIndexEntryIndicesByOffset(t *testing.T) {
	idx := &Index{Entries: []Entry{
		{Name: "c", Offset: 300, Size: 1, CompSize: 1},
		{Name: "a", Offset: 100, Size: 1, CompSize: 1},
		{Name: "b", Offset: 200, Size: 1, CompSize: 1},
	}}
	got := idx.EntryIndicesByOffset(150, 301)
	if len(got) != 2 || idx.Entries[got[0]].Name != "b" || idx.Entries[got[1]].Name != "c" {
		t.Fatalf("offset range = %v", got)
	}
	if got := idx.EntryIndicesByOffset(400, 500); len(got) != 0 {
		t.Fatalf("empty range = %v", got)
	}
}

func TestPrepareEntrySharesInFlightCompression(t *testing.T) {
	out := filepath.Join(t.TempDir(), "shared-prep.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	enc, err := w.NewEntryEncoder()
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	data := []byte(strings.Repeat(`{"name":"shared","text":"in-flight duplicate"}`, 200))
	crc := crc32.ChecksumIEEE(data)
	sharedComp := []byte("already-compressed")
	fut := &prepFuture{
		done: make(chan struct{}), refs: 1,
		result: PreparedEntry{
			Name: "orig", Size: int64(len(data)), CRC32: crc,
			Method: MethodZstd, Data: data, Compressed: sharedComp,
			ChunkSize: 64 << 10, Chunks: []uint32{uint32(len(sharedComp))},
		},
	}
	w.prepMu.Lock()
	w.prepMap = map[packDedupKey]*prepFuture{{size: int64(len(data)), crc: crc}: fut}
	w.prepMu.Unlock()
	done := make(chan PreparedEntry, 1)
	go func() {
		done <- w.PrepareEntry(enc, "dup", time.Unix(1700000000, 0), data)
	}()
	// Give the waiter time to register on the pending future.
	time.Sleep(10 * time.Millisecond)
	w.prepMu.Lock()
	waiting := fut.refs
	w.prepMu.Unlock()
	if waiting != 2 {
		t.Fatalf("pending future refs = %d, want 2", waiting)
	}
	close(fut.done)
	got := <-done
	if got.Method != MethodZstd || len(got.Compressed) != len(sharedComp) || &got.Compressed[0] != &sharedComp[0] {
		t.Fatalf("duplicate did not reuse in-flight result: %+v", got)
	}
	if !bytes.Equal(got.Data, data) {
		t.Fatal("duplicate Data mismatch")
	}
}

func TestIndexChunkFieldsOnlyForZstd(t *testing.T) {
	store := Entry{Name: "a", Method: MethodStore, Offset: 64, CompSize: 3, Size: 3}
	zstdEntry := Entry{
		Name: "b", Method: MethodZstd, Offset: 67, CompSize: 30, Size: 200,
		ChunkSize: 100, Chunks: []uint32{14, 16},
	}
	raw := EncodeIndex([]Entry{store, zstdEntry})
	// 4-byte count + store entry (2+1+38) + zstd entry (2+1+38 + chunkSize4 + 2*chunk4).
	want := 4 + (2 + 1 + 38) + (2 + 1 + 38 + 4 + 8)
	if len(raw) != want {
		t.Fatalf("raw index len = %d, want %d (store entries must not carry chunk fields)", len(raw), want)
	}
	idx, err := ParseIndexStream(bytes.NewReader(raw), int64(len(raw)), 64, 1000)
	if err != nil {
		t.Fatal(err)
	}
	gotStore, _ := idx.Lookup("a")
	gotZstd, _ := idx.Lookup("b")
	if gotStore == nil || len(gotStore.Chunks) != 0 || gotStore.ChunkSize != 0 {
		t.Fatalf("store entry = %+v", gotStore)
	}
	if gotZstd == nil || gotZstd.ChunkSize != 100 || len(gotZstd.Chunks) != 2 || gotZstd.Chunks[0] != 14 || gotZstd.Chunks[1] != 16 {
		t.Fatalf("zstd entry = %+v", gotZstd)
	}
	// Malformed: zstd flag missing / wrong chunk count derived from size.
	bad := append([]byte(nil), raw...)
	// Locate the zstd entry's flags byte: 4 + 41 + 2(nameLen)+1(name)+1(method) = 49? compute offset
	// Header: count(4) + store(2+1+38=41) + nameLen(2) + name(1) + method(1) + flags(1)
	flagsOff := 4 + 41 + 2 + 1 + 1
	bad[flagsOff] = 0
	if _, err := ParseIndexStream(bytes.NewReader(bad), int64(len(bad)), 64, 1000); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("missing chunk flag error = %v", err)
	}
}

func TestChunkedReaderRejectsOversizedChunkSize(t *testing.T) {
	if _, err := NewChunkedReader(bytes.NewReader(nil), []uint32{1}, maxZstdChunkSize+1, 1024, nil); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("oversized chunk size error = %v, want ErrCorrupt", err)
	}
}

func TestWriterAutoLargeEntrySkipsSpool(t *testing.T) {
	out := filepath.Join(t.TempDir(), "auto-large.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("auto mode large compressible entry line\n"), 150000)
	if int64(len(body)) <= packFastPathMaxBytes {
		t.Fatalf("test payload too small: %d", len(body))
	}
	if err := w.Add("www/data/big.js", time.Unix(1700000000, 0), int64(len(body)), bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	if w.spoolPath != "" {
		t.Fatal("auto mode large compressible entry unexpectedly used the spool")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("www/data/big.js")
	if !ok || e.Method != MethodZstd || e.Size != int64(len(body)) || e.CRC32 != crc32.ChecksumIEEE(body) {
		t.Fatalf("entry = %+v ok=%v", e, ok)
	}
}

func TestCompressDataReusesProbeCompression(t *testing.T) {
	enc, err := zstd.NewWriter(io.Discard, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	w := &Writer{opts: WriteOptions{Compress: "all"}}
	cases := []struct {
		name      string
		size      int
		wantCalls int
	}{
		{"wholeSingleChunk", 16 << 10, 1},
		{"singleChunkOverProbe", 100 << 10, 1},
		{"probeIsFirstChunk", 300 << 10, 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			line := `{"id":1,"name":"compressible probe reuse","text":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}` + "\n"
			for buf.Len() < tc.size {
				buf.WriteString(line)
			}
			data := []byte(buf.String())[:tc.size]
			calls := 0
			encode := func(src, dst []byte) []byte {
				calls++
				return enc.EncodeAll(src, dst)
			}
			method, out, chunkSize, chunks := w.compressDataWith("www/data/Map001.json", data, encode)
			if method != MethodZstd {
				t.Fatalf("method = %d, want zstd", method)
			}
			if calls != tc.wantCalls {
				t.Fatalf("encode calls = %d, want %d", calls, tc.wantCalls)
			}
			cr, err := NewChunkedReader(bytes.NewReader(out), chunks, chunkSize, int64(len(data)), nil)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := io.ReadAll(cr)
			if err != nil {
				t.Fatal(err)
			}
			cr.Close()
			if !bytes.Equal(decoded, data) {
				t.Fatalf("decoded data mismatch (len %d vs %d)", len(decoded), len(data))
			}
			total := 0
			for _, c := range chunks {
				total += int(c)
			}
			if total != len(out) {
				t.Fatalf("chunk sizes sum = %d, want %d", total, len(out))
			}
		})
	}
}
