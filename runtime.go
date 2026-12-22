package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var headOpenRe = regexp.MustCompile(`(?i)<head\b[^>]*>`)
var viewportMetaRe = regexp.MustCompile(`(?i)<meta\b[^>]*\bname\s*=\s*["']viewport["'][^>]*>`)

const gameViewportMeta = `<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no, viewport-fit=cover">`

func runtimeScriptTagFor(base string) string {
	_, hash := runtimeAsset()
	return `<script src="` + html.EscapeString(base) + `/_rmo/runtime.js?v=` + hash + `"></script>`
}
func bootScriptTagFor(base string) string {
	_, hash := runtimeAsset()
	return `<script src="` + html.EscapeString(base) + `/_rmo/boot.js?v=` + hash + `"></script>`
}

func injectHeadScript(raw []byte, tag string) []byte {
	out := string(raw)
	if loc := headOpenRe.FindStringIndex(out); loc != nil {
		return []byte(out[:loc[1]] + tag + out[loc[1]:])
	}
	if loc := strings.Index(strings.ToLower(out), "<html"); loc >= 0 {
		if end := strings.Index(out[loc:], ">"); end >= 0 {
			pos := loc + end + 1
			return []byte(out[:pos] + tag + out[pos:])
		}
	}
	return []byte(tag + out)
}

func rootFileExists(root *os.Root, rel string) bool {
	f, err := root.Open(filepath.FromSlash(strings.TrimPrefix(rel, "/")))
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	return err == nil && !st.IsDir()
}

func rootFileContains(root *os.Root, rel, needle string) bool {
	f, err := root.Open(filepath.FromSlash(strings.TrimPrefix(rel, "/")))
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return false
	}
	return strings.Contains(string(b), needle)
}

func (a *App) cheatDirValid() bool {
	if a.cfg.CheatDir == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(a.cfg.CheatDir, "init", "import.js"))
	return err == nil && !st.IsDir()
}

func (a *App) localCheatExists(root *os.Root, webRel string) bool {
	return rootFileExists(root, filepath.ToSlash(filepath.Join(webRel, "cheat", "init", "import.js")))
}

func (a *App) embeddedCheatEnabled() bool {
	return a.cheatEmbedded && a.cheatFS != nil && !a.cfg.DisableCheat
}

func (a *App) gameHasCheat(root *os.Root, webRel string) bool {
	if a.cheatDirValid() {
		return true
	}
	if a.localCheatExists(root, webRel) {
		return true
	}
	return a.embeddedCheatEnabled()
}

func cheatAlreadyReferenced(raw []byte, root *os.Root, webRel string) bool {
	const needle = "cheat/init/import.js"
	if strings.Contains(string(raw), needle) {
		return true
	}
	for _, rel := range []string{"js/main.js", "FOSSILindex.html"} {
		if rootFileContains(root, filepath.ToSlash(filepath.Join(webRel, filepath.FromSlash(rel))), needle) {
			return true
		}
	}
	return false
}

// injectGameHTML rewrites only the HTTP response: it normalizes the viewport
// meta for tablets/safe-area handling and prepends the boot + runtime scripts.
func injectGameHTML(raw []byte, inject string) string {
	out := string(raw)
	if loc := viewportMetaRe.FindStringIndex(out); loc != nil {
		out = out[:loc[0]] + gameViewportMeta + out[loc[1]:]
	} else {
		// Most MV/MZ index.html files have no width=device-width viewport meta;
		// add one so tablets lay the canvas out at device width.
		inject = gameViewportMeta + inject
	}
	if loc := headOpenRe.FindStringIndex(out); loc != nil {
		return out[:loc[1]] + inject + out[loc[1]:]
	}
	if loc := strings.Index(strings.ToLower(out), "<html"); loc >= 0 {
		if end := strings.Index(out[loc:], ">"); end >= 0 {
			pos := loc + end + 1
			return out[:pos] + inject + out[pos:]
		}
	}
	return inject + out
}

func splitURLPathSuffix(u string) (string, string) {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		return u[:i], u[i:]
	}
	return u, ""
}

func pathModeReservedPath(p string) bool {
	for _, r := range []string{"/api", "/launch", "/_rmo", "/play", "/assets"} {
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}

// rewritePathModeResource prefixes a root-absolute resource path with the game
// base ("/play/<key>") while leaving URLs that already carry the base or point
// at manager/runtime endpoints untouched.
func rewritePathModeResource(raw, base string) string {
	if base == "" || raw == "" || raw[0] != '/' || strings.HasPrefix(raw, "//") {
		return raw
	}
	pathPart, suffix := splitURLPathSuffix(raw)
	if pathPart == base || strings.HasPrefix(pathPart, base+"/") {
		return raw
	}
	if pathModeReservedPath(pathPart) {
		return raw
	}
	return base + pathPart + suffix
}

var (
	htmlSrcAttrRe     = regexp.MustCompile(`(?i)(\b(?:src|poster)\s*=\s*)(["'])(/[^"']*)`)
	htmlLinkHrefRe    = regexp.MustCompile(`(?i)(<link\b[^>]*?\bhref\s*=\s*)(["'])(/[^"']*)`)
	htmlSrcsetRe      = regexp.MustCompile(`(?i)(\bsrcset\s*=\s*)(["'])([^"']*)`)
	cssURLQuotedRe    = regexp.MustCompile(`(?i)(url\(\s*)(["'])(/[^"']*)`)
	cssURLUnquotedRe  = regexp.MustCompile(`(?i)(url\(\s*)(/[^)'"\s]*)`)
	cssImportQuotedRe = regexp.MustCompile(`(?i)(@import\s+)(["'])(/[^"']*)`)
)

func rewritePathModeCSS(s, base string) string {
	if base == "" || s == "" {
		return s
	}
	s = cssURLQuotedRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := cssURLQuotedRe.FindStringSubmatch(m)
		return sub[1] + sub[2] + rewritePathModeResource(sub[3], base)
	})
	s = cssURLUnquotedRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := cssURLUnquotedRe.FindStringSubmatch(m)
		return sub[1] + rewritePathModeResource(sub[2], base)
	})
	s = cssImportQuotedRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := cssImportQuotedRe.FindStringSubmatch(m)
		return sub[1] + sub[2] + rewritePathModeResource(sub[3], base)
	})
	return s
}

func rewriteSrcset(value, base string) string {
	parts := strings.Split(value, ",")
	for i, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			continue
		}
		fields[0] = rewritePathModeResource(fields[0], base)
		parts[i] = strings.Join(fields, " ")
	}
	return strings.Join(parts, ", ")
}

func rewritePathModeHTML(s, base string) string {
	if base == "" || s == "" {
		return s
	}
	s = htmlSrcAttrRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlSrcAttrRe.FindStringSubmatch(m)
		return sub[1] + sub[2] + rewritePathModeResource(sub[3], base)
	})
	s = htmlLinkHrefRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlLinkHrefRe.FindStringSubmatch(m)
		return sub[1] + sub[2] + rewritePathModeResource(sub[3], base)
	})
	s = htmlSrcsetRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlSrcsetRe.FindStringSubmatch(m)
		return sub[1] + sub[2] + rewriteSrcset(sub[3], base)
	})
	return rewritePathModeCSS(s, base)
}

var mimeByExt = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".json": "application/json; charset=utf-8",
	".webmanifest": "application/manifest+json; charset=utf-8",
	".wasm":        "application/wasm", ".xml": "application/xml; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".bmp": "image/bmp", ".ico": "image/x-icon",
	".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".m4a": "audio/mp4", ".aac": "audio/aac",
	".wav": "audio/wav", ".flac": "audio/flac", ".mid": "audio/midi", ".midi": "audio/midi",
	".mp4": "video/mp4", ".webm": "video/webm", ".m4v": "video/mp4", ".ogv": "video/ogg",
	".ttf": "font/ttf", ".otf": "font/otf", ".woff": "font/woff", ".woff2": "font/woff2",
	".txt": "text/plain; charset=utf-8", ".csv": "text/csv; charset=utf-8",
	".wasm.map": "application/json",
}

func contentTypeFor(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ct, ok := mimeByExt[ext]; ok {
		return ct
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

type runtimeStorageLimits struct {
	MaxEntries    int `json:"maxEntries"`
	MaxTotalBytes int `json:"maxTotalBytes"`
	MaxValueBytes int `json:"maxValueBytes"`
}

type runtimeStorageUsage struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

type runtimeBoot struct {
	Game           map[string]any        `json:"game"`
	User           map[string]any        `json:"user"`
	Virtual        map[string]any        `json:"virtual"`
	Base           string                `json:"base,omitempty"`
	Cheat          bool                  `json:"cheat,omitempty"`
	APIBase        string                `json:"apiBase"`
	Files          []bootFile            `json:"files"`
	Tombstones     []SnapshotTombstone   `json:"tombstones"`
	Storage        []StorageEntry        `json:"storage,omitempty"`
	StorageLimits  *runtimeStorageLimits `json:"storageLimits,omitempty"`
	StorageUsage   *runtimeStorageUsage  `json:"storageUsage,omitempty"`
	Prefs          json.RawMessage       `json:"prefs,omitempty"`
	PrefsVer       int64                 `json:"prefsVersion,omitempty"`
	GlobalPrefs    json.RawMessage       `json:"globalPrefs,omitempty"`
	GlobalPrefsVer int64                 `json:"globalPrefsVersion,omitempty"`
	Manager        string                `json:"managerUrl"`
	MaxSave        int64                 `json:"maxSaveBytes"`
	Revision       string                `json:"runtimeVersion"`
}

type bootFile struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
	Data    string `json:"data,omitempty"`
}

const bootLazyBytesThreshold = 2 << 20

// serveGameHost handles all requests for a game, either on its per-game
// subdomain (base == "", pathMode == false) or below its path prefix
// (base == "/play/<key>", pathMode == true) after the prefix was stripped.
func (a *App) serveGameHost(w http.ResponseWriter, r *http.Request, key, base string, pathMode bool) {
	g, err := a.store.GetGameByKey(key)
	if err != nil || !g.Enabled {
		http.Error(w, "游戏不存在或已停用", http.StatusNotFound)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	p := r.URL.Path
	if p == "/_rmo/runtime.js" {
		b, hash := runtimeAsset()
		serveBytesCached(w, r, "runtime.js", b, "text/javascript; charset=utf-8", "no-cache", `W/"`+hash+`"`)
		return
	}
	if p == "/_rmo/enter" {
		a.handleGameEnter(w, r, g, base, pathMode)
		return
	}
	if strings.HasPrefix(p, "/_rmo/api/") {
		a.handleRuntimeAPI(w, r, g)
		return
	}
	if strings.HasPrefix(p, "/_rmo/") && p != "/_rmo/boot.js" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tok, err := r.Cookie(runtimeCookie)
	if err != nil || tok.Value == "" {
		a.runtimeUnauthorized(w, r, base, pathMode)
		return
	}
	u, err := a.store.GetRuntimeSession(sha256hex(tok.Value), g.ID, a.cfg.runtimeTTL(), false)
	if err != nil {
		a.runtimeUnauthorized(w, r, base, pathMode)
		return
	}

	if p == "/" || p == "/index.html" {
		a.serveInjectedIndex(w, r, g, u, base)
		return
	}
	if p == "/_rmo/boot.js" {
		a.serveBootJS(w, r, g, u, base, pathMode)
		return
	}
	a.serveGameAsset(w, r, g, u, base, pathMode)
}

func (a *App) runtimeUnauthorized(w http.ResponseWriter, r *http.Request, base string, pathMode bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	manager := html.EscapeString(a.managerURLForGame(r, pathMode))
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>需要重新启动游戏</title>
<style>body{background:#15161c;color:#e8e8ef;font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;margin:0}main{text-align:center;max-width:420px;padding:32px}a{color:#8fa2ff}</style></head>
<body><main><h1>会话已失效</h1><p>请回到游戏管理器重新点击“开始游戏”。</p><p><a href="%s">返回管理器</a></p></main></body></html>`, manager)
}

func (a *App) handleGameEnter(w http.ResponseWriter, r *http.Request, g Game, base string, pathMode bool) {
	ticket := r.URL.Query().Get("ticket")
	if ticket == "" {
		a.runtimeUnauthorized(w, r, base, pathMode)
		return
	}
	userID, gameID, err := a.store.ConsumeLaunchTicket(sha256hex(ticket), g.ID)
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>启动票据无效</title></head><body style="background:#15161c;color:#e8e8ef;font-family:system-ui;text-align:center;padding:80px"><h2>启动票据无效或已过期</h2><p><a style="color:#8fa2ff" href="%s">返回管理器重新启动</a></p></body></html>`, html.EscapeString(a.managerURLForGame(r, pathMode)))
		return
	}
	if !g.Enabled {
		http.Error(w, "游戏已停用", http.StatusForbidden)
		return
	}
	if allowed, err := a.store.CanUserAccessGame(userID, gameID); err != nil || !allowed {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>无权访问游戏</title></head><body style="background:#15161c;color:#e8e8ef;font-family:system-ui;text-align:center;padding:80px"><h2>你无权访问这个游戏</h2><p><a style="color:#8fa2ff" href="%s">返回管理器</a></p></body></html>`, html.EscapeString(a.managerURLForGame(r, pathMode)))
		return
	}
	token := randomToken(32)
	if err := a.store.CreateRuntimeSession(sha256hex(token), userID, g.ID, a.cfg.runtimeTTL()); err != nil {
		http.Error(w, "创建运行会话失败", http.StatusInternalServerError)
		return
	}
	a.gameRuntimeCookie(w, token, int(a.cfg.runtimeTTL().Seconds()), gameCookiePath(base))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, base+"/", http.StatusSeeOther)
}

func (a *App) gameCheatInjectionEnabled(g Game) bool {
	if a.gameCheatDisabled(g) {
		return false
	}
	root, err := os.OpenRoot(g.RootPath)
	if err != nil {
		return false
	}
	defer root.Close()
	webRel, err := filepath.Rel(g.RootPath, g.WebRoot)
	if err != nil {
		return false
	}
	if !a.gameHasCheat(root, webRel) {
		return false
	}
	idxRel := filepath.ToSlash(filepath.Join(webRel, "index.html"))
	f, err := root.Open(filepath.FromSlash(idxRel))
	if err != nil {
		return false
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, 8<<20))
	f.Close()
	if readErr != nil {
		return false
	}
	return !cheatAlreadyReferenced(raw, root, webRel)
}

// serveInjectedIndex injects runtime scripts into index.html; the runtime
// itself loads the cheat UI entry when the boot payload enables it.
func (a *App) serveInjectedIndex(w http.ResponseWriter, r *http.Request, g Game, u User, base string) {
	root, err := os.OpenRoot(g.RootPath)
	if err != nil {
		http.Error(w, "游戏目录不可用", http.StatusNotFound)
		return
	}
	defer root.Close()
	webRel, err := filepath.Rel(g.RootPath, g.WebRoot)
	if err != nil {
		http.Error(w, "游戏目录配置错误", http.StatusInternalServerError)
		return
	}
	idxRel := filepath.ToSlash(filepath.Join(webRel, "index.html"))
	f, err := root.Open(filepath.FromSlash(idxRel))
	if err != nil {
		http.Error(w, "找不到 index.html", http.StatusNotFound)
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
	if err != nil {
		http.Error(w, "读取 index.html 失败", http.StatusInternalServerError)
		return
	}

	// Boot data is fetched by a separate, ETag-validated script so the index
	// response stays small and reloads can reuse the cached save snapshot.
	// The runtime itself loads the cheat entry on window load when the boot
	// payload enables it, avoiding inline scripts in the game HTML.
	inject := bootScriptTagFor(base) + runtimeScriptTagFor(base)
	out := injectGameHTML(raw, inject)
	out = rewritePathModeHTML(out, base)
	w.Header().Set("X-RMO-Game", g.Key)
	serveBytesCached(w, r, "index.html", []byte(out), "text/html; charset=utf-8", "no-store, max-age=0", "")
}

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

func unsafePath(p string) bool {
	if p == "" {
		return false
	}
	if strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func (a *App) serveStaticGameFile(w http.ResponseWriter, r *http.Request, root *os.Root, rootRel, displayName, cacheNS, base string) {
	f, err := root.Open(filepath.FromSlash(strings.TrimPrefix(rootRel, "/")))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	ct := contentTypeFor(displayName)
	etag := fileETag(st.ModTime(), st.Size())
	// Every HTML page served from the game host (cheat standalone/map windows,
	// FOSSIL frames, ...) gets runtime.js so child windows inherit the opener's
	// nw/process/fs shims. The game's own index.html goes through
	// serveInjectedIndex instead.
	if strings.HasPrefix(strings.ToLower(ct), "text/html") && st.Size() <= 4<<20 {
		raw, readErr := io.ReadAll(io.LimitReader(f, 4<<20))
		if readErr != nil {
			http.Error(w, "读取页面失败", http.StatusInternalServerError)
			return
		}
		out := injectHeadScript(raw, runtimeScriptTagFor(base))
		if base != "" {
			out = []byte(rewritePathModeHTML(string(out), base))
		}
		serveBytesCached(w, r, path.Base(displayName), out, ct, "private, no-cache", "")
		return
	}
	if base != "" && strings.EqualFold(strings.TrimSpace(strings.Split(ct, ";")[0]), "text/css") && st.Size() <= 4<<20 {
		raw, readErr := io.ReadAll(io.LimitReader(f, 4<<20))
		if readErr == nil {
			out := []byte(rewritePathModeCSS(string(raw), base))
			serveBytesCached(w, r, path.Base(displayName), out, ct, "private, max-age=300", "")
			return
		}
		_, _ = f.Seek(0, io.SeekStart)
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", "private, max-age=300")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("ETag", etag)
	compressible := isCompressibleContentType(ct)
	if compressible {
		h.Add("Vary", "Accept-Encoding")
	}
	if compressible && st.Size() >= smallGzipThreshold && st.Size() <= 32<<20 &&
		acceptsGzip(r) && r.Header.Get("Range") == "" &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) {
		cacheKey := "static|" + cacheNS + "|" + rootRel + "|" + etag
		if gz, ok := responseGzipCache.get(cacheKey); ok {
			h.Set("Content-Encoding", "gzip")
			http.ServeContent(w, r, path.Base(displayName), st.ModTime(), bytes.NewReader(gz))
			return
		}
		raw, readErr := io.ReadAll(io.LimitReader(f, 32<<20))
		if readErr == nil && int64(len(raw)) == st.Size() {
			gz := gzipBytesCached(cacheKey, raw)
			h.Set("Content-Encoding", "gzip")
			http.ServeContent(w, r, path.Base(displayName), st.ModTime(), bytes.NewReader(gz))
			return
		}
		_, _ = f.Seek(0, io.SeekStart)
	}
	http.ServeContent(w, r, path.Base(displayName), st.ModTime(), f)
}

// serveEmbeddedCheatFile serves a file from the cheat UI bundled into the
// binary. HTML entry points (standalone.html, map.html) receive runtime.js so
// popout windows inherit the nw/process/fs shims, matching the disk override.
func (a *App) serveEmbeddedCheatFile(w http.ResponseWriter, r *http.Request, name, base string) {
	if unsafePath(name) || name == "" {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+name), "/")
	if clean == "" || clean == "." {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(a.cheatFS, clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := contentTypeFor(clean)
	if strings.HasPrefix(strings.ToLower(ct), "text/html") {
		out := injectHeadScript(data, runtimeScriptTagFor(base))
		if base != "" {
			out = []byte(rewritePathModeHTML(string(out), base))
		}
		serveBytesCached(w, r, path.Base(clean), out, ct, "private, no-cache", "")
		return
	}
	if base != "" && strings.EqualFold(strings.TrimSpace(strings.Split(ct, ";")[0]), "text/css") {
		data = []byte(rewritePathModeCSS(string(data), base))
	}
	serveBytesCached(w, r, path.Base(clean), data, ct, "private, max-age=3600", "")
}

func (a *App) serveGameAsset(w http.ResponseWriter, r *http.Request, g Game, u User, base string, pathMode bool) {
	rawPath := r.URL.Path
	if unsafePath(rawPath) {
		http.NotFound(w, r)
		return
	}
	relURL := strings.TrimPrefix(path.Clean("/"+rawPath), "/")
	if relURL == "" || relURL == "." || relURL == "index.html" {
		a.serveInjectedIndex(w, r, g, u, base)
		return
	}
	first := strings.ToLower(strings.Split(relURL, "/")[0])
	if first == "save" || first == "_rmo" || strings.HasPrefix(first, ".") {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(g.RootPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	webRel, err := filepath.Rel(g.RootPath, g.WebRoot)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// /cheat/* precedence: explicit -cheat-dir override > cheat folder inside the
	// game > bundled embedded cheat UI. The game's own files are never modified.
	if strings.HasPrefix(relURL, "cheat/") {
		if a.cheatDirValid() {
			cheatRoot, err := os.OpenRoot(a.cfg.CheatDir)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			defer cheatRoot.Close()
			a.serveStaticGameFile(w, r, cheatRoot, strings.TrimPrefix(relURL, "cheat/"), relURL, "cheatdir|"+a.cfg.CheatDir, base)
			return
		}
		if !a.localCheatExists(root, webRel) && a.embeddedCheatEnabled() && !a.gameCheatDisabled(g) {
			a.serveEmbeddedCheatFile(w, r, strings.TrimPrefix(relURL, "cheat/"), base)
			return
		}
	}
	full := filepath.ToSlash(filepath.Join(webRel, filepath.FromSlash(relURL)))
	a.serveStaticGameFile(w, r, root, full, relURL, "game|"+g.Key+"|"+g.RootPath, base)
}

// ---------- runtime API (on game host) ----------

func (a *App) runtimeUser(w http.ResponseWriter, r *http.Request, g Game, touch bool) (User, bool) {
	tok, err := r.Cookie(runtimeCookie)
	if err != nil || tok.Value == "" {
		writeError(w, 401, "运行会话已失效，请从管理器重新启动游戏")
		return User{}, false
	}
	u, err := a.store.GetRuntimeSession(sha256hex(tok.Value), g.ID, a.cfg.runtimeTTL(), touch)
	if err != nil {
		writeError(w, 401, "运行会话已失效，请从管理器重新启动游戏")
		return User{}, false
	}
	return u, true
}

func (a *App) handleRuntimeAPI(w http.ResponseWriter, r *http.Request, g Game) {
	rest := strings.TrimPrefix(r.URL.Path, "/_rmo/api/")
	if rest == "events" && r.Method == http.MethodPost {
		if !sameOrigin(r) {
			writeError(w, 403, "跨站请求被拒绝")
			return
		}
		u, ok := a.runtimeUser(w, r, g, false)
		if !ok {
			return
		}
		type eventPayload struct {
			Level   string `json:"level"`
			Message string `json:"message"`
		}
		var req struct {
			Level   string         `json:"level"`
			Message string         `json:"message"`
			Events  []eventPayload `json:"events"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "bad json")
			return
		}
		events := req.Events
		if req.Message != "" || req.Level != "" {
			events = append(events, eventPayload{Level: req.Level, Message: req.Message})
		}
		if len(events) == 0 {
			writeError(w, 400, "bad json")
			return
		}
		if len(events) > 50 {
			events = events[:50]
		}
		added := 0
		for _, ev := range events {
			if ev.Level != "error" && ev.Level != "warn" && ev.Level != "info" {
				ev.Level = "error"
			}
			msg := strings.TrimSpace(ev.Message)
			if msg == "" {
				continue
			}
			if len(msg) > 3000 {
				msg = string([]rune(msg)[:1500])
			}
			a.store.AddEvent(g.ID, &u.ID, ev.Level, msg)
			added++
		}
		writeJSON(w, 200, map[string]any{"ok": true, "added": added})
		return
	}

	if rest == "heartbeat" && r.Method == http.MethodPost {
		if !sameOrigin(r) {
			writeError(w, 403, "跨站请求被拒绝")
			return
		}
		tok, err := r.Cookie(runtimeCookie)
		if err != nil || tok.Value == "" {
			writeError(w, 401, "运行会话已失效，请从管理器重新启动游戏")
			return
		}
		var req struct {
			HiddenSeconds int64 `json:"hidden_seconds"`
		}
		if r.Body != nil {
			_ = readJSON(r, &req)
		}
		idle := req.HiddenSeconds
		if idle < 0 {
			idle = 0
		}
		if idle > 86400 {
			idle = 86400
		}
		added, err := a.store.RecordPlayHeartbeat(sha256hex(tok.Value), g.ID, a.cfg.runtimeTTL(), 180, idle)
		if errors.Is(err, errNotFound) {
			writeError(w, 401, "运行会话已失效，请从管理器重新启动游戏")
			return
		}
		if err != nil {
			writeError(w, 500, "记录游玩时间失败")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "added": added})
		return
	}

	u, ok := a.runtimeUser(w, r, g, true)
	if !ok {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
		writeError(w, 403, "跨站请求被拒绝")
		return
	}
	if rest == "uploads" || strings.HasPrefix(rest, "uploads/") {
		a.handleRuntimeUploads(w, r, g, u, rest)
		return
	}
	if rest == "assets" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, 405, "method not allowed")
			return
		}
		dir := strings.TrimSpace(r.URL.Query().Get("dir"))
		dir = strings.TrimPrefix(strings.ReplaceAll(dir, "\\", "/"), "/")
		if strings.ContainsRune(dir, 0) {
			writeError(w, 400, "非法目录路径")
			return
		}
		for _, seg := range strings.Split(dir, "/") {
			if seg == ".." {
				writeError(w, 400, "非法目录路径")
				return
			}
		}
		clean := path.Clean("/" + dir)
		clean = strings.TrimPrefix(clean, "/")
		if clean == "." {
			clean = ""
		}
		if unsafePath("/" + clean) {
			writeError(w, 400, "非法目录路径")
			return
		}
		for _, seg := range strings.Split(clean, "/") {
			if seg == "" {
				continue
			}
			low := strings.ToLower(seg)
			if strings.HasPrefix(seg, ".") || low == "save" || low == "_rmo" {
				writeError(w, 404, "not found")
				return
			}
		}
		root, err := os.OpenRoot(g.WebRoot)
		if err != nil {
			writeError(w, 404, "游戏目录不可用")
			return
		}
		defer root.Close()
		name := filepath.FromSlash(clean)
		if name == "" {
			name = "."
		}
		f, err := root.Open(name)
		if err != nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.IsDir() {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		entries, err := f.ReadDir(-1)
		if err != nil {
			writeError(w, 500, "读取目录失败")
			return
		}
		type assetEntry struct {
			Name string `json:"name"`
			Dir  bool   `json:"dir"`
		}
		out := make([]assetEntry, 0, len(entries))
		for _, e := range entries {
			n := e.Name()
			low := strings.ToLower(n)
			if strings.HasPrefix(n, ".") || low == "save" || low == "_rmo" {
				continue
			}
			out = append(out, assetEntry{Name: n, Dir: e.IsDir()})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		writeJSON(w, 200, map[string]any{"entries": out})
		return
	}
	if rest == "storage" {
		switch r.Method {
		case http.MethodGet:
			entries, err := a.store.ListStorage(u.ID, g.ID)
			if err != nil {
				writeError(w, 500, "读取插件存储失败")
				return
			}
			writeJSON(w, 200, map[string]any{"entries": entries})
		case http.MethodPost:
			var req struct {
				Changes []StorageChange `json:"changes"`
			}
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			res, err := a.store.ApplyStorageChanges(u.ID, g.ID, req.Changes)
			if errors.Is(err, errStorageInvalid) {
				writeError(w, 400, "非法的插件存储键")
				return
			}
			if errors.Is(err, errStorageLimit) {
				writeError(w, 413, storageLimitError(a.store.StorageLimits()))
				return
			}
			if err != nil {
				writeError(w, 500, "保存插件存储失败")
				return
			}
			writeJSON(w, 200, res)
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if rest == "prefs" {
		a.handleRuntimePrefs(w, r, u, g)
		return
	}
	if rest == "prefs/global" {
		a.handleGlobalRuntimePrefs(w, r, u)
		return
	}
	if rest == "files" && r.Method == http.MethodGet {
		files, err := a.store.ListSaveMetas(u.ID, g.ID)
		if err != nil {
			writeError(w, 500, "读取存档失败")
			return
		}
		writeJSON(w, 200, map[string]any{"files": files})
		return
	}
	if !strings.HasPrefix(rest, "files/") {
		writeError(w, 404, "not found")
		return
	}
	name := strings.TrimPrefix(rest, "files/")
	if !validSaveName(name) {
		writeError(w, 400, "非法存档文件名")
		return
	}
	switch r.Method {
	case http.MethodGet:
		f, err := a.store.GetSaveFileByName(u.ID, g.ID, name)
		if err != nil || f.Deleted {
			writeError(w, 404, "存档不存在")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-RMO-Version", strconv.FormatInt(f.Version, 10))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		_, _ = w.Write(f.Data)
	case http.MethodPut, http.MethodPost:
		base, ok := parseBaseVersion(r)
		if !ok {
			writeError(w, 400, "缺少或无效的 X-RMO-Base-Version")
			return
		}
		var body []byte
		var readErr error
		encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("X-RMO-Encoding")))
		if encoding == "" {
			encoding = strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
		}
		if encoding == "gzip" {
			gz, err := gzip.NewReader(http.MaxBytesReader(w, r.Body, a.cfg.MaxSaveBytes+1))
			if err != nil {
				writeError(w, 400, "无效的压缩存档数据")
				return
			}
			body, readErr = io.ReadAll(io.LimitReader(gz, a.cfg.MaxSaveBytes+1))
			_ = gz.Close()
			if readErr != nil {
				writeError(w, 400, "无效的压缩存档数据")
				return
			}
		} else {
			body, readErr = io.ReadAll(http.MaxBytesReader(w, r.Body, a.cfg.MaxSaveBytes+1))
			if readErr != nil {
				writeError(w, 413, "存档文件超过大小限制")
				return
			}
		}
		if int64(len(body)) > a.cfg.MaxSaveBytes {
			writeError(w, 413, "存档文件超过大小限制")
			return
		}
		reason := r.Header.Get("X-RMO-Reason")
		if reason == "" {
			reason = "game"
		}
		meta, err := a.store.PutSaveFile(u.ID, g.ID, name, body, sha256bytes(body), base, reason, a.cfg.HistoryKeep)
		if errors.Is(err, errConflict) {
			cur, del, _ := a.store.CurrentSaveVersion(u.ID, g.ID, name)
			writeJSON(w, 409, map[string]any{"error": "conflict", "code": "SAVE_CONFLICT", "version": cur, "deleted": del})
			return
		}
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法保存该存档，请联系管理员调整配额")
			return
		}
		if err != nil {
			writeError(w, 500, "保存失败")
			return
		}
		writeJSON(w, 200, meta)
	case http.MethodDelete:
		base, ok := parseBaseVersion(r)
		if !ok {
			writeError(w, 400, "缺少或无效的 X-RMO-Base-Version")
			return
		}
		meta, err := a.store.DeleteSaveFile(u.ID, g.ID, name, base)
		if errors.Is(err, errConflict) {
			cur, del, _ := a.store.CurrentSaveVersion(u.ID, g.ID, name)
			writeJSON(w, 409, map[string]any{"error": "conflict", "code": "SAVE_CONFLICT", "version": cur, "deleted": del})
			return
		}
		if err != nil {
			writeError(w, 500, "删除失败")
			return
		}
		writeJSON(w, 200, meta)
	default:
		writeError(w, 405, "method not allowed")
	}
}

func parseBaseVersion(r *http.Request) (int64, bool) {
	s := strings.TrimSpace(r.Header.Get("X-RMO-Base-Version"))
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}
