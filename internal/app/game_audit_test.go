package app

import (
	"net/http"
	"strings"
	"testing"
)

func TestGameMetadataPatchAuditsFieldDiff(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	oldName := env.game.Name
	path := "/api/v1/games/" + jsonNumber(env.game.ID)
	res := env.request(http.MethodPatch, "localhost", path, jsonBody(t, map[string]any{
		"name":    "Renamed Game",
		"tags":    "NewTag",
		"enabled": false,
	}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("patch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	logs, err := env.store.ListAudit(20, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range logs {
		if l.Action != "game_update" {
			continue
		}
		found = true
		if !strings.Contains(l.Detail, "Renamed Game") || !strings.Contains(l.Detail, "→") || !strings.Contains(l.Detail, "标签") || !strings.Contains(l.Detail, "启用") {
			t.Fatalf("audit detail missing diff: %q", l.Detail)
		}
		if !strings.Contains(l.Detail, oldName) && oldName != "" {
			t.Fatalf("audit detail missing old name %q: %q", oldName, l.Detail)
		}
	}
	if !found {
		t.Fatalf("game_update audit entry not found: %+v", logs)
	}
}
