package app

import (
	"net/http"
	"strings"
	"testing"
)

func TestGameAccessUpdateAuditShowsOldAndNew(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	path := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/access"
	put := func(body any) {
		t.Helper()
		res := env.request(http.MethodPut, "localhost", path, jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
		if res.StatusCode != 200 {
			t.Fatalf("access PUT status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	put(map[string]any{"access_mode": "restricted", "user_ids": []int64{1}, "group_ids": []int64{}})
	put(map[string]any{"access_mode": "public", "user_ids": []int64{}, "group_ids": []int64{}})
	logs, err := env.store.ListAudit(20, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range logs {
		if l.Action == "game_access_update" && strings.Contains(l.Detail, "→") && strings.Contains(l.Detail, "所有玩家") {
			found = true
			if !strings.Contains(l.Detail, "1 名玩家") {
				t.Fatalf("audit detail missing old grant: %q", l.Detail)
			}
		}
	}
	if !found {
		t.Fatalf("access audit diff not found: %+v", logs)
	}
}
