package app

import (
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type httpMetricKey struct {
	surface string
	method  string
	status  string
}

type surfaceMetrics struct {
	count         atomic.Uint64
	durationNanos atomic.Uint64
	inFlight      atomic.Int64
	errors        atomic.Uint64
}

// metricsRegistry keeps lightweight in-process Prometheus counters without an
// external dependency. Label cardinality is bounded by surface/method/status.
type metricsRegistry struct {
	start    time.Time
	mu       sync.RWMutex
	requests map[httpMetricKey]*atomic.Uint64
	surfaces map[string]*surfaceMetrics
}

func newMetricsRegistry() *metricsRegistry {
	return &metricsRegistry{
		start:    time.Now(),
		requests: map[httpMetricKey]*atomic.Uint64{},
		surfaces: map[string]*surfaceMetrics{},
	}
}

func (m *metricsRegistry) surface(name string) *surfaceMetrics {
	m.mu.RLock()
	s := m.surfaces[name]
	m.mu.RUnlock()
	if s != nil {
		return s
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s = m.surfaces[name]; s == nil {
		s = &surfaceMetrics{}
		m.surfaces[name] = s
	}
	return s
}

func (m *metricsRegistry) requestStarted(surface string) {
	m.surface(surface).inFlight.Add(1)
}

func normalizeMetricMethod(method string) string {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return strings.ToUpper(strings.TrimSpace(method))
	default:
		return "OTHER"
	}
}

func (m *metricsRegistry) requestFinished(surface, method string, status int, dur time.Duration) {
	s := m.surface(surface)
	s.inFlight.Add(-1)
	s.count.Add(1)
	if dur > 0 {
		s.durationNanos.Add(uint64(dur))
	}
	if status >= 500 {
		s.errors.Add(1)
	}
	key := httpMetricKey{surface: surface, method: normalizeMetricMethod(method), status: strconv.Itoa(status)}
	m.mu.RLock()
	c := m.requests[key]
	m.mu.RUnlock()
	if c == nil {
		m.mu.Lock()
		if c = m.requests[key]; c == nil {
			c = &atomic.Uint64{}
			m.requests[key] = c
		}
		m.mu.Unlock()
	}
	c.Add(1)
}

func prometheusMetricHeader(b *strings.Builder, name, help, typ string) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

func (a *App) writeMetrics(b *strings.Builder) {
	m := a.metrics
	if m == nil {
		m = newMetricsRegistry()
	}

	prometheusMetricHeader(b, "rmo_http_requests_total", "Total HTTP requests handled.", "counter")
	type requestRow struct {
		key   httpMetricKey
		count uint64
	}
	m.mu.RLock()
	rows := make([]requestRow, 0, len(m.requests))
	for key, c := range m.requests {
		rows = append(rows, requestRow{key: key, count: c.Load()})
	}
	surfaces := make(map[string]*surfaceMetrics, len(m.surfaces))
	for name, s := range m.surfaces {
		surfaces[name] = s
	}
	m.mu.RUnlock()
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].key.surface != rows[j].key.surface {
			return rows[i].key.surface < rows[j].key.surface
		}
		if rows[i].key.method != rows[j].key.method {
			return rows[i].key.method < rows[j].key.method
		}
		return rows[i].key.status < rows[j].key.status
	})
	for _, row := range rows {
		fmt.Fprintf(b, "rmo_http_requests_total{method=%q,surface=%q,status=%q} %d\n",
			row.key.method, row.key.surface, row.key.status, row.count)
	}

	prometheusMetricHeader(b, "rmo_http_requests_in_flight", "Current in-flight HTTP requests.", "gauge")
	prometheusMetricHeader(b, "rmo_http_request_duration_seconds_sum", "Total HTTP request duration in seconds.", "counter")
	prometheusMetricHeader(b, "rmo_http_request_duration_seconds_count", "Total HTTP requests observed for duration.", "counter")
	prometheusMetricHeader(b, "rmo_http_server_errors_total", "Total HTTP 5xx responses.", "counter")
	names := make([]string, 0, len(surfaces))
	for name := range surfaces {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		s := surfaces[name]
		fmt.Fprintf(b, "rmo_http_requests_in_flight{surface=%q} %d\n", name, s.inFlight.Load())
		fmt.Fprintf(b, "rmo_http_request_duration_seconds_sum{surface=%q} %.6f\n", name, float64(s.durationNanos.Load())/float64(time.Second))
		fmt.Fprintf(b, "rmo_http_request_duration_seconds_count{surface=%q} %d\n", name, s.count.Load())
		fmt.Fprintf(b, "rmo_http_server_errors_total{surface=%q} %d\n", name, s.errors.Load())
	}

	info := currentBuildInfo()
	prometheusMetricHeader(b, "rmo_build_info", "Build information.", "gauge")
	fmt.Fprintf(b, "rmo_build_info{version=%q,commit=%q,go_version=%q} 1\n", info.Version, info.Commit, info.GoVersion)

	prometheusMetricHeader(b, "rmo_uptime_seconds", "Seconds since the server started.", "gauge")
	fmt.Fprintf(b, "rmo_uptime_seconds %.3f\n", time.Since(m.start).Seconds())

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	prometheusMetricHeader(b, "rmo_goroutines", "Number of goroutines.", "gauge")
	fmt.Fprintf(b, "rmo_goroutines %d\n", runtime.NumGoroutine())
	prometheusMetricHeader(b, "rmo_heap_alloc_bytes", "Bytes of allocated heap objects.", "gauge")
	fmt.Fprintf(b, "rmo_heap_alloc_bytes %d\n", mem.HeapAlloc)

	if a.store != nil {
		if users, err := a.store.CountUsers(); err == nil {
			prometheusMetricHeader(b, "rmo_users_total", "Number of registered users.", "gauge")
			fmt.Fprintf(b, "rmo_users_total %d\n", users)
		}
		dbBytes := a.store.DatabaseBytes()
		prometheusMetricHeader(b, "rmo_database_bytes", "Database size in bytes.", "gauge")
		fmt.Fprintf(b, "rmo_database_bytes %d\n", dbBytes)
	}

	a.backupMu.Lock()
	lastAttempt, lastSuccess := a.backupState.LastAttemptAt, a.backupState.LastSuccessAt
	a.backupMu.Unlock()
	prometheusMetricHeader(b, "rmo_backup_last_attempt_timestamp_seconds", "Unix timestamp of the last backup attempt.", "gauge")
	fmt.Fprintf(b, "rmo_backup_last_attempt_timestamp_seconds %d\n", lastAttempt)
	prometheusMetricHeader(b, "rmo_backup_last_success_timestamp_seconds", "Unix timestamp of the last successful backup.", "gauge")
	fmt.Fprintf(b, "rmo_backup_last_success_timestamp_seconds %d\n", lastSuccess)

	prometheusMetricHeader(b, "rmo_maintenance_last_success_timestamp_seconds", "Unix timestamp of the last completed maintenance pass.", "gauge")
	fmt.Fprintf(b, "rmo_maintenance_last_success_timestamp_seconds %d\n", a.lastMaintenanceSuccess.Load())

	if a.store != nil {
		nodes := a.remoteNodeStatuses(false)
		online := 0
		for _, n := range nodes {
			if n.Online {
				online++
			}
		}
		prometheusMetricHeader(b, "rmo_remote_nodes_total", "Configured remote storage nodes.", "gauge")
		fmt.Fprintf(b, "rmo_remote_nodes_total %d\n", len(nodes))
		prometheusMetricHeader(b, "rmo_remote_nodes_online", "Remote storage nodes currently online.", "gauge")
		fmt.Fprintf(b, "rmo_remote_nodes_online %d\n", online)
		prometheusMetricHeader(b, "rmo_remote_node_online", "Remote storage node reachability (1 online, 0 offline).", "gauge")
		prometheusMetricHeader(b, "rmo_remote_node_latency_seconds", "Last measured remote node Info latency.", "gauge")
		prometheusMetricHeader(b, "rmo_remote_node_cache_bytes", "Remote node pack cache bytes.", "gauge")
		prometheusMetricHeader(b, "rmo_remote_node_cache_max_bytes", "Remote node pack cache capacity bytes.", "gauge")
		prometheusMetricHeader(b, "rmo_remote_node_cache_files", "Remote node pack cache file count.", "gauge")
		for _, n := range nodes {
			up := 0
			if n.Online {
				up = 1
			}
			fmt.Fprintf(b, "rmo_remote_node_online{backend_id=%q,node_id=%q,name=%q} %d\n",
				strconv.FormatInt(n.BackendID, 10), n.NodeID, n.Name, up)
			fmt.Fprintf(b, "rmo_remote_node_latency_seconds{backend_id=%q,node_id=%q,name=%q} %.6f\n",
				strconv.FormatInt(n.BackendID, 10), n.NodeID, n.Name, n.LatencyMs/1000)
			fmt.Fprintf(b, "rmo_remote_node_cache_bytes{backend_id=%q,node_id=%q,name=%q} %d\n",
				strconv.FormatInt(n.BackendID, 10), n.NodeID, n.Name, n.CacheBytes)
			fmt.Fprintf(b, "rmo_remote_node_cache_max_bytes{backend_id=%q,node_id=%q,name=%q} %d\n",
				strconv.FormatInt(n.BackendID, 10), n.NodeID, n.Name, n.CacheMaxBytes)
			fmt.Fprintf(b, "rmo_remote_node_cache_files{backend_id=%q,node_id=%q,name=%q} %d\n",
				strconv.FormatInt(n.BackendID, 10), n.NodeID, n.Name, n.CacheFiles)
		}
	}
}

func (a *App) handleMetrics(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	a.writeMetrics(&b)
	h := w.Header()
	h.Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(b.String()))
}

func (a *App) handleHealthz(w http.ResponseWriter, r *http.Request) {
	info := currentBuildInfo()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": info.Version, "commit": info.Commit})
}

func (a *App) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if a.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "unavailable", "error": "database not initialized"})
		return
	}
	if err := a.store.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "unavailable", "error": "database unavailable"})
		return
	}
	info := currentBuildInfo()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "version": info.Version, "commit": info.Commit})
}

// MetricsHandler serves /metrics, /healthz and /readyz on the optional
// dedicated -metrics-addr listener, separate from the public game routes.
func (a *App) MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", a.handleMetrics)
	mux.HandleFunc("GET /healthz", a.handleHealthz)
	mux.HandleFunc("GET /readyz", a.handleReadyz)
	return mux
}
