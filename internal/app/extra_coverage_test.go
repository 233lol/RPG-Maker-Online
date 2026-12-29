package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/httpcache"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestConfigEnvHelpers(t *testing.T) {
	t.Setenv("RMO_TEST_STR", "  value  ")
	t.Setenv("RMO_TEST_BOOL", "true")
	t.Setenv("RMO_TEST_INT", "17")
	t.Setenv("RMO_TEST_ZERO", "0")

	if got := config.Env("RMO_TEST_STR", "fallback"); got != "value" {
		t.Fatalf("config.Env() = %q", got)
	}
	if got := config.Env("RMO_TEST_MISSING", "fallback"); got != "fallback" {
		t.Fatalf("env fallback = %q", got)
	}
	if !config.EnvBool("RMO_TEST_BOOL", false) || !config.EnvBool("RMO_TEST_MISSING", true) {
		t.Fatal("envBool unexpected result")
	}
	t.Setenv("RMO_TEST_BOOL", "not-a-bool")
	if !config.EnvBool("RMO_TEST_BOOL", true) {
		t.Fatal("invalid envBool should use fallback")
	}
	if got := config.EnvInt("RMO_TEST_INT", 3); got != 17 {
		t.Fatalf("config.EnvInt() = %d", got)
	}
	if got := config.EnvInt("RMO_TEST_ZERO", 3); got != 3 {
		t.Fatalf("envInt zero should fall back, got %d", got)
	}
	if got := config.EnvNonNegInt("RMO_TEST_ZERO", 9); got != 0 {
		t.Fatalf("envNonNegInt zero = %d", got)
	}
	t.Setenv("RMO_TEST_NEG", "-5")
	if got := config.EnvNonNegInt("RMO_TEST_NEG", 9); got != 9 {
		t.Fatalf("envNonNegInt negative = %d", got)
	}

	cfg := Config{S3UploadWorkers: 100, BootLazyMiB: 0}
	if got := cfg.EffectiveS3UploadWorkers(); got != s3UploadMaxWorkers {
		t.Fatalf("s3UploadWorkers clamp = %d", got)
	}
	if got := (Config{S3UploadWorkers: -1}).EffectiveS3UploadWorkers(); got != s3UploadDefaultWorkers {
		t.Fatalf("s3UploadWorkers default = %d", got)
	}
	if got := (Config{S3UploadWorkers: 3}).EffectiveS3UploadWorkers(); got != 3 {
		t.Fatalf("s3UploadWorkers explicit = %d", got)
	}
	if got := cfg.BootLazyBytes(); got != bootLazyBytesThreshold {
		t.Fatalf("bootLazyBytes default = %d", got)
	}
}

func TestJSONEncodingHelpers(t *testing.T) {
	inputs := []string{
		"plain",
		`quote " backslash \ slash /`,
		"line\nbreak\r\ttab\x01\x08\x0c",
		"<script>&</script>",
		"中文\u2028\u2029end",
		"\xffinvalid",
	}
	for _, in := range inputs {
		got := appendJSONString(nil, in)
		var decoded string
		if err := json.Unmarshal(got, &decoded); err != nil {
			t.Fatalf("invalid JSON for %q: %v (%s)", in, err, got)
		}
		if in == "\xffinvalid" {
			decoded = strings.ReplaceAll(decoded, "\ufffd", "\xff")
		}
		if decoded != in {
			t.Fatalf("roundtrip %q -> %q (%s)", in, decoded, got)
		}
		if bytes.ContainsAny(got, "<>&") || bytes.Contains(got, []byte("\u2028")) || bytes.Contains(got, []byte("\u2029")) {
			t.Fatalf("unsafe characters left in %s", got)
		}
	}

	raw := []byte("{\"a\":\"<\u2028\u2029>\",\"b\":1}")
	safe := appendSafeJSONRaw(nil, raw)
	if bytes.Contains(safe, []byte("<")) || bytes.Contains(safe, []byte("\u2028")) {
		t.Fatalf("raw JSON not escaped: %s", safe)
	}
	var obj map[string]any
	if err := json.Unmarshal(safe, &obj); err != nil || obj["a"] != "<\u2028\u2029>" {
		t.Fatalf("decoded safe raw = %v err=%v", obj, err)
	}
	if got := appendJSONInt(nil, -1234567890); string(got) != "-1234567890" {
		t.Fatalf("appendJSONInt = %q", got)
	}
}

func TestParseSingleRange(t *testing.T) {
	cases := []struct {
		header      string
		size        int64
		start, end  int64
		ok, unsat   bool
		description string
	}{
		{"", 100, 0, 0, false, false, "empty"},
		{"items=0-1", 100, 0, 0, false, false, "wrong unit"},
		{"bytes=", 100, 0, 0, false, false, "missing range"},
		{"bytes=0-1,2-3", 100, 0, 0, false, false, "multi range"},
		{"bytes=0", 100, 0, 0, false, false, "missing dash"},
		{"bytes=abc-def", 100, 0, 0, false, false, "non-numeric"},
		{"bytes=-10", 100, 90, 99, true, false, "suffix"},
		{"bytes=-1000", 100, 0, 99, true, false, "large suffix clamps"},
		{"bytes=-0", 100, 0, 0, false, true, "zero suffix"},
		{"bytes=-1", 0, 0, 0, false, true, "empty file suffix"},
		{"bytes=10-", 100, 10, 99, true, false, "open ended"},
		{"bytes=100-", 100, 0, 0, false, true, "open ended at EOF"},
		{"bytes=5-10", 100, 5, 10, true, false, "closed"},
		{"bytes=5-1000", 100, 5, 99, true, false, "closed clamps"},
		{"bytes=10-5", 100, 0, 0, false, true, "inverted"},
		{"bytes=100-110", 100, 0, 0, false, true, "starts past EOF"},
		{"bytes=-5", 0, 0, 0, false, true, "zero size"},
		{"bytes=5-abc", 100, 0, 0, false, false, "bad end"},
	}
	for _, tc := range cases {
		s, e, ok, unsat := parseSingleRange(tc.header, tc.size)
		if s != tc.start || e != tc.end || ok != tc.ok || unsat != tc.unsat {
			t.Errorf("%s: parseSingleRange(%q, %d) = (%d,%d,%v,%v), want (%d,%d,%v,%v)",
				tc.description, tc.header, tc.size, s, e, ok, unsat, tc.start, tc.end, tc.ok, tc.unsat)
		}
	}
}

func TestParseIDList(t *testing.T) {
	if ids, ok := parseIDList("  "); !ok || len(ids) != 0 {
		t.Fatalf("empty list = %v %v", ids, ok)
	}
	ids, ok := parseIDList("3, 1,,3,2")
	if !ok || len(ids) != 3 || ids[0] != 3 || ids[1] != 1 || ids[2] != 2 {
		t.Fatalf("parseIDList = %v %v", ids, ok)
	}
	for _, bad := range []string{"0", "-1", "x", "1,abc", "1,2,0"} {
		if _, ok := parseIDList(bad); ok {
			t.Fatalf("parseIDList(%q) should fail", bad)
		}
	}
	var many []string
	for i := 1; i <= 501; i++ {
		many = append(many, jsonNumber(int64(i)))
	}
	if _, ok := parseIDList(strings.Join(many, ",")); ok {
		t.Fatal("parseIDList should reject more than 500 unique ids")
	}
}

type zipEntry struct {
	name string
	data []byte
}

func makeOrderedZip(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		fw, err := zw.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	entries := make([]zipEntry, 0, len(files))
	for name, data := range files {
		entries = append(entries, zipEntry{name: name, data: data})
	}
	return makeOrderedZip(t, entries)
}

func TestReadSaveZip(t *testing.T) {
	data := makeTestZip(t, map[string][]byte{
		"file1.rpgsave":          []byte("one"),
		"./file2.rpgsave":        []byte("two"),
		"dir/":                   nil,
		"__MACOSX/file3.rpgsave": []byte("mac"),
		"../evil.rpgsave":        []byte("evil"),
		"dir/.hidden.rpgsave":    []byte("hidden"),
		"notes.txt":              []byte("not a save"),
	})
	entries, skipped, err := readSaveZip(data, 1024, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %+v, want 3 accepted", entries)
	}
	names := map[string]string{}
	for _, e := range entries {
		names[e.Name] = string(e.Data)
	}
	if names["file1.rpgsave"] != "one" || names["file2.rpgsave"] != "two" || names["notes.txt"] != "not a save" {
		t.Fatalf("accepted names = %v", names)
	}
	if len(skipped) != 3 {
		t.Fatalf("skipped = %v, want 3", skipped)
	}

	dup := makeOrderedZip(t, []zipEntry{
		{name: "same.rpgsave", data: []byte("first")},
		{name: "same.rpgsave", data: []byte("second")},
	})
	entries, skipped, err = readSaveZip(dup, 1024, 4096)
	if err != nil || len(entries) != 1 || string(entries[0].Data) != "first" || len(skipped) != 1 {
		t.Fatalf("duplicate handling: entries=%+v skipped=%v err=%v", entries, skipped, err)
	}

	if _, _, err := readSaveZip([]byte("not a zip"), 1024, 4096); err == nil {
		t.Fatal("invalid zip should fail")
	}
	big := makeTestZip(t, map[string][]byte{"big.rpgsave": []byte("123456")})
	if _, _, err := readSaveZip(big, 5, 4096); err == nil {
		t.Fatal("oversized file should fail")
	}
	total := makeTestZip(t, map[string][]byte{"a.rpgsave": []byte("1234"), "b.rpgsave": []byte("5678")})
	if _, _, err := readSaveZip(total, 10, 6); err == nil {
		t.Fatal("oversized total should fail")
	}
	many := map[string][]byte{}
	for i := 0; i < 201; i++ {
		many["f"+jsonNumber(int64(i))+".rpgsave"] = []byte("x")
	}
	if _, _, err := readSaveZip(makeTestZip(t, many), 10, 10000); err == nil {
		t.Fatal("too many entries should fail")
	}
	failFn := makeTestZip(t, map[string][]byte{"ok.rpgsave": []byte("ok")})
	sentinel := errors.New("stop")
	if _, err := walkSaveZip(bytes.NewReader(failFn), int64(len(failFn)), 10, 100, func(zipSaveEntry) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("walkSaveZip callback error = %v", err)
	}
}

func TestTagHelpers(t *testing.T) {
	got := splitGameTags(" RPG, 动作；RPG\n fantasy ,, 动作\t")
	if len(got) != 3 || got[0] != "RPG" || got[1] != "动作" || got[2] != "fantasy" {
		t.Fatalf("splitGameTags = %v", got)
	}
	if out := mergeGameTags("a, b", "c, b", "a"); out != "b, c" {
		t.Fatalf("mergeGameTags = %q", out)
	}
	if out := mergeGameTags("", "", ""); out != "" {
		t.Fatalf("merge empty = %q", out)
	}
	if out := mergeGameTags("x", "", "x"); out != "" {
		t.Fatalf("merge remove = %q", out)
	}
}

func TestSmallHelpers(t *testing.T) {
	if got := truncateUTF8("abcdef", 3); got != "abc" {
		t.Fatalf("truncateUTF8 ascii = %q", got)
	}
	if got := truncateUTF8("中文测试", 2); got != "中文" {
		t.Fatalf("truncateUTF8 unicode = %q", got)
	}
	if got := truncateUTF8("ok", 10); got != "ok" {
		t.Fatalf("truncateUTF8 short = %q", got)
	}
	if !utf8.ValidString(truncateUTF8("中文测试", 2)) {
		t.Fatal("truncateUTF8 produced invalid UTF-8")
	}

	for _, p := range []string{"", "a/b", "/a/b", "a..b"} {
		if unsafePath(p) {
			t.Errorf("unsafePath(%q) = true", p)
		}
	}
	for _, p := range []string{"a\x00b", `a\b`, "a/../b", "../x", "/a/.."} {
		if !unsafePath(p) {
			t.Errorf("unsafePath(%q) = false", p)
		}
	}

	if storageStatusMessage(nil) != "" ||
		storageStatusMessage(errObjectStorageNotConfigured) == "" ||
		storageStatusMessage(errStorageUnavailable) == "" ||
		storageStatusMessage(errors.New("other")) == "" {
		t.Fatal("storageStatusMessage missing mapping")
	}
	if !s3PrefixesOverlap("", "x") || !s3PrefixesOverlap("a", "a/b") || s3PrefixesOverlap("a", "ab") {
		t.Fatal("s3PrefixesOverlap unexpected result")
	}
	if portOf("127.0.0.1:9090") != "9090" || portOf("invalid") != "8080" {
		t.Fatal("portOf unexpected result")
	}
	if skipUploadDirName("node_modules") != true || skipUploadDirName(".git") != true || skipUploadDirName("js") != false {
		t.Fatal("skipUploadDirName unexpected result")
	}
	if webPrefixFromWebRoot(".") != "" || webPrefixFromWebRoot("/www/") != "www" {
		t.Fatal("webPrefixFromWebRoot unexpected result")
	}
	if gameCookiePath("") != "/" || gameCookiePath("/play/g") != "/play/g/" {
		t.Fatal("gameCookiePath unexpected result")
	}
}

func TestHTMLInjectionAndRootHelpers(t *testing.T) {
	raw := []byte(`<html><head><title>x</title></head><body></body></html>`)
	out := string(injectHeadScript(raw, "<script>tag</script>"))
	if !strings.Contains(out, `<head><script>tag</script>`) {
		t.Fatalf("injectHeadScript head = %s", out)
	}
	out = string(injectHeadScript([]byte(`<html lang="zh"><body></body></html>`), "<meta>"))
	if !strings.Contains(out, `<html lang="zh"><meta>`) {
		t.Fatalf("injectHeadScript html = %s", out)
	}
	out = string(injectHeadScript([]byte(`<body>plain</body>`), "<meta>"))
	if out != "<meta><body>plain</body>" {
		t.Fatalf("injectHeadScript fragment = %s", out)
	}

	// injectGameHTML replaces or inserts the viewport meta and scripts.
	html := string(injectGameHTML([]byte(`<html><head><meta name="viewport" content="width=100"></head></html>`), "X"))
	if strings.Contains(html, "width=100") || !strings.Contains(html, gameViewportMeta) || !strings.Contains(html, "X") {
		t.Fatalf("injectGameHTML viewport = %s", html)
	}
	html = string(injectGameHTML([]byte(`<head></head>`), "X"))
	if !strings.Contains(html, gameViewportMeta+"X") {
		t.Fatalf("injectGameHTML insert viewport = %s", html)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello needle"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if !rootFileExists(root, "a.txt") || !rootFileExists(root, "/a.txt") {
		t.Fatal("rootFileExists existing file failed")
	}
	if rootFileExists(root, "sub") || rootFileExists(root, "missing.txt") {
		t.Fatal("rootFileExists directory/missing should be false")
	}
	if !rootFileContains(root, "a.txt", "needle") || rootFileContains(root, "a.txt", "absent") || rootFileContains(root, "missing", "x") {
		t.Fatal("rootFileContains unexpected result")
	}
	if !fileExists(filepath.Join(dir, "a.txt")) || fileExists(filepath.Join(dir, "sub")) || fileExists(filepath.Join(dir, "nope")) {
		t.Fatal("fileExists unexpected result")
	}

	ctx := context.Background()
	lfs := newLocalGameFS(dir, "")
	if !gameFileExists(ctx, lfs, "a.txt") || gameFileExists(ctx, lfs, "nope") {
		t.Fatal("gameFileExists unexpected result")
	}
	f, info, err := lfs.Open(ctx, "a.txt", 0, -1)
	if err != nil || info.Size <= 0 {
		t.Fatalf("localGameFS.Open = %v %+v", err, info)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCacheDeleteAndDeleteFunc(t *testing.T) {
	c := newLRUCache[string, int](0, 0, time.Minute)
	c.Put("a", 1, 1)
	c.Put("b", 2, 1)
	c.Put("c", 3, 1)
	c.Delete("a")
	if _, ok := c.Get("a"); ok {
		t.Fatal("deleted key still present")
	}
	c.Delete("missing")
	c.DeleteFunc(func(k string) bool { return k == "b" })
	if _, ok := c.Get("b"); ok {
		t.Fatal("DeleteFunc did not remove b")
	}
	if v, ok := c.Get("c"); !ok || v != 3 {
		t.Fatal("DeleteFunc removed c")
	}
	var nilCache *lruCache[string, int]
	nilCache.Delete("x")
	nilCache.DeleteFunc(func(string) bool { return true })
	if _, ok := nilCache.Get("x"); ok {
		t.Fatal("nil cache hit")
	}
}

func TestConfigManagerAndOriginHelpers(t *testing.T) {
	cfg := Config{GameBaseDomain: "example.com", GameScheme: "http", PublicURL: "https://manager.example.com/", GamePort: "8080"}
	cfg.GameRouting = "host"
	req := httptest.NewRequest(http.MethodGet, "http://game.example.com:8080/", nil)
	app := &App{cfg: cfg}
	if got := app.managerURL(req); got != "https://manager.example.com" {
		t.Fatalf("managerURL public = %q", got)
	}
	if got := app.gameOrigin(req, "game"); got != "http://game.example.com:8080" {
		t.Fatalf("gameOrigin explicit port = %q", got)
	}
	cfg.PublicURL = ""
	cfg.GamePort = ""
	app.cfg = cfg
	if got := app.managerURL(req); got != "http://game.example.com:8080" {
		t.Fatalf("managerURL request = %q", got)
	}
	if got := app.managerURLFromGameHost(req); got != "http://example.com:8080" {
		t.Fatalf("managerURLFromGameHost = %q", got)
	}
	req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9090/", nil)
	app.cfg.PublicURL = "https://pub.example/"
	if got := app.managerURLFromGameHost(req2); got != "https://pub.example" {
		t.Fatalf("managerURLFromGameHost public = %q", got)
	}
	app.cfg.PublicURL = ""
	cfg.GameScheme = "https"
	cfg.GamePort = "443"
	app.cfg = cfg
	if got := app.gameOrigin(req2, "key"); got != "https://key.example.com" {
		t.Fatalf("gameOrigin https 443 = %q", got)
	}
	cfg.GameScheme = "http"
	cfg.GamePort = "80"
	app.cfg = cfg
	if got := app.gameOrigin(req2, "key"); got != "http://key.example.com" {
		t.Fatalf("gameOrigin http 80 = %q", got)
	}
}

func TestRatingsTombstonesGzipAndCovers(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.UpsertGameReview(admin.ID, env.game.ID, 4, "good"); err != nil {
		t.Fatal(err)
	}
	ratings, err := env.store.MapGameRatings()
	if err != nil || ratings[env.game.ID].Count != 1 || ratings[env.game.ID].Average != 4 {
		t.Fatalf("MapGameRatings = %+v err=%v", ratings, err)
	}
	other, err := env.store.CreateUser("reviewer2", "hash", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.UpsertGameReview(other.ID, env.game.ID, 5, "great"); err != nil {
		t.Fatal(err)
	}
	stats, err := env.store.GetGameRatingStats(env.game.ID)
	if err != nil || stats.Count != 2 || stats.Average != 4.5 {
		t.Fatalf("rating stats = %+v err=%v", stats, err)
	}

	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "gone.rpgsave", []byte("x"), sha256bytes([]byte("x")), "game", 3); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.DeleteSaveFile(admin.ID, env.game.ID, "gone.rpgsave", 1); err != nil {
		t.Fatal(err)
	}
	tombstones, err := env.store.SnapshotTombstones(admin.ID, env.game.ID)
	if err != nil || len(tombstones) != 1 || tombstones[0].Name != "gone.rpgsave" {
		t.Fatalf("SnapshotTombstones = %+v err=%v", tombstones, err)
	}

	if err := env.store.SetGameCover(env.game.ID, []byte("png"), "image/png"); err != nil {
		t.Fatal(err)
	}
	covers, err := env.store.GameCoverIDs()
	if err != nil || !covers[env.game.ID] {
		t.Fatalf("GameCoverIDs = %+v err=%v", covers, err)
	}
	if has, ok := env.store.HasGameCover(env.game.ID), true; !has || !ok {
		t.Fatal("HasGameCover = false")
	}
	if err := env.store.DeleteGameCover(env.game.ID); err != nil {
		t.Fatal(err)
	}
	if env.store.HasGameCover(env.game.ID) {
		t.Fatal("cover still present after delete")
	}
	if err := env.store.DeleteGameCover(env.game.ID); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{"gzip", true},
		{"x-gzip, deflate", true},
		{"gzip;q=0", false},
		{"br, *", true},
		{"*;q=0", false},
		{"br", false},
		{"gzip;q=0.5", true},
		{"gzip;q=bogus", true},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept-Encoding", tc.header)
		if got := httpcache.AcceptsGzip(r); got != tc.want {
			t.Errorf("httpcache.AcceptsGzip(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}
