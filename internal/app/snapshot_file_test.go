package app

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestSnapshotFileListDownloadAndRestore(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()

	// Two active save files, then a snapshot.
	dataA := []byte("slot-a-original")
	dataB := []byte("slot-b-stays")
	shaA := sha256hex(string(dataA))
	shaB := sha256hex(string(dataB))
	if _, err := env.store.PutSaveFile(1, env.game.ID, "file1.rpgsave", dataA, shaA, 0, "game", 5); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutSaveFile(1, env.game.ID, "file2.rpgsave", dataB, shaB, 0, "game", 5); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots",
		jsonBody(t, map[string]any{"name": "before-edit"}), cookie, headers)
	if res.StatusCode != 201 {
		t.Fatalf("create snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	_ = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	sid := created.Snapshot.ID

	// Change slot A after the snapshot.
	dataA2 := []byte("slot-a-changed")
	if _, err := env.store.PutSaveFile(1, env.game.ID, "file1.rpgsave", dataA2, sha256hex(string(dataA2)), 1, "game", 5); err != nil {
		t.Fatal(err)
	}

	// List snapshot files.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots/"+jsonNumber(sid)+"/files", nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list snapshot files status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var listed struct {
		Files []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"files"`
	}
	_ = json.NewDecoder(res.Body).Decode(&listed)
	res.Body.Close()
	if len(listed.Files) != 2 || listed.Files[0].Name != "file1.rpgsave" || listed.Files[0].Size != int64(len(dataA)) {
		t.Fatalf("unexpected snapshot files: %+v", listed.Files)
	}

	// Download one file from the snapshot.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots/"+jsonNumber(sid)+"/file?name=file1.rpgsave", nil, cookie, nil)
	if res.StatusCode != 200 || readBody(t, res) != string(dataA) {
		t.Fatalf("download snapshot file status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Restore only slot A; slot B remains active and unchanged.
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots/"+jsonNumber(sid)+"/restore-file",
		jsonBody(t, map[string]string{"name": "file1.rpgsave"}), cookie, headers)
	if res.StatusCode != 200 {
		t.Fatalf("restore snapshot file status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var restored struct {
		Restored bool  `json:"restored"`
		Version  int64 `json:"version"`
	}
	_ = json.NewDecoder(res.Body).Decode(&restored)
	res.Body.Close()
	if !restored.Restored || restored.Version != 3 {
		t.Fatalf("unexpected restore response: %+v", restored)
	}
	metas, err := env.store.ListSaveMetas(1, env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]byte{}
	for _, m := range metas {
		if m.Deleted {
			continue
		}
		if sf, err := env.store.GetSaveFileByName(1, env.game.ID, m.Name); err == nil {
			got[m.Name] = sf.Data
		}
	}
	if string(got["file1.rpgsave"]) != string(dataA) || string(got["file2.rpgsave"]) != string(dataB) {
		t.Fatalf("unexpected restored files: %q / %q", got["file1.rpgsave"], got["file2.rpgsave"])
	}

	// Missing snapshot file returns 404.
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots/"+jsonNumber(sid)+"/restore-file",
		jsonBody(t, map[string]string{"name": "missing.rpgsave"}), cookie, headers)
	if res.StatusCode != 404 {
		t.Fatalf("missing snapshot file status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

func TestPerGameSnapshotLimit(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	data := []byte("slot")
	if _, err := env.store.PutSaveFile(1, env.game.ID, "file1.rpgsave", data, sha256hex(string(data)), 0, "game", 5); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPatch, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/compat",
		jsonBody(t, map[string]any{"snapshot_limit": 1}), cookie, headers)
	if res.StatusCode != 200 {
		t.Fatalf("set snapshot limit status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots",
		jsonBody(t, map[string]any{"name": "first"}), cookie, headers)
	if res.StatusCode != 201 {
		t.Fatalf("first snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots",
		jsonBody(t, map[string]any{"name": "second"}), cookie, headers)
	if res.StatusCode != 409 {
		t.Fatalf("second snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}
