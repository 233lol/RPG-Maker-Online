package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestGameHealthCheckAndOverviewVisibility(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)
	healthPath := "/api/v1/admin/games/" + gid + "/health"

	check := func() GameHealth {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", healthPath, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 200 {
			t.Fatalf("health check status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Health GameHealth `json:"health"`
		}
		mustJSON(t, res, &out)
		return out.Health
	}
	overviewHealth := func() OverviewHealth {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("overview status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Health *OverviewHealth `json:"health"`
		}
		mustJSON(t, res, &out)
		if out.Health == nil {
			t.Fatalf("overview missing health")
		}
		return *out.Health
	}
	queryHealth := func() any {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/query", nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("query status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Games []map[string]any `json:"games"`
		}
		mustJSON(t, res, &out)
		if len(out.Games) != 1 {
			t.Fatalf("games = %+v", out.Games)
		}
		return out.Games[0]["health"]
	}

	// Unchecked games are absent from stored health.
	if h := queryHealth(); h != nil {
		t.Fatalf("health before check = %v", h)
	}
	pre := overviewHealth()
	if pre.Checked != 0 || pre.Unchecked != 1 || pre.Failed != 0 {
		t.Fatalf("pre overview health = %+v", pre)
	}

	ok := check()
	if ok.Status != "ok" || ok.GameID != env.game.ID || ok.CheckedAt == 0 {
		t.Fatalf("ok check = %+v", ok)
	}
	stored, found, err := env.store.GetGameHealth(env.game.ID)
	if err != nil || !found || stored.Status != "ok" {
		t.Fatalf("stored health = %+v found=%v err=%v", stored, found, err)
	}
	hmap, _ := queryHealth().(map[string]any)
	if hmap == nil || hmap["status"] != "ok" {
		t.Fatalf("query health = %v", queryHealth())
	}
	if ov := overviewHealth(); ov.Checked != 1 || ov.OK != 1 || ov.Failed != 0 || ov.Unchecked != 0 {
		t.Fatalf("overview after ok = %+v", ov)
	}

	// Break the game source: health check fails and is surfaced.
	if err := os.Remove(filepath.Join(env.gameDir, "www", "index.html")); err != nil {
		t.Fatal(err)
	}
	bad := check()
	if bad.Status != "error" || bad.Message == "" {
		t.Fatalf("bad check = %+v", bad)
	}
	hmap, _ = queryHealth().(map[string]any)
	if hmap == nil || hmap["status"] != "error" || hmap["message"] == "" {
		t.Fatalf("query health after break = %v", queryHealth())
	}
	ov := overviewHealth()
	if ov.Failed != 1 || len(ov.Problems) != 1 || ov.Problems[0].GameID != env.game.ID {
		t.Fatalf("overview after break = %+v", ov)
	}

	// Single-game GET returns the stored record.
	res := env.request(http.MethodGet, "localhost", healthPath, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("GET health status=%d", res.StatusCode)
	}
	var got struct {
		Health *GameHealth `json:"health"`
	}
	mustJSON(t, res, &got)
	if got.Health == nil || got.Health.Status != "error" {
		t.Fatalf("GET health = %+v", got.Health)
	}

	// Register a healthy second game and run the batch check endpoint.
	mzDir := filepath.Join(filepath.Dir(env.gameDir), "HealthyMZ")
	for rel, content := range map[string]string{
		"www/index.html":       "<!doctype html><html><body></body></html>",
		"www/js/rmmz_core.js":  "window.RPGMAKER_NAME='MZ';",
		"www/data/System.json": `{"gameTitle":"Healthy"}`,
	} {
		p := filepath.Join(mzDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := env.app.RegisterGame(mzDir); err != nil {
		t.Fatalf("register healthy game: %v", err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/health/check", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("batch health status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var batch struct {
		Checked int                   `json:"checked"`
		Failed  int                   `json:"failed"`
		Health  map[string]GameHealth `json:"health"`
	}
	mustJSON(t, res, &batch)
	if batch.Checked != 2 || batch.Failed != 1 || len(batch.Health) != 2 {
		t.Fatalf("batch health = %+v", batch)
	}
	if ov := overviewHealth(); ov.Checked != 2 || ov.OK != 1 || ov.Failed != 1 {
		t.Fatalf("overview after batch = %+v", ov)
	}
}
