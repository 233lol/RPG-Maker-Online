package app

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestCleanupExpiredPackJobs(t *testing.T) {
	env := newTestEnv(t)
	ts := now()
	env.app.packJobs[1] = &packJob{p: PackJob{GameID: 1, Status: "done", StartedAt: ts - 7200, FinishedAt: ts - 7000}}
	env.app.packJobs[2] = &packJob{p: PackJob{GameID: 2, Status: "failed", StartedAt: ts - 300, FinishedAt: ts - 300}}
	env.app.packJobs[3] = &packJob{p: PackJob{GameID: 3, Status: "done", StartedAt: ts - 4000}} // missing FinishedAt falls back to StartedAt
	env.app.packJobs[4] = &packJob{p: PackJob{GameID: 4, Status: "running", StartedAt: ts - 7200}}
	env.app.cleanupExpiredPackJobs()
	for _, id := range []int64{1, 3} {
		if _, ok := env.app.packJobs[id]; ok {
			t.Fatalf("expired pack job %d should have been removed", id)
		}
	}
	for _, id := range []int64{2, 4} {
		if _, ok := env.app.packJobs[id]; !ok {
			t.Fatalf("pack job %d should be kept", id)
		}
	}
	if _, ok := env.app.getPackJob(2); !ok {
		t.Fatal("recent job should remain queryable")
	}
}

func TestAdminPackOptionsValidationAndCancel(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	id := env.game.ID
	path := "/api/v1/admin/games/" + jsonNumber(id) + "/pack"
	headers := jsonHeaders()
	for _, body := range []string{
		`{"compress":"bogus"}`,
		`{"chunk_kb":4}`,
		`{"chunk_kb":5000}`,
		`{"level":99}`,
		`{"dict_level":99}`,
		`{"dict_level":-1}`,
		`{"max_compress_mb":-1}`,
		`{"max_compress_mb":65537}`,
		`{bad`,
	} {
		res := env.request(http.MethodPost, "localhost", path, []byte(body), []*http.Cookie{env.cookie}, headers)
		if res.StatusCode != 400 {
			t.Fatalf("POST %s status=%d body=%s", body, res.StatusCode, readBody(t, res))
		}
	}
	// A valid options body starts a job and completes.
	env.app.packMu.Lock()
	delete(env.app.packJobs, id)
	env.app.packMu.Unlock()
	res := env.request(http.MethodPost, "localhost", path, []byte(`{"compress":"all","chunk_kb":64,"level":5,"dict_level":5,"max_compress_mb":256}`), []*http.Cookie{env.cookie}, headers)
	if res.StatusCode != 202 {
		t.Fatalf("valid POST status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	job := waitPackJob(t, env, id)
	if job.Status != "done" {
		t.Fatalf("pack job = %+v", job)
	}
	// Cancellation on a running job invokes its context cancel function.
	ctx, cancel := context.WithCancel(context.Background())
	manual := &packJob{p: PackJob{GameID: id, Status: "running", StartedAt: now()}}
	manual.setCancel(cancel)
	env.app.packMu.Lock()
	env.app.packJobs[id] = manual
	env.app.packMu.Unlock()
	res = env.request(http.MethodDelete, "localhost", path, nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 202 {
		t.Fatalf("DELETE pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("pack cancel context was not canceled")
	}
	env.app.packMu.Lock()
	delete(env.app.packJobs, id)
	env.app.packMu.Unlock()
}

func TestUploadAndArchiveJobCancelAndHistory(t *testing.T) {
	env := newTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	job := &s3UploadJob{p: S3UploadProgress{GameID: 7, Status: "running", StartedAt: now()}}
	job.setCancel(cancel)
	env.app.uploadMu.Lock()
	env.app.uploadJobs[7] = job
	env.app.uploadMu.Unlock()
	if !env.app.cancelUploadJob(7) {
		t.Fatal("cancelUploadJob returned false")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("upload cancel context not canceled")
	}
	env.app.recordUploadJobHistory(job.snapshot())
	if jobs := env.app.recentUploadJobs(5); len(jobs) != 1 || jobs[0].GameID != 7 {
		t.Fatalf("upload history = %+v", jobs)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	ajob := &archiveUploadJob{p: ArchiveUploadJob{ID: "j1", Status: "converting", StartedAt: now()}}
	ajob.setCancel(cancel2)
	env.app.archiveUploadMu.Lock()
	env.app.archiveUploadJobs["j1"] = ajob
	env.app.archiveUploadMu.Unlock()
	if !env.app.cancelArchiveUploadJob("j1") {
		t.Fatal("cancelArchiveUploadJob returned false")
	}
	select {
	case <-ctx2.Done():
	case <-time.After(time.Second):
		t.Fatal("archive upload cancel context not canceled")
	}
	env.app.recordArchiveUploadHistory(ajob.snapshot())
	if jobs := env.app.recentArchiveUploadJobs(5); len(jobs) != 1 || jobs[0].ID != "j1" {
		t.Fatalf("archive history = %+v", jobs)
	}
}
