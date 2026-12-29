package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestUserProfileAndBio(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}

	// Update bio via self-service endpoint.
	res := env.request(http.MethodPatch, "localhost", "/api/v1/me/profile", jsonBody(t, map[string]string{"bio": "  喜欢 RPG Maker  "}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("update bio status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var updated struct {
		User User `json:"user"`
	}
	_ = json.NewDecoder(res.Body).Decode(&updated)
	res.Body.Close()
	if updated.User.Bio != "喜欢 RPG Maker" {
		t.Fatalf("bio = %q", updated.User.Bio)
	}

	// Bio length limit.
	long := strings.Repeat("啊", profileBioMaxRunes+1)
	res = env.request(http.MethodPatch, "localhost", "/api/v1/me/profile", jsonBody(t, map[string]string{"bio": long}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 400 {
		t.Fatalf("long bio status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Seed some game activity and a review.
	if _, err := env.store.db.Exec(`INSERT INTO user_games(user_id,game_id,play_count,playtime_seconds,status,favorite) VALUES(1,?,2,120,'completed',1)
		ON CONFLICT(user_id,game_id) DO UPDATE SET play_count=2, playtime_seconds=120, status='completed', favorite=1`, env.game.ID); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPut, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/review", jsonBody(t, map[string]any{"rating": 5, "comment": "很棒"}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("review status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Fetch own profile.
	res = env.request(http.MethodGet, "localhost", "/api/v1/users/1/profile", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("profile status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var profile UserProfile
	if err := json.NewDecoder(res.Body).Decode(&profile); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if profile.Username != "admin" || profile.Bio != "喜欢 RPG Maker" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	if profile.Stats.GamesPlayed != 1 || profile.Stats.GamesCompleted != 1 || profile.Stats.Favorites != 1 || profile.Stats.Reviews != 1 {
		t.Fatalf("unexpected profile stats: %+v", profile.Stats)
	}
	if profile.Stats.AchievementsUnlocked == 0 || len(profile.Achievements) == 0 {
		t.Fatalf("expected achievements: %+v", profile.Stats)
	}
	if len(profile.Games) != 1 || profile.Games[0].Status != "completed" || !profile.Games[0].Favorite {
		t.Fatalf("unexpected profile games: %+v", profile.Games)
	}
	if len(profile.Reviews) != 1 || profile.Reviews[0].GameName == "" || profile.Reviews[0].Rating != 5 {
		t.Fatalf("unexpected profile reviews: %+v", profile.Reviews)
	}

	// Access token cannot edit profile.
	tokenRes := env.request(http.MethodPost, "localhost", "/api/v1/me/tokens",
		jsonBody(t, map[string]any{"name": "writer", "scopes": []string{"write"}}), []*http.Cookie{env.cookie}, hdr)
	var tok struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokenRes.Body).Decode(&tok)
	tokenRes.Body.Close()
	res = env.request(http.MethodPatch, "localhost", "/api/v1/me/profile", jsonBody(t, map[string]string{"bio": "token"}), nil, map[string]string{
		"Authorization": "Bearer " + tok.Token, "Origin": "http://localhost", "Content-Type": "application/json",
	})
	if res.StatusCode != 403 {
		t.Fatalf("token profile update status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Another regular user cannot see a restricted game on the admin profile.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345", "role": "user"}),
		[]*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 201 {
		t.Fatalf("create player status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// Restrict the game to no regular users.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/access",
		jsonBody(t, map[string]any{"access_mode": "restricted", "user_ids": []int64{}, "group_ids": []int64{}}),
		[]*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("restrict game status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "player1", "password": "pass12345"}), nil, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("player login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	playerCookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/users/1/profile", nil, []*http.Cookie{playerCookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("other profile status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var other UserProfile
	_ = json.NewDecoder(res.Body).Decode(&other)
	res.Body.Close()
	if len(other.Games) != 0 || len(other.Reviews) != 0 {
		t.Fatalf("restricted game leaked in profile: games=%d reviews=%d", len(other.Games), len(other.Reviews))
	}
	if other.Username != "admin" || other.Bio == "" {
		t.Fatalf("basic profile fields missing: %+v", other)
	}
}

func TestUserDisplayNameUpdateAndProfile(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}
	res := env.request(http.MethodPatch, "localhost", "/api/v1/me/profile",
		jsonBody(t, map[string]string{"display_name": "  冒险者小明  "}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("update display name status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var updated struct {
		User User `json:"user"`
	}
	_ = json.NewDecoder(res.Body).Decode(&updated)
	res.Body.Close()
	if updated.User.DisplayName != "冒险者小明" {
		t.Fatalf("display_name = %q", updated.User.DisplayName)
	}
	long := strings.Repeat("啊", displayNameMaxRunes+1)
	res = env.request(http.MethodPatch, "localhost", "/api/v1/me/profile",
		jsonBody(t, map[string]string{"display_name": long}), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 400 {
		t.Fatalf("long display name status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/users/1/profile", nil, []*http.Cookie{env.cookie}, nil)
	var profile UserProfile
	_ = json.NewDecoder(res.Body).Decode(&profile)
	res.Body.Close()
	if profile.DisplayName != "冒险者小明" {
		t.Fatalf("profile display_name = %q", profile.DisplayName)
	}
}
