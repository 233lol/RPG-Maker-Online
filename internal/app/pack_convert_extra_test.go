package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminPackJobHTTPBranches(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	id := env.game.ID
	path := "/api/v1/admin/games/" + jsonNumber(id) + "/pack"
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()

	// GET with no job returns a null job payload.
	res := env.request(http.MethodGet, "localhost", path, nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("GET no job status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var wrap struct {
		Job *PackJob `json:"job"`
	}
	mustJSON(t, res, &wrap)
	if wrap.Job != nil {
		t.Fatalf("GET no job returned %+v", wrap.Job)
	}
	// Unsupported method.
	res = env.request(http.MethodPut, "localhost", path, nil, cookie, headers)
	if res.StatusCode != 405 {
		t.Fatalf("PUT pack status=%d", res.StatusCode)
	}
	res.Body.Close()
	// Missing game.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/999999/pack", []byte(`{"compress":"all"}`), cookie, headers)
	if res.StatusCode != 404 {
		t.Fatalf("missing game pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// DELETE missing job and DELETE finished job.
	res = env.request(http.MethodDelete, "localhost", path, nil, cookie, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("DELETE missing job status=%d", res.StatusCode)
	}
	res.Body.Close()
	env.app.packMu.Lock()
	env.app.packJobs[id] = &packJob{p: PackJob{GameID: id, Status: "done", StartedAt: now()}}
	env.app.packMu.Unlock()
	res = env.request(http.MethodDelete, "localhost", path, nil, cookie, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 409 {
		t.Fatalf("DELETE finished job status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", path, nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("GET existing job status=%d", res.StatusCode)
	}
	mustJSON(t, res, &wrap)
	if wrap.Job == nil || wrap.Job.Status != "done" {
		t.Fatalf("GET existing job = %+v", wrap.Job)
	}

	// A game whose original directory no longer exists fails with 409.
	env.app.packMu.Lock()
	delete(env.app.packJobs, id)
	env.app.packMu.Unlock()
	missingRoot := filepath.Join(t.TempDir(), "missing-game")
	if _, err := env.store.db.Exec(`UPDATE games SET root_path=? WHERE id=?`, missingRoot, id); err != nil {
		t.Fatal(err)
	}
	env.store.invalidateGameCache()
	res = env.request(http.MethodPost, "localhost", path, []byte(`{"compress":"all"}`), cookie, headers)
	if res.StatusCode != 409 {
		t.Fatalf("missing root pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// An empty game directory starts a job that fails asynchronously.
	emptyRoot := t.TempDir()
	if _, err := env.store.db.Exec(`UPDATE games SET root_path=? WHERE id=?`, emptyRoot, id); err != nil {
		t.Fatal(err)
	}
	env.store.invalidateGameCache()
	res = env.request(http.MethodPost, "localhost", path, []byte(`{"compress":"all"}`), cookie, headers)
	if res.StatusCode != 202 {
		t.Fatalf("empty root pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	job := waitPackJob(t, env, id)
	if job.Status != "failed" || job.Error == "" {
		t.Fatalf("empty root pack job = %+v", job)
	}
	if jobs := env.app.recentPackJobs(0); len(jobs) == 0 || jobs[0].GameID != id {
		t.Fatalf("recentPackJobs(0) = %+v", jobs)
	}
	if jobs := env.app.recentPackJobs(100); len(jobs) == 0 {
		t.Fatalf("recentPackJobs(100) = %+v", jobs)
	}
}

func TestAdminPackGameAlreadyPackedRebuildsFromRetainedSource(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	id := env.game.ID
	path := "/api/v1/admin/games/" + jsonNumber(id) + "/pack"
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	res := env.request(http.MethodPost, "localhost", path, []byte(`{"compress":"none"}`), cookie, headers)
	if res.StatusCode != 202 {
		t.Fatalf("pack start status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	job := waitPackJob(t, env, id)
	if job.Status != "done" || job.Rebuild {
		t.Fatalf("pack job = %+v", job)
	}
	if _, err := os.Stat(job.OutputPath); err != nil {
		t.Fatalf("pack output missing: %v", err)
	}

	// Update a file in the retained original directory, then regenerate the
	// existing pack without changing the game id or pack path.
	pluginPath := filepath.Join(env.gameDir, "www", "js", "plugin.js")
	if err := os.WriteFile(pluginPath, []byte("console.log('updated-plugin');"), 0o755); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", path, []byte(`{"compress":"none"}`), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 202 {
		t.Fatalf("rebuild start status=%d body=%s", res.StatusCode, body)
	}
	var start struct {
		Job PackJob `json:"job"`
	}
	if err := json.Unmarshal([]byte(body), &start); err != nil {
		t.Fatal(err)
	}
	if !start.Job.Rebuild || start.Job.OutputPath != job.OutputPath {
		t.Fatalf("rebuild job = %+v", start.Job)
	}
	rebuilt := waitPackJob(t, env, id)
	if rebuilt.Status != "done" || !rebuilt.Rebuild || rebuilt.OutputPath != job.OutputPath {
		t.Fatalf("rebuilt job = %+v", rebuilt)
	}
	stored, err := env.store.GetGame(id)
	if err != nil {
		t.Fatal(err)
	}
	if normalizeStorageKind(stored.StorageKind) != storageKindPack() || stored.RootPath != job.OutputPath {
		t.Fatalf("stored game after rebuild = %+v", stored)
	}
	gfs, err := env.app.gameStorageFor(stored)
	if err != nil {
		t.Fatal(err)
	}
	got, err := gfs.ReadFile(context.Background(), "www/js/plugin.js", 0)
	if err != nil || !strings.Contains(string(got), "updated-plugin") {
		t.Fatalf("rebuilt pack content = %q err=%v", got, err)
	}
	sources, err := env.store.ListGameSources(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 {
		t.Fatalf("sources after rebuild = %+v", sources)
	}
}
