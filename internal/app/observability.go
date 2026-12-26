package app

import (
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const slowRequestLogThreshold = 2 * time.Second

// requestSurface classifies a request before routing so metrics and access
// logs use a bounded label.
func (a *App) requestSurface(r *http.Request) string {
	if a.cfg.hostRoutingEnabled() {
		if _, ok := a.gameKeyFromHost(r.Host); ok {
			return "game"
		}
	}
	if a.cfg.pathRoutingEnabled() {
		if _, _, _, ok := a.gameRouteFromPath(r.URL.Path); ok {
			return "game"
		}
	}
	return "manager"
}

func isStaticAssetRequest(surface, path string) bool {
	if surface == "game" {
		if path == "/" || path == "/index.html" || strings.HasPrefix(path, "/_rmo/") {
			return false
		}
		return true
	}
	return strings.HasPrefix(path, "/assets/") ||
		strings.HasPrefix(path, "/icons/") ||
		path == "/theme-init.js" ||
		path == "/sw.js" ||
		path == "/manifest.webmanifest" ||
		path == "/favicon.ico"
}

// logRequest writes one structured access-log record. Query strings are
// deliberately omitted because launch tickets and tokens may appear there.
func (a *App) logRequest(r *http.Request, surface, requestID string, status int, bytes int64, dur time.Duration) {
	lg := slog.Default()
	level := slog.LevelInfo
	msg := "http request"
	logIt := status >= 400 || dur >= slowRequestLogThreshold || !isStaticAssetRequest(surface, r.URL.Path)
	if status >= 500 {
		level = slog.LevelError
	} else if status >= 400 {
		level = slog.LevelWarn
	}
	if !logIt {
		if !lg.Enabled(r.Context(), slog.LevelDebug) {
			return
		}
		level = slog.LevelDebug
	}
	lg.LogAttrs(r.Context(), level, msg,
		slog.String("request_id", requestID),
		slog.String("surface", surface),
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Int("status", status),
		slog.Int64("bytes", bytes),
		slog.Float64("duration_ms", float64(dur.Microseconds())/1000),
		slog.String("client_ip", a.clientIP(r)),
	)
}
