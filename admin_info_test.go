package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestAdminInfoReturnsLibraryRootsArray(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	fetch := func() map[string]any {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/info", nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("admin info status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var body map[string]any
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return body
	}

	body := fetch()
	roots, ok := body["library_roots"].([]any)
	if !ok || len(roots) != 0 {
		t.Fatalf("library_roots = %#v, want empty JSON array", body["library_roots"])
	}

	env.app.cfg.LibraryRoots = []string{"/srv/games", "D:/Games"}
	body = fetch()
	roots, ok = body["library_roots"].([]any)
	if !ok || len(roots) != 2 || roots[0] != "/srv/games" || roots[1] != "D:/Games" {
		t.Fatalf("configured library_roots = %#v", body["library_roots"])
	}
}
