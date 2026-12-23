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
