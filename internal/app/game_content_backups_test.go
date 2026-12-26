package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestGameContentBackupStoreAndRollbackValidation(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	g := env.game
	dir := gameContentBackupDir(env.cfg.DataDir, g.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Insert more than the keep limit and verify pruning removes old rows/files.
	for i := 0; i < gameContentBackupKeep+2; i++ {
		name := "backup-" + jsonNumber(int64(i)) + ".rmopk"
		if err := os.WriteFile(filepath.Join(dir, name), []byte("pack"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.InsertGameContentBackup(GameContentBackup{
			GameID: g.ID, StorageKind: storageKindPack(), RootPath: "/old/" + name,
			WebRoot: "/old/" + name + "/www", WebPrefix: "www", File: name, Size: 4, CreatedAt: 100 + int64(i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	env.store.PruneGameContentBackups(env.cfg.DataDir, g.ID, gameContentBackupKeep)
	backups, err := env.store.ListGameContentBackups(g.ID)
	if err != nil || len(backups) != gameContentBackupKeep {
		t.Fatalf("backups after prune = %d err=%v", len(backups), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "backup-0.rmopk")); !os.IsNotExist(err) {
		t.Fatalf("old backup file was not pruned")
	}

	// GET content exposes backups; rollback validates the backup id and file.
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/content", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("GET content status=%d", res.StatusCode)
	}
	var content struct {
		Backups []GameContentBackup `json:"backups"`
	}
	mustJSON(t, res, &content)
	if len(content.Backups) != gameContentBackupKeep {
		t.Fatalf("content backups = %+v", content.Backups)
	}
	path := "/api/v1/admin/games/" + jsonNumber(g.ID) + "/content/rollback"
	res = env.request(http.MethodPost, "localhost", path, jsonBody(t, map[string]any{"backup_id": 999999}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("missing backup status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", path, jsonBody(t, map[string]any{"backup_id": 0}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("invalid backup id status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	latest := content.Backups[0]
	stored, ok, err := env.store.GetGameContentBackup(g.ID, latest.ID)
	if err != nil || !ok {
		t.Fatalf("get backup = %+v ok=%v err=%v", stored, ok, err)
	}
	_ = os.Remove(filepath.Join(dir, filepath.Base(stored.File)))
	res = env.request(http.MethodPost, "localhost", path, jsonBody(t, map[string]any{"backup_id": latest.ID}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("missing backup file status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Deleting the game removes backups too.
	if err := env.store.DeleteGame(g.ID); err != nil {
		t.Fatal(err)
	}
	if items, _ := env.store.ListGameContentBackups(g.ID); len(items) != 0 {
		t.Fatalf("backups after delete = %d", len(items))
	}
}
