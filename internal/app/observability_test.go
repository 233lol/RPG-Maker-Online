package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestObservabilityEndpointsAndMetrics(t *testing.T) {
	env := newTestEnv(t)

	res := env.request(http.MethodGet, "localhost", "/api/v1/status", nil, nil, nil)
	raw, _ := readAllAndClose(t, res)
	var status map[string]any
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatal(err)
	}
	if v, _ := status["version"].(string); v == "" {
		t.Error("status response missing version")
	}
	for _, key := range []string{"commit", "build_time"} {
		if v, _ := status[key].(string); v == "" {
			t.Errorf("status response missing %s", key)
		}
	}
	if res.Header.Get("X-Request-ID") == "" {
		t.Error("response missing X-Request-ID")
	}

	// Trigger a 404 to ensure error statuses are counted too.
	res = env.request(http.MethodGet, "localhost", "/api/v1/does-not-exist", nil, nil, nil)
	res.Body.Close()

	rr := httptest.NewRecorder()
	env.app.MetricsHandler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("metrics content-type = %q", ct)
	}
	body := rr.Body.String()
	for _, want := range []string{
		`rmo_http_requests_total{method="GET",surface="manager",status="200"} 1`,
		`rmo_http_requests_total{method="GET",surface="manager",status="404"} 1`,
		`rmo_http_request_duration_seconds_count{surface="manager"} 2`,
		`rmo_http_requests_in_flight{surface="manager"} 0`,
		`rmo_build_info{version="`,
		"rmo_uptime_seconds ",
		"rmo_goroutines ",
		"rmo_heap_alloc_bytes ",
		"rmo_database_bytes ",
		"rmo_users_total ",
		"rmo_backup_last_success_timestamp_seconds ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output missing %q\n%s", want, body)
		}
	}

	for _, tc := range []struct {
		path string
		code int
	}{
		{"/healthz", http.StatusOK},
		{"/readyz", http.StatusOK},
	} {
		rec := httptest.NewRecorder()
		env.app.MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.code {
			t.Errorf("%s status = %d, want %d body=%s", tc.path, rec.Code, tc.code, rec.Body.String())
		}
	}

	// A handler without a store (e.g. during early startup) must report unhealthy.
	rec := httptest.NewRecorder()
	(&App{}).MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("readyz without store = %d, want 503", rec.Code)
	}
}

func TestRequestAccessLogJSON(t *testing.T) {
	env := newTestEnv(t)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	res := env.request(http.MethodGet, "localhost", "/api/v1/status?ticket=super-secret-ticket", nil, nil, nil)
	requestID := res.Header.Get("X-Request-ID")
	res.Body.Close()
	if requestID == "" {
		t.Fatal("missing X-Request-ID header")
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	var record map[string]any
	for _, line := range lines {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err == nil && m["msg"] == "http request" {
			record = m
		}
	}
	if record == nil {
		t.Fatalf("no http request log record in %s", logs.String())
	}
	if record["request_id"] != requestID {
		t.Errorf("request_id = %v, want %s", record["request_id"], requestID)
	}
	if record["surface"] != "manager" || record["method"] != "GET" || record["path"] != "/api/v1/status" {
		t.Errorf("unexpected log fields: %v", record)
	}
	if record["status"] != float64(200) {
		t.Errorf("status = %v, want 200", record["status"])
	}
	if _, ok := record["duration_ms"]; !ok {
		t.Error("log missing duration_ms")
	}
	if _, ok := record["client_ip"]; !ok {
		t.Error("log missing client_ip")
	}
	if strings.Contains(logs.String(), "super-secret-ticket") {
		t.Error("access log leaked query string")
	}

	// Static asset requests are only logged at debug level or on errors.
	if isStaticAssetRequest("manager", "/assets/index-abc.js") != true {
		t.Error("manager asset should be treated as static")
	}
	if isStaticAssetRequest("manager", "/library") {
		t.Error("manager SPA route should not be treated as static")
	}
	if isStaticAssetRequest("game", "/img/pictures/Picture1.png") != true {
		t.Error("game asset should be treated as static")
	}
	if isStaticAssetRequest("game", "/") || isStaticAssetRequest("game", "/_rmo/api/saves") {
		t.Error("game page and runtime API must be logged")
	}
}

func TestLogHandlerFormatsAndLevels(t *testing.T) {
	var jsonBuf bytes.Buffer
	jsonLogger := slog.New(newLogHandler(Config{LogFormat: "json", LogLevel: "warn"}, &jsonBuf))
	jsonLogger.Info("hidden info")
	jsonLogger.Warn("visible warning", "count", 2)
	out := jsonBuf.String()
	if strings.Contains(out, "hidden info") {
		t.Errorf("info log was not filtered: %q", out)
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &record); err != nil {
		t.Fatalf("json log invalid %q: %v", out, err)
	}
	if record["msg"] != "visible warning" || record["level"] != "WARN" || record["count"] != float64(2) {
		t.Errorf("unexpected json record: %v", record)
	}

	var textBuf bytes.Buffer
	debugLogger := slog.New(newLogHandler(Config{LogFormat: "text", LogLevel: "debug"}, &textBuf))
	debugLogger.Debug("detail", "key", "value")
	if !strings.Contains(textBuf.String(), "level=DEBUG") || !strings.Contains(textBuf.String(), "msg=detail") {
		t.Errorf("unexpected text log: %q", textBuf.String())
	}
}

func TestObservabilityConfigNormalization(t *testing.T) {
	t.Setenv("RMO_LOG_FORMAT", "JSON")
	t.Setenv("RMO_LOG_LEVEL", "WARNING")
	cf := newConfigFlags("rmo-test")
	var cfg Config
	var roots, trusted string
	registerConfigFlags(cf, &cfg, &roots, &trusted)
	if err := cf.fs.Parse([]string{"-metrics-addr", " 127.0.0.1:6061 "}); err != nil {
		t.Fatal(err)
	}
	got := normalizeConfig(cfg, roots, trusted)
	if got.LogFormat != "json" || got.LogLevel != "warn" || got.MetricsAddr != "127.0.0.1:6061" {
		t.Errorf("normalized observability config = format %q level %q metrics %q", got.LogFormat, got.LogLevel, got.MetricsAddr)
	}

	fallback := normalizeConfig(Config{DataDir: t.TempDir(), LogFormat: "bogus", LogLevel: "verbose"}, "", "")
	if fallback.LogFormat != "text" || fallback.LogLevel != "info" {
		t.Errorf("invalid log config fallback = format %q level %q", fallback.LogFormat, fallback.LogLevel)
	}
}

func readAllAndClose(t *testing.T, res *http.Response) ([]byte, error) {
	t.Helper()
	defer res.Body.Close()
	var buf bytes.Buffer
	_, err := buf.ReadFrom(res.Body)
	return buf.Bytes(), err
}
