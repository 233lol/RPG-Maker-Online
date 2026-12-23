package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func uploadArchiveRequest(env *testEnv, filename string, data []byte) *http.Response {
	env.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		env.t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		env.t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		env.t.Fatal(err)
	}
	return env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload", buf.Bytes(), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": mw.FormDataContentType(), "Origin": "http://localhost"})
}

func waitArchiveUploadJob(t *testing.T, env *testEnv, id string) ArchiveUploadJob {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/upload/"+id, nil, []*http.Cookie{env.cookie}, nil)
		var out struct {
			Job *ArchiveUploadJob `json:"job"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if out.Job != nil && out.Job.Status != "converting" {
			return *out.Job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("archive upload job did not finish in time")
	return ArchiveUploadJob{}
}

func TestAdminUploadGameArchiveCreatesPackGame(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	archive := zipWithFiles(t, map[string]string{
		"Wrapper/index.html":       "<!doctype html><html><body><script src=\"js/rpg_core.js\"></script></body></html>",
		"Wrapper/js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"Wrapper/data/System.json": `{"gameTitle":"Uploaded Game"}`,
	})

	res := uploadArchiveRequest(env, "My Game.zip", archive)
	if res.StatusCode != 202 {
		t.Fatalf("upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var started struct {
		Job ArchiveUploadJob `json:"job"`
	}
	if err := json.NewDecoder(res.Body).Decode(&started); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if started.Job.ID == "" || started.Job.Status != "converting" || started.Job.Filename != "My Game.zip" {
		t.Fatalf("unexpected start job: %+v", started.Job)
	}
	job := waitArchiveUploadJob(t, env, started.Job.ID)
	if job.Status != "done" || job.GameID == 0 || job.GameName != "Uploaded Game" || job.TotalFiles == 0 {
		t.Fatalf("unexpected upload job: %+v", job)
	}
	g, err := env.store.GetGame(job.GameID)
	if err != nil {
		t.Fatal(err)
	}
	if g.StorageKind != storageKindPack() || g.Engine != "mv" {
		t.Fatalf("unexpected uploaded game: %+v", g)
	}
	if !strings.HasPrefix(g.RootPath, filepath.Join(env.cfg.DataDir, "packs")) {
		t.Fatalf("uploaded pack path = %q, want under pack dir", g.RootPath)
	}
	if st, err := os.Stat(g.RootPath); err != nil || st.Size() == 0 {
		t.Fatalf("uploaded pack missing: %v", err)
	}
	gfs, err := env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	data, err := gfs.ReadFile(t.Context(), "data/System.json", 0)
	if err != nil || !strings.Contains(string(data), "Uploaded Game") {
		t.Fatalf("uploaded game content = %q, %v", data, err)
	}

	// Unsupported extensions are rejected synchronously.
	res = uploadArchiveRequest(env, "game.exe", []byte("not an archive"))
	if res.StatusCode != 400 {
		t.Fatalf("unsupported upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Archives without a game fail asynchronously and leave no pack behind.
	res = uploadArchiveRequest(env, "empty.zip", zipWithFiles(t, map[string]string{"readme.txt": "hello"}))
	if res.StatusCode != 202 {
		t.Fatalf("empty archive upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if err := json.NewDecoder(res.Body).Decode(&started); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	failed := waitArchiveUploadJob(t, env, started.Job.ID)
	if failed.Status != "failed" || !strings.Contains(failed.Error, "未检测到") {
		t.Fatalf("empty archive job = %+v", failed)
	}
	entries, _ := os.ReadDir(filepath.Join(env.cfg.DataDir, "packs"))
	if len(entries) != 1 {
		t.Fatalf("pack dir entries after failed uploads = %v", entries)
	}

	// Unknown job IDs return 404.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/upload/missing-job", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("unknown job status=%d", res.StatusCode)
	}
	res.Body.Close()
}

func TestCleanupExpiredArchiveUploadJobs(t *testing.T) {
	env := newTestEnv(t)
	ts := now()
	env.app.archiveUploadJobs["old"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "old", Status: "done", StartedAt: ts - 7200, FinishedAt: ts - 7000}}
	env.app.archiveUploadJobs["recent"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "recent", Status: "failed", StartedAt: ts - 300, FinishedAt: ts - 300}}
	env.app.archiveUploadJobs["legacy"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "legacy", Status: "done", StartedAt: ts - 4000}}
	env.app.archiveUploadJobs["running"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "running", Status: "converting", StartedAt: ts - 7200}}
	env.app.cleanupExpiredArchiveUploadJobs()
	for _, id := range []string{"old", "legacy"} {
		if _, ok := env.app.archiveUploadJobs[id]; ok {
			t.Fatalf("expired upload job %q should have been removed", id)
		}
	}
	for _, id := range []string{"recent", "running"} {
		if _, ok := env.app.archiveUploadJobs[id]; !ok {
			t.Fatalf("upload job %q should be kept", id)
		}
	}
	if _, ok := env.app.getArchiveUploadJob("recent"); !ok {
		t.Fatal("recent upload job should remain queryable")
	}
}

func TestArchiveUploadSizeLimitIsConfigurable(t *testing.T) {
	if got := (Config{}).archiveUploadBytes(); got != defaultMaxArchiveUploadBytes {
		t.Fatalf("default archive upload limit = %d", got)
	}
	if got := (Config{MaxArchiveUploadMB: 2}).archiveUploadBytes(); got != 2<<20 {
		t.Fatalf("configured archive upload limit = %d", got)
	}
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.MaxArchiveUploadMB = 1
	res := uploadArchiveRequest(env, "too-big.zip", make([]byte, (1<<20)+64))
	if res.StatusCode != 413 {
		t.Fatalf("oversized upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	entries, _ := os.ReadDir(env.app.archiveUploadTempRoot())
	if len(entries) != 0 {
		t.Fatalf("rejected upload left temp dirs: %v", entries)
	}
}

func TestCleanupArchiveUploadTemps(t *testing.T) {
	env := newTestEnv(t)
	root := env.app.archiveUploadTempRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	mk := func(name string, age time.Duration) string {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-age)
		if err := os.Chtimes(dir, ts, ts); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	oldDir := mk("old", 48*time.Hour)
	freshDir := mk("fresh", time.Minute)
	activeDir := mk("active", 48*time.Hour)
	env.app.archiveUploadJobs["busy"] = &archiveUploadJob{tmpDir: activeDir, p: ArchiveUploadJob{ID: "busy", Status: "converting"}}

	env.app.cleanupArchiveUploadTemps(false)
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("old temp dir should be removed: %v", err)
	}
	for _, dir := range []string{freshDir, activeDir} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("temp dir should be kept in age-based cleanup: %s %v", dir, err)
		}
	}
	env.app.cleanupArchiveUploadTemps(true)
	if _, err := os.Stat(freshDir); !os.IsNotExist(err) {
		t.Fatalf("startup cleanup should remove inactive temp dirs: %v", err)
	}
	if _, err := os.Stat(activeDir); err != nil {
		t.Fatalf("active temp dir should be kept: %v", err)
	}
}
