package app

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

// primaryCachedStorageFor returns a cache-aware filesystem when g lives on the
// primary SMB/S3 backend and either automatic caching is enabled or a local
// cache entry exists. handled=false means the normal storage path should be
// used unchanged.
func (a *App) primaryCachedStorageFor(g Game) (gameFS, bool, error) {
	key, bkind, ok := a.primaryCacheApplies(g)
	if !ok || a.primaryCache == nil {
		return nil, false, nil
	}
	kind := normalizeStorageKind(g.StorageKind)
	webPrefix := gameWebPrefix(g)
	if isArchiveStorageKind(kind) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cachedPath, found := a.cachedValidArchivePath(ctx, key, g)
		cancel()
		if found {
			fileLimit := int64(localPackCacheFileLimit)
			return newArchiveGameFSForKind(kind, newLocalPackSource(cachedPath), a.packCache, webPrefix, fileLimit), true, nil
		}
		if a.primaryCacheAuto() {
			src := &cachedPackSource{app: a, g: g, key: key}
			fileLimit := int64(localPackCacheFileLimit)
			if (bkind == storageBackendKindS3 || bkind == storageBackendKindRemote) && a.cfg.S3CacheEntryLimit() > 0 {
				fileLimit = a.cfg.S3CacheEntryLimit()
			}
			return newArchiveGameFSForKind(kind, src, a.packCache, webPrefix, fileLimit), true, nil
		}
		return nil, false, nil
	}
	if a.primaryCacheAuto() || a.primaryCache.hasRenderableContent(key) {
		return &primaryCachedGameFS{app: a, g: g, key: key, identity: "pcache|" + key}, true, nil
	}
	return nil, false, nil
}

type primaryCachedGameFS struct {
	app      *App
	g        Game
	key      string
	identity string
}

func (p *primaryCachedGameFS) Identity() string { return p.identity }

func (p *primaryCachedGameFS) origin() (gameFS, error) {
	return p.app.originDirectoryGameFS(p.g)
}

func (p *primaryCachedGameFS) cachedFile(rel string) (string, gameFileInfo, bool) {
	path, fm, ok := p.app.primaryCache.cachedFile(p.key, rel)
	if !ok {
		return "", gameFileInfo{}, false
	}
	return path, cacheFileInfo(fm), true
}

// cachedFileValid returns a cached file only after periodically checking its
// size/ETag against the origin backend. If the origin is offline the cached
// copy is still served so pinned/automatic caches keep working offline.
func (p *primaryCachedGameFS) cachedFileValid(ctx context.Context, rel string) (string, gameFileInfo, bool) {
	path, info, ok := p.cachedFile(rel)
	if !ok {
		return "", gameFileInfo{}, false
	}
	c := p.app.primaryCache
	if c == nil || !c.beginValidation(p.key) {
		return path, info, true
	}
	origin, err := p.origin()
	if err != nil {
		return path, info, true
	}
	originInfo, err := origin.Stat(ctx, rel)
	if err != nil {
		if errors.Is(err, errGameFileNotFound) {
			c.removeKey(p.key)
			return "", gameFileInfo{}, false
		}
		return path, info, true
	}
	if originInfo.Size != info.Size || (info.ETag != "" && originInfo.ETag != "" && originInfo.ETag != info.ETag) {
		c.removeKey(p.key)
		return "", gameFileInfo{}, false
	}
	c.markValidated(p.key)

	return path, info, true
}

func (a *App) cachedValidArchivePath(ctx context.Context, key string, g Game) (string, bool) {
	if a.primaryCache == nil {
		return "", false
	}
	path, ok := a.primaryCache.cachedArchivePath(key)
	if !ok {
		return "", false
	}
	if !a.primaryCache.beginValidation(key) {
		return path, true
	}
	meta, ok := a.primaryCache.archiveMetaInfo(key)
	if !ok {
		a.primaryCache.removeKey(key)
		return "", false
	}
	origin, err := a.originArchivePackSource(g)
	if err != nil {
		return path, true
	}
	srcMeta, err := origin.ReadMeta(ctx)
	if err != nil {
		return path, true
	}
	if srcMeta.Size != meta.Size || (meta.ETag != "" && srcMeta.ETag != "" && srcMeta.ETag != meta.ETag) {
		a.primaryCache.removeKey(key)
		return "", false
	}
	a.primaryCache.markValidated(key)
	return path, true
}

func openCachedRange(path string, info gameFileInfo, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	size := info.Size
	if size <= 0 {
		size = st.Size()
		info.Size = size
	}
	if offset < 0 {
		offset = 0
	}
	if offset > size {
		offset = size
	}
	if length < 0 || offset+length > size {
		length = size - offset
	}
	if length <= 0 {
		f.Close()
		return io.NopCloser(strings.NewReader("")), info, nil
	}
	return &cacheFileReader{Reader: io.NewSectionReader(f, offset, length), f: f}, info, nil
}

type cacheFileReader struct {
	io.Reader
	f *os.File
}

func (r *cacheFileReader) Close() error { return r.f.Close() }

func readCachedFileBytes(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if limit <= 0 {
		limit = defaultGameReadLimit
	}
	return io.ReadAll(io.LimitReader(f, limit))
}

func (p *primaryCachedGameFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	if _, ok := cleanGameRel(rel); !ok {
		return gameFileInfo{}, errGameFileNotFound
	}
	if _, info, ok := p.cachedFileValid(ctx, rel); ok {
		return info, nil
	}
	origin, err := p.origin()
	if err != nil {
		return gameFileInfo{}, err
	}
	return origin.Stat(ctx, rel)
}

// OpenServing serves a locally cached file directly via *os.File (so
// http.ServeContent can stream and handle ranges without reading it into
// memory). On a cache miss it streams from the origin and tees complete
// sequential reads into the local cache when automatic caching is enabled.
func (p *primaryCachedGameFS) OpenServing(ctx context.Context, rel string) (io.ReadSeekCloser, gameFileInfo, error) {
	if _, ok := cleanGameRel(rel); !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	if path, info, ok := p.cachedFileValid(ctx, rel); ok {
		if f, err := os.Open(path); err == nil {
			return f, info, nil
		}
	}
	origin, err := p.origin()
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	var rc io.ReadSeekCloser
	var info gameFileInfo
	if opener, ok := origin.(gameServingFS); ok {
		rc, info, err = opener.OpenServing(ctx, rel)
	} else {
		info, err = origin.Stat(ctx, rel)
		if err == nil {
			rc = &lazyGameServingReader{ctx: ctx, fs: origin, rel: rel, info: info}
		}
	}
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	if p.app.primaryCacheAuto() && info.Size > 0 {
		max := p.app.primaryCacheMaxBytes()
		if max <= 0 || info.Size <= max {
			if tee := newPrimaryCacheServingTee(p.app, p.g, p.key, rel, info, rc); tee != nil {
				return tee, info, nil
			}
		}
	}
	return rc, info, nil
}

// lazyGameServingReader adapts a non-seekable origin gameFS to io.ReadSeeker
// by opening a fresh range stream whenever Read resumes after a Seek.
type lazyGameServingReader struct {
	ctx    context.Context
	fs     gameFS
	rel    string
	info   gameFileInfo
	pos    int64
	stream io.ReadCloser
	closed bool
}

func (r *lazyGameServingReader) closeStream() {
	if r.stream != nil {
		_ = r.stream.Close()
		r.stream = nil
	}
}

func (r *lazyGameServingReader) Read(p []byte) (int, error) {
	if r.closed {
		return 0, io.ErrClosedPipe
	}
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.info.Size {
		r.closeStream()
		return 0, io.EOF
	}
	if r.stream == nil {
		rc, _, err := r.fs.Open(r.ctx, r.rel, r.pos, -1)
		if err != nil {
			return 0, err
		}
		r.stream = rc
	}
	n, err := r.stream.Read(p)
	if n > 0 {
		r.pos += int64(n)
	}
	if err != nil {
		r.closeStream()
	}
	return n, err
}

func (r *lazyGameServingReader) Seek(offset int64, whence int) (int64, error) {
	if r.closed {
		return 0, errors.New("serving reader closed")
	}
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.pos + offset
	case io.SeekEnd:
		abs = r.info.Size + offset
	default:
		return 0, errors.New("serving reader: invalid whence")
	}
	if abs < 0 {
		return 0, errors.New("serving reader: negative position")
	}
	if abs != r.pos {
		r.closeStream()
	}
	r.pos = abs
	return abs, nil
}

func (r *lazyGameServingReader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	r.closeStream()
	return nil
}

// primaryCacheServingTee streams a seekable origin response while writing a
// temp copy that is committed to the local cache only after a complete
// sequential read from byte 0. Range-only reads disable caching and clean up.
type primaryCacheServingTee struct {
	rc        io.ReadSeekCloser
	app       *App
	g         Game
	key       string
	rel       string
	info      gameFileInfo
	tmp       *os.File
	tmpPath   string
	written   int64
	pos       int64
	done      bool
	closed    bool
	cacheable bool
}

var _ io.ReadSeekCloser = (*primaryCacheServingTee)(nil)

func newPrimaryCacheServingTee(app *App, g Game, key, rel string, info gameFileInfo, rc io.ReadSeekCloser) *primaryCacheServingTee {
	if app == nil || app.primaryCache == nil || info.Size <= 0 || rc == nil {
		return nil
	}
	return &primaryCacheServingTee{
		rc: rc, app: app, g: g, key: key, rel: rel, info: info, cacheable: true,
	}
}

func (t *primaryCacheServingTee) discard() {
	if t.tmp != nil {
		_ = t.tmp.Close()
		t.tmp = nil
	}
	if t.tmpPath != "" {
		_ = os.Remove(t.tmpPath)
		t.tmpPath = ""
	}
	t.cacheable = false
}

func (t *primaryCacheServingTee) finish() {
	if t.done {
		return
	}
	t.done = true
	if t.tmp == nil {
		return
	}
	path := t.tmpPath
	closeErr := t.tmp.Close()
	t.tmp = nil
	t.tmpPath = ""
	if closeErr != nil {
		_ = os.Remove(path)
		return
	}
	max := t.app.primaryCacheMaxBytes()
	if max > 0 && t.written > max {
		_ = os.Remove(path)
		return
	}
	if t.info.Size > 0 && t.written != t.info.Size {
		_ = os.Remove(path)
		return
	}
	info := t.info
	info.Size = t.written
	if err := t.app.primaryCache.commitFileTemp(t.key, t.g, t.rel, path, t.written, info, max, false); err != nil {
		_ = os.Remove(path)
	}
}

func (t *primaryCacheServingTee) Read(buf []byte) (int, error) {
	if t.closed {
		return 0, io.ErrClosedPipe
	}
	if !t.done && t.cacheable && t.tmp == nil {
		if t.pos != 0 || t.written != 0 {
			t.cacheable = false
		} else if err := os.MkdirAll(t.app.primaryCache.root, 0o755); err == nil {
			if tmp, err := os.CreateTemp(t.app.primaryCache.root, ".auto-file-*"); err == nil {
				t.tmp = tmp
				t.tmpPath = tmp.Name()
			} else {
				t.cacheable = false
			}
		} else {
			t.cacheable = false
		}
	}
	n, err := t.rc.Read(buf)
	if n > 0 {
		if !t.done && t.tmp != nil {
			if t.pos != t.written {
				t.discard()
			} else {
				written, wErr := t.tmp.Write(buf[:n])
				t.written += int64(written)
				if wErr != nil || int64(written) != int64(n) {
					t.discard()
				}
			}
		}
		t.pos += int64(n)
		if !t.done && t.info.Size > 0 && t.pos >= t.info.Size {
			t.finish()
		}
	}
	if err != nil {
		if errors.Is(err, io.EOF) {
			if !t.done {
				if t.cacheable && t.written == t.info.Size && t.info.Size > 0 {
					t.finish()
				} else {
					t.discard()
					t.done = true
				}
			}
		} else if !t.done {
			t.discard()
			t.done = true
		}
	}
	return n, err
}

func (t *primaryCacheServingTee) Seek(offset int64, whence int) (int64, error) {
	if t.closed {
		return 0, errors.New("cache serving reader closed")
	}
	pos, err := t.rc.Seek(offset, whence)
	if err != nil {
		return 0, err
	}
	if pos != t.pos {
		if t.tmp != nil {
			t.discard()
		}
		t.pos = pos
	}
	return pos, nil
}

func (t *primaryCacheServingTee) Close() error {
	if t.closed {
		return nil
	}
	t.closed = true
	var err error
	if t.rc != nil {
		err = t.rc.Close()
	}
	if !t.done {
		t.done = true
		t.discard()
	}
	return err
}

func (p *primaryCachedGameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	if _, ok := cleanGameRel(rel); !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	if offset < 0 {
		offset = 0
	}
	if path, info, ok := p.cachedFileValid(ctx, rel); ok {
		if rc, info, err := openCachedRange(path, info, offset, length); err == nil {
			return rc, info, nil
		}
	}
	origin, err := p.origin()
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	rc, info, err := origin.Open(ctx, rel, offset, length)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	// Treat an open-ended or whole-file Range (browsers use bytes=0- for
	// media) as a full read so large audio/video gets cached while streaming.
	fullRead := offset == 0 && (length < 0 || (info.Size > 0 && length >= info.Size))
	if p.app.primaryCacheAuto() && fullRead {
		max := p.app.primaryCacheMaxBytes()
		if max <= 0 || info.Size <= max {
			if tee := newPrimaryCacheTee(p.app, p.g, p.key, rel, info, rc); tee != nil {
				return tee, info, nil
			}
		}
	}
	return rc, info, nil
}

func (p *primaryCachedGameFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	if _, ok := cleanGameRel(rel); !ok {
		return nil, errGameFileNotFound
	}
	if path, _, ok := p.cachedFileValid(ctx, rel); ok {
		if data, err := readCachedFileBytes(path, limit); err == nil {
			return data, nil
		}
	}
	origin, err := p.origin()
	if err != nil {
		return nil, err
	}
	data, err := origin.ReadFile(ctx, rel, limit)
	if err != nil {
		return nil, err
	}
	effectiveLimit := limit
	if effectiveLimit <= 0 {
		effectiveLimit = defaultGameReadLimit
	}
	if p.app.primaryCacheAuto() && int64(len(data)) < effectiveLimit {
		if info, statErr := origin.Stat(ctx, rel); statErr == nil && (info.Size == 0 || int64(len(data)) == info.Size) {
			max := p.app.primaryCacheMaxBytes()
			if max <= 0 || info.Size <= max {
				p.app.primaryCachePutFile(p.g, p.key, rel, data, info)
			}
		}
	}
	return data, nil
}

func (p *primaryCachedGameFS) ReadFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error) {
	if _, ok := cleanGameRel(rel); !ok {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	if path, info, ok := p.cachedFileValid(ctx, rel); ok {
		if limit <= 0 || info.Size > limit {
			return nil, info, nil
		}
		data, err := readCachedFileBytes(path, -1)
		if err == nil && int64(len(data)) == info.Size {
			return data, info, nil
		}
	}
	origin, err := p.origin()
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	var data []byte
	var info gameFileInfo
	if sr, ok := origin.(gameFSServingReader); ok {
		data, info, err = sr.ReadFileForServing(ctx, rel, limit)
	} else {
		info, err = origin.Stat(ctx, rel)
		if err == nil && limit > 0 && info.Size <= limit {
			data, err = origin.ReadFile(ctx, rel, info.Size)
		}
	}
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	if p.app.primaryCacheAuto() && data != nil && limit > 0 && info.Size <= limit && int64(len(data)) == info.Size {
		max := p.app.primaryCacheMaxBytes()
		if max <= 0 || info.Size <= max {
			p.app.primaryCachePutFile(p.g, p.key, rel, data, info)
		}
	}
	return data, info, nil
}

func (p *primaryCachedGameFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	if _, ok := cleanGameRel(rel); !ok {
		return nil, errGameFileNotFound
	}
	origin, err := p.origin()
	if err == nil {
		entries, listErr := origin.List(ctx, rel)
		if listErr == nil {
			return entries, nil
		}
		err = listErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	if entries, ok := p.app.primaryCache.cachedList(p.key, rel); ok {
		return entries, nil
	}
	return nil, err
}

// primaryCacheTee streams an origin file to the caller while writing a temp
// copy that is committed to the local cache only if the full file is read.
type primaryCacheTee struct {
	rc      io.ReadCloser
	app     *App
	g       Game
	key     string
	rel     string
	info    gameFileInfo
	tmp     *os.File
	tmpPath string
	written int64
	done    bool
}

func newPrimaryCacheTee(app *App, g Game, key, rel string, info gameFileInfo, rc io.ReadCloser) *primaryCacheTee {
	if err := os.MkdirAll(app.primaryCache.root, 0o755); err != nil {
		return nil
	}
	tmp, err := os.CreateTemp(app.primaryCache.root, ".auto-file-*")
	if err != nil {
		return nil
	}
	return &primaryCacheTee{rc: rc, app: app, g: g, key: key, rel: rel, info: info, tmp: tmp, tmpPath: tmp.Name()}
}

func (t *primaryCacheTee) discard() {
	if t.tmp != nil {
		_ = t.tmp.Close()
		t.tmp = nil
	}
	if t.tmpPath != "" {
		_ = os.Remove(t.tmpPath)
	}
}

func (t *primaryCacheTee) finish() {
	if t.done {
		return
	}
	t.done = true
	if t.tmp == nil {
		return
	}
	path := t.tmpPath
	closeErr := t.tmp.Close()
	t.tmp = nil
	if closeErr != nil {
		_ = os.Remove(path)
		return
	}
	max := t.app.primaryCacheMaxBytes()
	if max > 0 && t.written > max {
		_ = os.Remove(path)
		return
	}
	if t.info.Size > 0 && t.written != t.info.Size {
		_ = os.Remove(path)
		return
	}
	info := t.info
	info.Size = t.written
	if err := t.app.primaryCache.commitFileTemp(t.key, t.g, t.rel, path, t.written, info, max, false); err != nil {
		_ = os.Remove(path)
	}
}

func (t *primaryCacheTee) Read(buf []byte) (int, error) {
	n, err := t.rc.Read(buf)
	if n > 0 && t.tmp != nil {
		written, wErr := t.tmp.Write(buf[:n])
		t.written += int64(written)
		if wErr != nil {
			t.discard()
		}
	}
	if err == io.EOF {
		t.finish()
	} else if err != nil {
		t.discard()
	}
	return n, err
}

func (t *primaryCacheTee) Close() error {
	if !t.done {
		t.done = true
		t.discard()
	}
	return t.rc.Close()
}

// cachedPackSource lazily materialises an S3/SMB archive into the local cache
// when automatic caching is enabled and falls back to the local copy once it
// exists (including when the primary backend is offline).
type cachedPackSource struct {
	app *App
	g   Game
	key string
	mu  sync.Mutex
}

func (s *cachedPackSource) Identity() string      { return "pcachepack|" + s.key }
func (s *cachedPackSource) CacheFiles() bool      { return true }
func (s *cachedPackSource) ReadAheadBlocks() bool { return false }

func (s *cachedPackSource) ensure(ctx context.Context) (packSource, error) {
	if path, ok := s.app.cachedValidArchivePath(ctx, s.key, s.g); ok {
		return newLocalPackSource(path), nil
	}
	origin, err := s.app.originArchivePackSource(s.g)
	if err != nil {
		return nil, err
	}
	if !s.app.primaryCacheAuto() {
		return origin, nil
	}
	meta, err := origin.ReadMeta(ctx)
	if err != nil {
		return nil, err
	}
	max := s.app.primaryCacheMaxBytes()
	if max > 0 && meta.Size > max {
		return origin, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if path, ok := s.app.cachedValidArchivePath(ctx, s.key, s.g); ok {
		return newLocalPackSource(path), nil
	}
	if err := os.MkdirAll(s.app.primaryCache.root, 0o755); err != nil {
		return origin, nil
	}
	tmp, err := os.CreateTemp(s.app.primaryCache.root, ".auto-archive-*")
	if err != nil {
		return origin, nil
	}
	tmpPath := tmp.Name()
	rc, err := origin.OpenRange(ctx, 0, -1)
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	written, copyErr := io.Copy(tmp, rc)
	rc.Close()
	closeErr := tmp.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		log.Printf("primary archive cache download %s failed: %v", s.key, copyErr)
		return origin, nil
	}
	info := gameFileInfo{Size: written, ModTime: meta.ModTime, ETag: meta.ETag}
	if err := s.app.primaryCache.commitArchive(s.g, s.key, tmpPath, info, false, max); err != nil {
		_ = os.Remove(tmpPath)
		log.Printf("primary archive cache commit %s failed: %v", s.key, err)
		return origin, nil
	}
	if path, ok := s.app.primaryCache.cachedArchivePath(s.key); ok {
		return newLocalPackSource(path), nil
	}
	return origin, nil
}

func (s *cachedPackSource) CacheVersion(ctx context.Context) (string, error) {
	src, err := s.ensure(ctx)
	if err != nil {
		return "", err
	}
	return src.CacheVersion(ctx)
}

func (s *cachedPackSource) ReadMeta(ctx context.Context) (packSourceMeta, error) {
	src, err := s.ensure(ctx)
	if err != nil {
		return packSourceMeta{}, err
	}
	return src.ReadMeta(ctx)
}

func (s *cachedPackSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	src, err := s.ensure(ctx)
	if err != nil {
		return nil, err
	}
	return src.OpenRange(ctx, off, length)
}

func (s *cachedPackSource) OpenRangeVersion(ctx context.Context, off, length int64, version string) (io.ReadCloser, error) {
	src, err := s.ensure(ctx)
	if err != nil {
		return nil, err
	}
	if vs, ok := src.(packVersionedSource); ok {
		return vs.OpenRangeVersion(ctx, off, length, version)
	}
	return src.OpenRange(ctx, off, length)
}
