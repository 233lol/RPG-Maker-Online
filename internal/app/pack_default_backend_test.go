package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func snapshotTreeContents(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot tree %s: %v", root, err)
	}
	return out
}

func createBackendViaAPI(t *testing.T, env *testEnv, body map[string]any) StorageBackendView {
	t.Helper()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, body), []*http.Cookie{env.cookie}, jsonHeaders())
	raw := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create backend status=%d body=%s", res.StatusCode, raw)
	}
	return decodeBackendResponse(t, []byte(raw))
}

func setDefaultBackendViaAPI(t *testing.T, env *testEnv, id int64) {
	t.Helper()
	res := env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/default",
		jsonBody(t, map[string]any{"backend_id": id}), []*http.Cookie{env.cookie}, jsonHeaders())
	raw := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("set default backend status=%d body=%s", res.StatusCode, raw)
	}
}

func TestPackConversionTargetsDefaultLocalBackend(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	root := filepath.Join(testTempDir(t), "local-pack-root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "本地打包后端", "kind": "local", "enabled": true, "root_path": root,
	})
	setDefaultBackendViaAPI(t, env, backend.ID)

	before := snapshotTreeContents(t, env.gameDir)
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/pack",
		[]byte(`{"compress":"none"}`), []*http.Cookie{env.cookie}, jsonHeaders())
	raw := readBody(t, res)
	if res.StatusCode != 202 {
		t.Fatalf("start pack status=%d body=%s", res.StatusCode, raw)
	}
	var start struct {
		Job PackJob `json:"job"`
	}
	if err := json.Unmarshal([]byte(raw), &start); err != nil {
		t.Fatal(err)
	}
	job := waitPackJob(t, env, env.game.ID)
	if job.Status != "done" || job.Error != "" {
		t.Fatalf("pack job = %+v", job)
	}
	stored, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(root, stored.Key+".rmopk")
	if stored.StorageKind != storageKindPack() || stored.BackendID != backend.ID ||
		stored.RootPath != wantPath || stored.WebPrefix != "www" {
		t.Fatalf("stored game = %+v (want root %s)", stored, wantPath)
	}
	if job.OutputPath != wantPath {
		t.Fatalf("job output path = %q, want %q", job.OutputPath, wantPath)
	}
	if st, err := os.Stat(wantPath); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("pack file missing at %s: %v", wantPath, err)
	}
	// The source directory must remain byte-for-byte identical.
	after := snapshotTreeContents(t, env.gameDir)
	if len(before) != len(after) {
		t.Fatalf("source tree file count changed: %d -> %d", len(before), len(after))
	}
	for rel, data := range before {
		if !bytes.Equal(after[rel], data) {
			t.Fatalf("source file modified: %s", rel)
		}
	}
	gfs, err := env.app.gameStorageFor(stored)
	if err != nil {
		t.Fatal(err)
	}
	got, err := gfs.ReadFile(context.Background(), "www/js/plugin.js", 0)
	if err != nil || !strings.Contains(string(got), "plugin") {
		t.Fatalf("read converted pack = %q, %v", got, err)
	}
}

func TestPackConversionFromS3DirectoryToDefaultLocalBackendKeepsSource(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "source-bucket")
	attachTestS3(t, env, srv, "source-bucket", "rmo/games")
	env.setupAndRegister()

	prefix := "rmo/games/s3src"
	seed := map[string]string{
		"package.json":     `{"name":"s3src","version":"1.0.0"}`,
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"S3 Source Game"}`,
	}
	for rel, content := range seed {
		fake.put(prefix+"/"+rel, []byte(content))
	}
	g, _, err := env.app.RegisterGame("s3://source-bucket/" + prefix)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(testTempDir(t), "local-target")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "本地目标", "kind": "local", "enabled": true, "root_path": root,
	})
	setDefaultBackendViaAPI(t, env, backend.ID)

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/pack",
		[]byte(`{"compress":"none"}`), []*http.Cookie{env.cookie}, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 202 {
		t.Fatalf("start pack status=%d", res.StatusCode)
	}
	job := waitPackJob(t, env, g.ID)
	if job.Status != "done" {
		t.Fatalf("pack job = %+v", job)
	}
	stored, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(root, stored.Key+".rmopk")
	if stored.StorageKind != storageKindPack() || stored.BackendID != backend.ID || stored.RootPath != wantPath {
		t.Fatalf("stored game = %+v", stored)
	}
	// Source S3 objects remain untouched.
	for rel, content := range seed {
		data, ok := fake.get(prefix + "/" + rel)
		if !ok || string(data) != content {
			t.Fatalf("source object changed or missing: %s ok=%v", rel, ok)
		}
	}
	// The resulting game reads from the local pack and keeps the S3 source path intact in DB history only.
	tmpPath := filepath.Join(env.cfg.PackDirectory(), stored.Key+".rmopk")
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("local temp pack for S3 source should not exist: %v", err)
	}
	gfs, err := env.app.gameStorageFor(stored)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := gfs.ReadFile(context.Background(), "data/System.json", 0); err != nil || !strings.Contains(string(data), "S3 Source Game") {
		t.Fatalf("read local pack = %q, %v", data, err)
	}
}

func TestPackConversionLocalGameToDefaultS3Backend(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "target-bucket")
	env.setupAndRegister()
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "S3 目标", "kind": "s3", "enabled": true,
		"endpoint": srv.URL, "region": "garage", "bucket": "target-bucket", "prefix": "packed",
		"access_key": "ak", "secret_key": "sk", "path_style": true,
	})
	setDefaultBackendViaAPI(t, env, backend.ID)
	before := snapshotTreeContents(t, env.gameDir)

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/pack",
		[]byte(`{"compress":"auto"}`), []*http.Cookie{env.cookie}, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 202 {
		t.Fatalf("start pack status=%d", res.StatusCode)
	}
	job := waitPackJob(t, env, env.game.ID)
	if job.Status != "done" {
		t.Fatalf("pack job = %+v", job)
	}
	stored, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantKey := "packed/" + stored.Key + ".rmopk"
	wantURL := "s3://target-bucket/" + wantKey
	if stored.StorageKind != storageKindPack() || stored.BackendID != backend.ID || stored.RootPath != wantURL {
		t.Fatalf("stored game = %+v (want %s)", stored, wantURL)
	}
	data, ok := fake.get(wantKey)
	if !ok || !bytes.HasPrefix(data, []byte(packHeaderMagic)) {
		t.Fatalf("pack object missing/invalid: ok=%v len=%d", ok, len(data))
	}
	after := snapshotTreeContents(t, env.gameDir)
	if len(before) != len(after) {
		t.Fatalf("source tree changed: %d -> %d", len(before), len(after))
	}
	for rel, data := range before {
		if !bytes.Equal(after[rel], data) {
			t.Fatalf("source file modified: %s", rel)
		}
	}
}

func TestPackDeliveryResolvesDefaultSMBBackend(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "SMB 目标", "kind": "smb", "enabled": true,
		"host": "127.0.0.1", "port": 445, "share": "games", "base_path": "packs", "username": "u", "password": "p",
	})
	setDefaultBackendViaAPI(t, env, backend.ID)
	d, err := env.app.resolvePackDelivery(env.game)
	if err != nil {
		t.Fatal(err)
	}
	wantKey := env.game.Key + ".rmopk"
	wantRoot := canonicalSMBRoot(backend.ID, wantKey)
	if d.kind != storageBackendKindSMB || d.backendID != backend.ID || d.smbKey != wantKey || d.rootPath != wantRoot {
		t.Fatalf("SMB delivery = %+v (want root %s)", d, wantRoot)
	}
	if env.app.cfg.SMBPackLocalTemp {
		t.Fatal("SMB pack conversion should default to direct writes")
	}
	if d.smbLocalTemp {
		t.Fatal("SMB delivery should default to direct writes")
	}
	backendLocal := createBackendViaAPI(t, env, map[string]any{
		"name": "SMB 本地临时", "kind": "smb", "enabled": true,
		"host": "127.0.0.1", "port": 445, "share": "games", "base_path": "packs", "username": "u", "password": "p",
		"pack_local_temp": true,
	})
	setDefaultBackendViaAPI(t, env, backendLocal.ID)
	d2, err := env.app.resolvePackDelivery(env.game)
	if err != nil {
		t.Fatal(err)
	}
	if !d2.smbLocalTemp {
		t.Fatal("per-backend pack_local_temp setting was not applied")
	}
}

func TestPackConversionRejectsOfflineDefaultLocalBackend(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	root := filepath.Join(testTempDir(t), "offline-root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "离线目标", "kind": "local", "enabled": true, "root_path": root,
	})
	setDefaultBackendViaAPI(t, env, backend.ID)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/pack",
		[]byte(`{"compress":"none"}`), []*http.Cookie{env.cookie}, jsonHeaders())
	body := readBody(t, res)
	if res.StatusCode != 503 || !strings.Contains(body, "不可用") && !strings.Contains(body, "无法访问") {
		t.Fatalf("offline default backend pack status=%d body=%s", res.StatusCode, body)
	}
}
