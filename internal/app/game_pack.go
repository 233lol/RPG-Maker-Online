package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/httpcache"
)

var errPackChanged = errors.New("压缩包在读取期间被替换")

// packSource abstracts random byte-range reads of a pack file, either local or
// a single object in S3.
type packSource interface {
	Identity() string
	// CacheVersion returns a cache key. Local sources include size+mtime so
	// replacing the file invalidates cached indexes immediately; S3 sources
	// return a stable key and rely on cache TTL / invalidation.
	CacheVersion(ctx context.Context) (string, error)
	// ReadMeta stats the underlying pack file/object (only on index cache miss).
	ReadMeta(ctx context.Context) (packSourceMeta, error)
	// OpenRange opens [off, off+length) from the pack file. length < 0 reads to
	// the end.
	OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error)
	// CacheFiles enables decoded small-file caching.
	CacheFiles() bool
	// ReadAheadBlocks enables aligned block read-ahead for cacheable small
	// entries (used for high-latency S3 sources).
	ReadAheadBlocks() bool
}

type localPackSource struct {
	path string
}

func newLocalPackSource(p string) *localPackSource {
	return &localPackSource{path: p}
}

func (s *localPackSource) Identity() string      { return "localpack|" + s.path }
func (s *localPackSource) CacheFiles() bool      { return true }
func (s *localPackSource) ReadAheadBlocks() bool { return false }

func (s *localPackSource) stat() (os.FileInfo, error) {
	st, err := os.Stat(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errGameFileNotFound
		}
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errGameFileNotFound
	}
	return st, nil
}

func localPackCacheVersion(path string, st os.FileInfo) string {
	v := fmt.Sprintf("localpack|%s|%d|%d", path, st.Size(), st.ModTime().UnixNano())
	if change := httpcache.FileChangeTime(st); !change.IsZero() {
		v += fmt.Sprintf("|%d", change.UnixNano())
	}
	return v
}

func (s *localPackSource) CacheVersion(ctx context.Context) (string, error) {
	st, err := s.stat()
	if err != nil {
		return "", err
	}
	return localPackCacheVersion(s.path, st), nil
}

func (s *localPackSource) ReadMeta(ctx context.Context) (packSourceMeta, error) {
	st, err := s.stat()
	if err != nil {
		return packSourceMeta{}, err
	}
	return packSourceMeta{Size: st.Size(), ModTime: st.ModTime(), ETag: localFileETag(st)}, nil
}

type packFileReader struct {
	*io.SectionReader
	f *os.File
}

func (r *packFileReader) Close() error {
	return r.f.Close()
}

func (s *localPackSource) openRangeFile(off, length int64, st os.FileInfo, f *os.File) (io.ReadCloser, error) {
	if off < 0 {
		off = 0
	}
	size := st.Size()
	if off > size {
		off = size
	}
	if length < 0 {
		length = size - off
	}
	if length == 0 {
		f.Close()
		return io.NopCloser(strings.NewReader("")), nil
	}
	return &packFileReader{SectionReader: io.NewSectionReader(f, off, length), f: f}, nil
}

func (s *localPackSource) OpenRangeVersion(ctx context.Context, off, length int64, version string) (io.ReadCloser, error) {
	f, err := os.Open(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errGameFileNotFound
		}
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errGameFileNotFound
	}
	if version != "" {
		actual := localPackCacheVersion(s.path, st)
		if actual != version {
			f.Close()
			return nil, fmt.Errorf("%w: %w", errPackChanged, errPackCorrupt)
		}
	}
	return s.openRangeFile(off, length, st, f)
}

func (s *localPackSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	f, err := os.Open(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errGameFileNotFound
		}
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errGameFileNotFound
	}
	return s.openRangeFile(off, length, st, f)
}

type s3PackSource struct {
	svc    *s3Service
	bucket string
	key    string
}

func newS3PackSource(svc *s3Service, bucket, key string) *s3PackSource {
	return &s3PackSource{svc: svc, bucket: bucket, key: normalizeObjectPrefix(key)}
}

func (s *s3PackSource) Identity() string {
	return "s3pack|" + s.bucket + "|" + s.key
}
func (s *s3PackSource) CacheFiles() bool      { return true }
func (s *s3PackSource) ReadAheadBlocks() bool { return true }

func (s *s3PackSource) CacheVersion(ctx context.Context) (string, error) {
	return s.Identity(), nil
}

func (s *s3PackSource) ReadMeta(ctx context.Context) (packSourceMeta, error) {
	meta, err := s.svc.HeadObject(ctx, s.bucket, s.key)
	if err != nil {
		return packSourceMeta{}, err
	}
	return packSourceMeta{Size: meta.Size, ModTime: meta.ModTime, ETag: meta.ETag}, nil
}

func (s *s3PackSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	if off < 0 {
		off = 0
	}
	if length == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	return s.svc.GetObject(ctx, s.bucket, s.key, off, length)
}

func (s *s3PackSource) OpenRangeVersion(ctx context.Context, off, length int64, version string) (io.ReadCloser, error) {
	if off < 0 {
		off = 0
	}
	if length == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	expectedETag := ""
	prefix := s.Identity() + "|"
	if strings.HasPrefix(version, prefix) {
		expectedETag = version[len(prefix):]
	}
	body, etag, err := s.svc.GetObjectWithETag(ctx, s.bucket, s.key, off, length)
	if err != nil {
		return nil, err
	}
	if expectedETag != "" && etag != "" && etag != expectedETag {
		body.Close()
		return nil, fmt.Errorf("%w: %w", errPackChanged, errPackCorrupt)
	}
	return body, nil
}

type packRuntimeCache struct {
	indexes        *lruCache[string, *packIndex]
	sourceVersions *lruCache[string, string]
	files          *lruCache[string, []byte]
	blocks         *lruCache[string, []byte]
	blockSkip      *lruCache[string, struct{}]
	sevenz         *lruCache[string, *sevenzipArchive]
	indexFlight    flightGroup[*packIndex]
	fileFlight     flightGroup[[]byte]

	readAheadBlockSize int64

	decoderMu sync.Mutex
	decoders  map[string]*sync.Pool
}

func newPackRuntimeCache(cfg Config) *packRuntimeCache {
	totalBytes := cfg.S3CacheBytes()
	blockBytes := totalBytes / 4
	if blockBytes < 1<<20 {
		blockBytes = 1 << 20
	}
	sevenz := newLRUCache[string, *sevenzipArchive](64, 0, cfg.S3CacheTTL())
	sevenz.OnRemove = func(a *sevenzipArchive) {
		_ = a.release()
	}
	indexes := newLRUCache[string, *packIndex](128, int64(packMaxIndexBytes), cfg.S3CacheTTL())
	indexes.Sliding = true
	sourceVersions := newLRUCache[string, string](512, 0, cfg.S3CacheTTL())
	sourceVersions.Sliding = true
	files := newLRUCache[string, []byte](8192, totalBytes, cfg.S3CacheTTL())
	files.Sliding = true
	blocks := newLRUCache[string, []byte](4096, blockBytes, cfg.S3CacheTTL())
	blocks.Sliding = true
	sevenz.Sliding = true
	return &packRuntimeCache{
		indexes:            indexes,
		sourceVersions:     sourceVersions,
		files:              files,
		blocks:             blocks,
		blockSkip:          newLRUCache[string, struct{}](8192, 0, cfg.S3CacheTTL()),
		sevenz:             sevenz,
		readAheadBlockSize: cfg.PackReadAheadBlockSize(),
		decoders:           map[string]*sync.Pool{},
	}
}

func (c *packRuntimeCache) stats() *PackCacheStats {
	if c == nil {
		return nil
	}
	out := &PackCacheStats{}
	if c.indexes != nil {
		out.Indexes = c.indexes.Stats()
	}
	if c.files != nil {
		out.Files = c.files.Stats()
	}
	if c.blocks != nil {
		out.Blocks = c.blocks.Stats()
	}
	if c.blockSkip != nil {
		out.BlockSkip = c.blockSkip.Stats()
	}
	if c.sourceVersions != nil {
		out.SourceVersions = c.sourceVersions.Stats()
	}
	c.decoderMu.Lock()
	out.Decoders = len(c.decoders)
	c.decoderMu.Unlock()
	return out
}

func (c *packRuntimeCache) clear() {
	if c == nil {
		return
	}
	if c.indexes != nil {
		c.indexes.Clear()
	}
	if c.sourceVersions != nil {
		c.sourceVersions.Clear()
	}
	if c.files != nil {
		c.files.Clear()
	}
	if c.blocks != nil {
		c.blocks.Clear()
	}
	if c.blockSkip != nil {
		c.blockSkip.Clear()
	}
	if c.sevenz != nil {
		c.sevenz.Clear()
	}
	c.decoderMu.Lock()
	c.decoders = map[string]*sync.Pool{}
	c.decoderMu.Unlock()
}

func (c *packRuntimeCache) getDecoder(key string, dict []byte) (*zstd.Decoder, error) {
	if c == nil {
		return nil, nil
	}
	if key == "" && len(dict) > 0 {
		key = string(dict)
	}
	c.decoderMu.Lock()
	if c.decoders == nil {
		c.decoders = map[string]*sync.Pool{}
	}
	pool := c.decoders[key]
	if pool == nil {
		if len(c.decoders) >= 128 {
			c.decoderMu.Unlock()
			return nil, nil
		}
		dictCopy := append([]byte(nil), dict...)
		pool = &sync.Pool{New: func() any {
			dec, err := zstd.NewReader(nil, packZstdDecoderOptions(dictCopy)...)
			if err != nil {
				return err
			}
			return dec
		}}
		c.decoders[key] = pool
	}
	c.decoderMu.Unlock()
	v := pool.Get()
	if err, ok := v.(error); ok {
		return nil, err
	}
	return v.(*zstd.Decoder), nil
}

func (c *packRuntimeCache) putDecoder(key string, dec *zstd.Decoder) {
	if dec == nil {
		return
	}
	if c == nil {
		dec.Close()
		return
	}
	_ = dec.Reset(nil)
	c.decoderMu.Lock()
	if c.decoders == nil {
		c.decoders = map[string]*sync.Pool{}
	}
	pool := c.decoders[key]
	c.decoderMu.Unlock()
	if pool == nil {
		dec.Close()
		return
	}
	pool.Put(dec)
}

func readPackRange(ctx context.Context, src packSource, off, length int64) ([]byte, error) {
	if length < 0 {
		return nil, errPackCorrupt
	}
	if length > packMaxIndexBytes*2 {
		return nil, errPackCorrupt
	}
	rc, err := src.OpenRange(ctx, off, length)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, length+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != length {
		return nil, errPackCorrupt
	}
	return data, nil
}

// readPackRangeUpTo reads at most maxLen bytes from off, allowing the source
// to end before maxLen (used for the S3 index/dictionary prefix probe).
func readPackRangeUpTo(ctx context.Context, src packSource, off, maxLen int64) ([]byte, error) {
	if maxLen <= 0 || maxLen > packMaxIndexBytes*2 {
		return nil, errPackCorrupt
	}
	rc, err := src.OpenRange(ctx, off, maxLen)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxLen+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxLen {
		return nil, errPackCorrupt
	}
	return data, nil
}

const (
	// Index data is fetched in bounded ranges and parsed as a stream, so even
	// a multi-hundred-MiB index never needs to be held in memory in full.
	packIndexChunkSize = 1 << 20
	packIndexBufSize   = 64 << 10
)

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// packChunkReader streams an absolute byte range of a pack source in bounded
// chunks. Local packs read with SectionReader; S3 packs issue chunked Range
// GETs instead of one giant response.
type packChunkReader struct {
	ctx       context.Context
	src       packSource
	pos       int64
	end       int64
	chunkSize int64
	buf       []byte
	bufOff    int
}

func newPackChunkReader(ctx context.Context, src packSource, off, length int64) *packChunkReader {
	return &packChunkReader{ctx: ctx, src: src, pos: off, end: off + length, chunkSize: packIndexChunkSize}
}

func (r *packChunkReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.bufOff >= len(r.buf) {
		if r.pos >= r.end {
			return 0, io.EOF
		}
		n := r.end - r.pos
		if n > r.chunkSize {
			n = r.chunkSize
		}
		rc, err := r.src.OpenRange(r.ctx, r.pos, n)
		if err != nil {
			return 0, err
		}
		if cap(r.buf) < int(n) {
			r.buf = make([]byte, n)
		} else {
			r.buf = r.buf[:n]
		}
		_, readErr := io.ReadFull(rc, r.buf)
		closeErr := rc.Close()
		if readErr != nil {
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				return 0, errPackCorrupt
			}
			return 0, readErr
		}
		if closeErr != nil {
			return 0, closeErr
		}
		r.bufOff = 0
		r.pos += n
	}
	n := copy(p, r.buf[r.bufOff:])
	r.bufOff += n
	return n, nil
}

func normalizeIndexError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errPackCorrupt) || errors.Is(err, errPackFormat) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if isStorageUnavailable(err) || storageErrorIsNotFound(err) {
		return err
	}
	return fmt.Errorf("%w: %v", errPackCorrupt, err)
}

// packIndexCacheCost estimates the actual memory retained by a parsed index
// (entry structs, their backing array and path strings) for LRU accounting.
func packIndexCacheCost(idx *packIndex) int64 {
	if idx == nil {
		return 0
	}
	const entryStructBytes = 96
	cost := int64(cap(idx.Entries))*entryStructBytes + int64(len(idx.Dict))
	for i := range idx.Entries {
		cost += int64(len(idx.Entries[i].Name)) + int64(len(idx.Entries[i].Chunks))*4
	}
	if cost <= 0 {
		cost = 1
	}
	return cost
}

func loadPackIndexVersioned(ctx context.Context, src packSource, cache *packRuntimeCache) (*packIndex, string, error) {
	if s3src, ok := src.(*s3PackSource); ok {
		return loadS3PackIndexVersioned(ctx, s3src, cache)
	}
	ver, err := src.CacheVersion(ctx)
	if err != nil {
		return nil, "", err
	}
	if cache == nil {
		idx, err := loadPackIndexUncached(ctx, src)
		if err == nil {
			idx.Version = ver
		}
		return idx, ver, err
	}
	if idx, ok := cache.indexes.Get(ver); ok {
		return idx, ver, nil
	}
	idx, err := cache.indexFlight.Do(ver, func() (*packIndex, error) {
		if idx, ok := cache.indexes.Get(ver); ok {
			return idx, nil
		}
		idx, err := loadPackIndexUncached(ctx, src)
		if err != nil {
			return nil, err
		}
		idx.Version = ver
		cache.indexes.Put(ver, idx, packIndexCacheCost(idx))
		return idx, nil
	})
	if err != nil {
		return nil, "", err
	}
	return idx, ver, nil
}

func loadPackIndexUncachedS3WithETag(ctx context.Context, src *s3PackSource) (*packIndex, string, error) {
	body, etag, err := src.svc.GetObjectWithETag(ctx, src.bucket, src.key, 0, packS3IndexPrefixProbe)
	if err != nil {
		return nil, "", err
	}
	prefix, readErr := io.ReadAll(io.LimitReader(body, packS3IndexPrefixProbe+1))
	closeErr := body.Close()
	if readErr != nil {
		return nil, "", readErr
	}
	if closeErr != nil && readErr == nil {
		return nil, "", closeErr
	}
	if int64(len(prefix)) > packS3IndexPrefixProbe || int64(len(prefix)) < packHeaderSize {
		return nil, "", errPackCorrupt
	}
	header, err := parsePackHeader(prefix[:packHeaderSize])
	if err != nil {
		return nil, "", err
	}
	idx, err := loadPackIndexFromHeaderS3(ctx, src, header, prefix)
	if err != nil {
		return nil, "", err
	}
	return idx, etag, nil
}

// loadPackIndexFromHeaderS3 loads the remaining dictionary bytes (if the
// prefix probe did not cover the whole dictionary) and the index together.
// The index is fetched as a single range instead of 1 MiB chunk requests, and
// any separate dictionary remainder download runs in parallel with it, cutting
// cold-start round trips and request count.
func loadPackIndexFromHeaderS3(ctx context.Context, src *s3PackSource, header packHeader, prefix []byte) (*packIndex, error) {
	prefixLen := int64(len(prefix))
	dictStart := int64(packHeaderSize)
	dictEnd := dictStart + int64(header.DictSize)
	var dictPrefix []byte
	var dictFetchOff, dictFetchLen int64
	if header.DictSize > 0 {
		haveEnd := prefixLen
		if haveEnd > dictEnd {
			haveEnd = dictEnd
		}
		if haveEnd > dictStart {
			dictPrefix = prefix[dictStart:haveEnd]
		}
		if haveEnd < dictEnd {
			dictFetchOff = haveEnd
			dictFetchLen = dictEnd - haveEnd
		}
	}
	idxStart := header.IndexOffset
	idxEnd := idxStart + header.IndexSize
	var idxPrefix []byte
	var idxFetchOff, idxFetchLen int64
	if prefixLen > idxStart {
		haveEnd := prefixLen
		if haveEnd > idxEnd {
			haveEnd = idxEnd
		}
		if haveEnd > idxStart {
			idxPrefix = prefix[idxStart:haveEnd]
		}
		idxFetchOff = haveEnd
		idxFetchLen = idxEnd - haveEnd
	} else {
		idxFetchOff = idxStart
		idxFetchLen = header.IndexSize
	}
	if idxFetchLen > packS3IndexSingleFetchMax {
		// Very large indexes keep the bounded streaming chunk path.
		return loadPackIndexFromHeaderPrefix(ctx, src, header, prefix)
	}
	var dictRest, idxRest []byte
	var dictErr, idxErr error
	var wg sync.WaitGroup
	if dictFetchLen > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dictRest, dictErr = readPackRange(ctx, src, dictFetchOff, dictFetchLen)
		}()
	}
	if idxFetchLen > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			idxRest, idxErr = readPackRange(ctx, src, idxFetchOff, idxFetchLen)
		}()
	}
	wg.Wait()
	if dictErr != nil {
		return nil, dictErr
	}
	if idxErr != nil {
		return nil, idxErr
	}
	var dict []byte
	if header.DictSize > 0 {
		dict = make([]byte, 0, int(header.DictSize))
		dict = append(dict, dictPrefix...)
		dict = append(dict, dictRest...)
		if crc32.ChecksumIEEE(dict) != header.DictCRC {
			return nil, errPackCorrupt
		}
	}
	idxBytes := make([]byte, 0, int(header.IndexSize))
	idxBytes = append(idxBytes, idxPrefix...)
	idxBytes = append(idxBytes, idxRest...)
	if int64(len(idxBytes)) != header.IndexSize {
		return nil, errPackCorrupt
	}
	return parsePackIndexStored(bytes.NewReader(idxBytes), header, dict)
}

func loadS3PackIndexVersioned(ctx context.Context, src *s3PackSource, cache *packRuntimeCache) (*packIndex, string, error) {
	identity := src.Identity()
	if cache == nil {
		idx, etag, err := loadPackIndexUncachedS3WithETag(ctx, src)
		if err != nil {
			return nil, "", err
		}
		ver := identity
		if etag != "" {
			ver += "|" + etag
		}
		idx.Version = ver
		return idx, ver, nil
	}
	loadFromSource := func(ver string) (*packIndex, error) {
		if idx, ok := cache.indexes.Get(ver); ok {
			return idx, nil
		}
		return cache.indexFlight.Do(ver, func() (*packIndex, error) {
			if idx, ok := cache.indexes.Get(ver); ok {
				return idx, nil
			}
			idx, err := loadPackIndexUncached(ctx, src)
			if err != nil {
				return nil, err
			}
			idx.Version = ver
			cache.indexes.Put(ver, idx, packIndexCacheCost(idx))
			return idx, nil
		})
	}
	if ver, ok := cache.sourceVersions.Get(identity); ok {
		idx, err := loadFromSource(ver)
		if err != nil {
			return nil, "", err
		}
		return idx, ver, nil
	}
	_, err := cache.indexFlight.Do("s3ver|"+identity, func() (*packIndex, error) {
		if ver, ok := cache.sourceVersions.Get(identity); ok {
			if idx, ok := cache.indexes.Get(ver); ok {
				return idx, nil
			}
			_, err := loadFromSource(ver)
			return nil, err
		}
		idx, etag, err := loadPackIndexUncachedS3WithETag(ctx, src)
		if err != nil {
			return nil, err
		}
		ver := identity
		if etag != "" {
			ver += "|" + etag
		}
		idx.Version = ver
		cache.sourceVersions.Put(identity, ver, 0)
		cache.indexes.Put(ver, idx, packIndexCacheCost(idx))
		return idx, nil
	})
	if err != nil {
		return nil, "", err
	}
	ver, ok := cache.sourceVersions.Get(identity)
	if !ok {
		ver = identity
	}
	idx, err := loadFromSource(ver)
	if err != nil {
		return nil, "", err
	}
	return idx, ver, nil
}

func loadPackIndex(ctx context.Context, src packSource, cache *packRuntimeCache) (*packIndex, error) {
	idx, _, err := loadPackIndexVersioned(ctx, src, cache)
	return idx, err
}

const (
	packS3IndexPrefixProbe    = packHeaderSize + 64<<10
	packS3IndexSingleFetchMax = 16 << 20
)

func loadPackIndexUncached(ctx context.Context, src packSource) (*packIndex, error) {
	switch s := src.(type) {
	case *s3PackSource:
		idx, _, err := loadPackIndexUncachedS3WithETag(ctx, s)
		return idx, err
	case *smbPackSource:
		prefix, err := readPackRangeUpTo(ctx, src, 0, packS3IndexPrefixProbe)
		if err != nil {
			return nil, err
		}
		if int64(len(prefix)) < packHeaderSize {
			return nil, errPackCorrupt
		}
		header, err := parsePackHeader(prefix[:packHeaderSize])
		if err != nil {
			return nil, err
		}
		return loadPackIndexFromHeaderPrefix(ctx, src, header, prefix)
	}
	hdrBytes, err := readPackRange(ctx, src, 0, packHeaderSize)
	if err != nil {
		return nil, err
	}
	header, err := parsePackHeader(hdrBytes)
	if err != nil {
		return nil, err
	}
	return loadPackIndexFromHeader(ctx, src, header)
}

func loadPackIndexFromHeader(ctx context.Context, src packSource, header packHeader) (*packIndex, error) {
	return loadPackIndexFromHeaderPrefix(ctx, src, header, nil)
}

func loadPackIndexFromHeaderPrefix(ctx context.Context, src packSource, header packHeader, prefix []byte) (*packIndex, error) {
	var dict []byte
	if header.DictSize > 0 {
		dictStart := int64(packHeaderSize)
		dictEnd := dictStart + int64(header.DictSize)
		prefixLen := int64(len(prefix))
		var err error
		switch {
		case prefixLen >= dictEnd:
			dict = append([]byte(nil), prefix[dictStart:dictEnd]...)
		case prefixLen > dictStart:
			rest, readErr := readPackRange(ctx, src, prefixLen, dictEnd-prefixLen)
			if readErr != nil {
				return nil, readErr
			}
			dict = make([]byte, 0, int(header.DictSize))
			dict = append(dict, prefix[dictStart:]...)
			dict = append(dict, rest...)
		default:
			dict, err = readPackRange(ctx, src, dictStart, int64(header.DictSize))
			if err != nil {
				return nil, err
			}
		}
		if crc32.ChecksumIEEE(dict) != header.DictCRC {
			return nil, errPackCorrupt
		}
	}
	var chunk io.Reader
	if int64(len(prefix)) > header.IndexOffset {
		avail := int64(len(prefix)) - header.IndexOffset
		if avail > header.IndexSize {
			avail = header.IndexSize
		}
		prefixPart := bytes.NewReader(prefix[header.IndexOffset : header.IndexOffset+avail])
		if avail == header.IndexSize {
			chunk = prefixPart
		} else {
			chunk = io.MultiReader(prefixPart,
				newPackChunkReader(ctx, src, header.IndexOffset+avail, header.IndexSize-avail))
		}
	} else {
		chunk = newPackChunkReader(ctx, src, header.IndexOffset, header.IndexSize)
	}
	return parsePackIndexStored(chunk, header, dict)
}

func parsePackIndexStored(chunk io.Reader, header packHeader, dict []byte) (*packIndex, error) {
	if header.Flags&packFlagIndexZstd == 0 && header.IndexRaw != header.IndexSize {
		return nil, errPackCorrupt
	}
	dataStart := int64(packHeaderSize) + int64(header.DictSize)
	storedHash := crc32.NewIEEE()
	stored := &countingReader{r: io.TeeReader(chunk, storedHash)}
	var dec *zstd.Decoder
	var stream io.Reader = stored
	if header.Flags&packFlagIndexZstd != 0 {
		var err error
		dec, err = zstd.NewReader(stored, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
		if err != nil {
			return nil, normalizeIndexError(err)
		}
		stream = dec
	}
	br := bufio.NewReaderSize(stream, packIndexBufSize)
	idx, parseErr := parsePackIndexStream(br, header.IndexRaw, dataStart, header.IndexOffset)
	if parseErr == nil {
		// The uncompressed index must contain exactly IndexRaw bytes; any
		// extra byte means the header size or compressed stream is invalid.
		if _, extraErr := br.ReadByte(); extraErr != io.EOF {
			if extraErr == nil {
				parseErr = errPackCorrupt
			} else {
				parseErr = extraErr
			}
		}
	}
	if dec != nil {
		dec.Close()
	}
	if parseErr != nil {
		return nil, normalizeIndexError(parseErr)
	}
	// Drain any trailing stored/index bytes and verify the stored CRC and size.
	if _, err := io.Copy(io.Discard, stored); err != nil {
		return nil, normalizeIndexError(err)
	}
	if stored.n != header.IndexSize {
		return nil, errPackCorrupt
	}
	if storedHash.Sum32() != header.IndexCRC {
		return nil, errPackCorrupt
	}
	idx.DataStart = dataStart
	idx.DataLimit = header.IndexOffset
	idx.Dict = dict
	if len(dict) > 0 {
		idx.DictKey = string(dict)
	}
	return idx, nil
}

func packIndexList(idx *packIndex, rel string) ([]gameDirEntry, error) {
	prefix := ""
	if rel != "" {
		prefix = rel + "/"
	}
	i := sort.Search(len(idx.Entries), func(i int) bool { return idx.Entries[i].Name >= prefix })
	out := make([]gameDirEntry, 0, 16)
	seenDir := map[string]bool{}
	for ; i < len(idx.Entries); i++ {
		name := idx.Entries[i].Name
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			break
		}
		rest := name[len(prefix):]
		if rest == "" {
			continue
		}
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			d := rest[:j]
			if d != "" && !seenDir[d] {
				seenDir[d] = true
				out = append(out, gameDirEntry{Name: d, IsDir: true})
			}
			continue
		}
		out = append(out, gameDirEntry{Name: rest, IsDir: false, Size: idx.Entries[i].Size})
	}
	if len(out) == 0 {
		return nil, errGameFileNotFound
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

type closeFunc func() error

func (f closeFunc) Close() error { return f() }

type packMultiCloser struct {
	io.Reader
	closers []io.Closer
}

func (m *packMultiCloser) Close() error {
	var first error
	for _, c := range m.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

type packGameFS struct {
	src             packSource
	cache           *packRuntimeCache
	webPrefix       string
	identity        string
	cachedFileLimit int64
	loadIndexFunc   func(context.Context) (*packIndex, error)
	openEntryFunc   func(context.Context, *packIndex, *packEntry, int64, int64) (io.ReadCloser, error)
}

func newPackGameFS(src packSource, cache *packRuntimeCache, webPrefix string, cachedFileLimit int64) *packGameFS {
	webPrefix = normalizeObjectPrefix(webPrefix)
	return &packGameFS{
		src: src, cache: cache, webPrefix: webPrefix,
		identity:        "pack|" + src.Identity() + "|" + webPrefix,
		cachedFileLimit: cachedFileLimit,
	}
}

func (p *packGameFS) Identity() string { return p.identity }

func (p *packGameFS) CachedFileLimit() int64 {
	if p.src.CacheFiles() {
		return p.cachedFileLimit
	}
	return 0
}

func (p *packGameFS) index(ctx context.Context) (*packIndex, error) {
	if p.loadIndexFunc != nil {
		return p.loadIndexFunc(ctx)
	}
	return loadPackIndex(ctx, p.src, p.cache)
}

func (p *packGameFS) indexVersioned(ctx context.Context) (*packIndex, string, error) {
	if p.loadIndexFunc != nil {
		idx, err := p.loadIndexFunc(ctx)
		if err != nil {
			return nil, "", err
		}
		ver, err := p.src.CacheVersion(ctx)
		if err != nil {
			return nil, "", err
		}
		return idx, ver, nil
	}
	return loadPackIndexVersioned(ctx, p.src, p.cache)
}

func (p *packGameFS) entry(ctx context.Context, rel string) (*packEntry, *packIndex, error) {
	clean, ok := cleanGameRel(rel)
	if !ok || clean == "" {
		return nil, nil, errGameFileNotFound
	}
	idx, err := p.index(ctx)
	if err != nil {
		return nil, nil, err
	}
	e, ok := idx.Lookup(clean)
	if !ok {
		return nil, nil, errGameFileNotFound
	}
	return e, idx, nil
}

func packFileInfo(e *packEntry) gameFileInfo {
	return gameFileInfo{Size: e.Size, ModTime: time.Unix(e.ModTime, 0), ETag: packEntryETag(e)}
}

func (p *packGameFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	e, _, err := p.entry(ctx, rel)
	if err != nil {
		return gameFileInfo{}, err
	}
	return packFileInfo(e), nil
}

type packVersionedSource interface {
	OpenRangeVersion(ctx context.Context, off, length int64, version string) (io.ReadCloser, error)
}

func (p *packGameFS) openSourceRange(ctx context.Context, idx *packIndex, off, length int64) (io.ReadCloser, error) {
	if idx == nil || idx.Version == "" {
		return p.src.OpenRange(ctx, off, length)
	}
	switch p.src.(type) {
	case *localPackSource, *s3PackSource:
		if vs, ok := p.src.(packVersionedSource); ok {
			return vs.OpenRangeVersion(ctx, off, length, idx.Version)
		}
	}
	return p.src.OpenRange(ctx, off, length)
}

func (p *packGameFS) openEntry(ctx context.Context, idx *packIndex, e *packEntry, offset, length int64) (io.ReadCloser, error) {
	if offset < 0 {
		offset = 0
	}
	if offset >= e.Size || length == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	if length < 0 || offset+length > e.Size {
		length = e.Size - offset
	}
	if p.openEntryFunc != nil {
		return p.openEntryFunc(ctx, idx, e, offset, length)
	}
	if e.Method == packMethodStore {
		return p.openSourceRange(ctx, idx, e.Offset+offset, length)
	}
	if e.Method != packMethodZstd {
		return nil, errPackCorrupt
	}
	return p.openChunkedEntry(ctx, idx, e, offset, length)
}

type packChunkedReader struct {
	body       io.ReadCloser
	dict       []byte
	dictKey    string
	cache      *packRuntimeCache
	chunkSize  uint32
	sizes      []uint32
	uncompSize int64
	startChunk int
	next       int
	skip       int64
	remaining  int64
	lr         io.LimitedReader
	buf        []byte
	pos        int
	dec        *zstd.Decoder
	closed     bool
}

func (r *packChunkedReader) Read(p []byte) (int, error) {
	if r.closed || r.remaining <= 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	for r.pos >= len(r.buf) {
		r.buf = nil
		r.pos = 0
		if r.next >= len(r.sizes) {
			return 0, errPackCorrupt
		}
		compLen := int64(r.sizes[r.next])
		r.lr = io.LimitedReader{R: r.body, N: compLen}
		lr := &r.lr
		var err error
		if r.dec == nil && r.cache != nil {
			r.dec, err = r.cache.getDecoder(r.dictKey, r.dict)
		}
		if err != nil {
			return 0, fmt.Errorf("%w: %v", errPackCorrupt, err)
		}
		if r.dec == nil {
			r.dec, err = zstd.NewReader(lr, packZstdDecoderOptions(r.dict)...)
		} else {
			err = r.dec.Reset(lr)
		}
		if err != nil {
			return 0, fmt.Errorf("%w: %v", errPackCorrupt, err)
		}
		chunkIdx := r.startChunk + r.next
		want := packChunkUncompressedLen(r.uncompSize, r.chunkSize, chunkIdx)
		skip := int64(0)
		if r.next == 0 {
			skip = r.skip
		}
		if skip > want {
			r.dec.Close()
			r.dec = nil
			return 0, errPackCorrupt
		}
		if skip > 0 {
			if _, err := io.CopyN(io.Discard, r.dec, skip); err != nil {
				r.dec.Close()
				r.dec = nil
				return 0, fmt.Errorf("%w: %v", errPackCorrupt, err)
			}
		}
		available := want - skip
		take := available
		partial := false
		if take > r.remaining {
			take = r.remaining
			partial = true
		}
		if take <= 0 {
			r.dec.Close()
			r.dec = nil
			return 0, errPackCorrupt
		}
		// Decode directly into the caller's buffer when it is large enough;
		// full-file reads then avoid an intermediate chunk allocation/copy.
		direct := len(p) >= int(take)
		var target []byte
		if direct {
			target = p[:take]
		} else {
			if cap(r.buf) < int(take) {
				r.buf = make([]byte, take)
			} else {
				r.buf = r.buf[:take]
			}
			target = r.buf
		}
		if _, err := io.ReadFull(r.dec, target); err != nil {
			r.dec.Close()
			r.dec = nil
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return 0, errPackCorrupt
			}
			return 0, fmt.Errorf("%w: %v", errPackCorrupt, err)
		}
		if !partial {
			var extra [1]byte
			if n, extraErr := io.ReadFull(r.dec, extra[:]); n > 0 {
				r.dec.Close()
				r.dec = nil
				return 0, errPackCorrupt
			} else if extraErr != nil && !errors.Is(extraErr, io.EOF) && !errors.Is(extraErr, io.ErrUnexpectedEOF) {
				r.dec.Close()
				r.dec = nil
				return 0, fmt.Errorf("%w: %v", errPackCorrupt, extraErr)
			}
			if _, drainErr := io.Copy(io.Discard, lr); drainErr != nil {
				r.dec.Close()
				r.dec = nil
				return 0, fmt.Errorf("%w: %v", errPackCorrupt, drainErr)
			}
			_ = r.dec.Reset(nil)
		} else {
			// The requested range ends inside this chunk; abort the decoder
			// instead of decompressing the rest of the chunk.
			r.dec.Close()
			r.dec = nil
		}
		r.next++
		if direct {
			r.remaining -= take
			return int(take), nil
		}
	}
	n := copy(p, r.buf[r.pos:])
	r.pos += n
	r.remaining -= int64(n)
	return n, nil
}

func (r *packChunkedReader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	if r.dec != nil {
		if r.cache != nil {
			r.cache.putDecoder(r.dictKey, r.dec)
		} else {
			r.dec.Close()
		}
		r.dec = nil
	}
	if r.body != nil {
		return r.body.Close()
	}
	return nil
}

const (
	packChunkPrefetchChunkSize = 4 << 20
	packChunkPrefetchWorkers   = 4
	// Below ~8 MiB compressed, single-connection streaming overlaps
	// decompression and is faster on a local link; large entries benefit from
	// parallel ranges.
	packChunkPrefetchMinSpan = 8 << 20
)

type packRangeChunk struct {
	start int64
	data  []byte
}

// packRangePrefetchReader prefetches a compressed pack range with several
// concurrent Range GETs and delivers the bytes in order. Compressed entries
// larger than one prefetch chunk use it so S3 downloads overlap with zstd
// decompression instead of streaming over a single connection.
type packRangePrefetchReader struct {
	ctx       context.Context
	cancel    context.CancelFunc
	end       int64
	nextRead  int64
	results   chan packRangeChunk
	errCh     chan error
	pending   map[int64][]byte
	cur       []byte
	curOff    int
	wg        sync.WaitGroup
	closeOnce sync.Once
}

func newPackRangePrefetchReader(ctx context.Context, start, end int64, fetch func(context.Context, int64, int64) ([]byte, error)) io.ReadCloser {
	rctx, cancel := context.WithCancel(ctx)
	r := &packRangePrefetchReader{
		ctx: rctx, cancel: cancel, end: end, nextRead: start,
		results: make(chan packRangeChunk, packChunkPrefetchWorkers),
		errCh:   make(chan error, 1),
		pending: make(map[int64][]byte),
	}
	type job struct{ start, end int64 }
	jobs := make(chan job)
	for i := 0; i < packChunkPrefetchWorkers; i++ {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			for j := range jobs {
				data, err := fetch(rctx, j.start, j.end-j.start)
				if err != nil {
					select {
					case r.errCh <- err:
					default:
					}
					cancel()
					return
				}
				select {
				case r.results <- packRangeChunk{start: j.start, data: data}:
				case <-rctx.Done():
					return
				}
			}
		}()
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer close(jobs)
		for off := start; off < end; off += packChunkPrefetchChunkSize {
			next := off + packChunkPrefetchChunkSize
			if next > end {
				next = end
			}
			select {
			case jobs <- job{start: off, end: next}:
			case <-rctx.Done():
				return
			}
		}
	}()
	return r
}

func (r *packRangePrefetchReader) loadNextChunk() error {
	for {
		if data, ok := r.pending[r.nextRead]; ok {
			delete(r.pending, r.nextRead)
			r.cur = data
			r.nextRead += int64(len(data))
			return nil
		}
		select {
		case chunk := <-r.results:
			if chunk.start == r.nextRead {
				r.cur = chunk.data
				r.nextRead += int64(len(chunk.data))
				return nil
			}
			r.pending[chunk.start] = chunk.data
		case err := <-r.errCh:
			return err
		case <-r.ctx.Done():
			select {
			case err := <-r.errCh:
				return err
			default:
			}
			return r.ctx.Err()
		}
	}
}

func (r *packRangePrefetchReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.curOff >= len(r.cur) {
		r.cur = nil
		r.curOff = 0
		if r.nextRead >= r.end {
			return 0, io.EOF
		}
		if err := r.loadNextChunk(); err != nil {
			return 0, err
		}
	}
	n := copy(p, r.cur[r.curOff:])
	r.curOff += n
	return n, nil
}

func (r *packRangePrefetchReader) Close() error {
	r.closeOnce.Do(func() {
		r.cancel()
		r.wg.Wait()
	})
	return nil
}

func (p *packGameFS) openChunkedEntry(ctx context.Context, idx *packIndex, e *packEntry, offset, length int64) (io.ReadCloser, error) {
	if e.ChunkSize == 0 || len(e.Chunks) == 0 {
		return nil, errPackCorrupt
	}
	chunkSize := int64(e.ChunkSize)
	first := int(offset / chunkSize)
	last := int((offset + length - 1) / chunkSize)
	if first < 0 || last < first || last >= len(e.Chunks) {
		return nil, errPackCorrupt
	}
	var startRel, endRel int64
	for i := 0; i <= last; i++ {
		if i == first {
			startRel = endRel
		}
		endRel += int64(e.Chunks[i])
	}
	if startRel < 0 || endRel <= startRel {
		return nil, errPackCorrupt
	}
	compSpan := endRel - startRel
	absStart := e.Offset + startRel
	var body io.ReadCloser
	if _, ok := p.src.(*s3PackSource); ok && compSpan > packChunkPrefetchMinSpan {
		fetch := func(fctx context.Context, off, n int64) ([]byte, error) {
			rc, err := p.openSourceRange(fctx, idx, off, n)
			if err != nil {
				return nil, err
			}
			data, readErr := io.ReadAll(io.LimitReader(rc, n+1))
			closeErr := rc.Close()
			if readErr != nil {
				return nil, fmt.Errorf("%w: %v", errStorageUnavailable, readErr)
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if int64(len(data)) != n {
				return nil, fmt.Errorf("%w: short pack prefetch range", errStorageUnavailable)
			}
			return data, nil
		}
		body = newPackRangePrefetchReader(ctx, absStart, absStart+compSpan, fetch)
	} else {
		var err error
		body, err = p.openSourceRange(ctx, idx, absStart, compSpan)
		if err != nil {
			return nil, err
		}
	}
	dict, dictKey := packIndexDict(idx)
	return &packChunkedReader{
		body: body, dict: dict, dictKey: dictKey, cache: p.cache, chunkSize: e.ChunkSize,
		sizes: e.Chunks[first : last+1], uncompSize: e.Size,
		startChunk: first, skip: offset - int64(first)*chunkSize,
		remaining: length,
	}, nil
}

func (p *packGameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	for attempt := 0; ; attempt++ {
		e, idx, err := p.entry(ctx, rel)
		if err != nil {
			return nil, gameFileInfo{}, err
		}
		rc, err := p.openEntry(ctx, idx, e, offset, length)
		if err != nil {
			if attempt == 0 && errors.Is(err, errPackChanged) {
				p.invalidateVersion(idx.Version)
				continue
			}
			return nil, gameFileInfo{}, err
		}
		return rc, packFileInfo(e), nil
	}
}

const (
	// localPackCacheFileLimit caps decoded small-file caching for local packs;
	// it shares the pack content cache with S3-backed packs.
	localPackCacheFileLimit = 1 << 20

	// S3 pack small-file read-ahead: a cacheable small entry miss fetches an
	// aligned block covering neighboring entries when at least two cacheable
	// entries fit inside it. This turns the many small Range GETs issued while
	// an RPG Maker engine loads its data files into a few block requests.
	defaultPackReadAheadKB   = config.DefaultPackReadAheadKB
	packS3ReadAheadBlockSize = defaultPackReadAheadKB << 10
	packS3ReadAheadMinFiles  = 2
)

// readAheadBlock returns the aligned block containing e when e fits inside it.
// Only .rmopk indexes have dataStart/dataLimit set.
func (p *packGameFS) readAheadBlockSize() int64 {
	if p.cache != nil && p.cache.readAheadBlockSize > 0 {
		return p.cache.readAheadBlockSize
	}
	return packS3ReadAheadBlockSize
}

func (p *packGameFS) readAheadBlock(idx *packIndex, e *packEntry) (int64, int64, bool) {
	blockSize := p.readAheadBlockSize()
	if idx == nil || idx.DataStart < packHeaderSize || idx.DataLimit <= idx.DataStart ||
		e.CompSize <= 0 || e.CompSize > blockSize {
		return 0, 0, false
	}
	if e.Offset < idx.DataStart || e.Offset+e.CompSize > idx.DataLimit {
		return 0, 0, false
	}
	rel := e.Offset - idx.DataStart
	blockStart := idx.DataStart + (rel/blockSize)*blockSize
	blockEnd := blockStart + blockSize
	if blockEnd > idx.DataLimit {
		blockEnd = idx.DataLimit
	}
	if e.Offset+e.CompSize > blockEnd {
		return 0, 0, false
	}
	return blockStart, blockEnd - blockStart, true
}

func (p *packGameFS) countCacheableEntriesInBlock(idx *packIndex, blockStart, blockEnd int64, maxFile int64) int {
	seenOffsets := make(map[int64]struct{})
	blockSize := blockEnd - blockStart
	for _, i := range idx.EntryIndicesByOffset(blockStart, blockEnd) {
		x := &idx.Entries[i]
		if x.Size <= 0 || x.CompSize <= 0 || x.CompSize > blockSize {
			continue
		}
		if maxFile > 0 && x.Size > maxFile {
			continue
		}
		if x.Offset < blockStart || x.Offset+x.CompSize > blockEnd {
			continue
		}
		if _, seen := seenOffsets[x.Offset]; seen {
			continue
		}
		seenOffsets[x.Offset] = struct{}{}
		if len(seenOffsets) >= packS3ReadAheadMinFiles {
			return len(seenOffsets)
		}
	}
	return len(seenOffsets)
}

func entryDataFromBlock(idx *packIndex, e *packEntry, block []byte, blockStart int64) ([]byte, error) {
	return entryDataFromBlockWithCache(nil, idx, e, block, blockStart)
}

func packIndexDict(idx *packIndex) ([]byte, string) {
	if idx == nil {
		return nil, ""
	}
	dict := idx.Dict
	if len(dict) == 0 {
		return nil, ""
	}
	key := idx.DictKey
	if key == "" {
		key = string(dict)
	}
	return dict, key
}

func entryDataFromBlockWithCache(cache *packRuntimeCache, idx *packIndex, e *packEntry, block []byte, blockStart int64) ([]byte, error) {
	off := e.Offset - blockStart
	if off < 0 || e.CompSize < 0 || off+e.CompSize > int64(len(block)) {
		return nil, errPackCorrupt
	}
	span := block[off : off+e.CompSize]
	switch e.Method {
	case packMethodStore:
		if e.CompSize != e.Size || int64(len(span)) != e.Size {
			return nil, errPackCorrupt
		}
		return append([]byte(nil), span...), nil
	case packMethodZstd:
		if e.Size <= 0 || e.ChunkSize == 0 || len(e.Chunks) == 0 {
			return nil, errPackCorrupt
		}
		expected := (e.Size + int64(e.ChunkSize) - 1) / int64(e.ChunkSize)
		if expected != int64(len(e.Chunks)) {
			return nil, errPackCorrupt
		}
		for _, size := range e.Chunks {
			if size == 0 {
				return nil, errPackCorrupt
			}
		}
		dict, dictKey := packIndexDict(idx)
		cr := &packChunkedReader{
			body:       io.NopCloser(bytes.NewReader(span)),
			dict:       dict,
			dictKey:    dictKey,
			cache:      cache,
			chunkSize:  e.ChunkSize,
			sizes:      e.Chunks,
			uncompSize: e.Size,
			remaining:  e.Size,
		}
		data := make([]byte, e.Size)
		_, err := io.ReadFull(cr, data)
		closeErr := cr.Close()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, errPackCorrupt
			}
			return nil, fmt.Errorf("%w: %v", errPackCorrupt, err)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("%w: %v", errPackCorrupt, closeErr)
		}
		return data, nil
	default:
		return nil, errPackCorrupt
	}
}

// readEntryForCache loads a full cacheable entry, optionally via a cached
// aligned read-ahead block on S3-backed packs.
func (p *packGameFS) readEntryForCache(ctx context.Context, ver string, idx *packIndex, e *packEntry) ([]byte, error) {
	if p.src.ReadAheadBlocks() && p.cache != nil && p.cache.files != nil && p.cachedFileLimit > 0 &&
		e.Size > 0 && e.Size <= p.cachedFileLimit {
		if blockStart, blockLen, ok := p.readAheadBlock(idx, e); ok {
			blockKey := fmt.Sprintf("%s|block|%d|%d", ver, blockStart, blockLen)
			if p.cache.blocks == nil {
				return p.readEntryData(ctx, idx, e, e.Size)
			}
			if block, hit := p.cache.blocks.Get(blockKey); hit {
				return entryDataFromBlockWithCache(p.cache, idx, e, block, blockStart)
			}
			skipKey := fmt.Sprintf("%s|skipblock|%d|%d|%d", ver, blockStart, blockLen, p.cachedFileLimit)
			if _, skip := p.cache.blockSkip.Get(skipKey); !skip {
				if p.countCacheableEntriesInBlock(idx, blockStart, blockStart+blockLen, p.cachedFileLimit) < packS3ReadAheadMinFiles {
					p.cache.blockSkip.Put(skipKey, struct{}{}, 0)
				} else {
					block, err := p.cache.fileFlight.Do(blockKey, func() ([]byte, error) {
						if cached, ok := p.cache.blocks.Get(blockKey); ok {
							return cached, nil
						}
						data, err := readPackRange(ctx, p.src, blockStart, blockLen)
						if err != nil {
							return nil, err
						}
						p.cache.blocks.Put(blockKey, data, int64(len(data)))
						return data, nil
					})
					if err != nil {
						return nil, err
					}
					return entryDataFromBlockWithCache(p.cache, idx, e, block, blockStart)
				}
			}
		}
	}
	return p.readEntryData(ctx, idx, e, e.Size)
}

func (p *packGameFS) readFileWithEntry(ctx context.Context, ver string, idx *packIndex, e *packEntry, limit int64) ([]byte, error) {
	cacheKey := ver + "|files|" + e.Name
	if p.src.CacheFiles() && p.cache != nil && p.cache.files != nil && p.cachedFileLimit > 0 {
		if data, ok := p.cache.files.Get(cacheKey); ok {
			if int64(len(data)) > limit {
				data = data[:limit]
			}
			return data, nil
		}
	}
	if e.Size <= 0 {
		return []byte{}, nil
	}
	cacheable := p.src.CacheFiles() && p.cache != nil && p.cache.files != nil &&
		p.cachedFileLimit > 0 && e.Size <= limit && e.Size <= p.cachedFileLimit
	if cacheable {
		data, err := p.cache.fileFlight.Do(cacheKey, func() ([]byte, error) {
			if cached, ok := p.cache.files.Get(cacheKey); ok {
				return cached, nil
			}
			data, err := p.readEntryForCache(ctx, ver, idx, e)
			if err != nil {
				return nil, err
			}
			p.cache.files.Put(cacheKey, data, int64(len(data)))
			return data, nil
		})
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	want := e.Size
	if want > limit {
		want = limit
	}
	return p.readEntryData(ctx, idx, e, want)
}

func (p *packGameFS) invalidateVersion(ver string) {
	if p.cache == nil || ver == "" {
		return
	}
	p.cache.indexes.Delete(ver)
	if s3src, ok := p.src.(*s3PackSource); ok {
		p.cache.sourceVersions.Delete(s3src.Identity())
	}
}

func (p *packGameFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = defaultGameReadLimit
	}
	clean, ok := cleanGameRel(rel)
	if !ok || clean == "" {
		return nil, errGameFileNotFound
	}
	for attempt := 0; ; attempt++ {
		idx, ver, err := p.indexVersioned(ctx)
		if err != nil {
			return nil, err
		}
		e, ok := idx.Lookup(clean)
		if !ok {
			return nil, errGameFileNotFound
		}
		data, err := p.readFileWithEntry(ctx, ver, idx, e, limit)
		if err != nil && attempt == 0 && errors.Is(err, errPackChanged) {
			p.invalidateVersion(ver)
			continue
		}
		return data, err
	}
}

// ReadFileForServing returns entry metadata and, when the entry fits within
// limit, its full decoded content. It avoids a separate Stat lookup on the
// static file serving path.
func (p *packGameFS) ReadFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error) {
	clean, ok := cleanGameRel(rel)
	if !ok || clean == "" {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	for attempt := 0; ; attempt++ {
		idx, ver, err := p.indexVersioned(ctx)
		if err != nil {
			return nil, gameFileInfo{}, err
		}
		e, ok := idx.Lookup(clean)
		if !ok {
			return nil, gameFileInfo{}, errGameFileNotFound
		}
		info := packFileInfo(e)
		if limit <= 0 || e.Size > limit {
			return nil, info, nil
		}
		data, err := p.readFileWithEntry(ctx, ver, idx, e, limit)
		if err != nil {
			if attempt == 0 && errors.Is(err, errPackChanged) {
				p.invalidateVersion(ver)
				continue
			}
			return nil, info, err
		}
		return data, info, nil
	}
}

func (p *packGameFS) readEntryData(ctx context.Context, idx *packIndex, e *packEntry, want int64) ([]byte, error) {
	if want <= 0 {
		return []byte{}, nil
	}
	rc, err := p.openEntry(ctx, idx, e, 0, want)
	if err != nil {
		return nil, err
	}
	data := make([]byte, want)
	_, readErr := io.ReadFull(rc, data)
	closeErr := rc.Close()
	if readErr != nil {
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			return nil, errPackCorrupt
		}
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return data, nil
}

func (p *packGameFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, errGameFileNotFound
	}
	idx, err := p.index(ctx)
	if err != nil {
		return nil, err
	}
	return packIndexList(idx, clean)
}

// packIndexDescription summarizes a pack for tooling/tests.
func packIndexDescription(packPath string) (files int, totalBytes int64, storedBytes int64, err error) {
	ctx := context.Background()
	idx, err := loadPackIndex(ctx, newLocalPackSource(packPath), nil)
	if err != nil {
		return 0, 0, 0, err
	}
	files, totalBytes, storedBytes = packIndexStats(idx)
	return files, totalBytes, storedBytes, nil
}

// packIndexStats computes entry and unique stored byte totals from an already
// loaded index (deduplicated entries share one stored range).
func packIndexStats(idx *packIndex) (files int, totalBytes int64, storedBytes int64) {
	if idx == nil {
		return 0, 0, 0
	}
	seenRanges := make(map[struct {
		off  int64
		size int64
	}]bool, len(idx.Entries))
	for i := range idx.Entries {
		totalBytes += idx.Entries[i].Size
		key := struct {
			off  int64
			size int64
		}{idx.Entries[i].Offset, idx.Entries[i].CompSize}
		if !seenRanges[key] {
			seenRanges[key] = true
			storedBytes += key.size
		}
	}
	storedBytes += int64(len(idx.Dict))
	return len(idx.Entries), totalBytes, storedBytes
}

// packPathDisplay formats the stored web root for admin display.
func packPathDisplay(rootPath, webPrefix string) string {
	rootPath = strings.TrimSuffix(rootPath, "/")
	webPrefix = normalizeObjectPrefix(webPrefix)
	if webPrefix == "" {
		return rootPath + "!/"
	}
	return rootPath + "!/" + webPrefix
}
