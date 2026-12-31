package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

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
	readFlight      flightGroup[remoteReadFileResult]
	statFlight      flightGroup[gameFileInfo]
	listFlight      flightGroup[[]gameDirEntry]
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
		dirs: newLRUCache[string, []gameDirEntry](s3DirCacheMaxEntries, 0, s3DirCacheTTL),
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
}

// RemoteCacheStats is the admin-visible snapshot of one remote node backend's
// in-memory caches.
type RemoteCacheStats struct {
	FileCache            CacheStats `json:"file_cache"`
	MetaCache            CacheStats `json:"meta_cache"`
	DirCache             CacheStats `json:"dir_cache"`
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
	key := r.cacheKey(full)
	if info, hit := r.target.meta.Get(key); hit {
		return info, nil
	}
	return r.target.statFlight.Do(key, func() (gameFileInfo, error) {
		if info, hit := r.target.meta.Get(key); hit {
			return info, nil
		}
		info, err := r.client.Stat(ctx, r.root, full)
		if err != nil {
			return gameFileInfo{}, nodeStorageErr(err)
		}
		r.target.meta.Put(key, info, 0)
		return info, nil
	})
}

func (r *remoteGameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	full, err := r.fullRel(rel)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	rc, info, err := r.client.Open(ctx, r.root, full, offset, length)
	if err != nil {
		return nil, gameFileInfo{}, nodeStorageErr(err)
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
	data, err := r.client.ReadFile(ctx, r.root, full, limit)
	if err != nil {
		return nil, nodeStorageErr(err)
	}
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
		if entry, hit := r.target.files.Get(key); hit {
			if entry.info.Size > limit {
				return remoteReadFileResult{info: entry.info}, nil
			}
			return remoteReadFileResult{data: entry.data, info: entry.info}, nil
		}
		data, info, err := r.readFileForServingUncached(ctx, full, limit)
		if err != nil {
			return remoteReadFileResult{}, err
		}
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
			return nil, nodeStorageErr(err)
		}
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
		next := []string{}
		for _, node := range pending {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
			}
			if c, ok := a.buildRemoteGameCandidate(ctx, target, client, node); ok {
				if !seen[c.Path] {
					seen[c.Path] = true
					out = append(out, c)
				}
				continue
			}
			entries, err := client.List(ctx, target.rootName(), node)
			if err != nil {
				if storageErrorIsNotFound(nodeStorageErr(err)) {
					continue
				}
				return nil, nodeStorageErr(err)
			}
			for _, entry := range entries {
				if !entry.IsDir {
					if kind := directArchiveKindForPath(entry.Name); kind != "" {
						fp := joinGameRel(node, entry.Name)
						if c, ok := a.buildRemoteArchiveCandidate(ctx, target, client, fp, kind); ok {
							if !seen[c.Path] {
								seen[c.Path] = true
								out = append(out, c)
							}
						}
					}
					continue
				}
				if skipScanDirName(entry.Name) {
					continue
				}
				if depth < 2 {
					next = append(next, joinGameRel(node, entry.Name))
				}
			}
		}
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
