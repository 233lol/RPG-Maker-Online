package app

import (
	"fmt"
	"html"
	"log"
	"net/http"
	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/httpcache"
	"rpgmaker-online/internal/securityheaders"
	"rpgmaker-online/internal/webassets"
	"strconv"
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

const bootLazyBytesThreshold = config.BootLazyBytesThreshold

// serveGameHost handles all requests for a game, either on its per-game
// subdomain (base == "", pathMode == false) or below its path prefix
// (base == "/play/<key>", pathMode == true) after the prefix was stripped.
func (a *App) serveGameHost(w http.ResponseWriter, r *http.Request, key, base string, pathMode bool) {
	g, err := a.store.GetGameByKey(key)
	if err != nil || !g.Enabled {
		http.Error(w, "游戏不存在或已停用", http.StatusNotFound)
		return
	}
	securityheaders.ApplyGameSecurityHeaders(w.Header(), a.requestSecure(r))

	p := r.URL.Path
	if p == "/_rmo/runtime.js" {
		a.applySmallResponseTimeout(w)
		b, hash := webassets.RuntimeAsset()
		httpcache.ServeBytesCachedWithKey(w, r, "runtime.js", b, "text/javascript; charset=utf-8", "no-cache", `W/"`+hash+`"`, "embedded|runtime.js|"+hash)
		return
	}
	if p == "/_rmo/worker.js" {
		a.applySmallResponseTimeout(w)
		b, hash := webassets.WorkerAsset()
		httpcache.ServeBytesCachedWithKey(w, r, "worker.js", b, "text/javascript; charset=utf-8", "no-cache", `W/"`+hash+`"`, "embedded|worker.js|"+hash)
		return
	}
	if p == "/_rmo/sw.js" {
		a.applySmallResponseTimeout(w)
		b, hash := webassets.ServiceWorkerAsset()
		w.Header().Set("Service-Worker-Allowed", "/")
		httpcache.ServeBytesCachedWithKey(w, r, "sw.js", b, "text/javascript; charset=utf-8", "no-cache", `W/"`+hash+`"`, "embedded|sw.js|"+hash)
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
	u, err := a.store.GetRuntimeSession(sha256hex(tok.Value), g.ID, a.cfg.RuntimeTTL(), false)
	if err != nil {
		a.runtimeUnauthorized(w, r, base, pathMode)
		return
	}
	if !gameAvailableNow(g, now()) {
		_ = a.store.DeleteRuntimeSession(sha256hex(tok.Value), g.ID)
		a.runtimeClosedPage(w, r, g, base, pathMode)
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

func (a *App) runtimeClosedPage(w http.ResponseWriter, r *http.Request, g Game, base string, pathMode bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	detail := html.EscapeString(gameAvailabilityText(g, now()))
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>游戏未开放</title></head><body style="background:#15161c;color:#e8e8ef;font-family:system-ui;text-align:center;padding:80px"><h2>该游戏当前不在开放时间内</h2><p>%s</p><p><a style="color:#8fa2ff" href="%s">返回管理器</a></p></body></html>`, detail, html.EscapeString(a.managerURLForGame(r, pathMode)))
}

func (a *App) runtimeAvailabilityBlockedAPI(w http.ResponseWriter, g Game) {
	cfg := parseRuntimeConfig(g.RuntimeConfig)
	text := gameAvailabilityText(g, now())
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":           "该游戏当前不在开放时间内：" + text,
		"code":            "game_closed",
		"available_from":  cfg.AvailableFrom,
		"available_until": cfg.AvailableUntil,
		"window_text":     text,
	})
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
	if !gameAvailableNow(g, now()) {
		a.runtimeClosedPage(w, r, g, base, pathMode)
		return
	}
	if allowed, err := a.store.CanUserAccessGame(userID, gameID); err != nil || !allowed {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>无权访问游戏</title></head><body style="background:#15161c;color:#e8e8ef;font-family:system-ui;text-align:center;padding:80px"><h2>你无权访问这个游戏</h2><p><a style="color:#8fa2ff" href="%s">返回管理器</a></p></body></html>`, html.EscapeString(a.managerURLForGame(r, pathMode)))
		return
	}
	token := randomToken(32)
	if err := a.store.CreateRuntimeSession(sha256hex(token), userID, g.ID, a.cfg.RuntimeTTL()); err != nil {
		http.Error(w, "创建运行会话失败", http.StatusInternalServerError)
		return
	}
	a.gameRuntimeCookie(w, token, int(a.cfg.RuntimeTTL().Seconds()), gameCookiePath(base))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, base+"/", http.StatusSeeOther)
}

// serveInjectedIndex injects runtime scripts into index.html; the runtime
// loads the cheat UI entry on demand when the boot payload enables it.
func (a *App) serveInjectedIndex(w http.ResponseWriter, r *http.Request, g Game, u User, base string) {
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		if isStorageUnavailable(err) {
			log.Printf("game storage unavailable for %s: %v", g.Key, err)
			http.Error(w, "无法访问该存储源", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "游戏目录不可用", http.StatusNotFound)
		return
	}
	webRel := gameWebPrefix(g)
	idxRel := joinGameRel(webRel, "index.html")
	w.Header().Set("X-RMO-Game", g.Key)
	info, err := gfs.Stat(r.Context(), idxRel)
	if err != nil {
		if storageErrorIsNotFound(err) {
			http.Error(w, "找不到 index.html", http.StatusNotFound)
			return
		}
		if isStorageUnavailable(err) {
			log.Printf("read index.html failed for %s: %v", g.Key, err)
			http.Error(w, "无法访问该存储源", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "读取 index.html 失败", http.StatusInternalServerError)
		return
	}
	srcETag := info.ETag
	if srcETag == "" {
		srcETag = httpcache.FileETag(info.ModTime, info.Size)
	}
	_, runtimeHash := webassets.RuntimeAsset()
	assetVersion := strconv.FormatInt(g.UpdatedAt, 10)
	if assetVersion == "0" {
		assetVersion = ""
	}
	transformKey := "index|" + gfs.Identity() + "|" + idxRel + "|" + srcETag + "|b:" + base + "|rt:" + runtimeHash + "|v:" + assetVersion
	if out, ok := a.staticTextCache.Get(transformKey); ok {
		a.applySmallResponseTimeout(w)
		httpcache.ServeBytesCachedWithKey(w, r, "index.html", out, "text/html; charset=utf-8", "no-store, max-age=0", "", "gz|"+transformKey)
		return
	}
	raw, err := gfs.ReadFile(r.Context(), idxRel, 8<<20)
	if err != nil {
		if storageErrorIsNotFound(err) {
			http.Error(w, "找不到 index.html", http.StatusNotFound)
			return
		}
		if isStorageUnavailable(err) {
			log.Printf("read index.html failed for %s: %v", g.Key, err)
			http.Error(w, "无法访问该存储源", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "读取 index.html 失败", http.StatusInternalServerError)
		return
	}

	// Boot data is fetched by a separate, ETag-validated script so the index
	// response stays small and reloads can reuse the cached save snapshot.
	// The runtime loads the cheat entry on demand (Ctrl+C or settings panel) so
	// the game page carries no inline scripts and pays no cheat UI startup cost.
	inject := bootScriptTagFor(base) + runtimeScriptTagFor(base)
	out := []byte(injectGameHTML(raw, inject))
	if base != "" || assetVersion != "" {
		out = []byte(rewriteGameHTML(string(out), base, assetVersion))
	}
	a.staticTextCache.Put(transformKey, out, int64(len(out)))
	a.applySmallResponseTimeout(w)
	httpcache.ServeBytesCachedWithKey(w, r, "index.html", out, "text/html; charset=utf-8", "no-store, max-age=0", "", "gz|"+transformKey)
}
