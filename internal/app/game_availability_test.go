package app

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestGameAvailabilityWindowConfig(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	path := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/compat"
	patch := func(body any) *http.Response {
		return env.request(http.MethodPatch, "localhost", path, jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}
	// Invalid range rejected.
	res := patch(map[string]any{"available_from": 2000, "available_until": 1000})
	if res.StatusCode != 400 {
		t.Fatalf("invalid range status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	nowSec := time.Now().Unix()
	res = patch(map[string]any{"available_from": nowSec + 3600, "available_until": nowSec + 7200})
	if res.StatusCode != 200 {
		t.Fatalf("patch window status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	g, _ := env.store.GetGame(env.game.ID)
	if gameAvailableNow(g, nowSec) {
		t.Fatalf("game should not be available before window")
	}
	if !gameAvailableNow(g, nowSec+5000) {
		t.Fatalf("game should be available inside window")
	}
	if gameAvailableNow(g, nowSec+8000) {
		t.Fatalf("game should not be available after window")
	}
	// Clearing the window makes it always available.
	res = patch(map[string]any{"available_from": 0, "available_until": 0})
	if res.StatusCode != 200 {
		t.Fatalf("clear window status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	g, _ = env.store.GetGame(env.game.ID)
	if !gameAvailableNow(g, nowSec) {
		t.Fatalf("game should be available without window")
	}
}

func TestGameDefaultRuntimePrefsAndWindowExpiry(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	path := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/compat"
	patch := func(body any) *http.Response {
		return env.request(http.MethodPatch, "localhost", path, jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}
	// Invalid default prefs are rejected.
	res := patch(map[string]any{"default_prefs": map[string]any{"bogus": true}})
	if res.StatusCode != 400 {
		t.Fatalf("invalid default_prefs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = patch(map[string]any{"default_prefs": map[string]any{"touch": "on", "layout": "left", "hideGear": true}})
	if res.StatusCode != 200 {
		t.Fatalf("save default_prefs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("boot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	boot := readBody(t, res)
	if !strings.Contains(boot, `"gamePrefs":`) || !strings.Contains(boot, `"layout":"left"`) {
		t.Fatalf("boot missing gamePrefs: %s", boot)
	}

	// Close the availability window after the runtime session was issued.
	nowSec := time.Now().Unix()
	from, until := nowSec-7200, nowSec-3600
	res = patch(map[string]any{"available_from": from, "available_until": until})
	if res.StatusCode != 200 {
		t.Fatalf("patch closed window status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("closed game page status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	body := readBody(t, res)
	wantTime := time.Unix(until, 0).Format("2006-01-02 15:04 MST")
	if !strings.Contains(body, "该游戏当前不在开放时间内") || !strings.Contains(body, wantTime) {
		t.Fatalf("closed page missing detailed window: %s", body)
	}
	// The runtime session was invalidated; clearing the window does not revive it.
	res = patch(map[string]any{"available_from": 0, "available_until": 0})
	if res.StatusCode != 200 {
		t.Fatalf("clear window status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("invalidated session status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Runtime API also rejects closed sessions with a structured error.
	_, rt2 := env.launchRuntime()
	res = patch(map[string]any{"available_from": from, "available_until": until})
	if res.StatusCode != 200 {
		t.Fatalf("patch closed window #2 status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, host, "/_rmo/api/heartbeat", jsonBody(t, map[string]any{}), []*http.Cookie{rt2}, map[string]string{"Origin": "http://" + host, "Content-Type": "application/json"})
	if res.StatusCode != 403 {
		t.Fatalf("closed heartbeat status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	apiBody := readBody(t, res)
	if !strings.Contains(apiBody, `"code":"game_closed"`) || !strings.Contains(apiBody, wantTime) {
		t.Fatalf("closed heartbeat body=%s", apiBody)
	}
	// Clearing default prefs works.
	res = patch(map[string]any{"default_prefs": map[string]any{}})
	if res.StatusCode != 200 {
		t.Fatalf("clear default_prefs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	g, _ := env.store.GetGame(env.game.ID)
	if len(parseRuntimeConfig(g.RuntimeConfig).DefaultPrefs) != 0 {
		t.Fatalf("default prefs not cleared: %s", g.RuntimeConfig)
	}
}
