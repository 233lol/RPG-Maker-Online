package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	bootCacheMaxEntry = 8 << 20
	bootCacheMaxTotal = 64 << 20
)

type bootCacheKey struct {
	userID int64
	gameID int64
	base   string
}

type bootCacheEntry struct {
	etag    string
	payload []byte
}

func storageLimitError(l StorageLimits) string {
	total := fmt.Sprintf("%d KB", l.MaxTotalBytes>>10)
	if l.MaxTotalBytes%(1<<20) == 0 {
		total = fmt.Sprintf("%d MB", l.MaxTotalBytes>>20)
	}
	value := fmt.Sprintf("%d KB", l.MaxValueBytes>>10)
	if l.MaxValueBytes%(1<<20) == 0 && l.MaxValueBytes >= 1<<20 {
		value = fmt.Sprintf("%d MB", l.MaxValueBytes>>20)
	}
	return fmt.Sprintf("插件存储超出容量限制（最多 %d 条 / %s，单条 %s）", l.MaxEntries, total, value)
}

func bootStateETag(g Game, u User, managerURL, base string, maxSave int64, revision string, metas []SaveMeta, versions []StorageVersion, prefsVersion, globalPrefsVersion int64, limits StorageLimits, cheat bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "g:%d:%s:%s:%s:%d;", g.ID, g.Key, g.Name, g.Engine, g.UpdatedAt)
	fmt.Fprintf(&b, "u:%d:%s;m:%s;base:%s;max:%d;rev:%s;", u.ID, u.Username, managerURL, base, maxSave, revision)
	fmt.Fprintf(&b, "lim:%d:%d:%d;cheat:%t;", limits.MaxEntries, limits.MaxTotalBytes, limits.MaxValueBytes, cheat)
	fmt.Fprintf(&b, "gp:%d;", globalPrefsVersion)
	for _, m := range metas {
		fmt.Fprintf(&b, "f:%d:%s:%d:%s:%d:%t;", m.ID, m.Name, m.Version, m.SHA256, m.Size, m.Deleted)
	}
	for _, v := range versions {
		fmt.Fprintf(&b, "s:%s:%d;", v.Key, v.Version)
	}
	fmt.Fprintf(&b, "p:%d;", prefsVersion)
	return `"` + sha256bytes([]byte(b.String()))[:32] + `"`
}

func etagMatches(header, etag string) bool {
	if header == "" {
		return false
	}
	norm := func(v string) string {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(v, "W/")
		return v
	}
	want := norm(etag)
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || norm(part) == want {
			return true
		}
	}
	return false
}

func (a *App) buildBootPayload(g Game, u User, managerURL, base, revision string, metas []SaveMeta, files []SnapshotFile, storage []StorageEntry, prefs json.RawMessage, prefsVersion int64) ([]byte, error) {
	var totalSaveBytes int64
	for _, f := range files {
		totalSaveBytes += int64(len(f.Data))
	}
	lazySaveData := totalSaveBytes > a.cfg.bootLazyBytes()
	bootFiles := make([]bootFile, 0, len(files))
	for _, f := range files {
		bf := bootFile{Name: f.Name, Version: f.Version}
		if !lazySaveData {
			bf.Data = base64.StdEncoding.EncodeToString(f.Data)
		}
		bootFiles = append(bootFiles, bf)
	}
	tombstones := make([]SnapshotTombstone, 0)
	for _, m := range metas {
		if m.Deleted {
			tombstones = append(tombstones, SnapshotTombstone{Name: m.Name, Version: m.Version})
		}
	}
	virtualWeb := "/rpg"
	if g.Engine == "mv" {
		virtualWeb = "/rpg/www"
	}
	limits := a.store.StorageLimits()
	globalPrefs, globalPrefsVersion, err := a.store.GetGlobalRuntimePrefs(u.ID)
	if err != nil {
		return nil, err
	}
	var storageBytes int64
	for _, e := range storage {
		storageBytes += int64(len(e.Value))
	}
	boot := runtimeBoot{
		Game:           map[string]any{"id": g.ID, "key": g.Key, "name": g.Name, "engine": g.Engine},
		User:           map[string]any{"id": u.ID, "username": u.Username},
		Virtual:        map[string]any{"root": "/rpg", "webroot": virtualWeb},
		Base:           base,
		APIBase:        base + "/_rmo/api",
		Files:          bootFiles,
		Tombstones:     tombstones,
		Storage:        storage,
		StorageLimits:  &runtimeStorageLimits{MaxEntries: limits.MaxEntries, MaxTotalBytes: limits.MaxTotalBytes, MaxValueBytes: limits.MaxValueBytes},
		StorageUsage:   &runtimeStorageUsage{Count: len(storage), Bytes: storageBytes},
		Prefs:          prefs,
		PrefsVer:       prefsVersion,
		GlobalPrefs:    globalPrefs,
		GlobalPrefsVer: globalPrefsVersion,
		Cheat:          a.gameCheatInjectionEnabled(g),
		Manager:        managerURL,
		MaxSave:        a.cfg.MaxSaveBytes,
		Revision:       revision,
	}
	jb, err := json.Marshal(boot)
	if err != nil {
		return nil, err
	}
	safeJSON := strings.ReplaceAll(string(jb), "<", `\u003c`)
	safeJSON = strings.ReplaceAll(safeJSON, "\u2028", `\u2028`)
	safeJSON = strings.ReplaceAll(safeJSON, "\u2029", `\u2029`)
	return []byte("window.__RMO_BOOT__=" + safeJSON + ";"), nil
}

func (a *App) serveBootJS(w http.ResponseWriter, r *http.Request, g Game, u User, base string, pathMode bool) {
	managerURL := a.managerURLForGame(r, pathMode)
	_, revision := runtimeAsset()
	metas, err := a.store.ListSaveMetas(u.ID, g.ID)
	if err != nil {
		http.Error(w, "读取存档失败", http.StatusInternalServerError)
		return
	}
	versions, err := a.store.ListStorageVersions(u.ID, g.ID)
	if err != nil {
		http.Error(w, "读取插件存储失败", http.StatusInternalServerError)
		return
	}
	_, prefsVersion, err := a.store.GetRuntimePrefs(u.ID, g.ID)
	if err != nil {
		http.Error(w, "读取运行偏好失败", http.StatusInternalServerError)
		return
	}
	_, globalPrefsVersion, err := a.store.GetGlobalRuntimePrefs(u.ID)
	if err != nil {
		http.Error(w, "读取运行偏好失败", http.StatusInternalServerError)
		return
	}
	limits := a.store.StorageLimits()
	cheat := a.gameCheatInjectionEnabled(g)
	etag := bootStateETag(g, u, managerURL, base, a.cfg.MaxSaveBytes, revision, metas, versions, prefsVersion, globalPrefsVersion, limits, cheat)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(http.StatusNotModified)
		return
	}

	key := bootCacheKey{userID: u.ID, gameID: g.ID, base: base}
	a.bootMu.Lock()
	entry, ok := a.bootCache[key]
	a.bootMu.Unlock()
	if ok && entry.etag == etag {
		serveBytesCached(w, r, "boot.js", entry.payload, "text/javascript; charset=utf-8", "private, no-cache", etag)
		return
	}

	dataMetas, files, storage, err := a.store.LoadBootData(u.ID, g.ID)
	if err != nil {
		http.Error(w, "读取存档失败", http.StatusInternalServerError)
		return
	}
	dataVersions := make([]StorageVersion, len(storage))
	for i, e := range storage {
		dataVersions[i] = StorageVersion{Key: e.Key, Version: e.Version}
	}
	responseEtag := bootStateETag(g, u, managerURL, base, a.cfg.MaxSaveBytes, revision, dataMetas, dataVersions, prefsVersion, globalPrefsVersion, limits, cheat)
	if etagMatches(r.Header.Get("If-None-Match"), responseEtag) {
		w.Header().Set("ETag", responseEtag)
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	prefs, prefsVersion, err := a.store.GetRuntimePrefs(u.ID, g.ID)
	if err != nil {
		http.Error(w, "读取运行偏好失败", http.StatusInternalServerError)
		return
	}
	payload, err := a.buildBootPayload(g, u, managerURL, base, revision, dataMetas, files, storage, prefs, prefsVersion)
	if err != nil {
		http.Error(w, "生成启动数据失败", http.StatusInternalServerError)
		return
	}
	if len(payload) <= bootCacheMaxEntry {
		a.bootMu.Lock()
		if a.bootCache == nil {
			a.bootCache = map[bootCacheKey]bootCacheEntry{}
		}
		if a.bootCacheSize+int64(len(payload)) > bootCacheMaxTotal {
			for k := range a.bootCache {
				delete(a.bootCache, k)
			}
			a.bootCacheSize = 0
		}
		if old, exists := a.bootCache[key]; exists {
			a.bootCacheSize -= int64(len(old.payload))
		}
		a.bootCache[key] = bootCacheEntry{etag: responseEtag, payload: payload}
		a.bootCacheSize += int64(len(payload))
		a.bootMu.Unlock()
	}
	serveBytesCached(w, r, "boot.js", payload, "text/javascript; charset=utf-8", "private, no-cache", responseEtag)
}
