package app

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestGameProgressAndAchievements(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}
	gameURL := "/api/v1/games/" + jsonNumber(env.game.ID)

	// Default status is empty.
	res := env.request(http.MethodPut, "localhost", gameURL+"/progress", jsonBody(t, map[string]string{"status": "completed"}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("set progress status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var progress struct {
		Status          string `json:"status"`
		StatusUpdatedAt int64  `json:"status_updated_at"`
		CompletedAt     int64  `json:"completed_at"`
	}
	if err := json.NewDecoder(res.Body).Decode(&progress); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if progress.Status != "completed" || progress.StatusUpdatedAt == 0 || progress.CompletedAt == 0 {
		t.Fatalf("unexpected progress response: %+v", progress)
	}

	// Detail and card list include the status.
	res = env.request(http.MethodGet, "localhost", gameURL, nil, []*http.Cookie{env.cookie}, nil)
	var detail struct {
		Status          string `json:"status"`
		StatusUpdatedAt int64  `json:"status_updated_at"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if detail.Status != "completed" || detail.StatusUpdatedAt != progress.StatusUpdatedAt {
		t.Fatalf("detail status = %+v", detail)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{env.cookie}, nil)
	var list struct {
		Games []map[string]any `json:"games"`
	}
	_ = json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	if len(list.Games) != 1 || list.Games[0]["status"] != "completed" {
		t.Fatalf("game card status = %+v", list.Games)
	}

	// Invalid statuses are rejected; clearing works.
	res = env.request(http.MethodPut, "localhost", gameURL+"/progress", jsonBody(t, map[string]string{"status": "bogus"}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 400 {
		t.Fatalf("invalid status code=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPut, "localhost", gameURL+"/progress", jsonBody(t, map[string]string{"status": ""}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("clear status code=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Achievements evaluate from user statistics and persist unlock times.
	if _, err := env.store.db.Exec(`UPDATE user_games SET play_count=1, playtime_seconds=3600, status='completed', favorite=1 WHERE user_id=1 AND game_id=?`, env.game.ID); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/me/achievements", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("achievements status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var ach struct {
		Achievements []AchievementProgress `json:"achievements"`
		Unlocked     int                   `json:"unlocked"`
		Total        int                   `json:"total"`
	}
	if err := json.NewDecoder(res.Body).Decode(&ach); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(ach.Achievements) == 0 || ach.Total != len(ach.Achievements) {
		t.Fatalf("unexpected achievements payload: %+v", ach)
	}
	byID := map[string]AchievementProgress{}
	for _, a := range ach.Achievements {
		byID[a.ID] = a
	}
	for _, id := range []string{"first_play", "play_1h", "complete_1"} {
		if !byID[id].Unlocked || byID[id].UnlockedAt == 0 {
			t.Fatalf("achievement %s should be unlocked: %+v", id, byID[id])
		}
	}
	if byID["play_10h"].Unlocked || byID["complete_5"].Unlocked {
		t.Fatalf("high tier achievements should stay locked: %+v", byID)
	}

	// Second evaluation preserves the original unlock timestamp.
	firstAt := byID["first_play"].UnlockedAt
	list2, err := env.store.EvaluateAchievements(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list2 {
		if a.ID == "first_play" && a.UnlockedAt != firstAt {
			t.Fatalf("unlock time changed: %d -> %d", firstAt, a.UnlockedAt)
		}
	}
}
