package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func mustTrusted(t *testing.T, raw string) []netip.Prefix {
	t.Helper()
	prefixes, invalid := parseTrustedProxies(raw)
	if len(invalid) > 0 {
		t.Fatalf("unexpected invalid entries %v for %q", invalid, raw)
	}
	return prefixes
}

func TestParseTrustedProxies(t *testing.T) {
	prefixes, invalid := parseTrustedProxies("127.0.0.1, 10.0.0.0/8;172.16.5.4/16 ::1 192.168.1.0/24, bogus")
	if len(invalid) != 1 || invalid[0] != "bogus" {
		t.Fatalf("invalid = %v, want [bogus]", invalid)
	}
	want := []string{"127.0.0.1/32", "10.0.0.0/8", "172.16.0.0/16", "::1/128", "192.168.1.0/24"}
	if len(prefixes) != len(want) {
		t.Fatalf("prefixes = %v, want %v", prefixes, want)
	}
	for i := range want {
		if prefixes[i].String() != want[i] {
			t.Fatalf("prefix[%d] = %s, want %s", i, prefixes[i], want[i])
		}
	}
}

func TestClientIPUsesForwardedForOnlyFromTrustedProxies(t *testing.T) {
	app := &App{cfg: Config{TrustedProxies: mustTrusted(t, "10.0.0.0/8, 192.168.0.0/16, ::1/128")}}
	cases := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"untrusted peer ignores header", "198.51.100.7:4444", []string{"203.0.113.9"}, "198.51.100.7"},
		{"trusted proxy single client", "10.0.0.2:8080", []string{"203.0.113.9"}, "203.0.113.9"},
		{"spoofed left entry is ignored", "10.0.0.2:8080", []string{"1.2.3.4, 203.0.113.9"}, "203.0.113.9"},
		{"multi hop trusted chain", "10.0.0.2:8080", []string{"198.51.100.1, 203.0.113.9, 10.0.0.5"}, "203.0.113.9"},
		{"multiple headers", "10.0.0.2:8080", []string{"198.51.100.1", "203.0.113.9, 10.1.2.3"}, "203.0.113.9"},
		{"malformed rightmost fails closed", "10.0.0.2:8080", []string{"203.0.113.9, not-an-ip"}, "10.0.0.2"},
		{"missing header uses peer", "10.0.0.2:8080", nil, "10.0.0.2"},
		{"all hops trusted uses leftmost", "10.0.0.2:8080", []string{"192.168.1.7, 10.0.0.5"}, "192.168.1.7"},
		{"ipv4 mapped ipv6 remote", "[::ffff:10.0.0.2]:8080", []string{"198.51.100.8"}, "198.51.100.8"},
		{"ipv6 client", "[::1]:9000", []string{"2001:db8::5"}, "2001:db8::5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
			req.RemoteAddr = tc.remote
			for _, value := range tc.xff {
				req.Header.Add("X-Forwarded-For", value)
			}
			if got := app.clientIP(req); got != tc.want {
				t.Fatalf("clientIP() = %q, want %q", got, tc.want)
			}
		})
	}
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
