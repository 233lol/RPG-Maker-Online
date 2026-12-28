package app

import (
	"net/http"
	"testing"
	"time"
)

func TestGameHealthCheckJob(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/health/check/jobs", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 202 {
		t.Fatalf("start job status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var wrap struct {
		Job GameHealthJob `json:"job"`
	}
	mustJSON(t, res, &wrap)
	if wrap.Job.ID == "" || (wrap.Job.Status != "running" && wrap.Job.Status != "done") {
		t.Fatalf("job = %+v", wrap.Job)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/health/check/jobs/"+wrap.Job.ID, nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("poll status=%d", res.StatusCode)
		}
		mustJSON(t, res, &wrap)
		if wrap.Job.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("health job did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if wrap.Job.Status != "done" || wrap.Job.Checked != 1 || wrap.Job.Failed != 0 || wrap.Job.Health[env.game.ID].Status != "ok" {
		t.Fatalf("finished job = %+v", wrap.Job)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/health/check/jobs/missing", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("missing job status=%d", res.StatusCode)
	}
	res.Body.Close()
}

func TestCancelAllGameHealthJobsCancelsContexts(t *testing.T) {
	env := newTestEnv(t)
	canceled := make(chan struct{}, 1)
	job := &gameHealthJob{cancel: func() { canceled <- struct{}{} }}
	env.app.healthJobsMu.Lock()
	env.app.healthJobs = map[string]*gameHealthJob{"a": job}
	env.app.healthJobsMu.Unlock()
	env.app.cancelAllGameHealthJobs()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("health job context was not canceled")
	}
}
