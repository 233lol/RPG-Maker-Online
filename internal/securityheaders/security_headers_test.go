package securityheaders

import (
	"net/http"
	"strings"
	"testing"
)

func TestApplyManagerHeaders(t *testing.T) {
	h := http.Header{}
	ApplyManagerSecurityHeaders(h, true)
	if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("basic headers = %v", h)
	}
	if h.Get("Content-Security-Policy") != ManagerCSP || h.Get("Permissions-Policy") != ManagerPermissionsPolicy {
		t.Fatalf("policy headers = %v", h)
	}
	if h.Get("Strict-Transport-Security") != HSTSHeaderValue {
		t.Fatalf("HSTS = %q", h.Get("Strict-Transport-Security"))
	}
	if strings.Contains(ManagerCSP, "unsafe-eval") {
		t.Fatal("manager CSP must not allow eval")
	}
}

func TestApplyGameHeadersNoCSP(t *testing.T) {
	h := http.Header{}
	ApplyGameSecurityHeaders(h, false)
	if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("game headers = %v", h)
	}
	if h.Get("Content-Security-Policy") != "" {
		t.Fatalf("game CSP should be absent, got %q", h.Get("Content-Security-Policy"))
	}
	if h.Get("Strict-Transport-Security") != "" {
		t.Fatalf("plain HTTP should not set HSTS, got %q", h.Get("Strict-Transport-Security"))
	}
}
