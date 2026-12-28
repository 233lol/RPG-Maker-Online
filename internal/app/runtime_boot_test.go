package app

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBootPayloadOmitsLargeSaveData(t *testing.T) {
	env := newTestEnv(t)
	game := Game{ID: 1, Key: "g", Name: "G", Engine: "mv"}
	big := SnapshotFile{Name: "big.rpgsave", Version: 3, Data: make([]byte, bootLazyBytesThreshold+1)}
	payload, err := env.app.buildBootPayload(game, User{ID: 1, Username: "u"}, "", "", "rev", nil, []SnapshotFile{big}, nil, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	text := string(payload)
	if !strings.Contains(text, `"name":"big.rpgsave"`) || !strings.Contains(text, `"version":3`) {
		t.Fatalf("lazy boot payload missing file metadata: %s", text[:min(len(text), 200)])
	}
	if strings.Contains(text, `"data":`) {
		t.Fatal("large boot payload should omit inline save data")
	}
	small, err := env.app.buildBootPayload(game, User{ID: 1, Username: "u"}, "", "", "rev", nil, []SnapshotFile{{Name: "s.rpgsave", Version: 1, Data: []byte("hi")}}, nil, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(small), `"data":"aGk="`) {
		t.Fatalf("small boot payload should keep inline save data: %s", string(small))
	}
}

func TestBootCacheGenerationAdvancesOnInvalidation(t *testing.T) {
	env := newTestEnv(t)
	start := env.app.bootGeneration.Load()
	env.app.invalidateBootCache(0, 0)
	afterInvalidate := env.app.bootGeneration.Load()
	if afterInvalidate <= start {
		t.Fatalf("generation did not advance on invalidate: %d -> %d", start, afterInvalidate)
	}
	env.app.clearGameCaches()
	if env.app.bootGeneration.Load() <= afterInvalidate {
		t.Fatal("generation did not advance on clearGameCaches")
	}
}

func TestBootCacheScopedInvalidation(t *testing.T) {
	env := newTestEnv(t)
	gen := env.app.bootGeneration.Load()
	other := env.app.bootCacheSig(2, 2)
	pair := env.app.bootCacheSig(1, 1)
	env.app.invalidateBootCache(1, 1)
	if env.app.bootCacheSig(1, 1) == pair {
		t.Fatal("exact scope signature did not change")
	}
	if env.app.bootCacheSig(2, 2) != other {
		t.Fatal("unrelated user/game signature changed")
	}
	if env.app.bootGeneration.Load() != gen {
		t.Fatal("scoped invalidation must not advance the global generation")
	}
	userScope := env.app.bootCacheSig(3, 7)
	env.app.invalidateBootCache(3, 0)
	if env.app.bootCacheSig(3, 7) == userScope {
		t.Fatal("user wildcard invalidation did not affect game entry")
	}
	gameScope := env.app.bootCacheSig(8, 7)
	env.app.invalidateBootCache(0, 7)
	if env.app.bootCacheSig(8, 7) == gameScope {
		t.Fatal("game wildcard invalidation did not affect user entry")
	}
}

func TestBootJSEtagRevalidationAndInvalidation(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	cookies := []*http.Cookie{rt}

	// Boot script requires a valid runtime session.
	res := env.request(http.MethodGet, host, "/_rmo/boot.js", nil, nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("boot.js without cookie = %d, want 401", res.StatusCode)
	}
	res.Body.Close()

	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, nil)
	if res.StatusCode != 200 {
		t.Fatalf("boot.js status = %d", res.StatusCode)
	}
	etag1 := res.Header.Get("ETag")
	if etag1 == "" {
		t.Fatal("boot.js missing ETag")
	}
	if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("boot.js Cache-Control = %q, want no-cache", cc)
	}
	body1 := readBody(t, res)
	if !strings.HasPrefix(body1, "window.__RMO_BOOT__=") {
		t.Fatalf("unexpected boot payload prefix: %q", body1[:min(len(body1), 40)])
	}

	// Revalidation with the current ETag returns 304 without a body.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, map[string]string{"If-None-Match": etag1})
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional boot.js = %d, want 304", res.StatusCode)
	}
	if body := readBody(t, res); body != "" {
		t.Fatalf("304 response body = %q", body)
	}

	// A save mutation invalidates the cached payload and ETag.
	res = env.request(http.MethodPut, host, "/_rmo/api/files/file1.rpgsave", []byte("boot-data"), cookies,
		map[string]string{"X-RMO-Base-Version": "0", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("put status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, map[string]string{"If-None-Match": etag1})
	if res.StatusCode != 200 {
		t.Fatalf("boot.js after save status = %d, want 200", res.StatusCode)
	}
	etag2 := res.Header.Get("ETag")
	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("ETag did not change after save: %q -> %q", etag1, etag2)
	}
	body2 := readBody(t, res)
	if !strings.Contains(body2, `"name":"file1.rpgsave"`) || !strings.Contains(body2, "Ym9vdC1kYXRh") {
		t.Fatalf("boot.js missing updated save: %s", body2)
	}

	// Storage changes also update the boot fingerprint.
	res = env.request(http.MethodPost, host, "/_rmo/api/storage", jsonBody(t, map[string]any{
		"changes": []map[string]any{{"key": "ls:boottest", "value": "v", "base_version": 0}},
	}), cookies, map[string]string{"Content-Type": "application/json", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("storage update status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, map[string]string{"If-None-Match": etag2})
	if res.StatusCode != 200 {
		t.Fatalf("boot.js after storage status = %d, want 200", res.StatusCode)
	}
	if etag3 := res.Header.Get("ETag"); etag3 == "" || etag3 == etag2 {
		t.Fatalf("ETag did not change after storage update: %q -> %q", etag2, etag3)
	}
	readBody(t, res)

	// Gzip negotiation applies to the boot script too.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, map[string]string{"Accept-Encoding": "gzip"})
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip boot.js status=%d encoding=%q", res.StatusCode, res.Header.Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(zr)
	zr.Close()
	res.Body.Close()
	if err != nil || !strings.Contains(string(decoded), "window.__RMO_BOOT__=") {
		t.Fatalf("gzipped boot.js invalid: %v", err)
	}
}

func TestBootCacheInvalidatedByRuntimePrefs(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	user, err := env.store.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	cookies := []*http.Cookie{rt}

	getBoot := func(ifNoneMatch string) (*http.Response, string) {
		t.Helper()
		headers := map[string]string{}
		if ifNoneMatch != "" {
			headers["If-None-Match"] = ifNoneMatch
		}
		res := env.request(http.MethodGet, host, "/_rmo/boot.js", nil, cookies, headers)
		return res, res.Header.Get("ETag")
	}

	res, etag1 := getBoot("")
	if res.StatusCode != 200 || etag1 == "" {
		t.Fatalf("initial boot status=%d etag=%q", res.StatusCode, etag1)
	}
	res.Body.Close()

	if _, err := env.store.PutRuntimePrefs(user.ID, env.game.ID, []byte(`{"scale":2}`)); err != nil {
		t.Fatal(err)
	}
	res, etag2 := getBoot(etag1)
	if res.StatusCode != 200 || etag2 == "" || etag2 == etag1 {
		t.Fatalf("boot after prefs status=%d etag=%q (was %q)", res.StatusCode, etag2, etag1)
	}
	res.Body.Close()

	if _, err := env.store.PutGlobalRuntimePrefs(user.ID, []byte(`{"layout":"left"}`)); err != nil {
		t.Fatal(err)
	}
	res, etag3 := getBoot(etag2)
	if res.StatusCode != 200 || etag3 == "" || etag3 == etag2 {
		t.Fatalf("boot after global prefs status=%d etag=%q (was %q)", res.StatusCode, etag3, etag2)
	}
	body := readBody(t, res)
	if !strings.Contains(body, `"globalPrefsVersion":1`) || !strings.Contains(body, `"layout":"left"`) {
		t.Fatalf("boot payload missing updated global prefs: %s", body)
	}

	res, _ = getBoot(etag3)
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional boot after prefs = %d, want 304", res.StatusCode)
	}
	res.Body.Close()
}
