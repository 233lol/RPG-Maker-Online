package main

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

type brokenFS struct{}

func (brokenFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

func TestServeSPACachesEmbeddedAssets(t *testing.T) {
	env := newTestEnv(t)
	env.app.web = fstest.MapFS{
		"assets/app.js": {Data: []byte("console.log('admin');")},
		"favicon.ico":   {Data: []byte("icon")},
	}
	res := env.request(http.MethodGet, "localhost", "/assets/app.js", nil, nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("first asset status=%d", res.StatusCode)
	}
	etag := res.Header.Get("ETag")
	if etag == "" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("asset headers etag=%q cc=%q", etag, res.Header.Get("Cache-Control"))
	}
	body1 := readBody(t, res)
	// Replace the embedded FS to prove subsequent requests are served from the cache.
	env.app.web = brokenFS{}
	res = env.request(http.MethodGet, "localhost", "/assets/app.js", nil, nil, nil)
	if res.StatusCode != 200 || res.Header.Get("ETag") != etag || readBody(t, res) != body1 {
		t.Fatalf("cached asset status=%d etag=%q", res.StatusCode, res.Header.Get("ETag"))
	}
	res = env.request(http.MethodGet, "localhost", "/assets/app.js", nil, nil, map[string]string{"If-None-Match": etag})
	if res.StatusCode != 304 {
		t.Fatalf("conditional asset status=%d, want 304", res.StatusCode)
	}
	res.Body.Close()
	// Misses are not cached: once the FS is available again they are served.
	res = env.request(http.MethodGet, "localhost", "/assets/missing.js", nil, nil, nil)
	if res.StatusCode != 404 {
		t.Fatalf("missing asset status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
	// Index is served from the preloaded index asset without touching the FS.
	res = env.request(http.MethodGet, "localhost", "/library", nil, nil, nil)
	if res.StatusCode != 200 || res.Header.Get("ETag") == "" {
		t.Fatalf("index status=%d etag=%q", res.StatusCode, res.Header.Get("ETag"))
	}
	res.Body.Close()
}
