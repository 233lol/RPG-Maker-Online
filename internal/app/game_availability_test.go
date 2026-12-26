package app

import (
	"net/http"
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
