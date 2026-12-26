package app

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func copyGameDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		closeErr := out.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestGameScanDetectsDuplicateContent(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	// Record a content baseline for the registered fixture game.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/content/check", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("content check status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	baseDir := filepath.Dir(env.gameDir)
	copyGameDir(t, env.gameDir, filepath.Join(baseDir, "DuplicateGame"))
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/scan/jobs", jsonBody(t, map[string]any{"source": "local", "path": baseDir}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	var out struct {
		Job GameScanJob `json:"job"`
	}
	mustJSON(t, res, &out)
	deadline := time.Now().Add(5 * time.Second)
	for {
		res = env.request(http.MethodGet, "localhost", "/api/v1/admin/scan/jobs/"+out.Job.ID, nil, []*http.Cookie{env.cookie}, nil)
		mustJSON(t, res, &out)
		if out.Job.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scan did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	found := false
	for _, c := range out.Job.Candidates {
		if c.Directory == "DuplicateGame" {
			found = true
			if c.DuplicateGameID != env.game.ID || c.DuplicateName == "" {
				t.Fatalf("duplicate candidate = %+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("duplicate candidate not found: %+v", out.Job.Candidates)
	}
}
