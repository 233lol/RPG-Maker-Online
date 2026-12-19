package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var headOpenRe = regexp.MustCompile(`(?i)<head\b[^>]*>`)
var viewportMetaRe = regexp.MustCompile(`(?i)<meta\b[^>]*\bname\s*=\s*["']viewport["'][^>]*>`)

const gameViewportMeta = `<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no, viewport-fit=cover">`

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

type runtimeBoot struct {
	Game       map[string]any      `json:"game"`
	User       map[string]any      `json:"user"`
	Virtual    map[string]any      `json:"virtual"`
	APIBase    string              `json:"apiBase"`
	Files      []bootFile          `json:"files"`
	Tombstones []SnapshotTombstone `json:"tombstones"`
	Manager    string              `json:"managerUrl"`
	MaxSave    int64               `json:"maxSaveBytes"`
	Revision   string              `json:"runtimeVersion"`
}

type bootFile struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
	Data    string `json:"data"`
}

var runtimeVersion = fmt.Sprintf("%d", time.Now().Unix())

// serveGameHost handles all requests on a per-game subdomain.
func (a *App) serveGameHost(w http.ResponseWriter, r *http.Request, key string) {
	g, err := a.store.GetGameByKey(key)
	if err != nil || !g.Enabled {
		http.Error(w, "游戏不存在或已停用", http.StatusNotFound)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	p := r.URL.Path
	if p == "/_rmo/runtime.js" {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(runtimeJS())
		return
	}
	if p == "/_rmo/enter" {
		a.handleGameEnter(w, r, g)
		return
	}
	if strings.HasPrefix(p, "/_rmo/api/") {
		a.handleRuntimeAPI(w, r, g)
		return
	}
	if strings.HasPrefix(p, "/_rmo/") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tok, err := r.Cookie(runtimeCookie)
	if err != nil || tok.Value == "" {
		a.runtimeUnauthorized(w, r)
		return
	}
	u, err := a.store.GetRuntimeSession(sha256hex(tok.Value), g.ID, a.cfg.runtimeTTL(), false)
	if err != nil {
		a.runtimeUnauthorized(w, r)
		return
	}

	if p == "/" || p == "/index.html" {
		a.serveInjectedIndex(w, r, g, u)
		return
	}
	a.serveGameAsset(w, r, g)
}

func (a *App) runtimeUnauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	manager := html.EscapeString(a.managerURLFromGameHost(r))
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>需要重新启动游戏</title>
<style>body{background:#15161c;color:#e8e8ef;font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;margin:0}main{text-align:center;max-width:420px;padding:32px}a{color:#8fa2ff}</style></head>
<body><main><h1>会话已失效</h1><p>请回到游戏管理器重新点击“开始游戏”。</p><p><a href="%s">返回管理器</a></p></main></body></html>`, manager)
}

func (a *App) handleGameEnter(w http.ResponseWriter, r *http.Request, g Game) {
	ticket := r.URL.Query().Get("ticket")
	if ticket == "" {
		a.runtimeUnauthorized(w, r)
		return
	}
	userID, gameID, err := a.store.ConsumeLaunchTicket(sha256hex(ticket), g.ID)
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>启动票据无效</title></head><body style="background:#15161c;color:#e8e8ef;font-family:system-ui;text-align:center;padding:80px"><h2>启动票据无效或已过期</h2><p><a style="color:#8fa2ff" href="%s">返回管理器重新启动</a></p></body></html>`, html.EscapeString(a.managerURLFromGameHost(r)))
		return
	}
	_ = gameID
	token := randomToken(32)
	if err := a.store.CreateRuntimeSession(sha256hex(token), userID, g.ID, a.cfg.runtimeTTL()); err != nil {
		http.Error(w, "创建运行会话失败", http.StatusInternalServerError)
		return
	}
	a.gameRuntimeCookie(w, token, int(a.cfg.runtimeTTL().Seconds()))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *App) serveInjectedIndex(w http.ResponseWriter, r *http.Request, g Game, u User) {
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

	files, err := a.store.SnapshotFiles(u.ID, g.ID)
	if err != nil {
		http.Error(w, "读取存档失败", http.StatusInternalServerError)
		return
	}
	bootFiles := make([]bootFile, 0, len(files))
	for _, f := range files {
		bootFiles = append(bootFiles, bootFile{Name: f.Name, Version: f.Version, Data: base64.StdEncoding.EncodeToString(f.Data)})
	}
	tombstones, _ := a.store.SnapshotTombstones(u.ID, g.ID)
	if tombstones == nil {
		tombstones = []SnapshotTombstone{}
	}
	virtualWeb := "/rpg"
	if g.Engine == "mv" {
		virtualWeb = "/rpg/www"
	}
	boot := runtimeBoot{
		Game:       map[string]any{"id": g.ID, "key": g.Key, "name": g.Name, "engine": g.Engine},
		User:       map[string]any{"id": u.ID, "username": u.Username},
		Virtual:    map[string]any{"root": "/rpg", "webroot": virtualWeb},
		APIBase:    "/_rmo/api",
		Files:      bootFiles,
		Tombstones: tombstones,
		Manager:    a.managerURLFromGameHost(r),
		MaxSave:    a.cfg.MaxSaveBytes,
		Revision:   runtimeVersion,
	}
	jb, err := json.Marshal(boot)
	if err != nil {
		http.Error(w, "生成启动数据失败", http.StatusInternalServerError)
		return
	}
	safeJSON := strings.ReplaceAll(string(jb), "<", `\u003c`)
	safeJSON = strings.ReplaceAll(safeJSON, "\u2028", `\u2028`)
	safeJSON = strings.ReplaceAll(safeJSON, "\u2029", `\u2029`)
	inject := `<script>window.__RMO_BOOT__=` + safeJSON + `;</script><script src="/_rmo/runtime.js"></script>`

	out := injectGameHTML(raw, inject)

	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store, max-age=0")
	h.Set("X-RMO-Game", g.Key)
	h.Set("Content-Length", strconv.Itoa(len(out)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, out)
	}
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

func (a *App) serveGameAsset(w http.ResponseWriter, r *http.Request, g Game) {
	rawPath := r.URL.Path
	if unsafePath(rawPath) {
		http.NotFound(w, r)
		return
	}
	relURL := strings.TrimPrefix(path.Clean("/"+rawPath), "/")
	if relURL == "" || relURL == "." || relURL == "index.html" {
		a.serveInjectedIndex(w, r, g, User{})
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
	full := filepath.ToSlash(filepath.Join(webRel, filepath.FromSlash(relURL)))
	f, err := root.Open(filepath.FromSlash(full))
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
	h := w.Header()
	h.Set("Content-Type", contentTypeFor(relURL))
	h.Set("Cache-Control", "private, max-age=60")
	http.ServeContent(w, r, path.Base(relURL), st.ModTime(), f)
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
		var req struct {
			Level   string `json:"level"`
			Message string `json:"message"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "bad json")
			return
		}
		if req.Level != "error" && req.Level != "warn" && req.Level != "info" {
			req.Level = "error"
		}
		a.store.AddEvent(g.ID, &u.ID, req.Level, req.Message)
		writeJSON(w, 200, map[string]any{"ok": true})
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
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, a.cfg.MaxSaveBytes+1))
		if err != nil {
			writeError(w, 413, "存档文件超过大小限制")
			return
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
			writeJSON(w, 409, map[string]any{"error": "conflict", "version": cur, "deleted": del})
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
			writeJSON(w, 409, map[string]any{"error": "conflict", "version": cur, "deleted": del})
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
