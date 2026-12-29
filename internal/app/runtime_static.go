package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"rpgmaker-online/internal/httpcache"
	"strconv"
	"strings"
	"time"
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

func isStorageUnavailable(err error) bool {
	return errors.Is(err, errStorageUnavailable) || errors.Is(err, errObjectStorageNotConfigured) ||
		errors.Is(err, errStorageBackendNotFound) || errors.Is(err, errStorageBackendDisabled)
}

func writeStorageError(w http.ResponseWriter, r *http.Request, rel string, err error) {
	if storageErrorIsNotFound(err) {
		http.NotFound(w, r)
		return
	}
	if isStorageUnavailable(err) {
		log.Printf("game storage error reading %q: %v", rel, err)
		http.Error(w, "无法访问该存储源", http.StatusServiceUnavailable)
		return
	}
	log.Printf("game file read error %q: %v", rel, err)
	http.Error(w, "读取游戏文件失败", http.StatusInternalServerError)
}

// parseSingleRange parses a single byte range. ok=false with unsat=false means
// no range or a malformed/multi-range header that should be ignored (200).
func parseSingleRange(header string, size int64) (start, end int64, ok, unsat bool) {
	header = strings.TrimSpace(header)
	if header == "" || !strings.HasPrefix(strings.ToLower(header), "bytes=") {
		return 0, 0, false, false
	}
	spec := strings.TrimSpace(header[len("bytes="):])
	if spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false, false
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false, false
	}
	left, right := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if left == "" {
		if right == "" {
			return 0, 0, false, false
		}
		n, err := strconv.ParseInt(right, 10, 64)
		if err != nil {
			return 0, 0, false, false
		}
		if n <= 0 || size <= 0 {
			return 0, 0, false, true
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, true, false
	}
	s, err := strconv.ParseInt(left, 10, 64)
	if err != nil || s < 0 {
		return 0, 0, false, false
	}
	if right == "" {
		if s >= size {
			return 0, 0, false, true
		}
		return s, size - 1, true, false
	}
	e, err := strconv.ParseInt(right, 10, 64)
	if err != nil || e < 0 {
		return 0, 0, false, false
	}
	if s > e || s >= size {
		return 0, 0, false, true
	}
	if e >= size {
		e = size - 1
	}
	return s, e, true, false
}

// idleWriteDeadlineWriter refreshes the connection write deadline before each
// write so slow/stalled clients cannot hold streaming downloads open forever.
type idleWriteDeadlineWriter struct {
	http.ResponseWriter
	rc      *http.ResponseController
	timeout time.Duration
}

func (w *idleWriteDeadlineWriter) Write(p []byte) (int, error) {
	_ = w.rc.SetWriteDeadline(time.Now().Add(w.timeout))
	return w.ResponseWriter.Write(p)
}

func (a *App) streamingGameWriter(w http.ResponseWriter) http.ResponseWriter {
	idle := a.cfg.GameStreamIdleTimeout()
	if idle <= 0 {
		return w
	}
	return &idleWriteDeadlineWriter{ResponseWriter: w, rc: http.NewResponseController(w), timeout: idle}
}

type gameFSServingReader interface {
	ReadFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error)
}

func assetVersionMatches(query, version string) bool {
	if version == "" {
		return false
	}
	return query == version || strings.HasPrefix(query, version+".")
}

func (a *App) serveStaticGameFile(w http.ResponseWriter, r *http.Request, gfs gameFS, rootRel, displayName, cacheNS, base, assetVersion string) {
	ctx := r.Context()
	ct := contentTypeFor(displayName)
	specialHTML := strings.HasPrefix(strings.ToLower(ct), "text/html")
	specialCSS := (base != "" || assetVersion != "") && strings.EqualFold(strings.TrimSpace(strings.Split(ct, ";")[0]), "text/css")
	immutable := assetVersionMatches(r.URL.Query().Get("rmo_v"), assetVersion)
	// Cached backends (S3) advertise how large an object they can keep in
	// memory; local files keep the smaller streaming threshold.
	cacheLimit := int64(1 << 20)
	if cf, ok := gfs.(interface{ CachedFileLimit() int64 }); ok {
		if l := cf.CachedFileLimit(); l > 0 {
			cacheLimit = l
		}
	}
	cacheControl := "private, max-age=300"
	if immutable {
		cacheControl = "private, max-age=31536000, immutable"
	}
	if specialHTML {
		cacheControl = "private, no-cache"
	}
	// Non-compressible assets (images, audio, video) do not benefit from the
	// in-memory/gzip response cache. For local-like storage, serve a seekable
	// descriptor directly so net/http can stream/sendfile without allocating a
	// full-file copy on every map load.
	if opener, ok := gfs.(gameServingFS); ok && !httpcache.IsCompressibleContentType(ct) {
		f, info, err := opener.OpenServing(ctx, rootRel)
		if err != nil {
			writeStorageError(w, r, rootRel, err)
			return
		}
		defer f.Close()
		etag := info.ETag
		if etag == "" {
			etag = httpcache.FileETag(info.ModTime, info.Size)
		}
		h := w.Header()
		h.Set("Content-Type", ct)
		h.Set("Cache-Control", cacheControl)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("ETag", etag)
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		http.ServeContent(w, r, path.Base(displayName), info.ModTime, f)
		return
	}
	// Answer conditional requests from metadata before reading (and potentially
	// re-transforming) the file body.
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("If-None-Match") != "" {
		if st, err := gfs.Stat(ctx, rootRel); err == nil {
			stETag := st.ETag
			if stETag == "" {
				stETag = httpcache.FileETag(st.ModTime, st.Size)
			}
			if etagMatches(r.Header.Get("If-None-Match"), stETag) {
				h := w.Header()
				h.Set("Content-Type", ct)
				h.Set("Cache-Control", cacheControl)
				h.Set("ETag", stETag)
				if httpcache.IsCompressibleContentType(ct) {
					h.Add("Vary", "Accept-Encoding")
				}
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	var info gameFileInfo
	var prefetched []byte
	havePrefetched := false
	if sr, ok := gfs.(gameFSServingReader); ok {
		limit := int64(0)
		if r.Method == http.MethodGet {
			if specialHTML || specialCSS {
				limit = 4 << 20
			} else {
				limit = cacheLimit
			}
		}
		var err error
		prefetched, info, err = sr.ReadFileForServing(ctx, rootRel, limit)
		if err != nil {
			writeStorageError(w, r, rootRel, err)
			return
		}
		havePrefetched = limit > 0 && info.Size <= limit
	} else {
		var err error
		info, err = gfs.Stat(ctx, rootRel)
		if err != nil {
			writeStorageError(w, r, rootRel, err)
			return
		}
	}
	etag := info.ETag
	if etag == "" {
		etag = httpcache.FileETag(info.ModTime, info.Size)
	}
	// Every HTML page served from the game host (cheat standalone/map windows,
	// FOSSIL frames, ...) gets runtime.js so child windows inherit the opener's
	// nw/process/fs shims. The game's own index.html goes through
	// serveInjectedIndex instead.
	if specialHTML && info.Size <= 4<<20 {
		transformKey := "html|" + cacheNS + "|" + rootRel + "|" + etag + "|b:" + base + "|v:" + assetVersion
		if out, ok := a.staticTextCache.Get(transformKey); ok {
			a.applySmallResponseTimeout(w)
			httpcache.ServeBytesCachedWithKey(w, r, path.Base(displayName), out, ct, cacheControl, etag, "gz|"+transformKey)
			return
		}
		raw := prefetched
		var readErr error
		if !havePrefetched {
			raw, readErr = gfs.ReadFile(ctx, rootRel, 4<<20)
		}
		if readErr != nil {
			writeStorageError(w, r, rootRel, readErr)
			return
		}
		out := injectHeadScript(raw, runtimeScriptTagFor(base))
		if base != "" || assetVersion != "" {
			out = []byte(rewriteGameHTML(string(out), base, assetVersion))
		}
		a.staticTextCache.Put(transformKey, out, int64(len(out)))
		a.applySmallResponseTimeout(w)
		httpcache.ServeBytesCachedWithKey(w, r, path.Base(displayName), out, ct, cacheControl, etag, "gz|"+transformKey)
		return
	}
	if specialCSS && info.Size <= 4<<20 {
		transformKey := "css|" + cacheNS + "|" + rootRel + "|" + etag + "|b:" + base + "|v:" + assetVersion
		if out, ok := a.staticTextCache.Get(transformKey); ok {
			a.applySmallResponseTimeout(w)
			httpcache.ServeBytesCachedWithKey(w, r, path.Base(displayName), out, ct, cacheControl, etag, "gz|"+transformKey)
			return
		}
		raw := prefetched
		var readErr error
		if !havePrefetched {
			raw, readErr = gfs.ReadFile(ctx, rootRel, 4<<20)
		}
		if readErr == nil {
			out := []byte(rewriteGameCSS(string(raw), base, assetVersion))
			a.staticTextCache.Put(transformKey, out, int64(len(out)))
			a.applySmallResponseTimeout(w)
			httpcache.ServeBytesCachedWithKey(w, r, path.Base(displayName), out, ct, cacheControl, etag, "gz|"+transformKey)
			return
		}
		if isStorageUnavailable(readErr) {
			writeStorageError(w, r, rootRel, readErr)
			return
		}
	}
	rangeHeader := r.Header.Get("Range")
	// Files within the cache limit are read through the storage layer
	// (including Range requests) so repeat requests are served locally instead
	// of re-fetching from object storage.
	if info.Size <= cacheLimit && r.Method == http.MethodGet {
		data := prefetched
		var readErr error
		if !havePrefetched {
			data, readErr = gfs.ReadFile(ctx, rootRel, cacheLimit)
		}
		if readErr == nil && int64(len(data)) == info.Size {
			a.applySmallResponseTimeout(w)
			gzipKey := "static|" + cacheNS + "|" + rootRel + "|" + etag
			httpcache.ServeBytesCachedWithKey(w, r, path.Base(displayName), data, ct, cacheControl, etag, gzipKey)
			return
		}
		if readErr != nil {
			if storageErrorIsNotFound(readErr) {
				http.NotFound(w, r)
				return
			}
			if isStorageUnavailable(readErr) {
				log.Printf("game storage error reading %q: %v", rootRel, readErr)
				http.Error(w, "无法访问该存储源", http.StatusServiceUnavailable)
				return
			}
		}
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", cacheControl)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("ETag", etag)
	h.Set("Accept-Ranges", "bytes")
	compressible := httpcache.IsCompressibleContentType(ct)
	if compressible {
		h.Add("Vary", "Accept-Encoding")
	}
	// Answer conditional requests before reading or (re)compressing the file.
	// This also avoids needless storage reads for cached game assets that the
	// browser already has.
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if compressible && info.Size >= httpcache.SmallGzipThreshold && info.Size <= 32<<20 &&
		httpcache.AcceptsGzip(r) && rangeHeader == "" && r.Method == http.MethodGet {
		// The key includes the storage identity, path and stat ETag so two
		// different files never share a cached stream.
		cacheKey := "static|" + cacheNS + "|" + rootRel + "|" + etag
		if gz, ok := httpcache.CachedGzip(cacheKey); ok {
			h.Set("Content-Encoding", "gzip")
			http.ServeContent(w, r, path.Base(displayName), info.ModTime, bytes.NewReader(gz))
			return
		}
		raw, readErr := gfs.ReadFile(ctx, rootRel, 32<<20)
		if readErr == nil && int64(len(raw)) == info.Size {
			gz := httpcache.GzipBytesCached(cacheKey, raw)
			h.Set("Content-Encoding", "gzip")
			http.ServeContent(w, r, path.Base(displayName), info.ModTime, bytes.NewReader(gz))
			return
		}
		if isStorageUnavailable(readErr) {
			h.Del("ETag")
			h.Del("Content-Type")
			h.Del("Cache-Control")
			h.Del("Accept-Ranges")
			h.Del("Vary")
			writeStorageError(w, r, rootRel, readErr)
			return
		}
	}
	start, end, hasRange, unsat := parseSingleRange(rangeHeader, info.Size)
	if unsat {
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(info.Size, 10))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if hasRange {
		length := end - start + 1
		h.Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.FormatInt(info.Size, 10))
		h.Set("Content-Length", strconv.FormatInt(length, 10))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusPartialContent)
			return
		}
		body, _, openErr := gfs.Open(ctx, rootRel, start, length)
		if openErr != nil {
			h.Del("Content-Range")
			h.Del("Content-Length")
			writeStorageError(w, r, rootRel, openErr)
			return
		}
		defer body.Close()
		out := a.streamingGameWriter(w)
		out.WriteHeader(http.StatusPartialContent)
		if _, copyErr := io.Copy(out, body); copyErr != nil {
			log.Printf("stream game file %q failed: %v", rootRel, copyErr)
		}
		return
	}
	h.Set("Content-Length", strconv.FormatInt(info.Size, 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	body, _, openErr := gfs.Open(ctx, rootRel, -1, -1)
	if openErr != nil {
		h.Del("Content-Length")
		writeStorageError(w, r, rootRel, openErr)
		return
	}
	defer body.Close()
	out := a.streamingGameWriter(w)
	out.WriteHeader(http.StatusOK)
	if _, copyErr := io.Copy(out, body); copyErr != nil {
		log.Printf("stream game file %q failed: %v", rootRel, copyErr)
	}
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
		a.applySmallResponseTimeout(w)
		httpcache.ServeBytesCachedWithKey(w, r, path.Base(clean), out, ct, "private, no-cache", "", "cheat|"+clean+"|"+base)
		return
	}
	if base != "" && strings.EqualFold(strings.TrimSpace(strings.Split(ct, ";")[0]), "text/css") {
		data = []byte(rewritePathModeCSS(string(data), base))
	}
	a.applySmallResponseTimeout(w)
	httpcache.ServeBytesCachedWithKey(w, r, path.Base(clean), data, ct, "private, max-age=3600", "", "cheat|"+clean+"|"+base)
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
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		if isStorageUnavailable(err) {
			log.Printf("game storage unavailable for %s: %v", g.Key, err)
			http.Error(w, "无法访问该存储源", http.StatusServiceUnavailable)
			return
		}
		http.NotFound(w, r)
		return
	}
	webRel := gameWebPrefix(g)
	ctx := r.Context()
	// /cheat/* precedence: explicit -cheat-dir override > cheat folder inside the
	// game > bundled embedded cheat UI. The game's own files are never modified.
	assetVersion := strconv.FormatInt(g.UpdatedAt, 10)
	if assetVersion == "0" {
		assetVersion = ""
	}
	if strings.HasPrefix(relURL, "cheat/") {
		if a.cheatDirValid() {
			cheatFS := newLocalGameFS(a.cfg.CheatDir, "")
			a.serveStaticGameFile(w, r, cheatFS, strings.TrimPrefix(relURL, "cheat/"), relURL, "cheatdir|"+a.cfg.CheatDir, base, assetVersion)
			return
		}
		if !a.localCheatExists(ctx, gfs, webRel) && a.embeddedCheatEnabled() && !a.gameCheatDisabled(g) {
			a.serveEmbeddedCheatFile(w, r, strings.TrimPrefix(relURL, "cheat/"), base)
			return
		}
	}
	full := joinGameRel(webRel, relURL)
	a.serveStaticGameFile(w, r, gfs, full, relURL, "game|"+gfs.Identity(), base, assetVersion)
}

func (a *App) runtimeUser(w http.ResponseWriter, r *http.Request, g Game, touch bool) (User, bool) {
	tok, err := r.Cookie(runtimeCookie)
	if err != nil || tok.Value == "" {
		writeError(w, 401, "运行会话已失效，请从管理器重新启动游戏")
		return User{}, false
	}
	u, err := a.store.GetRuntimeSession(sha256hex(tok.Value), g.ID, a.cfg.RuntimeTTL(), touch)
	if err != nil {
		writeError(w, 401, "运行会话已失效，请从管理器重新启动游戏")
		return User{}, false
	}
	if !gameAvailableNow(g, now()) {
		_ = a.store.DeleteRuntimeSession(sha256hex(tok.Value), g.ID)
		a.runtimeAvailabilityBlockedAPI(w, g)
		return User{}, false
	}
	return u, true
}
