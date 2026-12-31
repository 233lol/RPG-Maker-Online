package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"rpgmaker-online/internal/packfmt"
)

func TestPackfmtStreamWriter(t *testing.T) {
	base := testTempDir(t)
	src := filepath.Join(base, "game")
	mustWrite := func(rel, content string) {
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("www/index.html", "<html><script src=\"js/rpg_core.js\"></script></html>")
	mustWrite("www/js/rpg_core.js", "window.RPGMAKER_NAME='MV';\n"+strings.Repeat("var data = 'hello world'; // compressible\n", 200))
	mustWrite("www/data/System.json", `{"gameTitle":"Stream"}`)
	mustWrite("package.json", `{"name":"stream-game"}`)

	var buf bytes.Buffer
	sw, err := packfmt.NewStreamWriter(&buf, packfmt.WriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	dummy := filepath.Join(base, "out.rmopk")
	opts := packBuildOptions{Write: packfmt.WriteOptions{Compress: "auto"}, Force: true}
	if err := packDirectory(context.Background(), sw, src, dummy, opts); err != nil {
		t.Fatal(err)
	}
	if err := sw.Finalize(); err != nil {
		t.Fatal(err)
	}
	header := sw.FinalHeader()
	if len(header) != packHeaderSize {
		t.Fatalf("header len = %d, want %d", len(header), packHeaderSize)
	}
	data := append([]byte(nil), buf.Bytes()...)
	if len(data) < packHeaderSize {
		t.Fatalf("stream output too small: %d", len(data))
	}
	copy(data[:packHeaderSize], header)
	outPath := filepath.Join(base, "game.rmopk")
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	srcPack := newLocalPackSource(outPath)
	idx, err := loadPackIndexUncached(context.Background(), srcPack)
	if err != nil {
		t.Fatalf("load index: %v", err)
	}
	if len(idx.Entries) != 4 {
		t.Fatalf("entries = %d, want 4", len(idx.Entries))
	}
	pfs := newPackGameFS(srcPack, newPackRuntimeCache(Config{DataDir: base}), "", 0)
	meta, ok := detectGameFS(context.Background(), pfs, "game")
	if !ok || !strings.EqualFold(meta.Engine, "mv") {
		t.Fatalf("detect = %+v ok=%v", meta, ok)
	}
	got, err := pfs.ReadFile(context.Background(), "www/data/System.json", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "Stream") {
		t.Fatalf("unexpected file content: %q", got)
	}
}

type remoteTestSetup struct {
	env     *testEnv
	agent   *nodeAgent
	server  *httptest.Server
	backend int64
	game    Game
	hubStop context.CancelFunc
}

func newRemoteTestSetup(t *testing.T, connectMode, packMode string) *remoteTestSetup {
	t.Helper()
	env := newTestEnv(t)
	env.setupAndRegister()
	base := testTempDir(t)
	agentCfg := nodeAgentConfig{
		NodeID: "node-test", Token: "secret-token",
		Roots:    map[string]string{"games": filepath.Dir(env.gameDir)},
		CacheDir: filepath.Join(base, "cache"), CacheMaxMB: 64, CacheTTLHours: 24,
	}
	if err := os.MkdirAll(agentCfg.CacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agent := newNodeAgent(agentCfg)
	server := httptest.NewServer(agent.httpHandler())
	t.Cleanup(server.Close)

	cfg := StorageBackendConfig{
		NodeID: "node-test", Token: "secret-token", Root: "games",
		ConnectMode: connectMode, PackMode: packMode,
	}
	if connectMode != "reverse" {
		cfg.Endpoint = server.URL
	}
	configJSON, err := env.app.encodeBackendConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := env.store.CreateStorageBackend("远程节点", storageBackendKindRemote, true, configJSON)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.reloadBackends(); err != nil {
		t.Fatal(err)
	}
	setup := &remoteTestSetup{env: env, agent: agent, server: server, backend: rec.ID}
	if connectMode == "reverse" {
		hubServer := httptest.NewServer(env.app.nodeHub.handler())
		t.Cleanup(hubServer.Close)
		wsURL := "ws://" + strings.TrimPrefix(hubServer.URL, "http://") + nodeHubWSPath
		agent.cfg.MainURL = wsURL
		ctx, cancel := context.WithCancel(context.Background())
		setup.hubStop = cancel
		go agent.runReverseLoop(ctx)
		t.Cleanup(cancel)
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, _, ok := env.app.nodeHub.sessionStatus("node-test"); ok {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("reverse node did not connect")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	g, _, err := env.app.RegisterGameWithBackend(canonicalRemoteRoot(rec.ID, "FixtureGame"), rec.ID)
	if err != nil {
		t.Fatalf("register remote game: %v", err)
	}
	if normalizeStorageKind(g.StorageKind) != storageKindRemote() {
		t.Fatalf("storage kind = %q", g.StorageKind)
	}
	setup.game = g
	return setup
}

func (s *remoteTestSetup) assertReadable(t *testing.T) {
	t.Helper()
	fs, err := s.env.app.gameStorageFor(s.game)
	if err != nil {
		t.Fatalf("gameStorageFor: %v", err)
	}
	data, err := fs.ReadFile(context.Background(), "package.json", 0)
	if err != nil {
		t.Fatalf("read package.json: %v", err)
	}
	if !strings.Contains(string(data), "fixture") {
		t.Fatalf("unexpected content: %q", data)
	}
	rc, info, err := fs.Open(context.Background(), "www/js/plugin.js", 5, 4)
	if err != nil {
		t.Fatalf("open range: %v", err)
	}
	part, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(part) != "le.l" || info.Size == 0 {
		t.Fatalf("range read = %q info=%+v", part, info)
	}
	entries, err := fs.List(context.Background(), "www")
	if err != nil || len(entries) == 0 {
		t.Fatalf("list www: %v entries=%v", err, entries)
	}
}

func TestRemoteNodeForwardStorageRead(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	s.assertReadable(t)
	cands, err := s.env.app.ScanRemoteBackendGames(s.backend, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 || !cands[0].Already {
		t.Fatalf("scan candidates = %+v", cands)
	}
	if err := s.env.app.checkRemoteBackendForTest(context.Background(), s.backend); err != nil {
		t.Fatalf("check backend: %v", err)
	}
}

func TestRemoteNodeReverseStorageRead(t *testing.T) {
	s := newRemoteTestSetup(t, "reverse", "auto")
	s.assertReadable(t)
}

func (a *App) checkRemoteBackendForTest(ctx context.Context, id int64) error {
	target, err := a.resolveRemoteTarget(id)
	if err != nil {
		return err
	}
	client, err := target.client(a)
	if err != nil {
		return err
	}
	_, err = client.Info(ctx)
	return err
}

func (s *remoteTestSetup) runPack(t *testing.T) PackJob {
	t.Helper()
	body := jsonBody(t, map[string]string{"compress": "auto"})
	res := s.env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+strconv.FormatInt(s.game.ID, 10)+"/pack", body, []*http.Cookie{s.env.cookie}, map[string]string{
		"Content-Type": "application/json", "Origin": "http://localhost",
	})
	if res.StatusCode != 202 {
		t.Fatalf("start pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	_ = readBody(t, res)
	deadline := time.Now().Add(20 * time.Second)
	for {
		res := s.env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+strconv.FormatInt(s.game.ID, 10)+"/pack", nil, []*http.Cookie{s.env.cookie}, nil)
		var payload struct {
			Job *PackJob `json:"job"`
		}
		raw, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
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

func TestRemoteGameSourceArchiveAndGuards(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	cookie := []*http.Cookie{s.env.cookie}
	headers := jsonHeaders()

	// Remote archive files can be added as switchable storage sources.
	zipPath := filepath.Join(filepath.Dir(s.env.gameDir), "remote-source.zip")
	if err := os.WriteFile(zipPath, makeGameZip(t, "remote-source-marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := fmt.Sprintf("remote://%d/remote-source.zip", s.backend)
	res := s.env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+strconv.FormatInt(s.game.ID, 10)+"/sources",
		jsonBody(t, map[string]any{"storage_kind": "zip", "storage_backend_id": s.backend, "root_path": root, "label": "Remote zip"}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("add remote archive source status=%d body=%s", res.StatusCode, body)
	}
	var added gameSourcesTestResponse
	if err := json.Unmarshal([]byte(body), &added); err != nil {
		t.Fatalf("decode remote source: %v body=%s", err, body)
	}
	if added.Source.ID == 0 || added.Source.StorageKind != storageKindZip() || added.Source.RootPath != root || added.Source.Active {
		t.Fatalf("added remote archive source = %+v", added.Source)
	}

	// Remote games reject local save import and upload-to-S3 actions clearly.
	res = s.env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+strconv.FormatInt(s.game.ID, 10)+"/import-local-saves", nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 400 || !strings.Contains(body, "不能从原目录导入存档") {
		t.Fatalf("remote import-local-saves status=%d body=%s", res.StatusCode, body)
	}
	res = s.env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+strconv.FormatInt(s.game.ID, 10)+"/upload-s3", jsonBody(t, map[string]any{}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 409 || !strings.Contains(body, "游戏已在远程存储中") {
		t.Fatalf("remote upload-s3 status=%d body=%s", res.StatusCode, body)
	}

	// Selecting the remote archive source and converting it to .rmopk works.
	res = s.env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+strconv.FormatInt(s.game.ID, 10)+"/sources/"+jsonNumber(added.Source.ID)+"/select", nil, cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("select remote archive source status=%d body=%s", res.StatusCode, body)
	}
	job := s.runPack(t)
	if job.Status != "done" {
		t.Fatalf("remote archive pack job = %+v", job)
	}
}

func TestRemoteNodePackStreamForward(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	job := s.runPack(t)
	if job.TransferMode != "stream" {
		t.Fatalf("transfer mode = %q, want stream", job.TransferMode)
	}
	if job.Status != "done" || job.TotalFiles == 0 {
		t.Fatalf("job = %+v", job)
	}
	g, err := s.env.store.GetGame(s.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if normalizeStorageKind(g.StorageKind) != storageKindPack() {
		t.Fatalf("storage kind = %q, want pack", g.StorageKind)
	}
	if _, err := os.Stat(g.RootPath); err != nil {
		t.Fatalf("pack output missing: %v", err)
	}
	fs, err := s.env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(context.Background(), "package.json", 0)
	if err != nil || !strings.Contains(string(data), "fixture") {
		t.Fatalf("read pack file: %v %q", err, data)
	}
}

func TestRemoteNodePackCachedForward(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "cached")
	job := s.runPack(t)
	if job.TransferMode != "cached" {
		t.Fatalf("transfer mode = %q, want cached", job.TransferMode)
	}
	if job.Status != "done" {
		t.Fatalf("job = %+v", job)
	}
	g, err := s.env.store.GetGame(s.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if normalizeStorageKind(g.StorageKind) != storageKindPack() {
		t.Fatalf("storage kind = %q", g.StorageKind)
	}
	fs, err := s.env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(context.Background(), "www/data/System.json", 0)
	if err != nil || !strings.Contains(string(data), "gameTitle") {
		t.Fatalf("read pack file: %v %q", err, data)
	}
	// Cached pack should be deleted from the node after successful delivery.
	entries, _ := os.ReadDir(s.agent.cfg.CacheDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".rmopk") {
			t.Fatalf("node cache not cleaned: %s", e.Name())
		}
	}
}

func TestRemoteNodePackStreamReverse(t *testing.T) {
	s := newRemoteTestSetup(t, "reverse", "auto")
	job := s.runPack(t)
	if job.TransferMode != "stream" {
		t.Fatalf("transfer mode = %q, want stream", job.TransferMode)
	}
	if job.Status != "done" {
		t.Fatalf("job = %+v", job)
	}
	g, err := s.env.store.GetGame(s.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := s.env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadFile(context.Background(), "package.json", 0); err != nil {
		t.Fatalf("read pack over reverse: %v", err)
	}
}

func TestRemoteNodePackCachedReverse(t *testing.T) {
	s := newRemoteTestSetup(t, "reverse", "cached")
	job := s.runPack(t)
	if job.TransferMode != "cached" {
		t.Fatalf("transfer mode = %q, want cached", job.TransferMode)
	}
	g, err := s.env.store.GetGame(s.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := s.env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(context.Background(), "package.json", 0)
	if err != nil || !strings.Contains(string(data), "fixture") {
		t.Fatalf("read cached pack over reverse: %v %q", err, data)
	}
}

func TestRemotePackModeAutoSelection(t *testing.T) {
	target := &remoteTarget{cfg: StorageBackendConfig{PackMode: "auto"}}
	if mode, err := chooseRemotePackMode(target, &packDelivery{kind: storageBackendKindLocal}); err != nil || mode != "stream" {
		t.Fatalf("local auto = %q, %v", mode, err)
	}
	if mode, err := chooseRemotePackMode(target, &packDelivery{kind: storageBackendKindS3}); err != nil || mode != "cached" {
		t.Fatalf("s3 auto = %q, %v", mode, err)
	}
	if mode, err := chooseRemotePackMode(target, &packDelivery{kind: storageBackendKindSMB, smbLocalTemp: true}); err != nil || mode != "cached" {
		t.Fatalf("smb temp auto = %q, %v", mode, err)
	}
	if mode, err := chooseRemotePackMode(target, &packDelivery{kind: storageBackendKindSMB}); err != nil || mode != "stream" {
		t.Fatalf("smb direct auto = %q, %v", mode, err)
	}
	forced := &remoteTarget{cfg: StorageBackendConfig{PackMode: "stream"}}
	if _, err := chooseRemotePackMode(forced, &packDelivery{kind: storageBackendKindS3}); err == nil {
		t.Fatal("forced stream on S3 should fail")
	}
}

func TestRemoteNodeAssetMemoryCacheAndCoalescing(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	rt := issueRuntimeCookieForTest(t, s.env, s.game)
	if res := s.env.request(http.MethodGet, s.game.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt}, nil); res.StatusCode != 200 {
		body := readBody(t, res)
		t.Fatalf("first remote asset status=%d body=%s", res.StatusCode, body)
	} else {
		res.Body.Close()
	}
	stats := s.env.app.s3Stats()
	if len(stats.Backends) != 1 || stats.Backends[0].Kind != storageBackendKindRemote || stats.Backends[0].Remote == nil || stats.Backends[0].Remote.FileCache.Entries < 1 {
		t.Fatalf("remote backend cache stats = %+v", stats.Backends)
	}
	// With the node unreachable, a small hot asset still comes from the
	// per-backend memory cache.
	s.server.Close()
	if res := s.env.request(http.MethodGet, s.game.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt}, nil); res.StatusCode != 200 {
		body := readBody(t, res)
		t.Fatalf("cached remote asset status=%d body=%s", res.StatusCode, body)
	} else {
		res.Body.Close()
	}
}

func TestRemoteNodeReadFileStreamsRawBytes(t *testing.T) {
	for _, mode := range []string{"forward", "reverse"} {
		t.Run(mode, func(t *testing.T) {
			s := newRemoteTestSetup(t, mode, "auto")
			target, err := s.env.app.resolveRemoteTarget(s.backend)
			if err != nil {
				t.Fatal(err)
			}
			client, err := target.client(s.env.app)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			root := target.rootName()
			data, err := client.ReadFile(ctx, root, "FixtureGame/package.json", 0)
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			if !strings.Contains(string(data), "fixture") {
				t.Fatalf("unexpected data: %q", data)
			}
			trunc, err := client.ReadFile(ctx, root, "FixtureGame/www/js/plugin.js", 7)
			if err != nil {
				t.Fatalf("truncated ReadFile: %v", err)
			}
			if string(trunc) != "console" {
				t.Fatalf("truncated ReadFile = %q, want %q", trunc, "console")
			}
			if _, err := client.ReadFile(ctx, root, "FixtureGame/no-such-file", 0); !errors.Is(err, errGameFileNotFound) {
				t.Fatalf("missing ReadFile err = %v, want not found", err)
			}
		})
	}
}

func TestRemoteNodeListIncludesFileMetadata(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	target, err := s.env.app.resolveRemoteTarget(s.backend)
	if err != nil {
		t.Fatal(err)
	}
	client, err := target.client(s.env.app)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := client.List(context.Background(), target.rootName(), "FixtureGame/www/js")
	if err != nil {
		t.Fatal(err)
	}
	var plugin *gameDirEntry
	for i := range entries {
		if entries[i].Name == "plugin.js" {
			plugin = &entries[i]
			break
		}
	}
	if plugin == nil {
		t.Fatalf("plugin.js missing from list: %+v", entries)
	}
	if plugin.Size != int64(len("console.log('plugin');")) {
		t.Fatalf("plugin.js size = %d", plugin.Size)
	}
	if plugin.ModTime.IsZero() || plugin.ETag == "" {
		t.Fatalf("plugin.js metadata missing: %+v", plugin)
	}
}

func TestRemoteNodeCachesFilesUpToConfiguredEntryLimit(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	fs, err := s.env.app.gameStorageFor(s.game)
	if err != nil {
		t.Fatal(err)
	}
	limit, ok := fs.(interface{ CachedFileLimit() int64 })
	if !ok || limit.CachedFileLimit() != s.env.app.cfg.S3CacheEntryLimit() {
		t.Fatalf("remote CachedFileLimit = %v (ok=%v), want %d", limit, ok, s.env.app.cfg.S3CacheEntryLimit())
	}
	// 2 MiB is above the old 1 MiB serving fallback but below the configured
	// 8 MiB entry limit, so it must be cached in memory.
	big := bytes.Repeat([]byte("0123456789abcdef"), 2<<16)
	if err := os.WriteFile(filepath.Join(s.env.gameDir, "www", "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	rt := issueRuntimeCookieForTest(t, s.env, s.game)
	res := s.env.request(http.MethodGet, s.game.Key+".localhost", "/big.bin", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("big asset status=%d", res.StatusCode)
	}
	got := readBody(t, res)
	if len(got) != len(big) {
		t.Fatalf("big asset size=%d, want %d", len(got), len(big))
	}
	s.server.Close()
	res = s.env.request(http.MethodGet, s.game.Key+".localhost", "/big.bin", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("cached big asset offline status=%d", res.StatusCode)
	}
	res.Body.Close()
}

func TestRemoteNodeNegativeCacheAvoidsRepeatRequests(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	rt := issueRuntimeCookieForTest(t, s.env, s.game)
	res := s.env.request(http.MethodGet, s.game.Key+".localhost", "/missing-asset.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("missing asset status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
	target, err := s.env.app.resolveRemoteTarget(s.backend)
	if err != nil {
		t.Fatal(err)
	}
	if target.missing == nil || target.missing.Stats().Entries == 0 {
		t.Fatalf("missing cache was not populated: %+v", target.missing)
	}
	s.server.Close()
	res = s.env.request(http.MethodGet, s.game.Key+".localhost", "/missing-asset.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("negative cached missing asset offline status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
}

func TestRemoteNodeLargeFileBlockCache(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	target, err := s.env.app.resolveRemoteTarget(s.backend)
	if err != nil {
		t.Fatal(err)
	}
	target.maxEntryBytes = 1024 // force the range-block cache path for a small test file
	data := bytes.Repeat([]byte("0123456789abcdef"), 2<<16)
	if err := os.WriteFile(filepath.Join(s.env.gameDir, "www", "large.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := s.env.app.gameStorageFor(s.game)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rc, info, err := fs.Open(ctx, "www/large.bin", 0, -1)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	first, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || len(first) != len(data) || !bytes.Equal(first, data) {
		t.Fatalf("first read: err=%v len=%d want=%d", err, len(first), len(data))
	}
	if info.Size != int64(len(data)) {
		t.Fatalf("info.Size = %d, want %d", info.Size, len(data))
	}
	// The sequential read tees completed 1 MiB blocks into memory; with the
	// node offline a ranged seek inside a cached block must still succeed.
	s.server.Close()
	rc, _, err = fs.Open(ctx, "www/large.bin", 1<<20+123, 4096)
	if err != nil {
		t.Fatalf("cached range open: %v", err)
	}
	part, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("cached range read: %v", err)
	}
	if !bytes.Equal(part, data[1<<20+123:1<<20+123+4096]) {
		t.Fatalf("cached range content mismatch (len=%d)", len(part))
	}
}
