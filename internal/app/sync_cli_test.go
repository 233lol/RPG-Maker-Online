package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/synccli"
	"testing"
)

func TestSaveSyncUploadEndpointAndCLI(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()

	// Create a write-scoped personal access token.
	res := env.request(http.MethodPost, "localhost", "/api/v1/me/tokens",
		jsonBody(t, map[string]any{"name": "sync", "scopes": []string{"write"}}), cookie, headers)
	if res.StatusCode != 201 {
		t.Fatalf("create token status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var tok struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(res.Body).Decode(&tok)
	res.Body.Close()
	if tok.Token == "" {
		t.Fatal("empty token")
	}

	// Direct upload endpoint rejects stale base versions and requires write auth.
	srv := httptest.NewServer(env.app)
	defer srv.Close()
	upload := func(name string, data []byte, base int) int {
		req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/v1/games/1/saves/file?name="+name+"&base_version="+itoa(base), bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+tok.Token)
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := upload("manual.rpgsave", []byte("manual"), 0); code != 200 {
		t.Fatalf("manual upload status=%d", code)
	}
	if code := upload("manual.rpgsave", []byte("stale"), 0); code != 409 {
		t.Fatalf("stale upload status=%d", code)
	}

	// CLI syncs local -> cloud, pulls cloud-only files, and respects conflicts.
	dir := testTempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "file1.rpgsave"), []byte("local-save-1"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"-server", srv.URL, "-token", tok.Token, "-game", env.game.Key, "-dir", dir}
	if code := synccli.Run(args); code != 0 {
		t.Fatalf("cli sync exit=%d", code)
	}
	sf, err := env.store.GetSaveFileByName(1, env.game.ID, "file1.rpgsave")
	if err != nil || string(sf.Data) != "local-save-1" {
		t.Fatalf("uploaded save = %q err=%v", sf.Data, err)
	}

	// Cloud-only change is downloaded to the local folder.
	if _, err := env.store.PutSaveFile(1, env.game.ID, "cloud.rpgsave", []byte("from-cloud"), sha256hex("from-cloud"), 0, "game", 5); err != nil {
		t.Fatal(err)
	}
	if code := synccli.Run(args); code != 0 {
		t.Fatalf("cli pull exit=%d", code)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "cloud.rpgsave")); err != nil || string(data) != "from-cloud" {
		t.Fatalf("downloaded save = %q err=%v", data, err)
	}

	// Divergent local/cloud copy is reported as a conflict unless -prefer is set.
	if err := os.WriteFile(filepath.Join(dir, "file1.rpgsave"), []byte("local-changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutSaveFile(1, env.game.ID, "file1.rpgsave", []byte("cloud-changed"), sha256hex("cloud-changed"), sf.Version, "game", 5); err != nil {
		t.Fatal(err)
	}
	if code := synccli.Run(args); code != 1 {
		t.Fatalf("conflicting sync exit=%d, want 1", code)
	}
	if code := synccli.Run(append(args, "-prefer", "local")); code != 0 {
		t.Fatalf("prefer local sync exit=%d", code)
	}
	sf, err = env.store.GetSaveFileByName(1, env.game.ID, "file1.rpgsave")
	if err != nil || string(sf.Data) != "local-changed" {
		t.Fatalf("prefer-local result = %q err=%v", sf.Data, err)
	}
}
