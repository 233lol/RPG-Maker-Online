package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fakeGameFS struct {
	identity string
	mode     string
}

func (f fakeGameFS) Identity() string { return f.identity }
func (f fakeGameFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	switch f.mode {
	case "stat-unavailable":
		return gameFileInfo{}, errStorageUnavailable
	case "stat-notfound":
		return gameFileInfo{}, errGameFileNotFound
	case "stat-error":
		return gameFileInfo{}, errors.New("boom")
	case "read-unavailable":
		return gameFileInfo{Size: 10, ModTime: time.Unix(100, 0)}, nil
	case "open-error":
		return gameFileInfo{Size: 2 << 20, ModTime: time.Unix(100, 0)}, nil
	}
	return gameFileInfo{}, errGameFileNotFound
}
func (f fakeGameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	if f.mode == "open-error" {
		return nil, gameFileInfo{}, errStorageUnavailable
	}
	return nil, gameFileInfo{}, errGameFileNotFound
}
func (f fakeGameFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	if f.mode == "read-unavailable" {
		return nil, errStorageUnavailable
	}
	return nil, errGameFileNotFound
}
func (f fakeGameFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) { return nil, nil }

func writeTestFile(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestServeStaticGameFileBranches(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "page.html", []byte(`<html><head></head><body><img src="/img/a.png"></body></html>`))
	writeTestFile(t, root, "style.css", []byte(`body{background:url('/img/a.png')}`))
	writeTestFile(t, root, "small.txt", []byte("hello-world"))
	writeTestFile(t, root, "range.txt", bytes.Repeat([]byte("a"), 2<<20))
	writeTestFile(t, root, "gzip.txt", bytes.Repeat([]byte("compress-me "), 100_000))
	lfs := newLocalGameFS(root, "")
	app := &App{}
	serve := func(method, rel string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/"+rel, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.serveStaticGameFile(rec, req, lfs, rel, rel, "test", "/play/g", "")
		return rec
	}

	rec := serve(http.MethodGet, "page.html", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `/_rmo/runtime.js`) || !strings.Contains(rec.Body.String(), `/play/g/img/a.png`) {
		t.Fatalf("html response code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = serve(http.MethodGet, "style.css", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `/play/g/img/a.png`) {
		t.Fatalf("css response code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = serve(http.MethodGet, "small.txt", nil)
	if rec.Code != 200 || rec.Body.String() != "hello-world" {
		t.Fatalf("small response code=%d body=%q", rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	rec = serve(http.MethodHead, "small.txt", nil)
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("head response code=%d len=%d", rec.Code, rec.Body.Len())
	}
	rec = serve(http.MethodGet, "small.txt", map[string]string{"If-None-Match": etag})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("conditional response code=%d", rec.Code)
	}

	// Streaming path (>1MiB): plain, range, unsat range, gzip (twice to hit gzip cache).
	rec = serve(http.MethodGet, "range.txt", nil)
	if rec.Code != 200 || rec.Body.Len() != 2<<20 {
		t.Fatalf("large response code=%d len=%d", rec.Code, rec.Body.Len())
	}
	rec = serve(http.MethodHead, "range.txt", nil)
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("large HEAD code=%d len=%d", rec.Code, rec.Body.Len())
	}
	rec = serve(http.MethodGet, "range.txt", map[string]string{"Range": "bytes=0-3"})
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "aaaa" {
		t.Fatalf("range response code=%d body=%q", rec.Code, rec.Body.String())
	}
	rec = serve(http.MethodHead, "range.txt", map[string]string{"Range": "bytes=10-20"})
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 0 {
		t.Fatalf("range HEAD code=%d len=%d", rec.Code, rec.Body.Len())
	}
	rec = serve(http.MethodGet, "range.txt", map[string]string{"Range": "bytes=99999999-"})
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("unsat range code=%d", rec.Code)
	}
	// Conditional GET for a large compressible asset should return 304 before
	// reading/compressing it.
	gzipETagRec := serve(http.MethodHead, "gzip.txt", nil)
	gzipETag := gzipETagRec.Header().Get("ETag")
	if gzipETag == "" {
		t.Fatal("large gzip asset missing ETag")
	}
	rec = serve(http.MethodGet, "gzip.txt", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": gzipETag})
	if rec.Code != http.StatusNotModified || rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("large conditional gzip code=%d encoding=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	for i := 0; i < 2; i++ {
		rec = serve(http.MethodGet, "gzip.txt", map[string]string{"Accept-Encoding": "gzip"})
		if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("gzip response #%d code=%d encoding=%q", i, rec.Code, rec.Header().Get("Content-Encoding"))
		}
		zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(zr)
		zr.Close()
		if err != nil || len(decoded) != len("compress-me ")*100_000 {
			t.Fatalf("gzip decode err=%v len=%d", err, len(decoded))
		}
	}

	if rec := serve(http.MethodGet, "missing.txt", nil); rec.Code != 404 {
		t.Fatalf("missing file code=%d", rec.Code)
	}

	// Error mapping for storage failures and read errors.
	fail := func(mode string, method, rel string) int {
		req := httptest.NewRequest(method, "/"+rel, nil)
		rec := httptest.NewRecorder()
		app.serveStaticGameFile(rec, req, fakeGameFS{identity: "fake", mode: mode}, rel, rel, "fake", "", "")
		return rec.Code
	}
	if code := fail("stat-unavailable", http.MethodGet, "a.txt"); code != 503 {
		t.Fatalf("stat unavailable code=%d", code)
	}
	if code := fail("stat-notfound", http.MethodGet, "a.txt"); code != 404 {
		t.Fatalf("stat notfound code=%d", code)
	}
	if code := fail("stat-error", http.MethodGet, "a.txt"); code != 500 {
		t.Fatalf("stat error code=%d", code)
	}
	if code := fail("read-unavailable", http.MethodGet, "a.txt"); code != 503 {
		t.Fatalf("read unavailable code=%d", code)
	}
	if code := fail("read-unavailable", http.MethodGet, "a.html"); code != 503 {
		t.Fatalf("html read unavailable code=%d", code)
	}
	if code := fail("open-error", http.MethodGet, "a.txt"); code != 503 {
		t.Fatalf("open error code=%d", code)
	}
}

func TestServeInjectedIndexAndGameAssets(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	app := env.app
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	app.serveInjectedIndex(rec, req, env.game, User{ID: 1, Username: "admin"}, "/play/key")
	if rec.Code != 200 {
		t.Fatalf("index code=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "/_rmo/boot.js") || !strings.Contains(body, "/play/key/_rmo/runtime.js") || !strings.Contains(body, "viewport-fit=cover") {
		t.Fatalf("index injection missing: %s", body)
	}

	// Missing index.html.
	if err := os.Remove(filepath.Join(env.gameDir, "www", "index.html")); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	app.serveInjectedIndex(rec, httptest.NewRequest(http.MethodGet, "/", nil), env.game, User{ID: 1}, "")
	if rec.Code != 404 {
		t.Fatalf("missing index code=%d", rec.Code)
	}

	// Unconfigured S3 game reports 503 for index and assets.
	s3Game, err := env.store.CreateGame(Game{
		Key: "s3missing", Name: "S3 Missing", Engine: "mv",
		RootPath: "s3://bucket/prefix", WebRoot: "s3://bucket/prefix", Enabled: true,
		StorageKind: "s3", S3Bucket: "bucket", S3Prefix: "prefix",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	app.serveInjectedIndex(rec, httptest.NewRequest(http.MethodGet, "/", nil), s3Game, User{ID: 1}, "")
	if rec.Code != 503 {
		t.Fatalf("s3 index code=%d", rec.Code)
	}
	rec = httptest.NewRecorder()
	app.serveGameAsset(rec, httptest.NewRequest(http.MethodGet, "/js/rpg_core.js", nil), s3Game, User{ID: 1}, "", false)
	if rec.Code != 503 {
		t.Fatalf("s3 asset code=%d", rec.Code)
	}

	// Hidden / reserved asset paths are blocked.
	for _, p := range []string{"/save/a.rpgsave", "/_rmo/api/prefs", "/.git/config"} {
		rec = httptest.NewRecorder()
		app.serveGameAsset(rec, httptest.NewRequest(http.MethodGet, p, nil), env.game, User{ID: 1}, "", false)
		if rec.Code != 404 {
			t.Fatalf("blocked path %s code=%d", p, rec.Code)
		}
	}
	// Missing ordinary asset returns 404.
	rec = httptest.NewRecorder()
	app.serveGameAsset(rec, httptest.NewRequest(http.MethodGet, "/js/nope.js", nil), env.game, User{ID: 1}, "", false)
	if rec.Code != 404 {
		t.Fatalf("missing asset code=%d", rec.Code)
	}
}

func TestGameIconAndLaunchBranches(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, _ := env.store.GetUser(1)
	writeTestFile(t, env.gameDir, "www/icon.png", []byte("\x89PNG\r\n\x1a\nicon-bytes"))
	if err := env.store.UpdateGameMeta(env.game.ID, env.game.Name, env.game.Title, env.game.Version, "www/icon.png", env.game.Description, env.game.Tags, true); err != nil {
		t.Fatal(err)
	}
	env.game, _ = env.store.GetGame(env.game.ID)
	iconPath := "/api/v1/games/" + jsonNumber(env.game.ID) + "/icon"
	res := env.request(http.MethodGet, "localhost", iconPath, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("icon status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if data := readBody(t, res); !strings.Contains(data, "icon-bytes") {
		t.Fatalf("icon body=%q", data)
	}
	if err := env.store.UpdateGameMeta(env.game.ID, env.game.Name, env.game.Title, env.game.Version, "www/missing.png", "", "", true); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, "localhost", iconPath, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("missing icon status=%d", res.StatusCode)
	}
	res.Body.Close()
	s3Game, err := env.store.CreateGame(Game{
		Key: "s3icon", Name: "S3 Icon", Engine: "mv", RootPath: "s3://b/p", WebRoot: "s3://b/p",
		IconPath: "icon.png", Enabled: true, StorageKind: "s3", S3Bucket: "b", S3Prefix: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(s3Game.ID)+"/icon", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 503 {
		t.Fatalf("s3 icon status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Launch validation branches.
	launch := "/launch/" + jsonNumber(env.game.ID)
	for _, tc := range []struct {
		method  string
		target  string
		cookies []*http.Cookie
		headers map[string]string
		want    int
	}{
		{http.MethodGet, launch, []*http.Cookie{env.cookie}, nil, 405},
		{http.MethodPost, launch, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://evil.example"}, 403},
		{http.MethodPost, launch, nil, map[string]string{"Origin": "http://localhost"}, 303},
		{http.MethodPost, "/launch/abc", []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"}, 400},
		{http.MethodPost, "/launch/99999", []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"}, 404},
		{http.MethodPost, "/launch/" + jsonNumber(s3Game.ID), []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"}, 503},
	} {
		res = env.request(tc.method, "localhost", tc.target, nil, tc.cookies, tc.headers)
		if res.StatusCode != tc.want {
			t.Fatalf("launch %s %s status=%d want %d body=%s", tc.method, tc.target, res.StatusCode, tc.want, readBody(t, res))
		}
		res.Body.Close()
	}
	// Disabled game rejects launch.
	if err := env.store.UpdateGameFields(env.game.ID, env.game.Name, env.game.Description, env.game.Tags, false); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", launch, nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("disabled launch status=%d", res.StatusCode)
	}
	res.Body.Close()
	if err := env.store.UpdateGameFields(env.game.ID, env.game.Name, env.game.Description, env.game.Tags, true); err != nil {
		t.Fatal(err)
	}

	if status, err := env.app.gameStorageStatus(s3Game); status || !errors.Is(err, errObjectStorageNotConfigured) {
		t.Fatalf("s3 status=%v err=%v", status, err)
	}
	_ = admin
}

func TestServeSPAAndStorageCheckEndpoints(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	for _, target := range []string{"/", "/library", "/games/1"} {
		res := env.request(http.MethodGet, "localhost", target, nil, nil, nil)
		if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("SPA %s status=%d ct=%s", target, res.StatusCode, res.Header.Get("Content-Type"))
		}
		res.Body.Close()
	}
	for _, target := range []string{"/assets/missing-xyz.js", "/runtime/missing-xyz.js", "/launch"} {
		res := env.request(http.MethodGet, "localhost", target, nil, nil, nil)
		if res.StatusCode != 404 {
			t.Fatalf("SPA %s status=%d", target, res.StatusCode)
		}
		res.Body.Close()
	}
	res := env.request(http.MethodPost, "localhost", "/library", nil, nil, nil)
	if res.StatusCode != 405 {
		t.Fatalf("SPA POST status=%d", res.StatusCode)
	}
	res.Body.Close()
	rec := httptest.NewRecorder()
	env.app.serveSPA(rec, httptest.NewRequest(http.MethodGet, "/a%5Cb", nil))
	if rec.Code != 404 {
		t.Fatalf("unsafe SPA path code=%d", rec.Code)
	}

	checkPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/check-storage"
	check := func(target string) StorageCheck {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", target, nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("check storage %s status=%d body=%s", target, res.StatusCode, readBody(t, res))
		}
		var out StorageCheck
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return out
	}
	if out := check(checkPath); !out.OK || !out.IndexExists || !out.CoreExists || out.Error != "" {
		t.Fatalf("check storage OK = %+v", out)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/99999/check-storage", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("check storage missing game status=%d", res.StatusCode)
	}
	res.Body.Close()

	root := t.TempDir()
	writeTestFile(t, root, "www/index.html", []byte("ok"))
	missingCore, err := env.store.CreateGame(Game{
		Key: "nocore", Name: "No Core", Engine: "mv", RootPath: root, WebRoot: filepath.Join(root, "www"), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out := check("/api/v1/admin/games/" + jsonNumber(missingCore.ID) + "/check-storage"); out.OK || out.CoreExists || !strings.Contains(out.Error, "核心脚本") {
		t.Fatalf("missing core check = %+v", out)
	}
	writeTestFile(t, root, "www/js/rpg_core.js", []byte("core"))
	writeTestFile(t, root, "www/index.html", nil)
	_ = os.Remove(filepath.Join(root, "www", "index.html"))
	if out := check("/api/v1/admin/games/" + jsonNumber(missingCore.ID) + "/check-storage"); out.OK || out.IndexExists || !strings.Contains(out.Error, "找不到") {
		t.Fatalf("missing index check = %+v", out)
	}
	s3Game, err := env.store.CreateGame(Game{
		Key: "s3check", Name: "S3 Check", Engine: "mv", RootPath: "s3://b/p", WebRoot: "s3://b/p",
		Enabled: true, StorageKind: "s3", S3Bucket: "b", S3Prefix: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out := check("/api/v1/admin/games/" + jsonNumber(s3Game.ID) + "/check-storage"); out.Error != "对象存储未配置" {
		t.Fatalf("s3 check = %+v", out)
	}
}

func TestBackupCrossHelpersAndPostgresDDL(t *testing.T) {
	if got := quoteSQLIdent(`a"b`); got != `"a""b"` {
		t.Fatalf("quoteSQLIdent = %q", got)
	}
	ddl := postgresDDL("CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT, data BLOB, n INTEGER)")
	if !strings.Contains(ddl, "BIGSERIAL PRIMARY KEY") || !strings.Contains(ddl, "BYTEA") || !strings.Contains(ddl, "n BIGINT") {
		t.Fatalf("postgresDDL = %q", ddl)
	}
	if got := tableColumnsSQLiteForTest(t); len(got) < 5 {
		t.Fatalf("table columns = %v", got)
	}

	src, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if _, err := src.CreateUser("copyuser", "hash", "user"); err != nil {
		t.Fatal(err)
	}
	if err := copyTableRows(src.db, false, dst.db, false, "users"); err != nil {
		t.Fatalf("copyTableRows users: %v", err)
	}
	if n, err := dst.CountUsers(); err != nil || n != 1 {
		t.Fatalf("copied users = %d err=%v", n, err)
	}
	if err := copyTableRows(src.db, false, dst.db, false, "missing_table"); err != nil {
		t.Fatalf("copyTableRows missing table should be a no-op: %v", err)
	}
	if cols, err := tableColumns(src.db, false, "missing_table"); err != nil || len(cols) != 0 {
		t.Fatalf("tableColumns missing = %v err=%v", cols, err)
	}
	closedDB, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = closedDB.Close()
	if _, err := tableColumns(closedDB.db, false, "users"); err == nil {
		t.Fatal("tableColumns closed db should fail")
	}
	if err := copyTableRows(closedDB.db, false, dst.db, false, "users"); err == nil {
		t.Fatal("copyTableRows closed source should fail")
	}
	// Unrelated current tables can be copied even when they contain no rows.
	if err := copyTableRows(src.db, false, dst.db, false, "games"); err != nil {
		t.Fatalf("copyTableRows games: %v", err)
	}
}

func tableColumnsSQLiteForTest(t *testing.T) []string {
	t.Helper()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cols, err := tableColumns(st.db, false, "users")
	if err != nil {
		t.Fatal(err)
	}
	return cols
}

func TestStatsStorageTOTPAndGroupsErrorBranches(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, _ := env.store.GetUser(1)

	// Direct stats handler method/auth/error branches.
	for _, h := range []struct {
		name string
		fn   func(http.ResponseWriter, *http.Request)
	}{{"user", env.app.handlePlaytimeStats}, {"admin", env.app.handleAdminPlaytimeStats}} {
		rec := httptest.NewRecorder()
		h.fn(rec, httptest.NewRequest(http.MethodPost, "/", nil))
		if rec.Code != 405 {
			t.Fatalf("%s stats POST code=%d", h.name, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	env.app.handlePlaytimeStats(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 401 {
		t.Fatalf("stats unauth code=%d", rec.Code)
	}
	// Failed report query (closed DB) maps to 500.
	closed, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	badApp := &App{store: closed}
	rec = httptest.NewRecorder()
	badApp.handlePlaytimeStats(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 401 {
		t.Fatalf("stats closed db unauth code=%d", rec.Code)
	}
	rec = httptest.NewRecorder()
	badApp.handleAdminPlaytimeStats(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 500 {
		t.Fatalf("admin stats closed db code=%d", rec.Code)
	}
	rec = httptest.NewRecorder()
	badApp.handleMeStorage(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 401 {
		t.Fatalf("storage unauth code=%d", rec.Code)
	}
	// Authenticated storage call with closed DB cannot resolve session, still 401.

	// TOTP handler validation branches.
	for _, tc := range []struct {
		method string
		target string
		cookie bool
		origin string
		want   int
	}{
		{http.MethodGet, "/api/v1/me/totp/setup", true, "", 405},
		{http.MethodPost, "/api/v1/me/totp/setup", true, "http://evil.example", 403},
		{http.MethodPost, "/api/v1/me/totp/setup", false, "", 401},
		{http.MethodPost, "/api/v1/me/totp/unknown", true, "", 404},
		{http.MethodPost, "/api/v1/me/totp/enable", true, "", 400},
		{http.MethodPost, "/api/v1/me/totp/disable", true, "", 400},
	} {
		var cookies []*http.Cookie
		if tc.cookie {
			cookies = []*http.Cookie{env.cookie}
		}
		headers := map[string]string{}
		if tc.origin != "" {
			headers["Origin"] = tc.origin
		}
		body := []byte(nil)
		if strings.HasSuffix(tc.target, "enable") || strings.HasSuffix(tc.target, "disable") {
			body = []byte("{bad")
		}
		res := env.request(tc.method, "localhost", tc.target, body, cookies, headers)
		if res.StatusCode != tc.want {
			t.Fatalf("totp %s %s status=%d want %d body=%s", tc.method, tc.target, res.StatusCode, tc.want, readBody(t, res))
		}
		res.Body.Close()
	}
	// enable: empty code, missing secret, wrong code.
	for _, body := range []map[string]any{{}, {"code": ""}, {"code": "123456"}} {
		res := env.request(http.MethodPost, "localhost", "/api/v1/me/totp/enable", jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 400 {
			t.Fatalf("totp enable %v status=%d body=%s", body, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	// Disable: empty/wrong password and not enabled.
	for _, body := range []map[string]any{{}, {"password": "wrong"}, {"password": "password123"}} {
		res := env.request(http.MethodPost, "localhost", "/api/v1/me/totp/disable", jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 400 {
			t.Fatalf("totp disable %v status=%d body=%s", body, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	// Setup works, then enabled account gets conflict on setup/enable.
	res := env.request(http.MethodPost, "localhost", "/api/v1/me/totp/setup", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("totp setup status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if err := env.store.EnableUserTOTP(admin.ID, "", 0); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/api/v1/me/totp/setup", "/api/v1/me/totp/enable"} {
		res = env.request(http.MethodPost, "localhost", target, jsonBody(t, map[string]string{"code": "123456"}), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 409 {
			t.Fatalf("totp %s enabled status=%d body=%s", target, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	// Authenticated storage GET covers success path.
	res = env.request(http.MethodGet, "localhost", "/api/v1/me/storage", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("me storage status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/me/storage", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 405 {
		t.Fatalf("me storage POST status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Admin groups validation branches.
	groupsPath := "/api/v1/admin/groups"
	reqGroup := func(method, suffix string, body any) *http.Response {
		var raw []byte
		if body != nil {
			raw = jsonBody(t, body)
		}
		return env.request(method, "localhost", groupsPath+suffix, raw, []*http.Cookie{env.cookie}, extraJSONHeaders)
	}
	for _, tc := range []struct {
		method, suffix string
		body           any
		rawBad         bool
		want           int
	}{
		{http.MethodPost, "", map[string]any{"name": ""}, false, 400},
		{http.MethodPost, "", map[string]any{"name": "g", "note": strings.Repeat("n", 501)}, false, 400},
		{http.MethodPost, "", map[string]any{"name": "g", "user_ids": []int64{99999}}, false, 400},
		{http.MethodPut, "", nil, false, 405},
		{http.MethodGet, "/bad", nil, false, 400},
		{http.MethodGet, "/99999", nil, false, 404},
		{http.MethodGet, "/99999/members", nil, false, 405},
		{http.MethodPut, "/99999/members", map[string]any{"user_ids": []int64{99999}}, false, 400},
		{http.MethodPut, "/99999/members", map[string]any{"user_ids": []int64{}}, false, 404},
		{http.MethodDelete, "/99999", nil, false, 404},
		{http.MethodPatch, "/99999", map[string]any{"name": "x"}, false, 404},
		{http.MethodPatch, "", nil, true, 405},
		{http.MethodPost, "", nil, true, 400},
	} {
		var res *http.Response
		if tc.rawBad {
			res = env.request(tc.method, "localhost", groupsPath+tc.suffix, []byte("{bad"), []*http.Cookie{env.cookie}, extraJSONHeaders)
		} else {
			res = reqGroup(tc.method, tc.suffix, tc.body)
		}
		if res.StatusCode != tc.want {
			t.Fatalf("groups %s %s status=%d want %d body=%s", tc.method, tc.suffix, res.StatusCode, tc.want, readBody(t, res))
		}
		res.Body.Close()
	}
	res = reqGroup(http.MethodPost, "", map[string]any{"name": "team-x", "note": "n", "user_ids": []int64{admin.ID}})
	if res.StatusCode != 201 {
		t.Fatalf("create group status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		Group UserGroup `json:"group"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	gpath := "/" + jsonNumber(created.Group.ID)
	res = env.request(http.MethodPatch, "localhost", groupsPath+gpath, []byte("{bad"), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("patch invalid json status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPut, "localhost", groupsPath+gpath+"/members", []byte("{bad"), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("members invalid json status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = reqGroup(http.MethodPatch, gpath, map[string]any{"name": " "})
	if res.StatusCode != 400 {
		t.Fatalf("patch empty group name status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = reqGroup(http.MethodPatch, gpath, map[string]any{"note": strings.Repeat("n", 501)})
	if res.StatusCode != 400 {
		t.Fatalf("patch long note status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = reqGroup(http.MethodGet, gpath+"/extra", nil)
	if res.StatusCode != 404 {
		t.Fatalf("group extra path status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = reqGroup(http.MethodGet, gpath, nil)
	if res.StatusCode != 200 {
		t.Fatalf("get group status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = reqGroup(http.MethodPost, gpath, nil)
	if res.StatusCode != 405 {
		t.Fatalf("group POST id status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = reqGroup(http.MethodDelete, gpath, nil)
	if res.StatusCode != 200 {
		t.Fatalf("delete group status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

type headCountingFS struct {
	gameFS
	reads atomic.Int32
	opens atomic.Int32
}

func (h *headCountingFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	h.reads.Add(1)
	return h.gameFS.ReadFile(ctx, rel, limit)
}
func (h *headCountingFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	h.opens.Add(1)
	return h.gameFS.Open(ctx, rel, offset, length)
}

func TestServeStaticGameFileHeadDoesNotReadBody(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "small.txt", []byte("hello-world"))
	writeTestFile(t, root, "gzip.txt", bytes.Repeat([]byte("compress-me "), 100_000))
	writeTestFile(t, root, "page.html", []byte(`<html><body><img src="/img/a.png"></body></html>`))
	writeTestFile(t, root, "style.css", []byte(`body{background:url('/img/a.png')}`))
	fs := &headCountingFS{gameFS: newLocalGameFS(root, "")}
	app := &App{}
	for _, rel := range []string{"small.txt", "gzip.txt", "page.html", "style.css"} {
		req := httptest.NewRequest(http.MethodHead, "/"+rel, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		app.serveStaticGameFile(rec, req, fs, rel, rel, "test", "/play/g", "")
		if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
			t.Fatalf("HEAD %s code=%d len=%d", rel, rec.Code, rec.Body.Len())
		}
		if got := rec.Header().Get("Content-Length"); got == "" {
			t.Fatalf("HEAD %s missing Content-Length", rel)
		}
	}
	if fs.opens.Load() != 0 {
		t.Fatalf("HEAD triggered body open: opens=%d", fs.opens.Load())
	}
	// Transformed HTML/CSS HEAD must match the GET representation length.
	for _, rel := range []string{"page.html", "style.css"} {
		headReq := httptest.NewRequest(http.MethodHead, "/"+rel, nil)
		headRec := httptest.NewRecorder()
		app.serveStaticGameFile(headRec, headReq, fs, rel, rel, "test", "/play/g", "")
		getReq := httptest.NewRequest(http.MethodGet, "/"+rel, nil)
		getRec := httptest.NewRecorder()
		app.serveStaticGameFile(getRec, getReq, fs, rel, rel, "test", "/play/g", "")
		if headRec.Header().Get("Content-Length") != getRec.Header().Get("Content-Length") {
			t.Fatalf("%s HEAD Content-Length=%q GET=%q", rel, headRec.Header().Get("Content-Length"), getRec.Header().Get("Content-Length"))
		}
	}
}

func TestServeStaticGameFilePackServingReader(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "package.json", []byte(`{"name":"static-pack","version":"1.0.0"}`))
	writeTestFile(t, dir, "www/index.html", []byte(`<html><head></head><body>pack</body></html>`))
	writeTestFile(t, dir, "www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	writeTestFile(t, dir, "www/data/small.json", bytes.Repeat([]byte(`{"id":1,"text":"pack serving test"}`+"\n"), 50))
	out := filepath.Join(t.TempDir(), "static.rmopk")
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	}); err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	gfs := newPackGameFS(newLocalPackSource(out), newPackRuntimeCache(Config{}), "", 1<<20)
	app := &App{}
	for _, tc := range []struct {
		method string
		rel    string
		want   string
	}{
		{http.MethodGet, "www/data/small.json", "pack serving test"},
		{http.MethodHead, "www/data/small.json", ""},
		{http.MethodGet, "www/index.html", "_rmo/runtime.js"},
	} {
		req := httptest.NewRequest(tc.method, "/"+tc.rel, nil)
		rec := httptest.NewRecorder()
		app.serveStaticGameFile(rec, req, gfs, tc.rel, filepath.Base(tc.rel), "pack", "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s code=%d", tc.method, tc.rel, rec.Code)
		}
		body := rec.Body.String()
		if tc.method == http.MethodHead && len(body) != 0 {
			t.Fatalf("HEAD %s returned body", tc.rel)
		}
		if tc.want != "" && !strings.Contains(body, tc.want) {
			t.Fatalf("%s %s body missing %q: %q", tc.method, tc.rel, tc.want, body)
		}
	}
}

type countingServingFS struct {
	*localGameFS
	opens int
	reads int
}

func (c *countingServingFS) OpenServing(ctx context.Context, rel string) (io.ReadSeekCloser, gameFileInfo, error) {
	c.opens++
	return c.localGameFS.OpenServing(ctx, rel)
}

func (c *countingServingFS) ReadFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error) {
	c.reads++
	return c.localGameFS.ReadFileForServing(ctx, rel, limit)
}

func TestServeStaticGameFileUsesDirectFileForNonCompressibleAssets(t *testing.T) {
	root := t.TempDir()
	payload := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, bytes.Repeat([]byte{0xab}, 4096)...)
	writeTestFile(t, root, "img/picture.png", payload)
	fs := &countingServingFS{localGameFS: newLocalGameFS(root, "")}
	app := &App{}
	serve := func(method string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/img/picture.png", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.serveStaticGameFile(rec, req, fs, "img/picture.png", "img/picture.png", "test", "/play/g", "")
		return rec
	}

	rec := serve(http.MethodGet, nil)
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), payload) {
		t.Fatalf("direct file response code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "image/png") {
		t.Fatalf("Content-Type = %q, want image/png", got)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("direct file response missing ETag")
	}
	if fs.opens != 1 || fs.reads != 0 {
		t.Fatalf("expected direct OpenServing only, opens=%d reads=%d", fs.opens, fs.reads)
	}

	rec = serve(http.MethodGet, map[string]string{"If-None-Match": etag})
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("conditional direct response code=%d len=%d", rec.Code, rec.Body.Len())
	}
	rec = serve(http.MethodGet, map[string]string{"Range": "bytes=8-15"})
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), payload[8:16]) {
		t.Fatalf("range direct response code=%d body=%x", rec.Code, rec.Body.Bytes())
	}
	rec = serve(http.MethodHead, nil)
	if rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != strconv.Itoa(len(payload)) {
		t.Fatalf("HEAD direct response code=%d len=%d cl=%q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Length"))
	}
}

func TestGameAssetVersionRewritesAndImmutableCache(t *testing.T) {
	if got := rewriteGameResource("/img/a.png", "/play/g", "42"); got != "/play/g/img/a.png?rmo_v=42" {
		t.Fatalf("root rewrite = %q", got)
	}
	if got := rewriteGameResource("img/a.png?x=1#frag", "", "42"); got != "img/a.png?x=1&rmo_v=42#frag" {
		t.Fatalf("relative rewrite = %q", got)
	}
	if got := rewriteGameResource("img/a.png?rmo_v=9&x=1", "", "42"); got != "img/a.png?x=1&rmo_v=42" {
		t.Fatalf("version replacement = %q", got)
	}
	if got := rewriteGameResource("/api/v1/status", "/play/g", "42"); got != "/api/v1/status" {
		t.Fatalf("reserved rewrite = %q", got)
	}
	if got := rewriteGameResource("data:image/png;base64,AA", "", "42"); got != "data:image/png;base64,AA" {
		t.Fatalf("data URL rewrite = %q", got)
	}
	html := rewriteGameHTML(`<script src="js/a.js"></script><link rel="stylesheet" href="css/a.css"><img srcset="img/a.png 1x, /img/b.png 2x"><style>.x{background:url(img/bg.png)}</style>`, "", "42")
	for _, want := range []string{
		`src="js/a.js?rmo_v=42"`,
		`href="css/a.css?rmo_v=42"`,
		`img/a.png?rmo_v=42 1x`,
		`/img/b.png?rmo_v=42 2x`,
		`url(img/bg.png?rmo_v=42)`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("HTML rewrite missing %q in %s", want, html)
		}
	}
	css := rewriteGameCSS(`.a{background:url(../img/a.png)}@import "theme.css";`, "/play/g", "42")
	if !strings.Contains(css, `url(../img/a.png?rmo_v=42)`) || !strings.Contains(css, `@import "theme.css?rmo_v=42"`) {
		t.Fatalf("CSS rewrite = %s", css)
	}

	root := t.TempDir()
	writeTestFile(t, root, "img/a.png", []byte("\x89PNG\r\n\x1a\npayload"))
	writeTestFile(t, root, "css/a.css", []byte(`.x{background:url(../img/a.png)}`))
	fs := newLocalGameFS(root, "")
	app := &App{}
	serve := func(rel, rawQuery string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/"+rel+rawQuery, nil)
		rec := httptest.NewRecorder()
		app.serveStaticGameFile(rec, req, fs, rel, rel, "test", "", "42")
		return rec
	}
	rec := serve("img/a.png", "?rmo_v=42")
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
		t.Fatalf("versioned Cache-Control = %q", got)
	}
	rec = serve("img/a.png", "")
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=300" {
		t.Fatalf("unversioned Cache-Control = %q", got)
	}
	rec = serve("css/a.css", "?rmo_v=42")
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
		t.Fatalf("versioned CSS Cache-Control = %q", got)
	}
	if !strings.Contains(rec.Body.String(), `../img/a.png?rmo_v=42`) {
		t.Fatalf("CSS response not rewritten: %s", rec.Body.String())
	}
	// HTML stays revalidated even when requested with a version query.
	writeTestFile(t, root, "child.html", []byte(`<html lang="zh"><head><script src="js/a.js"></script></head></html>`))
	htmlFS := &countingServingFS{localGameFS: fs}
	req := httptest.NewRequest(http.MethodGet, "/child.html?rmo_v=42", nil)
	rec = httptest.NewRecorder()
	app.serveStaticGameFile(rec, req, htmlFS, "child.html", "child.html", "test", "", "42")
	if got := rec.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Fatalf("HTML Cache-Control = %q", got)
	}
	if !strings.Contains(rec.Body.String(), `src="js/a.js?rmo_v=42"`) {
		t.Fatalf("HTML response not rewritten: %s", rec.Body.String())
	}
}
