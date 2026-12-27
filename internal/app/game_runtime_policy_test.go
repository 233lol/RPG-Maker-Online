package app

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

func TestGameRuntimePolicyDisableSavesBlocksAllSaveMutations(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	u, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	first := []byte("first")
	second := []byte("second")
	m1, err := env.store.PutSaveFile(u.ID, env.game.ID, "slot.rpgsave", first, sha256bytes(first), 0, "game", 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutSaveFile(u.ID, env.game.ID, "slot.rpgsave", second, sha256bytes(second), m1.Version, "game", 5); err != nil {
		t.Fatal(err)
	}
	f, err := env.store.GetSaveFileByName(u.ID, env.game.ID, "slot.rpgsave")
	if err != nil {
		t.Fatal(err)
	}
	gid := jsonNumber(env.game.ID)
	sid := jsonNumber(f.ID)
	uid := jsonNumber(u.ID)
	res := env.request(http.MethodPatch, "localhost", "/api/v1/admin/games/"+gid+"/compat",
		jsonBody(t, map[string]any{"disable_saves": true}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("disable saves status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	checks := []struct {
		name   string
		method string
		host   string
		path   string
		body   []byte
		cookie []*http.Cookie
		header map[string]string
	}{
		{"runtime delete", http.MethodDelete, host, "/_rmo/api/files/slot.rpgsave", nil, []*http.Cookie{rt}, map[string]string{"X-RMO-Base-Version": jsonNumber(f.Version)}},
		{"manager delete", http.MethodDelete, "localhost", "/api/v1/games/" + gid + "/saves/" + sid, nil, []*http.Cookie{env.cookie}, extraJSONHeaders},
		{"manager restore", http.MethodPost, "localhost", "/api/v1/games/" + gid + "/saves/" + sid + "/restore", jsonBody(t, map[string]any{"version": 1}), []*http.Cookie{env.cookie}, extraJSONHeaders},
		{"manager batch delete", http.MethodPost, "localhost", "/api/v1/games/" + gid + "/saves/batch-delete", jsonBody(t, map[string]any{"ids": []int64{f.ID}}), []*http.Cookie{env.cookie}, extraJSONHeaders},
		{"admin delete", http.MethodDelete, "localhost", "/api/v1/admin/users/" + uid + "/games/" + gid + "/saves/" + sid, nil, []*http.Cookie{env.cookie}, extraJSONHeaders},
		{"admin batch delete", http.MethodPost, "localhost", "/api/v1/admin/users/" + uid + "/games/" + gid + "/saves/batch-delete", jsonBody(t, map[string]any{"ids": []int64{f.ID}}), []*http.Cookie{env.cookie}, extraJSONHeaders},
	}
	for _, tc := range checks {
		res := env.request(tc.method, tc.host, tc.path, tc.body, tc.cookie, tc.header)
		body := readBody(t, res)
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("%s status=%d body=%s, want 403", tc.name, res.StatusCode, body)
		}
	}
	cur, err := env.store.GetSaveFileByName(u.ID, env.game.ID, "slot.rpgsave")
	if err != nil {
		t.Fatal(err)
	}
	if cur.Deleted || cur.Version != f.Version || !bytes.Equal(cur.Data, second) {
		t.Fatalf("save changed while disabled: deleted=%t version=%d data=%q", cur.Deleted, cur.Version, cur.Data)
	}
}

func TestGameRuntimePolicyDisableSavesAndMaxSaveOverride(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)
	compatPath := "/api/v1/admin/games/" + gid + "/compat"
	patch := func(body any) *http.Response {
		return env.request(http.MethodPatch, "localhost", compatPath, jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}

	// Negative limit is rejected.
	res := patch(map[string]any{"max_save_mb": -1})
	if res.StatusCode != 400 {
		t.Fatalf("negative limit status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	res = patch(map[string]any{"disable_saves": true, "max_save_mb": 1})
	if res.StatusCode != 200 {
		t.Fatalf("patch runtime config status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var patched struct {
		RuntimeConfig RuntimeConfig `json:"runtime_config"`
	}
	mustJSON(t, res, &patched)
	if !patched.RuntimeConfig.DisableSaves || patched.RuntimeConfig.MaxSaveMB != 1 {
		t.Fatalf("runtime_config = %+v", patched.RuntimeConfig)
	}
	g, _ := env.store.GetGame(env.game.ID)
	if !env.app.gameSavesDisabled(g) {
		t.Fatalf("gameSavesDisabled = false")
	}
	if limit := env.app.gameMaxSaveBytes(g); limit != 1<<20 {
		t.Fatalf("gameMaxSaveBytes = %d", limit)
	}

	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("boot.js status=%d", res.StatusCode)
	}
	etagDisabled := res.Header.Get("ETag")
	boot := readBody(t, res)
	if !strings.Contains(boot, `"maxSaveBytes":1048576`) || !strings.Contains(boot, `"savesDisabled":true`) {
		t.Fatalf("boot.js missing policy fields: %s", boot)
	}

	// Runtime save writes are rejected while saves are disabled.
	res = env.request(http.MethodPut, host, "/_rmo/api/files/blocked.rpgsave", []byte("data"), []*http.Cookie{rt}, map[string]string{
		"X-RMO-Base-Version": "0",
	})
	if res.StatusCode != 403 {
		t.Fatalf("disabled save put status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Manager save import is rejected as well.
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+gid+"/saves", []byte{}, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("disabled import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Re-enable saves and verify the boot ETag changes and the size cap applies.
	res = patch(map[string]any{"disable_saves": false, "max_save_mb": 1})
	if res.StatusCode != 200 {
		t.Fatalf("re-enable status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("boot.js status=%d", res.StatusCode)
	}
	if etagDisabled == "" || res.Header.Get("ETag") == etagDisabled {
		t.Fatalf("boot ETag did not change after runtime config update")
	}
	boot = readBody(t, res)
	if strings.Contains(boot, `"savesDisabled":true`) {
		t.Fatalf("boot.js still reports saves disabled: %s", boot)
	}
	res = env.request(http.MethodPut, host, "/_rmo/api/files/big.rpgsave", bytes.Repeat([]byte("x"), (1<<20)+1), []*http.Cookie{rt}, map[string]string{
		"X-RMO-Base-Version": "0",
	})
	if res.StatusCode != 413 {
		t.Fatalf("oversized save status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPut, host, "/_rmo/api/files/small.rpgsave", []byte("ok"), []*http.Cookie{rt}, map[string]string{
		"X-RMO-Base-Version": "0",
	})
	if res.StatusCode != 200 {
		t.Fatalf("allowed save status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}
