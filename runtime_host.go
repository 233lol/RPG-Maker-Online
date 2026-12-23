package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"
)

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
		a.applySmallResponseTimeout(w)
		b, hash := runtimeAsset()
		serveBytesCached(w, r, "runtime.js", b, "text/javascript; charset=utf-8", "no-cache", `W/"`+hash+`"`)
		return
	}
	if p == "/_rmo/enter" {
		a.applySmallResponseTimeout(w)
		a.handleGameEnter(w, r, g, base, pathMode)
		return
	}
	if strings.HasPrefix(p, "/_rmo/api/") {
		a.applyAPIResponseTimeouts(w, r)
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
		a.applySmallResponseTimeout(w)
		a.serveInjectedIndex(w, r, g, u, base)
		return
	}
	if p == "/_rmo/boot.js" {
		a.applySmallResponseTimeout(w)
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
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		return false
	}
	ctx := context.Background()
	webRel := gameWebPrefix(g)
	if !a.gameHasCheat(ctx, gfs, webRel) {
		return false
	}
	raw, err := gfs.ReadFile(ctx, joinGameRel(webRel, "index.html"), 8<<20)
	if err != nil {
		return false
	}
	return !cheatAlreadyReferenced(raw, gfs, webRel)
}

// serveInjectedIndex injects runtime scripts into index.html; the runtime
// itself loads the cheat UI entry when the boot payload enables it.
func (a *App) serveInjectedIndex(w http.ResponseWriter, r *http.Request, g Game, u User, base string) {
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		if isStorageUnavailable(err) {
			log.Printf("game storage unavailable for %s: %v", g.Key, err)
			http.Error(w, "对象存储暂时不可用", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "游戏目录不可用", http.StatusNotFound)
		return
	}
	webRel := gameWebPrefix(g)
	idxRel := joinGameRel(webRel, "index.html")
	raw, err := gfs.ReadFile(r.Context(), idxRel, 8<<20)
	if err != nil {
		if storageErrorIsNotFound(err) {
			http.Error(w, "找不到 index.html", http.StatusNotFound)
			return
		}
		if isStorageUnavailable(err) {
			log.Printf("read index.html failed for %s: %v", g.Key, err)
			http.Error(w, "对象存储暂时不可用", http.StatusServiceUnavailable)
			return
		}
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
