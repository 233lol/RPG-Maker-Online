package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGameScanJobAsyncDiffAndMissing(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	baseDir := filepath.Dir(env.gameDir)

	startJob := func(body any) GameScanJob {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan/jobs", jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 202 {
			t.Fatalf("start job status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Job GameScanJob `json:"job"`
		}
		mustJSON(t, res, &out)
		return out.Job
	}
	waitJob := func(id string) GameScanJob {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			res := env.request(http.MethodGet, "localhost", "/api/v1/admin/scan/jobs/"+id, nil, []*http.Cookie{env.cookie}, nil)
			if res.StatusCode != 200 {
				t.Fatalf("poll job status=%d body=%s", res.StatusCode, readBody(t, res))
			}
			var out struct {
				Job GameScanJob `json:"job"`
			}
			mustJSON(t, res, &out)
			if out.Job.Status != "running" {
				return out.Job
			}
			if time.Now().After(deadline) {
				t.Fatalf("job %s did not finish", id)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// Empty path is rejected synchronously.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan/jobs", jsonBody(t, map[string]any{"source": "local", "path": "  "}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("empty path status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	job := startJob(map[string]any{"source": "local", "path": baseDir})
	if job.Status != "running" && job.Status != "done" {
		t.Fatalf("initial job = %+v", job)
	}
	done := waitJob(job.ID)
	if done.Status != "done" {
		t.Fatalf("job status=%s error=%s", done.Status, done.Error)
	}
	if len(done.Candidates) != 1 || !done.Candidates[0].Already || done.Candidates[0].Changed {
		t.Fatalf("candidates = %+v", done.Candidates)
	}
	if len(done.Missing) != 0 {
		t.Fatalf("missing = %+v", done.Missing)
	}
	if done.Scanned == 0 || done.Found != 1 || done.FinishedAt == 0 {
		t.Fatalf("progress = %+v", done)
	}

	// Finished jobs are persisted in the recent job history across restarts.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/scan/jobs", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list jobs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var history struct {
		Jobs []GameScanJob `json:"jobs"`
	}
	mustJSON(t, res, &history)
	foundHistory := false
	for _, h := range history.Jobs {
		if h.ID == job.ID && h.Status == "done" && len(h.Candidates) == 1 {
			foundHistory = true
		}
	}
	if !foundHistory {
		t.Fatalf("scan job history missing job %s: %+v", job.ID, history.Jobs)
	}

	// Finished jobs cannot be cancelled.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/scan/jobs/"+job.ID, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 409 {
		t.Fatalf("cancel finished status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/scan/jobs/does-not-exist", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("missing job status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Changing the source version marks the candidate as changed.
	pkgPath := filepath.Join(env.gameDir, "package.json")
	if err := os.WriteFile(pkgPath, []byte(`{"name":"fixture","version":"9.9.9","window":{"title":"Fixture"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	done = waitJob(startJob(map[string]any{"source": "local", "path": baseDir}).ID)
	if done.Status != "done" || len(done.Candidates) != 1 || !done.Candidates[0].Changed {
		t.Fatalf("version change result = %+v", done)
	}

	// A registered game whose source directory is gone is reported missing.
	mzDir := filepath.Join(baseDir, "GoneMZGame")
	for rel, content := range map[string]string{
		"www/index.html":       "<!doctype html><html><body></body></html>",
		"www/js/rmmz_core.js":  "window.RPGMAKER_NAME='MZ';",
		"www/data/System.json": `{"gameTitle":"Gone"}`,
	} {
		p := filepath.Join(mzDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := env.app.RegisterGame(mzDir); err != nil {
		t.Fatalf("register gone game: %v", err)
	}
	done = waitJob(startJob(map[string]any{"source": "local", "path": baseDir}).ID)
	if done.Status != "done" || len(done.Candidates) != 2 || len(done.Missing) != 0 {
		t.Fatalf("before removal = %+v", done)
	}
	if err := os.RemoveAll(mzDir); err != nil {
		t.Fatal(err)
	}
	done = waitJob(startJob(map[string]any{"source": "local", "path": baseDir}).ID)
	if done.Status != "done" || len(done.Candidates) != 1 || len(done.Missing) != 1 || done.Missing[0].Name != "Gone" {
		t.Fatalf("after removal = %+v", done)
	}

	// Nonexistent scan root fails asynchronously with a readable error.
	failed := waitJob(startJob(map[string]any{"source": "local", "path": filepath.Join(baseDir, "no-such-dir")}).ID)
	if failed.Status != "failed" || failed.Error == "" {
		t.Fatalf("failed job = %+v", failed)
	}
}
