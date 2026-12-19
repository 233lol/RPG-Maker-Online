package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

func fileETag(mod time.Time, size int64) string {
	return fmt.Sprintf(`W/"%x-%x"`, mod.UnixNano(), size)
}

// smallGzipThreshold avoids compressing tiny payloads where gzip overhead wins.
const smallGzipThreshold = 256

var gzipPool = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// acceptsGzip reports whether the client explicitly accepts gzip (honoring q=0
// and wildcard encodings).
func acceptsGzip(r *http.Request) bool {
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

func isCompressibleContentType(ct string) bool {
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

func dataETag(data []byte) string {
	h := fnv.New64a()
	_, _ = h.Write(data)
	return `W/"` + strconv.FormatUint(h.Sum64(), 16) + `"`
}

// gzipBytes returns gzipped data using a pooled writer.
func gzipBytes(data []byte) []byte {
	var buf bytes.Buffer
	gz := gzipPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, _ = gz.Write(data)
	_ = gz.Close()
	gz.Reset(io.Discard)
	gzipPool.Put(gz)
	return buf.Bytes()
}

// serveBytesCached serves an in-memory response with ETag revalidation and
// gzip negotiation. cacheControl must be a complete Cache-Control value.
func serveBytesCached(w http.ResponseWriter, r *http.Request, name string, data []byte, ct, cacheControl, etag string) {
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", cacheControl)
	if etag == "" {
		etag = dataETag(data)
	}
	h.Set("ETag", etag)
	compressible := isCompressibleContentType(ct)
	if compressible {
		h.Add("Vary", "Accept-Encoding")
	}
	body := data
	if compressible && len(data) >= smallGzipThreshold && acceptsGzip(r) && r.Header.Get("Range") == "" {
		body = gzipBytes(data)
		h.Set("Content-Encoding", "gzip")
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}
