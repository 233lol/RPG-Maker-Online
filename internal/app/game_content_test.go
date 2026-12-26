package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestAdminGameContentVersionsAndUpdateDetection(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)
	base := "/api/v1/admin/games/" + gid + "/content"

	getContent := func() map[string]any {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", base, nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("GET content status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out map[string]any
		mustJSON(t, res, &out)
		return out
	}
	post := func(action string) (int, GameContentCheck, string) {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", base+"/"+action, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
		var out GameContentCheck
		if res.StatusCode == 200 {
			mustJSON(t, res, &out)
			return res.StatusCode, out, ""
		}
		return res.StatusCode, out, readBody(t, res)
	}
	diffStatus := func(diff []GameContentDiffEntry, path string) string {
		for _, d := range diff {
			if d.Path == path {
				return d.Status
			}
		}
		return ""
	}

	initial := getContent()
	if initial["latest"] != nil {
		t.Fatalf("initial latest = %v", initial["latest"])
	}
	if initial["game_version"] != "2.3.4" {
		t.Fatalf("initial game_version = %v", initial["game_version"])
	}

	// First check records a baseline without marking the game changed.
	code, baseline, body := post("check")
	if code != 200 || baseline.Status != "baseline" || baseline.Changed {
		t.Fatalf("baseline check status=%d out=%+v body=%s", code, baseline, body)
	}
	if baseline.Current.ID == 0 || baseline.Current.Fingerprint == "" || baseline.Current.Version != "2.3.4" {
		t.Fatalf("baseline current = %+v", baseline.Current)
	}
	if baseline.Current.FileCount < 3 {
		t.Fatalf("expected several key files, got %+v", baseline.Current.Files)
	}
	if baseline.Latest == nil || baseline.Latest.ID != baseline.Current.ID {
		t.Fatalf("baseline latest = %+v", baseline.Latest)
	}

	// Re-checking unchanged content reports up_to_date.
	code, again, _ := post("check")
	if code != 200 || again.Status != "up_to_date" || again.Changed {
		t.Fatalf("repeat check = %+v", again)
	}
	for _, d := range again.Diff {
		if d.Status != "unchanged" {
			t.Fatalf("unexpected diff entry: %+v", d)
		}
	}
	if versions, _ := env.store.ListGameContentVersions(env.game.ID, 0); len(versions) != 1 {
		t.Fatalf("versions after repeat check = %d", len(versions))
	}

	// Change the source: version in package.json plus index.html content.
	pkgPath := filepath.Join(env.gameDir, "package.json")
	if err := os.WriteFile(pkgPath, []byte(`{"name":"fixture","version":"3.0.0","window":{"title":"Fixture"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(env.gameDir, "www", "index.html")
	if err := os.WriteFile(indexPath, []byte(`<!doctype html><html><head><title>Fixture v3</title></head><body><script src="js/rpg_core.js"></script></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	code, changed, _ := post("check")
	if code != 200 || changed.Status != "changed" || !changed.Changed {
		t.Fatalf("changed check = %+v", changed)
	}
	if changed.Current.Version != "3.0.0" || changed.Current.Fingerprint == baseline.Current.Fingerprint {
		t.Fatalf("changed current = %+v", changed.Current)
	}
	if diffStatus(changed.Diff, "package.json") != "changed" || diffStatus(changed.Diff, "www/index.html") != "changed" {
		t.Fatalf("diff = %+v", changed.Diff)
	}
	if versions, _ := env.store.ListGameContentVersions(env.game.ID, 0); len(versions) != 1 {
		t.Fatalf("check must not record versions, got %d", len(versions))
	}

	// Apply records the new version and syncs the game version metadata.
	code, applied, _ := post("apply")
	if code != 200 || applied.Status != "recorded" || !applied.Changed {
		t.Fatalf("apply = %+v", applied)
	}
	if applied.GameVersion != "3.0.0" {
		t.Fatalf("game_version after apply = %s", applied.GameVersion)
	}
	g, _ := env.store.GetGame(env.game.ID)
	if g.Version != "3.0.0" {
		t.Fatalf("stored game version = %s", g.Version)
	}
	versions, _ := env.store.ListGameContentVersions(env.game.ID, 0)
	if len(versions) != 2 || versions[0].Reason != "update" || versions[1].Reason != "baseline" {
		t.Fatalf("versions after apply = %+v", versions)
	}

	// Applying unchanged content is a no-op.
	code, noop, _ := post("apply")
	if code != 200 || noop.Status != "up_to_date" || noop.Changed {
		t.Fatalf("noop apply = %+v", noop)
	}
	if versions, _ := env.store.ListGameContentVersions(env.game.ID, 0); len(versions) != 2 {
		t.Fatalf("versions after noop apply = %d", len(versions))
	}

	listed := getContent()
	if listed["latest"] == nil || listed["game_version"] != "3.0.0" {
		t.Fatalf("listed = %+v", listed)
	}
	if vs, ok := listed["versions"].([]any); !ok || len(vs) != 2 {
		t.Fatalf("listed versions = %v", listed["versions"])
	}

	// Removing a game clears its content history.
	if err := env.store.DeleteGame(env.game.ID); err != nil {
		t.Fatal(err)
	}
	if versions, _ := env.store.ListGameContentVersions(env.game.ID, 0); len(versions) != 0 {
		t.Fatalf("versions after delete = %d", len(versions))
	}
}
