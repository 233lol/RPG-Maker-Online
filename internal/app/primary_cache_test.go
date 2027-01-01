package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupS3PrimaryBackendForTest(t *testing.T, env *testEnv) (StorageBackendView, *fakeS3) {
	t.Helper()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	fake, srv := newFakeS3(t, "cache-bucket")
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{
			"name": "S3 主存储", "kind": "s3", "enabled": true,
			"endpoint": srv.URL, "region": "garage", "bucket": "cache-bucket", "prefix": "rmo",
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
	return backend, fake
}

func setPrimaryCacheSettingsForTest(t *testing.T, env *testEnv, auto bool, maxMB int) PrimaryCacheState {
	t.Helper()
	res := env.request(http.MethodPut, "localhost", "/api/v1/admin/primary-cache/settings",
		jsonBody(t, map[string]any{"auto_cache": auto, "max_mb": maxMB}), []*http.Cookie{env.cookie}, jsonHeaders())
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("save cache settings status=%d body=%s", res.StatusCode, body)
	}
	var state PrimaryCacheState
	if err := json.Unmarshal([]byte(body), &state); err != nil {
		t.Fatalf("decode cache settings: %v body=%s", err, body)
	}
	return state
}

func gameCacheStatusForTest(t *testing.T, env *testEnv, gameID int64) map[string]any {
	t.Helper()
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(gameID)+"/primary-cache", nil, []*http.Cookie{env.cookie}, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("game cache status=%d body=%s", res.StatusCode, body)
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPrimaryCacheAutoAndManualForS3Directory(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	backend, fake := setupS3PrimaryBackendForTest(t, env)

	seed := map[string]string{
		"package.json":     `{"name":"cached","version":"1.0.0"}`,
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script>CACHED-INDEX</body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';window.CACHED_ASSET=1;",
		"js/plugin.js":     "console.log('plugin');",
		"data/System.json": `{"gameTitle":"Cached Game"}`,
	}
	for rel, content := range seed {
		fake.put("rmo/CachedGame/"+rel, []byte(content))
	}
	g, _, err := env.app.RegisterGameWithBackend("s3://cache-bucket/rmo/CachedGame", backend.ID)
	if err != nil {
		t.Fatal(err)
	}
	initial := setPrimaryCacheSettingsForTest(t, env, false, 64)
	if initial.AutoCache || initial.MaxMB != 64 {
		t.Fatalf("initial cache state = %+v", initial)
	}
	status := gameCacheStatusForTest(t, env, g.ID)
	if status["eligible"] != true || status["cached"] != false {
		t.Fatalf("initial game cache status = %+v", status)
	}

	// Enable automatic caching; reading the index caches that file on disk.
	setPrimaryCacheSettingsForTest(t, env, true, 64)
	rt := issueRuntimeCookieForTest(t, env, g)
	res := env.request(http.MethodGet, g.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "CACHED-INDEX") {
		t.Fatalf("online index status=%d body=%s", res.StatusCode, body)
	}
	status = gameCacheStatusForTest(t, env, g.ID)
	if status["cached"] != true || status["pinned"] != false {
		t.Fatalf("auto cache status = %+v", status)
	}
	cacheKey := primaryCacheKeyForGame(g)
	if _, err := os.Stat(filepath.Join(env.app.primaryCache.root, cacheKey, "files", "index.html")); err != nil {
		t.Fatalf("cached index file missing: %v", err)
	}

	// A browser-style open-ended Range request streams and caches the file.
	largeAsset := []byte(strings.Repeat("OggS-data-", 200000)) // ~1.8 MB
	fake.put("rmo/CachedGame/audio/theme.ogg", largeAsset)
	res = env.request(http.MethodGet, g.Key+".localhost", "/audio/theme.ogg", nil, []*http.Cookie{rt}, map[string]string{"Range": "bytes=0-"})
	gotAsset := readBody(t, res)
	if res.StatusCode != http.StatusPartialContent || len(gotAsset) != len(largeAsset) {
		t.Fatalf("range media status=%d len=%d", res.StatusCode, len(gotAsset))
	}
	if st, err := os.Stat(filepath.Join(env.app.primaryCache.root, cacheKey, "files", "audio", "theme.ogg")); err != nil || st.Size() != int64(len(largeAsset)) {
		t.Fatalf("range-streamed media was not cached: st=%v err=%v", st, err)
	}

	// Primary offline: cached index still loads, uncached asset is unavailable.
	fake.setFailAll(true)
	env.app.clearGameCaches()
	res = env.request(http.MethodGet, g.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "CACHED-INDEX") {
		t.Fatalf("offline cached index status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodGet, g.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt}, nil)
	readBody(t, res)
	if res.StatusCode != 503 {
		t.Fatalf("offline uncached asset status=%d want 503", res.StatusCode)
	}

	// Manual pin downloads the complete game, so every asset works offline.
	fake.setFailAll(false)
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/primary-cache", nil, cookie, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"pinned":true`) || !strings.Contains(body, `"complete":true`) {
		t.Fatalf("manual cache status=%d body=%s", res.StatusCode, body)
	}
	fake.setFailAll(true)
	env.app.clearGameCaches()
	for _, asset := range []string{"/", "/js/rpg_core.js", "/js/plugin.js"} {
		res = env.request(http.MethodGet, g.Key+".localhost", asset, nil, []*http.Cookie{rt}, nil)
		body = readBody(t, res)
		if res.StatusCode != 200 {
			t.Fatalf("offline pinned asset %s status=%d body=%s", asset, res.StatusCode, body)
		}
		if asset == "/js/rpg_core.js" && !strings.Contains(body, "CACHED_ASSET") {
			t.Fatalf("pinned asset body=%s", body)
		}
	}
	// Cache list exposes the pinned entry and its bytes.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/primary-cache", nil, cookie, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"pinned":true`) || !strings.Contains(body, `"game_id":`+jsonNumber(g.ID)) {
		t.Fatalf("cache listing status=%d body=%s", res.StatusCode, body)
	}

	// Removing the game cache via API makes offline access fail again.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/primary-cache", nil, cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("remove game cache status=%d", res.StatusCode)
	}
	if status := gameCacheStatusForTest(t, env, g.ID); status["cached"] != false {
		t.Fatalf("cache status after remove = %+v", status)
	}
	res = env.request(http.MethodGet, g.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	readBody(t, res)
	if res.StatusCode != 503 {
		t.Fatalf("offline index after cache removal status=%d want 503", res.StatusCode)
	}

	// Invalid settings and clearing auto cache.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/primary-cache/settings",
		jsonBody(t, map[string]any{"auto_cache": true, "max_mb": -1}), cookie, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != 400 || !strings.Contains(body, "自动缓存上限无效") {
		t.Fatalf("invalid cache settings status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/primary-cache", nil, cookie, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("clear cache status=%d", res.StatusCode)
	}
}

func TestPrimaryCacheOpenServingStreamsAndServesLocal(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	backend, fake := setupS3PrimaryBackendForTest(t, env)
	seed := map[string]string{
		"package.json":     `{"name":"cached-stream","version":"1.0.0"}`,
		"index.html":       `<!doctype html><html><body>STREAM-INDEX</body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"Cached Stream"}`,
	}
	for rel, content := range seed {
		fake.put("rmo/CacheStream/"+rel, []byte(content))
	}
	content := make([]byte, 2<<20)
	for i := range content {
		content[i] = byte(i*13 + i>>8)
	}
	key := "rmo/CacheStream/audio/big.ogg"
	fake.put(key, content)
	g, _, err := env.app.RegisterGameWithBackend("s3://cache-bucket/rmo/CacheStream", backend.ID)
	if err != nil {
		t.Fatal(err)
	}
	setPrimaryCacheSettingsForTest(t, env, true, 64)
	gfs, handled, err := env.app.primaryCachedStorageFor(g)
	if err != nil || !handled {
		t.Fatalf("primaryCachedStorageFor handled=%v err=%v", handled, err)
	}
	opener, ok := gfs.(gameServingFS)
	if !ok {
		t.Fatal("primary cached FS does not implement OpenServing")
	}
	ctx := context.Background()
	rc, info, err := opener.OpenServing(ctx, "audio/big.ogg")
	if err != nil || info.Size != int64(len(content)) {
		t.Fatalf("OpenServing info=%+v err=%v", info, err)
	}
	got, err := io.ReadAll(rc)
	closeErr := rc.Close()
	if err != nil || closeErr != nil || !bytes.Equal(got, content) {
		t.Fatalf("first stream len=%d err=%v close=%v", len(got), err, closeErr)
	}
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 1 {
		t.Fatalf("cold serving GETs=%d, want 1", gets)
	}
	cachePath := filepath.Join(env.app.primaryCache.root, primaryCacheKeyForGame(g), "files", "audio", "big.ogg")
	if st, err := os.Stat(cachePath); err != nil || st.Size() != int64(len(content)) {
		t.Fatalf("served stream was not cached: st=%v err=%v", st, err)
	}

	// Cached hits serve local file ranges without touching origin, even offline.
	fake.setFailAll(true)
	env.app.clearGameCaches()
	rc, _, err = opener.OpenServing(ctx, "audio/big.ogg")
	if err != nil {
		t.Fatalf("offline cached OpenServing: %v", err)
	}
	if pos, err := rc.Seek(1<<20, io.SeekStart); err != nil || pos != 1<<20 {
		t.Fatalf("cached seek pos=%d err=%v", pos, err)
	}
	part := make([]byte, 128<<10)
	if _, err := io.ReadFull(rc, part); err != nil || !bytes.Equal(part, content[1<<20:1<<20+len(part)]) {
		t.Fatalf("cached range mismatch err=%v", err)
	}
	_ = rc.Close()
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 1 {
		t.Fatalf("offline cached range hit origin: GETs=%d want 1", gets)
	}

	// A partial non-sequential stream must not commit a partial cache file.
	fake.setFailAll(false)
	rangeKey := "rmo/CacheStream/audio/range.ogg"
	fake.put(rangeKey, content[:512<<10])
	rc, _, err = opener.OpenServing(ctx, "audio/range.ogg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rc.Seek(64<<10, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(rc, make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()
	rangeCachePath := filepath.Join(env.app.primaryCache.root, primaryCacheKeyForGame(g), "files", "audio", "range.ogg")
	if _, err := os.Stat(rangeCachePath); !os.IsNotExist(err) {
		t.Fatalf("partial range stream committed cache file: err=%v", err)
	}
}

func TestPrimaryCacheArchiveS3AutoAndOffline(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	backend, fake := setupS3PrimaryBackendForTest(t, env)

	// Build a real .rmopk pack from the fixture and store it as a single S3 object.
	packPath := filepath.Join(t.TempDir(), "Archived.rmopk")
	if _, err := PackToFile(context.Background(), env.gameDir, packPath, packBuildOptions{Write: packWriteOptions{Compress: "none"}}); err != nil {
		t.Fatal(err)
	}
	packData, err := os.ReadFile(packPath)
	if err != nil {
		t.Fatal(err)
	}
	fake.put("rmo/arch/Archived.rmopk", packData)
	g, _, err := env.app.RegisterGameWithBackend("s3://cache-bucket/rmo/arch/Archived.rmopk", backend.ID)
	if err != nil {
		t.Fatal(err)
	}
	setPrimaryCacheSettingsForTest(t, env, true, 128)
	rt := issueRuntimeCookieForTest(t, env, g)
	env.app.clearGameCaches()

	// Automatic cache downloads the whole archive on first access.
	res := env.request(http.MethodGet, g.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("archive online status=%d body=%s", res.StatusCode, body)
	}
	cacheKey := primaryCacheKeyForGame(g)
	archiveCache := filepath.Join(env.app.primaryCache.root, cacheKey, "archive.bin")
	if st, err := os.Stat(archiveCache); err != nil || st.Size() != int64(len(packData)) {
		t.Fatalf("cached archive missing or wrong size: %v", err)
	}

	// Primary offline: pack reads come from the local archive copy.
	fake.setFailAll(true)
	env.app.clearGameCaches()
	for _, asset := range []string{"/", "/js/rpg_core.js", "/js/plugin.js"} {
		res = env.request(http.MethodGet, g.Key+".localhost", asset, nil, []*http.Cookie{rt}, nil)
		body = readBody(t, res)
		if res.StatusCode != 200 {
			t.Fatalf("offline archive asset %s status=%d body=%s", asset, res.StatusCode, body)
		}
	}
	// Disabling auto cache still uses the existing local copy while offline.
	setPrimaryCacheSettingsForTest(t, env, false, 128)
	env.app.clearGameCaches()
	res = env.request(http.MethodGet, g.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("offline archive with auto off status=%d", res.StatusCode)
	}
	// Removing cache and auto disabled -> origin unavailable -> 503.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/primary-cache", nil, []*http.Cookie{env.cookie}, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("remove archive cache status=%d", res.StatusCode)
	}
	env.app.clearGameCaches()
	res = env.request(http.MethodGet, g.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
	readBody(t, res)
	if res.StatusCode != 503 {
		t.Fatalf("offline archive without cache status=%d want 503", res.StatusCode)
	}
}

func TestPrimaryCacheLimitSkipsOversizeAndEvictsOldest(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	setPrimaryCacheSettingsForTest(t, env, true, 1) // 1 MiB
	c := env.app.primaryCache
	if err := os.MkdirAll(c.root, 0o755); err != nil {
		t.Fatal(err)
	}
	g1 := Game{ID: 201, Key: "a1", Name: "A1", StorageKind: storageKindS3(), BackendID: 1, S3Bucket: "b", S3Prefix: "a1", RootPath: "s3://b/a1"}
	g2 := Game{ID: 202, Key: "a2", Name: "A2", StorageKind: storageKindS3(), BackendID: 1, S3Bucket: "b", S3Prefix: "a2", RootPath: "s3://b/a2"}
	k1 := primaryCacheKeyForGame(g1)
	k2 := primaryCacheKeyForGame(g2)
	// A single file larger than the limit is not cached automatically.
	env.app.primaryCachePutFile(g1, k1, "huge.bin", make([]byte, 2<<20), gameFileInfo{Size: 2 << 20})
	if c.hasRenderableContent(k1) {
		t.Fatalf("oversize file should not be cached")
	}
	env.app.primaryCachePutFile(g1, k1, "one.bin", make([]byte, 700<<10), gameFileInfo{Size: 700 << 10})
	if !c.hasRenderableContent(k1) {
		t.Fatalf("first entry was not cached")
	}
	// Make the first entry clearly older, then cache a second entry that pushes
	// the unpinned total over the limit.
	c.mu.Lock()
	if m := c.loadMetaLocked(k1); m != nil {
		m.LastAccess = 1
		if err := c.saveMetaLocked(k1, m); err != nil {
			c.mu.Unlock()
			t.Fatal(err)
		}
	}
	c.mu.Unlock()
	env.app.primaryCachePutFile(g2, k2, "two.bin", make([]byte, 700<<10), gameFileInfo{Size: 700 << 10})
	if !c.hasRenderableContent(k2) {
		t.Fatalf("newer entry was not cached")
	}
	if c.hasRenderableContent(k1) {
		t.Fatalf("older entry should be evicted by the cache size limit")
	}
	if _, err := os.Stat(c.dir(k1)); !os.IsNotExist(err) {
		t.Fatalf("evicted cache directory still exists: %v", err)
	}
}

func TestPrimaryCacheBatchesMetadataAndPersistsAllFiles(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	setPrimaryCacheSettingsForTest(t, env, true, 0)
	c := env.app.primaryCache
	if err := os.MkdirAll(c.root, 0o755); err != nil {
		t.Fatal(err)
	}
	g := Game{ID: 301, Key: "batch", Name: "Batch", StorageKind: storageKindS3(), BackendID: 1, RootPath: "s3://b/batch"}
	key := cKeyForTest(t, env, g, "batch")
	for i := 0; i < 20; i++ {
		rel := "files/f" + jsonNumber(int64(i)) + ".txt"
		data := []byte("payload")
		if err := c.commitFileTemp(key, g, rel, writeTempTestFile(t, c.root, data), int64(len(data)), gameFileInfo{Size: int64(len(data))}, 0, false); err != nil {
			t.Fatalf("commit %d: %v", i, err)
		}
	}
	c.flushMetaNow()
	c.mu.Lock()
	raw, err := os.ReadFile(c.metaPath(key))
	c.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var meta primaryCacheMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	if len(meta.Files) != 20 || meta.TotalBytes != 20*int64(len("payload")) {
		t.Fatalf("persisted meta files=%d total=%d", len(meta.Files), meta.TotalBytes)
	}
	// A fresh store loads all batched entries from disk.
	reloaded := newPrimaryCacheStore(c.root)
	reloaded.mu.Lock()
	m := reloaded.loadMetaLocked(key)
	reloaded.mu.Unlock()
	if m == nil || len(m.Files) != 20 || m.TotalBytes != meta.TotalBytes {
		t.Fatalf("reloaded meta = %+v", m)
	}
}

func TestPrimaryCacheRevalidatesSourceAndRefreshClearsCache(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	backend, fake := setupS3PrimaryBackendForTest(t, env)
	indexOld := `<!doctype html><html><head><title>OLD-CONTENT-AA</title></head><body><script src="js/rpg_core.js"></script></body></html>`
	seed := map[string]string{
		"package.json":     `{"name":"revalidate","version":"1.0.0"}`,
		"index.html":       indexOld,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"js/plugin.js":     "console.log('plugin');",
		"data/System.json": `{"gameTitle":"Revalidate Game"}`,
	}
	for rel, content := range seed {
		fake.put("rmo/RevalidateGame/"+rel, []byte(content))
	}
	g, _, err := env.app.RegisterGameWithBackend("s3://cache-bucket/rmo/RevalidateGame", backend.ID)
	if err != nil {
		t.Fatal(err)
	}
	setPrimaryCacheSettingsForTest(t, env, true, 64)
	rt := issueRuntimeCookieForTest(t, env, g)
	getIndex := func() string {
		t.Helper()
		res := env.request(http.MethodGet, g.Key+".localhost", "/", nil, []*http.Cookie{rt}, nil)
		body := readBody(t, res)
		if res.StatusCode != 200 {
			t.Fatalf("index status=%d body=%s", res.StatusCode, body)
		}
		return body
	}
	if body := getIndex(); !strings.Contains(body, "OLD-CONTENT-AA") {
		t.Fatalf("initial index body = %s", body)
	}
	if status := gameCacheStatusForTest(t, env, g.ID); status["cached"] != true {
		t.Fatalf("expected cached entry, got %+v", status)
	}

	// Update the remote file (same size) and expire the validation window.
	indexNew := strings.Replace(indexOld, "OLD-CONTENT-AA", "NEW-CONTENT-BB", 1)
	fake.put("rmo/RevalidateGame/index.html", []byte(indexNew))
	key := primaryCacheKeyForGame(g)
	env.app.primaryCache.mu.Lock()
	env.app.primaryCache.validated[key] = 0
	env.app.primaryCache.mu.Unlock()
	env.app.clearGameCaches()
	if body := getIndex(); !strings.Contains(body, "NEW-CONTENT-BB") {
		t.Fatalf("stale cached index still served: %s", body)
	}

	// RefreshGame drops the primary cache for the game so it is rebuilt only
	// from the current source content.
	if _, err := env.app.RefreshGame(g.ID); err != nil {
		t.Fatal(err)
	}
	if status := gameCacheStatusForTest(t, env, g.ID); status["cached"] != false {
		t.Fatalf("RefreshGame did not clear primary cache: %+v", status)
	}
}

func TestPrimaryCacheSettingsPersistAndClear(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}

	// Defaults when unset.
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/primary-cache", nil, cookie, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"max_mb":`+jsonNumber(defaultPrimaryCacheMaxMB)) || !strings.Contains(body, `"auto_cache":false`) {
		t.Fatalf("default cache state status=%d body=%s", res.StatusCode, body)
	}
	state := setPrimaryCacheSettingsForTest(t, env, true, 0)
	if !state.AutoCache || state.MaxMB != 0 {
		t.Fatalf("saved state = %+v", state)
	}
	raw, err := env.store.GetAppSetting(settingPrimaryCacheMaxMB)
	if err != nil || raw != "0" {
		t.Fatalf("stored max_mb=%q err=%v", raw, err)
	}
	// Seed two synthetic entries: one pinned, one automatic.
	c := env.app.primaryCache
	if err := os.MkdirAll(c.root, 0o755); err != nil {
		t.Fatal(err)
	}
	g1 := Game{ID: 101, Key: "pin1", Name: "Pinned", StorageKind: storageKindS3(), BackendID: 1, RootPath: "s3://b/p1"}
	g2 := Game{ID: 102, Key: "auto2", Name: "Auto", StorageKind: storageKindS3(), BackendID: 1, RootPath: "s3://b/p2"}
	_ = c.commitFileTemp(cKeyForTest(t, env, g1, "pinned"), g1, "a.txt", writeTempTestFile(t, c.root, []byte("pinned-data")), 11, gameFileInfo{Size: 11}, 0, true)
	_ = c.commitFileTemp(cKeyForTest(t, env, g2, "auto"), g2, "b.txt", writeTempTestFile(t, c.root, []byte("auto-data")), 9, gameFileInfo{Size: 9}, 0, false)
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/primary-cache", nil, cookie, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"removed":1`) || !strings.Contains(body, `"pinned":true`) {
		t.Fatalf("clear unpinned status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/primary-cache?include_pinned=1", nil, cookie, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, `"entries":[]`) || strings.Contains(body, `"game_id":101`) {
		t.Fatalf("clear all status=%d body=%s", res.StatusCode, body)
	}
}

func cKeyForTest(t *testing.T, env *testEnv, g Game, label string) string {
	t.Helper()
	key := sha256hex("primary-cache-test|" + label)
	if env.app.primaryCache == nil {
		t.Fatal("primary cache not initialized")
	}
	return key
}

func writeTempTestFile(t *testing.T, root string, data []byte) string {
	t.Helper()
	f, err := os.CreateTemp(root, "seed-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

func TestPrimaryCacheCoversRemoteNodeGames(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	setPrimaryCacheSettingsForTest(t, s.env, true, 64)
	status := gameCacheStatusForTest(t, s.env, s.game.ID)
	if status["eligible"] != true || status["cached"] != false {
		t.Fatalf("remote cache status = %+v", status)
	}
	rt := issueRuntimeCookieForTest(t, s.env, s.game)
	res := s.env.request(http.MethodGet, s.game.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt}, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "plugin") {
		t.Fatalf("remote asset status=%d body=%s", res.StatusCode, body)
	}
	cacheKey := primaryCacheKeyForGame(s.game)
	cachedPath := filepath.Join(s.env.app.primaryCache.root, cacheKey, "files", "www", "js", "plugin.js")
	if _, err := os.Stat(cachedPath); err != nil {
		t.Fatalf("remote game file was not cached locally: %v", err)
	}
	// Once the node is unreachable, the cached copy keeps serving.
	s.server.Close()
	s.env.app.clearGameCaches()
	res = s.env.request(http.MethodGet, s.game.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt}, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "plugin") {
		t.Fatalf("offline remote cached asset status=%d body=%s", res.StatusCode, body)
	}
}
