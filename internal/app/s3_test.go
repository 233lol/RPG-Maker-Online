package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func attachTestS3(t *testing.T, env *testEnv, server *httptest.Server, bucket, prefix string) {
	t.Helper()
	env.cfg.S3Endpoint = server.URL
	env.cfg.S3Region = "garage"
	env.cfg.S3Bucket = bucket
	env.cfg.S3Prefix = prefix
	env.cfg.S3AccessKey = "test-access-key"
	env.cfg.S3SecretKey = "test-secret-key"
	env.cfg.S3PathStyle = true
	env.app.cfg = env.cfg
	svc, err := newS3Service(env.cfg)
	if err != nil {
		t.Fatal(err)
	}
	env.app.s3 = svc
}

func jsonHeaders() map[string]string {
	return map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
}

func TestS3ScanRegisterServeAndSync(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "test-bucket")
	attachTestS3(t, env, srv, "test-bucket", "rmo/games")

	gamePrefix := "rmo/games/mzgame"
	cssContent := "body{background:url(/img/pics/a.png)}"
	mainJS := strings.Repeat("console.log('s3 main asset');\n", 24)
	indexHTML := `<!doctype html><html><head><title>S3MZ</title></head><body><script src="js/rmmz_core.js"></script></body></html>`
	pngBytes := []byte("\x89PNG\r\n\x1a\nfake-png-bytes-0123456789")
	largePng := bytes.Repeat([]byte("0123456789abcdef"), 100000) // 1.6 MB, above the old 1 MiB threshold
	seed := map[string]string{
		"package.json":        `{"name":"s3mz","version":"3.0.0"}`,
		"index.html":          indexHTML,
		"js/rmmz_core.js":     "window.RPGMAKER_NAME='MZ';",
		"js/main.js":          mainJS,
		"css/style.css":       cssContent,
		"data/System.json":    `{"gameTitle":"云端测试"}`,
		"data/Actors.json":    `[null,{"name":"Rex"}]`,
		"data/MapInfos.json":  `[null,{"id":1,"name":"Village"}]`,
		"icon/icon.png":       string(pngBytes),
		"img/pics/a.png":      string(pngBytes),
		"img/pics/large.png":  string(largePng),
		"save/file1.rmmzsave": "desktop save",
	}
	for rel, content := range seed {
		fake.put(gamePrefix+"/"+rel, []byte(content))
	}
	// Also add a decoy non-game directory for scanning.
	fake.put("rmo/games/not-a-game/readme.txt", []byte("hello"))

	env.setupAndRegister()
	localGameID := env.game.ID
	cookie := []*http.Cookie{env.cookie}

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "s3", "prefix": "rmo/games"}), cookie, jsonHeaders())
	if res.StatusCode != 200 {
		t.Fatalf("S3 scan status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	if err := json.NewDecoder(res.Body).Decode(&scan); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(scan.Candidates) != 1 {
		t.Fatalf("S3 candidates = %+v", scan.Candidates)
	}
	cand := scan.Candidates[0]
	wantURL := "s3://test-bucket/rmo/games/mzgame"
	if cand.Path != wantURL || cand.Engine != "mz" || cand.Name != "云端测试" || cand.Version != "3.0.0" ||
		!cand.HasIcon || cand.IconPath != "icon/icon.png" || cand.StorageKind != "s3" || cand.Already {
		t.Fatalf("unexpected S3 candidate: %+v", cand)
	}

	// Registering the candidate writes only DB metadata.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"paths": []string{cand.Path}}), cookie, jsonHeaders())
	if res.StatusCode != 200 {
		t.Fatalf("register S3 game status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var reg struct {
		Added []Game `json:"added"`
	}
	_ = json.NewDecoder(res.Body).Decode(&reg)
	res.Body.Close()
	if len(reg.Added) != 1 {
		t.Fatalf("expected 1 S3 game added, got %+v", reg)
	}
	s3Game := reg.Added[0]
	storedS3Game, err := env.store.GetGame(s3Game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s3Game.StorageKind != "s3" || s3Game.RootPath != wantURL || s3Game.S3Bucket != "test-bucket" ||
		s3Game.S3Prefix != gamePrefix || s3Game.WebPrefix != "" || s3Game.WebRoot != wantURL ||
		storedS3Game.IconPath != "icon/icon.png" {
		t.Fatalf("unexpected S3 game row: %+v (stored %+v)", s3Game, storedS3Game)
	}

	// Rescanning marks it as already registered.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "s3", "prefix": gamePrefix}), cookie, jsonHeaders())
	var scan2 struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(res.Body).Decode(&scan2)
	res.Body.Close()
	if len(scan2.Candidates) != 1 || !scan2.Candidates[0].Already || scan2.Candidates[0].GameID != s3Game.ID {
		t.Fatalf("rescan should mark candidate as already registered: %+v", scan2.Candidates)
	}
	// Duplicate registration is skipped.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"paths": []string{cand.Path}}), cookie, jsonHeaders())
	var dup struct {
		Added   []Game   `json:"added"`
		Skipped []string `json:"skipped"`
	}
	_ = json.NewDecoder(res.Body).Decode(&dup)
	res.Body.Close()
	if len(dup.Added) != 0 || len(dup.Skipped) != 1 {
		t.Fatalf("duplicate S3 registration = %+v", dup)
	}

	// Admin detail exposes storage metadata and live availability.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(s3Game.ID), nil, cookie, nil)
	var detail struct {
		Game       Game `json:"game"`
		RootExists bool `json:"root_exists"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if res.StatusCode != 200 || !detail.RootExists || detail.Game.StorageKind != "s3" || detail.Game.RootPath != wantURL {
		t.Fatalf("admin detail status=%d detail=%+v", res.StatusCode, detail)
	}

	// Regular players must not receive bucket/URL information.
	env.store.CreateUser("player_s3", "x", "user")
	player, _ := env.store.GetUserByUsername("player_s3")
	tok := randomToken(16)
	_ = env.store.CreateSession(sha256hex(tok), player.ID, time.Now().Add(time.Hour).Unix(), "", "")
	pc := &http.Cookie{Name: sessionCookie, Value: tok}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(s3Game.ID), nil, []*http.Cookie{pc}, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("player detail status=%d", res.StatusCode)
	}
	for _, leak := range []string{"s3://", `"root_path"`, `"web_root"`, `"s3_bucket"`, `"s3_prefix"`} {
		if strings.Contains(body, leak) {
			t.Errorf("player detail leaked %q: %s", leak, body)
		}
	}

	// Icon comes from S3.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(s3Game.ID)+"/icon", nil, cookie, nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("icon status=%d ct=%q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if got, _ := io.ReadAll(res.Body); !bytes.Equal(got, pngBytes) {
		t.Fatalf("icon content mismatch: %q", got)
	}
	res.Body.Close()

	// Launch and serve through the runtime cookie.
	env.game = s3Game
	_, rt := env.launchRuntime()
	host := s3Game.Key + ".localhost"
	rc := []*http.Cookie{rt}

	res = env.request(http.MethodGet, host, "/", nil, rc, nil)
	htmlBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(htmlBody, "/_rmo/boot.js?v=") || !strings.Contains(htmlBody, "js/rmmz_core.js") {
		t.Fatalf("injected index status=%d body=%s", res.StatusCode, htmlBody)
	}

	res = env.request(http.MethodGet, host, "/js/rmmz_core.js", nil, rc, nil)
	if res.StatusCode != 200 || readBody(t, res) != "window.RPGMAKER_NAME='MZ';" {
		t.Fatalf("core js not served from S3")
	}

	// Small file caching: repeated conditional request must not hit S3 again.
	imgKey := gamePrefix + "/img/pics/a.png"
	res = env.request(http.MethodGet, host, "/img/pics/a.png", nil, rc, nil)
	if res.StatusCode != 200 {
		t.Fatalf("image status=%d", res.StatusCode)
	}
	etag := res.Header.Get("ETag")
	imgData, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !bytes.Equal(imgData, pngBytes) || etag == "" || !strings.Contains(res.Header.Get("Cache-Control"), "max-age=300") {
		t.Fatalf("image response mismatch etag=%q headers=%v", etag, res.Header)
	}
	reqsAfterFirst := fake.keyRequestCount(imgKey)
	res = env.request(http.MethodGet, host, "/img/pics/a.png", nil, rc, map[string]string{"If-None-Match": etag})
	res.Body.Close()
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional image status=%d, want 304", res.StatusCode)
	}
	if got := fake.keyRequestCount(imgKey); got != reqsAfterFirst {
		t.Fatalf("second small-file request hit S3 again: before=%d after=%d", reqsAfterFirst, got)
	}

	// Gzip negotiation and Range requests on a larger JS file.
	res = env.request(http.MethodGet, host, "/js/main.js", nil, rc, map[string]string{"Accept-Encoding": "gzip"})
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip asset status=%d encoding=%q", res.StatusCode, res.Header.Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	gotMain, _ := io.ReadAll(zr)
	zr.Close()
	res.Body.Close()
	if string(gotMain) != mainJS {
		t.Fatalf("gzip body mismatch")
	}
	res = env.request(http.MethodGet, host, "/js/main.js", nil, rc, map[string]string{"Range": "bytes=0-6", "Accept-Encoding": "gzip"})
	rangeBody := readBody(t, res)
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Encoding") != "" || rangeBody != "console" {
		t.Fatalf("range status=%d encoding=%q body=%q", res.StatusCode, res.Header.Get("Content-Encoding"), rangeBody)
	}

	// Range requests on cached small files are served locally without hitting S3.
	beforeRange := fake.keyRequestCount(imgKey)
	res = env.request(http.MethodGet, host, "/img/pics/a.png", nil, rc, map[string]string{"Range": "bytes=0-3", "Accept-Encoding": "gzip"})
	rangeImg := readBody(t, res)
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Encoding") != "" || rangeImg != string(pngBytes[:4]) {
		t.Fatalf("cached small range status=%d encoding=%q body=%q", res.StatusCode, res.Header.Get("Content-Encoding"), rangeImg)
	}
	if got := fake.keyRequestCount(imgKey); got != beforeRange {
		t.Fatalf("cached small range hit S3: before=%d after=%d", beforeRange, got)
	}

	// Larger images within the configured S3 cache entry limit are cached too.
	largeKey := gamePrefix + "/img/pics/large.png"
	res = env.request(http.MethodGet, host, "/img/pics/large.png", nil, rc, nil)
	largeBody, _ := io.ReadAll(res.Body)
	largeETag := res.Header.Get("ETag")
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.Equal(largeBody, largePng) || largeETag == "" {
		t.Fatalf("large S3 image status=%d len=%d etag=%q", res.StatusCode, len(largeBody), largeETag)
	}
	if got := fake.keyRequestCount(largeKey); got != 1 {
		t.Fatalf("large S3 image cold requests=%d, want 1 GET after parent directory LIST", got)
	}
	res = env.request(http.MethodGet, host, "/img/pics/large.png", nil, rc, map[string]string{"If-None-Match": largeETag})
	res.Body.Close()
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("cached large image status=%d, want 304", res.StatusCode)
	}
	if got := fake.keyRequestCount(largeKey); got != 1 {
		t.Fatalf("cached large image hit S3: requests=%d, want 1", got)
	}

	// Missing object, blocked paths, and CSS content.
	res = env.request(http.MethodGet, host, "/js/missing.js", nil, rc, nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("missing S3 object status=%d, want 404", res.StatusCode)
	}
	res = env.request(http.MethodGet, host, "/save/file1.rmmzsave", nil, rc, nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("S3 save path status=%d, want 404", res.StatusCode)
	}
	res = env.request(http.MethodGet, host, "/css/style.css", nil, rc, nil)
	cssBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.HasPrefix(cssBody, "body{background:url(/img/pics/a.png?rmo_v=") || !strings.HasSuffix(cssBody, ")}") {
		t.Fatalf("CSS from S3 mismatch: %q", cssBody)
	}

	// Directory listing simulates directories from S3 prefixes.
	listAssets := func(dir string) (int, map[string]bool) {
		res := env.request(http.MethodGet, host, "/_rmo/api/assets?dir="+dir, nil, rc, nil)
		defer res.Body.Close()
		var body struct {
			Entries []struct {
				Name string `json:"name"`
				Dir  bool   `json:"dir"`
			} `json:"entries"`
		}
		if res.StatusCode == 200 {
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatalf("decode assets: %v", err)
			}
		}
		out := map[string]bool{}
		for _, e := range body.Entries {
			out[e.Name] = e.Dir
		}
		return res.StatusCode, out
	}
	status, entries := listAssets("")
	if status != 200 || !entries["data"] || !entries["js"] || !entries["img"] || entries["save"] {
		t.Fatalf("S3 root listing status=%d entries=%+v", status, entries)
	}
	res = env.request(http.MethodGet, host, "/_rmo/api/assets?dir=data", nil, rc, nil)
	var dataListing struct {
		Entries []struct {
			Name string `json:"name"`
			Dir  bool   `json:"dir"`
		} `json:"entries"`
	}
	_ = json.NewDecoder(res.Body).Decode(&dataListing)
	res.Body.Close()
	foundSystem := false
	for _, e := range dataListing.Entries {
		if e.Name == "System.json" && !e.Dir {
			foundSystem = true
		}
	}
	if !foundSystem {
		t.Fatalf("System.json missing from S3 data listing: %+v", dataListing.Entries)
	}
	if status, _ := listAssets("missing-dir"); status != 204 {
		t.Fatalf("missing S3 dir listing status=%d, want 204", status)
	}

	// Save sync still goes through SQLite, not S3.
	res = env.request(http.MethodPut, host, "/_rmo/api/files/test.rmmzsave", []byte("save-data"), rc,
		map[string]string{"X-RMO-Base-Version": "0", "X-RMO-Encoding": ""})
	if res.StatusCode != 200 {
		t.Fatalf("save put status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/_rmo/api/files/test.rmmzsave", nil, rc, nil)
	if res.StatusCode != 200 || readBody(t, res) != "save-data" {
		t.Fatalf("save get from S3 game failed")
	}

	// Save summaries read Actors/MapInfos via the storage abstraction.
	gd := env.app.newGameData(s3Game)
	if len(gd.Actors) < 2 || gd.Actors[1].Name != "Rex" || gd.Maps[1] != "Village" {
		t.Fatalf("game data from S3 = %+v", gd)
	}

	// S3 outage yields an explicit 5xx instead of an empty 404/200.
	env.app.s3.clearCaches()
	fake.setFailAll(true)
	res = env.request(http.MethodGet, host, "/css/style.css", nil, rc, nil)
	res.Body.Close()
	if res.StatusCode < 500 {
		t.Fatalf("outage status=%d, want 5xx", res.StatusCode)
	}
	// Local games remain unaffected while S3 is down.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(localGameID), nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("local game detail during S3 outage status=%d", res.StatusCode)
	}
	res.Body.Close()
	fake.setFailAll(false)

	// Refresh re-reads metadata from S3.
	fake.put(gamePrefix+"/data/System.json", []byte(`{"gameTitle":"云端新标题"}`))
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(s3Game.ID)+"/refresh", nil, cookie, jsonHeaders())
	if res.StatusCode != 200 {
		t.Fatalf("S3 refresh status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var refreshed struct {
		Game Game `json:"game"`
	}
	_ = json.NewDecoder(res.Body).Decode(&refreshed)
	res.Body.Close()
	if refreshed.Game.Title != "云端新标题" || refreshed.Game.Name != "云端新标题" {
		t.Fatalf("S3 refresh metadata = %+v", refreshed.Game)
	}
}

func TestS3UploadSwitchAndFailureRetry(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "test-bucket")
	attachTestS3(t, env, srv, "test-bucket", "rmo/games")
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	idPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID)

	// Add files that must be skipped during upload.
	mustWrite := func(rel, content string) {
		p := filepath.Join(env.gameDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(".git/config", "[core]")
	mustWrite("www/cheat-settings/settings.json", `{"x":1}`)
	mustWrite("cheat-settings/root.json", `{"x":2}`)
	mustWrite("node_modules/pkg/index.js", "module.exports=1;")
	mustWrite("www/.hidden", "hidden")

	// Preserve an existing cloud save, favorite and review across the switch.
	cloudSave := []byte("cloud-save-data")
	if _, err := env.store.ManagerPutSave(1, env.game.ID, "slot1.rpgsave", cloudSave, sha256bytes(cloudSave), "game", 3); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.ToggleFavorite(1, env.game.ID); err != nil {
		t.Fatal(err)
	}
	if err := env.store.UpsertGameReview(1, env.game.ID, 5, "great"); err != nil {
		t.Fatal(err)
	}

	// Start a runtime session before switching to compare cache keys/ETags.
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	rc := []*http.Cookie{rt}
	res := env.request(http.MethodGet, host, "/_rmo/boot.js", nil, rc, nil)
	bootBefore := res.Header.Get("ETag")
	res.Body.Close()
	if res.StatusCode != 200 || bootBefore == "" {
		t.Fatalf("initial boot.js status=%d etag=%q", res.StatusCode, bootBefore)
	}

	// Inject a one-time failure on a specific object to verify safe failure.
	targetPrefix := "rmo/games/" + env.game.Key
	failKey := targetPrefix + "/www/js/plugin.js"
	// Keep failing across SDK retries until we clear it for the rerun.
	fake.setFailPut(failKey, 100)
	res = env.request(http.MethodPost, "localhost", idPath+"/upload-s3", nil, cookie, jsonHeaders())
	if res.StatusCode != 202 {
		t.Fatalf("start upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var jobResp struct {
		Job S3UploadProgress `json:"job"`
	}
	_ = json.NewDecoder(res.Body).Decode(&jobResp)
	res.Body.Close()

	waitJob := func() S3UploadProgress {
		deadline := time.Now().Add(10 * time.Second)
		for {
			res := env.request(http.MethodGet, "localhost", idPath+"/upload-s3", nil, cookie, nil)
			var out struct {
				Job *S3UploadProgress `json:"job"`
			}
			_ = json.NewDecoder(res.Body).Decode(&out)
			res.Body.Close()
			if out.Job == nil {
				t.Fatal("upload job disappeared")
			}
			if out.Job.Status != "running" && out.Job.Status != "verifying" {
				return *out.Job
			}
			if time.Now().After(deadline) {
				t.Fatalf("upload job timed out: %+v", *out.Job)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	failedJob := waitJob()
	if failedJob.Status != "failed" || failedJob.Error == "" {
		t.Fatalf("injected failure job = %+v", failedJob)
	}
	gAfterFail, _ := env.store.GetGame(env.game.ID)
	if normalizeStorageKind(gAfterFail.StorageKind) != storageKindLocal() || gAfterFail.RootPath != env.gameDir {
		t.Fatalf("game switched despite upload failure: %+v", gAfterFail)
	}
	if logs, _ := env.store.ListAudit(20, 0); len(logs) > 0 {
		for _, l := range logs {
			if l.Action == "game_upload_s3" {
				t.Fatalf("audit recorded a switch despite failure: %+v", l)
			}
		}
	}

	// Rerun: already uploaded objects with matching size are skipped.
	fake.setFailPut(failKey, 0)
	res = env.request(http.MethodPost, "localhost", idPath+"/upload-s3", nil, cookie, jsonHeaders())
	if res.StatusCode != 202 {
		t.Fatalf("restart upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	doneJob := waitJob()
	if doneJob.Status != "done" || doneJob.Error != "" {
		t.Fatalf("rerun job = %+v", doneJob)
	}
	if doneJob.SkippedFiles == 0 || doneJob.ProcessedFiles != doneJob.TotalFiles ||
		doneJob.UploadedFiles+doneJob.SkippedFiles != doneJob.TotalFiles ||
		doneJob.ProcessedBytes != doneJob.TotalBytes {
		t.Fatalf("unexpected job progress: %+v", doneJob)
	}
	if doneJob.TargetURL != "s3://test-bucket/"+targetPrefix {
		t.Fatalf("target URL = %q", doneJob.TargetURL)
	}

	// Verify uploaded objects and skipped content.
	keys := fake.keys()
	hasKey := func(want string) bool {
		for _, k := range keys {
			if k == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{
		targetPrefix + "/package.json",
		targetPrefix + "/www/index.html",
		targetPrefix + "/www/js/rpg_core.js",
		targetPrefix + "/www/js/plugin.js",
	} {
		if !hasKey(want) {
			t.Fatalf("missing uploaded object %s in %v", want, keys)
		}
	}
	// Existing objects are discovered with one prefix listing, not per-file HEADs.
	indexKey := targetPrefix + "/www/index.html"
	if heads := fake.keyMethodCount(indexKey, http.MethodHead); heads != 0 {
		t.Fatalf("upload issued %d per-file HEAD requests for %s, want 0", heads, indexKey)
	}
	if puts := fake.keyMethodCount(indexKey, http.MethodPut); puts != 1 {
		t.Fatalf("index.html PUT count=%d, want 1", puts)
	}
	for _, k := range keys {
		rel := strings.TrimPrefix(k, targetPrefix+"/")
		if strings.Contains(rel, "save/") || strings.Contains(rel, "cheat-settings/") ||
			strings.Contains(rel, ".git/") || strings.Contains(rel, "node_modules/") ||
			strings.HasPrefix(filepath.Base(rel), ".") {
			t.Fatalf("non-runtime file was uploaded: %s", k)
		}
	}

	// DB switched in place; key, saves, favorite and review are preserved.
	g, _ := env.store.GetGame(env.game.ID)
	if g.StorageKind != "s3" || g.RootPath != doneJob.TargetURL || g.S3Bucket != "test-bucket" ||
		g.S3Prefix != targetPrefix || g.WebPrefix != "www" || g.WebRoot != doneJob.TargetURL+"/www" {
		t.Fatalf("switched game row = %+v", g)
	}
	if g.Key != env.game.Key || g.UpdatedAt <= env.game.UpdatedAt {
		t.Fatalf("game key/updated_at not handled: old=%+v new=%+v", env.game, g)
	}
	if metas, err := env.store.ListSaveMetas(1, g.ID); err != nil || len(metas) != 1 || metas[0].Name != "slot1.rpgsave" {
		t.Fatalf("saves after switch = %+v err=%v", metas, err)
	}
	if st, _ := env.store.GetUserGameState(1, g.ID); !st.Favorite {
		t.Fatal("favorite lost after switch")
	}
	if stats, err := env.store.GetGameRatingStats(g.ID); err != nil || stats.Count != 1 || stats.Average != 5 {
		t.Fatalf("rating lost after switch: stats=%+v err=%v", stats, err)
	}

	// Local directory is untouched.
	if _, err := os.Stat(filepath.Join(env.gameDir, "www", "index.html")); err != nil {
		t.Fatalf("local directory was modified: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(env.gameDir, "www", "js", "plugin.js")); string(b) != "console.log('plugin');" {
		t.Fatalf("local plugin.js changed: %q", b)
	}

	// Runtime now reads from S3, not the local directory.
	if err := os.WriteFile(filepath.Join(env.gameDir, "www", "js", "plugin.js"), []byte("LOCAL_CHANGED"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, host, "/js/plugin.js", nil, rc, nil)
	if body := readBody(t, res); res.StatusCode != 200 || body != "console.log('plugin');" {
		t.Fatalf("post-switch asset status=%d body=%q", res.StatusCode, body)
	}
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, rc, nil)
	bootAfter := res.Header.Get("ETag")
	res.Body.Close()
	if res.StatusCode != 200 || bootAfter == "" || bootAfter == bootBefore {
		t.Fatalf("boot ETag not invalidated: before=%q after=%q status=%d", bootBefore, bootAfter, res.StatusCode)
	}

	// Storage check passes; import local saves is rejected after switching.
	res = env.request(http.MethodGet, "localhost", idPath+"/check-storage", nil, cookie, nil)
	var check StorageCheck
	_ = json.NewDecoder(res.Body).Decode(&check)
	res.Body.Close()
	if res.StatusCode != 200 || !check.OK || !check.IndexExists || !check.CoreExists || check.StorageKind != "s3" {
		t.Fatalf("storage check = %+v", check)
	}
	res = env.request(http.MethodPost, "localhost", idPath+"/import-local-saves", nil, cookie, jsonHeaders())
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("import local saves after switch status=%d, want 400", res.StatusCode)
	}
	res = env.request(http.MethodPost, "localhost", idPath+"/upload-s3", nil, cookie, jsonHeaders())
	res.Body.Close()
	if res.StatusCode != 409 {
		t.Fatalf("second upload after switch status=%d, want 409", res.StatusCode)
	}

	// Audit log recorded the switch.
	logs, _ := env.store.ListAudit(50, 0)
	foundAudit := false
	for _, l := range logs {
		if l.Action == "game_upload_s3" && strings.Contains(l.Detail, doneJob.TargetURL) {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing game_upload_s3 audit log: %+v", logs)
	}

	// Removing the game from the manager does not delete bucket objects.
	res = env.request(http.MethodDelete, "localhost", idPath, nil, cookie, map[string]string{"Origin": "http://localhost"})
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("delete game status=%d", res.StatusCode)
	}
	if !hasKey(targetPrefix + "/www/index.html") {
		t.Fatal("bucket objects were deleted when removing the game")
	}
}

func TestS3MultipartUploadFake(t *testing.T) {
	fake, srv := newFakeS3(t, "test-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "test-bucket", S3Prefix: "rmo/games",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := svc.Check(ctx); err != nil {
		t.Fatalf("check: %v", err)
	}
	big := bytes.Repeat([]byte("0123456789abcdef"), (8<<20)/16+64)
	key := "rmo/games/big.bin"
	if err := svc.Upload(ctx, "test-bucket", key, bytes.NewReader(big), int64(len(big))); err != nil {
		t.Fatalf("multipart upload: %v", err)
	}
	if fake.multipartCount() == 0 {
		t.Fatal("expected multipart upload for a large file")
	}
	got, ok := fake.get(key)
	if !ok || !bytes.Equal(got, big) {
		t.Fatalf("uploaded multipart object mismatch len=%d want=%d ok=%v", len(got), len(big), ok)
	}
	meta, err := svc.HeadObject(ctx, "test-bucket", key)
	if err != nil || meta.Size != int64(len(big)) || meta.ETag == "" {
		t.Fatalf("head big: meta=%+v err=%v", meta, err)
	}
	body, err := svc.GetObject(ctx, "test-bucket", key, 10, 5)
	if err != nil {
		t.Fatalf("range get: %v", err)
	}
	part, _ := io.ReadAll(body)
	body.Close()
	if string(part) != string(big[10:15]) {
		t.Fatalf("range body = %q, want %q", part, big[10:15])
	}
	if err := svc.DeleteObjects(ctx, "test-bucket", []string{key}); err != nil {
		t.Fatalf("delete objects: %v", err)
	}
	if _, ok := fake.get(key); ok {
		t.Fatal("object still present after delete")
	}
}

func TestS3NotConfiguredIsolated(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "s3", "prefix": "rmo"}), cookie, jsonHeaders())
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("S3 scan without config status=%d, want 400", res.StatusCode)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/upload-s3", nil, cookie, jsonHeaders())
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("upload without S3 config status=%d, want 400", res.StatusCode)
	}
	// Local game still works.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID), nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("local detail without S3 status=%d", res.StatusCode)
	}
	res.Body.Close()
}
