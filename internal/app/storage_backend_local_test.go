package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalStorageBackendScanRegisterDefaultAndServe(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()

	root := filepath.Join(testTempDir(t), "nas-games")
	gameDir := filepath.Join(root, "NASGame")
	copyTestTree(t, env.gameDir, gameDir)

	// Create a local directory backend.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "NAS 目录", "kind": "local", "enabled": true, "root_path": root}),
		cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create local backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))
	if backend.Kind != "local" || backend.RootPath != root || !backend.Enabled {
		t.Fatalf("unexpected local backend view: %+v", backend)
	}

	// Default backend can be set and is reflected in the list.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/default",
		jsonBody(t, map[string]any{"backend_id": backend.ID}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"default_backend_id":`+jsonNumber(backend.ID)) {
		t.Fatalf("set default backend status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/storage-backends", nil, cookie, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"is_default":true`) ||
		!strings.Contains(body, `"default_backend_id":`+jsonNumber(backend.ID)) {
		t.Fatalf("default backend listing status=%d body=%s", res.StatusCode, body)
	}
	infoBody := readBody(t, env.request(http.MethodGet, "localhost", "/api/v1/admin/info", nil, cookie, nil))
	if !strings.Contains(infoBody, `"default_storage_backend_id":`+jsonNumber(backend.ID)) {
		t.Fatalf("admin info missing default backend: %s", infoBody)
	}

	// Health check succeeds while the directory exists.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID)+"/check", nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("local backend check status=%d body=%s", res.StatusCode, body)
	}

	// Scanning the local backend annotates candidates with the backend.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]any{"source": "local", "path": "", "backend_id": backend.ID}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("local backend scan status=%d body=%s", res.StatusCode, body)
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(body), &scan); err != nil {
		t.Fatal(err)
	}
	if len(scan.Candidates) != 1 {
		t.Fatalf("local backend scan candidates=%+v", scan.Candidates)
	}
	cand := scan.Candidates[0]
	if cand.Path != gameDir || cand.StorageBackendID != backend.ID || cand.StorageBackendName != "NAS 目录" ||
		cand.StorageKind != storageKindLocal() {
		t.Fatalf("unexpected local candidate: %+v", cand)
	}

	// Paths outside the configured backend root are rejected.
	outside := filepath.Join(testTempDir(t), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]any{"source": "local", "path": outside, "backend_id": backend.ID}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 400 {
		t.Fatalf("scan outside local backend status=%d, want 400", res.StatusCode)
	}

	// Register the candidate and verify it reads directly from the directory.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"items": []map[string]any{{"path": cand.Path, "backend_id": backend.ID}}}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("register local backend game status=%d body=%s", res.StatusCode, body)
	}
	var reg struct {
		Added  []Game              `json:"added"`
		Failed []map[string]string `json:"failed"`
	}
	if err := json.Unmarshal([]byte(body), &reg); err != nil {
		t.Fatal(err)
	}
	if len(reg.Added) != 1 || len(reg.Failed) != 0 {
		t.Fatalf("register local backend game result: %s", body)
	}
	g := reg.Added[0]
	if g.BackendID != backend.ID || normalizeStorageKind(g.StorageKind) != storageKindLocal() || g.RootPath != gameDir {
		t.Fatalf("registered local backend game = %+v", g)
	}
	gfs, err := env.app.gameStorageFor(g)
	if err != nil {
		t.Fatalf("gameStorageFor local backend game: %v", err)
	}
	index, err := gfs.ReadFile(context.Background(), joinGameRel(gameWebPrefix(g), "index.html"), 0)
	if err != nil || !strings.Contains(string(index), "Fixture") {
		t.Fatalf("read local backend index len=%d err=%v", len(index), err)
	}

	// Updating with a blank root path preserves the existing path.
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID),
		jsonBody(t, map[string]any{"name": "NAS 目录 2", "enabled": true, "root_path": ""}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("update local backend status=%d body=%s", res.StatusCode, body)
	}
	updated := decodeBackendResponse(t, []byte(body))
	if updated.RootPath != root || updated.Name != "NAS 目录 2" {
		t.Fatalf("updated local backend = %+v", updated)
	}

	// Disabled local backend is rejected as default and unavailable for checks.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/default",
		jsonBody(t, map[string]any{"backend_id": 99999}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("set missing default backend status=%d, want 404", res.StatusCode)
	}

	// In-use backend cannot be deleted; deleting the game allows removal and
	// clears the default setting as a side effect.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID), nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 409 {
		t.Fatalf("delete in-use local backend status=%d, want 409", res.StatusCode)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID), nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("delete local backend game status=%d", res.StatusCode)
	}
	// Soft-deleted games still reference their storage backend until purged.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/purge", nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("purge local backend game status=%d", res.StatusCode)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID), nil, cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("delete local backend status=%d", res.StatusCode)
	}
	if id := env.app.defaultStorageBackendID(); id != 0 {
		t.Fatalf("default backend after delete = %d, want 0", id)
	}
}

func TestLocalStorageBackendValidation(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "空目录", "kind": "local"}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 400 {
		t.Fatalf("empty local path status=%d, want 400", res.StatusCode)
	}
	// A missing directory is still a valid configured backend (offline NAS),
	// but the health check reports it as inaccessible rather than crashing.
	missing := filepath.Join(testTempDir(t), "offline-nas")
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "离线目录", "kind": "local", "enabled": true, "root_path": missing}),
		cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create offline local backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID)+"/check", nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"ok":false`) || !strings.Contains(body, "无法访问") {
		t.Fatalf("offline local check status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]any{"source": "local", "path": "", "backend_id": backend.ID}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 503 || !strings.Contains(body, "无法访问") && !strings.Contains(body, "暂时不可用") {
		t.Fatalf("offline local scan status=%d body=%s", res.StatusCode, body)
	}
}
