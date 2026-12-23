package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type deadlineWriter struct {
	*httptest.ResponseRecorder
	readDeadline  time.Time
	writeDeadline time.Time
}

func (w *deadlineWriter) SetReadDeadline(t time.Time) error {
	w.readDeadline = t
	return nil
}

func (w *deadlineWriter) SetWriteDeadline(t time.Time) error {
	w.writeDeadline = t
	return nil
}

func TestLocalizedResponseWriterUnwrap(t *testing.T) {
	rec := httptest.NewRecorder()
	wrapped := &localizedResponseWriter{ResponseWriter: rec, locale: "en"}
	if wrapped.Unwrap() != rec {
		t.Fatal("Unwrap did not return the underlying ResponseWriter")
	}
	if wrapped.Locale() != "en" {
		t.Fatalf("Locale = %q", wrapped.Locale())
	}
}

func TestApplyAPIResponseTimeouts(t *testing.T) {
	type cfgCase struct {
		name   string
		cfg    Config
		api    time.Duration
		long   time.Duration
		upload time.Duration
	}
	for _, cc := range []cfgCase{
		{name: "defaults", cfg: Config{}, api: 5 * time.Minute, long: 30 * time.Minute, upload: 60 * time.Minute},
		{name: "custom", cfg: Config{APITimeoutMinutes: 2, LongOperationTimeoutMinutes: 7, ArchiveUploadTimeoutMinutes: 11}, api: 2 * time.Minute, long: 7 * time.Minute, upload: 11 * time.Minute},
	} {
		t.Run(cc.name, func(t *testing.T) {
			app := &App{cfg: cc.cfg}
			cases := []struct {
				path  string
				read  time.Duration
				write time.Duration
			}{
				{"/api/v1/games", cc.api, cc.api},
				{"/_rmo/api/save", cc.api, cc.api},
				{"/api/v1/admin/restore", cc.long, cc.api},
				{"/api/v1/admin/backup", cc.api, cc.long},
				{"/api/v1/admin/games/upload", cc.upload, cc.long},
			}
			for _, tc := range cases {
				dw := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
				w := &localizedResponseWriter{ResponseWriter: dw, locale: "zh"}
				r := httptest.NewRequest(http.MethodPost, "http://localhost"+tc.path, nil)
				before := time.Now()
				app.applyAPIResponseTimeouts(w, r)
				if dw.readDeadline.Before(before.Add(tc.read)) || dw.readDeadline.After(time.Now().Add(tc.read)) {
					t.Fatalf("%s read deadline not set to %v", tc.path, tc.read)
				}
				if dw.writeDeadline.Before(before.Add(tc.write)) || dw.writeDeadline.After(time.Now().Add(tc.write)) {
					t.Fatalf("%s write deadline not set to %v", tc.path, tc.write)
				}
			}
		})
	}
}

func TestAPIRequestWithDeadlinesStillWorks(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	res := env.request(http.MethodGet, "localhost", "/api/v1/status", nil, nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("status = %d", res.StatusCode)
	}
	res.Body.Close()
}

func TestApplySmallResponseTimeout(t *testing.T) {
	app := &App{cfg: Config{APITimeoutMinutes: 3}}
	dw := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	w := &localizedResponseWriter{ResponseWriter: dw, locale: "zh"}
	before := time.Now()
	app.applySmallResponseTimeout(w)
	want := 3 * time.Minute
	if dw.readDeadline.Before(before.Add(want)) || dw.readDeadline.After(time.Now().Add(want)) {
		t.Fatalf("read deadline = %v, want ~%v", dw.readDeadline.Sub(before), want)
	}
	if dw.writeDeadline.Before(before.Add(want)) || dw.writeDeadline.After(time.Now().Add(want)) {
		t.Fatalf("write deadline = %v, want ~%v", dw.writeDeadline.Sub(before), want)
	}
	// Zero config falls back to the default API timeout.
	dw2 := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	(&App{cfg: Config{}}).applySmallResponseTimeout(&localizedResponseWriter{ResponseWriter: dw2, locale: "zh"})
	if dw2.writeDeadline.Before(before.Add(5*time.Minute)) || dw2.writeDeadline.After(time.Now().Add(5*time.Minute)) {
		t.Fatalf("default write deadline = %v, want ~5m", dw2.writeDeadline.Sub(before))
	}
}

func TestGameStreamIdleTimeout(t *testing.T) {
	if got := (Config{}).gameStreamIdleTimeout(); got != 0 {
		t.Fatalf("default stream idle timeout = %v, want 0", got)
	}
	if got := (Config{GameStreamIdleTimeoutMinutes: 7}).gameStreamIdleTimeout(); got != 7*time.Minute {
		t.Fatalf("stream idle timeout = %v", got)
	}
	dw := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	w := &idleWriteDeadlineWriter{ResponseWriter: dw, rc: http.NewResponseController(dw), timeout: 2 * time.Minute}
	before := time.Now()
	n, err := w.Write([]byte("abc"))
	if err != nil || n != 3 || dw.Body.String() != "abc" {
		t.Fatalf("write = %d, %v, body=%q", n, err, dw.Body.String())
	}
	if dw.writeDeadline.Before(before.Add(2*time.Minute)) || dw.writeDeadline.After(time.Now().Add(2*time.Minute)) {
		t.Fatalf("write deadline = %v, want ~2m", dw.writeDeadline.Sub(before))
	}
}
