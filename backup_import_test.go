package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestBackupToCreatesUsableSnapshot(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "file1.rpgsave", []byte("backup-save"), sha256bytes([]byte("backup-save")), "game", 3); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "backup.db")
	if err := env.store.BackupTo(path); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var users, saves int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM save_files WHERE name='file1.rpgsave' AND deleted_at IS NULL`).Scan(&saves); err != nil {
		t.Fatal(err)
	}
	if users != 1 || saves != 1 {
		t.Fatalf("backup contents users=%d saves=%d, want 1/1", users, saves)
	}
	if err := env.store.BackupTo(path); err == nil {
		t.Fatal("BackupTo overwrote an existing destination")
	}
}

func zipWithFiles(t *testing.T, files map[string]string) []byte {
	t.Helper()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		content := files[name]
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWalkSaveZipValidatesBeforeImport(t *testing.T) {
	data := zipWithFiles(t, map[string]string{
		"save/file1.rpgsave": "12345",
		"save/file2.rpgsave": "67890",
	})
	called := 0
	_, err := walkSaveZip(bytes.NewReader(data), int64(len(data)), 100, 8, func(zipSaveEntry) error {
		called++
		return nil
	})
	if err == nil {
		t.Fatal("expected total size limit error")
	}
	if called != 0 {
		t.Fatalf("callback called %d times for oversized archive, want 0", called)
	}

	data = zipWithFiles(t, map[string]string{"save/file1.rpgsave": "123456789"})
	called = 0
	_, err = walkSaveZip(bytes.NewReader(data), int64(len(data)), 8, 100, func(zipSaveEntry) error {
		called++
		return nil
	})
	if err == nil || called != 0 {
		t.Fatalf("oversized single file: err=%v called=%d", err, called)
	}

	// Duplicate cleaned paths are skipped, not imported twice; nested paths are preserved.
	data = zipWithFiles(t, map[string]string{
		"a/file1.rpgsave":     "first",
		"a/./file1.rpgsave":   "second",
		"c/file2.rpgsave":     "other",
	})
	entries := []zipSaveEntry{}
	skipped, err := walkSaveZip(bytes.NewReader(data), int64(len(data)), 100, 100, func(e zipSaveEntry) error {
		entries = append(entries, e)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || len(skipped) != 1 {
		t.Fatalf("entries=%+v skipped=%v", entries, skipped)
	}
	if skipped[0] != "a/./file1.rpgsave" && skipped[0] != "a/file1.rpgsave" {
		t.Fatalf("unexpected skipped entry: %v", skipped)
	}
	if entries[0].Name != "a/file1.rpgsave" && entries[1].Name != "a/file1.rpgsave" {
		t.Fatalf("nested path not preserved: %+v", entries)
	}
}

func TestImportZipLeavesNoTempFiles(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)
	pattern := filepath.Join(os.TempDir(), "rmo-import-*.zip")
	before, _ := filepath.Glob(pattern)

	zipData := zipWithFiles(t, map[string]string{"save/file1.rpgsave": "zip-stream"})
	var buf bytes.Buffer
	mw := multipartWriter(t, &buf, "saves.zip", zipData)
	res := env.request(http.MethodPost, "localhost", "/api/v1/games/"+gid+"/saves", buf.Bytes(), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": mw, "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	after, _ := filepath.Glob(pattern)
	if len(after) > len(before) {
		t.Fatalf("leftover import temp files: %v", after)
	}
}

func multipartWriter(t *testing.T, buf *bytes.Buffer, filename string, data []byte) string {
	t.Helper()
	mw := multipart.NewWriter(buf)
	fw, err := mw.CreateFormFile("files", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType()
}
