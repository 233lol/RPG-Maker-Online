package app

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestGamePerGameQuotaAndHistoryKeepOverrides(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)
	compatPath := "/api/v1/admin/games/" + gid + "/compat"
	patch := func(body any) *http.Response {
		return env.request(http.MethodPatch, "localhost", compatPath, jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}
	res := patch(map[string]any{"save_quota_mb": -1})
	if res.StatusCode != 400 {
		t.Fatalf("negative quota status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = patch(map[string]any{"history_keep": -1})
	if res.StatusCode != 400 {
		t.Fatalf("negative history keep status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = patch(map[string]any{"save_quota_mb": 1, "history_keep": 2})
	if res.StatusCode != 200 {
		t.Fatalf("patch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var patched struct {
		RuntimeConfig RuntimeConfig `json:"runtime_config"`
	}
	mustJSON(t, res, &patched)
	if patched.RuntimeConfig.SaveQuotaMB != 1 || patched.RuntimeConfig.HistoryKeep != 2 {
		t.Fatalf("runtime_config = %+v", patched.RuntimeConfig)
	}
	g, _ := env.store.GetGame(env.game.ID)
	if keep := env.app.gameHistoryKeep(g); keep != 2 {
		t.Fatalf("gameHistoryKeep = %d", keep)
	}

	// 600 KiB fits in the 1 MiB per-game quota, a second file does not, and
	// overwriting the first file remains allowed.
	first := strings.Repeat("a", 600<<10)
	second := strings.Repeat("b", 600<<10)
	if _, err := env.store.PutSaveFile(env.appUserID(t), env.game.ID, "file1.rpgsave", []byte(first), sha256bytes([]byte(first)), 0, "game", 2); err != nil {
		t.Fatalf("first save failed: %v", err)
	}
	if _, err := env.store.PutSaveFile(env.appUserID(t), env.game.ID, "file2.rpgsave", []byte(second), sha256bytes([]byte(second)), 0, "game", 2); !errors.Is(err, errQuotaExceeded) {
		t.Fatalf("second save err = %v, want quota exceeded", err)
	}
	meta, err := env.store.PutSaveFile(env.appUserID(t), env.game.ID, "file1.rpgsave", []byte(first+"x"), sha256bytes([]byte(first+"x")), 1, "game", 2)
	if err != nil {
		t.Fatalf("overwrite within quota failed: %v", err)
	}
	// History is trimmed to the per-game keep of 2 revisions.
	currentVersion := meta.Version
	for i := int64(2); i <= 4; i++ {
		next := first + strings.Repeat("x", int(i))
		m, err := env.store.PutSaveFile(env.appUserID(t), env.game.ID, "file1.rpgsave", []byte(next), sha256bytes([]byte(next)), currentVersion, "game", 2)
		if err != nil {
			t.Fatalf("write %d failed: %v", i, err)
		}
		currentVersion = m.Version
	}
	f, err := env.store.GetSaveFileByName(env.appUserID(t), env.game.ID, "file1.rpgsave")
	if err != nil {
		t.Fatal(err)
	}
	revs, err := env.store.ListRevisions(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) > 2 {
		t.Fatalf("history revisions = %d, want <= 2", len(revs))
	}
}

func TestSnapshotRestoreRespectsPerGameHistoryKeep(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	uid := env.appUserID(t)
	gid := env.game.ID
	write := func(data string, base int64) SaveMeta {
		t.Helper()
		m, err := env.store.PutSaveFile(uid, gid, "slot.rpgsave", []byte(data), sha256bytes([]byte(data)), base, "game", 10)
		if err != nil {
			t.Fatalf("write %q: %v", data, err)
		}
		return m
	}
	m1 := write("A", 0)
	snap, err := env.store.CreateSnapshot(uid, gid, "snap", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	m2 := write("B", m1.Version)
	m3 := write("C", m2.Version)
	_ = write("D", m3.Version)
	if err := env.store.UpdateGameRuntimeConfig(gid, `{"history_keep":2}`); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost",
		"/api/v1/games/"+jsonNumber(gid)+"/snapshots/"+jsonNumber(snap.ID)+"/restore",
		nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("snapshot restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	f, err := env.store.GetSaveFileByName(uid, gid, "slot.rpgsave")
	if err != nil {
		t.Fatal(err)
	}
	revs, err := env.store.ListRevisions(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 2 {
		t.Fatalf("revisions after restore = %d, want 2 (per-game history_keep)", len(revs))
	}
}

func TestRuntimeConfigSizeLimitsRejectOverflow(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	if runtimeConfigMBBytes(1<<40) <= 0 {
		t.Fatal("runtimeConfigMBBytes overflowed")
	}
	if runtimeConfigMBBytes(1<<40) != maxRuntimeConfigMB<<20 {
		t.Fatalf("runtimeConfigMBBytes did not clamp: %d", runtimeConfigMBBytes(1<<40))
	}
	huge := int64(8796093022208)
	gid := jsonNumber(env.game.ID)
	res := env.request(http.MethodPatch, "localhost", "/api/v1/admin/games/"+gid+"/compat",
		jsonBody(t, map[string]any{"save_quota_mb": huge}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("huge save_quota_mb status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/games/"+gid+"/compat",
		jsonBody(t, map[string]any{"max_save_mb": huge}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("huge max_save_mb status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/batch",
		jsonBody(t, map[string]any{"ids": []int64{env.game.ID}, "save_quota_mb": huge}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("batch huge save_quota_mb status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

func TestSnapshotRestoreRespectsPerGameQuota(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	uid := env.appUserID(t)
	gid := env.game.ID
	big := strings.Repeat("q", 600<<10)
	m1, err := env.store.PutSaveFile(uid, gid, "slot1.rpgsave", []byte(big), sha256bytes([]byte(big)), 0, "game", 10)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := env.store.PutSaveFile(uid, gid, "slot2.rpgsave", []byte(big), sha256bytes([]byte(big)), 0, "game", 10)
	if err != nil {
		t.Fatal(err)
	}
	_ = m1
	_ = m2
	snap, err := env.store.CreateSnapshot(uid, gid, "big snapshot", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.UpdateGameRuntimeConfig(gid, `{"save_quota_mb":1}`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.store.RestoreSnapshot(uid, gid, snap.ID, 10); !errors.Is(err, errQuotaExceeded) {
		t.Fatalf("restore over per-game quota err = %v, want quota exceeded", err)
	}
	res := env.request(http.MethodPost, "localhost",
		"/api/v1/games/"+jsonNumber(gid)+"/snapshots/"+jsonNumber(snap.ID)+"/restore",
		nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 413 {
		t.Fatalf("restore over per-game quota status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

func (e *testEnv) appUserID(t *testing.T) int64 {
	t.Helper()
	u, err := e.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func TestBatchGameAvailabilityValidationIsAtomicPrefix(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	before, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/batch",
		jsonBody(t, map[string]any{
			"ids": []int64{env.game.ID}, "enabled": false, "tags_add": "should-not-apply",
			"available_from": 200, "available_until": 100,
		}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("invalid availability status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	after, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Enabled != before.Enabled || after.Tags != before.Tags {
		t.Fatalf("partial batch update applied: before=%+v after=%+v", before, after)
	}
}
