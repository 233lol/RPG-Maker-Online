package app

import (
	"net/http"
	"testing"
)

func TestGameSoftDeleteTrashRestoreAndPurge(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gid := jsonNumber(env.game.ID)
	gamePath := "/api/v1/admin/games/" + gid

	// Default delete now moves the game to the recycle bin.
	res := env.request(http.MethodDelete, "localhost", gamePath, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("soft delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var del struct {
		OK      bool `json:"ok"`
		Trashed bool `json:"trashed"`
	}
	mustJSON(t, res, &del)
	if !del.OK || !del.Trashed {
		t.Fatalf("soft delete response = %+v", del)
	}
	if _, err := env.store.GetGame(env.game.ID); err == nil {
		t.Fatalf("soft-deleted game should not be readable")
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list status=%d", res.StatusCode)
	}
	var list struct {
		Games []map[string]any `json:"games"`
	}
	mustJSON(t, res, &list)
	if len(list.Games) != 0 {
		t.Fatalf("soft-deleted game still listed: %+v", list.Games)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("overview status=%d", res.StatusCode)
	}
	var overview AdminOverview
	mustJSON(t, res, &overview)
	if overview.Games != 0 {
		t.Fatalf("overview games = %d", overview.Games)
	}

	trash := func() []TrashGame {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/trash", nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("trash status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Games []TrashGame `json:"games"`
		}
		mustJSON(t, res, &out)
		return out.Games
	}
	if items := trash(); len(items) != 1 || items[0].ID != env.game.ID || items[0].DeletedAt == 0 {
		t.Fatalf("trash = %+v", items)
	}

	// Restore brings it back with metadata intact.
	res = env.request(http.MethodPost, "localhost", gamePath+"/restore", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if g, err := env.store.GetGame(env.game.ID); err != nil || g.ID != env.game.ID {
		t.Fatalf("restored game = %+v err=%v", g, err)
	}
	if items := trash(); len(items) != 0 {
		t.Fatalf("trash after restore = %+v", items)
	}
	res = env.request(http.MethodPost, "localhost", gamePath+"/restore", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("restore active game status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Pure purge and purge of an active game are rejected.
	res = env.request(http.MethodDelete, "localhost", gamePath+"/purge", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("purge active status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Soft delete then purge removes the row permanently.
	res = env.request(http.MethodDelete, "localhost", gamePath, nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("second soft delete status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", gamePath+"/purge", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("purge trashed status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if items := trash(); len(items) != 0 {
		t.Fatalf("trash after purge = %+v", items)
	}
	res = env.request(http.MethodDelete, "localhost", gamePath+"/purge", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 404 {
		t.Fatalf("purge missing status=%d", res.StatusCode)
	}
	res.Body.Close()
}
