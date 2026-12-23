package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

var extraJSONHeaders = map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}

func mustJSON(t *testing.T, res *http.Response, out any) {
	t.Helper()
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}
}

func TestLogoutFavoriteAndSessionEndpoints(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	gamePath := "/api/v1/games/" + jsonNumber(env.game.ID)

	// Unauthenticated and invalid method/CSRF requests are rejected.
	res := env.request(http.MethodPost, "localhost", gamePath+"/favorite", nil, nil, extraJSONHeaders)
	if res.StatusCode != 401 {
		t.Fatalf("favorite unauth status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", gamePath+"/favorite", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 405 {
		t.Fatalf("favorite GET status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", gamePath+"/favorite", nil, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://evil.example"})
	if res.StatusCode != 403 {
		t.Fatalf("favorite cross-origin status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/999999/favorite", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("favorite missing game status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Toggle on and off, verifying persisted state.
	for _, want := range []bool{true, false} {
		res = env.request(http.MethodPost, "localhost", gamePath+"/favorite", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 200 {
			t.Fatalf("favorite toggle status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Favorite bool `json:"favorite"`
		}
		mustJSON(t, res, &out)
		if out.Favorite != want {
			t.Fatalf("favorite = %v, want %v", out.Favorite, want)
		}
	}
	state, err := env.store.GetUserGameState(admin.ID, env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Favorite || state.PlayCount != 0 {
		t.Fatalf("user game state = %+v", state)
	}
	states, err := env.store.MapUserGameStates(admin.ID)
	if err != nil || len(states) != 1 {
		t.Fatalf("MapUserGameStates = %+v err=%v", states, err)
	}

	// Session management endpoints.
	res = env.request(http.MethodGet, "localhost", "/api/v1/me/sessions", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list sessions status=%d", res.StatusCode)
	}
	var sessions struct {
		Sessions []ManagerSession `json:"sessions"`
	}
	mustJSON(t, res, &sessions)
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].ID == "" || !sessions.Sessions[0].Current {
		t.Fatalf("sessions = %+v", sessions.Sessions)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/me/sessions/does-not-exist", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("delete missing session status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// The current device must use logout instead of deleting its own session.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/me/sessions/"+sessions.Sessions[0].ID, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("delete current session status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Sign in on a second device and revoke that session by public ID.
	loginRes := env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "admin", "password": "password123"}), nil, extraJSONHeaders)
	if loginRes.StatusCode != 200 {
		t.Fatalf("re-login status=%d body=%s", loginRes.StatusCode, readBody(t, loginRes))
	}
	otherCookie := findCookie(loginRes.Cookies(), sessionCookie)
	loginRes.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/me/sessions", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list sessions status=%d", res.StatusCode)
	}
	mustJSON(t, res, &sessions)
	var otherID string
	for _, s := range sessions.Sessions {
		if !s.Current {
			otherID = s.ID
		}
	}
	if len(sessions.Sessions) != 2 || otherID == "" {
		t.Fatalf("sessions after second login = %+v", sessions.Sessions)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/me/sessions/"+otherID, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("delete other session status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{otherCookie}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("revoked device status=%d", res.StatusCode)
	}
	res.Body.Close()
	cookie := env.cookie

	res = env.request(http.MethodGet, "localhost", "/api/v1/logout", nil, []*http.Cookie{cookie}, nil)
	if res.StatusCode != 405 {
		t.Fatalf("logout GET status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/logout", nil, []*http.Cookie{cookie},
		map[string]string{"Origin": "http://evil.example"})
	if res.StatusCode != 403 {
		t.Fatalf("logout cross-origin status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/logout", nil, []*http.Cookie{cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("logout status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{cookie}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("me after logout status=%d", res.StatusCode)
	}
	res.Body.Close()
	// Logout without a session still succeeds.
	res = env.request(http.MethodPost, "localhost", "/api/v1/logout", nil, nil, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("anonymous logout status=%d", res.StatusCode)
	}
	res.Body.Close()

	if err := env.store.DeleteSession("nonexistent-token-hash"); err != nil {
		t.Fatalf("DeleteSession missing = %v", err)
	}
	if _, err := env.store.CountUsers(); err != nil {
		t.Fatalf("CountUsers = %v", err)
	}
	usage, err := env.store.UserUsage()
	if err != nil || len(usage) != 0 {
		t.Fatalf("UserUsage = %+v err=%v", usage, err)
	}
}

func TestAdminBatchGamesAndRuntimeConfig(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	batchPath := "/api/v1/admin/games/batch"
	postBatch := func(body any) *http.Response {
		return env.request(http.MethodPost, "localhost", batchPath, jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}

	res := postBatch(map[string]any{"ids": []int64{}, "enabled": true})
	if res.StatusCode != 400 {
		t.Fatalf("empty ids status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = postBatch(map[string]any{"ids": []int64{env.game.ID}})
	if res.StatusCode != 400 {
		t.Fatalf("no-op batch status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = postBatch(map[string]any{"ids": []int64{env.game.ID}, "tags_add": "a,b,c,d,e,f,g,h,i,j,k,l,m,n,o,p,q,r,s,t,u"})
	if res.StatusCode != 400 {
		t.Fatalf("too many tags status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = postBatch(map[string]any{"ids": []int64{99999}, "enabled": false})
	if res.StatusCode != 404 {
		t.Fatalf("missing games batch status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = postBatch(map[string]any{"ids": []int64{env.game.ID}, "tags_add": strings.Repeat("a", 195) + "," + strings.Repeat("b", 10)})
	if res.StatusCode != 400 {
		t.Fatalf("long tag status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", batchPath, []byte("{bad"), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("invalid JSON batch status=%d", res.StatusCode)
	}
	res.Body.Close()

	res = postBatch(map[string]any{
		"ids": []int64{env.game.ID, env.game.ID, 99999}, "enabled": false,
		"tags_add": "RPG, 动作", "tags_remove": "fantasy",
	})
	if res.StatusCode != 200 {
		t.Fatalf("batch update status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var updated struct {
		Updated int `json:"updated"`
	}
	mustJSON(t, res, &updated)
	if updated.Updated != 1 {
		t.Fatalf("updated = %d", updated.Updated)
	}
	g, _ := env.store.GetGame(env.game.ID)
	if g.Enabled || g.Tags != "RPG, 动作" {
		t.Fatalf("game after batch = %+v", g)
	}
	res = postBatch(map[string]any{"ids": []int64{env.game.ID}, "enabled": true, "clear_tags": true})
	if res.StatusCode != 200 {
		t.Fatalf("clear tags status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	g, _ = env.store.GetGame(env.game.ID)
	if !g.Enabled || g.Tags != "" {
		t.Fatalf("game after clear = %+v", g)
	}

	// Runtime compatibility config endpoints.
	compatPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/compat"
	res = env.request(http.MethodPost, "localhost", compatPath, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 405 {
		t.Fatalf("compat POST status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", compatPath, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("compat GET status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var compat struct {
		Missing []CompatMissingModule `json:"missing_modules"`
		Config  RuntimeConfig         `json:"runtime_config"`
	}
	mustJSON(t, res, &compat)
	if len(compat.Missing) != 0 || compat.Config.DisableCheat {
		t.Fatalf("compat = %+v", compat)
	}
	res = env.request(http.MethodPatch, "localhost", compatPath, jsonBody(t, map[string]any{"disable_cheat": true}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("compat PATCH status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var patched struct {
		RuntimeConfig RuntimeConfig `json:"runtime_config"`
	}
	mustJSON(t, res, &patched)
	if !patched.RuntimeConfig.DisableCheat {
		t.Fatal("compat PATCH did not persist")
	}
	// Add a matching diagnostic and verify summary extraction.
	env.store.AddEvent(env.game.ID, &admin.ID, "warn", "不支持的 Node 模块：`vm`（已使用空实现兜底）")
	env.store.AddEvent(env.game.ID, &admin.ID, "info", "unrelated")
	modules, err := env.store.CompatSummary(env.game.ID)
	if err != nil || len(modules) != 1 || modules[0].Module != "vm" || modules[0].Count != 1 {
		t.Fatalf("CompatSummary = %+v err=%v", modules, err)
	}
	res = env.request(http.MethodPatch, "localhost", compatPath, []byte("{bad"), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("compat invalid JSON status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Direct store helpers used by admin views.
	if err := env.store.UpdateGameWebRootMeta(env.game.ID, env.game.WebRoot, "{}"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.UpdateGameScanMeta(env.game.ID, env.game.WebRoot, "", "{}"); err != nil {
		t.Fatal(err)
	}
	allowed, err := env.store.AllowedGameIDs(admin.ID)
	if err != nil || len(allowed) != 0 {
		t.Fatalf("AllowedGameIDs = %+v err=%v", allowed, err)
	}
	if err := env.store.DeleteAllSaves(admin.ID, env.game.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSaveDiffAndOverviewHelpers(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, content string) SaveFile {
		t.Helper()
		data := []byte(content)
		if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, name, data, sha256bytes(data), "game", 3); err != nil {
			t.Fatal(err)
		}
		f, err := env.store.GetSaveFileByName(admin.ID, env.game.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	fileA := put("file1.rpgsave", "first")
	put("unchanged.rpgsave", "same")
	snap1, err := env.store.CreateSnapshot(admin.ID, env.game.ID, "snap1", "first", 20)
	if err != nil {
		t.Fatal(err)
	}
	fileA = put("file1.rpgsave", "second")
	fileB := put("file2.rpgsave", "added")
	snap2, err := env.store.CreateSnapshot(admin.ID, env.game.ID, "snap2", "second", 20)
	if err != nil {
		t.Fatal(err)
	}

	// Snapshot metadata/file helpers.
	metas, err := env.store.GetSnapshotEntriesMeta(snap2.ID)
	if err != nil || len(metas) != 3 {
		t.Fatalf("GetSnapshotEntriesMeta = %+v err=%v", metas, err)
	}
	data, err := env.store.GetSnapshotFileData(snap2.ID, "file2.rpgsave", sha256bytes([]byte("added")))
	if err != nil || string(data) != "added" {
		t.Fatalf("GetSnapshotFileData = %q err=%v", data, err)
	}
	if _, err := env.store.GetSnapshotFileData(snap2.ID, "missing.rpgsave", "nope"); err != errNotFound {
		t.Fatalf("missing snapshot data err=%v", err)
	}

	diffPath := "/api/v1/games/" + jsonNumber(env.game.ID) + "/snapshots/diff"
	check := func(target string, want int) *http.Response {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", target, nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != want {
			t.Fatalf("GET %s status=%d want %d body=%s", target, res.StatusCode, want, readBody(t, res))
		}
		return res
	}
	check(diffPath, 400).Body.Close()
	check(diffPath+"?from=bad&to=1", 400).Body.Close()
	check(diffPath+"?from=99999&to="+jsonNumber(snap2.ID), 404).Body.Close()
	check(diffPath+"?from="+jsonNumber(snap1.ID)+"&to=99999", 404).Body.Close()

	res := check(diffPath+"?from="+jsonNumber(snap1.ID)+"&to="+jsonNumber(snap2.ID), 200)
	var diffResp struct {
		From  map[string]any  `json:"from"`
		To    map[string]any  `json:"to"`
		Files []SaveDiffEntry `json:"files"`
		Stats SaveDiffStats   `json:"stats"`
	}
	mustJSON(t, res, &diffResp)
	if diffResp.Stats.Changed != 1 || diffResp.Stats.Added != 1 || diffResp.Stats.Unchanged != 1 {
		t.Fatalf("diff stats = %+v files=%+v", diffResp.Stats, diffResp.Files)
	}
	if diffResp.Files[0].Status != "changed" || diffResp.Files[len(diffResp.Files)-1].Status != "unchanged" {
		t.Fatalf("diff ordering = %+v", diffResp.Files)
	}
	res = check(diffPath+"?from="+jsonNumber(snap2.ID)+"&to="+jsonNumber(snap2.ID), 200)
	mustJSON(t, res, &diffResp)
	if diffResp.Stats.Unchanged != 3 || diffResp.Stats.Changed != 0 {
		t.Fatalf("self diff stats = %+v", diffResp.Stats)
	}
	res = check(diffPath+"?from=abc&to=def", 400)
	res.Body.Close()

	revDiffPath := "/api/v1/games/" + jsonNumber(env.game.ID) + "/saves/" + jsonNumber(fileA.ID) + "/diff"
	check(revDiffPath+"?from=bad&to=2", 400).Body.Close()
	check(revDiffPath+"?from=1&to=bad", 400).Body.Close()
	check(revDiffPath+"?from=99&to=99", 404).Body.Close()
	res = check(revDiffPath+"?from=1&to=2", 200)
	mustJSON(t, res, &diffResp)
	if diffResp.Stats.Changed != 1 {
		t.Fatalf("revision diff stats = %+v", diffResp.Stats)
	}
	// Omitted versions default to the latest two revisions.
	res = check(revDiffPath, 200)
	mustJSON(t, res, &diffResp)
	if diffResp.Stats.Changed != 1 {
		t.Fatalf("quick revision diff stats = %+v", diffResp.Stats)
	}
	// A file with only one revision cannot quick-compare.
	revDiffB := "/api/v1/games/" + jsonNumber(env.game.ID) + "/saves/" + jsonNumber(fileB.ID) + "/diff"
	check(revDiffB, 400).Body.Close()
	res = check(revDiffB+"?from=1&to=1", 200)
	mustJSON(t, res, &diffResp)
	if diffResp.Stats.Unchanged != 1 {
		t.Fatalf("same revision diff = %+v", diffResp.Stats)
	}

	// Pure diff helpers cover added/removed/changed/unchanged branches and
	// summary passthrough.
	slot := func(n int) *int { return &n }
	from := map[string]saveVersionSide{
		"gone.rpgsave": {Name: "gone.rpgsave", Size: 1, SHA256: "gone", Summary: &SaveSummary{Kind: "slot", Slot: slot(1)}},
		"file.rpgsave": {Name: "file.rpgsave", Size: 2, SHA256: "one", HasData: true, Data: []byte("x")},
	}
	to := map[string]saveVersionSide{
		"file.rpgsave": {Name: "file.rpgsave", Size: 2, SHA256: "two", Summary: &SaveSummary{Kind: "slot", Slot: slot(2)}},
		"new.rpgsave":  {Name: "new.rpgsave", Size: 3, SHA256: "new"},
	}
	entries, stats := diffSaveSets(env.game, env.app, from, to)
	if stats.Added != 1 || stats.Removed != 1 || stats.Changed != 1 || len(entries) != 3 {
		t.Fatalf("diffSaveSets stats=%+v entries=%+v", stats, entries)
	}
	if got := env.app.summarizeVersion(env.game, saveVersionSide{Name: "x.rpgsave"}); got != nil {
		t.Fatalf("summarizeVersion no data = %+v", got)
	}
	if got := env.app.summarizeVersion(env.game, saveVersionSide{Name: "x.rpgsave", HasData: true, Data: []byte("not decoded")}); got != nil && !got.Unparsed {
		t.Fatalf("summarizeVersion unparsed = %+v", got)
	}
}
