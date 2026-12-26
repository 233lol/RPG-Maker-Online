package app

import (
	"net/http"
	"strings"

	"rpgmaker-online/internal/clientip"
)

// Security headers are applied centrally here so manager pages, API responses
// and game origins do not drift apart. Game origins intentionally do not get a
// strict CSP or Permissions-Policy because RPG Maker MV/MZ engines rely on
// inline scripts, eval and browser media/gamepad capabilities.
const (
	hstsHeaderValue = "max-age=31536000"

	// The manager shell loads only same-origin scripts and styles; the theme
	// bootstrap lives in /theme-init.js so script-src can stay strict.
	// Element Plus/Vue set inline style attributes, hence style-src unsafe-inline.
	managerCSP = "default-src 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; form-action 'self'; " +
		"script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https://*.dlsite.jp https://*.dlsite.com; font-src 'self' data:; " +
		"connect-src 'self'; media-src 'self' blob:; worker-src 'self'; manifest-src 'self'"

	managerPermissionsPolicy = "camera=(), microphone=(), geolocation=(), payment=(), usb=()"
)

func applyManagerSecurityHeaders(h http.Header, secure bool) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", managerCSP)
	h.Set("Permissions-Policy", managerPermissionsPolicy)
	applyHSTS(h, secure)
}

func applyGameSecurityHeaders(h http.Header, secure bool) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	applyHSTS(h, secure)
}

func applyHSTS(h http.Header, secure bool) {
	if secure {
		h.Set("Strict-Transport-Security", hstsHeaderValue)
	}
}

// requestSecure reports whether the client reached us over HTTPS. Forwarded
// proto headers are honored only when the direct peer is a trusted proxy.
func (a *App) requestSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if len(a.cfg.TrustedProxies) == 0 {
		return false
	}
	remote, ok := clientip.ParseAddrToken(r.RemoteAddr)
	if !ok || !clientip.IsTrustedProxy(remote, a.cfg.TrustedProxies) {
		return false
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.LastIndex(proto, ","); i >= 0 {
		proto = proto[i+1:]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}
