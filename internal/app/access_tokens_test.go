package app

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestAccessTokensAuthAndScopes(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}

	createToken := func(name string, scopes []string, days int) (string, AccessToken) {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", "/api/v1/me/tokens",
			jsonBody(t, map[string]any{"name": name, "scopes": scopes, "expires_in_days": days}),
			[]*http.Cookie{env.cookie}, hdr)
		if res.StatusCode != 201 {
			t.Fatalf("create token status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Token       string      `json:"token"`
			AccessToken AccessToken `json:"access_token"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if len(out.Token) < len(accessTokenPrefix)+20 {
			t.Fatalf("unexpected token format: %q", out.Token)
		}
		return out.Token, out.AccessToken
	}

	readToken, readInfo := createToken("reader", []string{"read"}, 30)
	if readInfo.ID == 0 || readInfo.Prefix == "" || readInfo.ExpiresAt == 0 {
		t.Fatalf("unexpected token metadata: %+v", readInfo)
	}

	// Read scope can list games.
	req := func(token, method, path string, body any) *http.Response {
		var raw []byte
		if body != nil {
			raw = jsonBody(t, body)
		}
		return env.request(method, "localhost", path, raw, nil, map[string]string{
			"Authorization": "Bearer " + token,
			"Origin":        "http://localhost",
			"Content-Type":  "application/json",
		})
	}
	res := req(readToken, http.MethodGet, "/api/v1/games", nil)
	if res.StatusCode != 200 {
		t.Fatalf("token read list status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Read scope cannot mutate.
	res = req(readToken, http.MethodPost, "/api/v1/games/"+jsonNumber(env.game.ID)+"/favorite", nil)
	if res.StatusCode != 403 {
		t.Fatalf("read token mutation status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Tokens cannot manage tokens or change passwords.
	res = req(readToken, http.MethodGet, "/api/v1/me/tokens", nil)
	if res.StatusCode != 403 {
		t.Fatalf("token management status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = req(readToken, http.MethodPost, "/api/v1/me/password", map[string]string{"old_password": "password123", "new_password": "newpassword123"})
	if res.StatusCode != 403 {
		t.Fatalf("token password change status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	writeToken, _ := createToken("writer", []string{"write"}, 0)
	res = req(writeToken, http.MethodPost, "/api/v1/games/"+jsonNumber(env.game.ID)+"/favorite", nil)
	if res.StatusCode != 200 {
		t.Fatalf("write token mutation status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Write-only tokens cannot call admin endpoints; admin tokens can.
	res = req(writeToken, http.MethodGet, "/api/v1/admin/overview", nil)
	if res.StatusCode != 403 {
		t.Fatalf("write token admin status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	adminToken, _ := createToken("admin", []string{"admin"}, 0)
	res = req(adminToken, http.MethodGet, "/api/v1/admin/overview", nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin token admin api status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Invalid tokens are rejected instead of silently falling back to cookies.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{env.cookie}, map[string]string{"Authorization": "Bearer rmo_pat_invalid"})
	if res.StatusCode != 401 {
		t.Fatalf("invalid token status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Listing via cookie hides the secret and shows created tokens.
	res = env.request(http.MethodGet, "localhost", "/api/v1/me/tokens", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list tokens status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var list struct {
		Tokens []AccessToken `json:"tokens"`
	}
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(list.Tokens) != 3 {
		t.Fatalf("expected 3 tokens, got %d", len(list.Tokens))
	}

	// Revoking a token invalidates it immediately.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/me/tokens/"+jsonNumber(readInfo.ID), nil, []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("revoke token status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = req(readToken, http.MethodGet, "/api/v1/games", nil)
	if res.StatusCode != 401 {
		t.Fatalf("revoked token status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Non-admin users cannot mint admin-scoped tokens.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345", "role": "user"}),
		[]*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 201 {
		t.Fatalf("create user status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345"}), nil, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("player login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	playerCookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/me/tokens",
		jsonBody(t, map[string]any{"name": "bad", "scopes": []string{"admin"}}),
		[]*http.Cookie{playerCookie}, hdr)
	if res.StatusCode != 400 {
		t.Fatalf("player admin token status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}
