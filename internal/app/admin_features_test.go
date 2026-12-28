package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAnnouncementEdgeCasesAndOrdering(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	jsonHdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}
	originOnly := map[string]string{"Origin": "http://localhost"}

	player := createUserViaAdmin(t, env, "annplayer", "pass12345", "user")
	pc := loginAs(t, env, "annplayer", "pass12345")
	_ = player

	expect := func(label string, res *http.Response, want int) string {
		t.Helper()
		body := readBody(t, res)
		if res.StatusCode != want {
			t.Fatalf("%s status=%d want=%d body=%s", label, res.StatusCode, want, body)
		}
		return body
	}
	decode := func(res *http.Response, v any) {
		t.Helper()
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(v); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}

	// Authentication and permissions.
	expect("public announcements unauthenticated", env.request(http.MethodGet, "localhost", "/api/v1/announcements", nil, nil, nil), 401)
	expect("public announcements POST", env.request(http.MethodPost, "localhost", "/api/v1/announcements",
		jsonBody(t, map[string]string{"title": "x"}), []*http.Cookie{pc}, jsonHdr), 405)
	expect("player admin list", env.request(http.MethodGet, "localhost", "/api/v1/admin/announcements", nil, []*http.Cookie{pc}, nil), 403)
	expect("player create", env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]string{"title": "t", "body": "b"}), []*http.Cookie{pc}, jsonHdr), 403)
	expect("player update", env.request(http.MethodPatch, "localhost", "/api/v1/admin/announcements/1",
		jsonBody(t, map[string]string{"title": "t"}), []*http.Cookie{pc}, jsonHdr), 403)
	expect("player delete", env.request(http.MethodDelete, "localhost", "/api/v1/admin/announcements/1",
		nil, []*http.Cookie{pc}, originOnly), 403)

	// Validation errors.
	expect("invalid json", env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		[]byte("{"), []*http.Cookie{env.cookie}, jsonHdr), 400)
	badCases := []map[string]any{
		{"title": "", "body": "b"},
		{"title": strings.Repeat("长", 121), "body": "b"},
		{"title": "t", "body": ""},
		{"title": "t", "body": strings.Repeat("文", 2001)},
		{"title": "t", "body": "b", "level": "fatal"},
	}
	for i, body := range badCases {
		expect("invalid announcement "+string(rune('A'+i)), env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
			jsonBody(t, body), []*http.Cookie{env.cookie}, jsonHdr), 400)
	}

	// Create: whitespace trimmed, level defaults to info, active defaults to true.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]any{"title": "  首条  ", "body": "  内容  ", "level": ""}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	body := expect("create first announcement", res, 201)
	var annResp struct {
		Announcement Announcement `json:"announcement"`
	}
	if err := json.Unmarshal([]byte(body), &annResp); err != nil {
		t.Fatal(err)
	}
	first := annResp.Announcement
	if first.Title != "首条" || first.Body != "内容" || first.Level != "info" || !first.Active {
		t.Fatalf("unexpected normalized announcement: %+v", first)
	}
	oldCreated := now() - 100
	if _, err := env.store.db.Exec(`UPDATE announcements SET created_at=? WHERE id=?`, oldCreated, first.ID); err != nil {
		t.Fatal(err)
	}

	// PUT (partial) preserves unspecified fields and created_at.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/announcements/"+jsonNumber(first.ID),
		jsonBody(t, map[string]any{"title": "  置顶  "}), []*http.Cookie{env.cookie}, jsonHdr)
	decode(res, &annResp)
	if annResp.Announcement.Title != "置顶" || annResp.Announcement.Body != "内容" || annResp.Announcement.Level != "info" || !annResp.Announcement.Active {
		t.Fatalf("partial PUT changed other fields: %+v", annResp.Announcement)
	}
	if annResp.Announcement.CreatedAt != oldCreated {
		t.Fatalf("created_at changed on update: got %d want %d", annResp.Announcement.CreatedAt, oldCreated)
	}
	if annResp.Announcement.UpdatedAt <= first.UpdatedAt {
		t.Fatalf("rapid same-second update must bump updated_at: before=%d after=%d", first.UpdatedAt, annResp.Announcement.UpdatedAt)
	}

	// Unknown IDs.
	expect("PATCH unknown announcement", env.request(http.MethodPatch, "localhost", "/api/v1/admin/announcements/9999",
		jsonBody(t, map[string]any{"title": "x"}), []*http.Cookie{env.cookie}, jsonHdr), 404)
	expect("DELETE unknown announcement", env.request(http.MethodDelete, "localhost", "/api/v1/admin/announcements/9999",
		nil, []*http.Cookie{env.cookie}, originOnly), 404)

	// Create 6 more active announcements (ids 2..7) and one inactive (id 8).
	for i := 2; i <= 7; i++ {
		res = env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
			jsonBody(t, map[string]any{"title": "公告 " + jsonNumber(int64(i)), "body": "内容", "level": "success"}),
			[]*http.Cookie{env.cookie}, jsonHdr)
		if res.StatusCode != 201 {
			t.Fatalf("create announcement %d status=%d body=%s", i, res.StatusCode, readBody(t, res))
		}
		decode(res, &annResp)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]any{"title": "未启用", "body": "hidden", "active": false}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create inactive announcement status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	decode(res, &annResp)
	inactiveID := annResp.Announcement.ID
	if annResp.Announcement.Active {
		t.Fatalf("inactive announcement created active: %+v", annResp.Announcement)
	}

	// Public endpoint returns at most the 5 most recently updated active ones.
	res = env.request(http.MethodGet, "localhost", "/api/v1/announcements", nil, []*http.Cookie{pc}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("public announcements list status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var pub struct {
		Announcements []Announcement `json:"announcements"`
	}
	decode(res, &pub)
	if len(pub.Announcements) != 5 {
		t.Fatalf("public announcements len=%d want 5", len(pub.Announcements))
	}
	for _, a := range pub.Announcements {
		if a.ID == inactiveID || !a.Active {
			t.Fatalf("inactive announcement leaked: %+v", a)
		}
	}

	// Make all old, then re-enable the inactive one and update the first: both
	// must move to the front, ordered by updated_at then id.
	oldTS := now() - 1000
	if _, err := env.store.db.Exec(`UPDATE announcements SET updated_at=?`, oldTS); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/announcements/"+jsonNumber(inactiveID),
		jsonBody(t, map[string]any{"active": true}), []*http.Cookie{env.cookie}, jsonHdr)
	decode(res, &annResp)
	if !annResp.Announcement.Active {
		t.Fatalf("announcement not re-enabled: %+v", annResp.Announcement)
	}
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/announcements/"+jsonNumber(first.ID),
		jsonBody(t, map[string]any{"title": "置顶更新"}), []*http.Cookie{env.cookie}, jsonHdr)
	decode(res, &annResp)
	if annResp.Announcement.Title != "置顶更新" {
		t.Fatalf("title not updated: %+v", annResp.Announcement)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/announcements", nil, []*http.Cookie{pc}, nil)
	decode(res, &pub)
	if len(pub.Announcements) != 5 {
		t.Fatalf("public announcements after updates len=%d want 5", len(pub.Announcements))
	}
	gotIDs := map[int64]bool{}
	for _, a := range pub.Announcements {
		gotIDs[a.ID] = true
	}
	// Top two are the freshly updated ones; remaining three are ids 7,6,5.
	for _, id := range []int64{inactiveID, first.ID, 7, 6, 5} {
		if !gotIDs[id] {
			t.Fatalf("public announcements missing id %d: %+v", id, pub.Announcements)
		}
	}
	topTwo := map[int64]bool{pub.Announcements[0].ID: true, pub.Announcements[1].ID: true}
	if !topTwo[inactiveID] || !topTwo[first.ID] {
		t.Fatalf("freshly updated announcements should be first: %+v", pub.Announcements[:2])
	}

	// Deactivating hides it from public but keeps it in admin list.
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/announcements/"+jsonNumber(inactiveID),
		jsonBody(t, map[string]any{"active": false}), []*http.Cookie{env.cookie}, jsonHdr)
	decode(res, &annResp)
	if annResp.Announcement.Active {
		t.Fatal("announcement still active after PATCH")
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/announcements", nil, []*http.Cookie{pc}, nil)
	decode(res, &pub)
	for _, a := range pub.Announcements {
		if a.ID == inactiveID {
			t.Fatalf("deactivated announcement still public: %+v", a)
		}
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/announcements", nil, []*http.Cookie{env.cookie}, nil)
	decode(res, &pub)
	if len(pub.Announcements) != 8 {
		t.Fatalf("admin list len=%d want 8", len(pub.Announcements))
	}

	// Delete removes it from the admin list; deleting again is 404.
	expect("delete announcement", env.request(http.MethodDelete, "localhost", "/api/v1/admin/announcements/"+jsonNumber(inactiveID),
		nil, []*http.Cookie{env.cookie}, originOnly), 200)
	expect("delete announcement again", env.request(http.MethodDelete, "localhost", "/api/v1/admin/announcements/"+jsonNumber(inactiveID),
		nil, []*http.Cookie{env.cookie}, originOnly), 404)
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/announcements", nil, []*http.Cookie{env.cookie}, nil)
	decode(res, &pub)
	if len(pub.Announcements) != 7 {
		t.Fatalf("admin list after delete len=%d want 7", len(pub.Announcements))
	}

	// Deleting the creator keeps the announcement and clears created_by (SET NULL).
	admin2 := createUserViaAdmin(t, env, "admin2", "pass12345", "admin")
	admin2Cookie := loginAs(t, env, "admin2", "pass12345")
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]any{"title": "管理员2发布", "body": "内容"}), []*http.Cookie{admin2Cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("admin2 create announcement status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	decode(res, &annResp)
	admin2Ann := annResp.Announcement
	expect("delete admin2", env.request(http.MethodDelete, "localhost", "/api/v1/admin/users/"+jsonNumber(admin2.ID),
		nil, []*http.Cookie{env.cookie}, originOnly), 200)
	kept, err := env.store.GetAnnouncement(admin2Ann.ID)
	if err != nil {
		t.Fatalf("announcement should survive creator deletion: %v", err)
	}
	if kept.CreatedBy != 0 || kept.Title != "管理员2发布" {
		t.Fatalf("unexpected announcement after creator delete: %+v", kept)
	}
	expect("admin2 session revoked", env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{admin2Cookie}, nil), 401)
}

func TestAdminOverviewCountsAfterActivity(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	jsonHdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}
	gid := jsonNumber(env.game.ID)
	gamePath := "/api/v1/games/" + gid

	// Create an active and a disabled user.
	p1 := createUserViaAdmin(t, env, "overview1", "pass12345", "user")
	p2 := createUserViaAdmin(t, env, "overview2", "pass12345", "user")
	res := env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+jsonNumber(p2.ID),
		jsonBody(t, map[string]any{"disabled": true}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("disable p2 status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	_ = p1

	// Launch the runtime, write saves, create a snapshot and generate events.
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host
	put := func(base int, name, body string) {
		t.Helper()
		res := env.request(http.MethodPut, host, "/_rmo/api/files/"+name, []byte(body), []*http.Cookie{rt},
			map[string]string{"X-RMO-Base-Version": jsonNumber(int64(base)), "Origin": gameOrigin})
		if res.StatusCode != 200 {
			t.Fatalf("PUT %s base %d status=%d body=%s", name, base, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	put(0, "slot1.rpgsave", "first-save")          // 10 bytes
	put(0, "slot2.rpgsave", "second-save-content") // 19 bytes
	put(1, "slot1.rpgsave", "first-save-v2")       // 13 bytes
	const activeSaveBytes = 13 + 19

	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots",
		jsonBody(t, map[string]string{"name": "overview snap"}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create snapshot status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	postEvent := func(level, msg string) {
		res := env.request(http.MethodPost, host, "/_rmo/api/events",
			jsonBody(t, map[string]string{"level": level, "message": msg}),
			[]*http.Cookie{rt}, map[string]string{"Content-Type": "application/json", "Origin": gameOrigin})
		if res.StatusCode != 200 {
			t.Fatalf("post event status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	postEvent("error", "boom")
	postEvent("info", "note")

	// Heartbeat with a simulated 60-second gap credits playtime.
	beat := func() int64 {
		res := env.request(http.MethodPost, host, "/_rmo/api/heartbeat", []byte("{}"), []*http.Cookie{rt},
			map[string]string{"Content-Type": "application/json", "Origin": gameOrigin})
		if res.StatusCode != 200 {
			t.Fatalf("heartbeat status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		defer res.Body.Close()
		var hb struct {
			Added int64 `json:"added"`
		}
		_ = json.NewDecoder(res.Body).Decode(&hb)
		return hb.Added
	}
	beat()
	if _, err := env.store.db.Exec(`UPDATE runtime_sessions SET last_heartbeat_at=? WHERE game_id=?`, now()-60, env.game.ID); err != nil {
		t.Fatal(err)
	}
	added := beat()
	if added < 59 || added > 62 {
		t.Fatalf("heartbeat added=%d want ~60", added)
	}

	// Reviews by admin and player.
	for _, item := range []struct {
		cookie *http.Cookie
		rating int
	}{{env.cookie, 5}, {loginAs(t, env, "overview1", "pass12345"), 4}} {
		res := env.request(http.MethodPost, "localhost", gamePath+"/review",
			jsonBody(t, map[string]any{"rating": item.rating, "comment": "ok"}), []*http.Cookie{item.cookie}, jsonHdr)
		if res.StatusCode != 200 {
			t.Fatalf("create review status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}

	// Announcements: two active, one inactive.
	for _, body := range []map[string]any{
		{"title": "a1", "body": "b1"},
		{"title": "a2", "body": "b2"},
		{"title": "a3", "body": "b3", "active": false},
	} {
		res := env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
			jsonBody(t, body), []*http.Cookie{env.cookie}, jsonHdr)
		if res.StatusCode != 201 {
			t.Fatalf("create announcement status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("overview status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var overview AdminOverview
	if err := json.NewDecoder(res.Body).Decode(&overview); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	if overview.Users != 3 || overview.Admins != 1 || overview.DisabledUsers != 1 {
		t.Fatalf("user counts: %+v", overview)
	}
	if overview.Games != 1 || overview.EnabledGames != 1 {
		t.Fatalf("game counts: %+v", overview)
	}
	if overview.SaveFiles != 2 || overview.SaveBytes != activeSaveBytes {
		t.Fatalf("save counts: files=%d bytes=%d, want 2/%d", overview.SaveFiles, overview.SaveBytes, activeSaveBytes)
	}
	if overview.Revisions < 1 || overview.RevisionBytes <= 0 {
		t.Fatalf("revisions=%d bytes=%d want >=1/>0", overview.Revisions, overview.RevisionBytes)
	}
	if overview.Snapshots != 1 || overview.SnapshotBytes != activeSaveBytes {
		t.Fatalf("snapshots=%d bytes=%d want 1/%d", overview.Snapshots, overview.SnapshotBytes, activeSaveBytes)
	}
	if overview.PluginBytes < 0 {
		t.Fatalf("plugin bytes = %d", overview.PluginBytes)
	}
	if overview.Reviews != 2 || overview.RatingAvg != 4.5 {
		t.Fatalf("review counts: reviews=%d avg=%v, want 2/4.5", overview.Reviews, overview.RatingAvg)
	}
	if overview.Announcements != 3 || overview.ActiveAnnouncements != 2 {
		t.Fatalf("announcement counts: %+v", overview)
	}
	if overview.ActiveSessions < 1 || overview.ActiveRuntimeSessions != 1 {
		t.Fatalf("session counts: %+v", overview)
	}
	if overview.BlobCount < 2 || overview.BlobBytes < activeSaveBytes {
		t.Fatalf("blob stats: count=%d bytes=%d", overview.BlobCount, overview.BlobBytes)
	}
	if overview.PlaytimeSeconds != added {
		t.Fatalf("playtimeSeconds=%d want %d", overview.PlaytimeSeconds, added)
	}
	if overview.ErrorEvents != 1 {
		t.Fatalf("errorEvents=%d want 1", overview.ErrorEvents)
	}
	if overview.AuditLogs == 0 || overview.DBBytes <= 0 {
		t.Fatalf("audit/db stats: logs=%d db=%d", overview.AuditLogs, overview.DBBytes)
	}
	if len(overview.TopGames) != 1 {
		t.Fatalf("topGames=%+v", overview.TopGames)
	}
	top := overview.TopGames[0]
	if top.GameID != env.game.ID || top.PlaytimeSeconds != overview.PlaytimeSeconds || top.PlayCount < 1 {
		t.Fatalf("top game=%+v overview playtime=%d", top, overview.PlaytimeSeconds)
	}
	if len(overview.RecentAudit) == 0 || len(overview.RecentAudit) > 8 {
		t.Fatalf("recentAudit len=%d", len(overview.RecentAudit))
	}

	// Overview endpoint only accepts GET.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/overview", []byte("{}"),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 405 {
		t.Fatalf("POST overview status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

func TestDisablingUserRevokesSessionsAndLaunchTickets(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hash, err := hashPassword("password123")
	if err != nil {
		t.Fatal(err)
	}
	u, err := env.store.CreateUser("victim", hash, "user")
	if err != nil {
		t.Fatal(err)
	}
	tok := "victim-session-token"
	if err := env.store.CreateSession(sha256hex(tok), u.ID, now()+3600, "127.0.0.1", "test"); err != nil {
		t.Fatal(err)
	}
	ticketHash := sha256hex("victim-ticket")
	if err := env.store.CreateLaunchTicket(ticketHash, u.ID, env.game.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	sessionCookie := &http.Cookie{Name: sessionCookie, Value: tok}
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	disable := env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+jsonNumber(u.ID), jsonBody(t, map[string]any{"disabled": true}), []*http.Cookie{env.cookie}, headers)
	if disable.StatusCode != 200 {
		t.Fatalf("disable status=%d body=%s", disable.StatusCode, readBody(t, disable))
	}
	disable.Body.Close()
	enable := env.request(http.MethodPatch, "localhost", "/api/v1/admin/users/"+jsonNumber(u.ID), jsonBody(t, map[string]any{"disabled": false}), []*http.Cookie{env.cookie}, headers)
	if enable.StatusCode != 200 {
		t.Fatalf("enable status=%d body=%s", enable.StatusCode, readBody(t, enable))
	}
	enable.Body.Close()
	me := env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{sessionCookie}, nil)
	if me.StatusCode != 401 {
		t.Fatalf("old session status=%d, want 401", me.StatusCode)
	}
	me.Body.Close()
	if _, _, err := env.store.ConsumeLaunchTicket(ticketHash, env.game.ID); err == nil {
		t.Fatal("old launch ticket still usable after disable/re-enable")
	}
}
