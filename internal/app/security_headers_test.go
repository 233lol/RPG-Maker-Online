package app

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"rpgmaker-online/internal/securityheaders"
	"strings"
	"testing"
)

func TestManagerSecurityHeaders(t *testing.T) {
	env := newTestEnv(t)

	for _, path := range []string{"/", "/api/v1/status"} {
		res := env.request(http.MethodGet, "localhost", path, nil, nil, nil)
		body := readBody(t, res)
		h := res.Header
		if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s nosniff = %q", path, got)
		}
		if got := h.Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s X-Frame-Options = %q", path, got)
		}
		if got := h.Get("Referrer-Policy"); got != "same-origin" {
			t.Errorf("%s Referrer-Policy = %q", path, got)
		}
		if got := h.Get("Permissions-Policy"); !strings.Contains(got, "camera=()") || !strings.Contains(got, "microphone=()") {
			t.Errorf("%s Permissions-Policy = %q", path, got)
		}
		if got := h.Get("Content-Security-Policy"); got != securityheaders.ManagerCSP {
			t.Errorf("%s CSP = %q, want %q", path, got, securityheaders.ManagerCSP)
		}
		csp := h.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "script-src 'self';", "style-src 'self' 'unsafe-inline'", "img-src 'self' data: blob:", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'self'", "form-action 'self'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s CSP missing %q: %s", path, want, csp)
			}
		}
		if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
			t.Errorf("%s CSP allows inline scripts: %s", path, csp)
		}
		if strings.Contains(csp, "unsafe-eval") {
			t.Errorf("%s CSP allows eval: %s", path, csp)
		}
		if got := h.Get("Strict-Transport-Security"); got != "" {
			t.Errorf("%s sent HSTS over plain HTTP: %q", path, got)
		}
		if path == "/" {
			if !strings.Contains(body, `src="/theme-init.js"`) {
				t.Error("manager shell should load the external theme bootstrap")
			}
			if strings.Contains(body, "localStorage.getItem(\"rmo_theme\")") {
				t.Error("manager shell still contains an inline theme script")
			}
		}
		if path == "/api/v1/status" {
			if got := h.Get("Cache-Control"); got != "no-store" {
				t.Errorf("status Cache-Control = %q", got)
			}
		}
	}
}

func TestSecurityHeadersHSTSOnlyForHTTPSOrTrustedProxy(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	// Plain HTTP with an untrusted peer: forwarded proto must be ignored.
	res := env.request(http.MethodGet, "localhost", "/api/v1/status", nil, nil, map[string]string{"X-Forwarded-Proto": "https"})
	res.Body.Close()
	if got := res.Header.Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("untrusted X-Forwarded-Proto produced HSTS %q", got)
	}

	// Mark the httptest peer address as a trusted proxy and retry over HTTP.
	env.app.cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	res = env.request(http.MethodGet, "localhost", "/api/v1/status", nil, nil, map[string]string{"X-Forwarded-Proto": "https"})
	res.Body.Close()
	if got := res.Header.Get("Strict-Transport-Security"); got != securityheaders.HSTSHeaderValue {
		t.Fatalf("trusted proxy HSTS = %q, want %q", got, securityheaders.HSTSHeaderValue)
	}

	// A direct TLS connection also gets HSTS without any proxy header.
	req := httptest.NewRequest(http.MethodGet, "https://localhost/api/v1/status", nil)
	req.Host = "localhost"
	rec := httptest.NewRecorder()
	env.app.ServeHTTP(rec, req)
	if got := rec.Result().Header.Get("Strict-Transport-Security"); got != securityheaders.HSTSHeaderValue {
		t.Fatalf("TLS HSTS = %q, want %q", got, securityheaders.HSTSHeaderValue)
	}
}

func TestGameSecurityHeaders(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	host := env.game.Key + ".localhost"

	res := env.request(http.MethodGet, host, "/", nil, nil, nil)
	res.Body.Close()
	h := res.Header
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("game nosniff = %q", got)
	}
	if got := h.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("game Referrer-Policy = %q", got)
	}
	if got := h.Get("Content-Security-Policy"); got != "" {
		t.Errorf("game host unexpectedly got CSP %q", got)
	}
	if got := h.Get("Strict-Transport-Security"); got != "" {
		t.Errorf("game host sent HSTS over plain HTTP: %q", got)
	}

	env.app.cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	res = env.request(http.MethodGet, host, "/", nil, nil, map[string]string{"X-Forwarded-Proto": "https"})
	res.Body.Close()
	if got := res.Header.Get("Strict-Transport-Security"); got != securityheaders.HSTSHeaderValue {
		t.Errorf("game HSTS = %q, want %q", got, securityheaders.HSTSHeaderValue)
	}
}
