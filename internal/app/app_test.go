package app

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

type testEnv struct {
	t       *testing.T
	app     *App
	store   *Store
	cfg     Config
	cookie  *http.Cookie
	gameDir string
	game    Game
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	if strings.TrimSpace(os.Getenv("RMO_TEST_PG_URL")) != "" {
		return newPGTestEnv(t)
	}
	return newTestEnvWithStore(t, func(dataDir string) (*Store, error) {
		return OpenStore(dataDir)
	})
}

// testTempDir returns a canonical temporary directory path. On Windows,
// t.TempDir() may return an 8.3 short path (for example RUNNER~1) while the
// server canonicalizes paths to their long form; using the resolved path keeps
// tests aligned with stored values on GitHub-hosted runners.
func testTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}

func newTestEnvWithStore(t *testing.T, open func(dataDir string) (*Store, error)) *testEnv {
	t.Helper()
	base := testTempDir(t)
	dataDir := filepath.Join(base, "data")
	gameDir := filepath.Join(base, "games", "FixtureGame")
	mustWrite := func(rel, content string) {
		p := filepath.Join(gameDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("www/index.html", "<!doctype html><html><head><title>Fixture</title></head><body><script src=\"js/rpg_core.js\"></script></body></html>")
	mustWrite("www/js/rpg_core.js", "window.RPGMAKER_NAME='MV';")
	mustWrite("www/js/plugin.js", "console.log('plugin');")
	mustWrite("www/data/System.json", `{"gameTitle":"测试 </script><script>alert(1)</script>"}`)
	mustWrite("www/data/Actors.json", `[null,{"name":"Alice","characterName":"Actor1","faceName":"Face1"},{"name":"Bob","characterName":"Actor2","faceName":"Face2"}]`)
	mustWrite("www/data/MapInfos.json", `[null,{"id":1,"name":"Start"},{"id":2,"name":"Forest"}]`)
	mustWrite("www/save/file9.rpgsave", "ORIGINAL DESKTOP SAVE")
	mustWrite("package.json", `{"name":"fixture","version":"2.3.4","window":{"title":"Fixture"}}`)

	cfg := Config{
		DataDir: dataDir, GameBaseDomain: "localhost", GameScheme: "http",
		MaxSaveBytes: 1 << 20, HistoryKeep: 3, SessionTTLDays: 1, RuntimeTTLHours: 1,
		SnapshotLimit: 5, LoginMaxFails: 10, LoginLockMinutes: 5, PasswordMinLength: 8,
	}
	st, err := open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	app, err := NewApp(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.clearGameCaches() })
	env := &testEnv{t: t, app: app, store: st, cfg: cfg, gameDir: gameDir}
	return env
}

func (e *testEnv) request(method, host, target string, body []byte, cookies []*http.Cookie, headers map[string]string) *http.Response {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, "http://"+host+target, rd)
	req.Host = host
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.app.ServeHTTP(rec, req)
	return rec.Result()
}

func jsonBody(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readBody(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (e *testEnv) setupAndRegister() {
	e.t.Helper()
	res := e.request(http.MethodPost, "localhost", "/api/v1/setup", jsonBody(e.t, map[string]string{"username": "admin", "password": "password123"}), nil, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 201 {
		e.t.Fatalf("setup status = %d body=%s", res.StatusCode, readBody(e.t, res))
	}
	e.cookie = findCookie(res.Cookies(), sessionCookie)
	if e.cookie == nil {
		e.t.Fatal("no session cookie")
	}
	res.Body.Close()

	// second setup must be rejected
	res = e.request(http.MethodPost, "localhost", "/api/v1/setup", jsonBody(e.t, map[string]string{"username": "admin2", "password": "password123"}), nil, nil)
	if res.StatusCode != 409 {
		e.t.Fatalf("second setup status = %d", res.StatusCode)
	}
	res.Body.Close()

	res = e.request(http.MethodPost, "localhost", "/api/v1/admin/games", jsonBody(e.t, map[string]any{"paths": []string{e.gameDir}}), []*http.Cookie{e.cookie}, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		e.t.Fatalf("register status = %d body=%s", res.StatusCode, readBody(e.t, res))
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	var reg struct {
		Added   []Game `json:"added"`
		Skipped []string
		Failed  []struct {
			Path  string `json:"path"`
			Error string `json:"error"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(raw, &reg); err != nil {
		e.t.Fatal(err)
	}
	if len(reg.Added) != 1 {
		e.t.Fatalf("expected 1 added game, got %s", string(raw))
	}
	e.game = reg.Added[0]
	if e.game.Engine != "mv" || e.game.Key == "" {
		e.t.Fatalf("unexpected game: %+v", e.game)
	}
}

func (e *testEnv) launchRuntime() (*url.URL, *http.Cookie) {
	e.t.Helper()
	host := e.game.Key + ".localhost"
	res := e.request(http.MethodPost, "localhost", "/launch/"+jsonNumber(e.game.ID), nil, []*http.Cookie{e.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 303 {
		e.t.Fatalf("launch status = %d body=%s", res.StatusCode, readBody(e.t, res))
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	if loc.Host != host {
		e.t.Fatalf("launch redirect host = %q, want %q", loc.Host, host)
	}
	if strings.Contains(loc.Path, "/_rmo/enter") == false || loc.Query().Get("ticket") == "" {
		e.t.Fatalf("unexpected launch location: %s", loc.String())
	}
	res = e.request(http.MethodGet, host, loc.RequestURI(), nil, nil, nil)
	if res.StatusCode != 303 {
		e.t.Fatalf("enter status = %d body=%s", res.StatusCode, readBody(e.t, res))
	}
	rt := findCookie(res.Cookies(), runtimeCookie)
	res.Body.Close()
	if rt == nil {
		e.t.Fatal("no runtime cookie")
	}
	// tickets are single-use
	res = e.request(http.MethodGet, host, loc.RequestURI(), nil, nil, nil)
	if res.StatusCode != 403 {
		e.t.Fatalf("reused ticket status = %d, want 403", res.StatusCode)
	}
	res.Body.Close()
	return loc, rt
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestRuntimeAssetDirectoryListing(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	list := func(dir string, cookie *http.Cookie) (int, []struct {
		Name string `json:"name"`
		Dir  bool   `json:"dir"`
	}) {
		res := env.request(http.MethodGet, host, "/_rmo/api/assets?dir="+dir, nil, []*http.Cookie{cookie}, nil)
		defer res.Body.Close()
		var body struct {
			Entries []struct {
				Name string `json:"name"`
				Dir  bool   `json:"dir"`
			} `json:"entries"`
		}
		if res.StatusCode == 200 {
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatalf("decode assets body: %v", err)
			}
		}
		return res.StatusCode, body.Entries
	}
	status, entries := list("", rt)
	if status != 200 {
		t.Fatalf("assets status=%d", status)
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name] = e.Dir
	}
	if !names["data"] || !names["js"] || names["save"] {
		t.Fatalf("unexpected root entries: %+v", entries)
	}
	status, entries = list("data", rt)
	if status != 200 {
		t.Fatalf("data assets status=%d", status)
	}
	foundSystem := false
	for _, e := range entries {
		if e.Name == "System.json" && !e.Dir {
			foundSystem = true
		}
	}
	if !foundSystem {
		t.Fatalf("System.json missing from data listing: %+v", entries)
	}
	if status, _ := list("..%2F..", rt); status != 400 && status != 404 {
		t.Fatalf("traversal status=%d, want 400/404", status)
	}
	if status, _ := list("save", rt); status != 404 {
		t.Fatalf("save listing status=%d, want 404", status)
	}
	// Missing/non-directory paths answer 204 so virtual fs probes do not emit
	// noisy 404 console errors in the browser.
	if status, entries := list("no-such-dir", rt); status != 204 || len(entries) != 0 {
		t.Fatalf("missing dir listing = %d %+v, want 204", status, entries)
	}
	if status, _ := list("index.html", rt); status != 204 {
		t.Fatalf("file listing status=%d, want 204", status)
	}
	res := env.request(http.MethodGet, host, "/_rmo/api/assets?dir=", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("assets without cookie status=%d, want 401", res.StatusCode)
	}
}

func TestRuntimeRootAssetsForSiblingGameFolders(t *testing.T) {
	env := newTestEnv(t)
	scenarioDir := filepath.Join(env.gameDir, "scenario")
	if err := os.MkdirAll(scenarioDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scenarioDir, "rplist.sl"), []byte("SCENARIO REPLAY LIST"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	cookie := []*http.Cookie{rt}

	meta := func(target string) (int, map[string]any) {
		res := env.request(http.MethodGet, host, target, nil, cookie, nil)
		defer res.Body.Close()
		var body map[string]any
		if res.StatusCode == 200 {
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatalf("decode %s: %v", target, err)
			}
		}
		return res.StatusCode, body
	}

	// Game-root assets outside the webroot (e.g. TyranoScript scenario/) are
	// addressable with root=1 while the default continues to resolve against www/.
	status, body := meta("/_rmo/api/assets?root=1&path=scenario")
	if status != 200 || body["exists"] != true || body["dir"] != true {
		t.Fatalf("root scenario metadata = %d %+v", status, body)
	}
	if status, _ := meta("/_rmo/api/assets?path=scenario"); status != 204 {
		t.Fatalf("webroot scenario metadata status=%d, want 204", status)
	}
	status, body = meta("/_rmo/api/assets?root=1&dir=scenario")
	if status != 200 {
		t.Fatalf("root scenario listing status=%d body=%+v", status, body)
	}
	entries, _ := body["entries"].([]any)
	found := false
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		if entry["name"] == "rplist.sl" && entry["dir"] == false {
			found = true
		}
	}
	if !found {
		t.Fatalf("rplist.sl missing from root scenario listing: %+v", body)
	}

	res := env.request(http.MethodGet, host, "/_rmo/api/assets?root=1&raw=1&path=scenario%2Frplist.sl", nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("root asset raw status=%d", res.StatusCode)
	}
	if got := readBody(t, res); got != "SCENARIO REPLAY LIST" {
		t.Fatalf("root asset raw body=%q", got)
	}
	res = env.request(http.MethodGet, host, "/_rmo/api/assets?root=1&raw=1&path=scenario%2Fmissing.sl", nil, cookie, nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("missing root asset raw status=%d, want 404", res.StatusCode)
	}
	// Root scope still rejects traversal and local save folders.
	if status, _ := meta("/_rmo/api/assets?root=1&path=..%2Fsecret"); status != 400 && status != 404 {
		t.Fatalf("root traversal status=%d, want 400/404", status)
	}
	if status, _ := meta("/_rmo/api/assets?root=1&path=save"); status != 404 {
		t.Fatalf("root save metadata status=%d, want 404", status)
	}
}

func TestRuntimeSaveGzipUpload(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, _ = gz.Write([]byte(strings.Repeat("compressed-save-data-", 200)))
	_ = gz.Close()
	res := env.request(http.MethodPut, host, "/_rmo/api/files/gz.rpgsave", buf.Bytes(), []*http.Cookie{rt}, map[string]string{
		"X-RMO-Base-Version": "0",
		"X-RMO-Encoding":     "gzip",
	})
	if res.StatusCode != 200 {
		t.Fatalf("gzip put status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/_rmo/api/files/gz.rpgsave", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("gzip get status=%d", res.StatusCode)
	}
	got := readBody(t, res)
	if got != strings.Repeat("compressed-save-data-", 200) {
		t.Fatalf("decompressed save mismatch len=%d", len(got))
	}
	res = env.request(http.MethodPut, host, "/_rmo/api/files/bad.rpgsave", []byte("not-gzip"), []*http.Cookie{rt}, map[string]string{
		"X-RMO-Base-Version": "0",
		"X-RMO-Encoding":     "gzip",
	})
	if res.StatusCode != 400 {
		t.Fatalf("bad gzip status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()
	// Nested and Unicode save names are supported.
	nested := url.PathEscape("sub/存档.rpgsave")
	res = env.request(http.MethodPut, host, "/_rmo/api/files/"+nested, []byte("nested-data"), []*http.Cookie{rt}, map[string]string{
		"X-RMO-Base-Version": "0",
	})
	if res.StatusCode != 200 {
		t.Fatalf("nested put status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/_rmo/api/files/"+nested, nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 || readBody(t, res) != "nested-data" {
		t.Fatalf("nested get status=%d", res.StatusCode)
	}
}

func TestLaunchInjectAndRuntimeSaveFlow(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host

	rawIndex, err := os.ReadFile(filepath.Join(env.gameDir, "www", "index.html"))
	if err != nil {
		t.Fatal(err)
	}

	// Index injection references the boot script and runtime, with no raw
	// </script> from metadata.
	res := env.request(http.MethodGet, host, "/", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("index status = %d", res.StatusCode)
	}
	html := readBody(t, res)
	for _, want := range []string{`/_rmo/boot.js?v=`, `/_rmo/runtime.js?v=`, `width=device-width`, `viewport-fit=cover`} {
		if !strings.Contains(html, want) {
			t.Errorf("injected html missing %q", want)
		}
	}
	if strings.Contains(html, "<script>alert(1)</script>") {
		t.Error("metadata was not escaped in injected HTML")
	}
	if strings.Contains(html, "ORIGINAL DESKTOP SAVE") || strings.Contains(html, "window.__RMO_BOOT__=") {
		t.Error("index should not inline save snapshot data")
	}

	// Boot payload is fetched separately with ETag-friendly caching.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("boot.js status = %d", res.StatusCode)
	}
	bootJS := readBody(t, res)
	for _, want := range []string{"window.__RMO_BOOT__=", `\u003c/script`, `"managerUrl":"http://localhost"`, `"engine":"mv"`, `"webroot":"/rpg/www"`} {
		if !strings.Contains(bootJS, want) {
			t.Errorf("boot.js missing %q", want)
		}
	}
	if strings.Contains(bootJS, "<script>alert(1)</script>") {
		t.Error("metadata was not escaped in boot.js")
	}
	if strings.Contains(bootJS, "ORIGINAL DESKTOP SAVE") {
		t.Error("original desktop save leaked into boot.js")
	}

	// Without cookie the index must not render.
	res = env.request(http.MethodGet, host, "/", nil, nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("index without runtime cookie = %d, want 401", res.StatusCode)
	}
	res.Body.Close()

	// Original desktop save folder is never served.
	res = env.request(http.MethodGet, host, "/save/file9.rpgsave", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("original save static status = %d, want 404", res.StatusCode)
	}
	res.Body.Close()

	// Static game asset is served unchanged.
	res = env.request(http.MethodGet, host, "/js/plugin.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 || readBody(t, res) != "console.log('plugin');" {
		t.Fatalf("static plugin.js not served correctly")
	}

	// Runtime save: create → conflict → update → delete → tombstone in boot → recreate.
	put := func(base int, body string) *http.Response {
		return env.request(http.MethodPut, host, "/_rmo/api/files/file1.rpgsave", []byte(body), []*http.Cookie{rt},
			map[string]string{"X-RMO-Base-Version": jsonNumber(int64(base)), "Origin": gameOrigin})
	}
	res = put(0, "hello")
	if res.StatusCode != 200 {
		t.Fatalf("first PUT status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	var meta SaveMeta
	_ = json.NewDecoder(res.Body).Decode(&meta)
	res.Body.Close()
	if meta.Version != 1 || meta.Size != 5 {
		t.Fatalf("unexpected meta after PUT: %+v", meta)
	}
	res = put(0, "stale")
	if res.StatusCode != 409 {
		t.Fatalf("stale PUT status = %d, want 409", res.StatusCode)
	}
	var conflict struct {
		Version int64 `json:"version"`
		Deleted bool  `json:"deleted"`
	}
	_ = json.NewDecoder(res.Body).Decode(&conflict)
	res.Body.Close()
	if conflict.Version != 1 || conflict.Deleted {
		t.Fatalf("unexpected conflict payload: %+v", conflict)
	}
	res = put(1, "hello-v2")
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("second PUT status = %d", res.StatusCode)
	}

	// Source-of-truth snapshot in the injected boot script.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	bootJS = readBody(t, res)
	if !strings.Contains(bootJS, `"name":"file1.rpgsave"`) || !strings.Contains(bootJS, `"version":2`) {
		t.Error("boot snapshot missing saved file/version")
	}
	// base64("hello-v2")
	if !strings.Contains(bootJS, "aGVsbG8tdjI=") {
		t.Error("boot snapshot missing save bytes")
	}

	res = env.request(http.MethodDelete, host, "/_rmo/api/files/file1.rpgsave", nil, []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "2", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("DELETE status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Snapshot now carries a tombstone so fresh tabs can recreate the file.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	bootJS = readBody(t, res)
	if !strings.Contains(bootJS, `"tombstones":[{"name":"file1.rpgsave","version":3}]`) {
		t.Errorf("boot snapshot missing tombstone after delete")
	}
	res = put(0, "should-conflict-with-tombstone")
	if res.StatusCode != 409 {
		t.Fatalf("recreate with base 0 status = %d, want 409", res.StatusCode)
	}
	res.Body.Close()
	res = put(3, "recreated")
	if res.StatusCode != 200 {
		t.Fatalf("recreate with tombstone base status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Sessions: no cookie / non-admin protections.
	res = env.request(http.MethodGet, host, "/_rmo/api/files", nil, nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("runtime API without cookie = %d, want 401", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("manager API without cookie = %d, want 401", res.StatusCode)
	}
	res.Body.Close()

	// Cross-origin mutation must be rejected.
	res = env.request(http.MethodPut, host, "/_rmo/api/files/file2.rpgsave", []byte("x"), []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "0", "Origin": "http://evil.example"})
	if res.StatusCode != 403 {
		t.Fatalf("cross-origin PUT status = %d, want 403", res.StatusCode)
	}
	res.Body.Close()

	// Original game directory is untouched by all of the above.
	afterIndex, _ := os.ReadFile(filepath.Join(env.gameDir, "www", "index.html"))
	if !bytes.Equal(rawIndex, afterIndex) {
		t.Error("original index.html was modified")
	}
	if _, err := os.Stat(filepath.Join(env.gameDir, "www", "save", "file1.rpgsave")); !os.IsNotExist(err) {
		t.Error("save file was written into the original game directory")
	}
	if st, err := os.Stat(filepath.Join(env.gameDir, "www", "save", "file9.rpgsave")); err != nil || st.Size() != int64(len("ORIGINAL DESKTOP SAVE")) {
		t.Error("original desktop save was modified")
	}
}

func TestCheatPluginInjectionAndStaticServing(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	cookies := []*http.Cookie{rt}

	mustWrite := func(rel, content string) {
		p := filepath.Join(env.gameDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Bundled cheat UI (embedded from third_party/cheat-ui) is enabled by default.
	if env.app.cheatEmbedded {
		res := env.request(http.MethodGet, host, "/", nil, cookies, nil)
		html := readBody(t, res)
		if !strings.Contains(html, `/_rmo/boot.js`) || !strings.Contains(html, `/_rmo/runtime.js`) {
			t.Errorf("runtime script injection missing: %s", html)
		}
		res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, nil)
		if bootJS := readBody(t, res); !strings.Contains(bootJS, `"cheat":true`) {
			t.Errorf("boot payload missing cheat flag: %s", bootJS)
		}
		res = env.request(http.MethodGet, host, "/cheat/init/import.js", nil, cookies, nil)
		if body := readBody(t, res); res.StatusCode != 200 || len(body) < 100 {
			t.Fatalf("bundled import.js not served: status=%d len=%d", res.StatusCode, len(body))
		}
		res = env.request(http.MethodGet, host, "/cheat/standalone.html", nil, cookies, nil)
		if res.StatusCode != 200 {
			t.Fatalf("bundled standalone.html status = %d", res.StatusCode)
		}
		if childHTML := readBody(t, res); !strings.Contains(childHTML, `src="/_rmo/runtime.js?v=`) {
			t.Error("bundled cheat child HTML missing runtime.js injection")
		}
	} else {
		t.Log("bundled cheat assets were not built; skipping embedded-asset assertions")
	}

	// -no-cheat disables the bundled cheat UI for games without a local cheat folder.
	env.app.cfg.DisableCheat = true
	res := env.request(http.MethodGet, host, "/", nil, cookies, nil)
	html := readBody(t, res)
	if strings.Contains(html, "cheat/init/import.js") {
		t.Fatal("cheat loader injected while -no-cheat is set")
	}
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, nil)
	if bootJS := readBody(t, res); strings.Contains(bootJS, `"cheat":true`) {
		t.Fatal("boot payload enabled cheat while -no-cheat is set")
	}
	res = env.request(http.MethodGet, host, "/cheat/init/import.js", nil, cookies, nil)
	if res.StatusCode != 404 {
		t.Fatalf("-no-cheat should not serve bundled cheat assets, status=%d", res.StatusCode)
	}
	res.Body.Close()
	env.app.cfg.DisableCheat = false

	// Cheat directory inside webroot takes precedence over the bundled assets:
	// loader is injected into index.html without modifying main.js / index.html.
	mustWrite("www/cheat/init/import.js", "console.log('cheat');")
	mustWrite("www/cheat/standalone.html", "<!doctype html><html><head><title>Cheat</title></head><body><script type=module src='init/standalone.js'></script></body></html>")
	res = env.request(http.MethodGet, host, "/", nil, cookies, nil)
	html = readBody(t, res)
	if strings.Contains(html, "window.__RPG_CHEAT_UI_PATCH_LOADING__") {
		t.Error("inline cheat loader should not be injected")
	}
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, nil)
	if bootJS := readBody(t, res); !strings.Contains(bootJS, `"cheat":true`) {
		t.Error("local game cheat folder should enable cheat flag in boot payload")
	}

	// Cheat static asset is served from the game webroot.
	res = env.request(http.MethodGet, host, "/cheat/init/import.js", nil, cookies, nil)
	if res.StatusCode != 200 || readBody(t, res) != "console.log('cheat');" {
		t.Fatal("cheat asset not served from game webroot")
	}

	// HTML assets (cheat popout / map window) get runtime.js injected so the
	// child window inherits the opener's shims.
	res = env.request(http.MethodGet, host, "/cheat/standalone.html", nil, cookies, nil)
	if res.StatusCode != 200 {
		t.Fatalf("standalone status = %d", res.StatusCode)
	}
	childHTML := readBody(t, res)
	if !strings.Contains(childHTML, `src="/_rmo/runtime.js?v=`) {
		t.Error("child HTML missing runtime.js injection")
	}

	// main.js already references the cheat: no duplicate loader is injected.
	mustWrite("www/js/main.js", "PluginManager.loadScript('../../cheat/init/import.js');")
	res = env.request(http.MethodGet, host, "/", nil, cookies, nil)
	html = readBody(t, res)
	if strings.Contains(html, "window.__RPG_CHEAT_UI_PATCH_LOADING__") {
		t.Error("inline cheat loader should never be injected")
	}
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, nil)
	if bootJS := readBody(t, res); strings.Contains(bootJS, `"cheat":true`) {
		t.Error("cheat flag should be off when main.js already references import.js")
	}

	// -cheat-dir serves /cheat/* for games that do not contain the plugin.
	cheatDir := filepath.Join(t.TempDir(), "cheat")
	if err := os.MkdirAll(filepath.Join(cheatDir, "init"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cheatDir, "init", "import.js"), []byte("globalCheat();"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(env.gameDir, "www", "cheat")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(env.gameDir, "www", "js", "main.js")); err != nil {
		t.Fatal(err)
	}
	env.app.cfg.CheatDir = cheatDir

	res = env.request(http.MethodGet, host, "/cheat/init/import.js", nil, cookies, nil)
	if res.StatusCode != 200 || readBody(t, res) != "globalCheat();" {
		t.Fatal("-cheat-dir asset not served")
	}
	res = env.request(http.MethodGet, host, "/", nil, cookies, nil)
	html = readBody(t, res)
	if strings.Contains(html, "cheat/init/import.js") {
		t.Error("inline cheat loader should not be injected")
	}
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, nil)
	if bootJS := readBody(t, res); !strings.Contains(bootJS, `"cheat":true`) {
		t.Error("-cheat-dir did not enable cheat in boot payload")
	}
}

func TestManagerSavesRevisionImportExport(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	put := func(base int, name, body string) {
		res := env.request(http.MethodPut, host, "/_rmo/api/files/"+name, []byte(body), []*http.Cookie{rt},
			map[string]string{"X-RMO-Base-Version": jsonNumber(int64(base)), "Origin": gameOrigin})
		if res.StatusCode != 200 {
			t.Fatalf("PUT %s base %d status=%d body=%s", name, base, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	put(0, "file2.rpgsave", "v1")
	put(1, "file2.rpgsave", "v2")
	put(2, "file2.rpgsave", "v3")
	put(3, "file2.rpgsave", "v4")

	gid := jsonNumber(env.game.ID)
	res := env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/saves", nil, []*http.Cookie{env.cookie}, nil)
	var list struct {
		Saves []SaveMeta `json:"saves"`
	}
	_ = json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	var file SaveMeta
	for _, s := range list.Saves {
		if s.Name == "file2.rpgsave" {
			file = s
		}
	}
	if file.ID == 0 || file.Version != 4 {
		t.Fatalf("unexpected save meta: %+v", file)
	}

	// Revisions trimmed to keep=3.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/saves/"+jsonNumber(file.ID)+"/revisions", nil, []*http.Cookie{env.cookie}, nil)
	var revs struct {
		Revisions []Revision `json:"revisions"`
	}
	_ = json.NewDecoder(res.Body).Decode(&revs)
	res.Body.Close()
	if len(revs.Revisions) != 3 || revs.Revisions[0].Version != 4 || revs.Revisions[2].Version != 2 {
		t.Fatalf("unexpected revisions: %+v", revs.Revisions)
	}

	// Restore v2 via manager (no Origin needed if omitted? include same-origin Origin).
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+gid+"/saves/"+jsonNumber(file.ID)+"/restore",
		jsonBody(t, map[string]int{"version": 2}), []*http.Cookie{env.cookie}, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/saves/"+jsonNumber(file.ID)+"/download", nil, []*http.Cookie{env.cookie}, nil)
	if got := readBody(t, res); got != "v2" {
		t.Fatalf("download after restore = %q, want v2", got)
	}

	// Multipart import of two files, then export zip.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range []struct{ name, data string }{{"file7.rpgsave", "seven"}, {"config.rpgsave", "cfg"}} {
		fw, _ := mw.CreateFormFile("files", f.name)
		_, _ = io.WriteString(fw, f.data)
	}
	_ = mw.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+gid+"/saves", buf.Bytes(), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": mw.FormDataContentType(), "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/saves/export", nil, []*http.Cookie{env.cookie}, nil)
	zipData := readBody(t, res)
	if res.StatusCode != 200 || !strings.HasPrefix(zipData, "PK") {
		t.Fatalf("export did not return a zip (status=%d len=%d)", res.StatusCode, len(zipData))
	}

	// Delete (tombstone) and restore from history.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/games/"+gid+"/saves/"+jsonNumber(file.ID), nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("manager delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+gid+"/saves/"+jsonNumber(file.ID)+"/restore",
		jsonBody(t, map[string]int{"version": 4}), []*http.Cookie{env.cookie}, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("restore after delete status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/saves/"+jsonNumber(file.ID)+"/download", nil, []*http.Cookie{env.cookie}, nil)
	if got := readBody(t, res); got != "v4" {
		t.Fatalf("download after restoring deleted file = %q, want v4", got)
	}
}

func TestImportSavesFromZip(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)

	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	add := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := zw.Create("save/"); err != nil {
		t.Fatal(err)
	}
	add("save/file8.rpgsave", "zip-eight")
	add("backup/nested/config.rpgsave", "zip-config")
	add("__MACOSX/save/._file8.rpgsave", "junk")
	add(".DS_Store", "junk")
	add("other/config.rpgsave", "duplicate")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("files", "backup.zip")
	_, _ = fw.Write(zbuf.Bytes())
	_ = mw.Close()
	res := env.request(http.MethodPost, "localhost", "/api/v1/games/"+gid+"/saves", buf.Bytes(), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": mw.FormDataContentType(), "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("zip import status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var out struct {
		Imported []struct {
			Name string `json:"name"`
		} `json:"imported"`
		Skipped []string `json:"skipped"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(out.Imported) != 3 || len(out.Skipped) != 2 {
		t.Fatalf("unexpected zip import result: %+v", out)
	}
	names := map[string]bool{}
	for _, it := range out.Imported {
		names[it.Name] = true
	}
	if !names["save/file8.rpgsave"] || !names["backup/nested/config.rpgsave"] || !names["other/config.rpgsave"] {
		t.Fatalf("missing imported files: %+v", out.Imported)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/saves", nil, []*http.Cookie{env.cookie}, nil)
	var list struct {
		Saves []SaveMeta `json:"saves"`
	}
	_ = json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	byName := map[string]SaveMeta{}
	for _, s := range list.Saves {
		byName[s.Name] = s
	}
	if byName["save/file8.rpgsave"].ID == 0 || byName["backup/nested/config.rpgsave"].ID == 0 {
		t.Fatalf("imported saves missing from list: %+v", list.Saves)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/saves/"+jsonNumber(byName["save/file8.rpgsave"].ID)+"/download", nil, []*http.Cookie{env.cookie}, nil)
	if got := readBody(t, res); got != "zip-eight" {
		t.Fatalf("downloaded zip save = %q", got)
	}

	// A non-zip payload with .zip name must be rejected cleanly.
	var bad bytes.Buffer
	mw2 := multipart.NewWriter(&bad)
	fw2, _ := mw2.CreateFormFile("files", "broken.zip")
	_, _ = fw2.Write([]byte("not a zip file"))
	_ = mw2.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+gid+"/saves", bad.Bytes(), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": mw2.FormDataContentType(), "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("broken zip status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()
}

func TestStaticAssetCachingAndGzip(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	cookies := []*http.Cookie{rt}

	// Plain static asset: ETag + max-age, then conditional 304.
	res := env.request(http.MethodGet, host, "/js/plugin.js", nil, cookies, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || body != "console.log('plugin');" {
		t.Fatalf("static plugin.js status=%d body=%q", res.StatusCode, body)
	}
	etag := res.Header.Get("ETag")
	if etag == "" || !strings.Contains(res.Header.Get("Cache-Control"), "max-age=300") {
		t.Fatalf("missing caching headers: ETag=%q Cache-Control=%q", etag, res.Header.Get("Cache-Control"))
	}
	res = env.request(http.MethodGet, host, "/js/plugin.js", nil, cookies, map[string]string{"If-None-Match": etag})
	res.Body.Close()
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional plugin.js status=%d, want 304", res.StatusCode)
	}

	// Gzip negotiation on compressible game assets (above the size threshold).
	bigJS := strings.Repeat("console.log('big plugin asset');\n", 32)
	bigPath := filepath.Join(env.gameDir, "www", "js", "big.js")
	if err := os.WriteFile(bigPath, []byte(bigJS), 0o644); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, host, "/js/big.js", nil, cookies, map[string]string{"Accept-Encoding": "gzip"})
	if res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip asset missing Content-Encoding: %v", res.Header)
	}
	zr, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(zr)
	zr.Close()
	res.Body.Close()
	if string(got) != bigJS {
		t.Fatalf("gzip asset body mismatch (len=%d want %d)", len(got), len(bigJS))
	}

	// Range requests are served uncompressed.
	res = env.request(http.MethodGet, host, "/js/big.js", nil, cookies, map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-6"})
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Encoding") != "" || readBody(t, res) != "console" {
		t.Fatalf("range request mismatch status=%d encoding=%q", res.StatusCode, res.Header.Get("Content-Encoding"))
	}

	// Runtime JS is gzipped and supports ETag revalidation.
	res = env.request(http.MethodGet, host, "/_rmo/runtime.js", nil, cookies, map[string]string{"Accept-Encoding": "gzip"})
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("runtime.js status=%d encoding=%q", res.StatusCode, res.Header.Get("Content-Encoding"))
	}
	rtEtag := res.Header.Get("ETag")
	res.Body.Close()
	if rtEtag == "" {
		t.Fatal("runtime.js missing ETag")
	}
	res = env.request(http.MethodGet, host, "/_rmo/runtime.js", nil, cookies, map[string]string{"If-None-Match": rtEtag})
	res.Body.Close()
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("runtime.js conditional status=%d, want 304", res.StatusCode)
	}

	// Boot HTML is gzipped when accepted.
	res = env.request(http.MethodGet, host, "/", nil, cookies, map[string]string{"Accept-Encoding": "gzip"})
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("index status=%d encoding=%q", res.StatusCode, res.Header.Get("Content-Encoding"))
	}
	zr, err = gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	htmlBody, _ := io.ReadAll(zr)
	zr.Close()
	res.Body.Close()
	if !strings.Contains(string(htmlBody), `/_rmo/boot.js?v=`) {
		t.Fatal("gzipped index HTML missing boot script tag")
	}
}

func TestCleanupExpiredAuthArtifacts(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	ts := now()
	if _, err := env.store.db.Exec(`INSERT INTO sessions(token_hash,user_id,expires_at,created_at) VALUES('old',1,?,?)`, ts-10, ts-100); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec(`INSERT INTO runtime_sessions(token_hash,user_id,game_id,expires_at,created_at,last_seen_at) VALUES('old',1,?,?,?,?)`, env.game.ID, ts-10, ts-100, ts-100); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec(`INSERT INTO sessions(token_hash,user_id,expires_at,created_at) VALUES('live',1,?,?)`, ts+3600, ts); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CleanupExpired(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := env.store.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE token_hash IN ('old','live')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("sessions after cleanup = %d, want 1", count)
	}
	if err := env.store.db.QueryRow(`SELECT COUNT(*) FROM runtime_sessions`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("runtime_sessions after cleanup = %d, want 0", count)
	}
}

func TestManagerSessionListAndRevoke(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	// Log in from a second "device".
	res := env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "admin", "password": "password123"}), nil,
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost", "User-Agent": "TestBrowser/1.0"})
	if res.StatusCode != 200 {
		t.Fatalf("login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	second := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	if second == nil {
		t.Fatal("second login produced no session cookie")
	}

	type sessionItem struct {
		ID         string `json:"id"`
		IP         string `json:"ip"`
		UserAgent  string `json:"user_agent"`
		Current    bool   `json:"current"`
		CreatedAt  int64  `json:"created_at"`
		LastSeenAt int64  `json:"last_seen_at"`
	}
	fetch := func(c *http.Cookie) []sessionItem {
		res := env.request(http.MethodGet, "localhost", "/api/v1/me/sessions", nil, []*http.Cookie{c}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("sessions status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Sessions []sessionItem `json:"sessions"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return out.Sessions
	}

	sessions := fetch(env.cookie)
	if len(sessions) != 2 {
		t.Fatalf("session count = %d, want 2 (%+v)", len(sessions), sessions)
	}
	currentCount := 0
	var otherID string
	for _, s := range sessions {
		if s.IP == "" || s.CreatedAt == 0 || s.LastSeenAt == 0 {
			t.Fatalf("session missing metadata: %+v", s)
		}
		if s.Current {
			currentCount++
		} else {
			otherID = s.ID
			if !strings.Contains(s.UserAgent, "TestBrowser") {
				t.Fatalf("other session user agent = %q", s.UserAgent)
			}
		}
	}
	if currentCount != 1 || otherID == "" {
		t.Fatalf("unexpected current flags: %+v", sessions)
	}

	// Revoke the other device; its cookie must stop working.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/me/sessions/"+otherID, nil, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("revoke status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{second}, nil)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("revoked session /me status=%d, want 401", res.StatusCode)
	}
	if got := fetch(env.cookie); len(got) != 1 {
		t.Fatalf("sessions after revoke = %d, want 1", len(got))
	}

	// Current session cannot be revoked through this endpoint; unknown IDs 404.
	currentID := ""
	for _, s := range fetch(env.cookie) {
		if s.Current {
			currentID = s.ID
		}
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/me/sessions/"+currentID, nil, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("revoking current session status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", "/api/v1/me/sessions/deadbeefdeadbeef", nil, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("revoking unknown session status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
}

func TestSaveBlobDeduplicationAndGC(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	st := env.store
	uid := int64(1)
	gid := env.game.ID

	dup := []byte("duplicated-save-content")
	sha := sha256bytes(dup)
	if _, err := st.ManagerPutSave(uid, gid, "a.rpgsave", dup, sha, "game", 5); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ManagerPutSave(uid, gid, "a.rpgsave", dup, sha, "game", 5); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ManagerPutSave(uid, gid, "b.rpgsave", dup, sha, "game", 5); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSnapshot(uid, gid, "snap", "", 5); err != nil {
		t.Fatal(err)
	}

	var blobCount int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM save_blobs`).Scan(&blobCount); err != nil {
		t.Fatal(err)
	}
	if blobCount != 1 {
		t.Fatalf("save_blobs count = %d, want 1", blobCount)
	}
	f, err := st.GetSaveFileByName(uid, gid, "a.rpgsave")
	if err != nil || !bytes.Equal(f.Data, dup) {
		t.Fatalf("GetSaveFileByName data=%q err=%v", f.Data, err)
	}
	rev, err := st.GetRevision(f.ID, f.Version)
	if err != nil || !bytes.Equal(rev.Data, dup) {
		t.Fatalf("GetRevision data=%q err=%v", rev.Data, err)
	}
	snaps, err := st.ListSnapshots(uid, gid)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("snapshots=%v err=%v", snaps, err)
	}
	_, entries, err := st.GetSnapshot(uid, gid, snaps[0].ID)
	if err != nil || len(entries) != 2 || !bytes.Equal(entries[0].Data, dup) {
		t.Fatalf("snapshot entries=%d err=%v", len(entries), err)
	}
	files, err := st.SnapshotFiles(uid, gid)
	if err != nil || len(files) != 2 || !bytes.Equal(files[0].Data, dup) {
		t.Fatalf("SnapshotFiles=%d err=%v", len(files), err)
	}

	// Snapshot restore must also read deduplicated data correctly.
	if _, err := st.ManagerPutSave(uid, gid, "a.rpgsave", []byte("new-content"), sha256bytes([]byte("new-content")), "game", 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RestoreSnapshot(uid, gid, snaps[0].ID, 5); err != nil {
		t.Fatal(err)
	}
	f, _ = st.GetSaveFileByName(uid, gid, "a.rpgsave")
	if !bytes.Equal(f.Data, dup) {
		t.Fatalf("restored save data=%q, want duplicated content", f.Data)
	}

	// Orphan blob cleanup: delete a user and verify their unique blob is removed.
	u2, err := st.CreateUser("tempuser", "hash", "user")
	if err != nil {
		t.Fatal(err)
	}
	only := []byte("user2-only-content")
	onlySha := sha256bytes(only)
	if _, err := st.ManagerPutSave(u2.ID, gid, "only.rpgsave", only, onlySha, "game", 5); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(u2.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.CleanupOrphanBlobs(); err != nil {
		t.Fatal(err)
	}
	var gone int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM save_blobs WHERE sha256=?`, onlySha).Scan(&gone); err != nil {
		t.Fatal(err)
	}
	if gone != 0 {
		t.Fatalf("orphan blob for deleted user still present")
	}
}

func TestAdminDatabaseBackup(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/backup", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != 401 && res.StatusCode != 403 {
		t.Fatalf("unauthenticated backup status=%d, want 401/403", res.StatusCode)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/backup", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("backup status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 16 || !bytes.HasPrefix(data, []byte("SQLite format 3\x00")) {
		t.Fatalf("backup is not a SQLite database (len=%d)", len(data))
	}
	cd := res.Header.Get("Content-Disposition")
	if !strings.Contains(cd, "rmo-backup-") || !strings.Contains(cd, ".db") {
		t.Fatalf("unexpected backup Content-Disposition: %q", cd)
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("backup Cache-Control = %q", res.Header.Get("Cache-Control"))
	}
}

func TestAdminForceLogoutAndPasswordResetRevokesSessions(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	origin := map[string]string{"Origin": "http://localhost"}
	jsonHdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}

	// Create a player account.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345", "role": "user"}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create user status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		User User `json:"user"`
	}
	_ = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	pid := jsonNumber(created.User.ID)

	login := func(password string) (*http.Cookie, int) {
		res := env.request(http.MethodPost, "localhost", "/api/v1/login",
			jsonBody(t, map[string]string{"username": "player1", "password": password}), nil, jsonHdr)
		code := res.StatusCode
		c := findCookie(res.Cookies(), sessionCookie)
		res.Body.Close()
		return c, code
	}
	checkMe := func(c *http.Cookie, want int) {
		res := env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{c}, nil)
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("/me status=%d, want %d", res.StatusCode, want)
		}
	}

	pc, code := login("pass12345")
	if code != 200 || pc == nil {
		t.Fatalf("player login status=%d", code)
	}
	checkMe(pc, 200)

	// Admin force logout terminates the player's manager sessions.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users/"+pid+"/logout", nil,
		[]*http.Cookie{env.cookie}, origin)
	if res.StatusCode != 200 {
		t.Fatalf("force logout status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	checkMe(pc, 401)

	// Password reset also revokes existing sessions.
	pc, code = login("pass12345")
	if code != 200 || pc == nil {
		t.Fatalf("second player login status=%d", code)
	}
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+pid,
		jsonBody(t, map[string]string{"password": "newpass456"}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("reset password status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	checkMe(pc, 401)
	if _, code := login("pass12345"); code != 401 {
		t.Fatalf("old password login status=%d, want 401", code)
	}
	pc2, code := login("newpass456")
	if code != 200 || pc2 == nil {
		t.Fatalf("new password login status=%d", code)
	}
	checkMe(pc2, 200)

	// Admin cannot force-logout themselves through the admin endpoint.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users/1/logout", nil,
		[]*http.Cookie{env.cookie}, origin)
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("self force logout status=%d, want 400", res.StatusCode)
	}
}

func TestAuditLogRecordsSecurityEvents(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	jsonHdr := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}

	// Failed login (wrong password) is audited.
	res := env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "admin", "password": "wrong"}), nil, jsonHdr)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("bad login status=%d", res.StatusCode)
	}
	// Successful login is audited.
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "admin", "password": "password123"}), nil, jsonHdr)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("login status=%d", res.StatusCode)
	}
	// Admin action creating a user is audited.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": "player2", "password": "pass12345", "role": "user"}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create user status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	fetch := func(query string) []AuditLog {
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/audit"+query, nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("audit status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Logs []AuditLog `json:"logs"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return out.Logs
	}
	all := fetch("?limit=50")
	if len(all) < 4 {
		t.Fatalf("audit log entries = %d, want >= 4 (%+v)", len(all), all)
	}
	seen := map[string]AuditLog{}
	for _, e := range all {
		seen[e.Action] = e
		if e.IP == "" {
			t.Fatalf("audit entry missing IP: %+v", e)
		}
	}
	for _, action := range []string{"setup", "login_failed", "login", "user_create"} {
		if _, ok := seen[action]; !ok {
			t.Fatalf("missing audit action %q in %+v", action, all)
		}
	}
	if seen["login_failed"].Username != "admin" || seen["user_create"].Username != "admin" {
		t.Fatalf("unexpected audit usernames: %+v", seen)
	}
	if !strings.Contains(seen["user_create"].Detail, "player2") {
		t.Fatalf("user_create detail = %q", seen["user_create"].Detail)
	}
	// Pagination with before_id returns older entries.
	page := fetch("?limit=2")
	if len(page) != 2 {
		t.Fatalf("limit=2 returned %d entries", len(page))
	}
	older := fetch("?limit=50&before_id=" + jsonNumber(page[len(page)-1].ID))
	if len(older) == 0 || older[0].ID >= page[len(page)-1].ID {
		t.Fatalf("before_id pagination returned wrong entries: %+v", older)
	}

	// Non-admin users are rejected.
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "player2", "password": "pass12345"}), nil, jsonHdr)
	pc := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/audit", nil, []*http.Cookie{pc}, nil)
	res.Body.Close()
	if res.StatusCode != 403 && res.StatusCode != 401 {
		t.Fatalf("regular user audit access status=%d, want 401/403", res.StatusCode)
	}
}

func TestRuntimeSessionLookupsAreConcurrentAndInvalidated(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	user, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	const token = "concurrent-runtime-token"
	tokenHash := sha256hex(token)
	if err := env.store.CreateRuntimeSession(tokenHash, user.ID, env.game.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			u, err := env.store.GetRuntimeSession(tokenHash, env.game.ID, time.Hour, i%2 == 0)
			if err != nil || u.ID != user.ID {
				t.Errorf("lookup %d = user %d err %v", i, u.ID, err)
			}
		}(i)
	}
	wg.Wait()
	if err := env.store.DeleteRuntimeSession(tokenHash, env.game.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.GetRuntimeSession(tokenHash, env.game.ID, time.Hour, false); !errors.Is(err, errNotFound) {
		t.Fatalf("deleted runtime session lookup err=%v, want not found", err)
	}
}

func TestRuntimeEventsFilterPaginationAndClear(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	post := func(level, msg string) {
		res := env.request(http.MethodPost, host, "/_rmo/api/events",
			jsonBody(t, map[string]string{"level": level, "message": msg}),
			[]*http.Cookie{rt}, map[string]string{"Content-Type": "application/json", "Origin": gameOrigin})
		if res.StatusCode != 200 {
			t.Fatalf("post event status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	post("error", "boom")
	post("warn", "careful")
	post("info", "note")

	gid := jsonNumber(env.game.ID)
	type eventItem struct {
		ID        int64  `json:"id"`
		Level     string `json:"level"`
		Message   string `json:"message"`
		CreatedAt int64  `json:"created_at"`
	}
	fetch := func(query string) []eventItem {
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+gid+"/events"+query, nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("events status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Events []eventItem `json:"events"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return out.Events
	}
	all := fetch("?limit=50")
	if len(all) != 3 || all[0].Message != "note" || all[2].Message != "boom" {
		t.Fatalf("events order unexpected: %+v", all)
	}
	errs := fetch("?level=error")
	if len(errs) != 1 || errs[0].Message != "boom" {
		t.Fatalf("error filter unexpected: %+v", errs)
	}
	page := fetch("?limit=2")
	if len(page) != 2 {
		t.Fatalf("limit=2 returned %d events", len(page))
	}
	older := fetch("?limit=2&before_id=" + jsonNumber(page[1].ID))
	if len(older) != 1 || older[0].Message != "boom" {
		t.Fatalf("before_id pagination unexpected: %+v", older)
	}
	res := env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+gid+"/events", nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("clear events status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if left := fetch(""); len(left) != 0 {
		t.Fatalf("events after clear = %d, want 0", len(left))
	}
}

func TestRuntimeAPIResponsesAreNotCached(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	for _, path := range []string{"/_rmo/api/files", "/_rmo/api/storage", "/_rmo/api/prefs"} {
		res := env.request(http.MethodGet, host, path, nil, []*http.Cookie{rt}, nil)
		body := readBody(t, res)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("%s status=%d body=%s", path, res.StatusCode, body)
		}
		if got := res.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s Cache-Control=%q, want no-store", path, got)
		}
	}
}

func TestRuntimeEventsLongUnicodeMessage(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	hdr := map[string]string{"Content-Type": "application/json", "Origin": gameOrigin}

	// More than 3000 bytes but fewer than 1500 runes used to panic the handler.
	msg := strings.Repeat("汉", 1001)
	res := env.request(http.MethodPost, host, "/_rmo/api/events",
		jsonBody(t, map[string]string{"level": "warn", "message": msg}),
		[]*http.Cookie{rt}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("long unicode event status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// A message longer than 1500 runes is truncated without splitting UTF-8.
	long := strings.Repeat("龙", 1600)
	res = env.request(http.MethodPost, host, "/_rmo/api/events",
		jsonBody(t, map[string]string{"level": "info", "message": long}),
		[]*http.Cookie{rt}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("overlong unicode event status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	events, err := env.store.ListEvents(env.game.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	gotLong, _ := events[0]["message"].(string)
	if utf8.RuneCountInString(gotLong) != 1500 || !strings.HasPrefix(gotLong, "龙") {
		t.Fatalf("truncated message runes=%d", utf8.RuneCountInString(gotLong))
	}
	if !utf8.ValidString(gotLong) {
		t.Fatalf("truncated message is not valid UTF-8")
	}
	gotWarn, _ := events[1]["message"].(string)
	if !utf8.ValidString(gotWarn) || gotWarn != msg {
		t.Fatalf("short unicode message changed: runes=%d valid=%t", utf8.RuneCountInString(gotWarn), utf8.ValidString(gotWarn))
	}
}

func TestRuntimeEventsBatch(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	hdr := map[string]string{"Content-Type": "application/json", "Origin": gameOrigin}
	res := env.request(http.MethodPost, host, "/_rmo/api/events",
		[]byte(`{"events":[{"level":"warn","message":"w1"},{"level":"bogus","message":"e1"},{"level":"info","message":""}]}`),
		[]*http.Cookie{rt}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("batch events status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var body struct {
		Added int `json:"added"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if body.Added != 2 {
		t.Fatalf("batch events added=%d, want 2", body.Added)
	}
	gid := jsonNumber(env.game.ID)
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+gid+"/events", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("events status=%d", res.StatusCode)
	}
	defer res.Body.Close()
	var out struct {
		Events []struct {
			Level   string `json:"level"`
			Message string `json:"message"`
		} `json:"events"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Events) != 2 || out.Events[0].Message != "e1" || out.Events[0].Level != "error" || out.Events[1].Message != "w1" {
		t.Fatalf("batch events unexpected: %+v", out.Events)
	}
	res2 := env.request(http.MethodPost, host, "/_rmo/api/events", []byte(`{"events":[]}`), []*http.Cookie{rt}, hdr)
	res2.Body.Close()
	if res2.StatusCode != 400 {
		t.Fatalf("empty batch status=%d, want 400", res2.StatusCode)
	}
}

func TestPlaytimeHeartbeatAndReports(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	hdr := map[string]string{"Content-Type": "application/json", "Origin": gameOrigin}

	beat := func(cookie *http.Cookie) *http.Response {
		return env.request(http.MethodPost, host, "/_rmo/api/heartbeat", []byte("{}"), []*http.Cookie{cookie}, hdr)
	}
	// Missing cookie is rejected.
	res := env.request(http.MethodPost, host, "/_rmo/api/heartbeat", []byte("{}"), nil, hdr)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("heartbeat without cookie status=%d", res.StatusCode)
	}
	// First heartbeat initializes the timer without crediting time.
	res = beat(rt)
	if res.StatusCode != 200 {
		t.Fatalf("first heartbeat status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var hb struct {
		Added int64 `json:"added"`
	}
	_ = json.NewDecoder(res.Body).Decode(&hb)
	res.Body.Close()
	if hb.Added != 0 {
		t.Fatalf("first heartbeat added=%d, want 0", hb.Added)
	}
	// Pretend 90 seconds have elapsed since the previous heartbeat.
	if _, err := env.store.db.Exec(`UPDATE runtime_sessions SET last_heartbeat_at=? WHERE game_id=?`, now()-90, env.game.ID); err != nil {
		t.Fatal(err)
	}
	res = beat(rt)
	if res.StatusCode != 200 {
		t.Fatalf("second heartbeat status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	_ = json.NewDecoder(res.Body).Decode(&hb)
	res.Body.Close()
	if hb.Added < 90 || hb.Added > 92 {
		t.Fatalf("second heartbeat added=%d, want ~90", hb.Added)
	}
	// Immediate extra heartbeat should not credit extra time.
	res = beat(rt)
	_ = json.NewDecoder(res.Body).Decode(&hb)
	res.Body.Close()
	if hb.Added != 0 {
		t.Fatalf("immediate heartbeat added=%d, want 0", hb.Added)
	}
	// Hidden/backgrounded time is subtracted from the credited delta.
	if _, err := env.store.db.Exec(`UPDATE runtime_sessions SET last_heartbeat_at=? WHERE game_id=?`, now()-90, env.game.ID); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, host, "/_rmo/api/heartbeat", []byte(`{"hidden_seconds":60}`), []*http.Cookie{rt}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("hidden heartbeat status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	_ = json.NewDecoder(res.Body).Decode(&hb)
	res.Body.Close()
	if hb.Added < 29 || hb.Added > 32 {
		t.Fatalf("hidden heartbeat added=%d, want ~30", hb.Added)
	}

	type dayEntry struct {
		Day     string `json:"day"`
		Seconds int64  `json:"seconds"`
	}
	type gameEntry struct {
		GameID  int64 `json:"game_id"`
		Seconds int64 `json:"seconds"`
	}
	type userEntry struct {
		Username string `json:"username"`
		Seconds  int64  `json:"seconds"`
	}
	type report struct {
		Days         int         `json:"days"`
		TotalSeconds int64       `json:"total_seconds"`
		TodaySeconds int64       `json:"today_seconds"`
		Daily        []dayEntry  `json:"daily"`
		Games        []gameEntry `json:"games"`
		Users        []userEntry `json:"users"`
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/stats/playtime?days=7", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("user stats status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var ur report
	_ = json.NewDecoder(res.Body).Decode(&ur)
	res.Body.Close()
	if ur.Days != 7 || len(ur.Daily) != 7 || ur.TotalSeconds < 90 || ur.TodaySeconds < 90 {
		t.Fatalf("unexpected user stats: %+v", ur)
	}
	if len(ur.Games) != 1 || ur.Games[0].GameID != env.game.ID || ur.Games[0].Seconds != ur.TotalSeconds {
		t.Fatalf("unexpected user game stats: %+v", ur.Games)
	}
	if ur.Daily[6].Seconds != ur.TodaySeconds {
		t.Fatalf("daily last day=%d, today=%d", ur.Daily[6].Seconds, ur.TodaySeconds)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/stats/playtime?days=7", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin stats status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var ar report
	_ = json.NewDecoder(res.Body).Decode(&ar)
	res.Body.Close()
	if ar.TotalSeconds != ur.TotalSeconds || len(ar.Users) != 1 || ar.Users[0].Username != "admin" || ar.Users[0].Seconds != ur.TotalSeconds {
		t.Fatalf("unexpected global stats: %+v", ar)
	}
	if len(ar.Games) != 1 || ar.Games[0].Seconds != ur.TotalSeconds {
		t.Fatalf("unexpected global game stats: %+v", ar.Games)
	}
}

func TestGameCoverUploadAndFallback(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)
	origin := map[string]string{"Origin": "http://localhost"}

	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00")
	upload := func(data []byte, filename string) *http.Response {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		fw, _ := w.CreateFormFile("cover", filename)
		_, _ = fw.Write(data)
		_ = w.Close()
		hdr := map[string]string{"Origin": "http://localhost", "Content-Type": w.FormDataContentType()}
		return env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+gid+"/cover", b.Bytes(), []*http.Cookie{env.cookie}, hdr)
	}

	// Non-image payload is rejected.
	res := upload([]byte("not an image"), "bad.txt")
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("non-image cover status=%d, want 400", res.StatusCode)
	}
	// Oversized image is rejected.
	big := append(append([]byte{}, png...), bytes.Repeat([]byte{0}, maxCoverBytes+10)...)
	res = upload(big, "big.png")
	res.Body.Close()
	if res.StatusCode != 413 {
		t.Fatalf("oversized cover status=%d, want 413", res.StatusCode)
	}
	// Valid PNG upload.
	res = upload(png, "cover.png")
	if res.StatusCode != 200 {
		t.Fatalf("upload cover status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/icon", nil, []*http.Cookie{env.cookie}, nil)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || !bytes.Equal(body, png) {
		t.Fatalf("cover download status=%d ct=%q len=%d", res.StatusCode, res.Header.Get("Content-Type"), len(body))
	}
	if res.Header.Get("ETag") == "" {
		t.Fatal("cover response missing ETag")
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid, nil, []*http.Cookie{env.cookie}, nil)
	var detail struct {
		HasIcon     bool `json:"has_icon"`
		CustomCover bool `json:"custom_cover"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if !detail.HasIcon || !detail.CustomCover {
		t.Fatalf("detail after cover upload: %+v", detail)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{env.cookie}, nil)
	var list struct {
		Games []struct {
			ID      int64 `json:"id"`
			HasIcon bool  `json:"has_icon"`
		} `json:"games"`
	}
	_ = json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	if len(list.Games) != 1 || !list.Games[0].HasIcon {
		t.Fatalf("list has_icon after cover upload: %+v", list.Games)
	}

	// Remove custom cover: fallback to (missing) original icon.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+gid+"/cover", nil, []*http.Cookie{env.cookie}, origin)
	if res.StatusCode != 200 {
		t.Fatalf("delete cover status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/icon", nil, []*http.Cookie{env.cookie}, nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("icon after cover removal status=%d, want 404", res.StatusCode)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid, nil, []*http.Cookie{env.cookie}, nil)
	detail.HasIcon, detail.CustomCover = true, true
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if detail.HasIcon || detail.CustomCover {
		t.Fatalf("detail after cover removal: %+v", detail)
	}
}

func TestPluginStorageSyncApi(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	hdr := map[string]string{"Content-Type": "application/json", "Origin": gameOrigin}
	cookies := []*http.Cookie{rt}

	post := func(changes []map[string]any) *http.Response {
		return env.request(http.MethodPost, host, "/_rmo/api/storage", jsonBody(t, map[string]any{"changes": changes}), cookies, hdr)
	}
	// Put two entries (localStorage + IndexedDB namespaced keys).
	res := post([]map[string]any{
		{"key": "ls:questFlag", "value": "yes", "base_version": 0},
		{"key": `idb:localforage/keyvaluepairs/%22k%22`, "value": `{"a":1}`, "base_version": 0},
	})
	if res.StatusCode != 200 {
		t.Fatalf("storage put status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var out struct {
		Applied []StorageEntry `json:"applied"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	if len(out.Applied) != 2 || out.Applied[0].Version != 1 || out.Applied[1].Version != 1 {
		t.Fatalf("unexpected applied entries: %+v", out.Applied)
	}

	// Stale base version conflicts and returns the current server value.
	res = post([]map[string]any{{"key": "ls:questFlag", "value": "no", "base_version": 0}})
	if res.StatusCode != 200 {
		t.Fatalf("conflict status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var conflict struct {
		Applied   []StorageEntry `json:"applied"`
		Conflicts []StorageEntry `json:"conflicts"`
	}
	_ = json.NewDecoder(res.Body).Decode(&conflict)
	res.Body.Close()
	if len(conflict.Applied) != 0 || len(conflict.Conflicts) != 1 || conflict.Conflicts[0].Value != "yes" || conflict.Conflicts[0].Version != 1 {
		t.Fatalf("unexpected conflict result: %+v", conflict)
	}

	// Correct base version updates the value; null value deletes it.
	res = post([]map[string]any{{"key": "ls:questFlag", "value": "no", "base_version": 1}})
	var updated struct {
		Applied []StorageEntry `json:"applied"`
	}
	_ = json.NewDecoder(res.Body).Decode(&updated)
	res.Body.Close()
	if len(updated.Applied) != 1 || updated.Applied[0].Version != 2 || updated.Applied[0].Value != "no" {
		t.Fatalf("unexpected update result: %+v", updated)
	}
	res = post([]map[string]any{{"key": "ls:questFlag", "value": nil, "base_version": 2}})
	var deleted struct {
		Applied []StorageEntry `json:"applied"`
	}
	_ = json.NewDecoder(res.Body).Decode(&deleted)
	res.Body.Close()
	if len(deleted.Applied) != 1 || !deleted.Applied[0].Deleted || deleted.Applied[0].Version != 3 {
		t.Fatalf("unexpected delete result: %+v", deleted)
	}

	// GET lists only remaining entries.
	res = env.request(http.MethodGet, host, "/_rmo/api/storage", nil, cookies, nil)
	if res.StatusCode != 200 {
		t.Fatalf("storage get status=%d", res.StatusCode)
	}
	var listed struct {
		Entries []StorageEntry `json:"entries"`
	}
	_ = json.NewDecoder(res.Body).Decode(&listed)
	res.Body.Close()
	if len(listed.Entries) != 1 || listed.Entries[0].Key != `idb:localforage/keyvaluepairs/%22k%22` {
		t.Fatalf("unexpected storage list: %+v", listed.Entries)
	}

	// Boot script includes synced storage entries so localStorage can restore synchronously.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, nil)
	bootJS := readBody(t, res)
	if !strings.Contains(bootJS, `"storage":[`) || !strings.Contains(bootJS, "idb:localforage") {
		t.Fatal("boot script missing synced storage snapshot")
	}

	// Oversized value and invalid key are rejected.
	big := strings.Repeat("a", storageMaxValueBytes+1)
	res = post([]map[string]any{{"key": "ls:big", "value": big, "base_version": 0}})
	res.Body.Close()
	if res.StatusCode != 413 {
		t.Fatalf("oversized value status=%d, want 413", res.StatusCode)
	}
	res = post([]map[string]any{{"key": strings.Repeat("k", storageMaxKeyLen+1), "value": "x", "base_version": 0}})
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("invalid key status=%d, want 400", res.StatusCode)
	}
}

func TestAdminUserSavesAndSnapshots(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	jsonHdr := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	origin := map[string]string{"Origin": "http://localhost"}

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": "player3", "password": "pass12345", "role": "user"}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create user status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		User User `json:"user"`
	}
	_ = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	pid := created.User.ID
	uidStr := jsonNumber(pid)
	gid := jsonNumber(env.game.ID)

	// Seed target user's saves and snapshot directly in the store.
	data1 := []byte("target-save-v1")
	if _, err := env.store.ManagerPutSave(pid, env.game.ID, "file1.rpgsave", data1, sha256bytes(data1), "game", 5); err != nil {
		t.Fatal(err)
	}
	data2 := []byte("target-save-v2")
	if _, err := env.store.ManagerPutSave(pid, env.game.ID, "file1.rpgsave", data2, sha256bytes(data2), "game", 5); err != nil {
		t.Fatal(err)
	}
	snap, err := env.store.CreateSnapshot(pid, env.game.ID, "admin-view-snap", "", 5)
	if err != nil {
		t.Fatal(err)
	}

	// Game list for the target user.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/"+uidStr+"/games", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin user games status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var gamesOut struct {
		User  map[string]any `json:"user"`
		Games []struct {
			ID        int64 `json:"id"`
			SaveCount int64 `json:"save_count"`
		} `json:"games"`
	}
	_ = json.NewDecoder(res.Body).Decode(&gamesOut)
	res.Body.Close()
	if gamesOut.User["username"] != "player3" || len(gamesOut.Games) != 1 || gamesOut.Games[0].ID != env.game.ID || gamesOut.Games[0].SaveCount != 1 {
		t.Fatalf("unexpected admin user games: %+v", gamesOut)
	}

	// Saves + snapshots listing.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/"+uidStr+"/games/"+gid+"/saves", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin saves list status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var savesOut struct {
		Saves     []SaveMeta `json:"saves"`
		Snapshots []Snapshot `json:"snapshots"`
		RunGame   any        `json:"-"`
	}
	_ = json.NewDecoder(res.Body).Decode(&savesOut)
	res.Body.Close()
	if len(savesOut.Saves) != 1 || savesOut.Saves[0].Name != "file1.rpgsave" || len(savesOut.Snapshots) != 1 {
		t.Fatalf("unexpected admin saves list: %+v", savesOut)
	}
	saveID := jsonNumber(savesOut.Saves[0].ID)

	// Download target save.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/"+uidStr+"/games/"+gid+"/saves/"+saveID+"/download", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 || readBody(t, res) != string(data2) {
		t.Fatalf("admin download mismatch status=%d", res.StatusCode)
	}
	// History and restore old version.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/"+uidStr+"/games/"+gid+"/saves/"+saveID+"/revisions", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("admin revisions status=%d", res.StatusCode)
	}
	var revsOut struct {
		Revisions []Revision `json:"revisions"`
	}
	_ = json.NewDecoder(res.Body).Decode(&revsOut)
	res.Body.Close()
	if len(revsOut.Revisions) != 2 {
		t.Fatalf("admin revisions len=%d", len(revsOut.Revisions))
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users/"+uidStr+"/games/"+gid+"/saves/"+saveID+"/restore",
		jsonBody(t, map[string]int{"version": 1}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("admin restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/"+uidStr+"/games/"+gid+"/saves/"+saveID+"/download", nil, []*http.Cookie{env.cookie}, nil)
	if got := readBody(t, res); got != string(data1) {
		t.Fatalf("target save after admin restore = %q, want %q", got, data1)
	}

	// Snapshot download and restore through admin endpoints.
	snapPath := "/api/v1/admin/users/" + uidStr + "/games/" + gid + "/snapshots/" + jsonNumber(snap.ID)
	res = env.request(http.MethodGet, "localhost", snapPath+"/download", nil, []*http.Cookie{env.cookie}, nil)
	zb, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.HasPrefix(zb, []byte("PK")) {
		t.Fatalf("admin snapshot download status=%d len=%d", res.StatusCode, len(zb))
	}
	res = env.request(http.MethodPost, "localhost", snapPath+"/restore", nil, []*http.Cookie{env.cookie}, origin)
	if res.StatusCode != 200 {
		t.Fatalf("admin snapshot restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", snapPath, nil, []*http.Cookie{env.cookie}, origin)
	if res.StatusCode != 200 {
		t.Fatalf("admin snapshot delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Delete target save.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/users/"+uidStr+"/games/"+gid+"/saves/"+saveID, nil, []*http.Cookie{env.cookie}, origin)
	if res.StatusCode != 200 {
		t.Fatalf("admin delete save status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Regular users must be denied.
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "player3", "password": "pass12345"}), nil, jsonHdr)
	pc := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users/1/games", nil, []*http.Cookie{pc}, nil)
	res.Body.Close()
	if res.StatusCode != 403 && res.StatusCode != 401 {
		t.Fatalf("regular user admin saves access status=%d", res.StatusCode)
	}
}

func TestScanAndRegisterValidation(t *testing.T) {
	env := newTestEnv(t)
	// Not logged in / no users yet: admin API must reject.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan", jsonBody(t, map[string]string{"path": env.gameDir}), nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("scan without auth = %d, want 401", res.StatusCode)
	}
	res.Body.Close()

	env.setupAndRegister()
	// Scanning the game directory finds the fixture and marks it as already registered.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/scan", jsonBody(t, map[string]string{"path": filepath.Dir(env.gameDir)}), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("scan status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(res.Body).Decode(&scan)
	res.Body.Close()
	if len(scan.Candidates) != 1 || !scan.Candidates[0].Already || scan.Candidates[0].Engine != "mv" || scan.Candidates[0].Directory != "FixtureGame" {
		t.Fatalf("unexpected scan result: %+v", scan.Candidates)
	}
	// Regular users must not see admin endpoints, server paths, or other users' data.
	env.store.CreateUser("player", "x", "user")
	player, _ := env.store.GetUserByUsername("player")
	playerSess := randomToken(16)
	_ = env.store.CreateSession(sha256hex(playerSess), player.ID, time.Now().Add(time.Hour).Unix(), "", "")
	pc := &http.Cookie{Name: sessionCookie, Value: playerSess}

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users", nil, []*http.Cookie{pc}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("player admin status=%d, want 403", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID), nil, []*http.Cookie{pc}, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("player game detail status=%d", res.StatusCode)
	}
	if strings.Contains(body, env.gameDir) || strings.Contains(body, `"root_path"`) || strings.Contains(body, `"web_root"`) {
		t.Error("server filesystem path leaked to regular player")
	}

	// Player saves are isolated: fixture save placed via runtime for admin is not visible to player.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/saves", nil, []*http.Cookie{pc}, nil)
	var psaves struct {
		Saves []SaveMeta `json:"saves"`
	}
	_ = json.NewDecoder(res.Body).Decode(&psaves)
	res.Body.Close()
	if len(psaves.Saves) != 0 {
		t.Errorf("new player saw %d saves, want 0", len(psaves.Saves))
	}
}

func TestPasswordPolicyAndDisable(t *testing.T) {
	env := newTestEnv(t)
	jsonHdr := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}

	// Status exposes the configured minimum length to the UI.
	res := env.request(http.MethodGet, "localhost", "/api/v1/status", nil, nil, nil)
	var status struct {
		PasswordMinLength int `json:"password_min_length"`
	}
	_ = json.NewDecoder(res.Body).Decode(&status)
	res.Body.Close()
	if res.StatusCode != 200 || status.PasswordMinLength != 8 {
		t.Fatalf("status password_min_length=%d code=%d, want 8", status.PasswordMinLength, res.StatusCode)
	}

	// Setup rejects a password shorter than the default policy.
	res = env.request(http.MethodPost, "localhost", "/api/v1/setup", jsonBody(t, map[string]string{"username": "admin", "password": "1"}), nil,
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost", "Accept-Language": "en"})
	var shortResp struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&shortResp)
	res.Body.Close()
	if res.StatusCode != 400 || shortResp.Error != "Password must be at least 8 characters" {
		t.Fatalf("short setup password status=%d error=%q", res.StatusCode, shortResp.Error)
	}

	res = env.request(http.MethodPost, "localhost", "/api/v1/setup", jsonBody(t, map[string]string{"username": "admin", "password": "password123"}), nil, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("setup status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	adminCookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	if adminCookie == nil {
		t.Fatal("no session cookie from setup")
	}

	// Admin create/reset also enforce the policy.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users", jsonBody(t, map[string]string{"username": "user1", "password": "a", "role": "user"}),
		[]*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 400 {
		t.Fatalf("create user with short password status = %d, want 400", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users", jsonBody(t, map[string]string{"username": "user1", "password": "pass12345", "role": "user"}),
		[]*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create user status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		User User `json:"user"`
	}
	_ = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+jsonNumber(created.User.ID), jsonBody(t, map[string]string{"password": "b"}),
		[]*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 400 {
		t.Fatalf("reset to short password status = %d, want 400", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+jsonNumber(created.User.ID), jsonBody(t, map[string]string{"password": "newpass456"}),
		[]*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("reset password status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// CSV import validates every row before writing any user.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users/import",
		jsonBody(t, map[string]string{"text": "username,password,role\nshorty,abc,user"}),
		[]*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 400 {
		t.Fatalf("import with short password status = %d, want 400", res.StatusCode)
	}
	res.Body.Close()

	// New password works, old one does not.
	res = env.request(http.MethodPost, "localhost", "/api/v1/login", jsonBody(t, map[string]string{"username": "user1", "password": "newpass456"}), nil, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("login with new password status = %d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/login", jsonBody(t, map[string]string{"username": "user1", "password": "pass12345"}), nil, jsonHdr)
	if res.StatusCode != 401 {
		t.Fatalf("login with old password status = %d, want 401", res.StatusCode)
	}
	res.Body.Close()

	// Self-service password change enforces the minimum too.
	res = env.request(http.MethodPost, "localhost", "/api/v1/me/password", jsonBody(t, map[string]string{"old_password": "password123", "new_password": "short"}),
		[]*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 400 {
		t.Fatalf("short self-service password status = %d, want 400", res.StatusCode)
	}
	res.Body.Close()

	// Empty passwords are still rejected.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users", jsonBody(t, map[string]string{"username": "u2", "password": "", "role": "user"}),
		[]*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 400 {
		t.Fatalf("create user with empty password status = %d, want 400", res.StatusCode)
	}
	res.Body.Close()

	// Setting the minimum to 0 restores the legacy non-empty-only behaviour.
	env.app.cfg.PasswordMinLength = 0
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users", jsonBody(t, map[string]string{"username": "shortuser", "password": "pw", "role": "user"}),
		[]*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("disabled password minimum status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

func TestInjectGameHTMLNormalizesViewport(t *testing.T) {
	// Existing narrow viewport meta is replaced, not duplicated.
	raw := []byte(`<!doctype html><html><head><meta name="viewport" content="user-scalable=no"><title>x</title></head><body></body></html>`)
	out := injectGameHTML(raw, "<script>BOOT</script>")
	if strings.Count(out, `name="viewport"`) != 1 {
		t.Fatalf("expected exactly one viewport meta, got: %s", out)
	}
	if !strings.Contains(out, `content="width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no, viewport-fit=cover"`) {
		t.Error("viewport meta was not normalized for tablets")
	}
	if !strings.Contains(out, `<head><script>BOOT</script>`) || !strings.Contains(out, `<title>x</title></head>`) {
		t.Errorf("injection order unexpected: %s", out)
	}
	// Attribute order/content-before-name variants are also recognized.
	raw2 := []byte(`<html><head><meta content="width=980" name='viewport'></head><body></body></html>`)
	out2 := injectGameHTML(raw2, "<script>BOOT</script>")
	if strings.Count(out2, `name="viewport"`) != 1 || strings.Contains(out2, "name='viewport'") || strings.Contains(out2, "width=980") {
		t.Errorf("content-first viewport meta not replaced: %s", out2)
	}
	// No head tag: injected before the document.
	out3 := injectGameHTML([]byte(`<body>hi</body>`), "<script>BOOT</script>")
	if !strings.HasPrefix(out3, `<meta name="viewport"`) || !strings.Contains(out3, "<script>BOOT</script>") {
		t.Errorf("viewport/boot not prepended when head is missing: %s", out3)
	}
}

func TestSaveSnapshotCreateRestoreDownloadAndLimit(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.SnapshotLimit = 2
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	gid := jsonNumber(env.game.ID)
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	put := func(base int, name, body string) {
		t.Helper()
		res := env.request(http.MethodPut, host, "/_rmo/api/files/"+name, []byte(body), []*http.Cookie{rt},
			map[string]string{"X-RMO-Base-Version": jsonNumber(int64(base)), "Origin": gameOrigin})
		if res.StatusCode != 200 {
			t.Fatalf("PUT %s base %d status=%d body=%s", name, base, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	managerReq := func(method, target string, body []byte, contentType string) *http.Response {
		h := map[string]string{"Origin": "http://localhost"}
		if contentType != "" {
			h["Content-Type"] = contentType
		}
		return env.request(method, "localhost", target, body, []*http.Cookie{env.cookie}, h)
	}

	// No saves yet: snapshot creation must fail cleanly.
	res := managerReq(http.MethodPost, "/api/v1/games/"+gid+"/snapshots", jsonBody(t, map[string]string{"name": "empty"}), "application/json")
	if res.StatusCode != 400 {
		t.Fatalf("snapshot with no saves status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	put(0, "file1.rpgsave", "save-one-v1")
	put(0, "file2.rpgsave", "save-two-v1")

	// Create snapshot #1 and #2, then hit the configured limit of 2.
	res = managerReq(http.MethodPost, "/api/v1/games/"+gid+"/snapshots", jsonBody(t, map[string]string{"name": "Chapter 1", "note": "before boss"}), "application/json")
	if res.StatusCode != 201 {
		t.Fatalf("create snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	_ = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	if created.Snapshot.ID == 0 || created.Snapshot.FileCount != 2 || created.Snapshot.TotalSize != int64(len("save-one-v1")+len("save-two-v1")) {
		t.Fatalf("unexpected snapshot: %+v", created.Snapshot)
	}
	res = managerReq(http.MethodPost, "/api/v1/games/"+gid+"/snapshots", jsonBody(t, map[string]string{"name": "Chapter 2"}), "application/json")
	if res.StatusCode != 201 {
		t.Fatalf("create second snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var second struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	_ = json.NewDecoder(res.Body).Decode(&second)
	res.Body.Close()
	res = managerReq(http.MethodPost, "/api/v1/games/"+gid+"/snapshots", jsonBody(t, map[string]string{"name": "over limit"}), "application/json")
	if res.StatusCode != 409 {
		t.Fatalf("snapshot over limit status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Game detail exposes snapshots and the configured limit.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid, nil, []*http.Cookie{env.cookie}, nil)
	var detail struct {
		Snapshots     []Snapshot `json:"snapshots"`
		SnapshotLimit int        `json:"snapshot_limit"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if len(detail.Snapshots) != 2 || detail.SnapshotLimit != 2 {
		t.Fatalf("detail snapshots=%d limit=%d", len(detail.Snapshots), detail.SnapshotLimit)
	}

	// Mutate after snapshot #1: update file1, delete file2, add file3.
	put(1, "file1.rpgsave", "save-one-v2")
	res = env.request(http.MethodDelete, host, "/_rmo/api/files/file2.rpgsave", nil, []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "1", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("delete file2 status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	put(0, "file3.rpgsave", "new-after-snapshot")

	// Download snapshot zip.
	res = managerReq(http.MethodGet, "/api/v1/games/"+gid+"/snapshots/"+jsonNumber(created.Snapshot.ID)+"/download", nil, "")
	zipData := readBody(t, res)
	if res.StatusCode != 200 || !strings.HasPrefix(zipData, "PK") {
		t.Fatalf("snapshot download status=%d len=%d", res.StatusCode, len(zipData))
	}

	// Restore snapshot #1: file1/file2 return to v1 content, file3 is tombstoned.
	res = managerReq(http.MethodPost, "/api/v1/games/"+gid+"/snapshots/"+jsonNumber(created.Snapshot.ID)+"/restore", nil, "")
	if res.StatusCode != 200 {
		t.Fatalf("restore snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var restored struct {
		Restored []string `json:"restored"`
		Removed  []string `json:"removed"`
	}
	_ = json.NewDecoder(res.Body).Decode(&restored)
	res.Body.Close()
	if len(restored.Restored) != 2 || len(restored.Removed) != 1 || restored.Removed[0] != "file3.rpgsave" {
		t.Fatalf("unexpected restore result: %+v", restored)
	}
	f1, _ := env.store.GetSaveFileByName(admin.ID, env.game.ID, "file1.rpgsave")
	if string(f1.Data) != "save-one-v1" || f1.Version != 3 || f1.Deleted {
		t.Fatalf("file1 after restore: data=%q version=%d deleted=%v", f1.Data, f1.Version, f1.Deleted)
	}
	f2, _ := env.store.GetSaveFileByName(admin.ID, env.game.ID, "file2.rpgsave")
	if string(f2.Data) != "save-two-v1" || f2.Deleted {
		t.Fatalf("file2 after restore: data=%q deleted=%v", f2.Data, f2.Deleted)
	}
	f3, _ := env.store.GetSaveFileByName(admin.ID, env.game.ID, "file3.rpgsave")
	if !f3.Deleted {
		t.Fatalf("file3 should be tombstoned after restore")
	}
	revs, _ := env.store.ListRevisions(f1.ID)
	if len(revs) == 0 || revs[0].Reason != "snapshot" {
		t.Fatalf("expected snapshot revision for file1, got %+v", revs)
	}

	// Deleting a snapshot frees the slot; deleting again is 404.
	res = managerReq(http.MethodDelete, "/api/v1/games/"+gid+"/snapshots/"+jsonNumber(second.Snapshot.ID), nil, "")
	if res.StatusCode != 200 {
		t.Fatalf("delete snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = managerReq(http.MethodDelete, "/api/v1/games/"+gid+"/snapshots/"+jsonNumber(second.Snapshot.ID), nil, "")
	if res.StatusCode != 404 {
		t.Fatalf("delete missing snapshot status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Regular players cannot see or restore the admin's snapshot.
	player, err := env.store.CreateUser("player", "x", "user")
	if err != nil {
		t.Fatal(err)
	}
	playerSess := randomToken(16)
	_ = env.store.CreateSession(sha256hex(playerSess), player.ID, time.Now().Add(time.Hour).Unix(), "", "")
	pc := &http.Cookie{Name: sessionCookie, Value: playerSess}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+gid+"/snapshots", nil, []*http.Cookie{pc}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("player list snapshots status=%d", res.StatusCode)
	}
	var playerList struct {
		Snapshots []Snapshot `json:"snapshots"`
	}
	_ = json.NewDecoder(res.Body).Decode(&playerList)
	res.Body.Close()
	if len(playerList.Snapshots) != 0 {
		t.Fatalf("player saw %d admin snapshots", len(playerList.Snapshots))
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+gid+"/snapshots/"+jsonNumber(created.Snapshot.ID)+"/restore", nil, []*http.Cookie{pc},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("player restore admin snapshot status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
}

func TestUserQuotaEnforced(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	admin, _ := env.store.GetUserByUsername("admin")
	uid := jsonNumber(admin.ID)

	// Admin sets a 10-byte quota for the user.
	res := env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+uid, jsonBody(t, map[string]int64{"quota_bytes": 10}),
		[]*http.Cookie{env.cookie}, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("set quota status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var patched struct {
		User User `json:"user"`
	}
	_ = json.NewDecoder(res.Body).Decode(&patched)
	res.Body.Close()
	if patched.User.QuotaBytes != 10 {
		t.Fatalf("quota_bytes=%d, want 10", patched.User.QuotaBytes)
	}
	// Negative quota is rejected.
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+uid, jsonBody(t, map[string]int64{"quota_bytes": -1}),
		[]*http.Cookie{env.cookie}, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("negative quota status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()

	put := func(base int, name, body string) *http.Response {
		return env.request(http.MethodPut, host, "/_rmo/api/files/"+name, []byte(body), []*http.Cookie{rt},
			map[string]string{"X-RMO-Base-Version": jsonNumber(int64(base)), "Origin": gameOrigin})
	}
	res = put(0, "file1.rpgsave", "123456")
	if res.StatusCode != 200 {
		t.Fatalf("first save status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = put(0, "file2.rpgsave", "12345") // total 11 > 10
	if res.StatusCode != 413 {
		t.Fatalf("over quota save status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// Overwriting the same file within quota is allowed.
	res = put(1, "file1.rpgsave", "1234567890")
	if res.StatusCode != 200 {
		t.Fatalf("overwrite within quota status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// Manager import is also blocked by quota.
	big := bytes.Repeat([]byte("a"), 10)
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "big.rpgsave", big, sha256bytes(big), "import", 3); err != errQuotaExceeded {
		t.Fatalf("ManagerPutSave over quota err=%v, want errQuotaExceeded", err)
	}
	// Deleting the active save frees space for a new file.
	res = env.request(http.MethodDelete, host, "/_rmo/api/files/file1.rpgsave", nil, []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "2", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("delete file1 status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = put(0, "file2.rpgsave", "x")
	if res.StatusCode != 200 {
		t.Fatalf("save after freeing quota status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// Admin user list reports quota and usage.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/users", nil, []*http.Cookie{env.cookie}, nil)
	var users struct {
		Users []AdminUserView `json:"users"`
	}
	_ = json.NewDecoder(res.Body).Decode(&users)
	res.Body.Close()
	if len(users.Users) != 1 || users.Users[0].QuotaBytes != 10 || users.Users[0].SaveBytes != 1 || users.Users[0].SaveCount != 1 {
		t.Fatalf("unexpected admin users view: %+v", users.Users)
	}
}

func TestChangePasswordRevokesOtherSessions(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"

	// Second manager login for the same user.
	res := env.request(http.MethodPost, "localhost", "/api/v1/login", jsonBody(t, map[string]string{"username": "admin", "password": "password123"}),
		nil, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("second login status=%d", res.StatusCode)
	}
	otherCookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	if otherCookie == nil {
		t.Fatal("no cookie from second login")
	}

	// Wrong current password must fail.
	res = env.request(http.MethodPost, "localhost", "/api/v1/me/password", jsonBody(t, map[string]string{"old_password": "wrong", "new_password": "newpass123"}),
		[]*http.Cookie{env.cookie}, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("wrong old password status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()

	res = env.request(http.MethodPost, "localhost", "/api/v1/me/password", jsonBody(t, map[string]string{"old_password": "password123", "new_password": "newpass123"}),
		[]*http.Cookie{env.cookie}, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("change password status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Current session remains valid; other manager session and runtime session are revoked.
	res = env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("current session after password change=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{otherCookie}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("other session after password change=%d, want 401", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("runtime session after password change=%d, want 401", res.StatusCode)
	}
	res.Body.Close()

	// Old password no longer works; new password does.
	res = env.request(http.MethodPost, "localhost", "/api/v1/login", jsonBody(t, map[string]string{"username": "admin", "password": "password123"}),
		nil, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 401 {
		t.Fatalf("old password login status=%d, want 401", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/login", jsonBody(t, map[string]string{"username": "admin", "password": "newpass123"}),
		nil, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("new password login status=%d", res.StatusCode)
	}
	res.Body.Close()
}

func TestLoginRateLimit(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	createUserViaAdmin(t, env, "limituser", "pass12345", "user")
	env.app.cfg.LoginMaxFails = 3
	env.app.cfg.LoginLockMinutes = 5

	loginFrom := func(remote, username, password string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/login", bytes.NewReader(jsonBody(t, map[string]string{"username": username, "password": password})))
		req.Host = "localhost"
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost")
		rec := httptest.NewRecorder()
		env.app.ServeHTTP(rec, req)
		return rec
	}

	// Three failures from one IP lock both that IP and the targeted account.
	for i := 0; i < 3; i++ {
		if rec := loginFrom("192.0.2.10:4444", "admin", "wrong"); rec.Code != 401 {
			t.Fatalf("failed login %d status=%d, want 401", i, rec.Code)
		}
	}
	rec := loginFrom("192.0.2.10:4444", "admin", "password123")
	if rec.Code != 429 {
		t.Fatalf("locked login status=%d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 response missing Retry-After header")
	}

	// The account is also locked from another IP (distributed brute-force guard).
	if rec := loginFrom("198.51.100.7:4444", "admin", "password123"); rec.Code != 429 {
		t.Fatalf("account lock from another IP status=%d, want 429", rec.Code)
	}
	// A different account from a different IP is unaffected.
	if rec := loginFrom("198.51.100.7:4444", "limituser", "pass12345"); rec.Code != 200 {
		t.Fatalf("other account login status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Rotating usernames from one IP still triggers the IP bucket.
	for i := 0; i < 3; i++ {
		name := "ghost" + strconv.Itoa(i)
		if rec := loginFrom("203.0.113.50:5555", name, "wrong"); rec.Code != 401 {
			t.Fatalf("ghost login %d status=%d, want 401", i, rec.Code)
		}
	}
	if rec := loginFrom("203.0.113.50:5555", "limituser", "pass12345"); rec.Code != 429 {
		t.Fatalf("IP lock after rotating usernames status=%d, want 429", rec.Code)
	}
}

// Ensure fixture game files can be walked without surprises and keep helpers used.
func TestFixtureDirectoryWalker(t *testing.T) {
	env := newTestEnv(t)
	count := 0
	err := filepath.WalkDir(env.gameDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			count++
		}
		return nil
	})
	if err != nil || count != 8 {
		t.Fatalf("fixture file count=%d err=%v, want 8", count, err)
	}
}
