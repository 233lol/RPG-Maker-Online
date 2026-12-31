package packfmt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type unseekableReader struct {
	io.Reader
}

type failingReader struct {
	after int
	err   error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.after <= 0 {
		return 0, r.err
	}
	if len(p) > r.after {
		p = p[:r.after]
	}
	n := len(p)
	r.after -= n
	return n, nil
}

func TestValidNameAndNormalizeEdgeCases(t *testing.T) {
	invalid := []string{
		"", "/abs", "dir/", "a\\b", "a\x00b", ".", "..", "a//b", "a/./b", "a/../b", "a/",
		string([]byte{0xff, 0xfe}),
		strings.Repeat("a", MaxNameBytes+1),
	}
	for _, name := range invalid {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true, want false", name)
		}
	}
	if !ValidName("a/b/c.txt") || !ValidName(strings.Repeat("a", MaxNameBytes)) {
		t.Fatal("ValidName rejected valid names")
	}
	normCases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", false},
		{"./", "", false},
		{"a\x00b", "", false},
		{"\xff", "", false},
		{`.\a\b`, "a/b", true},
		{`./www\js\a.js`, "www/js/a.js", true},
		{"a/b", "a/b", true},
	}
	for _, tc := range normCases {
		got, ok := NormalizeEntryName(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("NormalizeEntryName(%q) = %q,%v want %q,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestHeaderFooterValidation(t *testing.T) {
	validHeader := Header{
		Version: FormatVersion, Flags: FlagIndexZstd, IndexOffset: 128,
		IndexSize: 10, IndexRaw: 20, IndexCRC: 123, DictSize: 4, DictCRC: 7,
	}
	buf := EncodeHeader(validHeader)
	got, err := ParseHeader(buf)
	if err != nil || got != validHeader {
		t.Fatalf("ParseHeader roundtrip = %+v, %v", got, err)
	}
	mutations := []struct {
		name string
		edit func([]byte)
		want error
	}{
		{"bad magic", func(b []byte) { b[0] = 'X' }, ErrFormat},
		{"bad version", func(b []byte) { binary.LittleEndian.PutUint32(b[8:], 2) }, ErrFormat},
		{"bad flags", func(b []byte) { binary.LittleEndian.PutUint32(b[12:], 2) }, ErrFormat},
		{"padding", func(b []byte) { b[HeaderSize-1] = 1 }, ErrCorrupt},
		{"dict too big", func(b []byte) { binary.LittleEndian.PutUint32(b[44:], MaxDictionaryBytes+1) }, ErrCorrupt},
		{"zero index size", func(b []byte) { binary.LittleEndian.PutUint64(b[24:], 0) }, ErrCorrupt},
		{"zero index raw", func(b []byte) { binary.LittleEndian.PutUint64(b[32:], 0) }, ErrCorrupt},
		{"index too big", func(b []byte) { binary.LittleEndian.PutUint64(b[24:], MaxIndexBytes+1) }, ErrCorrupt},
		{"offset overflow", func(b []byte) {
			binary.LittleEndian.PutUint64(b[16:], 1<<62)
			binary.LittleEndian.PutUint64(b[24:], 2)
		}, ErrCorrupt},
		{"offset before data", func(b []byte) { binary.LittleEndian.PutUint64(b[16:], HeaderSize+3) }, ErrCorrupt},
	}
	for _, tc := range mutations {
		b := append([]byte(nil), buf...)
		tc.edit(b)
		if _, err := ParseHeader(b); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := ParseHeader(make([]byte, HeaderSize-1)); !errors.Is(err, ErrFormat) {
		t.Fatalf("short header error = %v", err)
	}

	validFooter := Footer{
		Version: FormatVersion, Flags: FlagIndexZstd, IndexOffset: 100,
		IndexSize: 10, IndexRaw: 20, IndexCRC: 55,
	}
	fbuf := EncodeFooter(validFooter)
	fgot, err := ParseFooter(fbuf)
	if err != nil || fgot != validFooter {
		t.Fatalf("ParseFooter roundtrip = %+v, %v", fgot, err)
	}
	footerMutations := []struct {
		name string
		edit func([]byte)
		want error
	}{
		{"bad magic", func(b []byte) { b[0] = 'X' }, ErrFormat},
		{"bad version", func(b []byte) { binary.LittleEndian.PutUint32(b[8:], 9) }, ErrFormat},
		{"bad flags", func(b []byte) { binary.LittleEndian.PutUint32(b[12:], 4) }, ErrFormat},
		{"offset before header", func(b []byte) { binary.LittleEndian.PutUint64(b[16:], HeaderSize-1) }, ErrCorrupt},
		{"zero index size", func(b []byte) { binary.LittleEndian.PutUint64(b[24:], 0) }, ErrCorrupt},
		{"zero index raw", func(b []byte) { binary.LittleEndian.PutUint64(b[32:], 0) }, ErrCorrupt},
		{"index raw too big", func(b []byte) { binary.LittleEndian.PutUint64(b[32:], MaxIndexBytes+1) }, ErrCorrupt},
		{"index size too big", func(b []byte) { binary.LittleEndian.PutUint64(b[24:], MaxIndexBytes+1) }, ErrCorrupt},
	}
	for _, tc := range footerMutations {
		b := append([]byte(nil), fbuf...)
		tc.edit(b)
		if _, err := ParseFooter(b); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := ParseFooter(make([]byte, FooterSize+1)); !errors.Is(err, ErrFormat) {
		t.Fatalf("long footer error = %v", err)
	}
}

func TestParseIndexErrors(t *testing.T) {
	validStore := EncodeIndex([]Entry{{Name: "a", Method: MethodStore, Offset: HeaderSize, CompSize: 1, Size: 1}})
	if _, err := ParseIndex(validStore, HeaderSize, 1000); err != nil {
		t.Fatalf("ParseIndex valid: %v", err)
	}
	if _, err := ParseIndexStream(bytes.NewReader(nil), 0, HeaderSize, 100); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("zero raw size error = %v", err)
	}
	if _, err := ParseIndexStream(bytes.NewReader(nil), MaxIndexBytes+1, HeaderSize, 100); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("oversized raw error = %v", err)
	}
	if _, err := ParseIndexStream(bytes.NewReader(nil), 4, HeaderSize-1, 100); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("bad dataStart error = %v", err)
	}
	if _, err := ParseIndexStream(bytes.NewReader(nil), 4, 100, 99); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("bad dataLimit error = %v", err)
	}
	boom := errors.New("boom")
	if _, err := ParseIndexStream(&failingReader{err: boom}, 4, HeaderSize, 100); !errors.Is(err, boom) {
		t.Fatalf("reader error = %v", err)
	}
	if _, err := ParseIndexStream(bytes.NewReader([]byte{1, 2}), 4, HeaderSize, 100); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated count error = %v", err)
	}
	tooMany := make([]byte, 4)
	binary.LittleEndian.PutUint32(tooMany, MaxEntries+1)
	if _, err := ParseIndexStream(bytes.NewReader(tooMany), 4, HeaderSize, 100); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("too many entries error = %v", err)
	}
	capCheck := make([]byte, 4+40)
	binary.LittleEndian.PutUint32(capCheck, 2)
	if _, err := ParseIndexStream(bytes.NewReader(capCheck), int64(len(capCheck)), HeaderSize, 100); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("entry capacity error = %v", err)
	}
	// Malformed raw entries built from a valid encoding.
	mutate := func(edit func([]byte)) []byte {
		b := append([]byte(nil), validStore...)
		edit(b)
		return b
	}
	cases := []struct {
		name string
		raw  []byte
	}{
		{"zero name length", mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[4:], 0) })},
		{"invalid name", EncodeIndex([]Entry{{Name: ".", Method: MethodStore, Offset: HeaderSize, CompSize: 1, Size: 1}})},
		{"invalid method", mutate(func(b []byte) { b[7] = 7 })},
		{"invalid flags", mutate(func(b []byte) { b[8] = 2 })},
		{"offset before data", mutate(func(b []byte) { binary.LittleEndian.PutUint64(b[9:], HeaderSize-1) })},
		{"comp size negative", mutate(func(b []byte) { binary.LittleEndian.PutUint64(b[17:], ^uint64(0)) })},
		{"entry out of range", mutate(func(b []byte) { binary.LittleEndian.PutUint64(b[17:], 1000) })},
		{"store with flags", mutate(func(b []byte) { b[8] = entryFlagChunked })},
		{"store size mismatch", mutate(func(b []byte) { binary.LittleEndian.PutUint64(b[25:], 2) })},
	}
	for _, tc := range cases {
		if _, err := ParseIndexStream(bytes.NewReader(tc.raw), int64(len(tc.raw)), HeaderSize, 1000); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: err = %v, want ErrCorrupt", tc.name, err)
		}
	}
	// Truncated name/fixed sections.
	truncated := validStore[:6]
	if _, err := ParseIndexStream(bytes.NewReader(truncated), 10, HeaderSize, 1000); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated name error = %v", err)
	}
	truncatedFixed := append([]byte(nil), validStore[:8]...)
	if _, err := ParseIndexStream(bytes.NewReader(truncatedFixed), 12, HeaderSize, 1000); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated fixed error = %v", err)
	}
	// Trailing unused bytes in the declared index size.
	trailing := append(append([]byte(nil), validStore...), 0)
	if _, err := ParseIndexStream(bytes.NewReader(trailing), int64(len(trailing)), HeaderSize, 1000); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("trailing index data error = %v", err)
	}
	// Duplicate entry names.
	dup := EncodeIndex([]Entry{
		{Name: "dup", Method: MethodStore, Offset: HeaderSize, CompSize: 1, Size: 1},
		{Name: "dup", Method: MethodStore, Offset: HeaderSize, CompSize: 1, Size: 1},
	})
	if _, err := ParseIndexStream(bytes.NewReader(dup), int64(len(dup)), HeaderSize, 1000); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("duplicate name error = %v", err)
	}

	zstdEntry := func(size int64, chunkSize uint32, chunks []uint32, compSize int64) []byte {
		return EncodeIndex([]Entry{{
			Name: "z", Method: MethodZstd, Offset: HeaderSize, CompSize: compSize, Size: size,
			ChunkSize: chunkSize, Chunks: chunks,
		}})
	}
	zstdCases := []struct {
		name string
		raw  []byte
	}{
		{"zstd missing flag", mutateZstdFlags(zstdEntry(10, 10, []uint32{2}, 2))},
		{"zstd zero size", zstdEntry(0, 10, []uint32{2}, 2)},
		{"zstd zero chunk size", zstdEntry(10, 0, []uint32{2}, 2)},
		{"zstd chunk size too big", zstdEntry(10, 1<<30+1, []uint32{2}, 2)},
		{"zstd too many chunks", zstdEntry(maxChunkCount+1, 1, nil, 2)},
		{"zstd chunk table truncated", zstdEntry(2, 1, nil, 2)},
		{"zstd chunk size zero", zstdEntry(10, 10, []uint32{0}, 2)},
		{"zstd chunk sum overflow", zstdEntry(20, 10, []uint32{2, 1}, 2)},
		{"zstd chunk sum mismatch", zstdEntry(10, 10, []uint32{1}, 2)},
	}
	for _, tc := range zstdCases {
		if _, err := ParseIndexStream(bytes.NewReader(tc.raw), int64(len(tc.raw)), HeaderSize, 100000); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: err = %v, want ErrCorrupt", tc.name, err)
		}
	}
}

func mutateZstdFlags(raw []byte) []byte {
	// name "z": count(4)+nlen(2)+name(1)+method(1)+flags(1)
	raw[8] = 0
	return raw
}

func TestWriterCreationAndAbort(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewWriter(filepath.Join(dir, "x.rmopk"), WriteOptions{Compress: "bogus"}); err == nil {
		t.Fatal("invalid compression mode accepted")
	}
	if _, err := NewWriter(filepath.Join(dir, "x.rmopk"), WriteOptions{Compress: "auto", Dict: make([]byte, MaxDictionaryBytes+1)}); err == nil {
		t.Fatal("oversized dictionary accepted")
	}
	if _, err := NewWriter("   ", WriteOptions{Compress: "auto"}); err == nil {
		t.Fatal("blank output path accepted")
	}
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWriter(filepath.Join(blocker, "out.rmopk"), WriteOptions{Compress: "auto"}); err == nil {
		t.Fatal("writer created inside a non-directory path")
	}
	var nilWriter *Writer
	nilWriter.Abort()

	out := filepath.Join(dir, "abort.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	tmpPath := w.TmpPath
	if _, err := os.Stat(tmpPath); err != nil {
		t.Fatalf("temp file missing: %v", err)
	}
	w.Abort()
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("abort left temp file: %v", err)
	}
	w.Abort() // idempotent
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("aborted writer produced output: %v", err)
	}
}

func TestWriterStreamingLargeEntriesDedupAndSpool(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "large.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "all", ChunkSize: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1700000000, 0)
	bigText := strings.Repeat("large compressible entry line for spool reuse\n", 120000) // > 4 MiB
	if len(bigText) <= packFastPathMaxBytes {
		t.Fatalf("test payload too small: %d", len(bigText))
	}
	var progressCalls int
	w.Progress = func(files int, bytes int64) { progressCalls++ }
	if err := w.Add("www/data/big.js", mt, int64(len(bigText)), unseekableReader{strings.NewReader(bigText)}); err != nil {
		t.Fatalf("add big compressible: %v", err)
	}
	if w.spoolPath == "" {
		t.Fatal("expected streaming compression to create a spool file")
	}
	spoolPath := w.spoolPath
	// Same content again exercises spool reuse/truncate and streaming dedup.
	if err := w.Add("www/data/big2.js", mt, int64(len(bigText)), unseekableReader{strings.NewReader(bigText)}); err != nil {
		t.Fatalf("add duplicate big compressible: %v", err)
	}
	// Precompressed magic skips compression but still uses the streaming writer.
	pre := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1, 2, 3, 4}, (4<<20)/4+16)...)
	if err := w.Add("www/img/big.png", mt, int64(len(pre)), bytes.NewReader(pre)); err != nil {
		t.Fatalf("add precompressed large: %v", err)
	}
	// Unknown size (-1) with small content uses the streaming store path.
	if err := w.Add("www/data/unknown.bin", mt, -1, strings.NewReader("streamed unknown size")); err != nil {
		t.Fatalf("add unknown size: %v", err)
	}
	// A large compressible entry whose tail is random is not worthwhile overall.
	mixed := make([]byte, 4<<20+4096)
	x := uint32(123456789)
	for i := 64 << 10; i < len(mixed); i++ {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		mixed[i] = byte(x)
	}
	if err := w.Add("www/data/mixed.bin", mt, int64(len(mixed)), bytes.NewReader(mixed)); err != nil {
		t.Fatalf("add mixed large: %v", err)
	}
	if progressCalls != 5 {
		t.Fatalf("progress calls = %d, want 5", progressCalls)
	}
	if err := w.Add("www/data/big.js", mt, 1, strings.NewReader("x")); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if err := w.Add("../bad.js", mt, 1, strings.NewReader("x")); err == nil {
		t.Fatal("invalid name accepted")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spoolPath); !os.IsNotExist(err) {
		t.Fatalf("close left spool file: %v", err)
	}
	if err := w.Add("late.txt", mt, 1, strings.NewReader("x")); err == nil {
		t.Fatal("Add after Close accepted")
	}
	if err := w.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	e1, _ := idx.Lookup("www/data/big.js")
	e2, _ := idx.Lookup("www/data/big2.js")
	if e1 == nil || e2 == nil || e1.Method != MethodZstd || e2.Method != MethodZstd {
		t.Fatalf("big entries = %+v / %+v", e1, e2)
	}
	if e1.Offset != e2.Offset || e1.CompSize != e2.CompSize {
		t.Fatalf("large duplicate was not shared: %+v vs %+v", e1, e2)
	}
	png, _ := idx.Lookup("www/img/big.png")
	if png == nil || png.Method != MethodStore || png.Size != int64(len(pre)) {
		t.Fatalf("precompressed large entry = %+v", png)
	}
	unknown, _ := idx.Lookup("www/data/unknown.bin")
	if unknown == nil || unknown.Method != MethodStore || unknown.Size != int64(len("streamed unknown size")) {
		t.Fatalf("unknown-size entry = %+v", unknown)
	}
	mixedEntry, _ := idx.Lookup("www/data/mixed.bin")
	if mixedEntry == nil || mixedEntry.Method != MethodStore || mixedEntry.Size != int64(len(mixed)) {
		t.Fatalf("mixed entry = %+v", mixedEntry)
	}
}

func TestWriterSeekableLargeStreamingSinglePass(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "seekable.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "all", ChunkSize: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1700000000, 0)
	bigText := strings.Repeat("seekable large compressible entry line\n", 120000)
	if len(bigText) <= packFastPathMaxBytes {
		t.Fatalf("test payload too small: %d", len(bigText))
	}
	if err := w.Add("www/data/big.js", mt, int64(len(bigText)), strings.NewReader(bigText)); err != nil {
		t.Fatalf("add seekable compressible: %v", err)
	}
	if w.spoolPath != "" {
		t.Fatal("seekable compressible entry unexpectedly used a spool file")
	}
	if err := w.Add("www/data/big2.js", mt, int64(len(bigText)), strings.NewReader(bigText)); err != nil {
		t.Fatalf("add seekable duplicate: %v", err)
	}
	mixed := make([]byte, 4<<20+4096)
	for i := 0; i < 64<<10; i++ {
		mixed[i] = 'a'
	}
	x := uint32(123456789)
	for i := 64 << 10; i < len(mixed); i++ {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		mixed[i] = byte(x)
	}
	if err := w.Add("www/data/mixed.bin", mt, int64(len(mixed)), bytes.NewReader(mixed)); err != nil {
		t.Fatalf("add seekable mixed fallback: %v", err)
	}
	if w.spoolPath != "" {
		t.Fatal("seekable fallback entry unexpectedly used a spool file")
	}
	tail := []byte("tail entry after fallback")
	if err := w.Add("www/data/tail.txt", mt, int64(len(tail)), bytes.NewReader(tail)); err != nil {
		t.Fatalf("add tail: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	e1, _ := idx.Lookup("www/data/big.js")
	e2, _ := idx.Lookup("www/data/big2.js")
	if e1 == nil || e2 == nil || e1.Method != MethodZstd || e2.Method != MethodZstd ||
		e1.Size != int64(len(bigText)) || e1.CRC32 != crc32.ChecksumIEEE([]byte(bigText)) {
		t.Fatalf("seekable big entries = %+v / %+v", e1, e2)
	}
	if e1.Offset != e2.Offset || e1.CompSize != e2.CompSize {
		t.Fatalf("seekable duplicate was not shared: %+v vs %+v", e1, e2)
	}
	mixedEntry, _ := idx.Lookup("www/data/mixed.bin")
	if mixedEntry == nil || mixedEntry.Method != MethodStore || mixedEntry.Size != int64(len(mixed)) ||
		mixedEntry.CRC32 != crc32.ChecksumIEEE(mixed) {
		t.Fatalf("seekable mixed fallback entry = %+v", mixedEntry)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw[mixedEntry.Offset:mixedEntry.Offset+mixedEntry.CompSize], mixed) {
		t.Fatal("seekable fallback stored bytes mismatch")
	}
	tailEntry, _ := idx.Lookup("www/data/tail.txt")
	if tailEntry == nil || tailEntry.Method != MethodStore || tailEntry.Offset != mixedEntry.Offset+mixedEntry.CompSize {
		t.Fatalf("tail entry after fallback = %+v (mixed=%+v)", tailEntry, mixedEntry)
	}
	if !bytes.Equal(raw[tailEntry.Offset:tailEntry.Offset+tailEntry.CompSize], tail) {
		t.Fatal("tail entry bytes mismatch")
	}
}

func TestWriterStreamingErrorsAndAbortRemovesSpool(t *testing.T) {
	dir := t.TempDir()
	mt := time.Unix(1700000000, 0)

	// Reader error during the streaming head read.
	w, err := NewWriter(filepath.Join(dir, "head-err.rmopk"), WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("read boom")
	if err := w.Add("big.txt", mt, int64(packFastPathMaxBytes+10), &failingReader{after: 10, err: boom}); !errors.Is(err, boom) {
		t.Fatalf("streaming head read error = %v", err)
	}
	w.Abort()

	// Size mismatch while decompressing large streamed input (short and long).
	w, err = NewWriter(filepath.Join(dir, "short.rmopk"), WriteOptions{Compress: "all"})
	if err != nil {
		t.Fatal(err)
	}
	size := int64(packFastPathMaxBytes + 1024)
	short := bytes.Repeat([]byte("a"), int(size/2))
	if err := w.Add("short.txt", mt, size, bytes.NewReader(short)); err == nil {
		t.Fatal("short streamed entry accepted")
	}
	// Reader error inside chunk copy.
	errAfter := int64(64<<10 + 32)
	if err := w.Add("reader-err.txt", mt, size, &failingReader{after: int(errAfter), err: boom}); !errors.Is(err, boom) {
		t.Fatalf("streamed chunk read error = %v", err)
	}
	if w.spoolPath != "" {
		spoolPath := w.spoolPath
		w.Abort()
		if _, err := os.Stat(spoolPath); !os.IsNotExist(err) {
			t.Fatalf("abort left spool file: %v", err)
		}
	} else {
		w.Abort()
	}

	w, err = NewWriter(filepath.Join(dir, "long.rmopk"), WriteOptions{Compress: "all"})
	if err != nil {
		t.Fatal(err)
	}
	long := bytes.Repeat([]byte("b"), int(size)+10)
	if err := w.Add("long.txt", mt, size, bytes.NewReader(long)); err == nil {
		t.Fatal("oversized streamed entry accepted")
	}
	w.Abort()

	// Fast-path reader error and size errors.
	w, err = NewWriter(filepath.Join(dir, "fast-err.rmopk"), WriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add("fast.txt", mt, 100, &failingReader{after: 5, err: boom}); !errors.Is(err, boom) {
		t.Fatalf("fast path read error = %v", err)
	}
	w.Abort()
}

func TestAddPreparedValidationAndFallback(t *testing.T) {
	out := filepath.Join(t.TempDir(), "prepared-errors.rmopk")
	w, err := NewWriter(out, WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1700000000, 0)
	data := []byte("simple stored payload")
	crc := entryCRC(data)
	if err := w.AddPrepared(PreparedEntry{Name: "../bad", ModTime: mt, Size: int64(len(data)), CRC32: crc, Method: MethodStore, Data: data}); err == nil {
		t.Fatal("invalid prepared name accepted")
	}
	if err := w.AddPrepared(PreparedEntry{Name: "bad-size.txt", ModTime: mt, Size: 3, CRC32: crc, Method: MethodStore, Data: data}); err == nil {
		t.Fatal("prepared size mismatch accepted")
	}
	if err := w.AddPrepared(PreparedEntry{Name: "bad-method.txt", ModTime: mt, Size: int64(len(data)), CRC32: crc, Method: 9, Data: data}); err == nil {
		t.Fatal("invalid prepared method accepted")
	}
	if err := w.AddPrepared(PreparedEntry{Name: "stored.txt", ModTime: mt, Size: int64(len(data)), CRC32: crc, Method: MethodStore, Data: data}); err != nil {
		t.Fatalf("add prepared stored: %v", err)
	}
	if err := w.AddPrepared(PreparedEntry{Name: "stored.txt", ModTime: mt, Size: int64(len(data)), CRC32: crc, Method: MethodStore, Data: data}); err == nil {
		t.Fatal("duplicate prepared entry accepted")
	}
	// MethodZstd without usable compressed data falls back to store.
	if err := w.AddPrepared(PreparedEntry{Name: "fallback.txt", ModTime: mt, Size: int64(len(data)), CRC32: crc, Method: MethodZstd, Data: data}); err != nil {
		t.Fatalf("add prepared zstd fallback: %v", err)
	}
	// Compression not worthwhile also falls back to store.
	if err := w.AddPrepared(PreparedEntry{
		Name: "fallback2.txt", ModTime: mt, Size: int64(len(data)), CRC32: crc,
		Method: MethodZstd, Data: data, Compressed: []byte("tiny"), Chunks: []uint32{4}, ChunkSize: 100,
	}); err != nil {
		t.Fatalf("add prepared not worthwhile: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.AddPrepared(PreparedEntry{Name: "late.txt", ModTime: mt, Size: 0, Method: MethodStore}); err == nil {
		t.Fatal("AddPrepared after Close accepted")
	}
	idx, err := loadTestPackIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stored.txt", "fallback.txt", "fallback2.txt"} {
		e, ok := idx.Lookup(name)
		if !ok || e.Method != MethodStore || e.Size != int64(len(data)) {
			t.Fatalf("%s = %+v ok=%v", name, e, ok)
		}
	}
}

// entryCRC avoids importing hash/crc32 in the test file's public surface.
func entryCRC(data []byte) uint32 {
	var crc uint32
	for _, b := range data {
		crc ^= uint32(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xedb88320
			} else {
				crc >>= 1
			}
		}
	}
	return ^crc
}

func TestChunkHelpersAndHeuristics(t *testing.T) {
	if got := ChunkUncompressedLen(100, 30, -1); got != 0 {
		t.Errorf("negative chunk index = %d", got)
	}
	if got := ChunkUncompressedLen(100, 30, 4); got != 0 {
		t.Errorf("out-of-range chunk index = %d", got)
	}
	if got := ChunkUncompressedLen(100, 30, 3); got != 10 {
		t.Errorf("last chunk length = %d", got)
	}
	if dt := ZstdDecoderOptions([]byte("dict")); len(dt) != 3 {
		t.Errorf("decoder options with dict len = %d", len(dt))
	}
	if dt := ZstdDecoderOptions(nil); len(dt) != 2 {
		t.Errorf("decoder options without dict len = %d", len(dt))
	}
	for _, tc := range []struct {
		in   int64
		want int64
	}{
		{0, 0}, {-1, 0}, {1, 16 << 10}, {16 << 10, 16 << 10}, {1 << 20, 1 << 20}, {8 << 20, 4 << 20},
	} {
		if got := NormalizeChunkSize(tc.in); got != tc.want {
			t.Errorf("NormalizeChunkSize(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
	if NormalizeCompress("") != "auto" || NormalizeCompress(" OFF ") != "none" || NormalizeCompress("sometimes") != "" {
		t.Fatal("NormalizeCompress variants broken")
	}
	if CompressLimit("auto") != autoCompressMaxSize || CompressLimit("all") != allCompressMaxSize || CompressLimit("none") != 0 || CompressLimit("") != 0 {
		t.Fatal("CompressLimit broken")
	}
	if !PrecompressedExt("IMAGE.PNG") || !PrecompressedExt("a.woff2") || PrecompressedExt("a.txt") {
		t.Fatal("PrecompressedExt broken")
	}
	magics := [][]byte{
		[]byte("\xff\xd8\xff"), []byte("GIF89a"), []byte("OggS"), []byte("fLaC"),
		[]byte("wOF2"), []byte("wOFF"), []byte("PK\x03\x04"), []byte("\x1f\x8b"),
		[]byte("\x28\xb5\x2f\xfd"), []byte("\xfd7zXZ\x00"), []byte("BZh"),
		[]byte("7z\xbc\xaf\x27\x1c"), []byte("Rar!"), []byte("RPGMV"), []byte("RPGMZ"),
		[]byte("\x1a\x45\xdf\xa3"), []byte("RIFFxxxxWEBP"), []byte("xxxxftypxxxx"),
	}
	for _, m := range magics {
		if !PrecompressedMagic(m) {
			t.Errorf("PrecompressedMagic(%q) = false", m)
		}
	}
	if PrecompressedMagic([]byte("plain text")) || PrecompressedMagic(nil) {
		t.Fatal("plain data detected as precompressed")
	}
	if CompressionWorthwhile(0, 1) || CompressionWorthwhile(100, 100) || CompressionWorthwhile(100, 99) || CompressionWorthwhile(1000, 990) {
		t.Fatal("CompressionWorthwhile accepted non-saving values")
	}
	if !CompressionWorthwhile(1000, 900) {
		t.Fatal("CompressionWorthwhile rejected real savings")
	}

	// Writer heuristic helpers.
	w, err := NewWriter(filepath.Join(t.TempDir(), "heuristics.rmopk"), WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	if w.sampleCompressible(make([]byte, 10)) {
		t.Fatal("short sample reported compressible")
	}
	if !w.sampleCompressible(bytes.Repeat([]byte("compress me "), 1000)) {
		t.Fatal("repetitive sample reported incompressible")
	}
	if w.sampleCompressible(bytes.Repeat([]byte("not at all! "), 1)[:0]) {
		t.Fatal("empty sample reported compressible")
	}
	for _, tc := range []struct {
		size int64
		want int64
	}{
		{100 << 10, ZstdChunkSize},
		{300 << 10, 64 << 10},
		{8 << 20, 256 << 10},
		{32 << 20, 512 << 10},
	} {
		if got := w.chunkSizeForEntry(tc.size); got != tc.want {
			t.Errorf("chunkSizeForEntry(%d) = %d, want %d", tc.size, got, tc.want)
		}
	}
	if w.packMayCompress("a.png", 100) || w.packMayCompress("a.txt", 0) || !w.packMayCompress("a.txt", 100) {
		t.Fatal("packMayCompress broken")
	}
	wMax := &Writer{opts: WriteOptions{Compress: "auto", MaxCompressBytes: 1 << 20}}
	if !wMax.packMayCompress("a.txt", 1<<20) || wMax.packMayCompress("a.txt", (1<<20)+1) || wMax.packMayCompress("a.png", 100) {
		t.Fatal("MaxCompressBytes override broken")
	}
	if _, err := NewWriter(filepath.Join(t.TempDir(), "neg.rmopk"), WriteOptions{Compress: "auto", MaxCompressBytes: -1}); err == nil {
		t.Fatal("negative MaxCompressBytes accepted")
	}
}

func TestCommitTempRenameFailure(t *testing.T) {
	dir := t.TempDir()
	outDir := filepath.Join(dir, "target")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := NewWriter(outDir, WriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add("a.txt", time.Unix(1700000000, 0), 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err == nil {
		t.Fatal("Close succeeded when the target path is a directory")
	}
	if w.TmpPath == "" {
		t.Fatal("failed commit should retain TmpPath for inspection")
	}
	_ = os.Remove(w.TmpPath)
	if _, err := os.Stat(outDir); err != nil {
		t.Fatalf("target directory changed: %v", err)
	}
}

func TestIndexDecodeErrorsOnChunkedReader(t *testing.T) {
	comp := []byte(strings.Repeat("x", 32))
	if _, err := NewChunkedReader(bytes.NewReader(comp), []uint32{10, 10}, 10, 100, nil); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("chunk count mismatch = %v", err)
	}
	cr, err := NewChunkedReader(bytes.NewReader(nil), []uint32{10}, 10, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cr.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := cr.Read(make([]byte, 4)); !errors.Is(err, io.EOF) {
		t.Fatalf("read after close = %v", err)
	}
}
