package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
)

// Custom RMO pack format (.rmopk).
//
// Layout:
//
//	[0..8)                     magic "RMOPACK1"
//	[8..indexOffset)           entry data, each entry stored or zstd-compressed
//	[indexOffset..footer)      index (optionally zstd-compressed)
//	[footer..footer+48)        footer with magic "RMOPKEND" and index location
//
// All integers are little-endian. Entry paths are slash-separated UTF-8
// relative paths; traversal or absolute names are rejected on read and never
// produced on write.

const (
	packFormatVersion = 1

	packHeaderMagic = "RMOPACK1"
	packFooterMagic = "RMOPKEND"
	packHeaderSize  = 64
	packFooterSize  = 48

	packMethodStore byte = 0
	packMethodZstd  byte = 1

	packFlagIndexZstd uint32 = 1 << 0

	packMaxIndexBytes      = 256 << 20
	packMaxEntries         = 1_000_000
	packMaxNameBytes       = 1 << 16
	packMaxDictionaryBytes = 256 << 10
)

var (
	errPackCorrupt = errors.New("游戏压缩包已损坏或格式无效")
	errPackFormat  = errors.New("不是有效的 RMO 游戏压缩包")
)

type packEntry struct {
	Name     string
	Method   byte
	Offset   int64
	CompSize int64
	Size     int64
	CRC32    uint32
	ModTime  int64
}

type packIndex struct {
	Entries   []packEntry // sorted by Name; lookup/listing use binary search
	meta      packSourceMeta
	rawBytes  int64
	dataStart int64  // first byte after the fixed header and optional dictionary
	dataLimit int64  // pack index offset (end of entry data region)
	dict      []byte // optional per-game zstd dictionary
}

func (idx *packIndex) lookup(rel string) (*packEntry, bool) {
	if idx == nil {
		return nil, false
	}
	i := sort.Search(len(idx.Entries), func(i int) bool { return idx.Entries[i].Name >= rel })
	if i >= len(idx.Entries) || idx.Entries[i].Name != rel {
		return nil, false
	}
	return &idx.Entries[i], true
}

func packEntryETag(e *packEntry) string {
	return fmt.Sprintf(`W/"p-%08x-%x"`, e.CRC32, e.Size)
}

// validPackName validates a normalized slash-separated entry path.
func validPackName(name string) bool {
	if name == "" || len(name) > packMaxNameBytes || !utf8.ValidString(name) {
		return false
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	start := 0
	for i := 0; i <= len(name); i++ {
		if i != len(name) && name[i] != '/' {
			continue
		}
		seg := name[start:i]
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		start = i + 1
	}
	return true
}

// normalizePackEntryName converts an archive path (possibly using backslashes
// or a leading "./") into a safe pack entry name. Returns ok=false for paths
// that must be skipped (absolute paths, traversal, empty).
func normalizePackEntryName(name string) (string, bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimPrefix(name, "./")
	if name == "" || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return "", false
	}
	if strings.ContainsRune(name, 0) {
		return "", false
	}
	segs := strings.Split(name, "/")
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
		out = append(out, seg)
	}
	name = strings.Join(out, "/")
	if !utf8.ValidString(name) {
		return "", false
	}
	return name, true
}

func encodePackIndex(entries []packEntry) []byte {
	sorted := make([]packEntry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	buf := make([]byte, 0, 4+len(sorted)*64)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(sorted)))
	for _, e := range sorted {
		buf = binary.LittleEndian.AppendUint16(buf, uint16(len(e.Name)))
		buf = append(buf, e.Name...)
		buf = append(buf, e.Method, 0)
		buf = binary.LittleEndian.AppendUint64(buf, uint64(e.Offset))
		buf = binary.LittleEndian.AppendUint64(buf, uint64(e.CompSize))
		buf = binary.LittleEndian.AppendUint64(buf, uint64(e.Size))
		buf = binary.LittleEndian.AppendUint32(buf, e.CRC32)
		buf = binary.LittleEndian.AppendUint64(buf, uint64(e.ModTime))
	}
	return buf
}

// packIndexDecoder reads an index incrementally while enforcing the declared
// uncompressed index size. It never holds the full index byte slice in memory.
type packIndexDecoder struct {
	r         io.Reader
	remaining int64
}

func (d *packIndexDecoder) readFull(p []byte) error {
	if int64(len(p)) > d.remaining {
		return errPackCorrupt
	}
	if _, err := io.ReadFull(d.r, p); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return errPackCorrupt
		}
		return err
	}
	d.remaining -= int64(len(p))
	return nil
}

func (d *packIndexDecoder) uint16() (uint16, error) {
	var b [2]byte
	if err := d.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(b[:]), nil
}

func (d *packIndexDecoder) uint32() (uint32, error) {
	var b [4]byte
	if err := d.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}

// parsePackIndexStream parses an index from r, consuming exactly rawSize
// uncompressed bytes. Callers must verify any outer compression stream and
// its trailing data/CRC separately. Entry data must lie within
// [dataStart, dataLimit].
func parsePackIndexStream(r io.Reader, rawSize, dataStart, dataLimit int64) (*packIndex, error) {
	if rawSize < 4 || rawSize > packMaxIndexBytes || dataStart < packHeaderSize || dataLimit < dataStart {
		return nil, errPackCorrupt
	}
	dec := &packIndexDecoder{r: r, remaining: rawSize}
	count32, err := dec.uint32()
	if err != nil {
		return nil, err
	}
	count := int(count32)
	if count < 0 || count > packMaxEntries {
		return nil, errPackCorrupt
	}
	// Each entry needs at least 41 bytes (2-byte name length, 1-byte name,
	// method/reserved, offset, compSize, size, crc32, modTime). Validate
	// against the declared uncompressed size before growing the slice, and
	// start with a small capacity so a tiny truncated stream that declares a
	// huge count cannot trigger a large allocation.
	if int64(count) > (rawSize-4)/41 {
		return nil, errPackCorrupt
	}
	capHint := count
	if capHint > 65536 {
		capHint = 65536
	}
	entries := make([]packEntry, 0, capHint)
	var nameBuf []byte
	for i := 0; i < count; i++ {
		nlen, err := dec.uint16()
		if err != nil {
			return nil, err
		}
		if nlen == 0 || int(nlen) > packMaxNameBytes {
			return nil, errPackCorrupt
		}
		if cap(nameBuf) < int(nlen) {
			nameBuf = make([]byte, int(nlen))
		} else {
			nameBuf = nameBuf[:int(nlen)]
		}
		if err := dec.readFull(nameBuf); err != nil {
			return nil, err
		}
		name := string(nameBuf)
		if !validPackName(name) {
			return nil, errPackCorrupt
		}
		var fixed [38]byte
		if err := dec.readFull(fixed[:]); err != nil {
			return nil, err
		}
		method := fixed[0]
		// fixed[1] is reserved for future flags.
		offset := int64(binary.LittleEndian.Uint64(fixed[2:10]))
		compSize := int64(binary.LittleEndian.Uint64(fixed[10:18]))
		size := int64(binary.LittleEndian.Uint64(fixed[18:26]))
		crc := binary.LittleEndian.Uint32(fixed[26:30])
		modTime := int64(binary.LittleEndian.Uint64(fixed[30:38]))
		if method != packMethodStore && method != packMethodZstd {
			return nil, errPackCorrupt
		}
		if offset < dataStart || compSize < 0 || size < 0 || offset > dataLimit-compSize {
			return nil, errPackCorrupt
		}
		if method == packMethodStore && compSize != size {
			return nil, errPackCorrupt
		}
		entries = append(entries, packEntry{
			Name: name, Method: method, Offset: offset, CompSize: compSize,
			Size: size, CRC32: crc, ModTime: modTime,
		})
	}
	if dec.remaining != 0 {
		return nil, errPackCorrupt
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	for i := 1; i < len(entries); i++ {
		if entries[i].Name == entries[i-1].Name {
			return nil, errPackCorrupt
		}
	}
	return &packIndex{Entries: entries, rawBytes: rawSize}, nil
}

// parsePackIndex parses an in-memory index. Steady-state pack loading uses
// parsePackIndexStream over chunked storage reads; this helper is kept for
// tests and small synthetic indexes.
func parsePackIndex(raw []byte, dataStart, dataLimit int64) (*packIndex, error) {
	return parsePackIndexStream(bytes.NewReader(raw), int64(len(raw)), dataStart, dataLimit)
}

type packHeader struct {
	Version     uint32
	Flags       uint32
	IndexOffset int64
	IndexSize   int64
	IndexRaw    int64
	IndexCRC    uint32
	DictSize    uint32
	DictCRC     uint32
}

func encodePackHeader(h packHeader) []byte {
	buf := make([]byte, packHeaderSize)
	copy(buf[0:8], packHeaderMagic)
	binary.LittleEndian.PutUint32(buf[8:12], h.Version)
	binary.LittleEndian.PutUint32(buf[12:16], h.Flags)
	binary.LittleEndian.PutUint64(buf[16:24], uint64(h.IndexOffset))
	binary.LittleEndian.PutUint64(buf[24:32], uint64(h.IndexSize))
	binary.LittleEndian.PutUint64(buf[32:40], uint64(h.IndexRaw))
	binary.LittleEndian.PutUint32(buf[40:44], h.IndexCRC)
	binary.LittleEndian.PutUint32(buf[44:48], h.DictSize)
	binary.LittleEndian.PutUint32(buf[48:52], h.DictCRC)
	return buf
}

func parsePackHeader(buf []byte) (packHeader, error) {
	if len(buf) != packHeaderSize || string(buf[0:8]) != packHeaderMagic {
		return packHeader{}, errPackFormat
	}
	h := packHeader{
		Version:     binary.LittleEndian.Uint32(buf[8:12]),
		Flags:       binary.LittleEndian.Uint32(buf[12:16]),
		IndexOffset: int64(binary.LittleEndian.Uint64(buf[16:24])),
		IndexSize:   int64(binary.LittleEndian.Uint64(buf[24:32])),
		IndexRaw:    int64(binary.LittleEndian.Uint64(buf[32:40])),
		IndexCRC:    binary.LittleEndian.Uint32(buf[40:44]),
		DictSize:    binary.LittleEndian.Uint32(buf[44:48]),
		DictCRC:     binary.LittleEndian.Uint32(buf[48:52]),
	}
	if h.Version != packFormatVersion {
		return packHeader{}, errPackFormat
	}
	if h.Flags&^packFlagIndexZstd != 0 {
		return packHeader{}, errPackFormat
	}
	for _, b := range buf[52:packHeaderSize] {
		if b != 0 {
			return packHeader{}, errPackCorrupt
		}
	}
	if h.DictSize > packMaxDictionaryBytes {
		return packHeader{}, errPackCorrupt
	}
	if h.IndexSize <= 0 || h.IndexRaw <= 0 ||
		h.IndexRaw > packMaxIndexBytes || h.IndexSize > packMaxIndexBytes ||
		h.IndexOffset > (1<<62) || h.IndexSize > (1<<62)-h.IndexOffset {
		return packHeader{}, errPackCorrupt
	}
	dataStart := int64(packHeaderSize) + int64(h.DictSize)
	if h.IndexOffset < dataStart {
		return packHeader{}, errPackCorrupt
	}
	return h, nil
}

type packFooter struct {
	Version     uint32
	Flags       uint32
	IndexOffset int64
	IndexSize   int64
	IndexRaw    int64
	IndexCRC    uint32
}

func encodePackFooter(f packFooter) []byte {
	buf := make([]byte, packFooterSize)
	copy(buf[0:8], packFooterMagic)
	binary.LittleEndian.PutUint32(buf[8:12], f.Version)
	binary.LittleEndian.PutUint32(buf[12:16], f.Flags)
	binary.LittleEndian.PutUint64(buf[16:24], uint64(f.IndexOffset))
	binary.LittleEndian.PutUint64(buf[24:32], uint64(f.IndexSize))
	binary.LittleEndian.PutUint64(buf[32:40], uint64(f.IndexRaw))
	binary.LittleEndian.PutUint32(buf[40:44], f.IndexCRC)
	return buf
}

func parsePackFooter(buf []byte) (packFooter, error) {
	if len(buf) != packFooterSize || string(buf[0:8]) != packFooterMagic {
		return packFooter{}, errPackFormat
	}
	f := packFooter{
		Version:     binary.LittleEndian.Uint32(buf[8:12]),
		Flags:       binary.LittleEndian.Uint32(buf[12:16]),
		IndexOffset: int64(binary.LittleEndian.Uint64(buf[16:24])),
		IndexSize:   int64(binary.LittleEndian.Uint64(buf[24:32])),
		IndexRaw:    int64(binary.LittleEndian.Uint64(buf[32:40])),
		IndexCRC:    binary.LittleEndian.Uint32(buf[40:44]),
	}
	if f.Version != packFormatVersion {
		return packFooter{}, errPackFormat
	}
	if f.Flags&^packFlagIndexZstd != 0 {
		return packFooter{}, errPackFormat
	}
	if f.IndexOffset < packHeaderSize || f.IndexSize <= 0 || f.IndexRaw <= 0 ||
		f.IndexRaw > packMaxIndexBytes || f.IndexSize > packMaxIndexBytes {
		return packFooter{}, errPackCorrupt
	}
	return f, nil
}

type packWriteOptions struct {
	// Compress is "auto" (default), "none" or "all".
	Compress string
	// Dict optionally supplies a trained zstd dictionary stored in the pack.
	Dict []byte
}

func normalizePackCompress(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "auto":
		return "auto"
	case "none", "off", "store":
		return "none"
	case "all", "always", "zstd":
		return "all"
	default:
		return ""
	}
}

var packPrecompressedExtensions = map[string]bool{
	// Images.
	".png": true, ".jpg": true, ".jpeg": true, ".jpe": true, ".webp": true,
	".gif": true, ".avif": true, ".heic": true, ".heif": true,
	// Audio.
	".ogg": true, ".oga": true, ".opus": true, ".m4a": true, ".mp3": true,
	".aac": true, ".flac": true, ".wma": true,
	// Video.
	".webm": true, ".mp4": true, ".m4v": true, ".mov": true, ".mkv": true,
	// Web fonts, archives and documents.
	".woff2": true, ".woff": true, ".zip": true, ".7z": true, ".rar": true,
	".gz": true, ".tgz": true, ".zst": true, ".xz": true, ".bz2": true, ".pdf": true,
	// RPG Maker MV / MZ encrypted assets.
	".rpgmvp": true, ".rpgmvo": true, ".rpgmvm": true,
	".png_": true, ".ogg_": true, ".m4a_": true,
}

const (
	packAutoCompressMaxSize = 16 << 20
	packAllCompressMaxSize  = 64 << 20

	// packCompressSampleSize bounds the content probe used to decide whether
	// an entry is worth compressing.
	packCompressSampleSize = 64 << 10

	// packMinCompressGain is the minimum absolute saving, and
	// packCompressGainDiv requires saving at least 1/20 (5%) of the input.
	packMinCompressGain = 32
	packCompressGainDiv = 20
)

func packPrecompressedExt(name string) bool {
	return packPrecompressedExtensions[filepath.Ext(strings.ToLower(name))]
}

func packPrecompressedMagic(head []byte) bool {
	has := func(prefix string) bool { return bytes.HasPrefix(head, []byte(prefix)) }
	if has("\x89PNG\r\n\x1a\n") || has("\xff\xd8\xff") || has("GIF87a") || has("GIF89a") ||
		has("OggS") || has("fLaC") || has("wOF2") || has("wOFF") ||
		has("PK\x03\x04") || has("\x1f\x8b") || has("\x28\xb5\x2f\xfd") ||
		has("\xfd7zXZ\x00") || has("BZh") || has("7z\xbc\xaf\x27\x1c") || has("Rar!") ||
		has("RPGMV") || has("RPGMZ") || has("\x1a\x45\xdf\xa3") {
		return true
	}
	if len(head) >= 12 {
		if string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP" {
			return true
		}
		if string(head[4:8]) == "ftyp" {
			return true
		}
	}
	return false
}

func packCompressionWorthwhile(original, compressed int64) bool {
	if original <= 0 || compressed <= 0 || compressed >= original {
		return false
	}
	gain := original - compressed
	return gain >= packMinCompressGain && gain*packCompressGainDiv >= original
}

func packCompressLimit(mode string) int64 {
	switch mode {
	case "auto":
		return packAutoCompressMaxSize
	case "all":
		return packAllCompressMaxSize
	default:
		return 0
	}
}

// packMayCompress reports whether an entry is worth probing. Media and
// encrypted assets are stored directly; other entries are sampled and then
// checked after compression so incompressible data falls back to store.
func (w *packWriter) packMayCompress(name string, size int64) bool {
	limit := packCompressLimit(w.opts.Compress)
	if limit <= 0 || size <= 0 || size > limit {
		return false
	}
	return !packPrecompressedExt(name)
}

func (w *packWriter) sampleCompressible(sample []byte) bool {
	if len(sample) < packMinCompressGain {
		return false
	}
	comp := w.enc.EncodeAll(sample, nil)
	return packCompressionWorthwhile(int64(len(sample)), int64(len(comp)))
}

type countingWriter struct {
	w io.Writer
	n *int64
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	*c.n += int64(n)
	return n, err
}

type packDedupKey struct {
	size int64
	crc  uint32
}

type packDedupTarget struct {
	offset   int64
	method   byte
	compSize int64
}

type packWriter struct {
	f         *os.File
	tmpPath   string
	outPath   string
	off       int64
	opts      packWriteOptions
	dict      []byte
	enc       *zstd.Encoder
	spool     *os.File
	spoolPath string
	entries   []packEntry
	seen      map[string]bool
	dedup     map[packDedupKey][]packDedupTarget
	closed    bool
	progress  func(files int, bytes int64)
	totalIn   int64
}

func packZstdDecoderOptions(dict []byte) []zstd.DOption {
	opts := []zstd.DOption{zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true)}
	if len(dict) > 0 {
		opts = append(opts, zstd.WithDecoderDicts(dict))
	}
	return opts
}

func newPackWriter(outPath string, opts packWriteOptions) (*packWriter, error) {
	mode := normalizePackCompress(opts.Compress)
	if mode == "" {
		return nil, fmt.Errorf("不支持的压缩模式：%s（可用 auto / none / all）", opts.Compress)
	}
	opts.Compress = mode
	if len(opts.Dict) > packMaxDictionaryBytes {
		return nil, fmt.Errorf("压缩字典过大：%d 字节（上限 %d）", len(opts.Dict), packMaxDictionaryBytes)
	}
	if strings.TrimSpace(outPath) == "" {
		return nil, errors.New("输出路径不能为空")
	}
	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".rmopk-*.tmp")
	if err != nil {
		return nil, err
	}
	_ = tmp.Chmod(0o644)
	dict := append([]byte(nil), opts.Dict...)
	w := &packWriter{
		f: tmp, tmpPath: tmp.Name(), outPath: outPath, opts: opts, dict: dict,
		seen: map[string]bool{}, dedup: map[packDedupKey][]packDedupTarget{},
		off: int64(packHeaderSize) + int64(len(dict)),
	}
	hdr := make([]byte, packHeaderSize)
	copy(hdr[0:8], packHeaderMagic)
	if _, err := tmp.Write(hdr); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, err
	}
	if len(dict) > 0 {
		if _, err := tmp.Write(dict); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return nil, err
		}
	}
	encOpts := []zstd.EOption{zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1)}
	if len(dict) > 0 {
		encOpts = append(encOpts, zstd.WithEncoderDict(dict))
	}
	enc, err := zstd.NewWriter(io.Discard, encOpts...)
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, fmt.Errorf("无效的压缩字典：%w", err)
	}
	w.enc = enc
	return w, nil
}

func (w *packWriter) Abort() {
	if w == nil {
		return
	}
	if w.enc != nil {
		w.enc.Close()
		w.enc = nil
	}
	if w.f != nil {
		w.f.Close()
		w.f = nil
	}
	if w.tmpPath != "" {
		os.Remove(w.tmpPath)
		w.tmpPath = ""
	}
	w.closeSpool()
}

// spoolWriter returns a reusable temporary file for candidate compressed
// entries. Writing the original entry to the output first lets a failed
// compression attempt fall back to store without re-reading the input.
func (w *packWriter) spoolWriter() (*os.File, error) {
	if w.spool != nil {
		if _, err := w.spool.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		if err := w.spool.Truncate(0); err != nil {
			return nil, err
		}
		return w.spool, nil
	}
	f, err := os.CreateTemp(filepath.Dir(w.outPath), ".rmopk-*.tmp")
	if err != nil {
		return nil, err
	}
	_ = f.Chmod(0o644)
	w.spool = f
	w.spoolPath = f.Name()
	return f, nil
}

func (w *packWriter) closeSpool() {
	if w.spool != nil {
		w.spool.Close()
		w.spool = nil
	}
	if w.spoolPath != "" {
		os.Remove(w.spoolPath)
		w.spoolPath = ""
	}
}

// packContentEqual compares a previously written target with the original
// bytes currently located at currentOffset in the output file. Existing
// entries are verified before sharing their data so a CRC/size collision can
// never make two different files alias each other.
func (w *packWriter) packContentEqual(t packDedupTarget, currentOffset, size int64) (bool, error) {
	var existing io.Reader
	switch t.method {
	case packMethodStore:
		existing = io.NewSectionReader(w.f, t.offset, size)
	case packMethodZstd:
		comp := io.NewSectionReader(w.f, t.offset, t.compSize)
		dec, err := zstd.NewReader(comp, packZstdDecoderOptions(w.dict)...)
		if err != nil {
			return false, err
		}
		defer dec.Close()
		existing = io.LimitReader(dec, size)
	default:
		return false, errPackCorrupt
	}
	current := io.NewSectionReader(w.f, currentOffset, size)
	bufA := make([]byte, 64<<10)
	bufB := make([]byte, 64<<10)
	for remaining := size; remaining > 0; {
		n := int64(len(bufA))
		if remaining < n {
			n = remaining
		}
		if _, err := io.ReadFull(existing, bufA[:n]); err != nil {
			return false, err
		}
		if _, err := io.ReadFull(current, bufB[:n]); err != nil {
			return false, err
		}
		if !bytes.Equal(bufA[:n], bufB[:n]) {
			return false, nil
		}
		remaining -= n
	}
	return true, nil
}

func (w *packWriter) findDuplicate(size int64, crc uint32, currentOffset int64) (packDedupTarget, bool, error) {
	if size <= 0 {
		return packDedupTarget{}, false, nil
	}
	for _, t := range w.dedup[packDedupKey{size: size, crc: crc}] {
		equal, err := w.packContentEqual(t, currentOffset, size)
		if err != nil {
			return packDedupTarget{}, false, err
		}
		if equal {
			return t, true, nil
		}
	}
	return packDedupTarget{}, false, nil
}

func (w *packWriter) registerDedupTarget(size int64, crc uint32, t packDedupTarget) {
	if size <= 0 {
		return
	}
	key := packDedupKey{size: size, crc: crc}
	w.dedup[key] = append(w.dedup[key], t)
}

func (w *packWriter) rewindOutput(off int64) error {
	if _, err := w.f.Seek(off, io.SeekStart); err != nil {
		return err
	}
	w.off = off
	return nil
}

func (w *packWriter) recordEntry(name string, modTime time.Time, method byte, offset, compSize, size int64, crc uint32) {
	w.entries = append(w.entries, packEntry{
		Name: name, Method: method, Offset: offset, CompSize: compSize,
		Size: size, CRC32: crc, ModTime: modTime.Unix(),
	})
	w.totalIn += size
	if w.progress != nil {
		w.progress(len(w.entries), w.totalIn)
	}
}

func (w *packWriter) Add(name string, modTime time.Time, size int64, r io.Reader) error {
	if w.closed {
		return errors.New("pack writer already closed")
	}
	if !validPackName(name) {
		return fmt.Errorf("非法条目路径：%q", name)
	}
	if w.seen[name] {
		return fmt.Errorf("重复条目：%s", name)
	}
	w.seen[name] = true
	start := w.off
	src := r
	compress := false
	if w.packMayCompress(name, size) {
		head := make([]byte, packCompressSampleSize)
		n, readErr := io.ReadFull(r, head)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return readErr
		}
		head = head[:n]
		if n > 0 {
			src = io.MultiReader(bytes.NewReader(head), r)
		}
		if !packPrecompressedMagic(head) {
			compress = w.sampleCompressible(head)
		}
	}
	crc := crc32.NewIEEE()
	crcReader := io.TeeReader(src, crc)
	cw := countingWriter{w: w.f, n: &w.off}
	method := packMethodStore
	var copied int64
	var compSize int64
	if compress {
		spool, err := w.spoolWriter()
		if err != nil {
			return err
		}
		w.enc.Reset(spool)
		// Write the original entry to the output while encoding a compressed
		// copy into the spool. The original stays available for a store
		// fallback or duplicate verification.
		n, err := io.Copy(cw, io.TeeReader(crcReader, w.enc))
		if err != nil {
			return err
		}
		if err := w.enc.Close(); err != nil {
			return err
		}
		copied = n
		if size >= 0 && copied != size {
			return fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", name, size, copied)
		}
		if target, dup, err := w.findDuplicate(copied, crc.Sum32(), start); err != nil {
			return err
		} else if dup {
			if err := w.rewindOutput(start); err != nil {
				return err
			}
			w.recordEntry(name, modTime, target.method, target.offset, target.compSize, copied, crc.Sum32())
			return nil
		}
		spoolInfo, err := spool.Stat()
		if err != nil {
			return err
		}
		compSize = spoolInfo.Size()
		if packCompressionWorthwhile(copied, compSize) {
			if _, err := w.f.Seek(start, io.SeekStart); err != nil {
				return err
			}
			if _, err := spool.Seek(0, io.SeekStart); err != nil {
				return err
			}
			if _, err := io.CopyN(w.f, spool, compSize); err != nil {
				return err
			}
			w.off = start + compSize
			method = packMethodZstd
		} else {
			// Keep the original bytes already written at start.
			w.off = start + copied
			compSize = copied
		}
	} else {
		n, err := io.Copy(cw, crcReader)
		if err != nil {
			return err
		}
		copied = n
		if size >= 0 && copied != size {
			return fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", name, size, copied)
		}
		if target, dup, err := w.findDuplicate(copied, crc.Sum32(), start); err != nil {
			return err
		} else if dup {
			if err := w.rewindOutput(start); err != nil {
				return err
			}
			w.recordEntry(name, modTime, target.method, target.offset, target.compSize, copied, crc.Sum32())
			return nil
		}
		compSize = copied
	}
	w.registerDedupTarget(copied, crc.Sum32(), packDedupTarget{offset: start, method: method, compSize: compSize})
	w.recordEntry(name, modTime, method, start, compSize, copied, crc.Sum32())
	return nil
}

func (w *packWriter) finalize() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if w.enc != nil {
		w.enc.Close()
		w.enc = nil
	}
	raw := encodePackIndex(w.entries)
	stored := raw
	flags := uint32(0)
	if w.opts.Compress != "none" {
		enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
		if err != nil {
			return err
		}
		comp := enc.EncodeAll(raw, nil)
		enc.Close()
		if len(comp) > 0 && len(comp) < len(raw) {
			stored = comp
			flags |= packFlagIndexZstd
		}
	}
	indexOffset := w.off
	fw := countingWriter{w: w.f, n: &w.off}
	if _, err := fw.Write(stored); err != nil {
		return err
	}
	indexCRC := crc32.ChecksumIEEE(stored)
	footer := encodePackFooter(packFooter{
		Version:     packFormatVersion,
		Flags:       flags,
		IndexOffset: indexOffset,
		IndexSize:   int64(len(stored)),
		IndexRaw:    int64(len(raw)),
		IndexCRC:    indexCRC,
	})
	if _, err := fw.Write(footer); err != nil {
		return err
	}
	header := encodePackHeader(packHeader{
		Version:     packFormatVersion,
		Flags:       flags,
		IndexOffset: indexOffset,
		IndexSize:   int64(len(stored)),
		IndexRaw:    int64(len(raw)),
		IndexCRC:    indexCRC,
		DictSize:    uint32(len(w.dict)),
		DictCRC:     crc32.ChecksumIEEE(w.dict),
	})
	if _, err := w.f.WriteAt(header, 0); err != nil {
		return err
	}
	if err := w.f.Truncate(w.off); err != nil {
		return err
	}
	if err := w.f.Sync(); err != nil {
		return err
	}
	if err := w.f.Close(); err != nil {
		return err
	}
	w.f = nil
	w.closeSpool()
	return nil
}

// commitTemp renames the finished temporary file to its final output path.
func (w *packWriter) commitTemp() error {
	if err := w.finalize(); err != nil {
		return err
	}
	if w.tmpPath == "" {
		return nil
	}
	if err := os.Rename(w.tmpPath, w.outPath); err != nil {
		return err
	}
	w.tmpPath = ""
	return nil
}

func (w *packWriter) Close() error {
	if err := w.finalize(); err != nil {
		return err
	}
	return w.commitTemp()
}
