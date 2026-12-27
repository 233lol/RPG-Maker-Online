package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func createTestUser(t *testing.T, env *testEnv, username, password string) (User, *http.Cookie) {
	t.Helper()
	jsonHdr := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": username, "password": password, "role": "user"}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create user %s status=%d body=%s", username, res.StatusCode, readBody(t, res))
	}
	var created struct {
		User User `json:"user"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": username, "password": password}),
		nil, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("login %s status=%d body=%s", username, res.StatusCode, readBody(t, res))
	}
	cookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	if cookie == nil {
		t.Fatalf("login %s returned no session cookie", username)
	}
	return created.User, cookie
}

func (e *testEnv) testListGameIDs(t *testing.T, cookie *http.Cookie) map[int64]bool {
	t.Helper()
	res := e.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list games status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var body struct {
		Games []struct {
			ID int64 `json:"id"`
		} `json:"games"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	out := map[int64]bool{}
	for _, g := range body.Games {
		out[g.ID] = true
	}
	return out
}

func TestBatchAccessModeChangeRevokesRuntimeSessions(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, aliceCookie := createTestUser(t, env, "alice", "password123")
	gid := env.game.ID
	jsonHdr := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}

	// Alice launches while the game is public.
	res := env.request(http.MethodPost, "localhost", "/launch/"+jsonNumber(gid), nil, []*http.Cookie{aliceCookie}, jsonHdr)
	if res.StatusCode != 303 {
		t.Fatalf("launch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, loc.Host, loc.RequestURI(), nil, nil, nil)
	if res.StatusCode != 303 {
		t.Fatalf("enter status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	rt := findCookie(res.Cookies(), runtimeCookie)
	res.Body.Close()
	if rt == nil {
		t.Fatal("no runtime cookie")
	}
	gameReq := func(method, path string) int {
		res := env.request(method, loc.Host, path, nil, []*http.Cookie{rt}, nil)
		res.Body.Close()
		return res.StatusCode
	}
	if code := gameReq(http.MethodGet, "/"); code != 200 {
		t.Fatalf("public game index status=%d", code)
	}

	// Switching to restricted through the batch endpoint must revoke the
	// existing runtime session and cached authorization.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/batch",
		jsonBody(t, map[string]any{"ids": []int64{gid}, "access_mode": "restricted"}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("batch restrict status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	if code := gameReq(http.MethodGet, "/"); code != 401 {
		t.Fatalf("revoked runtime index status=%d, want 401", code)
	}
	if code := gameReq(http.MethodGet, "/_rmo/boot.js"); code != 401 {
		t.Fatalf("revoked boot.js status=%d, want 401", code)
	}
	if _, err := env.store.GetRuntimeSession(sha256hex(rt.Value), gid, time.Hour, false); !errors.Is(err, errNotFound) {
		t.Fatalf("runtime session still valid after restrict: err=%v", err)
	}
	g, err := env.store.GetGame(gid)
	if err != nil || g.AccessMode != gameAccessRestricted {
		t.Fatalf("game mode=%q err=%v", g.AccessMode, err)
	}
}

func TestGameAccessControl(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	alice, aliceCookie := createTestUser(t, env, "alice", "password123")
	bob, bobCookie := createTestUser(t, env, "bob", "password123")
	gid := env.game.ID
	adminCookie := env.cookie
	jsonHdr := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	putAccess := func(cookie *http.Cookie, mode string, ids []int64) *http.Response {
		return env.request(http.MethodPut, "localhost", "/api/v1/admin/games/"+jsonNumber(gid)+"/access",
			jsonBody(t, map[string]any{"access_mode": mode, "user_ids": ids}),
			[]*http.Cookie{cookie}, jsonHdr)
	}
	gameRequest := func(cookie *http.Cookie, method, path string) int {
		res := env.request(method, "localhost", path, nil, []*http.Cookie{cookie}, map[string]string{"Origin": "http://localhost"})
		res.Body.Close()
		return res.StatusCode
	}

	// New games are public by default.
	if ids := env.testListGameIDs(t, aliceCookie); !ids[gid] {
		t.Fatalf("public game missing from alice's list: %v", ids)
	}

	// Create a pending runtime session and launch ticket for Bob before
	// restricting the game; changing access must revoke both.
	if err := env.store.CreateRuntimeSession(sha256hex("bob-runtime-token"), bob.ID, gid, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CreateLaunchTicket(sha256hex("bob-ticket-token"), bob.ID, gid, time.Minute); err != nil {
		t.Fatal(err)
	}

	res := putAccess(adminCookie, "restricted", []int64{alice.ID, alice.ID})
	if res.StatusCode != 200 {
		t.Fatalf("set restricted access status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var accessResp struct {
		AccessMode string  `json:"access_mode"`
		UserIDs    []int64 `json:"user_ids"`
	}
	if err := json.NewDecoder(res.Body).Decode(&accessResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if accessResp.AccessMode != "restricted" || len(accessResp.UserIDs) != 1 || accessResp.UserIDs[0] != alice.ID {
		t.Fatalf("unexpected access response: %+v", accessResp)
	}

	// GET returns the normalized policy.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(gid)+"/access", nil, []*http.Cookie{adminCookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("get access status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	accessResp = struct {
		AccessMode string  `json:"access_mode"`
		UserIDs    []int64 `json:"user_ids"`
	}{}
	_ = json.NewDecoder(res.Body).Decode(&accessResp)
	res.Body.Close()
	if accessResp.AccessMode != "restricted" || len(accessResp.UserIDs) != 1 || accessResp.UserIDs[0] != alice.ID {
		t.Fatalf("get access = %+v", accessResp)
	}

	if ids := env.testListGameIDs(t, aliceCookie); !ids[gid] {
		t.Fatalf("allowed user cannot see restricted game: %v", ids)
	}
	if ids := env.testListGameIDs(t, bobCookie); ids[gid] {
		t.Fatalf("unauthorized user still sees restricted game: %v", ids)
	}
	if ids := env.testListGameIDs(t, adminCookie); !ids[gid] {
		t.Fatalf("admin cannot see restricted game: %v", ids)
	}

	// Unauthorized users get not-found on every game-scoped endpoint.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/games/" + jsonNumber(gid)},
		{http.MethodGet, "/api/v1/games/" + jsonNumber(gid) + "/icon"},
		{http.MethodGet, "/api/v1/games/" + jsonNumber(gid) + "/saves"},
		{http.MethodGet, "/api/v1/games/" + jsonNumber(gid) + "/snapshots"},
		{http.MethodGet, "/api/v1/games/" + jsonNumber(gid) + "/reviews"},
		{http.MethodPost, "/api/v1/games/" + jsonNumber(gid) + "/review"},
		{http.MethodPost, "/api/v1/games/" + jsonNumber(gid) + "/favorite"},
		{http.MethodPost, "/launch/" + jsonNumber(gid)},
	} {
		if code := gameRequest(bobCookie, tc.method, tc.path); code != 404 {
			t.Errorf("bob %s %s status=%d, want 404", tc.method, tc.path, code)
		}
	}
	if code := gameRequest(aliceCookie, http.MethodGet, "/api/v1/games/"+jsonNumber(gid)); code != 200 {
		t.Errorf("alice detail status=%d, want 200", code)
	}
	if code := gameRequest(aliceCookie, http.MethodPost, "/launch/"+jsonNumber(gid)); code != 303 {
		t.Errorf("alice launch status=%d, want 303", code)
	}
	if code := gameRequest(adminCookie, http.MethodPost, "/launch/"+jsonNumber(gid)); code != 303 {
		t.Errorf("admin launch status=%d, want 303", code)
	}

	// Existing runtime sessions and launch tickets are invalidated.
	if _, err := env.store.GetRuntimeSession(sha256hex("bob-runtime-token"), gid, time.Hour, false); err == nil {
		t.Fatal("revoked user runtime session is still valid")
	}
	if _, _, err := env.store.ConsumeLaunchTicket(sha256hex("bob-ticket-token"), gid); err == nil {
		t.Fatal("revoked user launch ticket is still valid")
	}

	// Insufficient permissions and invalid input are rejected.
	if res := putAccess(aliceCookie, "public", nil); res.StatusCode != 403 {
		t.Errorf("regular user updating access status=%d, want 403", res.StatusCode)
		res.Body.Close()
	}
	res = putAccess(adminCookie, "weird", nil)
	if res.StatusCode != 400 {
		t.Errorf("invalid mode status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()
	res = putAccess(adminCookie, "restricted", []int64{999999})
	if res.StatusCode != 400 {
		t.Errorf("unknown user status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()

	// Switching back to public restores access for everyone.
	res = putAccess(adminCookie, "public", nil)
	if res.StatusCode != 200 {
		t.Fatalf("restore public status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if ids := env.testListGameIDs(t, bobCookie); !ids[gid] {
		t.Fatalf("public access not restored for bob: %v", ids)
	}
	if code := gameRequest(bobCookie, http.MethodGet, "/api/v1/games/"+jsonNumber(gid)); code != 200 {
		t.Errorf("bob detail after restore status=%d, want 200", code)
	}

	// The admin detail payload exposes the current policy for the UI.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(gid), nil, []*http.Cookie{adminCookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin detail status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var detail struct {
		AccessMode string  `json:"access_mode"`
		UserIDs    []int64 `json:"access_user_ids"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if detail.AccessMode != "public" || len(detail.UserIDs) != 0 {
		t.Fatalf("admin detail access = %+v", detail)
	}

	logs, err := env.store.ListAudit(20, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundAudit := false
	for _, log := range logs {
		if log.Action == "game_access_update" {
			foundAudit = true
			break
		}
	}
	if !foundAudit {
		t.Error("game_access_update audit entry not recorded")
	}
}
