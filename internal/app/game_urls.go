package app

import (
	"net"
	"net/http"
	"strings"
)

// managerURLFromGameHost derives the public manager URL while handling a
// request on a per-game subdomain (where r.Host is the game host).
func (a *App) managerURLFromGameHost(r *http.Request) string {
	if a.cfg.PublicURL != "" {
		return strings.TrimRight(a.cfg.PublicURL, "/")
	}
	port := ""
	if _, p, err := net.SplitHostPort(r.Host); err == nil {
		port = p
	} else if la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if _, p, err := net.SplitHostPort(la.String()); err == nil {
			port = p
		}
	}
	return a.cfg.ManagerFallback(port)
}

// managerURLForGame returns the manager URL for a runtime request. Path-mode
// games share the manager's origin, while host-mode games must derive it from
// the configured base domain.
func (a *App) managerURLForGame(r *http.Request, pathMode bool) string {
	if pathMode {
		return a.managerURL(r)
	}
	return a.managerURLFromGameHost(r)
}

// gamePathBase returns the URL prefix of a game in path mode (without a
// trailing slash), e.g. "/play/gabcdefg".
func (a *App) gamePathBase(key string) string {
	return a.cfg.EffectiveGamePathPrefix() + "/" + key
}

// gameCookiePath is the cookie Path scope for a game's runtime session.
func gameCookiePath(base string) string {
	if base == "" {
		return "/"
	}
	return base + "/"
}

// gameURLFor builds the per-game origin URL for the current request.
func (a *App) gameOrigin(r *http.Request, key string) string {
	port := a.cfg.GamePort
	if port == "" {
		if _, p, err := net.SplitHostPort(r.Host); err == nil {
			port = p
		} else if la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
			if _, p, err := net.SplitHostPort(la.String()); err == nil {
				port = p
			}
		}
	}
	if a.cfg.GameScheme == "https" && port == "443" {
		port = ""
	}
	if a.cfg.GameScheme == "http" && port == "80" {
		port = ""
	}
	host := key + "." + a.cfg.GameBaseDomain
	if port != "" {
		host += ":" + port
	}
	return a.cfg.GameScheme + "://" + host
}

// managerURL derives the manager origin, preferring configured PublicURL.
func (a *App) managerURL(r *http.Request) string {
	if a.cfg.PublicURL != "" {
		return strings.TrimRight(a.cfg.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
