package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type gameSourcesTestResponse struct {
	Sources []GameSourceView `json:"sources"`
	Source  GameSourceView   `json:"source"`
	Game    Game             `json:"game"`
}

func listGameSourcesForTest(t *testing.T, env *testEnv, gameID int64) gameSourcesTestResponse {
	t.Helper()
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(gameID)+"/sources", nil, []*http.Cookie{env.cookie}, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("list sources status=%d body=%s", res.StatusCode, body)
	}
	var out gameSourcesTestResponse
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode sources: %v body=%s", err, body)
	}
	return out
}

func TestGameSourcesAutoRetainAddSelectAndDelete(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	g, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Initial registration records the active location as a source.
	out := listGameSourcesForTest(t, env, g.ID)
	if len(out.Sources) != 1 || !out.Sources[0].Active || out.Sources[0].StorageKind != storageKindLocal() {
		t.Fatalf("initial sources = %+v", out.Sources)
	}
	originalSourceID := out.Sources[0].ID

	// Prepare an alternative copy of the game with distinguishable content.
	altDir := filepath.Join(testTempDir(t), "AltGame")
	copyTestTree(t, env.gameDir, altDir)
	altIndex := filepath.Join(altDir, "www", "index.html")
	if err := os.WriteFile(altIndex, []byte(`<!doctype html><html><head><title>ALT-SOURCE</title></head><body><script src="js/rpg_core.js"></script></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Add the alternative local directory as a source.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources",
		jsonBody(t, map[string]any{"storage_kind": "local", "root_path": altDir, "label": "备用目录"}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("add source status=%d body=%s", res.StatusCode, body)
	}
	var added gameSourcesTestResponse
	if err := json.Unmarshal([]byte(body), &added); err != nil {
		t.Fatalf("decode add source: %v", err)
	}
	if len(added.Sources) != 2 || added.Source.ID == 0 || added.Source.Label != "备用目录" || added.Source.Active {
		t.Fatalf("added source response = %+v", added)
	}
	altSourceID := added.Source.ID

	// Adding the same source again is rejected.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources",
		jsonBody(t, map[string]any{"storage_kind": "local", "root_path": altDir}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 409 || !strings.Contains(body, "该存储源已存在") {
		t.Fatalf("duplicate source status=%d body=%s", res.StatusCode, body)
	}

	// Selecting the alternative source switches the game and serves its files.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources/"+jsonNumber(altSourceID)+"/select", nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("select source status=%d body=%s", res.StatusCode, body)
	}
	var selected gameSourcesTestResponse
	if err := json.Unmarshal([]byte(body), &selected); err != nil {
		t.Fatalf("decode select: %v", err)
	}
	if selected.Game.ID != g.ID {
		t.Fatalf("selected game response = %+v", selected.Game)
	}
	updated, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.RootPath != altDir {
		t.Fatalf("active root_path = %q want %q", updated.RootPath, altDir)
	}
	activeCount := 0
	for _, s := range selected.Sources {
		if s.Active {
			activeCount++
			if s.ID != altSourceID {
				t.Fatalf("active source id=%d want %d", s.ID, altSourceID)
			}
		}
	}
	if activeCount != 1 {
		t.Fatalf("active source count = %d sources=%+v", activeCount, selected.Sources)
	}
	rt := issueRuntimeCookieForTest(t, env, updated)
	res = env.request(http.MethodGet, updated.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	runtimeBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(runtimeBody, "ALT-SOURCE") {
		t.Fatalf("runtime after select status=%d body=%s", res.StatusCode, runtimeBody)
	}

	// Active source cannot be deleted; the inactive source can.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources/"+jsonNumber(altSourceID), nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 409 || !strings.Contains(body, "不能删除当前正在使用的存储源") {
		t.Fatalf("delete active source status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources/"+jsonNumber(originalSourceID), nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 || strings.Contains(body, `"id":`+jsonNumber(originalSourceID)+`,`) {
		t.Fatalf("delete inactive source status=%d body=%s", res.StatusCode, body)
	}

	// Switching back to a previously used source still works through auto-retention.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources/"+jsonNumber(altSourceID)+"/select", nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("re-select status=%d", res.StatusCode)
	}

	// An offline source is rejected without changing the active source.
	missingDir := filepath.Join(testTempDir(t), "MissingGame")
	copyTestTree(t, env.gameDir, missingDir)
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources",
		jsonBody(t, map[string]any{"storage_kind": "local", "root_path": missingDir}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("add missing source status=%d body=%s", res.StatusCode, body)
	}
	var addedMissing gameSourcesTestResponse
	if err := json.Unmarshal([]byte(body), &addedMissing); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(missingDir); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources/"+jsonNumber(addedMissing.Source.ID)+"/select", nil, cookie, headers)
	if res.StatusCode == 200 {
		t.Fatalf("select offline source unexpectedly succeeded")
	}
	res.Body.Close()
	after, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.RootPath != altDir {
		t.Fatalf("offline select changed active source to %q", after.RootPath)
	}
}

func TestGameSourcesRetainedOnStorageSwitch(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	g, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	packPath := filepath.Join(testTempDir(t), "FixtureGame.rmopk")
	if err := env.store.SwitchGameStoragePack(g.ID, packPath, packPath+"!/", ""); err != nil {
		t.Fatal(err)
	}
	updated, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := env.store.ListGameSources(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	activeKey := gameSourceFromGame(updated).SourceKey
	if len(sources) != 2 {
		t.Fatalf("sources after switch = %+v", sources)
	}
	var local, pack *GameSource
	for i := range sources {
		if sources[i].SourceKey == activeKey {
			pack = &sources[i]
		} else {
			local = &sources[i]
		}
	}
	if pack == nil || local == nil {
		t.Fatalf("expected retained local and active pack sources, got %+v", sources)
	}
	if local.RootPath != g.RootPath || pack.StorageKind != storageKindPack() || pack.RootPath != packPath {
		t.Fatalf("unexpected retained sources local=%+v pack=%+v", local, pack)
	}
	// Selecting the retained local source switches back and keeps both rows.
	if _, err := env.store.SelectGameSource(g.ID, local.ID); err != nil {
		t.Fatal(err)
	}
	back, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if back.RootPath != g.RootPath || normalizeStorageKind(back.StorageKind) != storageKindLocal() {
		t.Fatalf("switch back to local failed: %+v", back)
	}
	sources, err = env.store.ListGameSources(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 {
		t.Fatalf("sources after switch back = %+v", sources)
	}
}

func TestGameSourceKeepsBackendInUse(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	g, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(testTempDir(t), "nas")
	altDir := filepath.Join(root, "NASGame")
	copyTestTree(t, env.gameDir, altDir)
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "NAS", "kind": "local", "enabled": true, "root_path": root}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create backend status=%d body=%s", res.StatusCode, body)
	}
	var created struct {
		Backend StorageBackendView `json:"backend"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/sources",
		jsonBody(t, map[string]any{"storage_kind": "local", "storage_backend_id": created.Backend.ID, "root_path": altDir}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("add backend source status=%d", res.StatusCode)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(created.Backend.ID), nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 409 || !strings.Contains(body, "仍有游戏使用该存储后端") {
		t.Fatalf("delete referenced backend status=%d body=%s", res.StatusCode, body)
	}
	count, err := env.store.GameBackendInUse(created.Backend.ID)
	if err != nil || count != 1 {
		t.Fatalf("GameBackendInUse = %d err=%v want 1", count, err)
	}
}
