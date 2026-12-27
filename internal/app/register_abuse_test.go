package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func newRegisterTestApp(t *testing.T, cfg Config) *App {
	t.Helper()
	base := t.TempDir()
	cfg.DataDir = filepath.Join(base, "data")
	if cfg.GameBaseDomain == "" {
		cfg.GameBaseDomain = "localhost"
	}
	if cfg.GameScheme == "" {
		cfg.GameScheme = "http"
	}
	if cfg.MaxSaveBytes == 0 {
		cfg.MaxSaveBytes = 1 << 20
	}
	if cfg.HistoryKeep == 0 {
		cfg.HistoryKeep = 3
	}
	if cfg.SessionTTLDays == 0 {
		cfg.SessionTTLDays = 1
	}
	if cfg.RuntimeTTLHours == 0 {
		cfg.RuntimeTTLHours = 1
	}
	if cfg.SnapshotLimit == 0 {
		cfg.SnapshotLimit = 5
	}
	if cfg.LoginMaxFails == 0 {
		cfg.LoginMaxFails = 10
	}
	if cfg.LoginLockMinutes == 0 {
		cfg.LoginLockMinutes = 5
	}
	if cfg.PasswordMinLength == 0 {
		cfg.PasswordMinLength = 8
	}
	st, err := OpenStore(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	app, err := NewApp(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func registerRequest(t *testing.T, app *App, body map[string]any) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/register", strings.NewReader(string(jsonBody(t, body))))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec.Result()
}

func TestRegisterInviteCodeAndRateLimit(t *testing.T) {
	app := newRegisterTestApp(t, Config{
		AllowOpenRegistr:   true,
		RegisterInviteCode: "join-us-2026",
		RegisterMaxPerHour: 2,
	})

	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/status", nil)
	req.Host = "localhost"
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"register_invite_required":true`) {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}

	res := registerRequest(t, app, map[string]any{"username": "player1", "password": "password123"})
	if res.StatusCode != 403 {
		t.Fatalf("missing invite status = %d", res.StatusCode)
	}
	if body := readBody(t, res); !strings.Contains(body, "E_") || !strings.Contains(body, "邀请码") {
		t.Fatalf("missing invite body = %s", body)
	}

	res = registerRequest(t, app, map[string]any{"username": "player1", "password": "password123", "invite_code": "wrong"})
	if res.StatusCode != 403 {
		t.Fatalf("wrong invite status = %d", res.StatusCode)
	}
	res.Body.Close()

	// Invalid username/password does not consume the registration quota.
	res = registerRequest(t, app, map[string]any{"username": "x", "password": "password123", "invite_code": "join-us-2026"})
	if res.StatusCode != 400 {
		t.Fatalf("invalid username status = %d", res.StatusCode)
	}
	res.Body.Close()

	for i, name := range []string{"player1", "player2"} {
		res = registerRequest(t, app, map[string]any{"username": name, "password": "password123", "invite_code": "join-us-2026"})
		if res.StatusCode != 201 {
			t.Fatalf("registration %d status = %d body=%s", i, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}

	res = registerRequest(t, app, map[string]any{"username": "player3", "password": "password123", "invite_code": "join-us-2026"})
	if res.StatusCode != 429 {
		t.Fatalf("rate limited status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	if ra, err := strconv.Atoi(res.Header.Get("Retry-After")); err != nil || ra < 1 {
		t.Fatalf("Retry-After = %q", res.Header.Get("Retry-After"))
	}
	if body := readBody(t, res); !strings.Contains(body, "注册过于频繁") {
		t.Fatalf("rate limited body = %s", body)
	}
}

func TestRegisterInviteFailuresAreThrottled(t *testing.T) {
	app := newRegisterTestApp(t, Config{
		AllowOpenRegistr:   true,
		RegisterInviteCode: "join-us-2026",
		RegisterMaxPerHour: 5,
	})
	for i := 0; i < 10; i++ {
		res := registerRequest(t, app, map[string]any{"username": "player1", "password": "password123", "invite_code": "wrong"})
		if res.StatusCode != 403 {
			t.Fatalf("wrong invite %d status=%d body=%s", i, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	res := registerRequest(t, app, map[string]any{"username": "player1", "password": "password123", "invite_code": "wrong"})
	body := readBody(t, res)
	res.Body.Close()
	if res.StatusCode != 429 || !strings.Contains(body, "注册过于频繁") {
		t.Fatalf("throttled invite status=%d body=%s", res.StatusCode, body)
	}
	if res.Header.Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After header")
	}
}

func TestRegisterRateLimitDisabled(t *testing.T) {
	app := newRegisterTestApp(t, Config{
		AllowOpenRegistr:   true,
		RegisterMaxPerHour: 0,
	})
	for _, name := range []string{"user1", "user2", "user3", "user4"} {
		res := registerRequest(t, app, map[string]any{"username": name, "password": "password123"})
		if res.StatusCode != 201 {
			t.Fatalf("registration %s status = %d body=%s", name, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
}
