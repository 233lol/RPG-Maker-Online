package app

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPasswordPolicyAndHashing(t *testing.T) {
	app := &App{cfg: Config{PasswordMinLength: 8}}
	if msg := app.passwordPolicyError(""); msg == "" {
		t.Fatal("empty password accepted")
	}
	if msg := app.passwordPolicyError("short"); msg == "" || !strings.Contains(msg, "8") {
		t.Fatalf("short password message = %q", msg)
	}
	if msg := app.passwordPolicyError("12345678"); msg != "" {
		t.Fatalf("valid password rejected: %q", msg)
	}
	if msg := app.passwordPolicyError(strings.Repeat("a", maxPasswordRunes+1)); msg == "" || !strings.Contains(msg, "1024") {
		t.Fatalf("long password message = %q", msg)
	}
	app.cfg.PasswordMinLength = 0
	if msg := app.passwordPolicyError("x"); msg != "" {
		t.Fatalf("disabled minimum rejected single char: %q", msg)
	}

	hash, err := hashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !verifyPassword("correct horse battery staple", hash) {
		t.Fatal("password hash did not verify")
	}
	if verifyPassword("wrong", hash) {
		t.Fatal("wrong password verified")
	}
	parts := strings.Split(hash, "$")
	badHashes := []string{
		"",
		"plain-text",
		"$argon2id$v=19$m=65536,t=2,p=2$salt$key$extra",
		"$argon2i$v=19$m=65536,t=2,p=2$salt$key",
		"$argon2id$v=19$m=bad$" + parts[4] + "$" + parts[5],
		"$argon2id$v=19$m=65536,t=2,p=2$!!!$" + parts[5],
		"$argon2id$v=19$m=65536,t=2,p=2$" + parts[4] + "$!!!",
	}
	for _, encoded := range badHashes {
		if verifyPassword("x", encoded) {
			t.Errorf("malformed hash %q verified", encoded)
		}
	}
}

func TestOriginUsernameAndUserAgentHelpers(t *testing.T) {
	if got, err := parseOrigin("http://Example.com:8080/"); err != nil || got != "Example.com:8080" {
		t.Fatalf("parseOrigin full = %q, %v", got, err)
	}
	if got, err := parseOrigin("example.com"); err != nil || got != "example.com" {
		t.Fatalf("parseOrigin bare = %q, %v", got, err)
	}
	for _, bad := range []string{"", "/", "http://host/path", "http://host?q=1", "https:///"} {
		if _, err := parseOrigin(bad); err == nil {
			t.Errorf("parseOrigin(%q) succeeded", bad)
		}
	}
	req := httptest.NewRequest("POST", "http://localhost/", nil)
	req.Host = "localhost:8080"
	if !sameOrigin(req) {
		t.Fatal("missing Origin should be allowed")
	}
	req.Header.Set("Origin", "http://LOCALHOST:8080")
	if !sameOrigin(req) {
		t.Fatal("case-insensitive matching origin rejected")
	}
	req.Header.Set("Origin", "http://evil.example")
	if sameOrigin(req) {
		t.Fatal("cross-origin request allowed")
	}
	req.Header.Set("Origin", "not a url")
	if sameOrigin(req) {
		t.Fatal("malformed origin allowed")
	}

	for _, name := range []string{"abc", "A_b-1.2", "12345678901234567890123456789012"} {
		if !validUsername(name) {
			t.Errorf("validUsername(%q) = false", name)
		}
	}
	for _, name := range []string{"", "ab", strings.Repeat("a", 33), "has space", "bad/name", "名前", "semi;colon"} {
		if validUsername(name) {
			t.Errorf("validUsername(%q) = true", name)
		}
	}

	uaReq := httptest.NewRequest("GET", "http://localhost/", nil)
	if got := requestUserAgent(uaReq); got != "" {
		t.Fatalf("empty user agent = %q", got)
	}
	uaReq.Header.Set("User-Agent", "  "+strings.Repeat("u", 400)+"  ")
	gotUA := requestUserAgent(uaReq)
	if len(gotUA) != 300 || strings.TrimSpace(gotUA) != gotUA {
		t.Fatalf("long user agent len=%d", len(gotUA))
	}
}

func TestLoginBlockedExpiryAndRetry(t *testing.T) {
	app := &App{loginAttempts: map[string]*loginAttempt{}}
	if blocked, retry := app.loginBlocked("1.2.3.4"); blocked || retry != 0 {
		t.Fatalf("unknown IP blocked=%v retry=%d", blocked, retry)
	}
	app.loginAttempts["expired"] = &loginAttempt{lockedUntil: time.Now().Add(-time.Second)}
	if blocked, retry := app.loginBlocked("expired"); blocked || retry != 0 {
		t.Fatalf("expired lock blocked=%v retry=%d", blocked, retry)
	}
	if _, ok := app.loginAttempts["expired"]; ok {
		t.Fatal("expired login attempt entry was not removed")
	}
	app.loginAttempts["active"] = &loginAttempt{lockedUntil: time.Now().Add(1500 * time.Millisecond)}
	blocked, retry := app.loginBlocked("active")
	if !blocked || retry < 1 || retry > 2 {
		t.Fatalf("active lock blocked=%v retry=%d", blocked, retry)
	}
	app.loginAttempts["zero"] = &loginAttempt{}
	if blocked, retry := app.loginBlocked("zero"); blocked || retry != 0 {
		t.Fatalf("unlocked attempt blocked=%v retry=%d", blocked, retry)
	}
	if tok := randomToken(32); len(tok) != 43 {
		t.Fatalf("randomToken(32) length = %d", len(tok))
	}
}
