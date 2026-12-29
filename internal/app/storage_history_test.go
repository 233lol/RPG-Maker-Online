package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPluginStorageHistoryExportImportAndRestore(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()

	// Seed current storage through the regular runtime store API.
	v1 := "one"
	if _, err := env.store.ApplyStorageChanges(1, env.game.ID, []StorageChange{{Key: "ls:progress", Value: &v1, BaseVersion: 0}}); err != nil {
		t.Fatal(err)
	}
	v2 := "two"
	if _, err := env.store.ApplyStorageChanges(1, env.game.ID, []StorageChange{{Key: "ls:progress", Value: &v2, BaseVersion: 1}}); err != nil {
		t.Fatal(err)
	}
	// Delete another key records history too.
	v3 := "keep-me"
	if _, err := env.store.ApplyStorageChanges(1, env.game.ID, []StorageChange{{Key: "ls:deleted", Value: &v3, BaseVersion: 0}}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.ApplyStorageChanges(1, env.game.ID, []StorageChange{{Key: "ls:deleted", BaseVersion: 1}}); err != nil {
		t.Fatal(err)
	}

	// Manager API lists history metadata (newest first, no values).
	res := env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/storage/history", nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("history status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var hist struct {
		Entries []StorageHistoryEntry `json:"entries"`
	}
	_ = json.NewDecoder(res.Body).Decode(&hist)
	res.Body.Close()
	if len(hist.Entries) < 2 {
		t.Fatalf("history entries = %+v", hist.Entries)
	}
	if hist.Entries[0].Value != "" {
		t.Fatalf("history list should omit values: %+v", hist.Entries[0])
	}
	var progressHistory int64
	for _, e := range hist.Entries {
		if e.Key == "ls:progress" {
			progressHistory = e.ID
			break
		}
	}
	if progressHistory == 0 {
		t.Fatalf("missing progress history: %+v", hist.Entries)
	}

	// Export includes the current entries only.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/storage/export", nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("export status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var exported struct {
		Entries []StorageExportEntry `json:"entries"`
	}
	_ = json.NewDecoder(res.Body).Decode(&exported)
	res.Body.Close()
	if len(exported.Entries) != 1 || exported.Entries[0].Key != "ls:progress" || exported.Entries[0].Value != "two" {
		t.Fatalf("exported = %+v", exported.Entries)
	}

	// Import a new key with higher/lower constraints; unknown keys preserved.
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/storage/import",
		jsonBody(t, map[string]any{"entries": []map[string]any{{"key": "ls:imported", "value": "imported-value"}}}), cookie, headers)
	if res.StatusCode != 200 {
		t.Fatalf("import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if entries, err := env.store.ListStorage(1, env.game.ID); err != nil || len(entries) != 2 {
		t.Fatalf("storage after import = %+v err=%v", entries, err)
	}

	// Restore the older progress value from history as a new version.
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/storage/history/"+jsonNumber(progressHistory)+"/restore",
		nil, cookie, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("restore history status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	entries, err := env.store.ListStorage(1, env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := ""
	for _, e := range entries {
		if e.Key == "ls:progress" {
			found = e.Value
		}
	}
	if found != "one" {
		t.Fatalf("restored value = %q, want one", found)
	}

	// Invalid key import fails with 400.
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/storage/import",
		jsonBody(t, map[string]any{"entries": []map[string]any{{"key": strings.Repeat("x", 600), "value": "v"}}}), cookie, headers)
	if res.StatusCode != 400 {
		t.Fatalf("invalid import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}
