package main

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func zipNames(t *testing.T, body []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func TestSaveBatchExportAndSnapshotBatchEndpoints(t *testing.T) {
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
	fileA := put("a.rpgsave", "alpha")
	put("b.rpgsave", "beta")
	base := "/api/v1/games/" + jsonNumber(env.game.ID) + "/saves"

	// Export validation and selection.
	res := env.request(http.MethodGet, "localhost", base+"/export?ids=bad", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 400 {
		t.Fatalf("export invalid ids status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/export", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("export all status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	allZip := readBody(t, res)
	if names := zipNames(t, []byte(allZip)); len(names) != 2 || names["a.rpgsave"] != "alpha" || names["b.rpgsave"] != "beta" {
		t.Fatalf("export all zip = %v", names)
	}
	res = env.request(http.MethodGet, "localhost", base+"/export?ids="+jsonNumber(fileA.ID), nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("export selected status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if names := zipNames(t, []byte(readBody(t, res))); len(names) != 1 || names["a.rpgsave"] != "alpha" {
		t.Fatalf("export selected zip = %v", names)
	}

	// Batch delete validation and duplicate/skipped handling.
	for _, body := range []string{"{bad", `{"ids":[]}`, `{"ids":null}`} {
		res = env.request(http.MethodPost, "localhost", base+"/batch-delete", []byte(body), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 400 {
			t.Fatalf("batch delete %s status=%d", body, res.StatusCode)
		}
		res.Body.Close()
	}
	res = env.request(http.MethodPost, "localhost", base+"/batch-delete",
		jsonBody(t, map[string]any{"ids": []int64{fileA.ID, 99999, fileA.ID}}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("batch delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var batchOut struct {
		Deleted []string `json:"deleted"`
		Skipped []int64  `json:"skipped"`
	}
	mustJSON(t, res, &batchOut)
	if len(batchOut.Deleted) != 1 || batchOut.Deleted[0] != "a.rpgsave" || len(batchOut.Skipped) != 2 {
		t.Fatalf("batch delete = %+v", batchOut)
	}

	// Snapshot creation validation and update.
	snapsPath := "/api/v1/games/" + jsonNumber(env.game.ID) + "/snapshots"
	badCreate := []string{
		"{bad",
		`{"name":"` + string(bytes.Repeat([]byte("n"), 121)) + `"}`,
		`{"name":"ok","note":"` + string(bytes.Repeat([]byte("n"), 501)) + `"}`,
	}
	for _, body := range badCreate {
		res = env.request(http.MethodPost, "localhost", snapsPath, []byte(body), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 400 {
			t.Fatalf("snapshot create %s status=%d", body[:10], res.StatusCode)
		}
		res.Body.Close()
	}
	res = env.request(http.MethodPost, "localhost", snapsPath, jsonBody(t, map[string]string{"name": "first", "note": "note"}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 201 {
		t.Fatalf("snapshot create status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	mustJSON(t, res, &created)
	snap1 := created.Snapshot
	snap2, err := env.store.CreateSnapshot(admin.ID, env.game.ID, "second", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, "localhost", snapsPath, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list snapshots status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPatch, "localhost", snapsPath+"/"+jsonNumber(snap1.ID), []byte("{bad"), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("snapshot patch invalid status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPatch, "localhost", snapsPath+"/99999", jsonBody(t, map[string]any{"name": "x"}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("snapshot patch missing status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPatch, "localhost", snapsPath+"/"+jsonNumber(snap1.ID), jsonBody(t, map[string]any{"name": "  "}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("snapshot patch empty name status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPatch, "localhost", snapsPath+"/"+jsonNumber(snap1.ID), jsonBody(t, map[string]any{"name": "renamed", "note": "n", "locked": true}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("snapshot patch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var patched struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	mustJSON(t, res, &patched)
	if patched.Snapshot.Name != "renamed" || !patched.Snapshot.Locked || patched.Snapshot.Note != "n" {
		t.Fatalf("patched snapshot = %+v", patched.Snapshot)
	}

	// Batch snapshot delete reports locked ids and skips missing ids.
	for _, body := range []string{"{bad", `{"ids":[]}`} {
		res = env.request(http.MethodPost, "localhost", snapsPath+"/batch-delete", []byte(body), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 400 {
			t.Fatalf("snapshot batch %s status=%d", body, res.StatusCode)
		}
		res.Body.Close()
	}
	res = env.request(http.MethodPost, "localhost", snapsPath+"/batch-delete",
		jsonBody(t, map[string]any{"ids": []int64{snap1.ID, snap2.ID, 99999}}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("snapshot batch delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var snapBatch struct {
		Deleted []int64 `json:"deleted"`
		Locked  []int64 `json:"locked"`
	}
	mustJSON(t, res, &snapBatch)
	if len(snapBatch.Deleted) != 1 || snapBatch.Deleted[0] != snap2.ID || len(snapBatch.Locked) != 1 || snapBatch.Locked[0] != snap1.ID {
		t.Fatalf("snapshot batch delete = %+v", snapBatch)
	}
	res = env.request(http.MethodDelete, "localhost", snapsPath+"/"+jsonNumber(snap1.ID), nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 409 {
		t.Fatalf("delete locked snapshot status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", snapsPath+"/99999", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("delete missing snapshot status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", snapsPath+"/"+jsonNumber(snap1.ID)+"?force=1", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("force delete snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	for _, tc := range []struct {
		err  error
		want int
	}{
		{errNotFound, 404},
		{io.ErrUnexpectedEOF, 500},
	} {
		rec := httptest.NewRecorder()
		env.app.writeBatchError(rec, tc.err)
		if rec.Code != tc.want {
			t.Fatalf("writeBatchError(%v) = %d, want %d", tc.err, rec.Code, tc.want)
		}
	}
}

func TestAdminUserSavesAndSnapshotsEndpoints(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	target := createUserViaAdmin(t, env, "targetuser", "pass12345", "user")
	put := func(name, content string) SaveFile {
		t.Helper()
		data := []byte(content)
		if _, err := env.store.ManagerPutSave(target.ID, env.game.ID, name, data, sha256bytes(data), "game", 3); err != nil {
			t.Fatal(err)
		}
		f, err := env.store.GetSaveFileByName(target.ID, env.game.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	file1 := put("file1.rpgsave", "version-one")
	put("file1.rpgsave", "version-two")
	file2 := put("file2.rpgsave", "remove-me")
	snap1, err := env.store.CreateSnapshot(target.ID, env.game.ID, "target-snap-1", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	snap2, err := env.store.CreateSnapshot(target.ID, env.game.ID, "target-snap-2", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.UpdateSnapshot(target.ID, env.game.ID, snap2.ID, snap2.Name, "", true); err != nil {
		t.Fatal(err)
	}

	// Admin user overview.
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/users/"+jsonNumber(target.ID)+"/games", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin user games status=%d", res.StatusCode)
	}
	var gamesResp struct {
		User  User             `json:"user"`
		Games []map[string]any `json:"games"`
	}
	mustJSON(t, res, &gamesResp)
	if gamesResp.User.ID != target.ID || len(gamesResp.Games) != 1 {
		t.Fatalf("admin user games = %+v", gamesResp)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/99999/games", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin user games missing user status=%d", res.StatusCode)
	}
	res.Body.Close()

	base := "/api/v1/admin/users/" + jsonNumber(target.ID) + "/games/" + jsonNumber(env.game.ID) + "/saves"
	res = env.request(http.MethodGet, "localhost", base, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin saves list status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", base, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 405 {
		t.Fatalf("admin saves POST status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/99999/games/"+jsonNumber(env.game.ID)+"/saves", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin saves missing user status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/"+jsonNumber(target.ID)+"/games/99999/saves", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin saves missing game status=%d", res.StatusCode)
	}
	res.Body.Close()

	res = env.request(http.MethodGet, "localhost", base+"/export?ids=bad", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 400 {
		t.Fatalf("admin export invalid ids status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/export", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin export status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if names := zipNames(t, []byte(readBody(t, res))); len(names) != 2 || names["file1.rpgsave"] != "version-two" {
		t.Fatalf("admin export zip = %v", names)
	}
	res = env.request(http.MethodPost, "localhost", base+"/batch-delete", []byte(`{"ids":[]}`), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("admin batch delete invalid status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", base+"/batch-delete",
		jsonBody(t, map[string]any{"ids": []int64{file2.ID}}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("admin batch delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	sid := jsonNumber(file1.ID)
	res = env.request(http.MethodGet, "localhost", base+"/"+sid, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 405 {
		t.Fatalf("admin save GET status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/bad", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 400 {
		t.Fatalf("admin save bad id status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/99999", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin save missing status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/"+sid+"/download", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 || readBody(t, res) != "version-two" {
		t.Fatalf("admin save download status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res = env.request(http.MethodGet, "localhost", base+"/"+sid+"/revisions", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin revisions status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/"+sid+"/revisions/1/download", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 || readBody(t, res) != "version-one" {
		t.Fatalf("admin revision download status=%d", res.StatusCode)
	}
	res = env.request(http.MethodGet, "localhost", base+"/"+sid+"/revisions/bad/download", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 400 {
		t.Fatalf("admin revision bad version status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/"+sid+"/revisions/99/download", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin revision missing status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", base+"/"+sid+"/restore", []byte("{bad"), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("admin restore invalid status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", base+"/"+sid+"/restore", jsonBody(t, map[string]int{"version": 99}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("admin restore missing version status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", base+"/"+sid+"/restore", jsonBody(t, map[string]int{"version": 1}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("admin restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/"+sid+"/bogus", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin save unknown action status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", base+"/"+sid, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("admin save delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	snapBase := "/api/v1/admin/users/" + jsonNumber(target.ID) + "/games/" + jsonNumber(env.game.ID) + "/snapshots"
	res = env.request(http.MethodGet, "localhost", snapBase, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin snapshots list status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", snapBase, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 405 {
		t.Fatalf("admin snapshots POST status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/99999/games/"+jsonNumber(env.game.ID)+"/snapshots", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin snapshots missing user status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/"+jsonNumber(target.ID)+"/games/99999/snapshots", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin snapshots missing game status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", snapBase+"/bad", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 400 {
		t.Fatalf("admin snapshot bad id status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", snapBase+"/99999/download", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("admin snapshot download missing status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", snapBase+"/"+jsonNumber(snap1.ID)+"/download", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin snapshot download status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if names := zipNames(t, []byte(readBody(t, res))); len(names) != 2 {
		t.Fatalf("admin snapshot zip = %v", names)
	}
	res = env.request(http.MethodPost, "localhost", snapBase+"/batch-delete", []byte(`{"ids":[]}`), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("admin snapshot batch invalid status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", snapBase+"/"+jsonNumber(snap1.ID)+"/restore", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("admin snapshot restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", snapBase+"/99999/restore", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("admin snapshot restore missing status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", snapBase+"/"+jsonNumber(snap2.ID), nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 409 {
		t.Fatalf("admin delete locked snapshot status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", snapBase+"/99999", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("admin delete missing snapshot status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", snapBase+"/"+jsonNumber(snap2.ID)+"?force=true", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("admin force delete snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", snapBase+"/batch-delete",
		jsonBody(t, map[string]any{"ids": []int64{snap1.ID}, "force": true}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("admin snapshot batch delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", snapBase+"/batch-delete", []byte(`[]`), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("admin snapshot batch array status=%d", res.StatusCode)
	}
	res.Body.Close()
}
