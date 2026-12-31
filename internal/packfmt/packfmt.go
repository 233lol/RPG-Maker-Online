package packfmt

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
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
	FormatVersion = 1

	HeaderMagic = "RMOPACK1"
	FooterMagic = "RMOPKEND"
	HeaderSize  = 64
	FooterSize  = 48

	MethodStore byte = 0
	// MethodZstd stores chunked zstd frames (one independent frame per chunk);
	// chunk metadata lives in the index entry.
	MethodZstd byte = 1

	// entryFlagChunked marks index entries followed by chunkSize and per-chunk
	// compressed sizes (reserved byte bit0 in the fixed index entry).
	entryFlagChunked byte = 1 << 0

	FlagIndexZstd uint32 = 1 << 0

	// ZstdChunkSize is the uncompressed chunk size used for chunked zstd
	// entries so Range requests only decode the chunks they need.
	ZstdChunkSize = 256 << 10
	maxChunkCount = 1 << 20
	// maxZstdChunkSize matches the writer's NormalizeChunkSize upper bound.
	maxZstdChunkSize = 4 << 20

	MaxIndexBytes = 256 << 20
	MaxEntries    = 1_000_000
	// Name lengths are stored as uint16 in the index, so the maximum
	// encodable name length is 65535 bytes (not 65536).
	MaxNameBytes       = (1 << 16) - 1
	MaxDictionaryBytes = 256 << 10
)

var (
	ErrCorrupt = errors.New("游戏压缩包已损坏或格式无效")
	ErrFormat  = errors.New("不是有效的 RMO 游戏压缩包")
)

// SourceMeta describes the backing pack file identity used for cache keys.
type SourceMeta struct {
	Size    int64
	ModTime time.Time
	ETag    string
}

type Entry struct {
	Name      string
	Method    byte
	Offset    int64
	CompSize  int64
	Size      int64
	CRC32     uint32
	ModTime   int64
	ChunkSize uint32   // uncompressed chunk size for zstd entries
	Chunks    []uint32 // compressed size of each chunk (sum == CompSize)
}

// PreparedEntry is an entry whose CRC and optional compression decision were
// computed ahead of time (possibly on worker goroutines) so the writer only
// has to do deduplication and a single ordered write.
type PreparedEntry struct {
	Name       string
	ModTime    time.Time
	Size       int64
	CRC32      uint32
	Method     byte
	Data       []byte   // original bytes, used for dedup verification/store writes
	Compressed []byte   // concatenated zstd frames when Method == MethodZstd
	ChunkSize  uint32   // uncompressed chunk size for zstd entries
	Chunks     []uint32 // compressed size of each chunk
}

type Index struct {
	Entries   []Entry // sorted by Name; lookup/listing use binary search
	Meta      SourceMeta
	RawBytes  int64
	DataStart int64  // first byte after the fixed header and optional dictionary
	DataLimit int64  // pack index offset (end of entry data region)
	Dict      []byte // optional per-game zstd dictionary
	// DictKey is an optional cache key for Dict computed once by the loader so
	// decoder pools do not copy the dictionary bytes on every small-file read.
	DictKey string
	// Version is the source version this index was loaded from; local reads
	// verify the opened file still has this version to avoid mixing indexes
	// and data across a pack replacement.
	Version string

	offsetOnce  sync.Once
	offsetOrder []int

	caseOnce  sync.Once
	caseIndex map[string]int
}

// EntryIndicesByOffset returns indexes into Entries for entries whose Offset
// lies in [start, end). The offset order is built lazily and cached on the
// index, avoiding full-table scans for repeated S3 read-ahead block checks.
func (idx *Index) EntryIndicesByOffset(start, end int64) []int {
	if idx == nil || start >= end || len(idx.Entries) == 0 {
		return nil
	}
	idx.offsetOnce.Do(func() {
		order := make([]int, len(idx.Entries))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(i, j int) bool {
			return idx.Entries[order[i]].Offset < idx.Entries[order[j]].Offset
		})
		idx.offsetOrder = order
	})
	order := idx.offsetOrder
	lo := sort.Search(len(order), func(i int) bool { return idx.Entries[order[i]].Offset >= start })
	hi := lo
	for hi < len(order) && idx.Entries[order[hi]].Offset < end {
		hi++
	}
	if lo >= hi {
		return nil
	}
	return order[lo:hi]
}

// Lookup finds an entry by normalized name using binary search. When no exact
// match exists, it falls back to a case-insensitive match so packs built from
// Windows games keep working when the engine requests a different letter case.
func (idx *Index) Lookup(rel string) (*Entry, bool) {
	if idx == nil || rel == "" {
		return nil, false
	}
	i := sort.Search(len(idx.Entries), func(i int) bool { return idx.Entries[i].Name >= rel })
	if i < len(idx.Entries) && idx.Entries[i].Name == rel {
		return &idx.Entries[i], true
	}
	idx.caseOnce.Do(func() {
		folded := make(map[string]int, len(idx.Entries))
		for j := range idx.Entries {
			key := strings.ToLower(idx.Entries[j].Name)
			if _, exists := folded[key]; !exists {
				folded[key] = j
			}
		}
		idx.caseIndex = folded
	})
	if j, ok := idx.caseIndex[strings.ToLower(rel)]; ok && j >= 0 && j < len(idx.Entries) {
		return &idx.Entries[j], true
	}
	return nil, false
}

func EntryETag(e *Entry) string {
	return fmt.Sprintf(`W/"p-%08x-%x"`, e.CRC32, e.Size)
}

// ValidName validates a normalized slash-separated entry path.
func ValidName(name string) bool {
	if name == "" || len(name) > MaxNameBytes || !utf8.ValidString(name) {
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

// NormalizeEntryName converts an archive path (possibly using backslashes
// or a leading "./") into a safe pack entry name. Returns ok=false for paths
// that must be skipped (absolute paths, traversal, empty).
func NormalizeEntryName(name string) (string, bool) {
	if strings.Contains(name, "\\") {
		name = strings.ReplaceAll(name, "\\", "/")
	}
	name = strings.TrimPrefix(name, "./")
	if name == "" || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return "", false
	}
	if strings.ContainsRune(name, 0) || !utf8.ValidString(name) {
		return "", false
	}
	start := 0
	for i := 0; i <= len(name); i++ {
		if i != len(name) && name[i] != '/' {
			continue
		}
		seg := name[start:i]
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
		start = i + 1
	}
	return name, true
}

func EncodeIndex(entries []Entry) []byte {
	sorted := make([]Entry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	buf := make([]byte, 0, 4+len(sorted)*64)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(sorted)))
	for _, e := range sorted {
		buf = binary.LittleEndian.AppendUint16(buf, uint16(len(e.Name)))
		buf = append(buf, e.Name...)
		flags := byte(0)
		if e.Method == MethodZstd {
			flags = entryFlagChunked
		}
		buf = append(buf, e.Method, flags)
		buf = binary.LittleEndian.AppendUint64(buf, uint64(e.Offset))
		buf = binary.LittleEndian.AppendUint64(buf, uint64(e.CompSize))
		buf = binary.LittleEndian.AppendUint64(buf, uint64(e.Size))
		buf = binary.LittleEndian.AppendUint32(buf, e.CRC32)
		buf = binary.LittleEndian.AppendUint64(buf, uint64(e.ModTime))
		if flags&entryFlagChunked != 0 {
			buf = binary.LittleEndian.AppendUint32(buf, e.ChunkSize)
			for _, chunk := range e.Chunks {
				buf = binary.LittleEndian.AppendUint32(buf, chunk)
			}
		}
	}
	return buf
}

// indexDecoder reads an index incrementally while enforcing the declared
// uncompressed index size. It never holds the full index byte slice in memory.
type indexDecoder struct {
	r         io.Reader
	remaining int64
}

func (d *indexDecoder) readFull(p []byte) error {
	if int64(len(p)) > d.remaining {
		return ErrCorrupt
	}
	if _, err := io.ReadFull(d.r, p); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrCorrupt
		}
		return err
	}
	d.remaining -= int64(len(p))
	return nil
}

func (d *indexDecoder) uint16() (uint16, error) {
	var b [2]byte
	if err := d.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(b[:]), nil
}

func (d *indexDecoder) uint32() (uint32, error) {
	var b [4]byte
	if err := d.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}

// ParseIndexStream parses an index from r, consuming exactly rawSize
// uncompressed bytes. Callers must verify any outer compression stream and
// its trailing data/CRC separately. Entry data must lie within
// [dataStart, dataLimit].
func ParseIndexStream(r io.Reader, rawSize, dataStart, dataLimit int64) (*Index, error) {
	if rawSize < 4 || rawSize > MaxIndexBytes || dataStart < HeaderSize || dataLimit < dataStart {
		return nil, ErrCorrupt
	}
	dec := &indexDecoder{r: r, remaining: rawSize}
	count32, err := dec.uint32()
	if err != nil {
		return nil, err
	}
	count := int(count32)
	if count < 0 || count > MaxEntries {
		return nil, ErrCorrupt
	}
	// Each entry needs at least 41 bytes (2-byte name length, 1-byte name,
	// method/flags, offset, compSize, size, crc32, modTime); zstd entries add
	// chunkSize and compressed chunk sizes afterwards. Validate against the
	// declared uncompressed size before growing the slice.
	if int64(count) > (rawSize-4)/41 {
		return nil, ErrCorrupt
	}
	capHint := count
	if capHint > 65536 {
		capHint = 65536
	}
	entries := make([]Entry, 0, capHint)
	var nameBuf []byte
	chunkBacking := make([]uint32, 0, capHint)
	for i := 0; i < count; i++ {
		nlen, err := dec.uint16()
		if err != nil {
			return nil, err
		}
		if nlen == 0 || int(nlen) > MaxNameBytes {
			return nil, ErrCorrupt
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
		if !ValidName(name) {
			return nil, ErrCorrupt
		}
		var fixed [38]byte
		if err := dec.readFull(fixed[:]); err != nil {
			return nil, err
		}
		method := fixed[0]
		flags := fixed[1]
		offset := int64(binary.LittleEndian.Uint64(fixed[2:10]))
		compSize := int64(binary.LittleEndian.Uint64(fixed[10:18]))
		size := int64(binary.LittleEndian.Uint64(fixed[18:26]))
		crc := binary.LittleEndian.Uint32(fixed[26:30])
		modTime := int64(binary.LittleEndian.Uint64(fixed[30:38]))
		if method != MethodStore && method != MethodZstd {
			return nil, ErrCorrupt
		}
		if flags&^entryFlagChunked != 0 {
			return nil, ErrCorrupt
		}
		if offset < dataStart || compSize < 0 || size < 0 || offset > dataLimit-compSize {
			return nil, ErrCorrupt
		}
		e := Entry{
			Name: name, Method: method, Offset: offset, CompSize: compSize,
			Size: size, CRC32: crc, ModTime: modTime,
		}
		switch method {
		case MethodStore:
			if flags != 0 || compSize != size {
				return nil, ErrCorrupt
			}
		case MethodZstd:
			if flags != entryFlagChunked || size <= 0 {
				return nil, ErrCorrupt
			}
			chunkSize, err := dec.uint32()
			if err != nil {
				return nil, err
			}
			if chunkSize == 0 || chunkSize > maxZstdChunkSize {
				return nil, ErrCorrupt
			}
			expectedCount := (size + int64(chunkSize) - 1) / int64(chunkSize)
			if expectedCount <= 0 || expectedCount > maxChunkCount || expectedCount*4 > dec.remaining {
				return nil, ErrCorrupt
			}
			e.ChunkSize = chunkSize
			start := len(chunkBacking)
			var total int64
			for c := int64(0); c < expectedCount; c++ {
				cs, err := dec.uint32()
				if err != nil {
					return nil, err
				}
				if cs == 0 || int64(cs) > compSize-total {
					return nil, ErrCorrupt
				}
				total += int64(cs)
				chunkBacking = append(chunkBacking, cs)
			}
			if total != compSize {
				return nil, ErrCorrupt
			}
			e.Chunks = chunkBacking[start:len(chunkBacking):len(chunkBacking)]
		}
		entries = append(entries, e)
	}
	if dec.remaining != 0 {
		return nil, ErrCorrupt
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	for i := 1; i < len(entries); i++ {
		if entries[i].Name == entries[i-1].Name {
			return nil, ErrCorrupt
		}
	}
	return &Index{Entries: entries, RawBytes: rawSize}, nil
}

// ParseIndex parses an in-memory index. Steady-state pack loading uses
// ParseIndexStream over chunked storage reads; this helper is kept for
// tests and small synthetic indexes.
func ParseIndex(raw []byte, dataStart, dataLimit int64) (*Index, error) {
	return ParseIndexStream(bytes.NewReader(raw), int64(len(raw)), dataStart, dataLimit)
}

type Header struct {
	Version     uint32
	Flags       uint32
	IndexOffset int64
	IndexSize   int64
	IndexRaw    int64
	IndexCRC    uint32
	DictSize    uint32
	DictCRC     uint32
}

func EncodeHeader(h Header) []byte {
	buf := make([]byte, HeaderSize)
	copy(buf[0:8], HeaderMagic)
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

func ParseHeader(buf []byte) (Header, error) {
	if len(buf) != HeaderSize || string(buf[0:8]) != HeaderMagic {
		return Header{}, ErrFormat
	}
	h := Header{
		Version:     binary.LittleEndian.Uint32(buf[8:12]),
		Flags:       binary.LittleEndian.Uint32(buf[12:16]),
		IndexOffset: int64(binary.LittleEndian.Uint64(buf[16:24])),
		IndexSize:   int64(binary.LittleEndian.Uint64(buf[24:32])),
		IndexRaw:    int64(binary.LittleEndian.Uint64(buf[32:40])),
		IndexCRC:    binary.LittleEndian.Uint32(buf[40:44]),
		DictSize:    binary.LittleEndian.Uint32(buf[44:48]),
		DictCRC:     binary.LittleEndian.Uint32(buf[48:52]),
	}
	if h.Version != FormatVersion {
		return Header{}, ErrFormat
	}
	if h.Flags&^FlagIndexZstd != 0 {
		return Header{}, ErrFormat
	}
	for _, b := range buf[52:HeaderSize] {
		if b != 0 {
			return Header{}, ErrCorrupt
		}
	}
	if h.DictSize > MaxDictionaryBytes {
		return Header{}, ErrCorrupt
	}
	if h.IndexSize <= 0 || h.IndexRaw <= 0 ||
		h.IndexRaw > MaxIndexBytes || h.IndexSize > MaxIndexBytes ||
		h.IndexOffset > (1<<62) || h.IndexSize > (1<<62)-h.IndexOffset {
		return Header{}, ErrCorrupt
	}
	dataStart := int64(HeaderSize) + int64(h.DictSize)
	if h.IndexOffset < dataStart {
		return Header{}, ErrCorrupt
	}
	return h, nil
}

type Footer struct {
	Version     uint32
	Flags       uint32
	IndexOffset int64
	IndexSize   int64
	IndexRaw    int64
	IndexCRC    uint32
}

func EncodeFooter(f Footer) []byte {
	buf := make([]byte, FooterSize)
	copy(buf[0:8], FooterMagic)
	binary.LittleEndian.PutUint32(buf[8:12], f.Version)
	binary.LittleEndian.PutUint32(buf[12:16], f.Flags)
	binary.LittleEndian.PutUint64(buf[16:24], uint64(f.IndexOffset))
	binary.LittleEndian.PutUint64(buf[24:32], uint64(f.IndexSize))
	binary.LittleEndian.PutUint64(buf[32:40], uint64(f.IndexRaw))
	binary.LittleEndian.PutUint32(buf[40:44], f.IndexCRC)
	return buf
}

func ParseFooter(buf []byte) (Footer, error) {
	if len(buf) != FooterSize || string(buf[0:8]) != FooterMagic {
		return Footer{}, ErrFormat
	}
	f := Footer{
		Version:     binary.LittleEndian.Uint32(buf[8:12]),
		Flags:       binary.LittleEndian.Uint32(buf[12:16]),
		IndexOffset: int64(binary.LittleEndian.Uint64(buf[16:24])),
		IndexSize:   int64(binary.LittleEndian.Uint64(buf[24:32])),
		IndexRaw:    int64(binary.LittleEndian.Uint64(buf[32:40])),
		IndexCRC:    binary.LittleEndian.Uint32(buf[40:44]),
	}
	if f.Version != FormatVersion {
		return Footer{}, ErrFormat
	}
	if f.Flags&^FlagIndexZstd != 0 {
		return Footer{}, ErrFormat
	}
	if f.IndexOffset < HeaderSize || f.IndexSize <= 0 || f.IndexRaw <= 0 ||
		f.IndexRaw > MaxIndexBytes || f.IndexSize > MaxIndexBytes {
		return Footer{}, ErrCorrupt
	}
	return f, nil
}

func ChunkUncompressedLen(uncompSize int64, chunkSize uint32, index int) int64 {
	start := int64(index) * int64(chunkSize)
	if start < 0 || start >= uncompSize {
		return 0
	}
	n := int64(chunkSize)
	if remain := uncompSize - start; remain < n {
		n = remain
	}
	return n
}

// ChunkedReader decodes chunked-zstd data using chunk compressed sizes that
// live in the pack index.
type ChunkedReader struct {
	r          io.Reader
	dict       []byte
	chunkSize  uint32
	sizes      []uint32
	uncompSize int64
	next       int
	buf        []byte
	pos        int
	dec        *zstd.Decoder
	closed     bool
}

func NewChunkedReader(r io.Reader, chunks []uint32, chunkSize uint32, uncompSize int64, dict []byte) (*ChunkedReader, error) {
	if uncompSize <= 0 || chunkSize == 0 || chunkSize > maxZstdChunkSize || len(chunks) == 0 || len(chunks) > maxChunkCount {
		return nil, ErrCorrupt
	}
	expected := (uncompSize + int64(chunkSize) - 1) / int64(chunkSize)
	if expected != int64(len(chunks)) {
		return nil, ErrCorrupt
	}
	for _, size := range chunks {
		if size == 0 {
			return nil, ErrCorrupt
		}
	}
	return &ChunkedReader{
		r: r, dict: dict, chunkSize: chunkSize, sizes: chunks,
		uncompSize: uncompSize,
	}, nil
}

func (r *ChunkedReader) Read(p []byte) (int, error) {
	if r.closed {
		return 0, io.EOF
	}
	for r.pos >= len(r.buf) {
		if r.next >= len(r.sizes) {
			return 0, io.EOF
		}
		compLen := int64(r.sizes[r.next])
		lr := &io.LimitedReader{R: r.r, N: compLen}
		var err error
		if r.dec == nil {
			r.dec, err = zstd.NewReader(lr, ZstdDecoderOptions(r.dict)...)
		} else {
			err = r.dec.Reset(lr)
		}
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		want := ChunkUncompressedLen(r.uncompSize, r.chunkSize, r.next)
		data, err := io.ReadAll(io.LimitReader(r.dec, want+1))
		if err == nil {
			if _, drainErr := io.Copy(io.Discard, lr); drainErr != nil {
				err = drainErr
			}
		}
		if err == nil {
			_ = r.dec.Reset(nil)
		}
		if err != nil {
			r.dec.Close()
			r.dec = nil
			return 0, fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		if int64(len(data)) != want {
			return 0, ErrCorrupt
		}
		r.next++
		r.buf = data
		r.pos = 0
	}
	n := copy(p, r.buf[r.pos:])
	r.pos += n
	return n, nil
}

func (r *ChunkedReader) Close() error {
	r.closed = true
	r.buf = nil
	if r.dec != nil {
		r.dec.Close()
		r.dec = nil
	}
	return nil
}

type WriteOptions struct {
	// Compress is "auto" (default), "none" or "all".
	Compress string
	// Dict optionally supplies a trained zstd dictionary stored in the pack.
	Dict []byte
	// ChunkSize is the uncompressed chunk size for zstd entries in bytes
	// (default ZstdChunkSize, clamped to 16 KiB..4 MiB).
	ChunkSize int64
	// Level is the zstd compression level (0 = default, otherwise 1..22).
	Level int
	// DictLevel is the zstd level used to train a dictionary (0 = fastest,
	// otherwise 1..22). It only affects dictionary training, not entry data.
	DictLevel int
	// MaxCompressBytes overrides the per-mode compressible entry size limit
	// when > 0. Zero keeps the built-in limits (auto 16 MiB, all 64 MiB).
	MaxCompressBytes int64
	// NoSync skips the final fsync for locally built temporary packs. Direct
	// outputs (SMB/remote targets) always sync.
	NoSync bool
	// VerifyWrite decodes every unique committed entry range and checks its size
	// and CRC32 on a bounded background pool while later entries are packed.
	// Finalize waits for those checks and fails if any entry is corrupt. It is
	// only supported for local temporary pack outputs (NewWriter).
	VerifyWrite bool
}

// DictEncoderLevel maps a dictionary training level (0 = fastest, 1..22) to
// the zstd encoder level used by BuildDict.
func DictEncoderLevel(level int) zstd.EncoderLevel {
	if level <= 0 {
		return zstd.SpeedFastest
	}
	return zstd.EncoderLevelFromZstd(NormalizeLevel(level))
}

func NormalizeLevel(level int) int {
	if level <= 0 {
		return 0
	}
	if level > 22 {
		return 22
	}
	return level
}

// encoderWindowSize bounds the zstd history window to the largest frame we
// encode (one chunk plus the dictionary). Each entry chunk is an independent
// zstd frame, so a larger window cannot improve compression; the library's
// 8 MiB default would only make every worker allocate and clear megabytes of
// unused history per encoder.
func encoderWindowSize(maxChunk int64, dictLen int) int {
	if maxChunk <= 0 {
		// Largest automatic chunk chosen by chunkSizeForEntry (entries > 16 MiB).
		maxChunk = 512 << 10
	}
	need := maxChunk + int64(dictLen)
	window := int64(zstd.MinWindowSize)
	for window < need && window < int64(zstd.MaxWindowSize) {
		window <<= 1
	}
	if window > int64(zstd.MaxWindowSize) {
		window = int64(zstd.MaxWindowSize)
	}
	return int(window)
}

func (w *Writer) encoderConfig() ZstdEncoderConfig {
	level := w.opts.Level
	encLevel := zstd.SpeedDefault
	if level > 0 {
		encLevel = zstd.EncoderLevelFromZstd(NormalizeLevel(level))
	}
	return ZstdEncoderConfig{
		Level:      encLevel,
		WindowSize: encoderWindowSize(w.opts.ChunkSize, len(w.dict)),
		Dict:       w.dict,
	}
}

func (w *Writer) encoderOptions() []zstd.EOption {
	return zstdEncoderOptionsFor(w.encoderConfig())
}

// packSampleLooksText reports whether a sample has text-like byte content.
// A small fraction of control bytes allows UTF-8 and normal text while
// random or structured binary data is classified as binary.
func packSampleLooksText(sample []byte) bool {
	if len(sample) == 0 {
		return true
	}
	controls := 0
	for _, b := range sample {
		if b < 0x20 && b != '\n' && b != '\r' && b != '\t' {
			controls++
		}
	}
	return controls*20 <= len(sample)
}

// entryEncoderLevel implements the default adaptive strategy: an explicit
// -level wins; otherwise very large text keeps SpeedDefault for compression
// ratio while very large binary entries use SpeedFastest for throughput.
func (w *Writer) entryEncoderLevel(size int64, sample []byte) zstd.EncoderLevel {
	if w.opts.Level > 0 {
		return zstd.EncoderLevelFromZstd(NormalizeLevel(w.opts.Level))
	}
	if size >= autoFastLevelBytes && !packSampleLooksText(sample) {
		return zstd.SpeedFastest
	}
	return zstd.SpeedDefault
}

func (w *Writer) compressDataAdaptive(enc *zstd.Encoder, name string, data []byte) (byte, []byte, uint32, []uint32) {
	cfg := w.encoderConfig()
	sample := data
	if len(sample) > compressSampleSize {
		sample = sample[:compressSampleSize]
	}
	level := w.entryEncoderLevel(int64(len(data)), sample)
	if level == cfg.Level || enc == nil {
		return w.compressData(enc, name, data)
	}
	cfg.Level = level
	tmp, err := AcquireZstdEncoder(cfg)
	if err != nil {
		return w.compressData(enc, name, data)
	}
	method, out, chunkSize, chunks := w.compressData(tmp, name, data)
	ReleaseZstdEncoder(tmp, cfg)
	return method, out, chunkSize, chunks
}

func NormalizeChunkSize(size int64) int64 {
	if size <= 0 {
		return 0 // auto per entry
	}
	if size < 16<<10 {
		return 16 << 10
	}
	if size > maxZstdChunkSize {
		return maxZstdChunkSize
	}
	return size
}

// chunkSizeForEntry chooses an explicit configured chunk size or an automatic
// size based on the entry size so small compressible files use small chunks
// for cheap range reads while very large files avoid excessive frame/table
// overhead.
func (w *Writer) chunkSizeForEntry(size int64) int64 {
	if w.opts.ChunkSize > 0 {
		return w.opts.ChunkSize
	}
	switch {
	case size <= 256<<10:
		return ZstdChunkSize
	case size <= 4<<20:
		return 64 << 10
	case size <= 16<<20:
		return 256 << 10
	default:
		return 512 << 10
	}
}

func NormalizeCompress(v string) string {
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

var PrecompressedExtensions = map[string]bool{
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
	autoCompressMaxSize = 16 << 20
	allCompressMaxSize  = 64 << 20

	// packFastPathMaxBytes bounds the in-memory buffered write path used for
	// small/medium entries so they can be deduplicated and compressed before a
	// single write to the output file.
	packFastPathMaxBytes = 4 << 20

	// compressSampleSize bounds the content probe used to decide whether
	// an entry is worth compressing.
	compressSampleSize = 64 << 10

	// autoFastLevelBytes switches the default auto strategy to zstd's fastest
	// level for very large entries; small/medium text keeps SpeedDefault for
	// its better ratio.
	autoFastLevelBytes = 8 << 20

	// minCompressGain is the minimum absolute saving, and
	// compressGainDiv requires saving at least 1/20 (5%) of the input.
	minCompressGain = 32
	compressGainDiv = 20
)

func PrecompressedExt(name string) bool {
	return PrecompressedExtensions[filepath.Ext(strings.ToLower(name))]
}

func PrecompressedMagic(head []byte) bool {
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

func CompressionWorthwhile(original, compressed int64) bool {
	if original <= 0 || compressed <= 0 || compressed >= original {
		return false
	}
	gain := original - compressed
	return gain >= minCompressGain && gain*compressGainDiv >= original
}

func CompressLimit(mode string) int64 {
	switch mode {
	case "auto":
		return autoCompressMaxSize
	case "all":
		return allCompressMaxSize
	default:
		return 0
	}
}

// packMayCompress reports whether an entry is worth probing. Media and
// encrypted assets are stored directly; other entries are sampled and then
// checked after compression so incompressible data falls back to store.
func (w *Writer) compressLimit() int64 {
	if w.opts.MaxCompressBytes > 0 {
		return w.opts.MaxCompressBytes
	}
	return CompressLimit(w.opts.Compress)
}

func (w *Writer) packMayCompress(name string, size int64) bool {
	limit := w.compressLimit()
	if limit <= 0 || size <= 0 || size > limit {
		return false
	}
	return !PrecompressedExt(name)
}

func (w *Writer) sampleCompressible(sample []byte) bool {
	if len(sample) < minCompressGain {
		return false
	}
	comp := w.enc.EncodeAll(sample, nil)
	return CompressionWorthwhile(int64(len(sample)), int64(len(comp)))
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
	offset    int64
	method    byte
	compSize  int64
	chunkSize uint32
	chunks    []uint32

	// digest is recorded for forward-only streaming writers, whose output
	// cannot be read back for byte comparison. Random-access writers compare
	// the decoded target bytes directly instead of hashing both sides.
	digest    [32]byte
	digestSet bool
}

// OutputFile is the seekable output contract used by Writer. *os.File
// implements it, as do remote files such as SMB-backed writers.
type OutputFile interface {
	io.Writer
	io.ReaderAt
	io.WriterAt
	io.Seeker
	Truncate(size int64) error
	Sync() error
	Close() error
}

type Writer struct {
	f                 OutputFile
	TmpPath           string
	outPath           string
	direct            bool
	off               int64
	opts              WriteOptions
	dict              []byte
	enc               *zstd.Encoder
	chunkEncoders     []*zstd.Encoder
	chunkEncoderLevel zstd.EncoderLevel
	chunkEncoderIsSet bool
	spool             *os.File
	spoolPath         string
	Entries           []Entry
	seen              map[string]bool
	dedup             map[packDedupKey][]*packDedupTarget
	dedupMu           sync.RWMutex
	dedupKeys         map[packDedupKey]struct{}
	prepMu            sync.Mutex
	prepMap           map[packDedupKey]*prepFuture
	closed            bool
	// streaming disables random-access features (dedup verification) and
	// defers the final header bytes to FinalHeader instead of WriteAt(0).
	streaming   bool
	finalHeader []byte
	// Progress, when set, is called after each entry with the entry count and
	// total input bytes written so far.
	Progress func(files int, bytes int64)
	totalIn  int64

	// Incremental write-time verification state (VerifyWrite).
	verify     bool
	verifyCh   chan Entry
	verifyWG   sync.WaitGroup
	verifyOnce sync.Once
	verifyMu   sync.Mutex
	verifyErr  error
	verifySeen map[packVerifyKey]struct{}
}

type packVerifyKey struct {
	offset   int64
	compSize int64
	size     int64
	method   byte
	crc      uint32
}

func ZstdDecoderOptions(dict []byte) []zstd.DOption {
	opts := []zstd.DOption{zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true)}
	if len(dict) > 0 {
		opts = append(opts, zstd.WithDecoderDicts(dict))
	}
	return opts
}

func normalizeWriterOptions(opts WriteOptions) (WriteOptions, error) {
	mode := NormalizeCompress(opts.Compress)
	if mode == "" {
		return opts, fmt.Errorf("不支持的压缩模式：%s（可用 auto / none / all）", opts.Compress)
	}
	opts.Compress = mode
	opts.ChunkSize = NormalizeChunkSize(opts.ChunkSize)
	opts.Level = NormalizeLevel(opts.Level)
	opts.DictLevel = NormalizeLevel(opts.DictLevel)
	if opts.MaxCompressBytes < 0 {
		return opts, fmt.Errorf("最大压缩文件大小无效")
	}
	if len(opts.Dict) > MaxDictionaryBytes {
		return opts, fmt.Errorf("压缩字典过大：%d 字节（上限 %d）", len(opts.Dict), MaxDictionaryBytes)
	}
	return opts, nil
}

func newWriterOnFile(f OutputFile, opts WriteOptions, outPath, tmpPath string, direct bool) (*Writer, error) {
	dict := append([]byte(nil), opts.Dict...)
	w := &Writer{
		f: f, TmpPath: tmpPath, outPath: outPath, direct: direct, opts: opts, dict: dict,
		seen: map[string]bool{}, dedup: map[packDedupKey][]*packDedupTarget{},
		dedupKeys: map[packDedupKey]struct{}{},
		off:       int64(HeaderSize) + int64(len(dict)),
	}
	hdr := make([]byte, HeaderSize)
	copy(hdr[0:8], HeaderMagic)
	if _, err := f.Write(hdr); err != nil {
		return nil, err
	}
	if len(dict) > 0 {
		if _, err := f.Write(dict); err != nil {
			return nil, err
		}
	}
	enc, err := AcquireZstdEncoder(w.encoderConfig())
	if err != nil {
		return nil, fmt.Errorf("无效的压缩字典：%w", err)
	}
	w.enc = enc
	if opts.VerifyWrite && !direct && tmpPath != "" {
		w.verify = true
		w.verifyCh = make(chan Entry, 64)
		w.verifySeen = map[packVerifyKey]struct{}{}
		workers := runtime.GOMAXPROCS(0) / 2
		if workers > 4 {
			workers = 4
		}
		if workers < 1 {
			workers = 1
		}
		for i := 0; i < workers; i++ {
			w.verifyWG.Add(1)
			go w.verifyWorker()
		}
	}
	return w, nil
}

func NewWriter(outPath string, opts WriteOptions) (*Writer, error) {
	opts, err := normalizeWriterOptions(opts)
	if err != nil {
		return nil, err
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
	w, err := newWriterOnFile(tmp, opts, outPath, tmp.Name(), false)
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, err
	}
	return w, nil
}

// NewWriterToFile writes directly to a caller-provided seekable file. It is
// used for remote storage targets (such as SMB) so no local temporary pack
// file is created. The caller owns cleanup of the underlying file on errors.
func NewWriterToFile(f OutputFile, opts WriteOptions) (*Writer, error) {
	opts, err := normalizeWriterOptions(opts)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, errors.New("输出文件不能为空")
	}
	if err := f.Truncate(0); err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	w, err := newWriterOnFile(f, opts, "", "", true)
	if err != nil {
		return nil, err
	}
	return w, nil
}

// streamOutput is a forward-only OutputFile used by NewStreamWriter. Pack
// bytes are emitted strictly in order; the patched header is returned by
// FinalHeader instead of being written back with WriteAt.
type streamOutput struct {
	w io.Writer
	n int64
}

func (s *streamOutput) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	s.n += int64(n)
	return n, err
}

func (s *streamOutput) ReadAt(p []byte, off int64) (int, error) {
	return 0, errors.New("pack stream output does not support random reads")
}

func (s *streamOutput) WriteAt(p []byte, off int64) (int, error) {
	return 0, errors.New("pack stream output does not support random writes")
}

func (s *streamOutput) Seek(offset int64, whence int) (int64, error) {
	if whence == io.SeekStart && offset == s.n {
		return s.n, nil
	}
	return 0, errors.New("pack stream output is forward-only")
}

func (s *streamOutput) Truncate(size int64) error {
	if size == s.n {
		return nil
	}
	return errors.New("pack stream output is forward-only")
}

func (s *streamOutput) Sync() error  { return nil }
func (s *streamOutput) Close() error { return nil }

// NewStreamWriter creates a forward-only writer that emits the pack bytes to w
// as entries are added. Random-access-only features (deduplication) are
// disabled and compression decisions use only the input sample, like direct
// SMB output. The final header (which must be written at offset 0 by the
// receiver) is available from FinalHeader after Finalize succeeds.
func NewStreamWriter(w io.Writer, opts WriteOptions) (*Writer, error) {
	opts, err := normalizeWriterOptions(opts)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, errors.New("输出不能为空")
	}
	out := &streamOutput{w: w}
	sw, err := newWriterOnFile(out, opts, "", "", true)
	if err != nil {
		return nil, err
	}
	sw.streaming = true
	return sw, nil
}

// FinalHeader returns the finalized header bytes for a stream writer. It is
// nil until Finalize has completed.
func (w *Writer) FinalHeader() []byte {
	if len(w.finalHeader) == 0 {
		return nil
	}
	return append([]byte(nil), w.finalHeader...)
}

// NewEntryEncoder creates a standalone zstd encoder configured like the
// writer's own encoder. Workers can each own one and call PrepareEntry
// concurrently without contending with the writer.
func (w *Writer) NewEntryEncoder() (*zstd.Encoder, error) {
	return AcquireZstdEncoder(w.encoderConfig())
}

// ReleaseEntryEncoder returns an encoder obtained from NewEntryEncoder to the
// bounded shared encoder pool instead of closing it. Encoders are configured
// from the writer's current level, window and dictionary, so returning them
// lets later pack jobs reuse them without reallocating zstd history tables.
func (w *Writer) ReleaseEntryEncoder(enc *zstd.Encoder) {
	ReleaseZstdEncoder(enc, w.encoderConfig())
}

const maxChunkEncodeWorkers = 4

func chunkEncodeWorkerCount() int {
	workers := runtime.GOMAXPROCS(0)
	if workers > maxChunkEncodeWorkers {
		workers = maxChunkEncodeWorkers
	}
	if workers < 1 {
		workers = 1
	}
	return workers
}

func (w *Writer) chunkEncoderPool(level zstd.EncoderLevel) ([]*zstd.Encoder, error) {
	cfg := w.encoderConfig()
	cfg.Level = level
	if len(w.chunkEncoders) > 0 && w.chunkEncoderIsSet && w.chunkEncoderLevel == level {
		return w.chunkEncoders, nil
	}
	if len(w.chunkEncoders) > 0 {
		w.closeChunkEncoders()
	}
	encoders := make([]*zstd.Encoder, chunkEncodeWorkerCount())
	for i := range encoders {
		enc, err := AcquireZstdEncoder(cfg)
		if err != nil {
			for j := 0; j < i; j++ {
				ReleaseZstdEncoder(encoders[j], cfg)
			}
			return nil, err
		}
		encoders[i] = enc
	}
	w.chunkEncoders = encoders
	w.chunkEncoderLevel = level
	w.chunkEncoderIsSet = true
	return encoders, nil
}

func (w *Writer) closeChunkEncoders() {
	cfg := w.encoderConfig()
	if w.chunkEncoderIsSet {
		cfg.Level = w.chunkEncoderLevel
	}
	for _, enc := range w.chunkEncoders {
		if enc != nil {
			ReleaseZstdEncoder(enc, cfg)
		}
	}
	w.chunkEncoders = nil
	w.chunkEncoderIsSet = false
}

// encodeChunksStream reads a declared-size stream in bounded batches, encodes
// each batch's chunks concurrently on the writer's reusable encoder pool, and
// writes the compressed chunks in order through writeComp. onRaw, when set,
// is called in stream order for every raw chunk (used by non-seekable sources
// that keep the original bytes until compression benefit is known).
func (w *Writer) encodeChunksStream(src io.Reader, name string, size, chunkSize int64, chunkCount int, level zstd.EncoderLevel, onRaw func([]byte) error, writeComp func([]byte) error) ([]uint32, uint32, error) {
	if chunkCount <= 0 || chunkCount > maxChunkCount {
		return nil, 0, fmt.Errorf("条目过大无法分块压缩：%s", name)
	}
	encoders, err := w.chunkEncoderPool(level)
	if err != nil {
		return nil, 0, err
	}
	sizes := make([]uint32, chunkCount)
	crc := crc32.NewIEEE()
	var copied int64
	batchSize := len(encoders)
	rawBuf := make([][]byte, batchSize)
	for base := 0; base < chunkCount; base += batchSize {
		n := batchSize
		if remain := chunkCount - base; remain < n {
			n = remain
		}
		raw := rawBuf[:n]
		for j := 0; j < n; j++ {
			want := chunkSize
			if remain := size - copied; remain < want {
				want = remain
			}
			if cap(rawBuf[j]) < int(want) {
				rawBuf[j] = make([]byte, want)
			} else {
				rawBuf[j] = rawBuf[j][:want]
			}
			chunk := rawBuf[j]
			if _, err := io.ReadFull(src, chunk); err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					return nil, 0, fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", name, size, copied)
				}
				return nil, 0, err
			}
			if onRaw != nil {
				if err := onRaw(chunk); err != nil {
					return nil, 0, err
				}
			}
			_, _ = crc.Write(chunk)
			raw[j] = chunk
			copied += want
		}
		compressed := make([][]byte, n)
		var wg sync.WaitGroup
		for j := 0; j < n; j++ {
			wg.Add(1)
			go func(j int) {
				defer wg.Done()
				compressed[j] = encoders[j].EncodeAll(raw[j], nil)
			}(j)
		}
		wg.Wait()
		for j := 0; j < n; j++ {
			comp := compressed[j]
			if len(comp) == 0 || uint64(len(comp)) > 0xffffffff {
				return nil, 0, fmt.Errorf("压缩条目失败：%s", name)
			}
			sizes[base+j] = uint32(len(comp))
			if err := writeComp(comp); err != nil {
				return nil, 0, err
			}
		}
	}
	var extra [1]byte
	if n, extraErr := src.Read(extra[:]); n > 0 {
		return nil, 0, fmt.Errorf("条目大小不一致：%s（声明 %d，实际超过）", name, size)
	} else if extraErr != nil && extraErr != io.EOF {
		return nil, 0, extraErr
	}
	return sizes, crc.Sum32(), nil
}

func chunkSizesTotal(sizes []uint32) int64 {
	var total int64
	for _, s := range sizes {
		total += int64(s)
	}
	return total
}

// compressData decides whether data is worth compressing and returns the
// concatenated zstd frames plus the per-chunk sizes stored in the index.
func (w *Writer) compressData(enc *zstd.Encoder, name string, data []byte) (byte, []byte, uint32, []uint32) {
	if enc == nil {
		return MethodStore, nil, 0, nil
	}
	return w.compressDataWith(name, data, enc.EncodeAll)
}

// compressDataWith is compressData with an injectable encoder so tests can
// verify the probe and chunk encode passes are not duplicated.
func (w *Writer) compressDataWith(name string, data []byte, encode func(src, dst []byte) []byte) (byte, []byte, uint32, []uint32) {
	size := int64(len(data))
	if encode == nil || size <= 0 || !w.packMayCompress(name, size) {
		return MethodStore, nil, 0, nil
	}
	head := data
	if len(head) > compressSampleSize {
		head = head[:compressSampleSize]
	}
	if len(head) < minCompressGain || PrecompressedMagic(head) {
		return MethodStore, nil, 0, nil
	}
	chunkSize := w.chunkSizeForEntry(size)
	count := int((size + chunkSize - 1) / chunkSize)
	// A single-chunk entry is cheaper to encode once in full than to probe
	// 64 KiB and then encode the whole chunk again (common for 64-256 KiB maps
	// and scripts, whose automatic chunk is 256 KiB).
	if count == 1 {
		out := encode(data, nil)
		if len(out) == 0 || uint64(len(out)) > 0xffffffff || !CompressionWorthwhile(size, int64(len(out))+4) {
			return MethodStore, nil, 0, nil
		}
		return MethodZstd, out, uint32(chunkSize), []uint32{uint32(len(out))}
	}
	probe := encode(head, nil)
	if !CompressionWorthwhile(int64(len(head)), int64(len(probe))) {
		return MethodStore, nil, 0, nil
	}
	// When the probe covers the first whole chunk (typical 64 KiB chunks),
	// reuse its compressed frame instead of encoding the same bytes twice.
	reuseFirst := int64(len(head)) == chunkSize
	if reuseFirst && uint64(len(probe)) > 0xffffffff {
		return MethodStore, nil, 0, nil
	}
	// Estimate capacity from the probe ratio; fall back to the input size if
	// the estimate is unrealistic. Writing chunks directly into out avoids a
	// temporary allocation and copy per chunk.
	estCap := int64(len(probe)) * size / int64(len(head))
	if estCap < 64 || estCap > size {
		estCap = size
	}
	out := make([]byte, 0, int(estCap))
	sizes := make([]uint32, count)
	firstChunk := 0
	if reuseFirst {
		sizes[0] = uint32(len(probe))
		out = append(out, probe...)
		firstChunk = 1
	}
	for i := firstChunk; i < count; i++ {
		start := int64(i) * chunkSize
		end := start + chunkSize
		if end > size {
			end = size
		}
		off := len(out)
		out = encode(data[start:end], out)
		compLen := len(out) - off
		if compLen == 0 || uint64(compLen) > 0xffffffff {
			return MethodStore, nil, 0, nil
		}
		sizes[i] = uint32(compLen)
	}
	totalCost := int64(len(out)) + int64(len(sizes))*4
	if CompressionWorthwhile(size, totalCost) {
		return MethodZstd, out, uint32(chunkSize), sizes
	}
	return MethodStore, nil, 0, nil
}

type prepFuture struct {
	done   chan struct{}
	refs   int
	result PreparedEntry
}

// PrepareEntry computes the entry CRC and compression choice for data. It is
// safe to call from multiple goroutines as long as each goroutine uses its own
// encoder from NewEntryEncoder and the writer is not finalized concurrently.
// Concurrent calls with identical content share one compression result.
func (w *Writer) PrepareEntry(enc *zstd.Encoder, name string, modTime time.Time, data []byte) PreparedEntry {
	p := PreparedEntry{
		Name: name, ModTime: modTime, Size: int64(len(data)),
		CRC32: crc32.ChecksumIEEE(data), Method: MethodStore, Data: data,
	}
	// Skip compression for a likely duplicate of an already committed entry;
	// AddPrepared still verifies bytes before sharing data and falls back to
	// storing if it turns out to be only a CRC/size collision.
	if w.hasCommittedDedupKey(p.Size, p.CRC32) {
		return p
	}
	key := packDedupKey{size: p.Size, crc: p.CRC32}
	w.prepMu.Lock()
	if w.prepMap == nil {
		w.prepMap = map[packDedupKey]*prepFuture{}
	}
	if fut, ok := w.prepMap[key]; ok {
		fut.refs++
		w.prepMu.Unlock()
		<-fut.done
		shared := fut.result
		w.prepMu.Lock()
		fut.refs--
		if fut.refs == 0 {
			delete(w.prepMap, key)
		}
		w.prepMu.Unlock()
		if bytes.Equal(shared.Data, data) {
			p.Method = shared.Method
			p.Compressed = shared.Compressed
			p.ChunkSize = shared.ChunkSize
			p.Chunks = shared.Chunks
			return p
		}
		p.Method, p.Compressed, p.ChunkSize, p.Chunks = w.compressDataAdaptive(enc, name, data)
		return p
	}
	fut := &prepFuture{done: make(chan struct{}), refs: 1}
	w.prepMap[key] = fut
	w.prepMu.Unlock()
	p.Method, p.Compressed, p.ChunkSize, p.Chunks = w.compressDataAdaptive(enc, name, data)
	fut.result = p
	close(fut.done)
	w.prepMu.Lock()
	fut.refs--
	if fut.refs == 0 {
		delete(w.prepMap, key)
	}
	w.prepMu.Unlock()
	return p
}

// AddPrepared writes a previously prepared entry in the writer's ordered data
// region, sharing existing data when an identical entry was already written.
func (w *Writer) AddPrepared(p PreparedEntry) error {
	if w.closed {
		return errors.New("pack writer already closed")
	}
	if !ValidName(p.Name) {
		return fmt.Errorf("非法条目路径：%q", p.Name)
	}
	if w.seen[p.Name] {
		return fmt.Errorf("重复条目：%s", p.Name)
	}
	if int64(len(p.Data)) != p.Size {
		return fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", p.Name, p.Size, len(p.Data))
	}
	w.seen[p.Name] = true
	start := w.off
	if p.Size > 0 {
		if target, dup, err := w.findDuplicateData(p.Size, p.CRC32, p.Data); err != nil {
			return err
		} else if dup {
			w.recordEntry(p.Name, p.ModTime, target.method, target.offset, target.compSize, p.Size, p.CRC32, target.chunkSize, target.chunks)
			return nil
		}
	}
	method := MethodStore
	out := p.Data
	var chunkSize uint32
	var chunks []uint32
	switch p.Method {
	case MethodStore:
	case MethodZstd:
		totalCost := int64(len(p.Compressed)) + int64(len(p.Chunks))*4
		if len(p.Compressed) > 0 && len(p.Chunks) > 0 && p.ChunkSize > 0 && CompressionWorthwhile(p.Size, totalCost) {
			method = MethodZstd
			out = p.Compressed
			chunkSize = p.ChunkSize
			chunks = p.Chunks
		}
	default:
		return fmt.Errorf("无效的压缩方法：%d", p.Method)
	}
	n, err := w.f.Write(out)
	if err != nil {
		return err
	}
	if n != len(out) {
		return io.ErrShortWrite
	}
	w.off += int64(n)
	compSize := int64(len(out))
	w.registerDedupTargetData(p.Size, p.CRC32, packDedupTarget{offset: start, method: method, compSize: compSize, chunkSize: chunkSize, chunks: chunks}, p.Data)
	w.recordEntry(p.Name, p.ModTime, method, start, compSize, p.Size, p.CRC32, chunkSize, chunks)
	return nil
}

func verifyWrittenEntry(f io.ReaderAt, dec **zstd.Decoder, dict []byte, e Entry, buf []byte) error {
	r := io.NewSectionReader(f, e.Offset, e.CompSize)
	var crc uint32
	var n int64
	switch e.Method {
	case MethodStore:
		if e.CompSize != e.Size {
			return errors.New("stored size mismatch")
		}
		for n < e.Size {
			want := int64(len(buf))
			if remain := e.Size - n; remain < want {
				want = remain
			}
			if _, err := io.ReadFull(r, buf[:want]); err != nil {
				return err
			}
			crc = crc32.Update(crc, crc32.IEEETable, buf[:want])
			n += want
		}
	case MethodZstd:
		if e.Size <= 0 || e.ChunkSize == 0 || len(e.Chunks) == 0 || len(e.Chunks) > maxChunkCount {
			return ErrCorrupt
		}
		expected := (e.Size + int64(e.ChunkSize) - 1) / int64(e.ChunkSize)
		if expected != int64(len(e.Chunks)) {
			return ErrCorrupt
		}
		if *dec == nil {
			var err error
			*dec, err = zstd.NewReader(nil, ZstdDecoderOptions(dict)...)
			if err != nil {
				return err
			}
		}
		for i, compSize := range e.Chunks {
			if compSize == 0 {
				return ErrCorrupt
			}
			lr := &io.LimitedReader{R: r, N: int64(compSize)}
			if err := (*dec).Reset(lr); err != nil {
				return err
			}
			want := ChunkUncompressedLen(e.Size, e.ChunkSize, i)
			for remain := want; remain > 0; {
				take := int64(len(buf))
				if remain < take {
					take = remain
				}
				if _, err := io.ReadFull(*dec, buf[:take]); err != nil {
					return err
				}
				crc = crc32.Update(crc, crc32.IEEETable, buf[:take])
				remain -= take
			}
			var extra [1]byte
			if extraN, extraErr := (*dec).Read(extra[:]); extraN > 0 {
				return errors.New("size mismatch")
			} else if extraErr != nil && !errors.Is(extraErr, io.EOF) {
				return extraErr
			}
			if _, err := io.Copy(io.Discard, lr); err != nil {
				return err
			}
			_ = (*dec).Reset(nil)
			n += want
		}
	default:
		return ErrCorrupt
	}
	if n != e.Size {
		return fmt.Errorf("size mismatch: got %d, want %d", n, e.Size)
	}
	if crc != e.CRC32 {
		return fmt.Errorf("CRC32 mismatch: got %08x, want %08x", crc, e.CRC32)
	}
	return nil
}

func (w *Writer) verifyWorker() {
	defer w.verifyWG.Done()
	buf := packCompareBufPool.Get().([]byte)
	defer packCompareBufPool.Put(buf)
	var dec *zstd.Decoder
	defer func() {
		if dec != nil {
			dec.Close()
		}
	}()
	for e := range w.verifyCh {
		if err := verifyWrittenEntry(w.f, &dec, w.dict, e, buf); err != nil {
			w.verifyMu.Lock()
			if w.verifyErr == nil {
				w.verifyErr = fmt.Errorf("entry %q: %w", e.Name, err)
			}
			w.verifyMu.Unlock()
		}
	}
}

func (w *Writer) finishVerify() error {
	if !w.verify {
		return nil
	}
	w.verifyOnce.Do(func() {
		close(w.verifyCh)
		w.verifyWG.Wait()
	})
	w.verifyMu.Lock()
	err := w.verifyErr
	w.verifyMu.Unlock()
	return err
}

func (w *Writer) Abort() {
	if w == nil {
		return
	}
	if w.enc != nil {
		w.ReleaseEntryEncoder(w.enc)
		w.enc = nil
	}
	w.closeChunkEncoders()
	_ = w.finishVerify()
	if w.f != nil {
		w.f.Close()
		w.f = nil
	}
	if w.TmpPath != "" {
		os.Remove(w.TmpPath)
		w.TmpPath = ""
	}
	w.closeSpool()
}

// spoolWriter returns a reusable temporary file for candidate compressed
// entries. Writing the original entry to the output first lets a failed
// compression attempt fall back to store without re-reading the input.
func (w *Writer) spoolWriter() (*os.File, error) {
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

func (w *Writer) closeSpool() {
	if w.spool != nil {
		w.spool.Close()
		w.spool = nil
	}
	if w.spoolPath != "" {
		os.Remove(w.spoolPath)
		w.spoolPath = ""
	}
}

// openDedupTarget returns a reader over a previously written target's decoded
// content and a cleanup function.
func (w *Writer) openDedupTarget(t packDedupTarget, size int64) (io.Reader, func(), error) {
	switch t.method {
	case MethodStore:
		return io.NewSectionReader(w.f, t.offset, size), func() {}, nil
	case MethodZstd:
		comp := io.NewSectionReader(w.f, t.offset, t.compSize)
		cr, err := NewChunkedReader(comp, t.chunks, t.chunkSize, size, w.dict)
		if err != nil {
			return nil, nil, err
		}
		return cr, func() { cr.Close() }, nil
	default:
		return nil, nil, ErrCorrupt
	}
}

var packCompareBufPool = sync.Pool{
	New: func() any { return make([]byte, 64<<10) },
}

var packCompressSampleBufPool = sync.Pool{
	New: func() any { return make([]byte, compressSampleSize) },
}

func packReadersEqual(a, b io.Reader, size int64) (bool, error) {
	bufA := packCompareBufPool.Get().([]byte)
	defer packCompareBufPool.Put(bufA)
	bufB := packCompareBufPool.Get().([]byte)
	defer packCompareBufPool.Put(bufB)
	for remaining := size; remaining > 0; {
		n := int64(len(bufA))
		if remaining < n {
			n = remaining
		}
		if _, err := io.ReadFull(a, bufA[:n]); err != nil {
			return false, err
		}
		if _, err := io.ReadFull(b, bufB[:n]); err != nil {
			return false, err
		}
		if !bytes.Equal(bufA[:n], bufB[:n]) {
			return false, nil
		}
		remaining -= n
	}
	return true, nil
}

// packContentEqual compares a previously written target with the original
// bytes currently located at currentOffset in the output file.
func (w *Writer) packContentEqual(t packDedupTarget, currentOffset, size int64) (bool, error) {
	existing, cleanup, err := w.openDedupTarget(t, size)
	if err != nil {
		return false, err
	}
	defer cleanup()
	return packReadersEqual(existing, io.NewSectionReader(w.f, currentOffset, size), size)
}

func (w *Writer) findDuplicate(size int64, crc uint32, currentOffset int64) (packDedupTarget, bool, error) {
	if size <= 0 {
		return packDedupTarget{}, false, nil
	}
	for _, t := range w.dedup[packDedupKey{size: size, crc: crc}] {
		equal, err := w.packContentEqual(*t, currentOffset, size)
		if err != nil {
			return packDedupTarget{}, false, err
		}
		if equal {
			return *t, true, nil
		}
	}
	return packDedupTarget{}, false, nil
}

// findDuplicateSource compares previously written targets with the original
// source bytes (seekable input) without keeping those bytes in the output.
func (w *Writer) findDuplicateSource(size int64, crc uint32, r io.Reader, seeker io.Seeker, startPos int64) (packDedupTarget, bool, error) {
	if size <= 0 {
		return packDedupTarget{}, false, nil
	}
	for _, t := range w.dedup[packDedupKey{size: size, crc: crc}] {
		if _, err := seeker.Seek(startPos, io.SeekStart); err != nil {
			return packDedupTarget{}, false, err
		}
		existing, cleanup, err := w.openDedupTarget(*t, size)
		if err != nil {
			return packDedupTarget{}, false, err
		}
		equal, err := packReadersEqual(existing, r, size)
		cleanup()
		if err != nil {
			return packDedupTarget{}, false, err
		}
		if equal {
			return *t, true, nil
		}
	}
	return packDedupTarget{}, false, nil
}

func (w *Writer) findDuplicateData(size int64, crc uint32, data []byte) (packDedupTarget, bool, error) {
	if size <= 0 {
		return packDedupTarget{}, false, nil
	}
	targets := w.dedup[packDedupKey{size: size, crc: crc}]
	if len(targets) == 0 {
		return packDedupTarget{}, false, nil
	}
	if w.streaming {
		// Forward-only output has no readable target file; compare the strong
		// digest recorded from the in-memory target data at commit time.
		inputDigest := sha256.Sum256(data)
		for _, t := range targets {
			if t.digestSet && t.digest == inputDigest {
				return *t, true, nil
			}
		}
		return packDedupTarget{}, false, nil
	}
	for _, t := range targets {
		existing, cleanup, err := w.openDedupTarget(*t, size)
		if err != nil {
			return packDedupTarget{}, false, err
		}
		equal, err := packReadersEqual(existing, bytes.NewReader(data), size)
		cleanup()
		if err != nil {
			return packDedupTarget{}, false, err
		}
		if equal {
			return *t, true, nil
		}
	}
	return packDedupTarget{}, false, nil
}

func (w *Writer) registerDedupTarget(size int64, crc uint32, t packDedupTarget) {
	if size <= 0 {
		return
	}
	key := packDedupKey{size: size, crc: crc}
	target := t
	w.dedup[key] = append(w.dedup[key], &target)
	w.dedupMu.Lock()
	if w.dedupKeys == nil {
		w.dedupKeys = map[packDedupKey]struct{}{}
	}
	w.dedupKeys[key] = struct{}{}
	w.dedupMu.Unlock()
}

func (w *Writer) registerDedupTargetData(size int64, crc uint32, t packDedupTarget, data []byte) {
	if w.streaming {
		// Forward-only stream outputs cannot read back earlier entries to
		// compute a digest later, so record it from the in-memory entry data
		// when the target is committed.
		t.digest = sha256.Sum256(data)
		t.digestSet = true
	}
	w.registerDedupTarget(size, crc, t)
}

func (w *Writer) hasCommittedDedupKey(size int64, crc uint32) bool {
	if size <= 0 {
		return false
	}
	w.dedupMu.RLock()
	_, ok := w.dedupKeys[packDedupKey{size: size, crc: crc}]
	w.dedupMu.RUnlock()
	return ok
}

func (w *Writer) rewindOutput(off int64) error {
	if _, err := w.f.Seek(off, io.SeekStart); err != nil {
		return err
	}
	w.off = off
	return nil
}

func (w *Writer) recordEntry(name string, modTime time.Time, method byte, offset, compSize, size int64, crc uint32, chunkSize uint32, chunks []uint32) {
	entry := Entry{
		Name: name, Method: method, Offset: offset, CompSize: compSize,
		Size: size, CRC32: crc, ModTime: modTime.Unix(),
		ChunkSize: chunkSize, Chunks: chunks,
	}
	w.Entries = append(w.Entries, entry)
	if w.verify {
		key := packVerifyKey{offset: offset, compSize: compSize, size: size, method: method, crc: crc}
		if _, seen := w.verifySeen[key]; !seen {
			w.verifySeen[key] = struct{}{}
			w.verifyCh <- entry
		}
	}
	w.totalIn += size
	if w.Progress != nil {
		w.Progress(len(w.Entries), w.totalIn)
	}
}

// readPackEntryBytes reads a declared-size entry without the repeated buffer
// growth of io.ReadAll while still detecting sources that grew by reading one
// extra byte.
func readPackEntryBytes(r io.Reader, size int64) ([]byte, error) {
	data := make([]byte, size)
	n, err := io.ReadFull(r, data)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	if n != len(data) {
		return data[:n], nil
	}
	var extra [1]byte
	extraN, extraErr := io.ReadFull(r, extra[:])
	if extraN > 0 {
		return append(data, extra[:extraN]...), nil
	}
	if extraErr != nil && !errors.Is(extraErr, io.EOF) && !errors.Is(extraErr, io.ErrUnexpectedEOF) {
		return nil, extraErr
	}
	return data, nil
}

func (w *Writer) Add(name string, modTime time.Time, size int64, r io.Reader) error {
	if w.closed {
		return errors.New("pack writer already closed")
	}
	if !ValidName(name) {
		return fmt.Errorf("非法条目路径：%q", name)
	}
	if w.seen[name] {
		return fmt.Errorf("重复条目：%s", name)
	}
	w.seen[name] = true
	start := w.off
	buffered := size >= 0 && size <= packFastPathMaxBytes
	// Local seekable outputs (directory, tar, repack) in auto mode can also
	// prepare compressible entries up to the auto-compression limit in memory,
	// so the writer emits the final representation once instead of writing the
	// original bytes and then rewriting the compressed chunks.
	if !buffered && !w.direct && w.opts.Compress == "auto" && size >= 0 && size <= autoCompressMaxSize && w.packMayCompress(name, size) {
		buffered = true
	}
	if buffered {
		data, err := readPackEntryBytes(r, size)
		if err != nil {
			return err
		}
		if int64(len(data)) != size {
			return fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", name, size, len(data))
		}
		crc := crc32.ChecksumIEEE(data)
		if target, dup, err := w.findDuplicateData(size, crc, data); err != nil {
			return err
		} else if dup {
			w.recordEntry(name, modTime, target.method, target.offset, target.compSize, size, crc, target.chunkSize, target.chunks)
			return nil
		}
		method, out, chunkSize, chunks := w.compressDataAdaptive(w.enc, name, data)
		if method == MethodStore {
			out = data
			chunkSize, chunks = 0, nil
		}
		n, err := w.f.Write(out)
		if err != nil {
			return err
		}
		if n != len(out) {
			return io.ErrShortWrite
		}
		w.off += int64(n)
		compSize := int64(len(out))
		w.registerDedupTargetData(size, crc, packDedupTarget{offset: start, method: method, compSize: compSize, chunkSize: chunkSize, chunks: chunks}, data)
		w.recordEntry(name, modTime, method, start, compSize, size, crc, chunkSize, chunks)
		return nil
	}
	src := r
	var srcSeeker io.Seeker
	var srcStart int64
	if s, ok := r.(io.Seeker); ok {
		if pos, err := s.Seek(0, io.SeekCurrent); err == nil {
			srcSeeker = s
			srcStart = pos
		}
	}
	compress := false
	sampleLevel := w.encoderConfig().Level
	if w.packMayCompress(name, size) {
		headBuf := packCompressSampleBufPool.Get().([]byte)
		if cap(headBuf) < compressSampleSize {
			headBuf = make([]byte, compressSampleSize)
		} else {
			headBuf = headBuf[:compressSampleSize]
		}
		defer packCompressSampleBufPool.Put(headBuf)
		n, readErr := io.ReadFull(r, headBuf)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return readErr
		}
		head := headBuf[:n]
		if size >= 0 {
			sampleLevel = w.entryEncoderLevel(size, head)
		}
		if n > 0 {
			src = io.MultiReader(bytes.NewReader(head), r)
		}
		if !PrecompressedMagic(head) {
			compress = w.sampleCompressible(head)
		}
	}
	crc := crc32.NewIEEE()
	if w.direct {
		// Direct/remote output cannot use a local spool file for a second
		// compression decision pass. The head sample already decided whether
		// compression is worthwhile; stream the final representation once.
		if compress && size >= 0 {
			chunkSize := w.chunkSizeForEntry(size)
			chunkCount := int((size + chunkSize - 1) / chunkSize)
			if chunkCount <= 0 || chunkCount > maxChunkCount {
				return fmt.Errorf("条目过大无法分块压缩：%s", name)
			}
			cw := countingWriter{w: w.f, n: &w.off}
			sizes, crcSum, err := w.encodeChunksStream(src, name, size, chunkSize, chunkCount, sampleLevel, nil, func(comp []byte) error {
				_, err := cw.Write(comp)
				return err
			})
			if err != nil {
				return err
			}
			totalComp := chunkSizesTotal(sizes)
			if !w.streaming {
				w.registerDedupTarget(size, crcSum, packDedupTarget{
					offset: start, method: MethodZstd, compSize: totalComp, chunkSize: uint32(chunkSize), chunks: sizes,
				})
			}
			w.recordEntry(name, modTime, MethodZstd, start, totalComp, size, crcSum, uint32(chunkSize), sizes)
			return nil
		}
		crcReader := io.TeeReader(src, crc)
		cw := countingWriter{w: w.f, n: &w.off}
		n, err := io.Copy(cw, crcReader)
		if err != nil {
			return err
		}
		if size >= 0 && n != size {
			return fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", name, size, n)
		}
		if !w.streaming {
			w.registerDedupTarget(n, crc.Sum32(), packDedupTarget{
				offset: start, method: MethodStore, compSize: n,
			})
		}
		w.recordEntry(name, modTime, MethodStore, start, n, n, crc.Sum32(), 0, nil)
		return nil
	}
	if compress && size >= 0 && srcSeeker != nil {
		// Seekable local input: write compressed chunks directly in one pass,
		// then keep them if worthwhile; otherwise rewind the source and
		// overwrite them with the original bytes. This avoids the double
		// write of the old output-then-spool-then-overwrite path.
		chunkSize := w.chunkSizeForEntry(size)
		chunkCount := int((size + chunkSize - 1) / chunkSize)
		if chunkCount <= 0 || chunkCount > maxChunkCount {
			return fmt.Errorf("条目过大无法分块压缩：%s", name)
		}
		cw := countingWriter{w: w.f, n: &w.off}
		sizes, crcSum, err := w.encodeChunksStream(src, name, size, chunkSize, chunkCount, sampleLevel, nil, func(comp []byte) error {
			_, err := cw.Write(comp)
			return err
		})
		if err != nil {
			return err
		}
		totalComp := chunkSizesTotal(sizes)
		if !w.streaming {
			if target, dup, err := w.findDuplicateSource(size, crcSum, r, srcSeeker, srcStart); err != nil {
				return err
			} else if dup {
				if err := w.rewindOutput(start); err != nil {
					return err
				}
				w.recordEntry(name, modTime, target.method, target.offset, target.compSize, size, crcSum, target.chunkSize, target.chunks)
				return nil
			}
		}
		totalCost := totalComp + int64(len(sizes))*4
		if CompressionWorthwhile(size, totalCost) {
			if !w.streaming {
				w.registerDedupTarget(size, crcSum, packDedupTarget{
					offset: start, method: MethodZstd, compSize: totalComp, chunkSize: uint32(chunkSize), chunks: sizes,
				})
			}
			w.recordEntry(name, modTime, MethodZstd, start, totalComp, size, crcSum, uint32(chunkSize), sizes)
			return nil
		}
		if err := w.rewindOutput(start); err != nil {
			return err
		}
		if _, err := srcSeeker.Seek(srcStart, io.SeekStart); err != nil {
			return err
		}
		crc2 := crc32.NewIEEE()
		cw2 := countingWriter{w: w.f, n: &w.off}
		n, err := io.Copy(cw2, io.TeeReader(io.LimitReader(r, size), crc2))
		if err != nil {
			return err
		}
		if n != size {
			return fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", name, size, n)
		}
		if crc2.Sum32() != crcSum {
			return fmt.Errorf("文件在转换期间发生变化：%s", name)
		}
		if !w.streaming {
			w.registerDedupTarget(size, crcSum, packDedupTarget{offset: start, method: MethodStore, compSize: size})
		}
		w.recordEntry(name, modTime, MethodStore, start, size, size, crcSum, 0, nil)
		return nil
	}
	method := MethodStore
	var copied int64
	var compSize int64
	var entryChunkSize uint32
	var entryChunks []uint32
	var entryCRC uint32
	if compress {
		spool, err := w.spoolWriter()
		if err != nil {
			return err
		}
		chunkSize := w.chunkSizeForEntry(size)
		chunkCount := int((size + chunkSize - 1) / chunkSize)
		if chunkCount <= 0 || chunkCount > maxChunkCount {
			return fmt.Errorf("条目过大无法分块压缩：%s", name)
		}
		cw := countingWriter{w: w.f, n: &w.off}
		sizes, crcSum, err := w.encodeChunksStream(src, name, size, chunkSize, chunkCount, sampleLevel,
			func(chunk []byte) error {
				_, err := cw.Write(chunk)
				return err
			},
			func(comp []byte) error {
				_, err := spool.Write(comp)
				return err
			})
		if err != nil {
			return err
		}
		copied = size
		entryCRC = crcSum
		if target, dup, err := w.findDuplicate(copied, crcSum, start); err != nil {
			return err
		} else if dup {
			if err := w.rewindOutput(start); err != nil {
				return err
			}
			w.recordEntry(name, modTime, target.method, target.offset, target.compSize, copied, crcSum, target.chunkSize, target.chunks)
			return nil
		}
		totalComp := chunkSizesTotal(sizes)
		totalCost := totalComp + int64(len(sizes))*4
		if CompressionWorthwhile(copied, totalCost) {
			if _, err := w.f.Seek(start, io.SeekStart); err != nil {
				return err
			}
			w.off = start
			if _, err := spool.Seek(0, io.SeekStart); err != nil {
				return err
			}
			if _, err := io.CopyN(w.f, spool, totalComp); err != nil {
				return err
			}
			w.off = start + totalComp
			method = MethodZstd
			compSize = totalComp
			entryChunkSize = uint32(chunkSize)
			entryChunks = sizes
		} else {
			// Keep the original bytes already written at start.
			w.off = start + copied
			compSize = copied
		}
	} else {
		crcReader := io.TeeReader(src, crc)
		cw := countingWriter{w: w.f, n: &w.off}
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
			w.recordEntry(name, modTime, target.method, target.offset, target.compSize, copied, crc.Sum32(), target.chunkSize, target.chunks)
			return nil
		}
		compSize = copied
		entryCRC = crc.Sum32()
	}
	w.registerDedupTarget(copied, entryCRC, packDedupTarget{offset: start, method: method, compSize: compSize, chunkSize: entryChunkSize, chunks: entryChunks})
	w.recordEntry(name, modTime, method, start, compSize, copied, entryCRC, entryChunkSize, entryChunks)
	return nil
}

// Finalize writes the index, footer and header synchronously and closes the temp file.
func (w *Writer) Finalize() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if w.enc != nil {
		w.ReleaseEntryEncoder(w.enc)
		w.enc = nil
	}
	w.closeChunkEncoders()
	raw := EncodeIndex(w.Entries)
	stored := raw
	flags := uint32(0)
	if w.opts.Compress != "none" {
		cfg := ZstdEncoderConfig{
			Level:      zstd.SpeedFastest,
			WindowSize: encoderWindowSize(int64(len(raw)), 0),
		}
		enc, err := AcquireZstdEncoder(cfg)
		if err != nil {
			return err
		}
		comp := enc.EncodeAll(raw, nil)
		ReleaseZstdEncoder(enc, cfg)
		if len(comp) > 0 && len(comp) < len(raw) {
			stored = comp
			flags |= FlagIndexZstd
		}
	}
	indexOffset := w.off
	fw := countingWriter{w: w.f, n: &w.off}
	if _, err := fw.Write(stored); err != nil {
		return err
	}
	indexCRC := crc32.ChecksumIEEE(stored)
	footer := EncodeFooter(Footer{
		Version:     FormatVersion,
		Flags:       flags,
		IndexOffset: indexOffset,
		IndexSize:   int64(len(stored)),
		IndexRaw:    int64(len(raw)),
		IndexCRC:    indexCRC,
	})
	if _, err := fw.Write(footer); err != nil {
		return err
	}
	header := EncodeHeader(Header{
		Version:     FormatVersion,
		Flags:       flags,
		IndexOffset: indexOffset,
		IndexSize:   int64(len(stored)),
		IndexRaw:    int64(len(raw)),
		IndexCRC:    indexCRC,
		DictSize:    uint32(len(w.dict)),
		DictCRC:     crc32.ChecksumIEEE(w.dict),
	})
	if w.streaming {
		w.finalHeader = append([]byte(nil), header...)
		if w.f != nil {
			_ = w.f.Close()
			w.f = nil
		}
		w.closeSpool()
		return nil
	}
	if err := w.finishVerify(); err != nil {
		return fmt.Errorf("pack verification failed: %w", err)
	}
	if _, err := w.f.WriteAt(header, 0); err != nil {
		return err
	}
	if err := w.f.Truncate(w.off); err != nil {
		return err
	}
	if !w.opts.NoSync || w.direct || w.TmpPath == "" {
		if err := w.f.Sync(); err != nil {
			return err
		}
	}
	if err := w.f.Close(); err != nil {
		return err
	}
	w.f = nil
	w.closeSpool()
	return nil
}

// commitTemp renames the finished temporary file to its final output path.
// CommitTemp finalizes and atomically renames the temp file to the output path.
func (w *Writer) CommitTemp() error {
	if err := w.Finalize(); err != nil {
		return err
	}
	if w.TmpPath == "" {
		if w.direct {
			return errors.New("直接输出模式没有可提交的临时文件")
		}
		return nil
	}
	if err := os.Rename(w.TmpPath, w.outPath); err != nil {
		return err
	}
	w.TmpPath = ""
	return nil
}

func (w *Writer) Close() error {
	if err := w.Finalize(); err != nil {
		return err
	}
	return w.CommitTemp()
}
