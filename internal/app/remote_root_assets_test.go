package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteNodeRootAssetsForSiblingFolders(t *testing.T) {
	s := newRemoteTestSetup(t, "forward", "auto")
	scenarioDir := filepath.Join(s.env.gameDir, "scenario")
	if err := os.MkdirAll(scenarioDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scenarioDir, "rplist.sl"), []byte("REMOTE-SCENARIO"), 0o644); err != nil {
		t.Fatal(err)
	}
	// clear remote caches created before scenario existed
	s.env.app.clearGameCaches()
	gfs, err := s.env.app.gameStorageFor(s.game)
	if err != nil {
		t.Fatal(err)
	}
	data, err := gfs.ReadFile(context.Background(), "scenario/rplist.sl", 0)
	if err != nil || string(data) != "REMOTE-SCENARIO" {
		t.Fatalf("remote root read err=%v data=%q", err, data)
	}
	// runtime root asset API
	s.env.game = s.game
	_, rt := s.env.launchRuntime()
	host := s.game.Key + ".localhost"
	for _, target := range []string{
		"/_rmo/api/assets?root=1&path=scenario",
		"/_rmo/api/assets?root=1&path=scenario%2Frplist.sl",
	} {
		res := s.env.request(http.MethodGet, host, target, nil, []*http.Cookie{rt}, nil)
		body := readBody(t, res)
		if res.StatusCode != 200 || !strings.Contains(body, "exists") {
			t.Fatalf("%s status=%d body=%s", target, res.StatusCode, body)
		}
	}
	res := s.env.request(http.MethodGet, host, "/_rmo/api/assets?root=1&raw=1&path=scenario%2Frplist.sl", nil, []*http.Cookie{rt}, nil)
	if body := readBody(t, res); res.StatusCode != 200 || body != "REMOTE-SCENARIO" {
		t.Fatalf("raw root asset status=%d body=%q", res.StatusCode, body)
	}
}
