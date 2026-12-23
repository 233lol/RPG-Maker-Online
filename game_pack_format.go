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
	packHeaderSize  = 8
	packFooterSize  = 48

	packMethodStore byte = 0
	packMethodZstd  byte = 1

	packFlagIndexZstd uint32 = 1 << 0

	packMaxIndexBytes = 256 << 20
	packMaxEntries    = 1_000_000
	packMaxNameBytes  = 1 << 16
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
	Entries  []packEntry // sorted by Name; lookup/listing use binary search
	meta     packSourceMeta
	rawBytes int64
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
// its trailing data/CRC separately.
func parsePackIndexStream(r io.Reader, rawSize, dataLimit int64) (*packIndex, error) {
	if rawSize < 4 || rawSize > packMaxIndexBytes || dataLimit < packHeaderSize {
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
		if offset < packHeaderSize || compSize < 0 || size < 0 || offset > dataLimit-compSize {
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
func parsePackIndex(raw []byte, dataLimit int64) (*packIndex, error) {
	return parsePackIndexStream(bytes.NewReader(raw), int64(len(raw)), dataLimit)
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

var packTextExtensions = map[string]bool{
	".json": true, ".js": true, ".mjs": true, ".cjs": true, ".jsx": true,
	".html": true, ".htm": true, ".xhtml": true, ".css": true, ".scss": true,
	".txt": true, ".xml": true, ".svg": true, ".csv": true, ".tsv": true,
	".map": true, ".md": true, ".ini": true, ".cfg": true, ".conf": true,
	".yml": true, ".yaml": true, ".toml": true, ".plist": true, ".fnt": true,
	".glsl": true, ".vert": true, ".frag": true, ".tmx": true, ".tsx": true,
	".tiled": true, ".rpy": true, ".rmmzplugin": true, ".rmmvplugin": true,
	".wasm.map": true, ".d.ts": true,
}

const (
	packAutoCompressMaxSize = 16 << 20
	packAllCompressMaxSize  = 64 << 20
)

func packShouldCompress(mode, name string, size int64) bool {
	switch mode {
	case "none":
		return false
	case "all":
		return size > 0 && size <= packAllCompressMaxSize
	default:
		if size <= 0 || size > packAutoCompressMaxSize {
			return false
		}
		low := strings.ToLower(name)
		ext := filepath.Ext(low)
		if packTextExtensions[ext] {
			return true
		}
		for suffix := range packTextExtensions {
			if strings.HasSuffix(low, suffix) {
				return true
			}
		}
		return false
	}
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

type packWriter struct {
	f        *os.File
	tmpPath  string
	outPath  string
	off      int64
	opts     packWriteOptions
	enc      *zstd.Encoder
	entries  []packEntry
	seen     map[string]bool
	closed   bool
	progress func(files int, bytes int64)
	totalIn  int64
}

func newPackWriter(outPath string, opts packWriteOptions) (*packWriter, error) {
	mode := normalizePackCompress(opts.Compress)
	if mode == "" {
		return nil, fmt.Errorf("不支持的压缩模式：%s（可用 auto / none / all）", opts.Compress)
	}
	opts.Compress = mode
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
	w := &packWriter{
		f: tmp, tmpPath: tmp.Name(), outPath: outPath, opts: opts,
		seen: map[string]bool{}, off: int64(len(packHeaderMagic)),
	}
	if _, err := tmp.WriteString(packHeaderMagic); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, err
	}
	enc, err := zstd.NewWriter(io.Discard, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1))
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, err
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
	crc := crc32.NewIEEE()
	tee := io.TeeReader(r, crc)
	cw := countingWriter{w: w.f, n: &w.off}
	method := packMethodStore
	var copied int64
	if packShouldCompress(w.opts.Compress, name, size) {
		method = packMethodZstd
		w.enc.Reset(cw)
		n, err := io.Copy(w.enc, tee)
		if err != nil {
			return err
		}
		if err := w.enc.Close(); err != nil {
			return err
		}
		copied = n
	} else {
		n, err := io.Copy(cw, tee)
		if err != nil {
			return err
		}
		copied = n
	}
	if size >= 0 && copied != size {
		return fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", name, size, copied)
	}
	compSize := w.off - start
	w.entries = append(w.entries, packEntry{
		Name: name, Method: method, Offset: start, CompSize: compSize,
		Size: copied, CRC32: crc.Sum32(), ModTime: modTime.Unix(),
	})
	w.totalIn += copied
	if w.progress != nil {
		w.progress(len(w.entries), w.totalIn)
	}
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
	footer := encodePackFooter(packFooter{
		Version:     packFormatVersion,
		Flags:       flags,
		IndexOffset: indexOffset,
		IndexSize:   int64(len(stored)),
		IndexRaw:    int64(len(raw)),
		IndexCRC:    crc32.ChecksumIEEE(stored),
	})
	if _, err := w.f.Write(footer); err != nil {
		return err
	}
	if err := w.f.Sync(); err != nil {
		return err
	}
	if err := w.f.Close(); err != nil {
		return err
	}
	w.f = nil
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
