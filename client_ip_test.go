package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"rpgmaker-online/internal/clientip"
)

func mustTrusted(t *testing.T, raw string) []netip.Prefix {
	t.Helper()
	prefixes, invalid := clientip.ParseTrustedProxies(raw)
	if len(invalid) > 0 {
		t.Fatalf("unexpected invalid entries %v for %q", invalid, raw)
	}
	return prefixes
}

func TestTrustedProxySeparatesLoginThrottlingByForwardedClient(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.LoginMaxFails = 2
	env.app.cfg.LoginLockMinutes = 5
	env.app.cfg.TrustedProxies = mustTrusted(t, "10.0.0.0/8")
	createUserViaAdmin(t, env, "proxyuser", "pass12345", "user")
	createUserViaAdmin(t, env, "spoofuser", "pass12345", "user")

	login := func(remote, xff, username, password string) int {
		body, _ := json.Marshal(map[string]string{"username": username, "password": password})
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/login", bytes.NewReader(body))
		req.Host = "localhost"
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost")
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		env.app.ServeHTTP(rec, req)
		return rec.Code
	}

	// Client A behind the trusted proxy is locked after two failures.
	for i := 0; i < 2; i++ {
		if code := login("10.0.0.2:4444", "203.0.113.9", "admin", "wrong"); code != 401 {
			t.Fatalf("client A failure %d status=%d, want 401", i, code)
		}
	}
	if code := login("10.0.0.2:4444", "203.0.113.9", "admin", "password123"); code != 429 {
		t.Fatalf("client A locked status=%d, want 429", code)
	}
	// A different forwarded client through the same proxy is unaffected.
	if code := login("10.0.0.2:4444", "203.0.113.10", "proxyuser", "pass12345"); code != 200 {
		t.Fatalf("client B status=%d, want 200", code)
	}
	// An untrusted direct peer cannot rotate X-Forwarded-For to bypass the lock.
	for i := 0; i < 2; i++ {
		xff := "203.0.113." + string(rune('1'+i))
		if code := login("198.51.100.50:5555", xff, "spoofuser", "wrong"); code != 401 {
			t.Fatalf("untrusted peer failure %d status=%d, want 401", i, code)
		}
	}
	if code := login("198.51.100.50:5555", "203.0.113.99", "spoofuser", "pass12345"); code != 429 {
		t.Fatalf("untrusted peer spoof attempt status=%d, want 429", code)
	}
}
