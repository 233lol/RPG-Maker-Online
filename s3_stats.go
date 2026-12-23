package main

import (
	"io"
	"net/http"
	"sync/atomic"
)

type s3ServiceMetrics struct {
	requests atomic.Int64
	errors   atomic.Int64
	bytesIn  atomic.Int64
	bytesOut atomic.Int64
}

// S3Stats is the admin-visible snapshot of S3 traffic and cache efficiency.
type S3Stats struct {
	Configured           bool       `json:"configured"`
	Requests             int64      `json:"requests"`
	Errors               int64      `json:"errors"`
	BytesIn              int64      `json:"bytes_in"`
	BytesOut             int64      `json:"bytes_out"`
	FileCache            CacheStats `json:"file_cache"`
	DirCache             CacheStats `json:"dir_cache"`
	MetaCache            CacheStats `json:"meta_cache"`
	MissingCache         CacheStats `json:"missing_cache"`
	CacheLimitBytes      int64      `json:"cache_limit_bytes"`
	CacheEntryLimitBytes int64      `json:"cache_entry_limit_bytes"`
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
		CacheLimitBytes:      s.cfg.s3CacheBytes(),
		CacheEntryLimitBytes: s.cfg.s3CacheEntryLimit(),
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
	if a.s3 == nil {
		return S3Stats{}
	}
	return a.s3.stats()
}
