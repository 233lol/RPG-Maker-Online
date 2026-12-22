package main

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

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
