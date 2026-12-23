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
	cases := []struct {
		path  string
		read  time.Duration
		write time.Duration
	}{
		{"/api/v1/games", apiReadTimeout, apiWriteTimeout},
		{"/_rmo/api/save", apiReadTimeout, apiWriteTimeout},
		{"/api/v1/admin/restore", apiLongOperationTime, apiWriteTimeout},
		{"/api/v1/admin/backup", apiReadTimeout, apiLongOperationTime},
		{"/api/v1/admin/games/upload", apiUploadTimeout, apiLongOperationTime},
	}
	for _, tc := range cases {
		dw := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
		w := &localizedResponseWriter{ResponseWriter: dw, locale: "zh"}
		r := httptest.NewRequest(http.MethodPost, "http://localhost"+tc.path, nil)
		before := time.Now()
		applyAPIResponseTimeouts(w, r)
		if dw.readDeadline.Before(before.Add(tc.read)) || dw.readDeadline.After(time.Now().Add(tc.read)) {
			t.Fatalf("%s read deadline not set to %v", tc.path, tc.read)
		}
		if dw.writeDeadline.Before(before.Add(tc.write)) || dw.writeDeadline.After(time.Now().Add(tc.write)) {
			t.Fatalf("%s write deadline not set to %v", tc.path, tc.write)
		}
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
