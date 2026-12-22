package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func adminJSON(env *testEnv, method, path string, body any) *http.Response {
	return env.request(method, "localhost", "/api/v1"+path, jsonBody(env.t, body), []*http.Cookie{env.cookie}, map[string]string{
		"Content-Type": "application/json", "Origin": "http://localhost",
	})
}

func TestRuntimePrefsRoundtripAndBoot(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	origin := "http://" + host
	jsonHeaders := map[string]string{"Content-Type": "application/json", "Origin": origin}

	res := env.request(http.MethodGet, host, "/_rmo/api/prefs", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("GET prefs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var got struct {
		Prefs   map[string]any `json:"prefs"`
		Version int64          `json:"version"`
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != 0 || len(got.Prefs) != 0 {
		t.Fatalf("initial prefs = %+v", got)
	}

	// Invalid prefs are rejected.
	res = env.request(http.MethodPost, host, "/_rmo/api/prefs", []byte(`{"prefs":[1,2]}`), []*http.Cookie{rt}, jsonHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("invalid prefs status=%d", res.StatusCode)
	}
	res.Body.Close()

	prefsBody := jsonBody(t, map[string]any{"prefs": map[string]any{"layout": "left", "gamepad": false, "touch": "on"}})
	res = env.request(http.MethodPost, host, "/_rmo/api/prefs", prefsBody, []*http.Cookie{rt}, jsonHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("POST prefs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	var saved struct {
		Prefs   map[string]any `json:"prefs"`
		Version int64          `json:"version"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Version != 1 || saved.Prefs["layout"] != "left" || saved.Prefs["gamepad"] != false {
		t.Fatalf("saved prefs = %+v", saved)
	}

	// Boot payload carries the cloud prefs and its version.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("boot.js status=%d", res.StatusCode)
	}
	boot := readBody(t, res)
	if !strings.Contains(boot, `"prefsVersion":1`) || !strings.Contains(boot, `"layout":"left"`) {
		t.Fatalf("boot.js missing prefs: %s", boot)
	}

	// Update bumps the version.
	res = env.request(http.MethodPost, host, "/_rmo/api/prefs", jsonBody(t, map[string]any{"prefs": map[string]any{"layout": "default"}}), []*http.Cookie{rt}, jsonHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("second POST prefs status=%d", res.StatusCode)
	}
	res.Body.Close()
	_, ver, err := env.store.GetRuntimePrefs(1, env.game.ID)
	if err != nil || ver != 2 {
		t.Fatalf("version=%d err=%v, want 2", ver, err)
	}
}

func TestGlobalRuntimePrefsAndBoot(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://" + host}

	res := env.request(http.MethodGet, host, "/_rmo/api/prefs/global", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("GET global prefs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var got struct {
		Prefs   map[string]any `json:"prefs"`
		Version int64          `json:"version"`
	}
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if got.Version != 0 || len(got.Prefs) != 0 {
		t.Fatalf("initial global prefs = %+v", got)
	}

	res = env.request(http.MethodPost, host, "/_rmo/api/prefs/global", []byte(`{"prefs":[1]}`), []*http.Cookie{rt}, headers)
	if res.StatusCode != 400 {
		t.Fatalf("invalid global prefs status=%d", res.StatusCode)
	}
	res.Body.Close()

	globalBody := jsonBody(t, map[string]any{"prefs": map[string]any{"layout": "left", "keys": map[string]any{"a": 67}}})
	res = env.request(http.MethodPost, host, "/_rmo/api/prefs/global", globalBody, []*http.Cookie{rt}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("POST global prefs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Per-game prefs stay empty while the user's global defaults are delivered in boot.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("boot status=%d", res.StatusCode)
	}
	boot := readBody(t, res)
	if !strings.Contains(boot, `"globalPrefsVersion":1`) || !strings.Contains(boot, `"layout":"left"`) {
		t.Fatalf("boot missing global prefs: %s", boot)
	}
	gamePrefs, ver, err := env.store.GetRuntimePrefs(1, env.game.ID)
	if err != nil || ver != 0 || string(gamePrefs) != "{}" {
		t.Fatalf("per-game prefs changed by global save: %s v=%d err=%v", gamePrefs, ver, err)
	}

	// Updating global prefs changes the boot ETag so cached boot.js is refreshed.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	etag := res.Header.Get("ETag")
	res.Body.Close()
	res = env.request(http.MethodPost, host, "/_rmo/api/prefs/global", jsonBody(t, map[string]any{"prefs": map[string]any{"layout": "default"}}), []*http.Cookie{rt}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("second global prefs POST status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, map[string]string{"If-None-Match": etag})
	boot2 := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(boot2, `"globalPrefsVersion":2`) {
		t.Fatalf("boot after global change status=%d body=%s", res.StatusCode, boot2)
	}
}

func TestAdminBatchUsersImportAndSaveBatchDelete(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	// CSV import validates all rows before creating any user.
	res := adminJSON(env, http.MethodPost, "/admin/users/import", map[string]any{"text": "username,password,role,quota_mb\nalice,pass12345,user,1\nadmin,password123,user,0\n"})
	if res.StatusCode != 400 {
		t.Fatalf("import duplicate status=%d", res.StatusCode)
	}
	res.Body.Close()
	users, _ := env.store.ListUsers()
	if len(users) != 1 {
		t.Fatalf("users after failed import=%d, want 1", len(users))
	}

	res = adminJSON(env, http.MethodPost, "/admin/users/import", map[string]any{"text": "username,password,role,quota_mb\nalice,pass12345,user,1\nbob,pass45678,admin,0\n"})
	if res.StatusCode != 201 {
		t.Fatalf("import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	users, _ = env.store.ListUsers()
	if len(users) != 3 {
		t.Fatalf("users after import=%d, want 3", len(users))
	}
	var alice, bob User
	for _, u := range users {
		if u.Username == "alice" {
			alice = u
		}
		if u.Username == "bob" {
			bob = u
		}
	}
	if alice.ID == 0 || alice.Role != "user" || alice.QuotaBytes != 1<<20 || bob.Role != "admin" {
		t.Fatalf("unexpected imported users: %+v %+v", alice, bob)
	}

	res = adminJSON(env, http.MethodPost, "/admin/users/batch", map[string]any{"ids": []int64{alice.ID, bob.ID}, "disabled": true, "quota_bytes": int64(2 << 20), "role": "user"})
	if res.StatusCode != 200 {
		t.Fatalf("batch users status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	alice, _ = env.store.GetUser(alice.ID)
	if !alice.Disabled || alice.QuotaBytes != 2<<20 || alice.Role != "user" {
		t.Fatalf("alice after batch = %+v", alice)
	}

	// Cannot disable or demote the current admin via batch.
	admin, _ := env.store.GetUser(1)
	res = adminJSON(env, http.MethodPost, "/admin/users/batch", map[string]any{"ids": []int64{admin.ID}, "disabled": true})
	if res.StatusCode != 400 {
		t.Fatalf("self disable status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()

	// Batch save delete soft-deletes only the selected active files.
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "file1.rpgsave", []byte("one"), sha256bytes([]byte("one")), "import", 3); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "file2.rpgsave", []byte("two"), sha256bytes([]byte("two")), "import", 3); err != nil {
		t.Fatal(err)
	}
	metas, _ := env.store.ListSaveMetas(admin.ID, env.game.ID)
	if len(metas) != 2 {
		t.Fatalf("saves=%d, want 2", len(metas))
	}
	res = adminJSON(env, http.MethodPost, "/games/"+jsonNumber(env.game.ID)+"/saves/batch-delete", map[string]any{"ids": []int64{metas[0].ID, metas[1].ID}})
	if res.StatusCode != 200 {
		t.Fatalf("batch save delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	var del struct {
		Deleted []string `json:"deleted"`
	}
	if err := json.Unmarshal(raw, &del); err != nil || len(del.Deleted) != 2 {
		t.Fatalf("batch delete result=%s err=%v", string(raw), err)
	}
	metas, _ = env.store.ListSaveMetas(admin.ID, env.game.ID)
	for _, m := range metas {
		if !m.Deleted {
			t.Fatalf("save %s not deleted", m.Name)
		}
	}
}

func TestSnapshotLockAndCompatSummary(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, _ := env.store.GetUser(1)
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "file1.rpgsave", []byte("one"), sha256bytes([]byte("one")), "import", 3); err != nil {
		t.Fatal(err)
	}
	snap, err := env.store.CreateSnapshot(admin.ID, env.game.ID, "locked-snap", "", 5)
	if err != nil {
		t.Fatal(err)
	}
	res := adminJSON(env, http.MethodPatch, "/games/"+jsonNumber(env.game.ID)+"/snapshots/"+jsonNumber(snap.ID), map[string]any{"locked": true, "note": "keep"})
	if res.StatusCode != 200 {
		t.Fatalf("patch snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Locked snapshots refuse deletion unless forced.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots/"+jsonNumber(snap.ID), nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 409 {
		t.Fatalf("delete locked status=%d, want 409", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots/"+jsonNumber(snap.ID)+"?force=1", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("force delete locked status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Compat summary aggregates unsupported module events.
	env.store.AddEvent(env.game.ID, &admin.ID, "warn", "不支持的 Node 模块：fs-extra（已使用空实现兜底）")
	env.store.AddEvent(env.game.ID, &admin.ID, "warn", "不支持的 Node 模块：fs-extra（已使用空实现兜底）")
	env.store.AddEvent(env.game.ID, &admin.ID, "warn", "不支持的 Node 模块：steamworks.js（已使用空实现兜底）")
	res = adminJSON(env, http.MethodGet, "/admin/games/"+jsonNumber(env.game.ID)+"/compat", nil)
	if res.StatusCode != 200 {
		t.Fatalf("compat status=%d", res.StatusCode)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	var compat struct {
		MissingModules []CompatMissingModule `json:"missing_modules"`
	}
	if err := json.Unmarshal(raw, &compat); err != nil {
		t.Fatal(err)
	}
	if len(compat.MissingModules) != 2 || compat.MissingModules[0].Module != "fs-extra" || compat.MissingModules[0].Count != 2 {
		t.Fatalf("compat summary = %+v", compat.MissingModules)
	}
}
