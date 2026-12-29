package httpcache

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGzipCacheBoundsAndEviction(t *testing.T) {
	c := newGzipCache(8, 6)
	if _, ok := c.get("a"); ok {
		t.Fatal("empty cache hit")
	}
	c.put("oversize", bytes.Repeat([]byte("x"), 7))
	if _, ok := c.get("oversize"); ok {
		t.Fatal("entry larger than maxEntry was cached")
	}
	c.put("a", []byte("123"))
	c.put("b", []byte("abc"))
	if got, ok := c.get("a"); !ok || string(got) != "123" {
		t.Fatalf("get a = %q, %v", got, ok)
	}
	// Touching "a" makes "b" the least recently used entry, which should be
	// evicted when "c" pushes total cached bytes over the limit.
	c.put("c", []byte("ABC"))
	if _, ok := c.get("b"); ok {
		t.Fatal("least recently used entry was not evicted")
	}
	if got, ok := c.get("a"); !ok || string(got) != "123" {
		t.Fatalf("recently used entry evicted: %q, %v", got, ok)
	}
	if got, ok := c.get("c"); !ok || string(got) != "ABC" {
		t.Fatalf("new entry missing: %q, %v", got, ok)
	}
}

func TestServeBytesCachedGzipDoesNotCollideOnSameETag(t *testing.T) {
	// Two different game files can share the same mtime+size ETag. The gzip
	// cache must still keep their compressed bodies separate.
	a := bytes.Repeat([]byte("game-a-file-content;"), 32)
	b := bytes.Repeat([]byte("game-b-file-content;"), 32)
	if len(a) != len(b) {
		t.Fatalf("test bodies must have equal length: %d vs %d", len(a), len(b))
	}
	etag := `W/"same-mtime-size"`
	for i, want := range [][]byte{a, b} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/asset", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		ServeBytesCached(rec, req, "asset.js", want, "application/javascript", "private, max-age=300", etag)
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("request %d: Content-Encoding = %q, want gzip", i, got)
		}
		zr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatalf("request %d: open gzip: %v", i, err)
		}
		got, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("request %d: read gzip: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("request %d: decoded body mismatch (got %d bytes, want %d)", i, len(got), len(want))
		}
	}
}

func TestGzipCacheCompressesAndReuses(t *testing.T) {
	orig := bytes.Repeat([]byte("compressible game asset block;"), 64)
	gz1 := GzipBytesCached("http-cache-test-key", orig)
	gz2 := GzipBytesCached("http-cache-test-key", orig)
	if &gz1[0] != &gz2[0] {
		t.Fatal("second call did not reuse cached gzip bytes")
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz2))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(string(out), string(orig)) {
		t.Fatalf("decompressed bytes mismatch: got %d bytes, want %d", len(out), len(orig))
	}
}
