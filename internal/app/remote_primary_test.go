package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemoteNodePrimaryStorageAndPack(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	cookie := []*http.Cookie{s.env.cookie}
	headers := jsonHeaders()

	// Set the remote node as primary storage (previously rejected).
	res := s.env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/primary",
		jsonBody(t, map[string]any{"backend_id": s.backend}), cookie, headers)
	if res.StatusCode != 200 {
		t.Fatalf("set remote primary status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	ps, err := s.env.app.resolvePrimaryStorage()
	if err != nil {
		t.Fatalf("resolve primary: %v", err)
	}
	if ps.kind != storageBackendKindRemote {
		t.Fatalf("primary kind = %q", ps.kind)
	}
	ctx := context.Background()
	payload := bytes.Repeat([]byte("remote-primary-"), 1024)
	if err := ps.writeFile(ctx, "images/sub/hero.bin", payload); err != nil {
		t.Fatalf("writeFile: %v", err)
	}
	got, err := ps.readFile(ctx, "images/sub/hero.bin", 0)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("readFile: err=%v len=%d", err, len(got))
	}
	if ok, err := ps.exists(ctx, "images/sub/hero.bin"); err != nil || !ok {
		t.Fatalf("exists: ok=%v err=%v", ok, err)
	}
	entries, err := ps.list(ctx, "images/sub")
	if err != nil || len(entries) != 1 || entries[0].Name != "hero.bin" || entries[0].Size != int64(len(payload)) {
		t.Fatalf("list = %+v err=%v", entries, err)
	}
	if err := ps.movePath(ctx, "images/sub/hero.bin", "images/moved.bin"); err != nil {
		t.Fatalf("movePath: %v", err)
	}
	if ok, _ := ps.exists(ctx, "images/sub/hero.bin"); ok {
		t.Fatalf("old path still exists")
	}
	if ok, _ := ps.exists(ctx, "images/moved.bin"); !ok {
		t.Fatalf("moved path missing")
	}
	if err := ps.deletePath(ctx, "images"); err != nil {
		t.Fatalf("deletePath: %v", err)
	}

	// A zip archive stored on the node can be registered and read directly.
	zipPath := filepath.Join(filepath.Dir(s.env.gameDir), "archive-game.zip")
	if err := os.WriteFile(zipPath, makeGameZip(t, "remote-zip-marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	zg, _, err := s.env.app.RegisterGameWithBackend(fmt.Sprintf("remote://%d/archive-game.zip", s.backend), s.backend)
	if err != nil {
		t.Fatalf("register remote zip: %v", err)
	}
	if normalizeStorageKind(zg.StorageKind) != storageKindZip() {
		t.Fatalf("zip storage kind = %q", zg.StorageKind)
	}
	zfs, err := s.env.app.gameStorageFor(zg)
	if err != nil {
		t.Fatalf("zip gameStorageFor: %v", err)
	}
	html, err := zfs.ReadFile(ctx, "index.html", 0)
	if err != nil || !strings.Contains(string(html), "remote-zip-marker") {
		t.Fatalf("zip read: err=%v body=%q", err, html)
	}

	// Converting the remote game into a pack writes the .rmopk to the same
	// node (primary remote storage) and keeps the game playable.
	job := s.runPack(t)
	if job.Status != "done" || job.TransferMode != "stream" {
		t.Fatalf("pack job = %+v", job)
	}
	g, err := s.env.store.GetGame(s.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if normalizeStorageKind(g.StorageKind) != storageKindPack() {
		t.Fatalf("storage kind = %q want pack", g.StorageKind)
	}
	if !strings.HasPrefix(g.RootPath, fmt.Sprintf("remote://%d/", s.backend)) {
		t.Fatalf("root path = %q", g.RootPath)
	}
	packLocal := filepath.Join(filepath.Dir(s.env.gameDir), g.Key+".rmopk")
	if _, err := os.Stat(packLocal); err != nil {
		t.Fatalf("remote pack file missing on node: %v", err)
	}
	pfs, err := s.env.app.gameStorageFor(g)
	if err != nil {
		t.Fatalf("pack gameStorageFor: %v", err)
	}
	pkg, err := pfs.ReadFile(ctx, "package.json", 0)
	if err != nil || !strings.Contains(string(pkg), "fixture") {
		t.Fatalf("pack read: err=%v body=%q", err, pkg)
	}
	// Raw archive source works for remote packs too.
	src, err := s.env.app.archiveSourceForGame(g)
	if err != nil {
		t.Fatalf("archiveSourceForGame: %v", err)
	}
	// Replacing remote content creates a local content backup for rollback.
	relKey := strings.TrimPrefix(g.RootPath, fmt.Sprintf("remote://%d/", s.backend))
	s.env.app.backupReplacedArchive(g, relKey)
	backups, err := s.env.store.ListGameContentBackups(g.ID)
	if err != nil || len(backups) != 1 || backups[0].Size <= 0 {
		t.Fatalf("remote content backup = %+v err=%v", backups, err)
	}
	head, err := src.OpenRange(ctx, 0, 12)
	if err != nil {
		t.Fatalf("archive range open: %v", err)
	}
	buf := make([]byte, 12)
	n, _ := head.Read(buf)
	_ = head.Close()
	if n == 0 || string(buf[:4]) != "RMOP" {
		t.Fatalf("unexpected pack header: %q", buf[:n])
	}
}

func runPackGameForTest(t *testing.T, env *testEnv, gameID int64) PackJob {
	t.Helper()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(gameID)+"/pack",
		jsonBody(t, map[string]string{"compress": "auto"}), []*http.Cookie{env.cookie}, jsonHeaders())
	if res.StatusCode != 202 {
		t.Fatalf("start pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	deadline := time.Now().Add(20 * time.Second)
	for {
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(gameID)+"/pack", nil, []*http.Cookie{env.cookie}, nil)
		var payload struct {
			Job *PackJob `json:"job"`
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("decode job: %v body=%s", err, raw)
		}
		if payload.Job == nil {
			t.Fatalf("no pack job: %s", raw)
		}
		if payload.Job.Status == "done" {
			return *payload.Job
		}
		if payload.Job.Status == "failed" || payload.Job.Status == "canceled" {
			t.Fatalf("pack job %s: %s", payload.Job.Status, payload.Job.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("pack job timeout: %+v", payload.Job)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRemoteNodeLocalPackToRemotePrimary(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	if err := s.env.app.setDefaultStorageBackendID(s.backend); err != nil {
		t.Fatal(err)
	}
	job := runPackGameForTest(t, s.env, s.env.game.ID)
	if job.Status != "done" {
		t.Fatalf("pack job = %+v", job)
	}
	g, err := s.env.store.GetGame(s.env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if normalizeStorageKind(g.StorageKind) != storageKindPack() || !strings.HasPrefix(g.RootPath, fmt.Sprintf("remote://%d/", s.backend)) {
		t.Fatalf("unexpected game storage: kind=%q root=%q", g.StorageKind, g.RootPath)
	}
	packLocal := filepath.Join(filepath.Dir(s.env.gameDir), g.Key+".rmopk")
	if _, err := os.Stat(packLocal); err != nil {
		t.Fatalf("remote pack file missing: %v", err)
	}
	fs, err := s.env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := fs.ReadFile(context.Background(), "www/index.html", 0); err != nil || !strings.Contains(string(data), "Fixture") {
		t.Fatalf("read pack: %v %q", err, data)
	}
}

func TestRemoteNodePackCachedToRemotePrimary(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "cached")
	if err := s.env.app.setDefaultStorageBackendID(s.backend); err != nil {
		t.Fatal(err)
	}
	// The source remote game was registered as the fixture directory on the
	// node; pack it with cached delivery onto the same node as primary storage.
	job := s.runPack(t)
	if job.Status != "done" || job.TransferMode != "cached" {
		t.Fatalf("pack job = %+v", job)
	}
	g, err := s.env.store.GetGame(s.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := s.env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := fs.ReadFile(context.Background(), "www/data/System.json", 0); err != nil || !strings.Contains(string(data), "gameTitle") {
		t.Fatalf("read cached pack: %v %q", err, data)
	}
}

func TestRemoteNodePrimaryStorageReverseWrites(t *testing.T) {
	s := newRemoteTestSetup(t, "reverse", "auto")
	if err := s.env.app.setDefaultStorageBackendID(s.backend); err != nil {
		t.Fatal(err)
	}
	ps, err := s.env.app.resolvePrimaryStorage()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := ps.writeFile(ctx, "reverse/file.txt", []byte("hello")); err != nil {
		t.Fatalf("writeFile over reverse: %v", err)
	}
	data, err := ps.readFile(ctx, "reverse/file.txt", 0)
	if err != nil || string(data) != "hello" {
		t.Fatalf("readFile over reverse: %q err=%v", data, err)
	}
	if err := ps.movePath(ctx, "reverse/file.txt", "reverse/moved.txt"); err != nil {
		t.Fatalf("movePath over reverse: %v", err)
	}
	if err := ps.deletePath(ctx, "reverse"); err != nil {
		t.Fatalf("deletePath over reverse: %v", err)
	}
}

func TestRemoteNodeTokenRotationAndStatus(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	// Node now accepts both the new token and the previous token.
	s.agent.cfg.Token = "new-token"
	s.agent.cfg.OldTokens = []string{"secret-token"}
	// Existing backend still uses the old token: old_tokens keeps it working.
	target, err := s.env.app.resolveRemoteTarget(s.backend)
	if err != nil {
		t.Fatal(err)
	}
	client, err := target.client(s.env.app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Info(context.Background()); err != nil {
		t.Fatalf("old token should still work: %v", err)
	}
	// Update the backend to the new token and keep the old one on the hub side
	// (also exercises old_tokens round-tripping through encrypted config).
	rec, err := s.env.store.GetStorageBackend(s.backend)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := s.env.app.decodeBackendConfig(rec)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Token = "new-token"
	cfg.OldTokens = []string{"secret-token"}
	encoded, err := s.env.app.encodeBackendConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.env.store.UpdateStorageBackend(rec.ID, rec.Name, rec.Kind, rec.Enabled, encoded); err != nil {
		t.Fatal(err)
	}
	if err := s.env.app.reloadBackends(); err != nil {
		t.Fatal(err)
	}
	target, err = s.env.app.resolveRemoteTarget(s.backend)
	if err != nil {
		t.Fatal(err)
	}
	if len(target.cfg.OldTokens) != 1 || target.cfg.OldTokens[0] != "secret-token" {
		t.Fatalf("decoded old tokens = %+v", target.cfg.OldTokens)
	}
	if _, ok := s.env.app.nodeHub.matchBackend("node-test", "secret-token"); !ok {
		t.Fatalf("hub should accept old token during rotation")
	}
	if _, ok := s.env.app.nodeHub.matchBackend("node-test", "wrong-token"); ok {
		t.Fatalf("hub accepted invalid token")
	}
	res := s.env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, []*http.Cookie{s.env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("overview status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var overview struct {
		RemoteNodes []RemoteNodeStatus `json:"remote_nodes"`
	}
	if err := json.NewDecoder(res.Body).Decode(&overview); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(overview.RemoteNodes) != 1 || !overview.RemoteNodes[0].Online || overview.RemoteNodes[0].NodeID != "node-test" {
		t.Fatalf("remote node overview = %+v", overview.RemoteNodes)
	}
	if overview.RemoteNodes[0].CacheMaxBytes == 0 || overview.RemoteNodes[0].LatencyMs < 0 || overview.RemoteNodes[0].LastCheckedAt == 0 {
		t.Fatalf("remote node probe details = %+v", overview.RemoteNodes[0])
	}
	var metrics strings.Builder
	s.env.app.writeMetrics(&metrics)
	if !strings.Contains(metrics.String(), "rmo_remote_nodes_online 1") || !strings.Contains(metrics.String(), "rmo_remote_node_cache_max_bytes") {
		t.Fatalf("metrics missing remote node data: %s", metrics.String())
	}
}
