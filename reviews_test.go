package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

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
