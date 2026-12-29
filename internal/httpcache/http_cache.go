package httpcache

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"rpgmaker-online/internal/singleflight"
)

// EtagMatches reports whether an If-None-Match header matches etag using weak
// comparison and wildcard support.
func EtagMatches(header, etag string) bool {
	if header == "" {
		return false
	}
	norm := func(v string) string {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(v, "W/")
		return v
	}
	want := norm(etag)
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || norm(part) == want {
			return true
		}
	}
	return false
}

// CachedGzip returns a cached compressed response body for key.
func CachedGzip(key string) ([]byte, bool) {
	return responseGzipCache.get(key)
}

func FileETag(mod time.Time, size int64) string {
	return FileETagWithChange(mod, size, time.Time{})
}

// FileETagWithChange includes the platform change time when available so a
// file whose content was replaced while preserving size and mtime still gets a
// new ETag and does not reuse stale cached data.
func FileETagWithChange(mod time.Time, size int64, change time.Time) string {
	if change.IsZero() {
		return fmt.Sprintf(`W/"%x-%x"`, mod.UnixNano(), size)
	}
	return fmt.Sprintf(`W/"%x-%x-%x"`, mod.UnixNano(), size, change.UnixNano())
}

// smallGzipThreshold avoids compressing tiny payloads where gzip overhead wins.
const SmallGzipThreshold = 256

const smallGzipThreshold = SmallGzipThreshold

var gzipPool = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// apiGzipPool uses BestSpeed because API responses are dynamic (no long-lived
// compression cache), so low latency matters more than a few extra bytes.
var apiGzipPool = sync.Pool{New: func() any {
	gw, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	if err != nil {
		return gzip.NewWriter(io.Discard)
	}
	return gw
}}

func GzipBytesAPI(data []byte) []byte {
	var buf bytes.Buffer
	gz := apiGzipPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, _ = gz.Write(data)
	_ = gz.Close()
	gz.Reset(io.Discard)
	apiGzipPool.Put(gz)
	return buf.Bytes()
}

// gzipCache is a bounded LRU cache for compressed response bodies. Game assets
// are immutable in practice, so caching the gzip stream avoids re-reading and
// recompressing large JS/JSON files on every client request.
type gzipCache struct {
	mu       sync.Mutex
	maxBytes int64
	maxEntry int
	bytes    int64
	ll       *list.List
	entries  map[string]*list.Element
}

type gzipCacheEntry struct {
	key  string
	data []byte
}

func newGzipCache(maxBytes int64, maxEntry int) *gzipCache {
	return &gzipCache{maxBytes: maxBytes, maxEntry: maxEntry, ll: list.New(), entries: map[string]*list.Element{}}
}

func (c *gzipCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.ll.MoveToFront(elem)
	return elem.Value.(*gzipCacheEntry).data, true
}

func (c *gzipCache) put(key string, data []byte) []byte {
	if len(data) == 0 || (c.maxEntry > 0 && len(data) > c.maxEntry) {
		return data
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*gzipCacheEntry)
		c.bytes -= int64(len(entry.data))
		entry.data = data
		c.bytes += int64(len(data))
		c.ll.MoveToFront(elem)
	} else {
		elem := c.ll.PushFront(&gzipCacheEntry{key: key, data: data})
		c.entries[key] = elem
		c.bytes += int64(len(data))
	}
	for c.bytes > c.maxBytes {
		back := c.ll.Back()
		if back == nil {
			break
		}
		entry := back.Value.(*gzipCacheEntry)
		c.ll.Remove(back)
		delete(c.entries, entry.key)
		c.bytes -= int64(len(entry.data))
	}
	return data
}

const (
	gzipCacheMaxBytes = 64 << 20
	gzipCacheMaxEntry = 8 << 20
)

var responseGzipCache = newGzipCache(gzipCacheMaxBytes, gzipCacheMaxEntry)

// responseGzipFlight coalesces concurrent gzip cache misses for the same
// content so a burst of requests does not compress the same asset repeatedly.
var responseGzipFlight singleflight.Group[[]byte]

// gzipContentCacheKey derives a cache key from the actual bytes rather than
// from an ETag. File ETags are often only mtime+size, which can collide across
// different games/files; keying by content keeps compressed responses correct.
func gzipContentCacheKey(prefix, ct string, data []byte) string {
	sum := sha256.Sum256(data)
	return prefix + "|" + ct + "|" + strconv.Itoa(len(data)) + "|" + hex.EncodeToString(sum[:])
}

// AcceptsGzip reports whether the client explicitly accepts gzip (honoring q=0
// and wildcard encodings).
func AcceptsGzip(r *http.Request) bool {
	header := r.Header.Get("Accept-Encoding")
	if header == "" {
		return false
	}
	wildcard := false
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		enc := part
		q := 1.0
		if i := strings.IndexByte(part, ';'); i >= 0 {
			enc = strings.TrimSpace(part[:i])
			for _, p := range strings.Split(part[i+1:], ";") {
				p = strings.TrimSpace(p)
				if strings.HasPrefix(p, "q=") {
					if v, err := strconv.ParseFloat(strings.TrimPrefix(p, "q="), 64); err == nil {
						q = v
					}
				}
			}
		}
		if strings.EqualFold(enc, "gzip") || strings.EqualFold(enc, "x-gzip") {
			return q > 0
		}
		if enc == "*" {
			wildcard = q > 0
		}
	}
	return wildcard
}

func IsCompressibleContentType(ct string) bool {
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	ct = strings.ToLower(strings.TrimSpace(ct))
	if strings.HasPrefix(ct, "text/") {
		return true
	}
	switch ct {
	case "application/javascript", "application/x-javascript", "application/json",
		"application/xml", "application/manifest+json", "application/wasm",
		"image/svg+xml":
		return true
	}
	return false
}

func DataETag(data []byte) string {
	h := fnv.New64a()
	_, _ = h.Write(data)
	return `W/"` + strconv.FormatUint(h.Sum64(), 16) + `"`
}

// GzipBytes returns gzipped data using a pooled writer.
func GzipBytes(data []byte) []byte {
	var buf bytes.Buffer
	gz := gzipPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, _ = gz.Write(data)
	_ = gz.Close()
	gz.Reset(io.Discard)
	gzipPool.Put(gz)
	return buf.Bytes()
}

// GzipBytesCached returns a cached gzip stream for key, compressing and caching
// data on a miss. Keys must uniquely identify the uncompressed content.
func GzipBytesCached(key string, data []byte) []byte {
	if gz, ok := responseGzipCache.get(key); ok {
		return gz
	}
	gz, _ := responseGzipFlight.Do(key, func() ([]byte, error) {
		if cached, ok := responseGzipCache.get(key); ok {
			return cached, nil
		}
		return responseGzipCache.put(key, GzipBytes(data)), nil
	})
	return gz
}

// ServeBytesCached serves an in-memory response with ETag revalidation and
// gzip negotiation. cacheControl must be a complete Cache-Control value.
func ServeBytesCached(w http.ResponseWriter, r *http.Request, name string, data []byte, ct, cacheControl, etag string) {
	ServeBytesCachedWithKey(w, r, name, data, ct, cacheControl, etag, "")
}

// ServeBytesCachedWithKey is ServeBytesCached with an explicit gzip cache key.
// Callers that can derive a stable key from storage identity/path/ETag should
// pass it to avoid hashing the whole body on every request. An empty gzipKey
// falls back to a content hash.
func ServeBytesCachedWithKey(w http.ResponseWriter, r *http.Request, name string, data []byte, ct, cacheControl, etag, gzipKey string) {
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", cacheControl)
	if etag == "" {
		etag = DataETag(data)
	}
	h.Set("ETag", etag)
	compressible := IsCompressibleContentType(ct)
	if compressible {
		h.Add("Vary", "Accept-Encoding")
	}
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && EtagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := data
	if compressible && len(data) >= smallGzipThreshold && AcceptsGzip(r) && r.Header.Get("Range") == "" {
		cacheKey := gzipKey
		if cacheKey == "" {
			cacheKey = gzipContentCacheKey("bytes", ct, data)
		}
		body = GzipBytesCached(cacheKey, data)
		h.Set("Content-Encoding", "gzip")
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}
