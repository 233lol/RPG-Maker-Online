package main

import (
	"bytes"
	"compress/gzip"
	"io"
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

func TestGzipCacheCompressesAndReuses(t *testing.T) {
	orig := bytes.Repeat([]byte("compressible game asset block;"), 64)
	gz1 := gzipBytesCached("http-cache-test-key", orig)
	gz2 := gzipBytesCached("http-cache-test-key", orig)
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
