package main

import (
	"bytes"
	"context"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

type packSourceMeta struct {
	Size    int64
	ModTime time.Time
	ETag    string
}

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
	// CacheFiles enables decoded small-file caching (used for S3 sources).
	CacheFiles() bool
}

type localPackSource struct {
	path string
}

func newLocalPackSource(p string) *localPackSource {
	return &localPackSource{path: p}
}

func (s *localPackSource) Identity() string { return "localpack|" + s.path }
func (s *localPackSource) CacheFiles() bool { return false }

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

func (s *localPackSource) CacheVersion(ctx context.Context) (string, error) {
	st, err := s.stat()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("localpack|%s|%d|%d", s.path, st.Size(), st.ModTime().UnixNano()), nil
}

func (s *localPackSource) ReadMeta(ctx context.Context) (packSourceMeta, error) {
	st, err := s.stat()
	if err != nil {
		return packSourceMeta{}, err
	}
	return packSourceMeta{Size: st.Size(), ModTime: st.ModTime(), ETag: fileETag(st.ModTime(), st.Size())}, nil
}

type packFileReader struct {
	io.Reader
	f *os.File
}

func (r *packFileReader) Close() error {
	return r.f.Close()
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
	return &packFileReader{Reader: io.NewSectionReader(f, off, length), f: f}, nil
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
func (s *s3PackSource) CacheFiles() bool { return true }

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

type packRuntimeCache struct {
	indexes *lruCache[string, *packIndex]
	files   *lruCache[string, []byte]
}

func newPackRuntimeCache(cfg Config) *packRuntimeCache {
	return &packRuntimeCache{
		indexes: newLRUCache[string, *packIndex](128, int64(packMaxIndexBytes), cfg.s3CacheTTL()),
		files:   newLRUCache[string, []byte](8192, cfg.s3CacheBytes(), cfg.s3CacheTTL()),
	}
}

func (c *packRuntimeCache) clear() {
	if c == nil {
		return
	}
	if c.indexes != nil {
		c.indexes.Clear()
	}
	if c.files != nil {
		c.files.Clear()
	}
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

func loadPackIndex(ctx context.Context, src packSource, cache *packRuntimeCache) (*packIndex, error) {
	ver, err := src.CacheVersion(ctx)
	if err != nil {
		return nil, err
	}
	if cache != nil && cache.indexes != nil {
		if idx, ok := cache.indexes.Get(ver); ok {
			return idx, nil
		}
	}
	meta, err := src.ReadMeta(ctx)
	if err != nil {
		return nil, err
	}
	if meta.Size < packHeaderSize+packFooterSize {
		return nil, errPackFormat
	}
	hdr, err := readPackRange(ctx, src, 0, packHeaderSize)
	if err != nil {
		return nil, err
	}
	if string(hdr) != packHeaderMagic {
		return nil, errPackFormat
	}
	footerBytes, err := readPackRange(ctx, src, meta.Size-packFooterSize, packFooterSize)
	if err != nil {
		return nil, err
	}
	footer, err := parsePackFooter(footerBytes)
	if err != nil {
		return nil, err
	}
	if footer.IndexOffset < packHeaderSize || footer.IndexSize <= 0 ||
		footer.IndexOffset+footer.IndexSize > meta.Size-packFooterSize {
		return nil, errPackCorrupt
	}
	stored, err := readPackRange(ctx, src, footer.IndexOffset, footer.IndexSize)
	if err != nil {
		return nil, err
	}
	if crc32.ChecksumIEEE(stored) != footer.IndexCRC {
		return nil, errPackCorrupt
	}
	var raw []byte
	if footer.Flags&packFlagIndexZstd != 0 {
		dec, err := zstd.NewReader(bytes.NewReader(stored), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, errPackCorrupt
		}
		raw, err = io.ReadAll(io.LimitReader(dec, footer.IndexRaw+1))
		dec.Close()
		if err != nil || int64(len(raw)) != footer.IndexRaw {
			return nil, errPackCorrupt
		}
	} else {
		if int64(len(stored)) != footer.IndexRaw {
			return nil, errPackCorrupt
		}
		raw = stored
	}
	idx, err := parsePackIndex(raw, footer.IndexOffset)
	if err != nil {
		return nil, err
	}
	idx.meta = meta
	if cache != nil && cache.indexes != nil {
		cache.indexes.Put(ver, idx, idx.rawBytes)
	}
	return idx, nil
}

func (idx *packIndex) list(rel string) ([]gameDirEntry, error) {
	prefix := ""
	if rel != "" {
		prefix = rel + "/"
	}
	i := sort.SearchStrings(idx.names, prefix)
	out := make([]gameDirEntry, 0, 16)
	seenDir := map[string]bool{}
	for ; i < len(idx.names); i++ {
		name := idx.names[i]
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
		out = append(out, gameDirEntry{Name: rest, IsDir: false})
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

func (p *packGameFS) entry(ctx context.Context, rel string) (*packEntry, *packIndex, error) {
	clean, ok := cleanGameRel(rel)
	if !ok || clean == "" {
		return nil, nil, errGameFileNotFound
	}
	idx, err := loadPackIndex(ctx, p.src, p.cache)
	if err != nil {
		return nil, nil, err
	}
	e, ok := idx.lookup(clean)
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

func (p *packGameFS) openEntry(ctx context.Context, e *packEntry, offset, length int64) (io.ReadCloser, error) {
	if offset < 0 {
		offset = 0
	}
	if offset >= e.Size || length == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	if length < 0 || offset+length > e.Size {
		length = e.Size - offset
	}
	if e.Method == packMethodStore {
		return p.src.OpenRange(ctx, e.Offset+offset, length)
	}
	if e.Method != packMethodZstd {
		return nil, errPackCorrupt
	}
	body, err := p.src.OpenRange(ctx, e.Offset, e.CompSize)
	if err != nil {
		return nil, err
	}
	dec, err := zstd.NewReader(body, zstd.WithDecoderConcurrency(1))
	if err != nil {
		body.Close()
		return nil, fmt.Errorf("%w: %v", errPackCorrupt, err)
	}
	if offset > 0 {
		if _, err := io.CopyN(io.Discard, dec, offset); err != nil {
			dec.Close()
			body.Close()
			return nil, fmt.Errorf("%w: %v", errPackCorrupt, err)
		}
	}
	return &packMultiCloser{
		Reader:  io.LimitReader(dec, length),
		closers: []io.Closer{closeFunc(func() error { dec.Close(); return nil }), body},
	}, nil
}

func (p *packGameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	e, _, err := p.entry(ctx, rel)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	rc, err := p.openEntry(ctx, e, offset, length)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	return rc, packFileInfo(e), nil
}

func (p *packGameFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = defaultGameReadLimit
	}
	ver, err := p.src.CacheVersion(ctx)
	if err != nil {
		return nil, err
	}
	cacheKey := ver + "|files|" + rel
	if p.src.CacheFiles() && p.cache != nil && p.cache.files != nil {
		if data, ok := p.cache.files.Get(cacheKey); ok {
			if int64(len(data)) > limit {
				data = data[:limit]
			}
			return append([]byte(nil), data...), nil
		}
	}
	e, _, err := p.entry(ctx, rel)
	if err != nil {
		return nil, err
	}
	want := e.Size
	if want > limit {
		want = limit
	}
	if want <= 0 {
		return []byte{}, nil
	}
	rc, err := p.openEntry(ctx, e, 0, want)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, want))
	closeErr := rc.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if int64(len(data)) != want {
		return nil, errPackCorrupt
	}
	if p.src.CacheFiles() && p.cache != nil && p.cache.files != nil &&
		e.Size <= limit && (p.cachedFileLimit <= 0 || e.Size <= p.cachedFileLimit) {
		p.cache.files.Put(cacheKey, append([]byte(nil), data...), int64(len(data)))
	}
	return data, nil
}

func (p *packGameFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, errGameFileNotFound
	}
	idx, err := loadPackIndex(ctx, p.src, p.cache)
	if err != nil {
		return nil, err
	}
	return idx.list(clean)
}

// packIndexDescription summarizes a pack for tooling/tests.
func packIndexDescription(packPath string) (files int, totalBytes int64, storedBytes int64, err error) {
	ctx := context.Background()
	idx, err := loadPackIndex(ctx, newLocalPackSource(packPath), nil)
	if err != nil {
		return 0, 0, 0, err
	}
	for i := range idx.Entries {
		totalBytes += idx.Entries[i].Size
		storedBytes += idx.Entries[i].CompSize
	}
	return len(idx.Entries), totalBytes, storedBytes, nil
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
