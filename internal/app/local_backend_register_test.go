package app

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestRegisterGameWithBackendRejectsInvalidOrDisabledBackend(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	root := filepath.Join(testTempDir(t), "nas")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "NAS", "kind": "local", "enabled": true, "root_path": root}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID),
		jsonBody(t, map[string]any{"enabled": false}), cookie, headers)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("disable backend status=%d", res.StatusCode)
	}

	if _, _, err := env.app.RegisterGameWithBackend(env.gameDir, backend.ID); !errors.Is(err, errStorageBackendDisabled) {
		t.Fatalf("disabled backend register err=%v, want errStorageBackendDisabled", err)
	}
	if _, _, err := env.app.RegisterGameWithBackend(env.gameDir, 999999); !errors.Is(err, errStorageBackendNotFound) {
		t.Fatalf("missing backend register err=%v, want errStorageBackendNotFound", err)
	}

	// A symlink inside the backend root pointing outside must not be accepted.
	gameRoot := filepath.Join(root, "Games")
	outside := filepath.Join(testTempDir(t), "OutsideGame")
	copyTestTree(t, env.gameDir, outside)
	if err := os.MkdirAll(gameRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(gameRoot, "Escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable on this platform: %v", err)
	}
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/storage-backends/"+jsonNumber(backend.ID),
		jsonBody(t, map[string]any{"enabled": true}), cookie, headers)
	readBody(t, res)
	if _, _, err := env.app.RegisterGameWithBackend(link, backend.ID); err == nil {
		t.Fatal("symlink escaping local backend root was accepted")
	}
}
