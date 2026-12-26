package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestAdminBatchGamesAccessRefreshAndHealth(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	batchPath := "/api/v1/admin/games/batch"
	postBatch := func(body any) *http.Response {
		return env.request(http.MethodPost, "localhost", batchPath, jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}

	// Invalid access mode is rejected.
	res := postBatch(map[string]any{"ids": []int64{env.game.ID}, "access_mode": "bogus"})
	if res.StatusCode != 400 {
		t.Fatalf("invalid access mode status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Grant a restricted user, then switch restricted -> restricted via batch
	// keeps the grant, while switching to public clears it.
	grantee, err := env.store.CreateUser("grantee", "password123", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetGameAccess(env.game.ID, "restricted", []int64{grantee.ID}, nil); err != nil {
		t.Fatal(err)
	}
	res = postBatch(map[string]any{"ids": []int64{env.game.ID}, "access_mode": "restricted"})
	if res.StatusCode != 200 {
		t.Fatalf("restricted batch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	g, _ := env.store.GetGame(env.game.ID)
	mode, users, _, err := env.store.GetGameAccess(g.ID)
	if err != nil || mode != "restricted" || len(users) != 1 || users[0] != grantee.ID {
		t.Fatalf("restricted mode kept grants: mode=%s users=%v err=%v", mode, users, err)
	}
	res = postBatch(map[string]any{"ids": []int64{env.game.ID}, "access_mode": "public"})
	if res.StatusCode != 200 {
		t.Fatalf("public batch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	mode, users, _, _ = env.store.GetGameAccess(g.ID)
	if mode != "public" || len(users) != 0 {
		t.Fatalf("public mode cleared grants: mode=%s users=%v", mode, users)
	}

	// Combined refresh + health check reports per-game results.
	if err := os.WriteFile(filepath.Join(env.gameDir, "package.json"), []byte(`{"name":"fixture","version":"4.0.0","window":{"title":"Fixture"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res = postBatch(map[string]any{
		"ids":          []int64{env.game.ID, 99999},
		"refresh":      true,
		"health_check": true,
	})
	if res.StatusCode != 200 {
		t.Fatalf("refresh+health batch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var out struct {
		Updated int `json:"updated"`
		Results []struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	mustJSON(t, res, &out)
	if out.Updated != 1 || len(out.Results) != 2 {
		t.Fatalf("batch results = %+v", out)
	}
	if out.Results[0].ID != env.game.ID || !out.Results[0].OK || out.Results[0].Name == "" {
		t.Fatalf("first result = %+v", out.Results[0])
	}
	if out.Results[1].ID != 99999 || out.Results[1].OK || out.Results[1].Error != "游戏不存在" {
		t.Fatalf("missing result = %+v", out.Results[1])
	}
	g, _ = env.store.GetGame(env.game.ID)
	if g.Version != "4.0.0" {
		t.Fatalf("refreshed version = %s", g.Version)
	}
	h, found, err := env.store.GetGameHealth(env.game.ID)
	if err != nil || !found || h.Status != "ok" {
		t.Fatalf("health after batch = %+v found=%v err=%v", h, found, err)
	}

	// Only missing ids still returns 404 like before.
	res = postBatch(map[string]any{"ids": []int64{99999}, "refresh": true})
	if res.StatusCode != 404 {
		t.Fatalf("missing-only batch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Runtime policy fields can be batch-updated and cleared.
	res = postBatch(map[string]any{
		"ids":                 []int64{env.game.ID},
		"max_save_mb":         25,
		"disable_saves":       true,
		"disable_cheat":       true,
		"content_check_files": []string{"package.json", "www/data/System.json"},
	})
	if res.StatusCode != 200 {
		t.Fatalf("runtime batch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	g, _ = env.store.GetGame(env.game.ID)
	cfg := parseRuntimeConfig(g.RuntimeConfig)
	if cfg.MaxSaveMB != 25 || !cfg.DisableSaves || !cfg.DisableCheat || len(cfg.ContentCheckFiles) != 2 {
		t.Fatalf("runtime config after batch = %+v", cfg)
	}
	res = postBatch(map[string]any{
		"ids":                 []int64{env.game.ID},
		"max_save_mb":         0,
		"disable_saves":       false,
		"disable_cheat":       false,
		"content_check_files": []string{},
	})
	if res.StatusCode != 200 {
		t.Fatalf("runtime clear batch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	g, _ = env.store.GetGame(env.game.ID)
	cfg = parseRuntimeConfig(g.RuntimeConfig)
	if cfg.MaxSaveMB != 0 || cfg.DisableSaves || cfg.DisableCheat || len(cfg.ContentCheckFiles) != 0 {
		t.Fatalf("runtime config after clear = %+v", cfg)
	}
	res = postBatch(map[string]any{"ids": []int64{env.game.ID}, "content_check_files": []string{"../secret"}})
	if res.StatusCode != 400 {
		t.Fatalf("invalid content check files status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}
