package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"rpgmaker-online/internal/gamemeta"
)

func TestAdminMetadataRefreshJob(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}

	// Point the metadata fetcher at a fake Steam API server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"42":{"success":true,"data":{"name":"Refreshed Game","short_description":"New desc","developers":["Dev"],"publishers":["Pub"],"release_date":{"date":"2024-01-02"},"genres":[{"description":"RPG"}]}}}`))
	}))
	defer srv.Close()
	fetcher := gamemeta.NewFetcher("")
	fetcher.Client = srv.Client()
	fetcher.SteamAPIBase = srv.URL
	env.app.metadataFetcher = fetcher

	// Give the game a source URL.
	if _, err := env.store.db.Exec(`UPDATE games SET source_url=? WHERE id=?`, "https://store.steampowered.com/app/42/", env.game.ID); err != nil {
		t.Fatal(err)
	}

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/metadata/refresh", jsonBody(t, map[string]any{}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 202 {
		t.Fatalf("start refresh status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var started struct {
		Job MetadataRefreshJob `json:"job"`
	}
	_ = json.NewDecoder(res.Body).Decode(&started)
	res.Body.Close()
	if started.Job.ID == "" || started.Job.Total != 1 {
		t.Fatalf("unexpected job: %+v", started.Job)
	}
	deadline := time.Now().Add(3 * time.Second)
	var done MetadataRefreshJob
	for time.Now().Before(deadline) {
		res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/metadata/refresh/"+started.Job.ID, nil, []*http.Cookie{env.cookie}, nil)
		var payload struct {
			Job MetadataRefreshJob `json:"job"`
		}
		_ = json.NewDecoder(res.Body).Decode(&payload)
		res.Body.Close()
		done = payload.Job
		if done.Status == "done" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if done.Status != "done" || done.Updated != 1 || done.Failed != 0 {
		t.Fatalf("job did not finish successfully: %+v", done)
	}
	g, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g.Name != "Refreshed Game" || g.Description != "New desc" || g.Developer != "Dev" || g.Publisher != "Pub" {
		t.Fatalf("metadata not applied: %+v", g)
	}

	// Tasks endpoint surfaces the completed metadata job.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/tasks", nil, []*http.Cookie{env.cookie}, nil)
	var tasks struct {
		Tasks []AdminTask `json:"tasks"`
	}
	_ = json.NewDecoder(res.Body).Decode(&tasks)
	res.Body.Close()
	found := false
	for _, task := range tasks.Tasks {
		if task.Kind == "metadata" && task.Status == "done" {
			found = true
		}
	}
	if !found {
		t.Fatalf("metadata task missing from admin tasks: %+v", tasks.Tasks)
	}

	// No source URL -> 400.
	if _, err := env.store.db.Exec(`UPDATE games SET source_url='' WHERE id=?`, env.game.ID); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/metadata/refresh", jsonBody(t, map[string]any{}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 400 {
		t.Fatalf("no targets status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}
