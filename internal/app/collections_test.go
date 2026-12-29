package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestGameCollectionsCRUDAndVisibility(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}

	// Create collection.
	res := env.request(http.MethodPost, "localhost", "/api/v1/collections",
		jsonBody(t, map[string]any{"name": " 通关清单 ", "description": " 值得重玩 ", "is_public": false}),
		[]*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 201 {
		t.Fatalf("create collection status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		Collection GameCollection `json:"collection"`
	}
	_ = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	if created.Collection.ID == 0 || created.Collection.Name != "通关清单" || created.Collection.Description != "值得重玩" {
		t.Fatalf("unexpected collection: %+v", created.Collection)
	}
	cid := created.Collection.ID

	// Duplicate name rejected case-insensitively (CJK name repeated).
	res = env.request(http.MethodPost, "localhost", "/api/v1/collections",
		jsonBody(t, map[string]any{"name": "通关清单"}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 409 {
		t.Fatalf("duplicate name status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Add game.
	res = env.request(http.MethodPut, "localhost", "/api/v1/collections/"+jsonNumber(cid)+"/games/"+jsonNumber(env.game.ID), nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("add game status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Detail response includes collection brief with has_game=true.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID), nil, []*http.Cookie{env.cookie}, nil)
	var detail struct {
		Collections []GameCollectionBrief `json:"collections"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if len(detail.Collections) != 1 || !detail.Collections[0].HasGame || detail.Collections[0].ID != cid {
		t.Fatalf("detail collections = %+v", detail.Collections)
	}

	// Create second user and ensure private collection is hidden.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345", "role": "user"}),
		[]*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 201 {
		t.Fatalf("create player status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345"}), nil, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("login player status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	playerCookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/collections/"+jsonNumber(cid), nil, []*http.Cookie{playerCookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("private collection status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Make it public and name update, then player can view and sees game.
	res = env.request(http.MethodPatch, "localhost", "/api/v1/collections/"+jsonNumber(cid),
		jsonBody(t, map[string]any{"is_public": true, "name": "公开清单"}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("update collection status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/collections/"+jsonNumber(cid), nil, []*http.Cookie{playerCookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("public collection status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var viewed struct {
		Collection GameCollection `json:"collection"`
	}
	_ = json.NewDecoder(res.Body).Decode(&viewed)
	res.Body.Close()
	if viewed.Collection.Name != "公开清单" || len(viewed.Collection.GameIDs) != 1 || viewed.Collection.GameIDs[0] != env.game.ID {
		t.Fatalf("unexpected public collection: %+v", viewed.Collection)
	}
	if viewed.Collection.Username != "admin" {
		t.Fatalf("public collection username = %q", viewed.Collection.Username)
	}
	// Public collections list exposes the collection to other signed-in users.
	res = env.request(http.MethodGet, "localhost", "/api/v1/collections/public", nil, []*http.Cookie{playerCookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("public collections status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var pub struct {
		Collections []GameCollection `json:"collections"`
	}
	_ = json.NewDecoder(res.Body).Decode(&pub)
	res.Body.Close()
	if len(pub.Collections) != 1 || pub.Collections[0].ID != cid || pub.Collections[0].Username != "admin" || len(pub.Collections[0].GameIDs) != 1 {
		t.Fatalf("unexpected public collections list: %+v", pub.Collections)
	}

	// Player cannot edit or delete the collection.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/collections/"+jsonNumber(cid), nil,
		[]*http.Cookie{playerCookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("non-owner delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Remove game, verify empty ids, then delete collection.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/collections/"+jsonNumber(cid)+"/games/"+jsonNumber(env.game.ID), nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("remove game status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/collections", nil, []*http.Cookie{env.cookie}, nil)
	var list struct {
		Collections []GameCollection `json:"collections"`
	}
	_ = json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	if len(list.Collections) != 1 || len(list.Collections[0].GameIDs) != 0 {
		t.Fatalf("collections after remove = %+v", list.Collections)
	}
	res = env.request(http.MethodDelete, "localhost", "/api/v1/collections/"+jsonNumber(cid), nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("delete collection status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Validation: empty and too long names.
	res = env.request(http.MethodPost, "localhost", "/api/v1/collections",
		jsonBody(t, map[string]any{"name": "   "}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 400 || !strings.Contains(readBody(t, res), "清单名称") {
		t.Fatalf("empty name status=%d", res.StatusCode)
	}
	res.Body.Close()
}
