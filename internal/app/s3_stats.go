package app

import (
	"io"
	"net/http"
	"sort"
	"sync/atomic"
)

type s3ServiceMetrics struct {
	requests atomic.Int64
	errors   atomic.Int64
	bytesIn  atomic.Int64
	bytesOut atomic.Int64
}

// BackendCacheStats groups cache statistics for one managed storage backend.
// Exactly one of S3 or Remote is populated for S3 and remote-node backends.
type BackendCacheStats struct {
	BackendID int64             `json:"backend_id"`
	Name      string            `json:"name"`
	Kind      string            `json:"kind"`
	Enabled   bool              `json:"enabled"`
	S3        *S3Stats          `json:"s3,omitempty"`
	Remote    *RemoteCacheStats `json:"remote,omitempty"`
}

// S3Stats is the admin-visible snapshot of S3 traffic and cache efficiency.
type S3Stats struct {
	Configured           bool                `json:"configured"`
	Requests             int64               `json:"requests"`
	Errors               int64               `json:"errors"`
	BytesIn              int64               `json:"bytes_in"`
	BytesOut             int64               `json:"bytes_out"`
	FileCache            CacheStats          `json:"file_cache"`
	DirCache             CacheStats          `json:"dir_cache"`
	MetaCache            CacheStats          `json:"meta_cache"`
	MissingCache         CacheStats          `json:"missing_cache"`
	CacheLimitBytes      int64               `json:"cache_limit_bytes"`
	CacheEntryLimitBytes int64               `json:"cache_entry_limit_bytes"`
	Backends             []BackendCacheStats `json:"backends,omitempty"`
}

type s3MetricsTransport struct {
	base    http.RoundTripper
	metrics *s3ServiceMetrics
}

type s3CountingReadCloser struct {
	r       io.ReadCloser
	counter *atomic.Int64
}

func (c *s3CountingReadCloser) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 && c.counter != nil {
		c.counter.Add(int64(n))
	}
	return n, err
}

func (c *s3CountingReadCloser) Close() error { return c.r.Close() }

func (t *s3MetricsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	m := t.metrics
	if m != nil {
		m.requests.Add(1)
		if req.ContentLength > 0 {
			m.bytesOut.Add(req.ContentLength)
		}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		if m != nil {
			m.errors.Add(1)
		}
		return nil, err
	}
	if m != nil && resp.StatusCode >= 400 {
		m.errors.Add(1)
	}
	if m != nil && resp.Body != nil {
		resp.Body = &s3CountingReadCloser{r: resp.Body, counter: &m.bytesIn}
	}
	return resp, nil
}

func (s *s3Service) stats() S3Stats {
	st := S3Stats{
		Configured:           true,
		CacheLimitBytes:      s.cfg.S3CacheBytes(),
		CacheEntryLimitBytes: s.cfg.S3CacheEntryLimit(),
	}
	if s.metrics != nil {
		st.Requests = s.metrics.requests.Load()
		st.Errors = s.metrics.errors.Load()
		st.BytesIn = s.metrics.bytesIn.Load()
		st.BytesOut = s.metrics.bytesOut.Load()
	}
	if s.files != nil {
		st.FileCache = s.files.Stats()
	}
	if s.dirs != nil {
		st.DirCache = s.dirs.Stats()
	}
	if s.meta != nil {
		st.MetaCache = s.meta.Stats()
	}
	if s.missing != nil {
		st.MissingCache = s.missing.Stats()
	}
	return st
}

func (a *App) s3Stats() S3Stats {
	var st S3Stats
	if a.s3 != nil {
		st = a.s3.stats()
	}
	type backendSnap struct {
		id      int64
		name    string
		kind    string
		enabled bool
		s3      *s3Service
		remote  *remoteTarget
	}
	a.backendsMu.RLock()
	snaps := make([]backendSnap, 0, len(a.backends))
	for _, rt := range a.backends {
		if rt == nil || (rt.s3 == nil && rt.remote == nil) {
			continue
		}
		snaps = append(snaps, backendSnap{
			id: rt.rec.ID, name: rt.rec.Name, kind: normalizeStorageBackendKind(rt.rec.Kind),
			enabled: rt.rec.Enabled, s3: rt.s3, remote: rt.remote,
		})
	}
	a.backendsMu.RUnlock()
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].id < snaps[j].id })
	for _, b := range snaps {
		entry := BackendCacheStats{BackendID: b.id, Name: b.name, Kind: b.kind, Enabled: b.enabled}
		if b.s3 != nil {
			sub := b.s3.stats()
			sub.Backends = nil
			entry.S3 = &sub
		}
		if b.remote != nil {
			sub := b.remote.stats()
			entry.Remote = &sub
		}
		st.Backends = append(st.Backends, entry)
	}
	return st
}
