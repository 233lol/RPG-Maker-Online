package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAdminUnifiedTaskCenter(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.packJobHistory = []PackJob{
		{GameID: 1, GameName: "Packed", Status: "done", StartedAt: 100, FinishedAt: 120, ProcessedFiles: 2, TotalFiles: 2},
	}
	packCtx, packCancel := context.WithCancel(context.Background())
	defer packCancel()
	env.app.packMu.Lock()
	env.app.packJobs = map[int64]*packJob{
		2: {p: PackJob{GameID: 2, GameName: "Packing", Status: "running", StartedAt: 300}, cancel: packCancel},
	}
	env.app.packMu.Unlock()
	env.app.archiveUploadMu.Lock()
	env.app.archiveUploadHistory = []ArchiveUploadJob{
		{ID: "u1", Filename: "broken.zip", Status: "failed", StartedAt: 200, Error: "boom"},
	}
	env.app.archiveUploadMu.Unlock()
	env.app.healthJobsMu.Lock()
	env.app.healthJobs = map[string]*gameHealthJob{
		"h1": {p: GameHealthJob{ID: "h1", Status: "done", Checked: 3, Failed: 1, StartedAt: 250, FinishedAt: 260}},
	}
	env.app.healthJobsMu.Unlock()
	env.app.scanJobsMu.Lock()
	env.app.scanJobs = map[string]*gameScanJob{
		"s1": {p: GameScanJob{ID: "s1", Status: "running", Source: "local", Path: "/games", Scanned: 5, Found: 2, StartedAt: 400}},
	}
	env.app.scanJobsMu.Unlock()
	// Avoid background/cleanup side effects on the synthetic maps.
	t.Cleanup(func() {
		env.app.packMu.Lock()
		env.app.packJobs = map[int64]*packJob{}
		env.app.packJobHistory = nil
		env.app.packMu.Unlock()
	})

	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/tasks", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("tasks status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var out struct {
		Tasks  []AdminTask    `json:"tasks"`
		Counts map[string]any `json:"counts"`
	}
	mustJSON(t, res, &out)
	if len(out.Tasks) != 5 {
		t.Fatalf("tasks = %+v", out.Tasks)
	}
	if out.Tasks[0].ID != "scan:s1" || out.Tasks[0].Status != "running" || !out.Tasks[0].Cancellable {
		t.Fatalf("first task = %+v", out.Tasks[0])
	}
	if out.Tasks[1].ID != "pack:2:300" || out.Tasks[2].ID != "health:h1" || out.Tasks[3].ID != "upload:u1" || out.Tasks[4].ID != "pack:1:100" {
		t.Fatalf("task order = %+v", out.Tasks)
	}
	if out.Counts["total"].(float64) != 5 || out.Counts["running"].(float64) != 2 || out.Counts["failed"].(float64) != 1 {
		t.Fatalf("counts = %+v", out.Counts)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/tasks?kind=pack&status=running", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("filtered status=%d", res.StatusCode)
	}
	var filtered struct {
		Tasks []AdminTask `json:"tasks"`
	}
	mustJSON(t, res, &filtered)
	if len(filtered.Tasks) != 1 || filtered.Tasks[0].GameID != 2 {
		t.Fatalf("filtered = %+v", filtered.Tasks)
	}

	// Cancel a scan job: status flips to canceled and the action is auditable via API success.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/tasks/scan:s1", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		body := readBody(t, res)
		t.Fatalf("cancel scan status=%d body=%s", res.StatusCode, body)
	}
	res.Body.Close()
	if got, _ := env.app.getGameScanJob("s1"); got.Status != "canceled" {
		t.Fatalf("scan status after cancel = %s", got.Status)
	}

	// A stale pack task ID must not cancel the currently running job.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/tasks/pack:2:999", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 409 {
		t.Fatalf("stale pack task cancel status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	select {
	case <-packCtx.Done():
		t.Fatal("stale pack task canceled current job")
	default:
	}

	// Cancel a running pack job through its context.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/tasks/pack:2:300", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("cancel pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	select {
	case <-packCtx.Done():
	default:
		t.Fatal("pack job context was not canceled")
	}

	// Health jobs cannot be canceled and unknown kinds are rejected.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/tasks/health:h1", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("cancel health status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/tasks/unknown:x", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("cancel unknown status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Package JSON round-trip sanity.
	raw, _ := json.Marshal(out.Tasks[0])
	if !strings.Contains(string(raw), `"kind":"scan"`) {
		t.Fatalf("task JSON = %s", raw)
	}
}
