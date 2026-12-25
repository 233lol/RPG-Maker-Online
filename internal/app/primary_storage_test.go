package app

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func primaryListingForTest(t *testing.T, env *testEnv, path string) PrimaryStorageListing {
	t.Helper()
	target := "/api/v1/admin/primary-storage"
	if path != "" {
		target += "?path=" + url.QueryEscape(path)
	}
	res := env.request(http.MethodGet, "localhost", target, nil, []*http.Cookie{env.cookie}, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("primary listing status=%d body=%s", res.StatusCode, body)
	}
	var wrap struct {
		Listing PrimaryStorageListing `json:"listing"`
	}
	if err := json.Unmarshal([]byte(body), &wrap); err != nil {
		t.Fatalf("decode listing: %v body=%s", err, body)
	}
	return wrap.Listing
}

func makeGameZip(t *testing.T, marker string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"package.json":     `{"name":"replacement","version":"9.9.9","window":{"title":"Replaced"}}`,
		"index.html":       `<!doctype html><html><head><title>` + marker + `</title></head><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';window.REPLACED='" + marker + "';",
		"data/System.json": `{"gameTitle":"Replaced"}`,
	}
	for name, content := range files {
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

func TestPrimaryStorageManageMoveReplaceAndDeleteFiles(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()

	root := filepath.Join(testTempDir(t), "primary-store")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "主存储", "kind": "local", "enabled": true, "root_path": root}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))

	// Set the primary backend through the new /primary alias and expose both
	// primary_backend_id and the legacy default_backend_id field.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/primary",
		jsonBody(t, map[string]any{"backend_id": backend.ID}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"primary_backend_id":`+jsonNumber(backend.ID)) ||
		!strings.Contains(body, `"default_backend_id":`+jsonNumber(backend.ID)) {
		t.Fatalf("set primary status=%d body=%s", res.StatusCode, body)
	}
	body = readBody(t, env.request(http.MethodGet, "localhost", "/api/v1/admin/storage-backends", nil, cookie, nil))
	if !strings.Contains(body, `"primary_backend_id":`+jsonNumber(backend.ID)) || !strings.Contains(body, `"is_primary":true`) {
		t.Fatalf("backend listing missing primary marker: %s", body)
	}

	// Register a game located inside the primary backend.
	gameDir := filepath.Join(root, "OldGame")
	copyTestTree(t, env.gameDir, gameDir)
	g, _, err := env.app.RegisterGameWithBackend(gameDir, backend.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g.BackendID != backend.ID {
		t.Fatalf("registered game backend=%d want %d", g.BackendID, backend.ID)
	}

	// Listing annotates the game directory and exposes file metadata.
	rootList := primaryListingForTest(t, env, "")
	var oldEntry *PrimaryStorageEntry
	for i := range rootList.Entries {
		if rootList.Entries[i].Path == "OldGame" {
			oldEntry = &rootList.Entries[i]
		}
	}
	if oldEntry == nil || !oldEntry.IsDir || oldEntry.GameID != g.ID || oldEntry.GameName != g.Name {
		t.Fatalf("root listing entries=%+v", rootList.Entries)
	}
	nested := primaryListingForTest(t, env, "OldGame")
	hasPackage := false
	hasWww := false
	for _, e := range nested.Entries {
		if e.Name == "package.json" && !e.IsDir && e.Size > 0 {
			hasPackage = true
		}
		if e.Name == "www" && e.IsDir {
			hasWww = true
		}
	}
	if !hasPackage || !hasWww {
		t.Fatalf("nested listing entries=%+v", nested.Entries)
	}

	// Rename and move the game directory; the game and its source rows follow.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/primary-storage/move",
		jsonBody(t, map[string]any{"from": "OldGame", "to": "Renamed/NewGame"}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"updated_games":1`) {
		t.Fatalf("move status=%d body=%s", res.StatusCode, body)
	}
	newDir := filepath.Join(root, "Renamed", "NewGame")
	if _, err := os.Stat(filepath.Join(newDir, "www", "index.html")); err != nil {
		t.Fatalf("moved game files missing: %v", err)
	}
	if _, err := os.Stat(gameDir); !os.IsNotExist(err) {
		t.Fatalf("old game directory still exists: %v", err)
	}
	moved, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.RootPath != newDir || moved.WebRoot != filepath.Join(newDir, "www") {
		t.Fatalf("moved game paths root=%q web=%q", moved.RootPath, moved.WebRoot)
	}
	expectedWebRoot := filepath.Join(newDir, "www")
	_ = expectedWebRoot
	sources, err := env.store.ListGameSources(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].RootPath != newDir || sources[0].WebRoot != filepath.Join(newDir, "www") {
		t.Fatalf("sources after move = %+v", sources)
	}
	rt := issueRuntimeCookieForTest(t, env, moved)
	res = env.request(http.MethodGet, moved.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	runtimeBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(runtimeBody, "Fixture") {
		t.Fatalf("runtime after move status=%d body=%s", res.StatusCode, runtimeBody)
	}

	// A database read failure before the update plan is built must not move the
	// directory out from under the game rows.
	if _, err := env.store.db.Exec(`ALTER TABLE game_sources RENAME TO game_sources_tmp`); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/primary-storage/move",
		jsonBody(t, map[string]any{"from": "Renamed/NewGame", "to": "Renamed/FailedMove"}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 500 {
		t.Fatalf("move with broken source table status=%d, want 500", res.StatusCode)
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Fatalf("directory moved despite read failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Renamed", "FailedMove")); !os.IsNotExist(err) {
		t.Fatalf("unexpected moved destination after read failure: %v", err)
	}
	if _, err := env.store.db.Exec(`ALTER TABLE game_sources_tmp RENAME TO game_sources`); err != nil {
		t.Fatal(err)
	}

	// Referenced paths cannot be deleted through the file manager; unreferenced
	// ones can.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/primary-storage?path="+url.QueryEscape("Renamed"), nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 409 || !strings.Contains(body, "仍被游戏使用") {
		t.Fatalf("delete referenced status=%d body=%s", res.StatusCode, body)
	}
	unusedDir := filepath.Join(root, "unused")
	if err := os.MkdirAll(unusedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/primary-storage?path=unused", nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("delete unused status=%d", res.StatusCode)
	}
	if _, err := os.Stat(unusedDir); !os.IsNotExist(err) {
		t.Fatalf("unused dir not deleted: %v", err)
	}

	// Replace game content from an uploaded archive: the game becomes a pack in
	// the primary backend and the old directory is removed.
	zipData := makeGameZip(t, "REPLACED-CONTENT")
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	fw, err := mw.CreateFormFile("file", "replacement.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(zipData); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/replace-content",
		mbuf.Bytes(), cookie, map[string]string{"Content-Type": mw.FormDataContentType(), "Origin": "http://localhost"})
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("replace content status=%d body=%s", res.StatusCode, body)
	}
	replaced, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectedPack := filepath.Join(root, g.Key+".rmopk")
	if normalizeStorageKind(replaced.StorageKind) != storageKindPack() || replaced.RootPath != expectedPack || replaced.BackendID != backend.ID {
		t.Fatalf("replaced game = kind=%q root=%q backend=%d want %q", replaced.StorageKind, replaced.RootPath, replaced.BackendID, expectedPack)
	}
	if st, err := os.Stat(expectedPack); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("replacement pack missing: %v", err)
	}
	if _, err := os.Stat(newDir); !os.IsNotExist(err) {
		t.Fatalf("old content directory still exists after replace: %v", err)
	}
	sources, err = env.store.ListGameSources(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].RootPath != expectedPack || sources[0].StorageKind != storageKindPack() {
		t.Fatalf("sources after replace = %+v", sources)
	}
	env.app.clearGameCaches()
	rt = issueRuntimeCookieForTest(t, env, replaced)
	res = env.request(http.MethodGet, replaced.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	runtimeBody = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(runtimeBody, "REPLACED-CONTENT") {
		t.Fatalf("runtime after replace status=%d body=%s", res.StatusCode, runtimeBody)
	}

	// Removing the game with delete_files=1 removes the pack from primary storage.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"?delete_files=1", nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("delete game with files status=%d body=%s", res.StatusCode, body)
	}
	if _, err := os.Stat(expectedPack); !os.IsNotExist(err) {
		t.Fatalf("pack file still exists after delete_files: %v", err)
	}
	if _, err := env.store.GetGame(g.ID); err == nil {
		t.Fatalf("game still exists after delete")
	}
}

func TestPrimaryStorageS3MoveReplaceAndDelete(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	fake, srv := newFakeS3(t, "primary-bucket")

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{
			"name": "S3 主存储", "kind": "s3", "enabled": true,
			"endpoint": srv.URL, "region": "garage", "bucket": "primary-bucket", "prefix": "rmo",
			"access_key": "ak", "secret_key": "sk", "path_style": true,
		}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create S3 backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/primary",
		jsonBody(t, map[string]any{"backend_id": backend.ID}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("set S3 primary status=%d", res.StatusCode)
	}

	seed := map[string]string{
		"package.json":     `{"name":"s3game","version":"1.0.0"}`,
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"S3 Game"}`,
	}
	for rel, content := range seed {
		fake.put("rmo/GameA/"+rel, []byte(content))
	}
	g, _, err := env.app.RegisterGameWithBackend("s3://primary-bucket/rmo/GameA", backend.ID)
	if err != nil {
		t.Fatal(err)
	}
	rootList := primaryListingForTest(t, env, "")
	found := false
	for _, e := range rootList.Entries {
		if e.Path == "GameA" && e.IsDir && e.GameID == g.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("S3 root listing = %+v", rootList.Entries)
	}

	// Move the S3 game directory prefix; objects and game records follow.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/primary-storage/move",
		jsonBody(t, map[string]any{"from": "GameA", "to": "Moved/GameB"}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"updated_games":1`) {
		t.Fatalf("S3 move status=%d body=%s", res.StatusCode, body)
	}
	if _, ok := fake.get("rmo/GameA/package.json"); ok {
		t.Fatalf("old S3 objects still exist after move")
	}
	if _, ok := fake.get("rmo/Moved/GameB/index.html"); !ok {
		t.Fatalf("moved S3 object missing: keys=%v", fake.keys())
	}
	moved, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.RootPath != "s3://primary-bucket/rmo/Moved/GameB" || moved.S3Prefix != "rmo/Moved/GameB" {
		t.Fatalf("moved S3 game root=%q prefix=%q", moved.RootPath, moved.S3Prefix)
	}

	// Delete guard and unreferenced object deletion.
	fake.put("rmo/loose.txt", []byte("loose"))
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/primary-storage?path="+url.QueryEscape("Moved"), nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 409 {
		t.Fatalf("delete referenced S3 path status=%d", res.StatusCode)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/primary-storage?path="+url.QueryEscape("loose.txt"), nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("delete loose S3 object status=%d", res.StatusCode)
	}
	if _, ok := fake.get("rmo/loose.txt"); ok {
		t.Fatalf("loose S3 object still exists")
	}

	// Replace content on S3: creates a pack object and removes the old prefix.
	zipData := makeGameZip(t, "S3-REPLACED")
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	fw, err := mw.CreateFormFile("file", "replacement.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(zipData); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/replace-content",
		mbuf.Bytes(), cookie, map[string]string{"Content-Type": mw.FormDataContentType(), "Origin": "http://localhost"})
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("S3 replace status=%d body=%s", res.StatusCode, body)
	}
	replaced, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectedKey := "rmo/" + g.Key + ".rmopk"
	if normalizeStorageKind(replaced.StorageKind) != storageKindPack() ||
		replaced.RootPath != "s3://primary-bucket/"+expectedKey {
		t.Fatalf("S3 replaced root=%q kind=%q", replaced.RootPath, replaced.StorageKind)
	}
	if _, ok := fake.get(expectedKey); !ok {
		t.Fatalf("S3 replacement pack missing: keys=%v", fake.keys())
	}
	if _, ok := fake.get("rmo/Moved/GameB/index.html"); ok {
		t.Fatalf("old S3 prefix not removed after replace")
	}
	env.app.clearGameCaches()
	rt := issueRuntimeCookieForTest(t, env, replaced)
	res = env.request(http.MethodGet, replaced.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	runtimeBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(runtimeBody, "S3-REPLACED") {
		t.Fatalf("S3 runtime after replace status=%d body=%s", res.StatusCode, runtimeBody)
	}

	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"?delete_files=1", nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("S3 delete game with files status=%d", res.StatusCode)
	}
	if _, ok := fake.get(expectedKey); ok {
		t.Fatalf("S3 pack still exists after delete_files")
	}
}

func TestPrimaryStorageMoveRejectsInvalidTargets(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	root := filepath.Join(testTempDir(t), "primary")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "主存储", "kind": "local", "enabled": true, "root_path": root}), cookie, headers)
	backend := decodeBackendResponse(t, []byte(readBody(t, res)))
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/default",
		jsonBody(t, map[string]any{"backend_id": backend.ID}), cookie, headers)
	readBody(t, res)
	res.Body.Close()
	if err := os.MkdirAll(filepath.Join(root, "A"), 0o755); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/primary-storage/move",
		jsonBody(t, map[string]any{"from": "A", "to": "A/B"}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 400 || !strings.Contains(body, "不能移动到自身或其子目录") {
		t.Fatalf("move into subdir status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/primary-storage/move",
		jsonBody(t, map[string]any{"from": "../escape", "to": "B"}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 400 {
		t.Fatalf("traversal move status=%d", res.StatusCode)
	}
}
