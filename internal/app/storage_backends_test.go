package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func decodeBackendResponse(t *testing.T, body []byte) StorageBackendView {
	t.Helper()
	var wrap struct {
		Backend StorageBackendView `json:"backend"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		t.Fatalf("decode backend response: %v body=%s", err, body)
	}
	return wrap.Backend
}

func TestStorageBackendCRUDAndSecrets(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{
			"name": "NAS SMB", "kind": "smb", "enabled": true,
			"host": "192.168.1.9", "port": 445, "share": "games", "base_path": "rmo",
			"username": "reader", "password": "smb-secret-pass", "domain": "WORKGROUP",
			"pack_local_temp": true,
		}), cookie, jsonHeaders())
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create SMB backend status=%d body=%s", res.StatusCode, body)
	}
	if strings.Contains(body, "smb-secret-pass") {
		t.Fatalf("create response leaked SMB password: %s", body)
	}
	smb := decodeBackendResponse(t, []byte(body))
	if smb.Name != "NAS SMB" || smb.Kind != "smb" || !smb.Enabled || smb.Host != "192.168.1.9" ||
		smb.Share != "games" || smb.BasePath != "rmo" || !smb.HasPassword || !smb.PackLocalTemp {
		t.Fatalf("unexpected SMB backend view: %+v", smb)
	}
	rec, err := env.store.GetStorageBackend(smb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.ConfigJSON, "smb-secret-pass") || !strings.Contains(rec.ConfigJSON, "enc:v1:") {
		t.Fatalf("SMB password was not encrypted at rest: %s", rec.ConfigJSON)
	}
	cfg, err := env.app.decodeBackendConfig(rec)
	if err != nil || cfg.Password != "smb-secret-pass" {
		t.Fatalf("decoded SMB password = %q err=%v", cfg.Password, err)
	}

	// Updating without a password keeps the saved one.
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(smb.ID),
		jsonBody(t, map[string]any{
			"name": "NAS SMB 2", "kind": "smb", "enabled": false,
			"host": "192.168.1.9", "share": "games", "base_path": "rmo2", "username": "reader", "password": "",
		}), cookie, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("update SMB backend status=%d body=%s", res.StatusCode, body)
	}
	updated := decodeBackendResponse(t, []byte(body))
	if updated.Name != "NAS SMB 2" || updated.Enabled || updated.BasePath != "rmo2" || !updated.HasPassword || !updated.PackLocalTemp {
		t.Fatalf("unexpected updated SMB backend: %+v", updated)
	}
	rec, _ = env.store.GetStorageBackend(smb.ID)
	smbConfigJSON := rec.ConfigJSON
	cfg, err = env.app.decodeBackendConfig(rec)
	if err != nil || cfg.Password != "smb-secret-pass" {
		t.Fatalf("SMB password after blank update = %q err=%v", cfg.Password, err)
	}

	// Duplicate names are rejected case-insensitively; kind is immutable.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{
			"name": "nas smb 2", "kind": "smb", "host": "x", "share": "y", "username": "u",
		}), cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 409 {
		t.Fatalf("duplicate backend name status=%d, want 409", res.StatusCode)
	}
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(smb.ID),
		jsonBody(t, map[string]any{"kind": "s3"}), cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 400 {
		t.Fatalf("changing backend kind status=%d, want 400", res.StatusCode)
	}

	// S3 backend creation validates fields and encrypts the secret key.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "Bad S3", "kind": "s3", "endpoint": "http://127.0.0.1:9", "bucket": "b"}),
		cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 400 {
		t.Fatalf("S3 backend without keys status=%d, want 400", res.StatusCode)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{
			"name": "Local S3", "kind": "s3", "enabled": true,
			"endpoint": "http://127.0.0.1:9000", "region": "garage", "bucket": "b1", "prefix": "/p/",
			"access_key": "ak", "secret_key": "s3-secret-key", "path_style": true, "archive_direct": true,
		}), cookie, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create S3 backend status=%d body=%s", res.StatusCode, body)
	}
	if strings.Contains(body, "s3-secret-key") {
		t.Fatalf("create response leaked S3 secret: %s", body)
	}
	s3b := decodeBackendResponse(t, []byte(body))
	if s3b.Kind != "s3" || s3b.Prefix != "p" || !s3b.HasSecretKey || !s3b.PathStyle || !s3b.ArchiveDirect {
		t.Fatalf("unexpected S3 backend view: %+v", s3b)
	}
	if !env.app.s3ArchiveDirectForGame(Game{BackendID: s3b.ID}) {
		t.Fatal("per-backend archive_direct setting was not applied to game conversion")
	}
	if env.app.s3ArchiveDirectForGame(Game{}) {
		t.Fatal("default archive_direct should remain false")
	}
	rec, _ = env.store.GetStorageBackend(s3b.ID)
	if strings.Contains(rec.ConfigJSON, "s3-secret-key") || !strings.Contains(rec.ConfigJSON, "enc:v1:") {
		t.Fatalf("S3 secret was not encrypted at rest: %s", rec.ConfigJSON)
	}

	// Listing exposes both without secrets.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/storage-backends", nil, cookie, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "Local S3") || !strings.Contains(body, "NAS SMB") ||
		strings.Contains(body, "s3-secret-key") || strings.Contains(body, "smb-secret-pass") {
		t.Fatalf("list backends status=%d body=%s", res.StatusCode, body)
	}

	// A backend referenced by a game cannot be deleted.
	smbg, err := env.store.CreateGame(Game{
		Key: "smbgame1", Name: "SMB Game", Engine: "mv",
		RootPath: canonicalSMBRoot(smb.ID, "games/demo"), WebRoot: canonicalSMBWebRoot(smb.ID, "games/demo", "www"),
		WebPrefix: "www", Enabled: true, StorageKind: storageKindSMB(), BackendID: smb.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(smb.ID), nil, cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 409 {
		t.Fatalf("delete in-use backend status=%d, want 409", res.StatusCode)
	}
	// Disabled backend makes storage checks report a clear error.
	if err := env.store.UpdateStorageBackend(smb.ID, "NAS SMB 2", "smb", false, smbConfigJSON); err != nil {
		t.Fatal(err)
	}
	if err := env.app.reloadBackends(); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(smbg.ID)+"/check-storage", nil, cookie, nil)
	var check StorageCheck
	_ = json.NewDecoder(res.Body).Decode(&check)
	res.Body.Close()
	if check.OK || check.Error != "存储后端已停用" {
		t.Fatalf("disabled SMB backend check = %+v", check)
	}
	if err := env.store.DeleteGame(smbg.ID); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(smb.ID), nil, cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("delete unreferenced backend status=%d", res.StatusCode)
	}
	// Deleting unknown backend.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/storage-backends/99999", nil, cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("delete missing backend status=%d, want 404", res.StatusCode)
	}
}

func TestMultipleS3BackendsScanRegisterUploadAndServe(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	localGame := env.game

	fake, srv := newFakeS3(t, "custom-bucket")
	prefix := "games/mzgame"
	seed := map[string]string{
		"package.json":     `{"name":"custommz","version":"4.0.0"}`,
		"index.html":       `<!doctype html><html><head><title>Custom</title></head><body><script src="js/rmmz_core.js"></script></body></html>`,
		"js/rmmz_core.js":  "window.RPGMAKER_NAME='MZ';",
		"css/style.css":    "body{color:red}",
		"data/System.json": `{"gameTitle":"自定义后端游戏"}`,
		"icon/icon.png":    "\x89PNG\r\n\x1a\ncustom-icon",
	}
	for rel, content := range seed {
		fake.put(prefix+"/"+rel, []byte(content))
	}

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{
			"name": "Garage 2", "kind": "s3", "enabled": true,
			"endpoint": srv.URL, "region": "garage", "bucket": "custom-bucket", "prefix": "games",
			"access_key": "access-2", "secret_key": "secret-2", "path_style": true,
		}), cookie, jsonHeaders())
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create S3 backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))

	// Check endpoint reports connectivity.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID)+"/check", nil, cookie, jsonHeaders())
	var checkResp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&checkResp)
	res.Body.Close()
	if res.StatusCode != 200 || !checkResp.OK {
		t.Fatalf("backend check status=%d resp=%+v", res.StatusCode, checkResp)
	}

	// Scan the custom backend and verify candidates carry its ID/name.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]any{"source": "s3", "prefix": "games", "backend_id": backend.ID}), cookie, jsonHeaders())
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(res.Body).Decode(&scan)
	res.Body.Close()
	if res.StatusCode != 200 || len(scan.Candidates) != 1 {
		t.Fatalf("custom backend scan status=%d candidates=%+v", res.StatusCode, scan.Candidates)
	}
	cand := scan.Candidates[0]
	if cand.StorageBackendID != backend.ID || cand.StorageBackendName != "Garage 2" || cand.StorageKind != "s3" ||
		cand.Path != "s3://custom-bucket/games/mzgame" {
		t.Fatalf("unexpected custom backend candidate: %+v", cand)
	}

	// Register via items[].backend_id; plain paths without backend id would use env backend.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"items": []map[string]any{{"path": cand.Path, "backend_id": backend.ID}}}), cookie, jsonHeaders())
	var reg struct {
		Added []Game `json:"added"`
	}
	_ = json.NewDecoder(res.Body).Decode(&reg)
	res.Body.Close()
	if res.StatusCode != 200 || len(reg.Added) != 1 {
		t.Fatalf("register custom backend game status=%d body=%+v", res.StatusCode, reg)
	}
	s3Game := reg.Added[0]
	if s3Game.BackendID != backend.ID || s3Game.StorageKind != "s3" || s3Game.S3Bucket != "custom-bucket" ||
		s3Game.S3Prefix != prefix || s3Game.WebPrefix != "" || s3Game.Title != "自定义后端游戏" || s3Game.Version != "4.0.0" {
		t.Fatalf("unexpected custom backend game row: %+v", s3Game)
	}

	// Serve assets and icon from the custom backend.
	env.game = s3Game
	_, rt := env.launchRuntime()
	host := s3Game.Key + ".localhost"
	res = env.request(http.MethodGet, host, "/js/rmmz_core.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 || readBody(t, res) != "window.RPGMAKER_NAME='MZ';" {
		t.Fatalf("custom backend asset serve status=%d", res.StatusCode)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(s3Game.ID)+"/icon", nil, cookie, nil)
	if res.StatusCode != 200 || !strings.Contains(readBody(t, res), "custom-icon") {
		t.Fatalf("custom backend icon serve status=%d", res.StatusCode)
	}

	// Refresh keeps the backend association.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(s3Game.ID)+"/refresh", nil, cookie, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("refresh custom backend status=%d body=%s", res.StatusCode, body)
	}
	refreshed, _ := env.store.GetGame(s3Game.ID)
	if refreshed.BackendID != backend.ID || refreshed.S3Prefix != prefix {
		t.Fatalf("refresh lost backend association: %+v", refreshed)
	}

	// Upload the local game to the chosen custom backend and switch in place.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(localGame.ID)+"/upload-s3",
		jsonBody(t, map[string]any{"backend_id": backend.ID}), cookie, jsonHeaders())
	if res.StatusCode != 202 {
		t.Fatalf("start custom backend upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	deadline := time.Now().Add(15 * time.Second)
	var job S3UploadProgress
	for {
		j, ok := env.app.getUploadJob(localGame.ID)
		if !ok {
			t.Fatal("upload job disappeared")
		}
		if j.Status != "running" && j.Status != "verifying" {
			job = j
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("custom backend upload timeout: %+v", j)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job.Status != "done" || job.Error != "" || job.BackendID != backend.ID || job.BackendKind != "s3" {
		t.Fatalf("custom backend upload job = %+v", job)
	}
	switched, _ := env.store.GetGame(localGame.ID)
	wantPrefix := "games/" + localGame.Key
	if switched.BackendID != backend.ID || switched.StorageKind != "s3" || switched.S3Bucket != "custom-bucket" ||
		switched.S3Prefix != wantPrefix || switched.RootPath != "s3://custom-bucket/"+wantPrefix {
		t.Fatalf("game after custom backend upload = %+v", switched)
	}
	if _, ok := fake.get(wantPrefix + "/www/index.html"); !ok {
		t.Fatalf("uploaded files missing from custom bucket; keys=%v", fake.keys())
	}

	// Listing reports usage counts and in-use deletion is rejected.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/storage-backends", nil, cookie, nil)
	var list struct {
		Backends []StorageBackendView `json:"backends"`
	}
	_ = json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	if len(list.Backends) != 1 || list.Backends[0].GameCount != 2 {
		t.Fatalf("backend list counts = %+v", list.Backends)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID), nil, cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 409 {
		t.Fatalf("delete virtual... in-use backend status=%d, want 409", res.StatusCode)
	}
}

func TestSMBRefHelpersAndConfigValidation(t *testing.T) {
	root := canonicalSMBRoot(7, "/games/demo/")
	if root != "smb://7/games/demo" {
		t.Fatalf("canonicalSMBRoot = %q", root)
	}
	id, rel, ok := parseSMBRef(root)
	if !ok || id != 7 || rel != "games/demo" {
		t.Fatalf("parseSMBRef = %d %q %v", id, rel, ok)
	}
	webRoot := canonicalSMBWebRoot(7, "games/demo", "/www/")
	if webRoot != "smb://7/games/demo/www" {
		t.Fatalf("canonicalSMBWebRoot = %q", webRoot)
	}
	for _, bad := range []string{"", "s3://b/p", "smb://", "smb://abc/x", "smb://0/x"} {
		if _, _, ok := parseSMBRef(bad); ok {
			t.Fatalf("parseSMBRef(%q) unexpectedly ok", bad)
		}
	}
	if !isSMBRootPath(root) || isSMBRootPath("s3://b/p") {
		t.Fatal("isSMBRootPath mismatch")
	}
	if got := normalizeStorageKind("SMB"); got != storageKindSMB() {
		t.Fatalf("normalizeStorageKind(SMB) = %q", got)
	}
	cfg := smbBackendConfig{Host: "nas", Share: "games", Username: "u"}
	if err := cfg.validate(); err != nil {
		t.Fatalf("valid SMB config rejected: %v", err)
	}
	if cfg.port() != 445 {
		t.Fatalf("default SMB port = %d", cfg.port())
	}
	if err := (smbBackendConfig{Share: "games", Username: "u"}).validate(); err == nil {
		t.Fatal("missing SMB host accepted")
	}
	if err := (smbBackendConfig{Host: "nas", Username: "u"}).validate(); err == nil {
		t.Fatal("missing SMB share accepted")
	}
	svc := &smbService{cfg: smbBackendConfig{BasePath: "rmo/games"}}
	if got := svc.fullPath("demo/www"); got != "rmo/games/demo/www" {
		t.Fatalf("smb fullPath = %q", got)
	}
	if got := svc.fullPath(""); got != "rmo/games" {
		t.Fatalf("smb fullPath root = %q", got)
	}
}
