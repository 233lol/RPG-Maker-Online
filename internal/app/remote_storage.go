package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"rpgmaker-online/internal/httpcache"
)

// remoteScanWorkers bounds concurrent directory/candidate probes during a
// remote node scan so high-latency links are not scanned sequentially.
const remoteScanWorkers = 8

func storageKindRemote() string { return "remote" }

func isRemoteRootPath(p string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(p)), "remote://")
}

func canonicalRemoteRoot(backendID int64, rel string) string {
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	root := "remote://" + strconv.FormatInt(backendID, 10)
	if rel == "" {
		return root
	}
	return root + "/" + rel
}

func canonicalRemoteWebRoot(backendID int64, rel, webPrefix string) string {
	root := canonicalRemoteRoot(backendID, rel)
	webPrefix = normalizeObjectPrefix(webPrefix)
	if webPrefix == "" {
		return root
	}
	return root + "/" + webPrefix
}

func parseRemoteRef(ref string) (backendID int64, rel string, ok bool) {
	ref = strings.TrimSpace(ref)
	if len(ref) < 9 || !strings.EqualFold(ref[:9], "remote://") {
		return 0, "", false
	}
	rest := strings.TrimLeft(ref[9:], "/")
	if rest == "" {
		return 0, "", false
	}
	idPart := rest
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		idPart = rest[:i]
		rel = normalizeExtensionPath(rest[i+1:])
	}
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 {
		return 0, "", false
	}
	return id, rel, true
}

// remoteTarget is the runtime view of one configured storage node backend.
type remoteTarget struct {
	backendID   int64
	backendName string
	cfg         StorageBackendConfig
	forward     *httpNodeClient

	cacheLimitBytes int64
	maxEntryBytes   int64
	files           *lruCache[string, remoteCachedFile]
	meta            *lruCache[string, gameFileInfo]
	dirs            *lruCache[string, []gameDirEntry]
	missing         *lruCache[string, struct{}]
	readFlight      flightGroup[remoteReadFileResult]
	statFlight      flightGroup[gameFileInfo]
	listFlight      flightGroup[[]gameDirEntry]
	blockFlight     flightGroup[[]byte]
}

type remoteCachedFile struct {
	data []byte
	info gameFileInfo
}

type remoteReadFileResult struct {
	data []byte
	info gameFileInfo
}

func newRemoteTarget(backendID int64, backendName string, cfg StorageBackendConfig, cacheCfg Config) (*remoteTarget, error) {
	files := newLRUCache[string, remoteCachedFile](8192, cacheCfg.S3CacheBytes(), cacheCfg.S3CacheTTL())
	files.Sliding = true
	meta := newLRUCache[string, gameFileInfo](s3MetaCacheMaxEntries, 0, s3MetaCacheTTL)
	meta.Sliding = true
	t := &remoteTarget{
		backendID: backendID, backendName: backendName, cfg: cfg,
		cacheLimitBytes: cacheCfg.S3CacheBytes(), maxEntryBytes: cacheCfg.S3CacheEntryLimit(),
		files: files, meta: meta,
		dirs:    newLRUCache[string, []gameDirEntry](s3DirCacheMaxEntries, 0, s3DirCacheTTL),
		missing: newLRUCache[string, struct{}](s3MissingCacheMax, 0, s3MissingCacheTTL),
	}
	if strings.TrimSpace(cfg.Endpoint) != "" {
		fc, err := newHTTPNodeClient(cfg.Endpoint, cfg.Token, cfg.Proxy, cfg.TLSInsecureSkipVerify)
		if err != nil {
			return nil, err
		}
		t.forward = fc
	}
	return t, nil
}

func (t *remoteTarget) clearCaches() {
	if t == nil {
		return
	}
	if t.files != nil {
		t.files.Clear()
	}
	if t.meta != nil {
		t.meta.Clear()
	}
	if t.dirs != nil {
		t.dirs.Clear()
	}
	if t.missing != nil {
		t.missing.Clear()
	}
}

// RemoteCacheStats is the admin-visible snapshot of one remote node backend's
// in-memory caches.
type RemoteCacheStats struct {
	FileCache            CacheStats `json:"file_cache"`
	MetaCache            CacheStats `json:"meta_cache"`
	DirCache             CacheStats `json:"dir_cache"`
	MissingCache         CacheStats `json:"missing_cache"`
	CacheLimitBytes      int64      `json:"cache_limit_bytes"`
	CacheEntryLimitBytes int64      `json:"cache_entry_limit_bytes"`
}

func (t *remoteTarget) stats() RemoteCacheStats {
	if t == nil {
		return RemoteCacheStats{}
	}
	st := RemoteCacheStats{CacheLimitBytes: t.cacheLimitBytes, CacheEntryLimitBytes: t.maxEntryBytes}
	if t.files != nil {
		st.FileCache = t.files.Stats()
	}
	if t.meta != nil {
		st.MetaCache = t.meta.Stats()
	}
	if t.dirs != nil {
		st.DirCache = t.dirs.Stats()
	}
	if t.missing != nil {
		st.MissingCache = t.missing.Stats()
	}
	return st
}

func (t *remoteTarget) rootName() string {
	return strings.TrimSpace(t.cfg.Root)
}

func (t *remoteTarget) packMode() string {
	switch strings.TrimSpace(t.cfg.PackMode) {
	case "stream":
		return "stream"
	case "cached":
		return "cached"
	default:
		return "auto"
	}
}

func (t *remoteTarget) client(a *App) (nodeClient, error) {
	mode := strings.TrimSpace(t.cfg.ConnectMode)
	if mode == "" {
		mode = "auto"
	}
	if (mode == "auto" || mode == "reverse") && a.nodeHub != nil {
		if c := a.nodeHub.client(t.cfg.NodeID); c != nil {
			return c, nil
		}
	}
	if (mode == "auto" || mode == "forward") && t.forward != nil {
		return t.forward, nil
	}
	if mode == "reverse" {
		return nil, fmt.Errorf("%w: 存储节点 %s 未连接", errStorageUnavailable, t.cfg.NodeID)
	}
	return nil, fmt.Errorf("%w: 无法连接存储节点 %s", errStorageUnavailable, t.cfg.NodeID)
}

func (a *App) resolveRemoteTarget(backendID int64) (*remoteTarget, error) {
	if backendID <= 0 {
		return nil, errStorageBackendNotFound
	}
	rt, ok := a.backendRuntimeByID(backendID)
	if !ok {
		return nil, errStorageBackendNotFound
	}
	if normalizeStorageBackendKind(rt.rec.Kind) != storageBackendKindRemote {
		return nil, errStorageBackendNotFound
	}
	if !rt.rec.Enabled {
		return nil, errStorageBackendDisabled
	}
	if rt.initErr != nil || rt.remote == nil {
		if rt.initErr != nil {
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, rt.initErr)
		}
		return nil, errStorageUnavailable
	}
	return rt.remote, nil
}

// remoteGameFS implements gameFS over a storage node's file API.
type remoteGameFS struct {
	target    *remoteTarget
	client    nodeClient
	root      string
	rel       string
	webPrefix string
	identity  string
}

func newRemoteGameFS(target *remoteTarget, client nodeClient, root, rel, webPrefix string, backendID int64) *remoteGameFS {
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	webPrefix = normalizeExtensionPath(webPrefix)
	return &remoteGameFS{
		target: target, client: client, root: root, rel: rel, webPrefix: webPrefix,
		identity: fmt.Sprintf("remote|%d|%s|%s", backendID, rel, webPrefix),
	}
}

func (r *remoteGameFS) cacheKey(full string) string {
	return r.identity + "|" + full
}

func (r *remoteGameFS) Identity() string { return r.identity }

// CachedFileLimit is the largest file size the remote backend caches in
// memory; runtime serving uses it instead of the 1 MiB default.
func (r *remoteGameFS) CachedFileLimit() int64 {
	if r.target == nil {
		return 0
	}
	return r.target.maxEntryBytes
}

func (r *remoteGameFS) missingKey(full string) string {
	return r.identity + "|missing|" + full
}

func (r *remoteGameFS) hasMissing(full string) bool {
	if r.target == nil || r.target.missing == nil {
		return false
	}
	_, hit := r.target.missing.Get(r.missingKey(full))
	return hit
}

func (r *remoteGameFS) markMissing(full string) {
	if r.target == nil || r.target.missing == nil {
		return
	}
	r.target.missing.Put(r.missingKey(full), struct{}{}, 0)
}

func (r *remoteGameFS) clearMissing(full string) {
	if r.target == nil || r.target.missing == nil {
		return
	}
	r.target.missing.Delete(r.missingKey(full))
}

func (r *remoteGameFS) fullRel(rel string) (string, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return "", errGameFileNotFound
	}
	if r.rel == "" {
		return clean, nil
	}
	if clean == "" {
		return r.rel, nil
	}
	return joinGameRel(r.rel, clean), nil
}

func (r *remoteGameFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	full, err := r.fullRel(rel)
	if err != nil {
		return gameFileInfo{}, err
	}
	if r.target == nil || r.target.meta == nil {
		info, err := r.client.Stat(ctx, r.root, full)
		if err != nil {
			return gameFileInfo{}, nodeStorageErr(err)
		}
		return info, nil
	}
	if r.hasMissing(full) {
		return gameFileInfo{}, errGameFileNotFound
	}
	key := r.cacheKey(full)
	if info, hit := r.target.meta.Get(key); hit {
		return info, nil
	}
	return r.target.statFlight.Do(key, func() (gameFileInfo, error) {
		if info, hit := r.target.meta.Get(key); hit {
			return info, nil
		}
		if r.hasMissing(full) {
			return gameFileInfo{}, errGameFileNotFound
		}
		info, err := r.client.Stat(ctx, r.root, full)
		if err != nil {
			mapped := nodeStorageErr(err)
			if storageErrorIsNotFound(mapped) {
				r.markMissing(full)
			}
			return gameFileInfo{}, mapped
		}
		r.clearMissing(full)
		r.target.meta.Put(key, info, 0)
		return info, nil
	})
}

// Open streams a byte range of a remote file. Small files already in memory
// are served locally, large files use the shared 1 MiB block cache (with a
// tee writer for sequential reads), and missing files are negatively cached.
func (r *remoteGameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	full, err := r.fullRel(rel)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	if r.hasMissing(full) {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	key := r.cacheKey(full)
	if entry, hit := r.target.files.Get(key); hit {
		info := entry.info
		start := offset
		if start < 0 {
			start = 0
		}
		if start > info.Size {
			start = info.Size
		}
		end := info.Size
		if length >= 0 && start+length < end {
			end = start + length
		}
		if int64(len(entry.data)) < end {
			end = int64(len(entry.data))
		}
		if start >= end {
			return io.NopCloser(bytes.NewReader(nil)), info, nil
		}
		return io.NopCloser(bytes.NewReader(entry.data[start:end])), info, nil
	}
	maxEntry := r.maxCachedFileBytes()
	if info, hit := r.target.meta.Get(key); hit && info.Size > maxEntry && maxEntry > 0 {
		start := offset
		if start < 0 {
			start = 0
		}
		span := length
		if span < 0 || start+span > info.Size {
			span = info.Size - start
		}
		if span > 0 {
			if rc, ok := r.openCachedRangeBlocks(ctx, full, info, start, span); ok {
				return rc, info, nil
			}
		}
	}
	rc, info, err := r.client.Open(ctx, r.root, full, offset, length)
	if err != nil {
		mapped := nodeStorageErr(err)
		if storageErrorIsNotFound(mapped) {
			r.markMissing(full)
		}
		return nil, gameFileInfo{}, mapped
	}
	r.clearMissing(full)
	if r.target != nil && r.target.meta != nil {
		r.target.meta.Put(key, info, 0)
	}
	start := offset
	if start < 0 {
		start = 0
	}
	span := length
	if span < 0 || start+span > info.Size {
		span = info.Size - start
	}
	if maxEntry > 0 && info.Size > maxEntry && start == 0 && span >= s3RangeBlockSize {
		return &remoteTeeBlockReader{
			body: rc, fs: r, full: full, info: info, total: info.Size, pos: 0,
		}, info, nil
	}
	return rc, info, nil
}

func (r *remoteGameFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	full, err := r.fullRel(rel)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultGameReadLimit
	}
	if r.hasMissing(full) {
		return nil, errGameFileNotFound
	}
	key := r.cacheKey(full)
	if entry, hit := r.target.files.Get(key); hit {
		data := entry.data
		if int64(len(data)) > limit {
			data = data[:limit]
		}
		return append([]byte(nil), data...), nil
	}
	if info, hit := r.target.meta.Get(key); hit {
		maxEntry := r.maxCachedFileBytes()
		if maxEntry > 0 && info.Size <= limit && info.Size <= maxEntry {
			data, _, err := r.ReadFileForServing(ctx, rel, limit)
			if err != nil {
				return nil, err
			}
			if data != nil {
				return data, nil
			}
		}
	}
	data, err := r.client.ReadFile(ctx, r.root, full, limit)
	if err != nil {
		mapped := nodeStorageErr(err)
		if storageErrorIsNotFound(mapped) {
			r.markMissing(full)
		}
		return nil, mapped
	}
	r.clearMissing(full)
	return data, nil
}

// ReadFileForServing fetches metadata and body in a single node request via the
// streaming open endpoint, avoiding the separate Stat round-trip for small
// runtime assets. Small files are cached in memory and concurrent misses for
// the same file are coalesced.
func (r *remoteGameFS) ReadFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error) {
	full, err := r.fullRel(rel)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	if r.target == nil || r.target.files == nil {
		return r.readFileForServingUncached(ctx, full, limit)
	}
	if r.hasMissing(full) {
		return nil, gameFileInfo{}, errGameFileNotFound
	}
	key := r.cacheKey(full)
	if entry, hit := r.target.files.Get(key); hit {
		if limit <= 0 || entry.info.Size > limit {
			return nil, entry.info, nil
		}
		return entry.data, entry.info, nil
	}
	if limit <= 0 {
		info, err := r.Stat(ctx, rel)
		return nil, info, err
	}
	flightKey := key + "|" + strconv.FormatInt(limit, 10)
	res, err := r.target.readFlight.Do(flightKey, func() (remoteReadFileResult, error) {
		if r.hasMissing(full) {
			return remoteReadFileResult{}, errGameFileNotFound
		}
		if entry, hit := r.target.files.Get(key); hit {
			if entry.info.Size > limit {
				return remoteReadFileResult{info: entry.info}, nil
			}
			return remoteReadFileResult(entry), nil
		}
		data, info, err := r.readFileForServingUncached(ctx, full, limit)
		if err != nil {
			if storageErrorIsNotFound(err) {
				r.markMissing(full)
			}
			return remoteReadFileResult{}, err
		}
		r.clearMissing(full)
		r.target.meta.Put(key, info, 0)
		maxEntry := r.maxCachedFileBytes()
		if data != nil && maxEntry > 0 && info.Size <= maxEntry && int64(len(data)) == info.Size {
			r.target.files.Put(key, remoteCachedFile{data: data, info: info}, int64(len(data)))
		}
		return remoteReadFileResult{data: data, info: info}, nil
	})
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	return res.data, res.info, nil
}

func (r *remoteGameFS) maxCachedFileBytes() int64 {
	if r.target == nil || r.target.files == nil {
		return 0
	}
	return r.target.maxEntryBytes
}

func (r *remoteGameFS) readFileForServingUncached(ctx context.Context, full string, limit int64) ([]byte, gameFileInfo, error) {
	rc, info, err := r.client.Open(ctx, r.root, full, -1, -1)
	if err != nil {
		return nil, gameFileInfo{}, nodeStorageErr(err)
	}
	defer rc.Close()
	if limit <= 0 || info.Size > limit {
		return nil, info, nil
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, limit+1))
	if readErr != nil {
		return nil, info, nodeStorageErr(readErr)
	}
	if int64(len(data)) > limit {
		return nil, info, nil
	}
	return data, info, nil
}

func (r *remoteGameFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	full, err := r.fullRel(rel)
	if err != nil {
		return nil, errGameFileNotFound
	}
	if r.target == nil || r.target.dirs == nil {
		entries, err := r.client.List(ctx, r.root, full)
		if err != nil {
			return nil, nodeStorageErr(err)
		}
		return entries, nil
	}
	// Do not gate listings on the shared missing cache: Stat() reports
	// directories as not-found (it only accepts files), so probing a directory
	// through the runtime asset metadata endpoint marks it missing right before
	// List() checks whether it is a directory. A successful listing clears the
	// marker again.
	key := r.cacheKey(full)
	if cached, hit := r.target.dirs.Get(key); hit {
		out := make([]gameDirEntry, len(cached))
		copy(out, cached)
		return out, nil
	}
	entries, err := r.target.listFlight.Do(key, func() ([]gameDirEntry, error) {
		if cached, hit := r.target.dirs.Get(key); hit {
			return cached, nil
		}
		entries, err := r.client.List(ctx, r.root, full)
		if err != nil {
			mapped := nodeStorageErr(err)
			if storageErrorIsNotFound(mapped) {
				r.markMissing(full)
			}
			return nil, mapped
		}
		r.clearMissing(full)
		r.target.dirs.Put(key, entries, int64(len(entries)*64))
		return entries, nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]gameDirEntry, len(entries))
	copy(out, entries)
	// Cache listing metadata for sibling Stat calls.
	for _, e := range out {
		if e.IsDir {
			continue
		}
		child := joinGameRel(full, e.Name)
		r.target.meta.Put(r.cacheKey(child), gameFileInfo{Size: e.Size, ModTime: e.ModTime, ETag: e.ETag}, 0)
	}
	return out, nil
}

func remoteBlockCacheKey(identity, full string, info gameFileInfo, blockStart int64) string {
	etag := info.ETag
	if etag == "" {
		etag = httpcache.FileETag(info.ModTime, info.Size)
	}
	return identity + "|blk|" + full + "|" + etag + "|" + strconv.FormatInt(blockStart, 10) + "-" + strconv.FormatInt(info.Size, 10)
}

func remoteBlockLength(total, blockStart int64) int64 {
	length := int64(s3RangeBlockSize)
	if blockStart+length > total {
		length = total - blockStart
	}
	return length
}

// openCachedRangeBlocks serves a range from already-cached 1 MiB blocks when
// every block covering the range is resident. It never issues new node
// requests itself; the returned reader fetches missing blocks lazily.
func (r *remoteGameFS) openCachedRangeBlocks(ctx context.Context, full string, info gameFileInfo, start, span int64) (io.ReadCloser, bool) {
	if span <= 0 || r.target == nil || r.target.files == nil {
		return nil, false
	}
	end := start + span
	first := start / s3RangeBlockSize
	last := (end - 1) / s3RangeBlockSize
	for idx := first; idx <= last; idx++ {
		blockStart := idx * s3RangeBlockSize
		entry, hit := r.target.files.Get(remoteBlockCacheKey(r.identity, full, info, blockStart))
		if !hit || int64(len(entry.data)) != remoteBlockLength(info.Size, blockStart) {
			return nil, false
		}
	}
	fetch := func(fctx context.Context, blockStart, blockLen int64) ([]byte, error) {
		cacheKey := remoteBlockCacheKey(r.identity, full, info, blockStart)
		if entry, hit := r.target.files.Get(cacheKey); hit && int64(len(entry.data)) == blockLen {
			return entry.data, nil
		}
		return r.target.blockFlight.Do(cacheKey, func() ([]byte, error) {
			if entry, hit := r.target.files.Get(cacheKey); hit && int64(len(entry.data)) == blockLen {
				return entry.data, nil
			}
			rc, _, err := r.client.Open(fctx, r.root, full, blockStart, blockLen)
			if err != nil {
				mapped := nodeStorageErr(err)
				if storageErrorIsNotFound(mapped) {
					r.markMissing(full)
				}
				return nil, mapped
			}
			defer rc.Close()
			data, readErr := io.ReadAll(io.LimitReader(rc, blockLen+1))
			if readErr != nil {
				return nil, nodeStorageErr(readErr)
			}
			if int64(len(data)) != blockLen {
				return nil, fmt.Errorf("%w: remote file changed while reading", errStorageUnavailable)
			}
			r.target.files.Put(cacheKey, remoteCachedFile{data: data}, int64(len(data)))
			return data, nil
		})
	}
	return &remoteBlockReader{ctx: ctx, fetch: fetch, total: info.Size, pos: start, end: end, curIdx: -1}, true
}

type remoteBlockReader struct {
	ctx    context.Context
	fetch  func(context.Context, int64, int64) ([]byte, error)
	total  int64
	pos    int64
	end    int64
	cur    []byte
	curIdx int64
}

func (r *remoteBlockReader) Read(p []byte) (int, error) {
	if r.pos >= r.end {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	idx := r.pos / s3RangeBlockSize
	if r.cur == nil || r.curIdx != idx {
		blockStart := idx * s3RangeBlockSize
		blockLen := remoteBlockLength(r.total, blockStart)
		data, err := r.fetch(r.ctx, blockStart, blockLen)
		if err != nil {
			return 0, err
		}
		r.cur, r.curIdx = data, idx
	}
	off := r.pos - idx*s3RangeBlockSize
	if off >= int64(len(r.cur)) {
		return 0, fmt.Errorf("%w: short remote range block", errStorageUnavailable)
	}
	n := copy(p, r.cur[off:])
	if max := r.end - r.pos; int64(n) > max {
		n = int(max)
	}
	r.pos += int64(n)
	return n, nil
}

func (r *remoteBlockReader) Close() error { return nil }

// remoteTeeBlockReader streams a sequential remote read while storing each
// completed 1 MiB block in the shared content cache, making repeat plays and
// seeks local without adding latency to the first read.
type remoteTeeBlockReader struct {
	body     io.ReadCloser
	fs       *remoteGameFS
	full     string
	info     gameFileInfo
	total    int64
	pos      int64
	buf      []byte
	bufStart int64
	closed   bool
}

func (r *remoteTeeBlockReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.pos = r.appendCached(p[:n], r.pos)
	}
	return n, err
}

func (r *remoteTeeBlockReader) appendCached(chunk []byte, pos int64) int64 {
	for len(chunk) > 0 {
		blockIdx := pos / s3RangeBlockSize
		blockStart := blockIdx * s3RangeBlockSize
		if r.buf == nil || r.bufStart != blockStart {
			r.buf = r.buf[:0]
			r.bufStart = blockStart
		}
		want := remoteBlockLength(r.total, blockStart)
		if pos-blockStart != int64(len(r.buf)) {
			return pos
		}
		take := int64(len(chunk))
		if remain := want - int64(len(r.buf)); take > remain {
			take = remain
		}
		r.buf = append(r.buf, chunk[:take]...)
		chunk = chunk[take:]
		pos += take
		if int64(len(r.buf)) == want {
			if r.fs != nil && r.fs.target != nil && r.fs.target.files != nil {
				key := remoteBlockCacheKey(r.fs.identity, r.full, r.info, blockStart)
				r.fs.target.files.Put(key, remoteCachedFile{data: append([]byte(nil), r.buf...)}, int64(len(r.buf)))
			}
			r.buf = nil
		}
	}
	return pos
}

func (r *remoteTeeBlockReader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	return r.body.Close()
}

// remoteRefForGame resolves the node and relative path of a remote game.
func (a *App) remoteRefForGame(g Game) (*remoteTarget, string, string, error) {
	refID, rel, ok := parseRemoteRef(g.RootPath)
	if !ok {
		return nil, "", "", errGameFileNotFound
	}
	backendID := g.BackendID
	if backendID <= 0 {
		backendID = refID
	} else if backendID != refID {
		return nil, "", "", fmt.Errorf("%w: remote backend mismatch", errStorageUnavailable)
	}
	target, err := a.resolveRemoteTarget(backendID)
	if err != nil {
		return nil, "", "", err
	}
	client, err := target.client(a)
	if err != nil {
		return nil, "", "", err
	}
	_ = client
	return target, target.rootName(), rel, nil
}

func (a *App) remoteGameFSForGame(g Game) (gameFS, error) {
	target, root, rel, err := a.remoteRefForGame(g)
	if err != nil {
		return nil, err
	}
	client, err := target.client(a)
	if err != nil {
		return nil, err
	}
	return newRemoteGameFS(target, client, root, rel, gameWebPrefix(g), target.backendID), nil
}

// ---------- scan / register ----------

func (a *App) buildRemoteGameCandidate(ctx context.Context, target *remoteTarget, client nodeClient, rel string) (GameCandidate, bool) {
	if target == nil || client == nil {
		return GameCandidate{}, false
	}
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	rootURL := canonicalRemoteRoot(target.backendID, rel)
	dirName := path.Base(rel)
	if rel == "" {
		dirName = target.backendName
	}
	if kind := directArchiveKindForPath(rel); kind != "" {
		return a.buildRemoteArchiveCandidate(ctx, target, client, rel, kind)
	}
	meta, ok := detectGameFS(ctx, newRemoteGameFS(target, client, target.rootName(), rel, "", target.backendID), dirName)
	if !ok {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:               rootURL,
		Name:               meta.Name,
		Engine:             meta.Engine,
		WebRoot:            displayWebRoot(meta.WebPrefix),
		Title:              meta.Title,
		Version:            meta.Version,
		IconPath:           meta.IconPath,
		HasIcon:            meta.HasIcon,
		Directory:          meta.Directory,
		StorageKind:        storageKindRemote(),
		StorageBackendID:   target.backendID,
		StorageBackendName: target.backendName,
	}
	if g, err := a.store.GetGameByRoot(rootURL); err == nil {
		c.Already = true
		c.GameID = g.ID
		c.GameKey = g.Key
	}
	return c, true
}

func (a *App) registerRemoteGame(backendID int64, rel string) (Game, GameCandidate, error) {
	target, err := a.resolveRemoteTarget(backendID)
	if err != nil {
		return Game{}, GameCandidate{}, err
	}
	client, err := target.client(a)
	if err != nil {
		return Game{}, GameCandidate{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	c, ok := a.buildRemoteGameCandidate(ctx, target, client, rel)
	if !ok {
		return Game{}, c, errors.New("未在该存储节点目录检测到 RPG Maker MV / MZ 游戏")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := canonicalRemoteRoot(backendID, rel)
	storageKind := normalizeStorageKind(c.StorageKind)
	if c.StorageKind == "" {
		storageKind = storageKindRemote()
	}
	webRoot := canonicalRemoteWebRoot(backendID, rel, webPrefix)
	if isArchiveStorageKind(storageKind) {
		webRoot = packPathDisplay(rootPath, webPrefix)
	}
	var g Game
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     webRoot,
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: storageKind,
			BackendID:   backendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) ScanRemoteBackendGames(backendID int64, rel string) ([]GameCandidate, error) {
	target, err := a.resolveRemoteTarget(backendID)
	if err != nil {
		return nil, err
	}
	client, err := target.client(a)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(rel)
	if isRemoteRootPath(raw) {
		refID, p, ok := parseRemoteRef(raw)
		if !ok || refID != backendID {
			return nil, errors.New("无效的远程存储地址或与存储后端不匹配")
		}
		rel = p
	} else {
		rel = strings.Trim(normalizeExtensionPath(raw), "/")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out := []GameCandidate{}
	seen := map[string]bool{}
	pending := []string{rel}
	for depth := 0; depth <= 2 && len(pending) > 0; depth++ {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		scanCtx, scanCancel := context.WithCancel(ctx)
		next := []string{}
		var mu sync.Mutex
		var firstErr error
		sem := make(chan struct{}, remoteScanWorkers)
		var wg sync.WaitGroup
		for _, node := range pending {
			node := node
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-scanCtx.Done():
					return
				}
				defer func() { <-sem }()
				if scanCtx.Err() != nil {
					return
				}
				if c, ok := a.buildRemoteGameCandidate(scanCtx, target, client, node); ok {
					mu.Lock()
					if !seen[c.Path] {
						seen[c.Path] = true
						out = append(out, c)
					}
					mu.Unlock()
					return
				}
				entries, err := client.List(scanCtx, target.rootName(), node)
				if err != nil {
					mapped := nodeStorageErr(err)
					if storageErrorIsNotFound(mapped) {
						return
					}
					mu.Lock()
					if firstErr == nil {
						firstErr = mapped
					}
					mu.Unlock()
					scanCancel()
					return
				}
				for _, entry := range entries {
					if !entry.IsDir {
						if kind := directArchiveKindForPath(entry.Name); kind != "" {
							fp := joinGameRel(node, entry.Name)
							if c, ok := a.buildRemoteArchiveCandidate(scanCtx, target, client, fp, kind); ok {
								mu.Lock()
								if !seen[c.Path] {
									seen[c.Path] = true
									out = append(out, c)
								}
								mu.Unlock()
							}
						}
						continue
					}
					if skipScanDirName(entry.Name) {
						continue
					}
					if depth < 2 {
						mu.Lock()
						next = append(next, joinGameRel(node, entry.Name))
						mu.Unlock()
					}
				}
			}()
		}
		wg.Wait()
		scanCancel()
		if firstErr != nil {
			return nil, firstErr
		}
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		sort.Strings(next)
		pending = next
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// browseRemoteStorage lists directories of the configured node root for the
// admin directory browser.
func (a *App) browseRemoteStorage(ctx context.Context, backendID int64, targetPath string) (StorageBrowseResult, error) {
	res := StorageBrowseResult{Source: storageBackendKindRemote, BackendID: backendID, Entries: []StorageBrowseEntry{}}
	target, err := a.resolveRemoteTarget(backendID)
	if err != nil {
		return res, err
	}
	client, err := target.client(a)
	if err != nil {
		return res, err
	}
	res.Roots = []StorageBrowseRoot{{Name: target.rootName(), Path: ""}}
	current := normalizeExtensionPath(targetPath)
	if rawPath := strings.TrimSpace(targetPath); isRemoteRootPath(rawPath) {
		refID, p, ok := parseRemoteRef(rawPath)
		if !ok || refID != backendID {
			return res, errors.New("无效的远程存储地址或与存储后端不匹配")
		}
		current = p
	}
	entries, err := client.List(ctx, target.rootName(), current)
	if err != nil {
		return res, nodeStorageErr(err)
	}
	for _, e := range entries {
		if !e.IsDir {
			continue
		}
		res.Entries = append(res.Entries, StorageBrowseEntry{Name: e.Name, Path: joinGameRel(current, e.Name), IsDir: true})
	}
	sortBrowseEntries(res.Entries)
	res.Path = current
	if current != "" {
		parent := path.Dir(current)
		if parent == "." || parent == "/" {
			parent = ""
		}
		res.Parent = parent
		res.HasParent = true
	}
	return res, nil
}

func remoteSupportsStream(delivery *packDelivery) bool {
	if delivery == nil {
		return false
	}
	switch delivery.kind {
	case storageBackendKindLocal:
		return true
	case storageBackendKindSMB:
		return !delivery.smbLocalTemp
	case storageBackendKindRemote:
		return delivery.remote != nil
	default:
		return false
	}
}
