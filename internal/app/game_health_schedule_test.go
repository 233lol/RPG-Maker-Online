package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduledHealthChecksAndWebhook(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	var got []healthWebhookPayload
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected webhook request: %s %s", r.Method, r.Header.Get("Content-Type"))
		}
		raw, _ := io.ReadAll(r.Body)
		var p healthWebhookPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Errorf("webhook payload decode: %v", err)
		}
		got = append(got, p)
		w.WriteHeader(204)
	}))
	defer server.Close()
	env.app.cfg.HealthCheckHours = 1
	env.app.cfg.HealthWebhookURL = server.URL

	base := time.Unix(1_700_000_000, 0)
	checked, failed, err := env.app.RunScheduledHealthChecks(base)
	if err != nil || checked != 1 || failed != 0 {
		t.Fatalf("first run checked=%d failed=%d err=%v", checked, failed, err)
	}
	if len(got) != 0 {
		t.Fatalf("unexpected webhook for healthy games: %+v", got)
	}
	// Within the interval nothing runs.
	checked, failed, err = env.app.RunScheduledHealthChecks(base.Add(30 * time.Minute))
	if err != nil || checked != 0 || failed != 0 {
		t.Fatalf("throttled run checked=%d failed=%d err=%v", checked, failed, err)
	}
	// Break the source and advance past the interval: alert fires.
	if err := os.Remove(filepath.Join(env.gameDir, "www", "index.html")); err != nil {
		t.Fatal(err)
	}
	checked, failed, err = env.app.RunScheduledHealthChecks(base.Add(61 * time.Minute))
	if err != nil || checked != 1 || failed != 1 {
		t.Fatalf("alert run checked=%d failed=%d err=%v", checked, failed, err)
	}
	if len(got) != 1 || got[0].Event != "game_health_alert" || got[0].Failed != 1 || len(got[0].Games) != 1 {
		t.Fatalf("webhook payload = %+v", got)
	}
	if got[0].Games[0].ID != env.game.ID || got[0].Games[0].Message == "" {
		t.Fatalf("webhook game = %+v", got[0].Games[0])
	}
	// Disabled interval is a no-op.
	env.app.cfg.HealthCheckHours = 0
	checked, failed, err = env.app.RunScheduledHealthChecks(base.Add(10 * time.Hour))
	if err != nil || checked != 0 || failed != 0 {
		t.Fatalf("disabled run checked=%d failed=%d err=%v", checked, failed, err)
	}
	// A broken webhook surfaces as an error once the next interval elapses.
	env.app.cfg.HealthCheckHours = 1
	env.app.cfg.HealthWebhookURL = "http://127.0.0.1:1/unreachable"
	if _, _, err := env.app.RunScheduledHealthChecks(base.Add(3 * time.Hour)); err == nil {
		t.Fatalf("expected webhook error")
	}
}
