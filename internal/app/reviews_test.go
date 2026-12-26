package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func createUserViaAdmin(t *testing.T, env *testEnv, username, password, role string) User {
	t.Helper()
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": username, "password": password, "role": role}),
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"})
	defer res.Body.Close()
	if res.StatusCode != 201 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("create user %s status=%d body=%s", username, res.StatusCode, string(b))
	}
	var out struct {
		User User `json:"user"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("decode created user: %v", err)
	}
	return out.User
}

func loginAs(t *testing.T, env *testEnv, username, password string) *http.Cookie {
	t.Helper()
	res := env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": username, "password": password}), nil,
		map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"})
	if res.StatusCode != 200 {
		t.Fatalf("login %s status=%d body=%s", username, res.StatusCode, readBody(t, res))
	}
	c := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	if c == nil {
		t.Fatalf("login %s returned no session cookie", username)
	}
	return c
}

func TestGameReviewsAnnouncementsAndOverview(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	jsonHdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}

	decode := func(res *http.Response, v any) {
		t.Helper()
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(v); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}

	// Create a second (player) account and sign in as them.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345", "role": "user"}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create user status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var created struct {
		User User `json:"user"`
	}
	decode(res, &created)
	playerID := created.User.ID
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345"}), nil, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("player login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	playerCookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	if playerCookie == nil {
		t.Fatal("no player session cookie")
	}

	// Find the registered game ID.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{playerCookie}, nil)
	var list struct {
		Games []map[string]any `json:"games"`
	}
	decode(res, &list)
	if len(list.Games) != 1 {
		t.Fatalf("games len=%d", len(list.Games))
	}
	gid := int64(list.Games[0]["id"].(float64))
	if list.Games[0]["rating_count"].(float64) != 0 || list.Games[0]["rating_avg"].(float64) != 0 {
		t.Fatalf("unexpected initial rating fields: %v", list.Games[0])
	}

	// --- Reviews ---
	// Invalid ratings/comments are rejected.
	for _, body := range []map[string]any{
		{"rating": 0, "comment": "x"},
		{"rating": 6, "comment": "x"},
		{"rating": 4, "comment": strings.Repeat("好", 501)},
	} {
		res = env.request(http.MethodPost, "localhost", fmt.Sprintf("/api/v1/games/%d/review", gid),
			jsonBody(t, body), []*http.Cookie{playerCookie}, jsonHdr)
		if res.StatusCode != 400 {
			t.Fatalf("invalid review status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}

	// Create a review; whitespace is trimmed.
	res = env.request(http.MethodPost, "localhost", fmt.Sprintf("/api/v1/games/%d/review", gid),
		jsonBody(t, map[string]any{"rating": 5, "comment": "  很好玩  "}), []*http.Cookie{playerCookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("create review status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var reviewResp struct {
		Review      GameReview  `json:"review"`
		MyReview    *GameReview `json:"my_review"`
		RatingAvg   float64     `json:"rating_avg"`
		RatingCount int         `json:"rating_count"`
	}
	decode(res, &reviewResp)
	if reviewResp.Review.Rating != 5 || reviewResp.Review.Comment != "很好玩" || reviewResp.RatingCount != 1 || reviewResp.RatingAvg != 5 {
		t.Fatalf("unexpected review response: %+v", reviewResp)
	}

	// Updating replaces the rating without adding a second review.
	res = env.request(http.MethodPost, "localhost", fmt.Sprintf("/api/v1/games/%d/review", gid),
		jsonBody(t, map[string]any{"rating": 4, "comment": "还不错"}), []*http.Cookie{playerCookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("update review status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	decode(res, &reviewResp)
	if reviewResp.RatingAvg != 4 || reviewResp.RatingCount != 1 || reviewResp.Review.Comment != "还不错" {
		t.Fatalf("unexpected updated review: %+v", reviewResp)
	}

	// Game detail exposes aggregate, own review and the review list.
	res = env.request(http.MethodGet, "localhost", fmt.Sprintf("/api/v1/games/%d", gid), nil, []*http.Cookie{playerCookie}, nil)
	var detail struct {
		RatingAvg   float64      `json:"rating_avg"`
		RatingCount int          `json:"rating_count"`
		MyReview    *GameReview  `json:"my_review"`
		Reviews     []GameReview `json:"reviews"`
	}
	decode(res, &detail)
	if detail.RatingAvg != 4 || detail.RatingCount != 1 || detail.MyReview == nil || detail.MyReview.Rating != 4 {
		t.Fatalf("unexpected detail review fields: %+v", detail)
	}
	if len(detail.Reviews) != 1 || detail.Reviews[0].Username != "player1" {
		t.Fatalf("unexpected detail reviews: %+v", detail.Reviews)
	}

	// List endpoint returns reviews + aggregate.
	res = env.request(http.MethodGet, "localhost", fmt.Sprintf("/api/v1/games/%d/reviews", gid), nil, []*http.Cookie{playerCookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("reviews list status=%d", res.StatusCode)
	}
	var reviewsResp struct {
		Reviews     []GameReview `json:"reviews"`
		RatingAvg   float64      `json:"rating_avg"`
		RatingCount int          `json:"rating_count"`
	}
	decode(res, &reviewsResp)
	if len(reviewsResp.Reviews) != 1 || reviewsResp.RatingCount != 1 {
		t.Fatalf("unexpected reviews list: %+v", reviewsResp)
	}

	// Admin adds their own review; average becomes 3.5 with 2 reviews.
	res = env.request(http.MethodPost, "localhost", fmt.Sprintf("/api/v1/games/%d/review", gid),
		jsonBody(t, map[string]any{"rating": 3, "comment": "管理员评价"}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("admin review status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	decode(res, &reviewResp)
	if reviewResp.RatingAvg != 3.5 || reviewResp.RatingCount != 2 {
		t.Fatalf("unexpected combined rating: %+v", reviewResp)
	}

	// A regular user cannot delete someone else's review.
	res = env.request(http.MethodDelete, "localhost", fmt.Sprintf("/api/v1/games/%d/reviews/1", gid), nil,
		[]*http.Cookie{playerCookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 403 {
		t.Fatalf("player deleting admin review status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Admin deletes the player's review; it is recorded in the audit log.
	res = env.request(http.MethodDelete, "localhost", fmt.Sprintf("/api/v1/games/%d/reviews/%d", gid, playerID), nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("admin delete review status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	decode(res, &reviewResp)
	if reviewResp.RatingCount != 1 || reviewResp.RatingAvg != 3 {
		t.Fatalf("unexpected rating after admin delete: %+v", reviewResp)
	}
	// Deleting again is a 404.
	res = env.request(http.MethodDelete, "localhost", fmt.Sprintf("/api/v1/games/%d/reviews/%d", gid, playerID), nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("repeat delete status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Admin deletes their own review via the self endpoint.
	res = env.request(http.MethodDelete, "localhost", fmt.Sprintf("/api/v1/games/%d/review", gid), nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("admin self delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	decode(res, &reviewResp)
	if reviewResp.RatingCount != 0 || reviewResp.RatingAvg != 0 {
		t.Fatalf("unexpected rating after self delete: %+v", reviewResp)
	}

	// --- Announcements ---
	// Non-admins cannot access the admin list or create announcements.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/announcements", nil, []*http.Cookie{playerCookie}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("player admin announcements status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]string{"title": "t", "body": "b"}), []*http.Cookie{playerCookie}, jsonHdr)
	if res.StatusCode != 403 {
		t.Fatalf("player create announcement status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Validation errors.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]string{"title": "", "body": "b"}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 400 {
		t.Fatalf("empty title status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]string{"title": "t", "body": "b", "level": "bad"}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 400 {
		t.Fatalf("bad level status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Create an active announcement.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]any{"title": "维护通知", "body": "今晚维护", "level": "warning"}),
		[]*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 201 {
		t.Fatalf("create announcement status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var annResp struct {
		Announcement Announcement `json:"announcement"`
	}
	decode(res, &annResp)
	annID := annResp.Announcement.ID
	if !annResp.Announcement.Active || annResp.Announcement.Level != "warning" {
		t.Fatalf("unexpected announcement: %+v", annResp.Announcement)
	}

	// Players see active announcements.
	res = env.request(http.MethodGet, "localhost", "/api/v1/announcements", nil, []*http.Cookie{playerCookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("announcements list status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var pub struct {
		Announcements []Announcement `json:"announcements"`
	}
	decode(res, &pub)
	if len(pub.Announcements) != 1 || pub.Announcements[0].Title != "维护通知" {
		t.Fatalf("unexpected public announcements: %+v", pub.Announcements)
	}

	// Disabling hides it from players but keeps it in the admin list.
	res = env.request(http.MethodPatch, "localhost", fmt.Sprintf("/api/v1/admin/announcements/%d", annID),
		jsonBody(t, map[string]any{"active": false}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("disable announcement status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	decode(res, &annResp)
	if annResp.Announcement.Active || annResp.Announcement.Title != "维护通知" {
		t.Fatalf("unexpected disabled announcement: %+v", annResp.Announcement)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/announcements", nil, []*http.Cookie{playerCookie}, nil)
	decode(res, &pub)
	if len(pub.Announcements) != 0 {
		t.Fatalf("inactive announcement should be hidden: %+v", pub.Announcements)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/announcements", nil, []*http.Cookie{env.cookie}, nil)
	decode(res, &pub)
	if len(pub.Announcements) != 1 {
		t.Fatalf("admin should still see inactive announcement: %+v", pub.Announcements)
	}

	// Partial update keeps other fields, re-enables and updates the body.
	res = env.request(http.MethodPatch, "localhost", fmt.Sprintf("/api/v1/admin/announcements/%d", annID),
		jsonBody(t, map[string]any{"title": "维护完成", "active": true}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("update announcement status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	decode(res, &annResp)
	if !annResp.Announcement.Active || annResp.Announcement.Title != "维护完成" || annResp.Announcement.Body != "今晚维护" {
		t.Fatalf("unexpected updated announcement: %+v", annResp.Announcement)
	}

	// Delete once succeeds, then 404.
	res = env.request(http.MethodDelete, "localhost", fmt.Sprintf("/api/v1/admin/announcements/%d", annID), nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("delete announcement status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodDelete, "localhost", fmt.Sprintf("/api/v1/admin/announcements/%d", annID), nil,
		[]*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("repeat delete announcement status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Audit log contains review moderation and announcement actions.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/audit?limit=50", nil, []*http.Cookie{env.cookie}, nil)
	var audit struct {
		Logs []AuditLog `json:"logs"`
	}
	decode(res, &audit)
	actions := map[string]int{}
	for _, l := range audit.Logs {
		actions[l.Action]++
	}
	for _, want := range []string{"review_delete", "announcement_create", "announcement_update", "announcement_delete"} {
		if actions[want] == 0 {
			t.Fatalf("audit log missing %s: %+v", want, actions)
		}
	}

	// --- Admin overview ---
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, []*http.Cookie{playerCookie}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("player overview status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("overview status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var overview AdminOverview
	decode(res, &overview)
	if overview.Users != 2 || overview.Admins != 1 || overview.Games != 1 || overview.EnabledGames != 1 {
		t.Fatalf("unexpected overview counts: %+v", overview)
	}
	if overview.ActiveSessions == 0 || overview.ActiveRuntimeSessions != 0 {
		t.Fatalf("unexpected overview sessions: %+v", overview)
	}
	if overview.DBBytes <= 0 || len(overview.TopGames) != 1 || len(overview.RecentAudit) == 0 {
		t.Fatalf("unexpected overview extras: %+v", overview)
	}
	if overview.Announcements != 0 || overview.Reviews != 0 {
		t.Fatalf("unexpected overview content counts: %+v", overview)
	}
}

func TestGameReviewEdgeCasesAndAccess(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	jsonHdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}
	originOnly := map[string]string{"Origin": "http://localhost"}
	gid := jsonNumber(env.game.ID)
	gamePath := "/api/v1/games/" + gid

	player := createUserViaAdmin(t, env, "reviewer1", "pass12345", "user")
	pc := loginAs(t, env, "reviewer1", "pass12345")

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

	// Authentication / CSRF / method / JSON validation.
	expect("unauthenticated review", env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 5, "comment": "x"}), nil, jsonHdr), 401)
	expect("cross-origin review", env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 5, "comment": "x"}), []*http.Cookie{pc},
		map[string]string{"Origin": "http://evil.example", "Content-Type": "application/json"}), 403)
	expect("invalid json review", env.request(http.MethodPost, "localhost", gamePath+"/review",
		[]byte("{"), []*http.Cookie{pc}, jsonHdr), 400)
	expect("missing rating", env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"comment": "no stars"}), []*http.Cookie{pc}, jsonHdr), 400)
	expect("GET own review route", env.request(http.MethodGet, "localhost", gamePath+"/review",
		nil, []*http.Cookie{pc}, nil), 405)

	// Exactly 500 runes is accepted.
	maxComment := strings.Repeat("好", 500)
	res := env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 5, "comment": maxComment}), []*http.Cookie{pc}, jsonHdr)
	expect("500-rune comment", res, 200)

	// Updating preserves created_at and trims the new comment.
	oldCreated := now() - 100
	if _, err := env.store.db.Exec(`UPDATE game_reviews SET created_at=? WHERE game_id=? AND user_id=?`, oldCreated, env.game.ID, player.ID); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPut, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 4, "comment": "  更新  "}), []*http.Cookie{pc}, jsonHdr)
	expect("update own review (PUT)", res, 200)
	stored, err := env.store.GetUserReview(player.ID, env.game.ID)
	if err != nil || stored == nil {
		t.Fatalf("stored review: %v %v", stored, err)
	}
	if stored.CreatedAt != oldCreated || stored.UpdatedAt <= oldCreated {
		t.Fatalf("review timestamps: created=%d updated=%d old=%d", stored.CreatedAt, stored.UpdatedAt, oldCreated)
	}
	if stored.Rating != 4 || stored.Comment != "更新" {
		t.Fatalf("stored review content: %+v", stored)
	}

	// Listing supports limit while aggregate stats always cover all reviews.
	res = env.request(http.MethodGet, "localhost", gamePath+"/reviews?limit=1", nil, []*http.Cookie{pc}, nil)
	var listResp struct {
		Reviews     []GameReview `json:"reviews"`
		RatingAvg   float64      `json:"rating_avg"`
		RatingCount int          `json:"rating_count"`
	}
	decode(res, &listResp)
	if len(listResp.Reviews) != 1 || listResp.RatingCount != 1 || listResp.RatingAvg != 4 {
		t.Fatalf("limit=1 reviews response: %+v", listResp)
	}

	// Add two more reviews (admin + player2): 5, 4, 4 -> 4.33 average.
	expect("admin review", env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 5, "comment": "admin"}), []*http.Cookie{env.cookie}, jsonHdr), 200)
	player2 := createUserViaAdmin(t, env, "reviewer2", "pass12345", "user")
	pc2 := loginAs(t, env, "reviewer2", "pass12345")
	res = env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 4, "comment": "player2"}), []*http.Cookie{pc2}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("player2 review status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var statsResp struct {
		RatingAvg   float64 `json:"rating_avg"`
		RatingCount int     `json:"rating_count"`
	}
	decode(res, &statsResp)
	if statsResp.RatingAvg != 4.33 || statsResp.RatingCount != 3 {
		t.Fatalf("aggregate stats: %+v, want avg 4.33 count 3", statsResp)
	}

	// Invalid/negative limits fall back to the default and return all reviews.
	for _, q := range []string{"?limit=abc", "?limit=-5", "?limit=0"} {
		res = env.request(http.MethodGet, "localhost", gamePath+"/reviews"+q, nil, []*http.Cookie{pc}, nil)
		decode(res, &listResp)
		if len(listResp.Reviews) != 3 {
			t.Fatalf("reviews%s returned %d, want 3", q, len(listResp.Reviews))
		}
	}

	// Game list reflects the aggregate rating.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{pc}, nil)
	var gamesResp struct {
		Games []map[string]any `json:"games"`
	}
	decode(res, &gamesResp)
	if len(gamesResp.Games) != 1 || gamesResp.Games[0]["rating_count"].(float64) != 3 || gamesResp.Games[0]["rating_avg"].(float64) != 4.33 {
		t.Fatalf("list rating fields: %+v", gamesResp.Games)
	}

	// Unknown routes / bodies for moderation.
	expect("admin delete unknown player", env.request(http.MethodDelete, "localhost",
		gamePath+"/reviews/9999", nil, []*http.Cookie{env.cookie}, originOnly), 404)
	expect("admin delete on unknown game", env.request(http.MethodDelete, "localhost",
		"/api/v1/games/9999/reviews/"+jsonNumber(player.ID), nil, []*http.Cookie{env.cookie}, originOnly), 404)
	expect("GET admin review delete route", env.request(http.MethodGet, "localhost",
		gamePath+"/reviews/"+jsonNumber(player.ID), nil, []*http.Cookie{env.cookie}, nil), 405)
	expect("player review on unknown game", env.request(http.MethodPost, "localhost",
		"/api/v1/games/9999/review", jsonBody(t, map[string]any{"rating": 5}), []*http.Cookie{pc}, jsonHdr), 404)

	// Cross-origin delete of own review is rejected and the review remains.
	expect("cross-origin own delete", env.request(http.MethodDelete, "localhost", gamePath+"/review", nil,
		[]*http.Cookie{pc}, map[string]string{"Origin": "http://evil.example"}), 403)
	if r, _ := env.store.GetUserReview(player.ID, env.game.ID); r == nil {
		t.Fatal("review disappeared after rejected cross-origin delete")
	}

	// Disabled games are hidden from regular players but still manageable by admins.
	expect("disable game", env.request(http.MethodPatch, "localhost", gamePath,
		jsonBody(t, map[string]any{"enabled": false}), []*http.Cookie{env.cookie}, jsonHdr), 200)
	expect("player review on disabled game", env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 5, "comment": "hidden"}), []*http.Cookie{pc}, jsonHdr), 404)
	expect("player reviews on disabled game", env.request(http.MethodGet, "localhost", gamePath+"/reviews",
		nil, []*http.Cookie{pc}, nil), 404)
	expect("player detail on disabled game", env.request(http.MethodGet, "localhost", gamePath,
		nil, []*http.Cookie{pc}, nil), 404)
	expect("admin review on disabled game", env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 5, "comment": "admin still edits"}), []*http.Cookie{env.cookie}, jsonHdr), 200)
	expect("admin reviews on disabled game", env.request(http.MethodGet, "localhost", gamePath+"/reviews",
		nil, []*http.Cookie{env.cookie}, nil), 200)
	expect("re-enable game", env.request(http.MethodPatch, "localhost", gamePath,
		jsonBody(t, map[string]any{"enabled": true}), []*http.Cookie{env.cookie}, jsonHdr), 200)

	// Deleting a user cascades their review.
	player3 := createUserViaAdmin(t, env, "reviewer3", "pass12345", "user")
	pc3 := loginAs(t, env, "reviewer3", "pass12345")
	expect("player3 review", env.request(http.MethodPost, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 2, "comment": "temp"}), []*http.Cookie{pc3}, jsonHdr), 200)
	expect("delete player3", env.request(http.MethodDelete, "localhost", "/api/v1/admin/users/"+jsonNumber(player3.ID),
		nil, []*http.Cookie{env.cookie}, originOnly), 200)
	var remaining int
	if err := env.store.db.QueryRow(`SELECT COUNT(*) FROM game_reviews WHERE user_id=?`, player3.ID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("reviews remain after user delete: %d", remaining)
	}

	// Deleting a game moves it to the recycle bin and keeps its reviews until
	// it is permanently purged, which cascades all reviews.
	expect("delete game", env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+gid,
		nil, []*http.Cookie{env.cookie}, originOnly), 200)
	if err := env.store.db.QueryRow(`SELECT COUNT(*) FROM game_reviews WHERE game_id=?`, env.game.ID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining == 0 {
		t.Fatalf("reviews were removed before purge")
	}
	expect("purge game", env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/"+gid+"/purge",
		nil, []*http.Cookie{env.cookie}, originOnly), 200)
	if err := env.store.db.QueryRow(`SELECT COUNT(*) FROM game_reviews WHERE game_id=?`, env.game.ID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("reviews remain after game purge: %d", remaining)
	}
	_ = player2
	_ = pc2
}
