package app

import (
	"archive/zip"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bodgit/sevenzip"
)

// Direct zip/7z support: scan the archive metadata through a bounded
// random-access window (local files are read directly, S3 objects through
// byte-range requests) and expose entry contents through the same cached
// packGameFS pipeline used by .rmopk and .tar.

// directArchiveKindForPath maps a supported archive file name to its storage
// kind. It returns "" when the file is not a directly supported archive.
func directArchiveKindForPath(path string) string {
	low := strings.ToLower(strings.TrimSpace(path))
	switch {
	case strings.HasSuffix(low, ".rmopk"):
		return storageKindPack()
	case strings.HasSuffix(low, ".tar"):
		return storageKindTar()
	case strings.HasSuffix(low, ".zip"):
		return storageKindZip()
	case strings.HasSuffix(low, ".7z"):
		return storageKind7z()
	}
	return ""
}

// archiveStorageExt returns the file extension used when an archive game is
// uploaded to object storage as a single object.
func archiveStorageExt(kind string) string {
	switch normalizeStorageKind(kind) {
	case storageKindTar():
		return ".tar"
	case storageKindZip():
		return ".zip"
	case storageKind7z():
		return ".7z"
	default:
		return ".rmopk"
	}
}

func newArchiveGameFSForKind(kind string, src packSource, cache *packRuntimeCache, webPrefix string, cachedFileLimit int64) *packGameFS {
	switch normalizeStorageKind(kind) {
	case storageKindTar():
		return newTarGameFS(src, cache, webPrefix, cachedFileLimit)
	case storageKindZip():
		return newZipGameFS(src, cache, webPrefix, cachedFileLimit)
	case storageKind7z():
		return new7zGameFS(src, cache, webPrefix, cachedFileLimit)
	default:
		return newPackGameFS(src, cache, webPrefix, cachedFileLimit)
	}
}

// packRangeReaderAt adapts a packSource to io.ReaderAt using bounded,
// aligned range fetches. It is used for S3-hosted zip/7z archives where the
// archive libraries require random access.
type packRangeReaderAt struct {
	ctx     context.Context
	src     packSource
	version string
	size    int64
	chunk   int64

	mu    sync.Mutex
	buf   []byte
	start int64
	end   int64
}

func newPackRangeReaderAt(ctx context.Context, src packSource, version string, size int64) *packRangeReaderAt {
	if ctx == nil {
		ctx = context.Background()
	}
	chunk := int64(packIndexChunkSize)
	return &packRangeReaderAt{ctx: ctx, src: src, version: version, size: size, chunk: chunk}
}

func (r *packRangeReaderAt) openRange(off, length int64) (io.ReadCloser, error) {
	if r.version != "" {
		if vs, ok := r.src.(packVersionedSource); ok {
			return vs.OpenRangeVersion(r.ctx, off, length, r.version)
		}
	}
	return r.src.OpenRange(r.ctx, off, length)
}

func (r *packRangeReaderAt) fill(start, end int64) error {
	if start < 0 {
		start = 0
	}
	if r.size > 0 && end > r.size {
		end = r.size
	}
	if end <= start {
		r.buf = nil
		r.start, r.end = start, start
		return nil
	}
	length := end - start
	if length > packMaxIndexBytes*2 {
		return errPackCorrupt
	}
	rc, err := r.openRange(start, length)
	if err != nil {
		return err
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, length+1))
	closeErr := rc.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if int64(len(data)) > length {
		data = data[:length]
	}
	r.buf = data
	r.start = start
	r.end = start + int64(len(data))
	return nil
}

func (r *packRangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if r.size > 0 && off >= r.size {
		return 0, io.EOF
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	reqEnd := off + int64(len(p))
	if off < r.start || reqEnd > r.end {
		blockSize := r.chunk
		if blockSize <= 0 {
			blockSize = 1 << 20
		}
		start := (off / blockSize) * blockSize
		end := start + blockSize
		if reqEnd > end {
			end = ((reqEnd + blockSize - 1) / blockSize) * blockSize
		}
		if r.size > 0 && end > r.size {
			end = r.size
		}
		if err := r.fill(start, end); err != nil {
			return 0, err
		}
	}
	if off < r.start || off >= r.end {
		return 0, io.EOF
	}
	rel := off - r.start
	n := copy(p, r.buf[rel:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// openPackSourceReaderAt opens an io.ReaderAt for src. Local files use an
// open *os.File for efficient random access; S3 objects use bounded range
// fetches. The returned closer must be closed when the caller is done.
func openPackSourceReaderAt(ctx context.Context, src packSource, meta packSourceMeta, version string) (io.ReaderAt, io.Closer, error) {
	if ls, ok := src.(*localPackSource); ok {
		f, err := os.Open(ls.path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil, errGameFileNotFound
			}
			return nil, nil, err
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			f.Close()
			return nil, nil, errGameFileNotFound
		}
		if version != "" {
			actual := localPackCacheVersion(ls.path, st)
			if actual != version {
				f.Close()
				return nil, nil, fmt.Errorf("%w: %w", errPackChanged, errPackCorrupt)
			}
		}
		return f, f, nil
	}
	return newPackRangeReaderAt(ctx, src, version, meta.Size), closeFunc(func() error { return nil }), nil
}

func loadDirectArchiveIndex(ctx context.Context, kind string, src packSource, cache *packRuntimeCache, loadUncached func(context.Context, packSource) (*packIndex, error)) (*packIndex, error) {
	ver, err := src.CacheVersion(ctx)
	if err != nil {
		return nil, err
	}
	key := kind + "|" + ver
	if cache == nil || cache.indexes == nil {
		return loadUncached(ctx, src)
	}
	if idx, ok := cache.indexes.Get(key); ok {
		return idx, nil
	}
	return cache.indexFlight.Do(key, func() (*packIndex, error) {
		if idx, ok := cache.indexes.Get(key); ok {
			return idx, nil
		}
		idx, err := loadUncached(ctx, src)
		if err != nil {
			return nil, err
		}
		idx.Version = ver
		cache.indexes.Put(key, idx, packIndexCacheCost(idx))
		return idx, nil
	})
}

func buildDirectArchiveIndex(entriesByName map[string]packEntry, meta packSourceMeta) (*packIndex, error) {
	entries := make([]packEntry, 0, len(entriesByName))
	var nameBytes int64
	for _, e := range entriesByName {
		entries = append(entries, e)
		nameBytes += int64(len(e.Name))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	rawBytes := int64(len(entries))*64 + nameBytes
	if rawBytes < 1 {
		rawBytes = 1
	}
	return &packIndex{Entries: entries, Meta: meta, RawBytes: rawBytes}, nil
}

func zipEntryModTime(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func loadZipIndex(ctx context.Context, src packSource, cache *packRuntimeCache) (*packIndex, error) {
	return loadDirectArchiveIndex(ctx, "zip", src, cache, loadZipIndexUncached)
}

func loadZipIndexUncached(ctx context.Context, src packSource) (*packIndex, error) {
	meta, err := src.ReadMeta(ctx)
	if err != nil {
		return nil, err
	}
	if meta.Size < 22 {
		return nil, errPackFormat
	}
	ra, closer, err := openPackSourceReaderAt(ctx, src, meta, "")
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	zr, err := zip.NewReader(ra, meta.Size)
	if err != nil {
		return nil, normalizeIndexError(err)
	}
	entriesByName := map[string]packEntry{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		mode := f.FileInfo().Mode()
		if mode&os.ModeSymlink != 0 {
			continue
		}
		if !mode.IsRegular() && mode != 0 {
			continue
		}
		if f.Flags&0x1 != 0 { // encrypted entries are not readable without a password
			continue
		}
		if f.Method != zip.Store && f.Method != zip.Deflate {
			continue
		}
		name := decodeZipEntryName(f.Name, f.NonUTF8)
		clean, ok := normalizePackEntryName(name)
		if !ok || skipPackArchivePath(clean) {
			continue
		}
		if f.UncompressedSize64 > math.MaxInt64 || f.CompressedSize64 > math.MaxInt64 {
			return nil, errPackCorrupt
		}
		dataOff, err := f.DataOffset()
		if err != nil {
			return nil, normalizeIndexError(err)
		}
		compSize := int64(f.CompressedSize64)
		if dataOff < 0 || dataOff > meta.Size || compSize > meta.Size-dataOff {
			return nil, errPackCorrupt
		}
		entriesByName[clean] = packEntry{
			Name:     clean,
			Method:   byte(f.Method),
			Offset:   dataOff,
			CompSize: compSize,
			Size:     int64(f.UncompressedSize64),
			CRC32:    f.CRC32,
			ModTime:  zipEntryModTime(f.Modified),
		}
	}
	if len(entriesByName) == 0 {
		return nil, errPackFormat
	}
	return buildDirectArchiveIndex(entriesByName, meta)
}

type zipDeflateReadCloser struct {
	io.Reader
	fr   io.ReadCloser
	body io.ReadCloser
}

func (r *zipDeflateReadCloser) Close() error {
	err1 := r.fr.Close()
	err2 := r.body.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

func openZipArchiveEntry(ctx context.Context, p *packGameFS, idx *packIndex, e *packEntry, offset, length int64) (io.ReadCloser, error) {
	if uint16(e.Method) == zip.Store {
		return p.openSourceRange(ctx, idx, e.Offset+offset, length)
	}
	if uint16(e.Method) != zip.Deflate {
		return nil, errPackCorrupt
	}
	body, err := p.openSourceRange(ctx, idx, e.Offset, e.CompSize)
	if err != nil {
		return nil, err
	}
	fr := flate.NewReader(body)
	if offset > 0 {
		if _, err := io.CopyN(io.Discard, fr, offset); err != nil {
			_ = fr.Close()
			_ = body.Close()
			return nil, normalizeIndexError(err)
		}
	}
	return &zipDeflateReadCloser{Reader: io.LimitReader(fr, length), fr: fr, body: body}, nil
}

func newZipGameFS(src packSource, cache *packRuntimeCache, webPrefix string, cachedFileLimit int64) *packGameFS {
	webPrefix = normalizeObjectPrefix(webPrefix)
	gfs := &packGameFS{
		src: src, cache: cache, webPrefix: webPrefix,
		identity:        "zip|" + src.Identity() + "|" + webPrefix,
		cachedFileLimit: cachedFileLimit,
	}
	gfs.loadIndexFunc = func(ctx context.Context) (*packIndex, error) {
		return loadZipIndex(ctx, src, cache)
	}
	gfs.openEntryFunc = func(ctx context.Context, idx *packIndex, e *packEntry, offset, length int64) (io.ReadCloser, error) {
		return openZipArchiveEntry(ctx, gfs, idx, e, offset, length)
	}
	return gfs
}

type sevenzipArchive struct {
	reader   *sevenzip.Reader
	files    map[string]*sevenzip.File
	closer   io.Closer
	mu       sync.Mutex
	refs     int
	closed   bool
	closeErr error
}

func openSevenzipReader(ra io.ReaderAt, size int64) (zr *sevenzip.Reader, err error) {
	defer func() {
		if r := recover(); r != nil {
			zr = nil
			err = fmt.Errorf("7z archive parser panic: %v", r)
		}
	}()
	return sevenzip.NewReader(ra, size)
}

func openSevenzipFile(f *sevenzip.File) (rc io.ReadCloser, err error) {
	defer func() {
		if r := recover(); r != nil {
			rc = nil
			err = fmt.Errorf("7z archive parser panic: %v", r)
		}
	}()
	if f == nil {
		return nil, errPackCorrupt
	}
	return f.Open()
}

func newSevenzipArchive(zr *sevenzip.Reader, closer io.Closer) (archive *sevenzipArchive, err error) {
	defer func() {
		if r := recover(); r != nil {
			archive = nil
			err = fmt.Errorf("7z archive parser panic: %v", r)
		}
	}()
	return &sevenzipArchive{reader: zr, files: buildSevenzipArchiveIndex(zr), closer: closer, refs: 1}, nil
}

// acquire takes a reference to the archive. It returns false when the archive
// was already closed after its last reference (e.g. evicted from the cache
// between Get and acquire), letting callers reopen a fresh one.
func (a *sevenzipArchive) acquire() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return false
	}
	a.refs++
	return true
}

// release drops a reference and closes the backing reader once the last user
// (cache owner or in-flight request) is done with it.
func (a *sevenzipArchive) release() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	if a.refs <= 0 {
		a.mu.Unlock()
		return nil
	}
	a.refs--
	if a.refs > 0 || a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	closer := a.closer
	a.closer = nil
	a.mu.Unlock()
	if closer != nil {
		a.closeErr = closer.Close()
	}
	return a.closeErr
}

func buildSevenzipArchiveIndex(zr *sevenzip.Reader) map[string]*sevenzip.File {
	files := make(map[string]*sevenzip.File, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		clean, ok := normalizePackEntryName(f.Name)
		if !ok || skipPackArchivePath(clean) {
			continue
		}
		files[clean] = f
	}
	return files
}

func load7zIndex(ctx context.Context, src packSource, cache *packRuntimeCache) (*packIndex, error) {
	return loadDirectArchiveIndex(ctx, "7z", src, cache, load7zIndexUncached)
}

func load7zIndexUncached(ctx context.Context, src packSource) (idx *packIndex, err error) {
	defer func() {
		if r := recover(); r != nil {
			idx = nil
			err = normalizeIndexError(fmt.Errorf("7z archive parser panic: %v", r))
		}
	}()
	meta, err := src.ReadMeta(ctx)
	if err != nil {
		return nil, err
	}
	if meta.Size < 32 {
		return nil, errPackFormat
	}
	ra, closer, err := openPackSourceReaderAt(ctx, src, meta, "")
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	zr, err := openSevenzipReader(ra, meta.Size)
	if err != nil {
		return nil, normalizeIndexError(err)
	}
	entriesByName := map[string]packEntry{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		clean, ok := normalizePackEntryName(f.Name)
		if !ok || skipPackArchivePath(clean) {
			continue
		}
		if f.UncompressedSize > math.MaxInt64 {
			return nil, errPackCorrupt
		}
		size := int64(f.UncompressedSize)
		crc := f.CRC32
		if crc == 0 {
			crc = crc32.ChecksumIEEE([]byte(meta.ETag + "|" + clean + "|" + strconv.FormatInt(size, 10)))
		}
		entriesByName[clean] = packEntry{
			Name:    clean,
			Size:    size,
			CRC32:   crc,
			ModTime: zipEntryModTime(f.Modified),
		}
	}
	if len(entriesByName) == 0 {
		return nil, errPackFormat
	}
	return buildDirectArchiveIndex(entriesByName, meta)
}

func (p *packGameFS) sevenzipArchive(ctx context.Context, idx *packIndex) (*sevenzipArchive, func() error, error) {
	meta := idx.Meta
	version := idx.Version
	if p.cache != nil && p.cache.sevenz != nil && version != "" {
		key := "7z|" + version
		if archive, ok := p.cache.sevenz.Get(key); ok {
			if archive.acquire() {
				return archive, func() error { return archive.release() }, nil
			}
		}
		// The cached reader may outlive the request that created it, so it must
		// not be bound to that request's cancellation/deadline. Local files stay
		// open while cached and are closed when evicted/cleared; S3 sources use
		// range reads.
		readerCtx := context.WithoutCancel(ctx)
		ra, closer, err := openPackSourceReaderAt(readerCtx, p.src, meta, version)
		if err != nil {
			return nil, nil, err
		}
		zr, err := openSevenzipReader(ra, meta.Size)
		if err != nil {
			_ = closer.Close()
			return nil, nil, normalizeIndexError(err)
		}
		archive, err := newSevenzipArchive(zr, closer)
		if err != nil {
			_ = closer.Close()
			return nil, nil, normalizeIndexError(err)
		}
		archive.acquire() // cache ownership reference
		p.cache.sevenz.Put(key, archive, 1)
		return archive, func() error { return archive.release() }, nil
	}
	ra, closer, err := openPackSourceReaderAt(ctx, p.src, meta, version)
	if err != nil {
		return nil, nil, err
	}
	zr, err := openSevenzipReader(ra, meta.Size)
	if err != nil {
		_ = closer.Close()
		return nil, nil, normalizeIndexError(err)
	}
	archive, err := newSevenzipArchive(zr, closer)
	if err != nil {
		_ = closer.Close()
		return nil, nil, normalizeIndexError(err)
	}
	return archive, func() error { return archive.release() }, nil
}

func open7zArchiveEntry(ctx context.Context, p *packGameFS, idx *packIndex, e *packEntry, offset, length int64) (io.ReadCloser, error) {
	archive, closeArchive, err := p.sevenzipArchive(ctx, idx)
	if err != nil {
		return nil, err
	}
	f := archive.files[e.Name]
	if f == nil {
		_ = closeArchive()
		return nil, errGameFileNotFound
	}
	fr, err := openSevenzipFile(f)
	if err != nil {
		_ = closeArchive()
		return nil, normalizeIndexError(err)
	}
	if offset > 0 {
		if _, err := io.CopyN(io.Discard, fr, offset); err != nil {
			_ = fr.Close()
			_ = closeArchive()
			return nil, normalizeIndexError(err)
		}
	}
	return &packMultiCloser{
		Reader:  io.LimitReader(fr, length),
		closers: []io.Closer{fr, closeFunc(closeArchive)},
	}, nil
}

func new7zGameFS(src packSource, cache *packRuntimeCache, webPrefix string, cachedFileLimit int64) *packGameFS {
	webPrefix = normalizeObjectPrefix(webPrefix)
	gfs := &packGameFS{
		src: src, cache: cache, webPrefix: webPrefix,
		identity:        "7z|" + src.Identity() + "|" + webPrefix,
		cachedFileLimit: cachedFileLimit,
	}
	gfs.loadIndexFunc = func(ctx context.Context) (*packIndex, error) {
		return load7zIndex(ctx, src, cache)
	}
	gfs.openEntryFunc = func(ctx context.Context, idx *packIndex, e *packEntry, offset, length int64) (io.ReadCloser, error) {
		return open7zArchiveEntry(ctx, gfs, idx, e, offset, length)
	}
	return gfs
}

func detectDirectArchiveGameFS(ctx context.Context, gfs *packGameFS, directoryName string) (scannedMeta, bool, error) {
	idx, err := gfs.index(ctx)
	if err != nil {
		return scannedMeta{}, false, err
	}
	if idx == nil || len(idx.Entries) == 0 {
		return scannedMeta{}, false, nil
	}
	names := make([]string, len(idx.Entries))
	for i := range idx.Entries {
		names[i] = idx.Entries[i].Name
	}
	prefix := detectPackRootPrefix(names)
	meta, ok := detectGameFSAtRoot(ctx, gfs, directoryName, prefix)
	return meta, ok, nil
}
