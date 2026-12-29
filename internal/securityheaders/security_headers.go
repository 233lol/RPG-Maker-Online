// Package securityheaders centralizes the HTTP security header policy for
// manager pages, APIs and game origins.
package securityheaders

import "net/http"

const (
	HSTSHeaderValue = "max-age=31536000"

	// The manager shell loads only same-origin scripts and styles; the theme
	// bootstrap lives in /theme-init.js so script-src can stay strict.
	// Element Plus/Vue set inline style attributes, hence style-src unsafe-inline.
	ManagerCSP = "default-src 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; form-action 'self'; " +
		"script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https://*.dlsite.jp https://*.dlsite.com; font-src 'self' data:; " +
		"connect-src 'self'; media-src 'self' blob:; worker-src 'self'; manifest-src 'self'"

	ManagerPermissionsPolicy = "camera=(), microphone=(), geolocation=(), payment=(), usb=()"
)

func ApplyManagerSecurityHeaders(h http.Header, secure bool) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", ManagerCSP)
	h.Set("Permissions-Policy", ManagerPermissionsPolicy)
	ApplyHSTS(h, secure)
}

func ApplyGameSecurityHeaders(h http.Header, secure bool) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	ApplyHSTS(h, secure)
}

func ApplyHSTS(h http.Header, secure bool) {
	if secure {
		h.Set("Strict-Transport-Security", HSTSHeaderValue)
	}
}
