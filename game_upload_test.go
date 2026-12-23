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

func TestAdminUploadGameArchiveCreatesPackGame(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	archive := zipWithFiles(t, map[string]string{
		"Wrapper/index.html":       "<!doctype html><html><body><script src=\"js/rpg_core.js\"></script></body></html>",
		"Wrapper/js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"Wrapper/data/System.json": `{"gameTitle":"Uploaded Game"}`,
	})

	res := uploadArchiveRequest(env, "My Game.zip", archive)
	if res.StatusCode != 201 {
		t.Fatalf("upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var payload struct {
		Game Game `json:"game"`
	}
	if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	g := payload.Game
	if g.ID == 0 || g.StorageKind != storageKindPack() || g.Engine != "mv" {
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

	// Unsupported extension and archives without a game are rejected.
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"game.exe", []byte("not an archive")},
		{"empty.zip", zipWithFiles(t, map[string]string{"readme.txt": "hello"})},
	} {
		res := uploadArchiveRequest(env, tc.name, tc.data)
		if res.StatusCode != 400 {
			t.Fatalf("%s upload status=%d body=%s", tc.name, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	entries, _ := os.ReadDir(filepath.Join(env.cfg.DataDir, "packs"))
	if len(entries) != 1 {
		t.Fatalf("pack dir entries after failed uploads = %v", entries)
	}
}
