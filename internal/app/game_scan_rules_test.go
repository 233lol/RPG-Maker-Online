package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGameScanExcludeRulesAndIgnoredCandidates(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	baseDir := filepath.Dir(env.gameDir)
	writeGame := func(dir, title string) {
		t.Helper()
		for rel, content := range map[string]string{
			"www/index.html":       "<!doctype html><html><body></body></html>",
			"www/js/rmmz_core.js":  "window.RPGMAKER_NAME='MZ';",
			"www/data/System.json": `{"gameTitle":"` + title + `"}`,
		} {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeGame(filepath.Join(baseDir, "ExtraGame"), "Extra")
	writeGame(filepath.Join(baseDir, "SkipZone", "SkipGame"), "Skip")

	putRules := func(body any) *http.Response {
		return env.request(http.MethodPut, "localhost", "/api/v1/admin/scan/rules", jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}
	postIgnore := func(path string) *http.Response {
		return env.request(http.MethodPost, "localhost", "/api/v1/admin/scan/ignores", jsonBody(t, map[string]any{"path": path}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}
	runScan := func() GameScanJob {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan/jobs", jsonBody(t, map[string]any{"source": "local", "path": baseDir}), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 202 {
			t.Fatalf("start scan status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Job GameScanJob `json:"job"`
		}
		mustJSON(t, res, &out)
		deadline := time.Now().Add(5 * time.Second)
		for {
			res := env.request(http.MethodGet, "localhost", "/api/v1/admin/scan/jobs/"+out.Job.ID, nil, []*http.Cookie{env.cookie}, nil)
			if res.StatusCode != 200 {
				t.Fatalf("poll status=%d", res.StatusCode)
			}
			mustJSON(t, res, &out)
			if out.Job.Status != "running" {
				return out.Job
			}
			if time.Now().After(deadline) {
				t.Fatalf("scan did not finish")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// Without rules all three games are found.
	all := runScan()
	if all.Status != "done" || len(all.Candidates) != 3 {
		t.Fatalf("initial scan = %+v", all)
	}

	// Directory name and path-prefix exclude rules filter matching candidates.
	res := putRules(map[string]any{"exclude": []string{"SkipZone", "SkipZone/SkipGame"}})
	if res.StatusCode != 200 {
		t.Fatalf("put rules status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/scan/rules", nil, []*http.Cookie{env.cookie}, nil)
	var rules GameScanRules
	mustJSON(t, res, &rules)
	if len(rules.Exclude) != 2 || rules.Exclude[0] != "SkipZone" {
		t.Fatalf("rules = %+v", rules)
	}
	filtered := runScan()
	if filtered.Status != "done" || len(filtered.Candidates) != 2 {
		t.Fatalf("filtered scan = %+v", filtered)
	}
	for _, c := range filtered.Candidates {
		if c.Directory == "SkipGame" || c.Directory == "SkipZone" {
			t.Fatalf("excluded candidate leaked: %+v", c)
		}
	}

	// Invalid rules are rejected.
	res = putRules(map[string]any{"exclude": []string{string(make([]byte, 201))}})
	if res.StatusCode != 400 {
		t.Fatalf("long rule status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Explicitly ignoring a candidate hides it from future scans.
	res = postIgnore(env.gameDir)
	if res.StatusCode != 200 {
		t.Fatalf("ignore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	ignored := runScan()
	if ignored.Status != "done" || len(ignored.Candidates) != 1 {
		t.Fatalf("ignored scan = %+v", ignored)
	}
	res = postIgnore("  ")
	if res.StatusCode != 400 {
		t.Fatalf("blank ignore status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Removing the ignore restores the candidate.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/scan/ignores?path=", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("blank delete ignore status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/scan/ignores?path="+urlQueryEscape(env.gameDir), nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("delete ignore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	restored := runScan()
	if restored.Status != "done" || len(restored.Candidates) != 2 {
		t.Fatalf("restored scan = %+v", restored)
	}
}

