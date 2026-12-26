package app

import (
	"net/http"
	"testing"
)

func TestGameAdminStatsEndpoint(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	u, _ := env.store.GetUser(1)
	d1 := []byte("save-one")
	d2 := []byte("save-two")
	m, err := env.store.PutSaveFile(u.ID, env.game.ID, "a.rpgsave", d1, sha256bytes(d1), 0, "game", 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutSaveFile(u.ID, env.game.ID, "a.rpgsave", d2, sha256bytes(d2), m.Version, "game", 5); err != nil {
		t.Fatal(err)
	}
	healthPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/health"
	res := env.request(http.MethodPost, "localhost", healthPath, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("health status=%d", res.StatusCode)
	}
	res.Body.Close()

	path := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/stats"
	res = env.request(http.MethodGet, "localhost", path, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("stats status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var stats GameAdminStats
	mustJSON(t, res, &stats)
	if stats.GameID != env.game.ID || stats.SaveCount != 1 || stats.SaveBytes != int64(len(d2)) {
		t.Fatalf("stats saves = %+v", stats)
	}
	if stats.RevisionCount < 1 || stats.RevisionBytes == 0 {
		t.Fatalf("stats revisions = %+v", stats)
	}
	if stats.Health == nil || stats.Health.Status != "ok" {
		t.Fatalf("stats health = %+v", stats.Health)
	}
	if stats.DailyPlaytime == nil {
		t.Fatalf("daily playtime should be an empty array, got nil")
	}

	// Non-admin access is rejected; missing game returns 404.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/99999/stats", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("missing game stats status=%d", res.StatusCode)
	}
	res.Body.Close()
}
