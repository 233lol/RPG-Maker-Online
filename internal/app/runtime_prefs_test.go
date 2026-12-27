package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"testing"
)

func launchRuntimeAs(t *testing.T, env *testEnv, session *http.Cookie) *http.Cookie {
	t.Helper()
	host := env.game.Key + ".localhost"
	res := env.request(http.MethodPost, "localhost", "/launch/"+jsonNumber(env.game.ID), nil,
		[]*http.Cookie{session}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 303 {
		t.Fatalf("launch status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if loc.Host != host {
		t.Fatalf("launch redirect host = %q, want %q", loc.Host, host)
	}
	res = env.request(http.MethodGet, host, loc.RequestURI(), nil, nil, nil)
	if res.StatusCode != 303 {
		t.Fatalf("enter status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	rt := findCookie(res.Cookies(), runtimeCookie)
	res.Body.Close()
	if rt == nil {
		t.Fatal("no runtime cookie")
	}
	return rt
}

func TestPutRuntimePrefsReturnsUniqueSequentialVersions(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	user, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 8
	versions := make(chan int64, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v, err := env.store.PutRuntimePrefs(user.ID, env.game.ID, []byte(`{"touch":"on"}`))
			if err != nil {
				t.Errorf("put prefs %d: %v", i, err)
				return
			}
			versions <- v
		}(i)
	}
	wg.Wait()
	close(versions)
	seen := map[int64]bool{}
	for v := range versions {
		if seen[v] {
			t.Fatalf("duplicate runtime prefs version %d", v)
		}
		seen[v] = true
	}
	for v := int64(1); v <= workers; v++ {
		if !seen[v] {
			t.Fatalf("missing runtime prefs version %d (got %v)", v, seen)
		}
	}
	_, final, err := env.store.GetRuntimePrefs(user.ID, env.game.ID)
	if err != nil || final != workers {
		t.Fatalf("final version=%d err=%v", final, err)
	}
}

func TestGlobalRuntimePrefsArePerUser(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	host := env.game.Key + ".localhost"
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://" + host}

	_, adminRT := env.launchRuntime()
	res := env.request(http.MethodPost, host, "/_rmo/api/prefs/global",
		jsonBody(t, map[string]any{"prefs": map[string]any{"layout": "left", "keys": map[string]any{"a": 67}}}),
		[]*http.Cookie{adminRT}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("admin global prefs POST status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// A second user's global defaults start empty and never inherit the admin's.
	player := createUserViaAdmin(t, env, "prefplayer", "pass12345", "user")
	playerSession := loginAs(t, env, player.Username, "pass12345")
	playerRT := launchRuntimeAs(t, env, playerSession)

	res = env.request(http.MethodGet, host, "/_rmo/api/prefs/global", nil, []*http.Cookie{playerRT}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("player global prefs GET status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var got struct {
		Prefs   map[string]any `json:"prefs"`
		Version int64          `json:"version"`
	}
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if got.Version != 0 || len(got.Prefs) != 0 {
		t.Fatalf("player initial global prefs = %+v, want empty version 0", got)
	}

	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{playerRT}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("player boot status=%d", res.StatusCode)
	}
	playerBoot := decodeBootPayload(t, readBody(t, res))
	if v, ok := playerBoot["globalPrefsVersion"]; ok {
		t.Fatalf("player boot inherited globalPrefsVersion=%v", v)
	}
	if gp, ok := playerBoot["globalPrefs"].(map[string]any); !ok || len(gp) != 0 {
		t.Fatalf("player boot globalPrefs=%v, want empty object", playerBoot["globalPrefs"])
	}

	// Player saves their own defaults; admin defaults remain unchanged.
	res = env.request(http.MethodPost, host, "/_rmo/api/prefs/global",
		jsonBody(t, map[string]any{"prefs": map[string]any{"layout": "default", "gamepad": true}}),
		[]*http.Cookie{playerRT}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("player global prefs POST status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	adminRaw, adminVer, err := env.store.GetGlobalRuntimePrefs(admin.ID)
	if err != nil || adminVer != 1 {
		t.Fatalf("admin global prefs version=%d err=%v", adminVer, err)
	}
	var adminPrefs map[string]any
	if err := json.Unmarshal(adminRaw, &adminPrefs); err != nil {
		t.Fatal(err)
	}
	if adminPrefs["layout"] != "left" || adminPrefs["gamepad"] != nil {
		t.Fatalf("admin global prefs changed by player: %s", adminRaw)
	}
	playerRaw, playerVer, err := env.store.GetGlobalRuntimePrefs(player.ID)
	if err != nil || playerVer != 1 {
		t.Fatalf("player global prefs version=%d err=%v", playerVer, err)
	}
	var playerPrefs map[string]any
	if err := json.Unmarshal(playerRaw, &playerPrefs); err != nil {
		t.Fatal(err)
	}
	if playerPrefs["layout"] != "default" || playerPrefs["gamepad"] != true {
		t.Fatalf("player global prefs = %s", playerRaw)
	}

	// Player boot now delivers only the player's own defaults.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{playerRT}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("player boot after save status=%d", res.StatusCode)
	}
	playerBoot = decodeBootPayload(t, readBody(t, res))
	if playerBoot["globalPrefsVersion"] != float64(1) {
		t.Fatalf("player boot globalPrefsVersion=%v, want 1", playerBoot["globalPrefsVersion"])
	}
	gp, ok := playerBoot["globalPrefs"].(map[string]any)
	if !ok || gp["layout"] != "default" || gp["gamepad"] != true || gp["keys"] != nil {
		t.Fatalf("player boot globalPrefs=%v", playerBoot["globalPrefs"])
	}
}
