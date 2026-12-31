package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/httpcache"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	settingPrimaryCacheAuto  = "primary_cache_auto"
	settingPrimaryCacheMaxMB = "primary_cache_max_mb"
	defaultPrimaryCacheMaxMB = 1024
	// primaryCacheRevalidateTTL bounds how long a cached file/archive may be
	// served without comparing its metadata against the origin backend.
	primaryCacheRevalidateTTL = 60
	// primaryCacheMetaFlushDelay coalesces the per-file metadata updates made
	// while auto-caching a directory game into batched meta.json writes.
	primaryCacheMetaFlushDelay = 200 * time.Millisecond
)

type primaryCacheFileMeta struct {
	Size       int64  `json:"size"`
	ModTime    int64  `json:"mod_time"`
	ETag       string `json:"etag,omitempty"`
	CachedAt   int64  `json:"cached_at"`
	LastAccess int64  `json:"last_access,omitempty"`
}

type primaryCacheMeta struct {
	GameID      int64                           `json:"game_id"`
	GameKey     string                          `json:"game_key"`
	GameName    string                          `json:"game_name"`
	Identity    string                          `json:"identity"`
	StorageKind string                          `json:"storage_kind"`
	RootPath    string                          `json:"root_path"`
	WebPrefix   string                          `json:"web_prefix,omitempty"`
	Pinned      bool                            `json:"pinned"`
	Complete    bool                            `json:"complete"`
	Archive     bool                            `json:"archive,omitempty"`
	ArchiveMeta *primaryCacheFileMeta           `json:"archive_meta,omitempty"`
	Files       map[string]primaryCacheFileMeta `json:"files,omitempty"`
	TotalBytes  int64                           `json:"total_bytes"`
	UpdatedAt   int64                           `json:"updated_at"`
	LastAccess  int64                           `json:"last_access"`
}

// primaryCacheStore keeps a content-addressed local mirror of primary SMB/S3
// game files under <data>/primary-cache/<key>/.
type primaryCacheStore struct {
	mu          sync.Mutex
	root        string
	metas       map[string]*primaryCacheMeta
	loaded      map[string]bool
	validated   map[string]int64
	prefetchMu  sync.Mutex
	rootScanned bool
	dirty       map[string]bool
	flushTimer  *time.Timer
	flushDelay  time.Duration
}

func newPrimaryCacheStore(root string) *primaryCacheStore {
	return &primaryCacheStore{
		root:       root,
		metas:      map[string]*primaryCacheMeta{},
		loaded:     map[string]bool{},
		validated:  map[string]int64{},
		dirty:      map[string]bool{},
		flushDelay: primaryCacheMetaFlushDelay,
	}
}

// beginValidation returns true when the cached source metadata should be
// rechecked against the origin backend for key.
func (c *primaryCacheStore) beginValidation(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	ts, ok := c.validated[key]
	if ok && now()-ts < primaryCacheRevalidateTTL {
		return false
	}
	return true
}

func (c *primaryCacheStore) markValidated(key string) {
	c.mu.Lock()
	if c.validated == nil {
		c.validated = map[string]int64{}
	}
	c.validated[key] = now()
	c.mu.Unlock()
}

func (c *primaryCacheStore) archiveMetaInfo(key string) (primaryCacheFileMeta, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.loadMetaLocked(key)
	if m == nil || !m.Archive || m.ArchiveMeta == nil {
		return primaryCacheFileMeta{}, false
	}
	return *m.ArchiveMeta, true
}

func (c *primaryCacheStore) dir(key string) string {
	return filepath.Join(c.root, key)
}

func (c *primaryCacheStore) metaPath(key string) string {
	return filepath.Join(c.dir(key), "meta.json")
}

func (c *primaryCacheStore) archivePath(key string) string {
	return filepath.Join(c.dir(key), "archive.bin")
}

func (c *primaryCacheStore) filePath(key, rel string) string {
	return filepath.Join(c.dir(key), "files", filepath.FromSlash(rel))
}

func (c *primaryCacheStore) loadMetaLocked(key string) *primaryCacheMeta {
	if c.loaded[key] {
		if m := c.metas[key]; m != nil {
			if m.Files == nil {
				m.Files = map[string]primaryCacheFileMeta{}
			}
			return m
		}
		return nil
	}
	c.loaded[key] = true
	data, err := os.ReadFile(c.metaPath(key))
	if err != nil {
		return nil
	}
	var m primaryCacheMeta
	if err := json.Unmarshal(data, &m); err != nil {
		return nil
	}
	if m.Files == nil {
		m.Files = map[string]primaryCacheFileMeta{}
	}
	c.metas[key] = &m
	return &m
}

func (c *primaryCacheStore) saveMetaLocked(key string, m *primaryCacheMeta) error {
	if err := os.MkdirAll(c.dir(key), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir(key), ".meta-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(name)
		return writeErr
	}
	if err := os.Rename(name, c.metaPath(key)); err != nil {
		_ = os.Remove(name)
		return err
	}
	c.loaded[key] = true
	c.metas[key] = m
	return nil
}

// markMetaDirtyLocked schedules a coalesced meta.json write instead of
// rewriting the whole per-game index on every cached file.
func (c *primaryCacheStore) markMetaDirtyLocked(key string) {
	if c.dirty == nil {
		c.dirty = map[string]bool{}
	}
	c.dirty[key] = true
	if c.flushTimer == nil {
		delay := c.flushDelay
		if delay <= 0 {
			delay = primaryCacheMetaFlushDelay
		}
		c.flushTimer = time.AfterFunc(delay, c.flushDirtyMetas)
	}
}

// flushDirtyMetas persists all pending metadata updates. Callers that need an
// immediate durable snapshot can invoke flushMetaNow.
func (c *primaryCacheStore) flushDirtyMetas() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushDirtyLocked()
}

func (c *primaryCacheStore) flushDirtyLocked() {
	if c.flushTimer != nil {
		c.flushTimer.Stop()
		c.flushTimer = nil
	}
	if len(c.dirty) == 0 {
		return
	}
	for key := range c.dirty {
		delete(c.dirty, key)
		m := c.metas[key]
		if m == nil {
			continue
		}
		if err := c.saveMetaLocked(key, m); err != nil {
			log.Printf("primary cache save meta %s: %v", key, err)
		}
	}
}

func (c *primaryCacheStore) flushMetaNow() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushDirtyLocked()
}

func (c *primaryCacheStore) recalcMetaLocked(m *primaryCacheMeta) {
	var total int64
	for _, f := range m.Files {
		total += f.Size
	}
	if m.ArchiveMeta != nil {
		total += m.ArchiveMeta.Size
	}
	m.TotalBytes = total
	m.UpdatedAt = now()
}

func (c *primaryCacheStore) touchMetaLocked(m *primaryCacheMeta, key string, g Game) {
	m.GameID = g.ID
	m.GameKey = g.Key
	m.GameName = g.Name
	m.Identity = gameStorageIdentity(g)
	m.StorageKind = normalizeStorageKind(g.StorageKind)
	m.RootPath = g.RootPath
	m.WebPrefix = normalizeObjectPrefix(g.WebPrefix)
	m.LastAccess = now()
}

func (c *primaryCacheStore) allMetasLocked() []*primaryCacheMeta {
	keys := map[string]bool{}
	for k := range c.metas {
		keys[k] = true
	}
	if !c.rootScanned {
		if entries, err := os.ReadDir(c.root); err == nil {
			c.rootScanned = true
			for _, e := range entries {
				if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
					keys[e.Name()] = true
				}
			}
		}
	}
	out := make([]*primaryCacheMeta, 0, len(keys))
	for k := range keys {
		if m := c.loadMetaLocked(k); m != nil {
			out = append(out, m)
		}
	}
	return out
}

func (c *primaryCacheStore) keyForMetaLocked(m *primaryCacheMeta) string {
	for k, v := range c.metas {
		if v == m {
			return k
		}
	}
	return ""
}

func (c *primaryCacheStore) removeDirLocked(key string) {
	_ = os.RemoveAll(c.dir(key))
	delete(c.metas, key)
	delete(c.loaded, key)
	delete(c.validated, key)
	delete(c.dirty, key)
}

// enforceLimitLocked evicts unpinned cache entries (or, for the entry currently
// being written, its oldest files) so unpinned cache stays under maxBytes.
func (c *primaryCacheStore) enforceLimitLocked(maxBytes int64, keepKey string) {
	if maxBytes <= 0 {
		return
	}
	_ = c.allMetasLocked()
	var unpinned int64
	for _, m := range c.metas {
		if m != nil && !m.Pinned {
			unpinned += m.TotalBytes
		}
	}
	for unpinned > maxBytes {
		var candidateKey string
		var candidate *primaryCacheMeta
		for k, m := range c.metas {
			if m == nil || m.Pinned {
				continue
			}
			if candidate == nil || m.LastAccess < candidate.LastAccess {
				candidate, candidateKey = m, k
			}
		}
		if candidate == nil {
			return
		}
		if candidateKey == keepKey && !candidate.Archive && len(candidate.Files) > 0 {
			var oldestRel string
			var oldest primaryCacheFileMeta
			first := true
			for rel, fm := range candidate.Files {
				if first || fm.LastAccess < oldest.LastAccess || (fm.LastAccess == oldest.LastAccess && fm.CachedAt < oldest.CachedAt) {
					oldestRel, oldest, first = rel, fm, false
				}
			}
			if !first {
				_ = os.Remove(c.filePath(candidateKey, oldestRel))
				delete(candidate.Files, oldestRel)
				if oldest.Size > 0 {
					unpinned -= oldest.Size
				}
				c.recalcMetaLocked(candidate)
				c.markMetaDirtyLocked(candidateKey)
				continue
			}
		}
		removed := candidate.TotalBytes
		c.removeDirLocked(candidateKey)
		unpinned -= removed
	}
}

func (a *App) primaryCacheAuto() bool {
	raw, err := a.store.GetAppSetting(settingPrimaryCacheAuto)
	if err != nil {
		return false
	}
	raw = strings.ToLower(strings.TrimSpace(raw))
	return raw == "1" || raw == "true" || raw == "on"
}

func (a *App) primaryCacheMaxMB() int {
	raw, err := a.store.GetAppSetting(settingPrimaryCacheMaxMB)
	if err != nil || strings.TrimSpace(raw) == "" {
		return defaultPrimaryCacheMaxMB
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return defaultPrimaryCacheMaxMB
	}
	return n
}

func (a *App) primaryCacheMaxBytes() int64 {
	mb := a.primaryCacheMaxMB()
	if mb == 0 {
		return 0
	}
	return int64(mb) << 20
}

func (a *App) setPrimaryCacheSettings(auto bool, maxMB int) error {
	autoVal := "0"
	if auto {
		autoVal = "1"
	}
	if err := a.store.SetAppSetting(settingPrimaryCacheAuto, autoVal); err != nil {
		return err
	}
	return a.store.SetAppSetting(settingPrimaryCacheMaxMB, strconv.Itoa(maxMB))
}

// primaryCacheKeyForGame derives the cache directory key from the game's active
// storage identity.
func primaryCacheKeyForGame(g Game) string {
	return sha256hex("primary-cache|" + gameStorageIdentity(g))
}

// primaryCacheApplies reports whether g's active storage is an S3, SMB or
// remote-node source whose files can be mirrored into the local disk cache.
// This applies to any configured backend, not only the primary one.
func (a *App) primaryCacheApplies(g Game) (key, backendKind string, ok bool) {
	kind := normalizeStorageKind(g.StorageKind)
	backendMatches := func(backendID int64, want string) bool {
		if backendID <= 0 {
			// Legacy environment-configured S3 backend uses id 0.
			return want == storageBackendKindS3 && a.s3 != nil && a.cfg.S3Configured()
		}
		rt, found := a.backendRuntimeByID(backendID)
		if !found {
			return false
		}
		return normalizeStorageBackendKind(rt.rec.Kind) == want
	}
	if isArchiveStorageKind(kind) {
		root := strings.TrimSpace(g.RootPath)
		switch {
		case isPackRootPath(root):
			_, objectKey, ok := parseS3Ref(root)
			if !ok || objectKey == "" {
				return "", "", false
			}
			if !backendMatches(g.BackendID, storageBackendKindS3) {
				return "", "", false
			}
			return primaryCacheKeyForGame(g), storageBackendKindS3, true
		case isSMBRootPath(root):
			refID, rel, ok := parseSMBRef(root)
			if !ok || rel == "" {
				return "", "", false
			}
			backendID := g.BackendID
			if backendID <= 0 {
				backendID = refID
			} else if backendID != refID {
				return "", "", false
			}
			if !backendMatches(backendID, storageBackendKindSMB) {
				return "", "", false
			}
			return primaryCacheKeyForGame(g), storageBackendKindSMB, true
		case isRemoteRootPath(root):
			refID, rel, ok := parseRemoteRef(root)
			if !ok || rel == "" {
				return "", "", false
			}
			backendID := g.BackendID
			if backendID <= 0 {
				backendID = refID
			} else if backendID != refID {
				return "", "", false
			}
			if !backendMatches(backendID, storageBackendKindRemote) {
				return "", "", false
			}
			return primaryCacheKeyForGame(g), storageBackendKindRemote, true
		default:
			return "", "", false
		}
	}
	switch kind {
	case storageKindS3(), storageKindSMB(), storageKindRemote():
		backendID := g.BackendID
		if backendID <= 0 && kind == storageKindSMB() {
			if refID, _, ok := parseSMBRef(g.RootPath); ok {
				backendID = refID
			}
		}
		if backendID <= 0 && kind == storageKindRemote() {
			if refID, _, ok := parseRemoteRef(g.RootPath); ok {
				backendID = refID
			}
		}
		if !backendMatches(backendID, kind) {
			return "", "", false
		}
		return primaryCacheKeyForGame(g), kind, true
	default:
		return "", "", false
	}
}

func cacheFileInfo(fm primaryCacheFileMeta) gameFileInfo {
	info := gameFileInfo{Size: fm.Size, ModTime: time.Unix(fm.ModTime, 0).UTC(), ETag: fm.ETag}
	if info.ETag == "" {
		info.ETag = httpcache.FileETag(info.ModTime, info.Size)
	}
	return info
}

// --- cache store operations ---

func (c *primaryCacheStore) cachedFile(key, rel string) (path string, fm primaryCacheFileMeta, ok bool) {
	clean, valid := cleanGameRel(rel)
	if !valid || clean == "" {
		return "", fm, false
	}
	c.mu.Lock()
	m := c.loadMetaLocked(key)
	if m == nil {
		c.mu.Unlock()
		return "", fm, false
	}
	fm, ok = m.Files[clean]
	if !ok {
		c.mu.Unlock()
		return "", fm, false
	}
	fm.LastAccess = now()
	m.Files[clean] = fm
	m.LastAccess = now()
	c.mu.Unlock()
	path = c.filePath(key, clean)
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		c.mu.Lock()
		if mm := c.loadMetaLocked(key); mm != nil {
			delete(mm.Files, clean)
			c.recalcMetaLocked(mm)
			c.markMetaDirtyLocked(key)
		}
		c.mu.Unlock()
		return "", primaryCacheFileMeta{}, false
	}
	return path, fm, true
}

func (c *primaryCacheStore) cachedArchivePath(key string) (string, bool) {
	c.mu.Lock()
	m := c.loadMetaLocked(key)
	if m == nil || !m.Archive || m.ArchiveMeta == nil {
		c.mu.Unlock()
		return "", false
	}
	m.LastAccess = now()
	c.mu.Unlock()
	path := c.archivePath(key)
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return path, true
}

func (c *primaryCacheStore) hasRenderableContent(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.loadMetaLocked(key)
	if m == nil {
		return false
	}
	return len(m.Files) > 0 || m.Archive || m.Pinned || m.Complete
}

func (a *App) primaryCachePutFile(g Game, key, rel string, data []byte, info gameFileInfo) {
	if !a.primaryCacheAuto() {
		return
	}
	clean, ok := cleanGameRel(rel)
	if !ok || clean == "" {
		return
	}
	max := a.primaryCacheMaxBytes()
	if max > 0 && int64(len(data)) > max {
		return
	}
	c := a.primaryCache
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.loadMetaLocked(key)
	if m == nil {
		m = &primaryCacheMeta{Files: map[string]primaryCacheFileMeta{}}
	}
	if m.Files == nil {
		m.Files = map[string]primaryCacheFileMeta{}
	}
	dest := c.filePath(key, clean)
	if err := writeFileAtomic(dest, data); err != nil {
		log.Printf("primary cache write %s: %v", clean, err)
		return
	}
	ts := now()
	m.Files[clean] = primaryCacheFileMeta{
		Size: int64(len(data)), ModTime: info.ModTime.Unix(), ETag: info.ETag, CachedAt: ts, LastAccess: ts,
	}
	if m.Archive {
		m.Archive, m.ArchiveMeta = false, nil
	}
	c.touchMetaLocked(m, key, g)
	c.recalcMetaLocked(m)
	c.loaded[key] = true
	c.metas[key] = m
	if c.validated == nil {
		c.validated = map[string]int64{}
	}
	c.validated[key] = ts
	c.markMetaDirtyLocked(key)
	c.enforceLimitLocked(max, key)
}

func writeFileAtomic(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, wErr := tmp.Write(data)
	cErr := tmp.Close()
	if wErr == nil {
		wErr = cErr
	}
	if wErr != nil {
		_ = os.Remove(name)
		return wErr
	}
	if err := os.Chmod(name, 0o644); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, dest); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func (c *primaryCacheStore) commitFileTemp(key string, g Game, rel, tmpPath string, size int64, info gameFileInfo, maxBytes int64, pinned bool) error {
	clean, ok := cleanGameRel(rel)
	if !ok || clean == "" {
		_ = os.Remove(tmpPath)
		return errors.New("invalid cache path")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.loadMetaLocked(key)
	if m == nil {
		m = &primaryCacheMeta{Files: map[string]primaryCacheFileMeta{}}
	}
	if m.Files == nil {
		m.Files = map[string]primaryCacheFileMeta{}
	}
	dest := c.filePath(key, clean)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if info.Size == 0 {
		info.Size = size
	}
	ts := now()
	m.Files[clean] = primaryCacheFileMeta{
		Size: info.Size, ModTime: info.ModTime.Unix(), ETag: info.ETag, CachedAt: ts, LastAccess: ts,
	}
	if pinned {
		m.Pinned = true
		m.Complete = true
	}
	c.touchMetaLocked(m, key, g)
	c.recalcMetaLocked(m)
	c.loaded[key] = true
	c.metas[key] = m
	if c.validated == nil {
		c.validated = map[string]int64{}
	}
	c.validated[key] = ts
	c.markMetaDirtyLocked(key)
	if !pinned {
		c.enforceLimitLocked(maxBytes, key)
	}
	return nil
}

func (c *primaryCacheStore) commitArchive(g Game, key, tmpPath string, info gameFileInfo, pinned bool, maxBytes int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(c.dir(key), 0o755); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	dest := c.archivePath(key)
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	ts := now()
	m := &primaryCacheMeta{
		Files:  map[string]primaryCacheFileMeta{},
		Pinned: pinned, Complete: true, Archive: true,
		ArchiveMeta: &primaryCacheFileMeta{Size: info.Size, ModTime: info.ModTime.Unix(), ETag: info.ETag, CachedAt: ts, LastAccess: ts},
	}
	c.touchMetaLocked(m, key, g)
	c.recalcMetaLocked(m)
	c.loaded[key] = true
	c.metas[key] = m
	if c.validated == nil {
		c.validated = map[string]int64{}
	}
	c.validated[key] = ts
	c.markMetaDirtyLocked(key)
	if !pinned {
		c.enforceLimitLocked(maxBytes, key)
	}
	return nil
}

func (c *primaryCacheStore) removeKey(key string) {
	c.mu.Lock()
	c.removeDirLocked(key)
	delete(c.validated, key)
	c.mu.Unlock()
}

func (c *primaryCacheStore) removeForGame(gameID int64) {
	c.mu.Lock()
	for _, m := range c.allMetasLocked() {
		if m.GameID == gameID {
			if key := c.keyForMetaLocked(m); key != "" {
				c.removeDirLocked(key)
			}
		}
	}
	c.mu.Unlock()
}

func (c *primaryCacheStore) clear(includePinned bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	removed := 0
	for _, m := range c.allMetasLocked() {
		if includePinned || !m.Pinned {
			if key := c.keyForMetaLocked(m); key != "" {
				c.removeDirLocked(key)
				removed++
			}
		}
	}
	return removed
}

func (c *primaryCacheStore) cachedList(key, rel string) ([]gameDirEntry, bool) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, false
	}
	c.mu.Lock()
	m := c.loadMetaLocked(key)
	if m == nil || len(m.Files) == 0 {
		c.mu.Unlock()
		return nil, false
	}
	children := map[string]bool{}
	for fileRel := range m.Files {
		if clean != "" {
			if !strings.HasPrefix(fileRel, clean+"/") {
				continue
			}
			rest := strings.TrimPrefix(fileRel, clean+"/")
			if rest == "" {
				continue
			}
			name, isDir := rest, false
			if idx := strings.IndexByte(rest, '/'); idx >= 0 {
				name, isDir = rest[:idx], true
			}
			children[name] = isDir
		} else {
			name, isDir := fileRel, false
			if idx := strings.IndexByte(fileRel, '/'); idx >= 0 {
				name, isDir = fileRel[:idx], true
			}
			if existing, exists := children[name]; !exists || isDir {
				children[name] = isDir || existing
			}
		}
	}
	c.mu.Unlock()
	if len(children) == 0 {
		return nil, false
	}
	out := make([]gameDirEntry, 0, len(children))
	for name, isDir := range children {
		out = append(out, gameDirEntry{Name: name, IsDir: isDir})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, true
}

// --- views / API ---

type PrimaryCacheEntryView struct {
	GameID      int64  `json:"game_id"`
	GameKey     string `json:"game_key"`
	GameName    string `json:"game_name"`
	StorageKind string `json:"storage_kind"`
	RootPath    string `json:"root_path"`
	Pinned      bool   `json:"pinned"`
	Complete    bool   `json:"complete"`
	Archive     bool   `json:"archive"`
	Bytes       int64  `json:"bytes"`
	Files       int    `json:"files"`
	UpdatedAt   int64  `json:"updated_at"`
	LastAccess  int64  `json:"last_access"`
}

type PrimaryCacheState struct {
	AutoCache   bool                    `json:"auto_cache"`
	MaxMB       int                     `json:"max_mb"`
	CacheDir    string                  `json:"cache_dir"`
	TotalBytes  int64                   `json:"total_bytes"`
	AutoBytes   int64                   `json:"auto_bytes"`
	PinnedBytes int64                   `json:"pinned_bytes"`
	Entries     []PrimaryCacheEntryView `json:"entries"`
}

func cacheEntryView(m *primaryCacheMeta) PrimaryCacheEntryView {
	files := len(m.Files)
	if m.Archive {
		files = 1
	}
	return PrimaryCacheEntryView{
		GameID: m.GameID, GameKey: m.GameKey, GameName: m.GameName,
		StorageKind: m.StorageKind, RootPath: m.RootPath,
		Pinned: m.Pinned, Complete: m.Complete, Archive: m.Archive,
		Bytes: m.TotalBytes, Files: files, UpdatedAt: m.UpdatedAt, LastAccess: m.LastAccess,
	}
}

func (a *App) primaryCacheState() PrimaryCacheState {
	c := a.primaryCache
	state := PrimaryCacheState{
		AutoCache: a.primaryCacheAuto(), MaxMB: a.primaryCacheMaxMB(),
		CacheDir: c.root, Entries: []PrimaryCacheEntryView{},
	}
	c.mu.Lock()
	for _, m := range c.allMetasLocked() {
		v := cacheEntryView(m)
		state.TotalBytes += v.Bytes
		if m.Pinned {
			state.PinnedBytes += v.Bytes
		} else {
			state.AutoBytes += v.Bytes
		}
		state.Entries = append(state.Entries, v)
	}
	c.mu.Unlock()
	sort.Slice(state.Entries, func(i, j int) bool {
		if state.Entries[i].Pinned != state.Entries[j].Pinned {
			return state.Entries[i].Pinned
		}
		if state.Entries[i].LastAccess != state.Entries[j].LastAccess {
			return state.Entries[i].LastAccess > state.Entries[j].LastAccess
		}
		return state.Entries[i].GameName < state.Entries[j].GameName
	})
	return state
}

func (a *App) primaryCacheStatusForGame(g Game) map[string]any {
	key, _, ok := a.primaryCacheApplies(g)
	resp := map[string]any{"eligible": ok, "cached": false, "pinned": false, "complete": false, "archive": false, "bytes": int64(0), "files": 0}
	if !ok {
		return resp
	}
	c := a.primaryCache
	c.mu.Lock()
	m := c.loadMetaLocked(key)
	if m != nil {
		v := cacheEntryView(m)
		resp = map[string]any{
			"eligible": true, "cached": true, "pinned": v.Pinned, "complete": v.Complete,
			"archive": v.Archive, "bytes": v.Bytes, "files": v.Files, "updated_at": v.UpdatedAt, "last_access": v.LastAccess,
		}
	}
	c.mu.Unlock()
	return resp
}

func (a *App) handleAdminPrimaryCache(w http.ResponseWriter, r *http.Request, admin User, rest string) {
	rest = strings.Trim(rest, "/")
	switch {
	case rest == "" && r.Method == http.MethodGet:
		writeJSON(w, 200, a.primaryCacheState())
	case rest == "" && r.Method == http.MethodDelete:
		includePinned := r.URL.Query().Get("include_pinned") == "1" || r.URL.Query().Get("include_pinned") == "true"
		removed := a.primaryCache.clear(includePinned)
		a.audit(r, &admin, "", "primary_cache_clear", fmt.Sprintf("清理主存储缓存（%d 项）", removed))
		writeJSON(w, 200, map[string]any{"state": a.primaryCacheState(), "removed": removed})
	case rest == "settings" && (r.Method == http.MethodPut || r.Method == http.MethodPost):
		var req struct {
			AutoCache bool `json:"auto_cache"`
			MaxMB     int  `json:"max_mb"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		if req.MaxMB < 0 || req.MaxMB > 1<<20 {
			writeError(w, 400, "自动缓存上限无效")
			return
		}
		if err := a.setPrimaryCacheSettings(req.AutoCache, req.MaxMB); err != nil {
			writeError(w, 500, "保存主存储缓存设置失败")
			return
		}
		if max := a.primaryCacheMaxBytes(); max > 0 {
			a.primaryCache.mu.Lock()
			a.primaryCache.enforceLimitLocked(max, "")
			a.primaryCache.mu.Unlock()
		}
		a.audit(r, &admin, "", "primary_cache_settings", fmt.Sprintf("自动缓存=%t，上限=%d MiB", req.AutoCache, req.MaxMB))
		writeJSON(w, 200, a.primaryCacheState())
	default:
		writeError(w, 404, "not found")
	}
}

func (a *App) handleAdminGamePrimaryCache(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, a.primaryCacheStatusForGame(g))
	case http.MethodDelete:
		a.primaryCache.removeForGame(g.ID)
		a.clearGameCaches()
		a.audit(r, &admin, "", "game_primary_cache_remove", "移除游戏本地缓存："+g.Name)
		writeJSON(w, 200, map[string]any{"ok": true, "cache": a.primaryCacheStatusForGame(g)})
	case http.MethodPost:
		key, _, ok := a.primaryCacheApplies(g)
		if !ok {
			writeError(w, 400, "该游戏所在存储不支持本地缓存")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), a.cfg.LongOperationTimeout())
		defer cancel()
		if err := a.manualPrimaryCache(ctx, g, key); err != nil {
			if errors.Is(err, errStorageUnavailable) || isStorageUnavailable(err) {
				writeError(w, 503, "无法访问该存储源")
			} else if errors.Is(err, errStorageBackendDisabled) {
				writeError(w, 400, "存储后端已停用")
			} else if errors.Is(err, errStorageBackendNotFound) {
				writeError(w, 400, "存储后端不存在")
			} else if errors.Is(err, errGameFileNotFound) {
				writeError(w, 404, "文件或目录不存在")
			} else {
				writeError(w, 400, err.Error())
			}
			return
		}
		a.clearGameCaches()
		a.audit(r, &admin, "", "game_primary_cache", "手动缓存游戏到本地："+g.Name)
		writeJSON(w, 200, map[string]any{"ok": true, "cache": a.primaryCacheStatusForGame(g)})
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (a *App) originArchivePackSource(g Game) (packSource, error) {
	root := strings.TrimSpace(g.RootPath)
	if isPackRootPath(root) {
		bucket, key, ok := parseS3Ref(root)
		if !ok || key == "" {
			return nil, errGameFileNotFound
		}
		target, err := a.resolveS3Target(g.BackendID)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(bucket, target.bucket) {
			return nil, errStorageUnavailable
		}
		return newS3PackSource(target.svc, bucket, key), nil
	}
	if isSMBRootPath(root) {
		refID, rel, ok := parseSMBRef(root)
		if !ok || rel == "" {
			return nil, errGameFileNotFound
		}
		if g.BackendID > 0 && g.BackendID != refID {
			return nil, errStorageUnavailable
		}
		target, err := a.resolveSMBTarget(refID)
		if err != nil {
			return nil, err
		}
		return newSMBPackSource(target.svc, rel), nil
	}
	if isRemoteRootPath(root) {
		refID, rel, ok := parseRemoteRef(root)
		if !ok || rel == "" {
			return nil, errGameFileNotFound
		}
		if g.BackendID > 0 && g.BackendID != refID {
			return nil, errStorageUnavailable
		}
		target, err := a.resolveRemoteTarget(refID)
		if err != nil {
			return nil, err
		}
		client, err := target.client(a)
		if err != nil {
			return nil, err
		}
		return newRemotePackSource(target, client, target.rootName(), rel), nil
	}
	return nil, errGameFileNotFound
}

// manualPrimaryCache downloads the entire active game into the local cache and
// pins it so it is not evicted by the automatic cache size limit.
func (a *App) manualPrimaryCache(ctx context.Context, g Game, key string) error {
	c := a.primaryCache
	c.prefetchMu.Lock()
	defer c.prefetchMu.Unlock()
	if err := os.MkdirAll(c.root, 0o755); err != nil {
		return fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	if isArchiveStorageKind(g.StorageKind) {
		src, err := a.originArchivePackSource(g)
		if err != nil {
			return err
		}
		meta, err := src.ReadMeta(ctx)
		if err != nil {
			return err
		}
		tmp, err := os.CreateTemp(c.root, "pin-archive-*")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		rc, err := src.OpenRange(ctx, 0, -1)
		if err != nil {
			tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		_, copyErr := io.Copy(tmp, rc)
		rc.Close()
		closeErr := tmp.Close()
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			_ = os.Remove(tmpName)
			return fmt.Errorf("%w: %v", errStorageUnavailable, copyErr)
		}
		st, err := os.Stat(tmpName)
		if err != nil {
			_ = os.Remove(tmpName)
			return err
		}
		info := gameFileInfo{Size: st.Size(), ModTime: meta.ModTime, ETag: meta.ETag}
		if info.Size != meta.Size && meta.Size > 0 {
			// The archive may have been replaced; trust the downloaded size.
			info.ETag = ""
		}
		return c.commitArchive(g, key, tmpName, info, true, 0)
	}
	origin, err := a.originDirectoryGameFS(g)
	if err != nil {
		return err
	}
	staging, err := os.MkdirTemp(c.root, "pin-dir-*")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()
	filesRoot := filepath.Join(staging, "files")
	meta := &primaryCacheMeta{Files: map[string]primaryCacheFileMeta{}}
	var walk func(rel string) error
	walk = func(rel string) error {
		entries, err := origin.List(ctx, rel)
		if err != nil {
			return err
		}
		for _, e := range entries {
			child := joinGameRel(rel, e.Name)
			if e.IsDir {
				if rel == "" && (e.Name == "save" || e.Name == "cheat-settings") {
					continue
				}
				if err := walk(child); err != nil {
					return err
				}
				continue
			}
			rc, info, err := origin.Open(ctx, child, 0, -1)
			if err != nil {
				return err
			}
			dest := filepath.Join(filesRoot, filepath.FromSlash(child))
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				rc.Close()
				return err
			}
			f, err := os.Create(dest)
			if err != nil {
				rc.Close()
				return err
			}
			written, copyErr := io.Copy(f, rc)
			rc.Close()
			closeErr := f.Close()
			if copyErr == nil {
				copyErr = closeErr
			}
			if copyErr != nil {
				return fmt.Errorf("%w: %v", errStorageUnavailable, copyErr)
			}
			ts := now()
			size := info.Size
			if size <= 0 {
				size = written
			}
			meta.Files[child] = primaryCacheFileMeta{
				Size: size, ModTime: info.ModTime.Unix(), ETag: info.ETag, CachedAt: ts, LastAccess: ts,
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return err
	}
	c.touchMetaLocked(meta, key, g)
	meta.Pinned = true
	meta.Complete = true
	c.recalcMetaLocked(meta)
	if err := writeMetaFile(filepath.Join(staging, "meta.json"), meta); err != nil {
		return err
	}
	c.mu.Lock()
	_ = os.RemoveAll(c.dir(key))
	if err := os.Rename(staging, c.dir(key)); err != nil {
		c.mu.Unlock()
		return err
	}
	cleanup = false
	c.loaded[key] = true
	c.metas[key] = meta
	c.mu.Unlock()
	return nil
}

func writeMetaFile(path string, m *primaryCacheMeta) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}
