package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestUserGroupsAndGroupGameAccess(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	alice, aliceCookie := createTestUser(t, env, "groupalice", "password123")
	bob, bobCookie := createTestUser(t, env, "groupbob", "password123")
	charlie, charlieCookie := createTestUser(t, env, "groupcharlie", "password123")
	adminCookie := env.cookie
	gid := env.game.ID
	jsonHdr := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}

	postGroup := func(cookie *http.Cookie, body map[string]any) *http.Response {
		return env.request(http.MethodPost, "localhost", "/api/v1/admin/groups", jsonBody(t, body), []*http.Cookie{cookie}, jsonHdr)
	}

	if res := env.request(http.MethodGet, "localhost", "/api/v1/admin/groups", nil, []*http.Cookie{aliceCookie}, nil); res.StatusCode != 403 {
		t.Fatalf("non-admin list groups status=%d, want 403", res.StatusCode)
		res.Body.Close()
	}
	res := postGroup(adminCookie, map[string]any{"name": "", "note": ""})
	if res.StatusCode != 400 {
		t.Fatalf("empty group name status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()
	res = postGroup(adminCookie, map[string]any{"name": "Friends", "user_ids": []int64{alice.ID, bob.ID, 999999}})
	if res.StatusCode != 400 {
		t.Fatalf("unknown group member status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()

	// Create with duplicate IDs; members are deduplicated and sorted.
	res = postGroup(adminCookie, map[string]any{
		"name": "Friends", "note": "co-op party", "user_ids": []int64{alice.ID, bob.ID, alice.ID},
	})
	if res.StatusCode != 201 {
		t.Fatalf("create group status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var groupResp struct {
		Group UserGroup `json:"group"`
	}
	if err := json.NewDecoder(res.Body).Decode(&groupResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	group := groupResp.Group
	if group.ID == 0 || group.Name != "Friends" || group.Note != "co-op party" || !slices.Equal(group.MemberIDs, []int64{alice.ID, bob.ID}) {
		t.Fatalf("unexpected created group: %+v", group)
	}
	groupID := group.ID

	// Names are unique case-insensitively.
	res = postGroup(adminCookie, map[string]any{"name": "friends"})
	if res.StatusCode != 409 {
		t.Fatalf("duplicate group name status=%d, want 409", res.StatusCode)
	}
	res.Body.Close()

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/groups", nil, []*http.Cookie{adminCookie}, nil)
	var listResp struct {
		Groups []UserGroup `json:"groups"`
	}
	if err := json.NewDecoder(res.Body).Decode(&listResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(listResp.Groups) != 1 || listResp.Groups[0].ID != groupID || !slices.Equal(listResp.Groups[0].MemberIDs, []int64{alice.ID, bob.ID}) {
		t.Fatalf("unexpected group list: %+v", listResp.Groups)
	}

	// Rename/update note.
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/groups/"+jsonNumber(groupID),
		jsonBody(t, map[string]any{"name": "Party", "note": "updated note"}), []*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("patch group status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if err := json.NewDecoder(res.Body).Decode(&groupResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if groupResp.Group.Name != "Party" || groupResp.Group.Note != "updated note" {
		t.Fatalf("updated group = %+v", groupResp.Group)
	}

	// Replace members: remove bob, add charlie.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/groups/"+jsonNumber(groupID)+"/members",
		jsonBody(t, map[string]any{"user_ids": []int64{alice.ID, charlie.ID}}), []*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("put group members status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if err := json.NewDecoder(res.Body).Decode(&groupResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !slices.Equal(groupResp.Group.MemberIDs, []int64{alice.ID, charlie.ID}) {
		t.Fatalf("updated members = %v", groupResp.Group.MemberIDs)
	}

	// Restrict the game to the group only.
	putAccess := func(mode string, userIDs, groupIDs []int64) *http.Response {
		return env.request(http.MethodPut, "localhost", "/api/v1/admin/games/"+jsonNumber(gid)+"/access",
			jsonBody(t, map[string]any{"access_mode": mode, "user_ids": userIDs, "group_ids": groupIDs}),
			[]*http.Cookie{adminCookie}, jsonHdr)
	}
	res = putAccess("restricted", []int64{}, []int64{groupID, groupID})
	var accessResp struct {
		AccessMode string  `json:"access_mode"`
		UserIDs    []int64 `json:"user_ids"`
		GroupIDs   []int64 `json:"group_ids"`
	}
	if err := json.NewDecoder(res.Body).Decode(&accessResp); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || accessResp.AccessMode != "restricted" || len(accessResp.UserIDs) != 0 || !slices.Equal(accessResp.GroupIDs, []int64{groupID}) {
		t.Fatalf("group access response status=%d body=%+v", res.StatusCode, accessResp)
	}
	res.Body.Close()

	getCode := func(cookie *http.Cookie, method, path string) int {
		r := env.request(method, "localhost", path, nil, []*http.Cookie{cookie}, map[string]string{"Origin": "http://localhost"})
		r.Body.Close()
		return r.StatusCode
	}
	if code := getCode(aliceCookie, http.MethodGet, "/api/v1/games/"+jsonNumber(gid)); code != 200 {
		t.Errorf("group member alice detail status=%d, want 200", code)
	}
	if code := getCode(charlieCookie, http.MethodGet, "/api/v1/games/"+jsonNumber(gid)); code != 200 {
		t.Errorf("group member charlie detail status=%d, want 200", code)
	}
	if ids := env.testListGameIDs(t, charlieCookie); !ids[gid] {
		t.Errorf("group member cannot see restricted game in list: %v", ids)
	}
	if ids := env.testListGameIDs(t, bobCookie); ids[gid] {
		t.Errorf("removed group member still sees restricted game in list: %v", ids)
	}
	if code := getCode(bobCookie, http.MethodGet, "/api/v1/games/"+jsonNumber(gid)); code != 404 {
		t.Errorf("removed group member detail status=%d, want 404", code)
	}

	// Removing a member revokes their active runtime session and launch ticket
	// for games granted through that group.
	if err := env.store.CreateRuntimeSession(sha256hex("group-alice-runtime"), alice.ID, gid, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CreateLaunchTicket(sha256hex("group-alice-ticket"), alice.ID, gid, time.Minute); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/groups/"+jsonNumber(groupID)+"/members",
		jsonBody(t, map[string]any{"user_ids": []int64{charlie.ID}}), []*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("remove alice from group status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.store.GetRuntimeSession(sha256hex("group-alice-runtime"), gid, time.Hour, false); err == nil {
		t.Error("removed group member runtime session is still valid")
	}
	if _, _, err := env.store.ConsumeLaunchTicket(sha256hex("group-alice-ticket"), gid); err == nil {
		t.Error("removed group member launch ticket is still valid")
	}
	if code := getCode(aliceCookie, http.MethodGet, "/api/v1/games/"+jsonNumber(gid)); code != 404 {
		t.Errorf("alice after group removal status=%d, want 404", code)
	}

	// Deleting a group revokes sessions on games it granted and clears its grants.
	if err := env.store.CreateRuntimeSession(sha256hex("group-charlie-runtime"), charlie.ID, gid, time.Hour); err != nil {
		t.Fatal(err)
	}
	res = putAccess("restricted", nil, []int64{999999})
	if res.StatusCode != 400 {
		t.Fatalf("unknown group in game access status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/groups/"+jsonNumber(groupID), nil, []*http.Cookie{adminCookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("delete group status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.store.GetRuntimeSession(sha256hex("group-charlie-runtime"), gid, time.Hour, false); err == nil {
		t.Error("group deletion did not revoke game runtime session")
	}
	mode, _, groupIDs, err := env.store.GetGameAccess(gid)
	if err != nil || mode != "restricted" || len(groupIDs) != 0 {
		t.Fatalf("game access after group delete: mode=%s groups=%v err=%v", mode, groupIDs, err)
	}
	if code := getCode(charlieCookie, http.MethodGet, "/api/v1/games/"+jsonNumber(gid)); code != 404 {
		t.Errorf("charlie after group deletion status=%d, want 404", code)
	}
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/groups/"+jsonNumber(groupID)+"/members",
		jsonBody(t, map[string]any{"user_ids": []int64{}}), []*http.Cookie{adminCookie}, jsonHdr)
	if res.StatusCode != 404 {
		t.Errorf("members of deleted group status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
	res = putAccess("public", nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("restore public status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Audit entries exist for group lifecycle operations.
	logs, err := env.store.ListAudit(100, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, log := range logs {
		seen[log.Action] = true
	}
	for _, action := range []string{"user_group_create", "user_group_update", "user_group_members", "user_group_delete", "game_access_update"} {
		if !seen[action] {
			t.Errorf("missing audit action %s", action)
		}
	}
}
