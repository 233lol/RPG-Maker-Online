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

func startPackJobForTest(t *testing.T, env *testEnv, gameID int64, body string) (PackJob, int, string) {
	t.Helper()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(gameID)+"/pack",
		[]byte(body), []*http.Cookie{env.cookie}, jsonHeaders())
	raw := readBody(t, res)
	if res.StatusCode != 202 {
		return PackJob{}, res.StatusCode, raw
	}
	var start struct {
		Job PackJob `json:"job"`
	}
	if err := json.Unmarshal([]byte(raw), &start); err != nil {
		t.Fatalf("decode pack job: %v body=%s", err, raw)
	}
	return start.Job, res.StatusCode, raw
}

func TestPackRegenerateStaysOnExistingTargetDespiteDefaultBackend(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	id := env.game.ID

	rootA := filepath.Join(testTempDir(t), "backend-a")
	rootB := filepath.Join(testTempDir(t), "backend-b")
	for _, root := range []string{rootA, rootB} {
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	backendA := createBackendViaAPI(t, env, map[string]any{
		"name": "Backend A", "kind": "local", "enabled": true, "root_path": rootA,
	})
	setDefaultBackendViaAPI(t, env, backendA.ID)
	if _, code, raw := startPackJobForTest(t, env, id, `{"compress":"none"}`); code != 202 {
		t.Fatalf("pack start status=%d body=%s", code, raw)
	}
	first := waitPackJob(t, env, id)
	if first.Status != "done" || first.Rebuild {
		t.Fatalf("first pack job = %+v", first)
	}

	// Switch the default target backend after the game was packed.
	backendB := createBackendViaAPI(t, env, map[string]any{
		"name": "Backend B", "kind": "local", "enabled": true, "root_path": rootB,
	})
	setDefaultBackendViaAPI(t, env, backendB.ID)

	pluginPath := filepath.Join(env.gameDir, "www", "js", "plugin.js")
	if err := os.WriteFile(pluginPath, []byte("console.log('v2');"), 0o755); err != nil {
		t.Fatal(err)
	}
	startJob, code, raw := startPackJobForTest(t, env, id, `{"compress":"none"}`)
	if code != 202 || !startJob.Rebuild {
		t.Fatalf("rebuild start status=%d job=%+v body=%s", code, startJob, raw)
	}
	rebuilt := waitPackJob(t, env, id)
	if rebuilt.Status != "done" || !rebuilt.Rebuild || rebuilt.OutputPath != first.OutputPath {
		t.Fatalf("rebuilt job = %+v want output %q", rebuilt, first.OutputPath)
	}
	if _, err := os.Stat(filepath.Join(rootB, env.game.Key+".rmopk")); !os.IsNotExist(err) {
		t.Fatalf("rebuild unexpectedly wrote into new default backend: %v", err)
	}
	stored, err := env.store.GetGame(id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RootPath != first.OutputPath || stored.BackendID != backendA.ID {
		t.Fatalf("stored game after rebuild = %+v", stored)
	}
	gfs, err := env.app.gameStorageFor(stored)
	if err != nil {
		t.Fatal(err)
	}
	got, err := gfs.ReadFile(context.Background(), "www/js/plugin.js", 0)
	if err != nil || !strings.Contains(string(got), "v2") {
		t.Fatalf("rebuilt content = %q err=%v", got, err)
	}
}

func TestPackRegenerateExplicitSourceAndValidation(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	id := env.game.ID
	cookie := []*http.Cookie{env.cookie}
	jsonHdr := jsonHeaders()

	if _, code, raw := startPackJobForTest(t, env, id, `{"compress":"none"}`); code != 202 {
		t.Fatalf("pack start status=%d body=%s", code, raw)
	}
	if job := waitPackJob(t, env, id); job.Status != "done" {
		t.Fatalf("pack job = %+v", job)
	}

	// Add an alternate directory source with different content and a different
	// web root (game files at the archive root instead of www/).
	altDir := filepath.Join(testTempDir(t), "AltRegenerate")
	if err := os.MkdirAll(filepath.Join(altDir, "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "index.html"), []byte(`<!doctype html><html><body><script src="js/rpg_core.js"></script>ALT-ROOT</body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "js", "rpg_core.js"), []byte("window.RPGMAKER_NAME='MV';"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "package.json"), []byte(`{"name":"alt","version":"2.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(id)+"/sources",
		jsonBody(t, map[string]any{"storage_kind": "local", "root_path": altDir, "label": "alt-root"}), cookie, jsonHdr)
	raw := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("add source status=%d body=%s", res.StatusCode, raw)
	}
	currentGame, err := env.store.GetGame(id)
	if err != nil {
		t.Fatal(err)
	}
	views, err := env.app.gameSourcesResponse(currentGame)
	if err != nil {
		t.Fatal(err)
	}
	var altID, activePackID int64
	for _, v := range views {
		if v.Label == "alt-root" {
			altID = v.ID
		}
		if v.Active {
			activePackID = v.ID
		}
	}
	if altID == 0 || activePackID == 0 {
		t.Fatalf("sources = %+v", views)
	}

	// Active pack source cannot be used as the rebuild source.
	if _, code, body := startPackJobForTest(t, env, id,
		`{"compress":"none","source_id":`+jsonNumber(activePackID)+`}`); code != 409 {
		t.Fatalf("active source rebuild status=%d body=%s", code, body)
	}

	// Rebuild explicitly from the alternate source; web prefix changes to ""
	// and the old pack source row for the same file is pruned.
	job, code, body := startPackJobForTest(t, env, id, `{"compress":"none","source_id":`+jsonNumber(altID)+`}`)
	if code != 202 || !job.Rebuild {
		t.Fatalf("explicit source rebuild status=%d job=%+v body=%s", code, job, body)
	}
	done := waitPackJob(t, env, id)
	if done.Status != "done" || !done.Rebuild {
		t.Fatalf("explicit source rebuild job = %+v", done)
	}
	stored, err := env.store.GetGame(id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.WebPrefix != "" || stored.RootPath != job.OutputPath {
		t.Fatalf("stored game after root-source rebuild = %+v", stored)
	}
	gfs, err := env.app.gameStorageFor(stored)
	if err != nil {
		t.Fatal(err)
	}
	got, err := gfs.ReadFile(context.Background(), "index.html", 0)
	if err != nil || !strings.Contains(string(got), "ALT-ROOT") {
		t.Fatalf("rebuilt root-source index = %q err=%v", got, err)
	}
	sources, err := env.store.ListGameSources(id)
	if err != nil {
		t.Fatal(err)
	}
	packRows := 0
	for _, src := range sources {
		if normalizeStorageKind(src.StorageKind) == storageKindPack() {
			packRows++
		}
	}
	if packRows != 1 {
		t.Fatalf("stale pack sources not pruned: %+v", sources)
	}

	// A directly registered pack with no other source cannot be rebuilt.
	extraRoot := filepath.Join(testTempDir(t), "solo-pack")
	if err := os.MkdirAll(extraRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	packSolo := filepath.Join(extraRoot, "solo.rmopk")
	if _, err := PackToFile(context.Background(), altDir, packSolo, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		t.Fatal(err)
	}
	gSolo, _, err := env.app.RegisterGame(packSolo)
	if err != nil {
		t.Fatal(err)
	}
	if _, code, body := startPackJobForTest(t, env, gSolo.ID, `{"compress":"none"}`); code != 409 {
		t.Fatalf("solo pack rebuild status=%d body=%s", code, body)
	}
}

func TestPackRegenerateReplacesExistingS3Object(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "target-bucket")
	env.setupAndRegister()
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "S3", "kind": "s3", "enabled": true,
		"endpoint": srv.URL, "region": "garage", "bucket": "target-bucket", "prefix": "packed",
		"access_key": "ak", "secret_key": "sk", "path_style": true,
	})
	setDefaultBackendViaAPI(t, env, backend.ID)
	if _, code, raw := startPackJobForTest(t, env, env.game.ID, `{"compress":"none"}`); code != 202 {
		t.Fatalf("pack start status=%d body=%s", code, raw)
	}
	first := waitPackJob(t, env, env.game.ID)
	if first.Status != "done" || first.Rebuild {
		t.Fatalf("first pack job = %+v", first)
	}
	bucket, key, ok := parseS3Ref(first.OutputPath)
	if !ok || bucket != "target-bucket" || key == "" {
		t.Fatalf("pack output path = %q", first.OutputPath)
	}
	if _, ok := fake.get(key); !ok {
		t.Fatalf("pack object %q missing after initial conversion", key)
	}

	// Switch the default backend; the regenerated pack must still replace the
	// existing S3 object rather than write into the new default backend.
	other, otherSrv := newFakeS3(t, "other-bucket")
	backendB := createBackendViaAPI(t, env, map[string]any{
		"name": "Other S3", "kind": "s3", "enabled": true,
		"endpoint": otherSrv.URL, "region": "garage", "bucket": "other-bucket", "prefix": "other",
		"access_key": "ak", "secret_key": "sk", "path_style": true,
	})
	setDefaultBackendViaAPI(t, env, backendB.ID)

	if err := os.WriteFile(filepath.Join(env.gameDir, "www", "js", "plugin.js"), []byte("console.log('s3-v2');"), 0o755); err != nil {
		t.Fatal(err)
	}
	start, code, raw := startPackJobForTest(t, env, env.game.ID, `{"compress":"none"}`)
	if code != 202 || !start.Rebuild || start.OutputPath != first.OutputPath {
		t.Fatalf("rebuild start status=%d job=%+v body=%s", code, start, raw)
	}
	rebuilt := waitPackJob(t, env, env.game.ID)
	if rebuilt.Status != "done" || rebuilt.OutputPath != first.OutputPath {
		t.Fatalf("rebuilt job = %+v", rebuilt)
	}
	if data, ok := fake.get(key); !ok || !strings.HasPrefix(string(data), packHeaderMagic) {
		t.Fatalf("replaced pack object missing/invalid (ok=%v len=%d)", ok, len(data))
	}
	for _, k := range other.keys() {
		if strings.HasPrefix(k, "other/") {
			t.Fatalf("rebuild unexpectedly wrote to new default S3 backend: %s", k)
		}
	}
	stored, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RootPath != first.OutputPath || stored.BackendID != backend.ID {
		t.Fatalf("stored game after S3 rebuild = %+v", stored)
	}
	gfs, err := env.app.gameStorageFor(stored)
	if err != nil {
		t.Fatal(err)
	}
	got, err := gfs.ReadFile(context.Background(), "www/js/plugin.js", 0)
	if err != nil || !strings.Contains(string(got), "s3-v2") {
		t.Fatalf("rebuilt S3 content = %q err=%v", got, err)
	}
}

func TestExistingPackDeliveryPreservesSMBBackend(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "SMB", "kind": "smb", "enabled": true,
		"host": "127.0.0.1", "port": 445, "share": "games", "base_path": "packs",
		"username": "u", "password": "p",
	})
	root := canonicalSMBRoot(backend.ID, "nested/game.rmopk")
	g := env.game
	g.StorageKind = storageKindPack()
	g.RootPath = root
	g.BackendID = backend.ID
	d, err := env.app.existingPackDelivery(g)
	if err != nil {
		t.Fatal(err)
	}
	if d.kind != storageBackendKindSMB || d.backendID != backend.ID || d.smbKey != "nested/game.rmopk" || d.rootPath != root {
		t.Fatalf("SMB existing delivery = %+v (want root %s)", d, root)
	}
}
