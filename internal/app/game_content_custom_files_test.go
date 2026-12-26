package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestGameContentCustomCheckFiles(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)
	compatPath := "/api/v1/admin/games/" + gid + "/compat"
	patch := func(body any) *http.Response {
		return env.request(http.MethodPatch, "localhost", compatPath, jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}
	res := patch(map[string]any{"content_check_files": []string{"../escape"}})
	if res.StatusCode != 400 {
		t.Fatalf("invalid path status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = patch(map[string]any{"content_check_files": []string{"www/extra.txt"}})
	if res.StatusCode != 200 {
		t.Fatalf("patch check files status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	extraPath := filepath.Join(env.gameDir, "www", "extra.txt")
	if err := os.WriteFile(extraPath, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	contentPath := "/api/v1/admin/games/" + gid + "/content"
	postCheck := func() GameContentCheck {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", contentPath+"/check", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 200 {
			t.Fatalf("check status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out GameContentCheck
		mustJSON(t, res, &out)
		return out
	}
	if out := postCheck(); out.Status != "baseline" {
		t.Fatalf("baseline = %+v", out)
	}
	if err := os.WriteFile(extraPath, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := postCheck()
	if out.Status != "changed" || !out.Changed {
		t.Fatalf("changed = %+v", out)
	}
	found := false
	for _, d := range out.Diff {
		if d.Path == "www/extra.txt" && d.Status == "changed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("diff missing custom file: %+v", out.Diff)
	}
}
