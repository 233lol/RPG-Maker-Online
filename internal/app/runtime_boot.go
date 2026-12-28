package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	bootCacheMaxEntry = 8 << 20
	bootCacheMaxTotal = 64 << 20
)

type bootCacheKey struct {
	userID        int64
	gameID        int64
	base          string
	managerURL    string
	revision      string
	limits        StorageLimits
	maxSave       int64
	savesDisabled bool
	cheat         bool
	gameUpdatedAt int64
}

type bootCacheEntry struct {
	etag    string
	payload []byte
	sig     bootCacheSig
}

type bootCacheScope struct {
	userID int64
	gameID int64
}

type bootCacheSig struct {
	global uint64
	user   uint64
	game   uint64
	pair   uint64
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

func bootStateETag(g Game, u User, managerURL, base string, maxSave int64, savesDisabled bool, revision string, metas []SaveMeta, versions []StorageVersion, prefsVersion, globalPrefsVersion int64, limits StorageLimits, cheat bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "g:%d:%s:%s:%s:%d:%s;", g.ID, g.Key, g.Name, g.Engine, g.UpdatedAt, gameStorageIdentity(g))
	fmt.Fprintf(&b, "u:%d:%s;m:%s;base:%s;max:%d;sd:%t;rev:%s;", u.ID, u.Username, managerURL, base, maxSave, savesDisabled, revision)
	cfg := parseRuntimeConfig(g.RuntimeConfig)
	fmt.Fprintf(&b, "lim:%d:%d:%d;cheat:%t;", limits.MaxEntries, limits.MaxTotalBytes, limits.MaxValueBytes, cheat)
	if len(cfg.DefaultPrefs) > 0 {
		if raw, err := json.Marshal(cfg.DefaultPrefs); err == nil {
			fmt.Fprintf(&b, "dp:%s;", raw)
		}
	}
	fmt.Fprintf(&b, "av:%d:%d;", cfg.AvailableFrom, cfg.AvailableUntil)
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

func appendJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < 0x20 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			switch c {
			case '"':
				dst = append(dst, '\\', '"')
			case '\\':
				dst = append(dst, '\\', '\\')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				const hex = "0123456789abcdef"
				dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0x0f])
			}
			i++
			continue
		}
		if c >= 0x80 {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				dst = append(dst, `\ufffd`...)
				i++
				continue
			}
			if r == '\u2028' {
				dst = append(dst, `\u2028`...)
				i += size
				continue
			}
			if r == '\u2029' {
				dst = append(dst, `\u2029`...)
				i += size
				continue
			}
			dst = append(dst, s[i:i+size]...)
			i += size
			continue
		}
		dst = append(dst, c)
		i++
	}
	return append(dst, '"')
}

// appendSafeJSONRaw copies an already-valid JSON value while escaping the
// sequences that could break out of an inline script tag.
func appendSafeJSONRaw(dst, raw []byte) []byte {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '<' {
			dst = append(dst, `\u003c`...)
			continue
		}
		if raw[i] == 0xE2 && i+2 < len(raw) && raw[i+1] == 0x80 {
			if raw[i+2] == 0xA8 {
				dst = append(dst, `\u2028`...)
				i += 2
				continue
			}
			if raw[i+2] == 0xA9 {
				dst = append(dst, `\u2029`...)
				i += 2
				continue
			}
		}
		dst = append(dst, raw[i])
	}
	return dst
}

func appendJSONInt(dst []byte, v int64) []byte {
	return strconv.AppendInt(dst, v, 10)
}

func (a *App) buildBootPayload(g Game, u User, managerURL, base, revision string, metas []SaveMeta, files []SnapshotFile, storage []StorageEntry, prefs json.RawMessage, prefsVersion int64) ([]byte, error) {
	globalPrefs, globalPrefsVersion, err := a.store.GetGlobalRuntimePrefs(u.ID)
	if err != nil {
		return nil, err
	}
	return a.buildBootPayloadWithGlobal(g, u, managerURL, base, revision, metas, files, storage, prefs, prefsVersion, globalPrefs, globalPrefsVersion)
}

func (a *App) buildBootPayloadWithGlobal(g Game, u User, managerURL, base, revision string, metas []SaveMeta, files []SnapshotFile, storage []StorageEntry, prefs json.RawMessage, prefsVersion int64, globalPrefs json.RawMessage, globalPrefsVersion int64) ([]byte, error) {
	var totalSaveBytes int64
	for _, f := range files {
		totalSaveBytes += int64(len(f.Data))
	}
	lazySaveData := totalSaveBytes > a.cfg.bootLazyBytes()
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
	if len(prefs) > 0 && !json.Valid(prefs) {
		return nil, fmt.Errorf("invalid runtime prefs JSON")
	}
	if len(globalPrefs) > 0 && !json.Valid(globalPrefs) {
		return nil, fmt.Errorf("invalid global runtime prefs JSON")
	}
	var storageBytes int64
	for _, e := range storage {
		storageBytes += int64(len(e.Value))
	}
	estimate := 512 + len(files)*64 + len(metas)*48 + len(storage)*48
	if !lazySaveData {
		estimate += int(totalSaveBytes/3*4) + int(totalSaveBytes%3*4/3)
	}
	buf := make([]byte, 0, estimate)
	buf = append(buf, "window.__RMO_BOOT__="...)
	buf = append(buf, `{"game":{"id":`...)
	buf = appendJSONInt(buf, g.ID)
	buf = append(buf, `,"key":`...)
	buf = appendJSONString(buf, g.Key)
	buf = append(buf, `,"name":`...)
	buf = appendJSONString(buf, g.Name)
	buf = append(buf, `,"engine":`...)
	buf = appendJSONString(buf, g.Engine)
	buf = append(buf, `},"user":{"id":`...)
	buf = appendJSONInt(buf, u.ID)
	buf = append(buf, `,"username":`...)
	buf = appendJSONString(buf, u.Username)
	buf = append(buf, `},"virtual":{"root":"/rpg","webroot":`...)
	buf = appendJSONString(buf, virtualWeb)
	buf = append(buf, '}')
	if base != "" {
		buf = append(buf, `,"base":`...)
		buf = appendJSONString(buf, base)
	}
	if a.cheatInjectionEnabledCached(g) {
		buf = append(buf, `,"cheat":true`...)
	}
	buf = append(buf, `,"apiBase":`...)
	buf = appendJSONString(buf, base+"/_rmo/api")
	buf = append(buf, `,"files":[`...)
	for i, f := range files {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, `{"name":`...)
		buf = appendJSONString(buf, f.Name)
		buf = append(buf, `,"version":`...)
		buf = appendJSONInt(buf, f.Version)
		if !lazySaveData && len(f.Data) > 0 {
			buf = append(buf, `,"data":"`...)
			buf = base64.StdEncoding.AppendEncode(buf, f.Data)
			buf = append(buf, '"')
		}
		buf = append(buf, '}')
	}
	buf = append(buf, `],"tombstones":[`...)
	for i, t := range tombstones {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, `{"name":`...)
		buf = appendJSONString(buf, t.Name)
		buf = append(buf, `,"version":`...)
		buf = appendJSONInt(buf, t.Version)
		buf = append(buf, '}')
	}
	buf = append(buf, ']')
	if len(storage) > 0 {
		buf = append(buf, `,"storage":[`...)
		for i, e := range storage {
			if i > 0 {
				buf = append(buf, ',')
			}
			buf = append(buf, `{"key":`...)
			buf = appendJSONString(buf, e.Key)
			buf = append(buf, `,"value":`...)
			buf = appendJSONString(buf, e.Value)
			buf = append(buf, `,"version":`...)
			buf = appendJSONInt(buf, e.Version)
			if e.Deleted {
				buf = append(buf, `,"deleted":true`...)
			}
			buf = append(buf, '}')
		}
		buf = append(buf, ']')
	}
	buf = append(buf, `,"storageLimits":{"maxEntries":`...)
	buf = appendJSONInt(buf, int64(limits.MaxEntries))
	buf = append(buf, `,"maxTotalBytes":`...)
	buf = appendJSONInt(buf, int64(limits.MaxTotalBytes))
	buf = append(buf, `,"maxValueBytes":`...)
	buf = appendJSONInt(buf, int64(limits.MaxValueBytes))
	buf = append(buf, `},"storageUsage":{"count":`...)
	buf = appendJSONInt(buf, int64(len(storage)))
	buf = append(buf, `,"bytes":`...)
	buf = appendJSONInt(buf, storageBytes)
	buf = append(buf, '}')
	if len(prefs) > 0 {
		buf = append(buf, `,"prefs":`...)
		buf = appendSafeJSONRaw(buf, prefs)
	}
	if prefsVersion != 0 {
		buf = append(buf, `,"prefsVersion":`...)
		buf = appendJSONInt(buf, prefsVersion)
	}
	if len(globalPrefs) > 0 {
		buf = append(buf, `,"globalPrefs":`...)
		buf = appendSafeJSONRaw(buf, globalPrefs)
	}
	if globalPrefsVersion != 0 {
		buf = append(buf, `,"globalPrefsVersion":`...)
		buf = appendJSONInt(buf, globalPrefsVersion)
	}
	cfg := parseRuntimeConfig(g.RuntimeConfig)
	if len(cfg.DefaultPrefs) > 0 {
		if raw, err := json.Marshal(cfg.DefaultPrefs); err == nil {
			buf = append(buf, `,"gamePrefs":`...)
			buf = appendSafeJSONRaw(buf, raw)
		}
	}
	if cfg.AvailableFrom > 0 || cfg.AvailableUntil > 0 {
		buf = append(buf, `,"availability":{"from":`...)
		buf = appendJSONInt(buf, cfg.AvailableFrom)
		buf = append(buf, `,"until":`...)
		buf = appendJSONInt(buf, cfg.AvailableUntil)
		buf = append(buf, '}')
	}
	buf = append(buf, `,"managerUrl":`...)
	buf = appendJSONString(buf, managerURL)
	buf = append(buf, `,"maxSaveBytes":`...)
	buf = appendJSONInt(buf, a.gameMaxSaveBytes(g))
	if a.gameSavesDisabled(g) {
		buf = append(buf, `,"savesDisabled":true`...)
	}
	buf = append(buf, `,"runtimeVersion":`...)
	buf = appendJSONString(buf, revision)
	buf = append(buf, `,"gameUpdatedAt":`...)
	buf = appendJSONInt(buf, g.UpdatedAt)
	buf = append(buf, "};"...)
	return buf, nil
}

func (a *App) serveBootJS(w http.ResponseWriter, r *http.Request, g Game, u User, base string, pathMode bool) {
	managerURL := a.managerURLForGame(r, pathMode)
	_, revision := runtimeAsset()
	limits := a.store.StorageLimits()
	cheat := a.cheatInjectionEnabledCached(g)
	maxSave := a.gameMaxSaveBytes(g)
	savesDisabled := a.gameSavesDisabled(g)
	key := bootCacheKey{
		userID: u.ID, gameID: g.ID, base: base, managerURL: managerURL,
		revision: revision, limits: limits, maxSave: maxSave, savesDisabled: savesDisabled, cheat: cheat,
		gameUpdatedAt: g.UpdatedAt,
	}
	// Capture the scoped cache versions before reading any data so a concurrent
	// invalidating write cannot be overwritten by a stale cache entry.
	sig := a.bootCacheSig(u.ID, g.ID)
	if entry, ok := a.bootCache.Get(key); ok && entry.sig == sig {
		if etagMatches(r.Header.Get("If-None-Match"), entry.etag) {
			w.Header().Set("ETag", entry.etag)
			w.Header().Set("Cache-Control", "private, no-cache")
			w.Header().Add("Vary", "Accept-Encoding")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		serveBytesCachedWithKey(w, r, "boot.js", entry.payload, "text/javascript; charset=utf-8", "private, no-cache", entry.etag, "boot|"+entry.etag)
		return
	}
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
	prefs, prefsVersion, err := a.store.GetRuntimePrefs(u.ID, g.ID)
	if err != nil {
		http.Error(w, "读取运行偏好失败", http.StatusInternalServerError)
		return
	}
	globalPrefs, globalPrefsVersion, err := a.store.GetGlobalRuntimePrefs(u.ID)
	if err != nil {
		http.Error(w, "读取运行偏好失败", http.StatusInternalServerError)
		return
	}
	etag := bootStateETag(g, u, managerURL, base, maxSave, savesDisabled, revision, metas, versions, prefsVersion, globalPrefsVersion, limits, cheat)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(http.StatusNotModified)
		return
	}

	if entry, ok := a.bootCache.Get(key); ok && entry.sig == sig && entry.etag == etag {
		serveBytesCachedWithKey(w, r, "boot.js", entry.payload, "text/javascript; charset=utf-8", "private, no-cache", etag, "boot|"+etag)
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
	responseEtag := bootStateETag(g, u, managerURL, base, maxSave, savesDisabled, revision, dataMetas, dataVersions, prefsVersion, globalPrefsVersion, limits, cheat)
	if etagMatches(r.Header.Get("If-None-Match"), responseEtag) {
		w.Header().Set("ETag", responseEtag)
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	payload, err := a.buildBootPayloadWithGlobal(g, u, managerURL, base, revision, dataMetas, files, storage, prefs, prefsVersion, globalPrefs, globalPrefsVersion)
	if err != nil {
		http.Error(w, "生成启动数据失败", http.StatusInternalServerError)
		return
	}
	if a.bootCacheSig(u.ID, g.ID) == sig && len(payload) <= bootCacheMaxEntry {
		a.bootCache.Put(key, bootCacheEntry{etag: responseEtag, payload: payload, sig: sig}, int64(len(payload)))
	}
	serveBytesCachedWithKey(w, r, "boot.js", payload, "text/javascript; charset=utf-8", "private, no-cache", responseEtag, "boot|"+responseEtag)
}
