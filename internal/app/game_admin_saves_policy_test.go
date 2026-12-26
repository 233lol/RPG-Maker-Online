package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestAdminSaveRestoreRespectsDisabledSaves(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	u, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	data1 := []byte("first")
	data2 := []byte("second")
	meta1, err := env.store.PutSaveFile(u.ID, env.game.ID, "slot.rpgsave", data1, sha256bytes(data1), 0, "game", 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutSaveFile(u.ID, env.game.ID, "slot.rpgsave", data2, sha256bytes(data2), meta1.Version, "game", 5); err != nil {
		t.Fatal(err)
	}
	f, err := env.store.GetSaveFileByName(u.ID, env.game.ID, "slot.rpgsave")
	if err != nil {
		t.Fatal(err)
	}
	revs, err := env.store.ListRevisions(f.ID)
	if err != nil || len(revs) < 1 {
		t.Fatalf("revisions=%d err=%v", len(revs), err)
	}
	restorePath := fmt.Sprintf("/api/v1/admin/users/%d/games/%d/saves/%d/restore", u.ID, env.game.ID, f.ID)

	// Disable saving for the game via the compat endpoint.
	res := env.request(http.MethodPatch, "localhost", fmt.Sprintf("/api/v1/admin/games/%d/compat", env.game.ID),
		jsonBody(t, map[string]any{"disable_saves": true}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("patch compat status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	wantVersion := revs[0].Version
	for _, rev := range revs {
		if rev.Version < wantVersion {
			wantVersion = rev.Version
		}
	}
	body, _ := json.Marshal(map[string]any{"version": wantVersion})
	res = env.request(http.MethodPost, "localhost", restorePath, body, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 403 {
		t.Fatalf("admin restore while disabled status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	cur, _ := env.store.GetSaveFileByName(u.ID, env.game.ID, "slot.rpgsave")
	if !bytes.Equal(cur.Data, data2) {
		t.Fatalf("save changed while disabled")
	}

	// Re-enable and restore succeeds.
	res = env.request(http.MethodPatch, "localhost", fmt.Sprintf("/api/v1/admin/games/%d/compat", env.game.ID),
		jsonBody(t, map[string]any{"disable_saves": false}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("re-enable status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", restorePath, body, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("admin restore after enable status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	cur, _ = env.store.GetSaveFileByName(u.ID, env.game.ID, "slot.rpgsave")
	if !bytes.Equal(cur.Data, data1) {
		t.Fatalf("restored data mismatch: %q", cur.Data)
	}
}
