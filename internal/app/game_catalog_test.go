package app

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestGameCatalogExportImport(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	g := env.game
	if err := env.store.UpdateGameMetadata(g.ID, GameMetadataUpdate{
		Name: "Catalog Game", Description: "desc", Tags: "RPG, Action",
		Developer: "Dev", Publisher: "Pub", ReleaseDate: "2024-01-02",
		SourceURL: "https://example.com/game", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.store.UpdateGameRuntimeConfig(g.ID, `{"disable_cheat":false,"disable_saves":true,"max_save_mb":4}`); err != nil {
		t.Fatal(err)
	}

	// Export includes metadata but never storage paths.
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/catalog/export", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("export status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if cd := res.Header.Get("Content-Disposition"); !strings.Contains(cd, "rmo-games-catalog.json") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	var exported GameCatalogFile
	mustJSON(t, res, &exported)
	if exported.Format != gameCatalogFormat || exported.Version != gameCatalogVersion || len(exported.Games) != 1 {
		t.Fatalf("export header = %+v", exported)
	}
	entry := exported.Games[0]
	if entry.Key != g.Key || entry.Name != "Catalog Game" || entry.Tags != "RPG, Action" || entry.Developer != "Dev" {
		t.Fatalf("exported entry = %+v", entry)
	}
	if entry.RuntimeConfig == nil || !entry.RuntimeConfig.DisableSaves || entry.RuntimeConfig.MaxSaveMB != 4 {
		t.Fatalf("exported runtime_config = %+v", entry.RuntimeConfig)
	}
	rawBody, _ := json.Marshal(exported)
	if strings.Contains(string(rawBody), "FixtureGame") || strings.Contains(string(rawBody), "root_path") {
		t.Fatalf("export leaks storage paths: %s", rawBody)
	}

	// Import updates existing games by key and reports unknown keys.
	var doc map[string]any
	if err := json.Unmarshal(rawBody, &doc); err != nil {
		t.Fatal(err)
	}
	games := doc["games"].([]any)
	item := games[0].(map[string]any)
	item["name"] = "Renamed Game"
	item["version"] = "5.0"
	item["tags"] = "Puzzle"
	item["enabled"] = false
	item["access_mode"] = "restricted"
	item["runtime_config"] = map[string]any{"disable_saves": false, "max_save_mb": 2}
	delete(item, "localized_tags")
	games = append(games, map[string]any{"key": "missing-key", "name": "Nope"})
	doc["games"] = games
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/catalog/import", jsonBody(t, doc), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var result gameCatalogImportResult
	mustJSON(t, res, &result)
	if result.Updated != 1 || result.Failed != 1 || result.Skipped != 0 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "missing-key") {
		t.Fatalf("import result = %+v", result)
	}
	updated, _ := env.store.GetGame(g.ID)
	if updated.Name != "Renamed Game" || updated.Version != "5.0" || updated.Tags != "Puzzle" || updated.Enabled {
		t.Fatalf("updated game = %+v", updated)
	}
	if normalizeGameAccessMode(updated.AccessMode) != "restricted" {
		t.Fatalf("updated access_mode = %s", updated.AccessMode)
	}
	cfg := parseRuntimeConfig(updated.RuntimeConfig)
	if cfg.DisableSaves || cfg.MaxSaveMB != 2 {
		t.Fatalf("updated runtime_config = %+v", cfg)
	}

	// Invalid catalog payloads are rejected.
	badFormat := map[string]any{"format": "other", "games": []any{map[string]any{"key": g.Key}}}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/catalog/import", jsonBody(t, badFormat), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("bad format status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/catalog/import", jsonBody(t, map[string]any{"version": 99, "games": []any{}}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("version/empty status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/catalog/import", []byte("{bad"), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("bad json status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Dry-run import validates and reports counts without modifying data.
	dryDoc := map[string]any{
		"format": gameCatalogFormat, "version": gameCatalogVersion, "dry_run": true,
		"games": []any{
			map[string]any{"key": g.Key, "name": "Should Not Apply"},
			map[string]any{"key": "missing-key", "name": "Nope"},
		},
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/catalog/import", jsonBody(t, dryDoc), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("dry-run import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var dryResult gameCatalogImportResult
	mustJSON(t, res, &dryResult)
	if !dryResult.DryRun || dryResult.Updated != 1 || dryResult.Failed != 1 {
		t.Fatalf("dry-run result = %+v", dryResult)
	}
	afterDry, _ := env.store.GetGame(g.ID)
	if afterDry.Name != "Renamed Game" {
		t.Fatalf("dry-run modified game name: %s", afterDry.Name)
	}

	// Re-export reflects the imported metadata.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/catalog/export", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("re-export status=%d", res.StatusCode)
	}
	var again GameCatalogFile
	mustJSON(t, res, &again)
	if len(again.Games) != 1 || again.Games[0].Name != "Renamed Game" || again.Games[0].RuntimeConfig == nil || again.Games[0].RuntimeConfig.MaxSaveMB != 2 {
		t.Fatalf("re-export = %+v", again.Games)
	}
}

func TestGameCatalogImportFallbackMatching(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	g := env.game
	if err := env.store.UpdateGameMetadata(g.ID, GameMetadataUpdate{
		Name: "Fallback Game", Description: "", Tags: "", Developer: "", Publisher: "",
		ReleaseDate: "", SourceURL: "", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/catalog/export", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("export status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var exported GameCatalogFile
	mustJSON(t, res, &exported)
	fp := exported.Games[0].ContentFingerprint
	if fp == "" {
		t.Fatal("export missing content fingerprint")
	}
	dir := filepath.Base(env.gameDir)
	dryDoc := map[string]any{
		"format": gameCatalogFormat, "version": gameCatalogVersion, "dry_run": true,
		"games": []any{
			map[string]any{"key": "missing-direction", "name": "Unknown", "directory": dir},
			map[string]any{"key": "missing-name", "name": "Fallback Game"},
			map[string]any{"key": "missing-fp", "name": "Unknown", "content_fingerprint": fp},
		},
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/catalog/import", jsonBody(t, dryDoc), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("dry-run status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var out gameCatalogImportResult
	mustJSON(t, res, &out)
	if out.Updated != 3 || out.Failed != 0 || len(out.Items) != 3 {
		t.Fatalf("fallback dry-run result = %+v", out)
	}
	wantBy := []string{"directory", "name", "fingerprint"}
	for i, want := range wantBy {
		item := out.Items[i]
		if !item.OK || item.MatchedBy != want || item.MatchedGameID != g.ID {
			t.Fatalf("item[%d] = %+v, want matchedBy=%s", i, item, want)
		}
	}
	// Applying a single selected entry matched by fingerprint updates only that game.
	applyDoc := map[string]any{
		"format": gameCatalogFormat, "version": gameCatalogVersion,
		"games": []any{
			map[string]any{"key": "missing-fp", "name": "By Fingerprint", "content_fingerprint": fp},
		},
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/catalog/import", jsonBody(t, applyDoc), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("apply status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var applied gameCatalogImportResult
	mustJSON(t, res, &applied)
	if applied.Updated != 1 || len(applied.Items) != 1 || applied.Items[0].MatchedBy != "fingerprint" {
		t.Fatalf("applied = %+v", applied)
	}
	updated, _ := env.store.GetGame(g.ID)
	if updated.Name != "By Fingerprint" {
		t.Fatalf("updated = %+v", updated)
	}
}
