package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"testing"
)

func buildSnapshotMultipart(t *testing.T, fields map[string]string, fileName string, fileData []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if fileName != "" {
		fw, err := mw.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(fileData); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), mw.FormDataContentType()
}

func makeSnapshotZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSnapshotImportFromDownloadedZip(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	gid := env.game.ID
	files := map[string]string{
		"slot1.rpgsave": "imported-slot-one",
		"slot2.rpgsave": "imported-slot-two-longer",
	}
	for name, body := range files {
		if _, err := env.store.ManagerPutSave(admin.ID, gid, name, []byte(body), sha256bytes([]byte(body)), "game", 3); err != nil {
			t.Fatal(err)
		}
	}
	gamePath := "/api/v1/games/" + jsonNumber(gid)
	res := env.request(http.MethodPost, "localhost", gamePath+"/snapshots",
		jsonBody(t, map[string]string{"name": "exported", "note": "source"}), []*http.Cookie{env.cookie}, jsonHeaders())
	if res.StatusCode != 201 {
		t.Fatalf("create snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	res = env.request(http.MethodGet, "localhost", gamePath+"/snapshots/"+jsonNumber(created.Snapshot.ID)+"/download", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("download snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	zipData := []byte(readBody(t, res))
	res.Body.Close()

	body, ct := buildSnapshotMultipart(t, map[string]string{"name": "restored", "note": "from zip"}, "exported.zip", zipData)
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots/import", body, []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": ct, "Origin": "http://localhost"})
	if res.StatusCode != 201 {
		t.Fatalf("import snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var imported struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	if err := json.NewDecoder(res.Body).Decode(&imported); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if imported.Snapshot.Name != "restored" || imported.Snapshot.Note != "from zip" || imported.Snapshot.FileCount != len(files) || imported.Snapshot.Auto {
		t.Fatalf("imported snapshot = %+v", imported.Snapshot)
	}
	if imported.Snapshot.TotalSize != int64(len(files["slot1.rpgsave"])+len(files["slot2.rpgsave"])) {
		t.Fatalf("imported total size = %d", imported.Snapshot.TotalSize)
	}
	_, entries, err := env.store.GetSnapshot(admin.ID, gid, imported.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range entries {
		got[e.Name] = string(e.Data)
	}
	for name, want := range files {
		if got[name] != want {
			t.Fatalf("imported %s = %q, want %q", name, got[name], want)
		}
	}

	// The importing user got an audit entry.
	logs, err := env.store.ListAudit(20, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundAudit := false
	for _, l := range logs {
		if l.Action == "snapshot_import" {
			foundAudit = true
			break
		}
	}
	if !foundAudit {
		t.Fatal("snapshot_import audit entry missing")
	}

	// Unsafe zip paths are skipped while valid files still import.
	unsafeZip := makeSnapshotZip(t, map[string][]byte{
		"../evil.rpgsave":    []byte("evil"),
		"__MACOSX/._foo.zip": []byte("junk"),
		"slot3.rpgsave":      []byte("safe-slot-three"),
	})
	body, ct = buildSnapshotMultipart(t, nil, "mixed.zip", unsafeZip)
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots/import", body, []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": ct, "Origin": "http://localhost"})
	if res.StatusCode != 201 {
		t.Fatalf("import filtered zip status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var filtered struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	if err := json.NewDecoder(res.Body).Decode(&filtered); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if filtered.Snapshot.FileCount != 1 || filtered.Snapshot.Name == "" {
		t.Fatalf("filtered snapshot = %+v", filtered.Snapshot)
	}
	_, entries, err = env.store.GetSnapshot(admin.ID, gid, filtered.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "slot3.rpgsave" || string(entries[0].Data) != "safe-slot-three" {
		t.Fatalf("filtered entries = %+v", entries)
	}
}

func TestSnapshotImportValidationAndLimit(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, _ := env.store.GetUserByUsername("admin")
	gid := env.game.ID
	if _, err := env.store.ManagerPutSave(admin.ID, gid, "slot1.rpgsave", []byte("data"), sha256bytes([]byte("data")), "game", 3); err != nil {
		t.Fatal(err)
	}
	gamePath := "/api/v1/games/" + jsonNumber(gid)

	// GET is rejected.
	res := env.request(http.MethodGet, "localhost", gamePath+"/snapshots/import", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 405 {
		t.Fatalf("GET import status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Wrong content type / missing file / invalid zip.
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots/import", []byte("{}"), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("json import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	body, ct := buildSnapshotMultipart(t, map[string]string{"name": "empty"}, "", nil)
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots/import", body, []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": ct, "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("missing file import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	body, ct = buildSnapshotMultipart(t, nil, "bad.zip", []byte("not a zip"))
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots/import", body, []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": ct, "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("invalid zip import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Invalid name/long note.
	zipData := makeSnapshotZip(t, map[string][]byte{"slot1.rpgsave": []byte("x")})
	body, ct = buildSnapshotMultipart(t, map[string]string{"name": string(bytes.Repeat([]byte("a"), 121))}, "ok.zip", zipData)
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots/import", body, []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": ct, "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("long name import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Snapshot limit is enforced for imports.
	env.app.cfg.SnapshotLimit = 1
	for i := 0; i < 1; i++ {
		if _, err := env.store.CreateSnapshot(admin.ID, gid, "manual", "", 1); err != nil {
			t.Fatal(err)
		}
	}
	body, ct = buildSnapshotMultipart(t, map[string]string{"name": "overflow"}, "ok.zip", zipData)
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots/import", body, []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": ct, "Origin": "http://localhost"})
	if res.StatusCode != 409 {
		t.Fatalf("over-limit import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Store-level validation rejects unsafe names.
	if _, err := env.store.ImportSnapshot(admin.ID, gid, "bad", "", []zipSaveEntry{{Name: "../evil", Data: []byte("x")}}, 10); err == nil {
		t.Fatal("ImportSnapshot should reject unsafe file name")
	}
	if _, err := env.store.ImportSnapshot(admin.ID, gid, "empty", "", nil, 10); !errors.Is(err, errNoSaves) {
		t.Fatalf("empty ImportSnapshot err = %v, want errNoSaves", err)
	}
}
