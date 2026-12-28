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

func TestGameContentVersionMetaLockDeleteAndBackupDelete(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	g := env.game
	v1, err := env.store.InsertGameContentVersion(GameContentVersion{
		GameID: g.ID, Fingerprint: "fp-one", Engine: "mv", Version: "1.0", FileCount: 1, TotalBytes: 10,
		Files: []GameContentFile{{Path: "www/data/System.json", Size: 10, SHA256: "aaa"}}, Reason: "baseline",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.InsertGameContentVersion(GameContentVersion{
		GameID: g.ID, Fingerprint: "fp-two", Engine: "mv", Version: "2.0", FileCount: 1, TotalBytes: 20,
		Files: []GameContentFile{{Path: "www/data/System.json", Size: 20, SHA256: "bbb"}}, Reason: "update",
	}); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/admin/games/" + jsonNumber(g.ID) + "/content/versions/" + jsonNumber(v1.ID)
	res := env.request(http.MethodPatch, "localhost", base, jsonBody(t, map[string]any{"note": "stable release", "locked": true}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("patch meta status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var patched struct {
		Version GameContentVersion `json:"version"`
	}
	mustJSON(t, res, &patched)
	if patched.Version.Note != "stable release" || !patched.Version.Locked {
		t.Fatalf("patched version = %+v", patched.Version)
	}
	res = env.request(http.MethodDelete, "localhost", base, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("delete locked status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPatch, "localhost", base, jsonBody(t, map[string]any{"locked": false}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("unlock status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", base, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("delete unlocked status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	versions, _ := env.store.ListGameContentVersions(g.ID, 0)
	if len(versions) != 1 || versions[0].Fingerprint != "fp-two" {
		t.Fatalf("versions after delete = %+v", versions)
	}

	dir := gameContentBackupDir(env.cfg.DataDir, g.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := "meta-backup.rmopk"
	if err := os.WriteFile(filepath.Join(dir, file), []byte("pack"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := env.store.InsertGameContentBackup(GameContentBackup{
		GameID: g.ID, StorageKind: storageKindPack(), RootPath: "/old/" + file, WebRoot: "/old/" + file,
		File: file, Size: 4, SourceVersion: "1.0", SourceFingerprint: "fp-one", Note: "old build",
	})
	if err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/content", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("get content status=%d", res.StatusCode)
	}
	var content struct {
		Backups []GameContentBackup `json:"backups"`
	}
	mustJSON(t, res, &content)
	if len(content.Backups) != 1 || content.Backups[0].SourceVersion != "1.0" || content.Backups[0].SourceFingerprint != "fp-one" {
		t.Fatalf("backup metadata = %+v", content.Backups)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/content/backups/"+jsonNumber(b.ID), nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("delete backup status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if items, _ := env.store.ListGameContentBackups(g.ID); len(items) != 0 {
		t.Fatalf("backups after delete = %+v", items)
	}
	if _, err := os.Stat(filepath.Join(dir, file)); !os.IsNotExist(err) {
		t.Fatalf("backup file still exists after delete")
	}
}

func TestBackupReplacedArchiveNamesDoNotCollideWithinSecond(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	root := t.TempDir()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "primary", "kind": "local", "enabled": true, "root_path": root}),
		[]*http.Cookie{env.cookie}, jsonHeaders())
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/primary",
		jsonBody(t, map[string]any{"backend_id": backend.ID}), []*http.Cookie{env.cookie}, jsonHeaders())
	if res.StatusCode != 200 {
		t.Fatalf("set primary status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	oldRel := "packgame.rmopk"
	oldPath := filepath.Join(root, oldRel)
	if err := os.WriteFile(oldPath, []byte("OLD-PACK"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := Game{ID: env.game.ID, Key: "packgame", StorageKind: storageKindPack(), RootPath: oldPath, BackendID: backend.ID}
	env.app.backupReplacedArchive(g, oldRel)
	env.app.backupReplacedArchive(g, oldRel)
	backups, err := env.store.ListGameContentBackups(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 2 || backups[0].File == backups[1].File {
		t.Fatalf("backups = %+v, want two distinct files", backups)
	}
	dir := gameContentBackupDir(env.app.cfg.DataDir, g.ID)
	for _, b := range backups {
		if _, err := os.Stat(filepath.Join(dir, b.File)); err != nil {
			t.Fatalf("backup file %q missing: %v", b.File, err)
		}
	}
}
