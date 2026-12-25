package app

import (
	"context"
	"html"
	"io"
	"mime"
	"os"
	"path/filepath"
	"regexp"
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

func gameFileContains(ctx context.Context, gfs gameFS, rel, needle string) bool {
	b, err := gfs.ReadFile(ctx, rel, 4<<20)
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

func (a *App) localCheatExists(ctx context.Context, gfs gameFS, webRel string) bool {
	return gameFileExists(ctx, gfs, joinGameRel(webRel, "cheat", "init", "import.js"))
}

func (a *App) embeddedCheatEnabled() bool {
	return a.cheatEmbedded && a.cheatFS != nil && !a.cfg.DisableCheat
}

func (a *App) gameHasCheat(ctx context.Context, gfs gameFS, webRel string) bool {
	if a.cheatDirValid() {
		return true
	}
	if a.localCheatExists(ctx, gfs, webRel) {
		return true
	}
	return a.embeddedCheatEnabled()
}

func cheatAlreadyReferenced(raw []byte, gfs gameFS, webRel string) bool {
	const needle = "cheat/init/import.js"
	if strings.Contains(string(raw), needle) {
		return true
	}
	ctx := context.Background()
	for _, rel := range []string{"js/main.js", "FOSSILindex.html"} {
		if gameFileContains(ctx, gfs, joinGameRel(webRel, rel), needle) {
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

func pathModeReservedPath(p, base string) bool {
	for _, r := range []string{"/api", "/launch", "/_rmo"} {
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	root := strings.TrimRight(base, "/")
	if i := strings.LastIndexByte(root, '/'); i > 0 {
		prefix := root[:i]
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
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
	if pathModeReservedPath(pathPart, base) {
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
