package app

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"
)

const profileBioMaxRunes = 500

type ProfileStats struct {
	TotalPlaytimeSeconds int64 `json:"total_playtime_seconds"`
	GamesPlayed          int64 `json:"games_played"`
	GamesCompleted       int64 `json:"games_completed"`
	Favorites            int64 `json:"favorites"`
	Reviews              int64 `json:"reviews"`
	Snapshots            int64 `json:"snapshots"`
	AchievementsUnlocked int   `json:"achievements_unlocked"`
	AchievementsTotal    int   `json:"achievements_total"`
}

type ProfileGame struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Engine          string `json:"engine"`
	Status          string `json:"status"`
	StatusUpdatedAt int64  `json:"status_updated_at,omitempty"`
	Favorite        bool   `json:"favorite"`
	PlaytimeSeconds int64  `json:"playtime_seconds"`
	PlayCount       int    `json:"play_count"`
	LastPlayedAt    *int64 `json:"last_played_at,omitempty"`
	HasIcon         bool   `json:"has_icon"`
	Enabled         bool   `json:"enabled"`
}

type ProfileReview struct {
	GameID    int64  `json:"game_id"`
	GameName  string `json:"game_name"`
	Rating    int    `json:"rating"`
	Comment   string `json:"comment"`
	UpdatedAt int64  `json:"updated_at"`
}

type UserProfile struct {
	ID              int64                 `json:"id"`
	Username        string                `json:"username"`
	DisplayName     string                `json:"display_name,omitempty"`
	Role            string                `json:"role"`
	Bio             string                `json:"bio"`
	AvatarUpdatedAt int64                 `json:"avatar_updated_at,omitempty"`
	CreatedAt       int64                 `json:"created_at"`
	Stats           ProfileStats          `json:"stats"`
	Achievements    []AchievementProgress `json:"achievements"`
	Games           []ProfileGame         `json:"games"`
	Reviews         []ProfileReview       `json:"reviews"`
}

// BuildUserProfile assembles the public profile data of one user.
func (s *Store) BuildUserProfile(userID int64) (UserProfile, error) {
	var p UserProfile
	err := s.rdb().QueryRow(`SELECT id,username,display_name,role,bio,avatar_updated_at,created_at FROM users WHERE id=?`, userID).
		Scan(&p.ID, &p.Username, &p.DisplayName, &p.Role, &p.Bio, &p.AvatarUpdatedAt, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errNotFound
	}
	if err != nil {
		return p, err
	}
	if err := s.rdb().QueryRow(`SELECT
		COALESCE(SUM(playtime_seconds),0),
		COALESCE(SUM(CASE WHEN play_count>0 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='completed' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN favorite=1 THEN 1 ELSE 0 END),0)
		FROM user_games WHERE user_id=?`, userID).
		Scan(&p.Stats.TotalPlaytimeSeconds, &p.Stats.GamesPlayed, &p.Stats.GamesCompleted, &p.Stats.Favorites); err != nil {
		return p, err
	}
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM game_reviews WHERE user_id=?`, userID).Scan(&p.Stats.Reviews); err != nil {
		return p, err
	}
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM save_snapshots WHERE user_id=?`, userID).Scan(&p.Stats.Snapshots); err != nil {
		return p, err
	}
	achievements, err := s.EvaluateAchievements(userID)
	if err != nil {
		return p, err
	}
	p.Achievements = achievements
	p.Stats.AchievementsTotal = len(achievements)
	for _, a := range achievements {
		if a.Unlocked {
			p.Stats.AchievementsUnlocked++
		}
	}

	rows, err := s.rdb().Query(`SELECT g.id,g.name,g.engine,g.enabled,ug.status,ug.status_updated_at,ug.favorite,
		ug.playtime_seconds,ug.play_count,ug.last_played_at,
		CASE WHEN g.icon_path<>'' OR c.game_id IS NOT NULL THEN 1 ELSE 0 END
		FROM user_games ug
		JOIN games g ON g.id=ug.game_id
		LEFT JOIN game_covers c ON c.game_id=g.id
		WHERE ug.user_id=? AND g.deleted_at=0
		  AND (ug.playtime_seconds>0 OR ug.play_count>0 OR ug.last_played_at IS NOT NULL OR ug.status<>'' OR ug.favorite=1)
		ORDER BY ug.status='completed' DESC, COALESCE(ug.last_played_at,0) DESC, ug.playtime_seconds DESC
		LIMIT 100`, userID)
	if err != nil {
		return p, err
	}
	p.Games = []ProfileGame{}
	for rows.Next() {
		var g ProfileGame
		var enabled, favorite, hasIcon int
		var lastPlayed sql.NullInt64
		if err := rows.Scan(&g.ID, &g.Name, &g.Engine, &enabled, &g.Status, &g.StatusUpdatedAt, &favorite,
			&g.PlaytimeSeconds, &g.PlayCount, &lastPlayed, &hasIcon); err != nil {
			rows.Close()
			return p, err
		}
		g.Enabled = enabled != 0
		g.Favorite = favorite != 0
		g.HasIcon = hasIcon != 0
		if lastPlayed.Valid {
			v := lastPlayed.Int64
			g.LastPlayedAt = &v
		}
		p.Games = append(p.Games, g)
	}
	if err := rows.Close(); err != nil {
		return p, err
	}
	if err := rows.Err(); err != nil {
		return p, err
	}

	rrows, err := s.rdb().Query(`SELECT r.game_id,g.name,r.rating,r.comment,r.updated_at
		FROM game_reviews r JOIN games g ON g.id=r.game_id
		WHERE r.user_id=? AND g.deleted_at=0
		ORDER BY r.updated_at DESC LIMIT 50`, userID)
	if err != nil {
		return p, err
	}
	defer rrows.Close()
	p.Reviews = []ProfileReview{}
	for rrows.Next() {
		var r ProfileReview
		if err := rrows.Scan(&r.GameID, &r.GameName, &r.Rating, &r.Comment, &r.UpdatedAt); err != nil {
			return p, err
		}
		p.Reviews = append(p.Reviews, r)
	}
	return p, rrows.Err()
}

func (a *App) handleMeProfile(w http.ResponseWriter, r *http.Request) {
	if _, viaToken := patAuthFromRequest(r); viaToken {
		writeError(w, 403, "该接口不支持使用访问令牌")
		return
	}
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]any{"user": u})
		return
	}
	if r.Method != http.MethodPatch && r.Method != http.MethodPost && r.Method != http.MethodPut {
		writeError(w, 405, "method not allowed")
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	var req struct {
		Bio         *string `json:"bio"`
		DisplayName *string `json:"display_name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if req.Bio != nil {
		bio := strings.TrimSpace(*req.Bio)
		if utf8.RuneCountInString(bio) > profileBioMaxRunes {
			writeError(w, 400, "个人简介不能超过 500 个字符")
			return
		}
		if err := a.store.UpdateUserBio(u.ID, bio); err != nil {
			writeError(w, 500, "保存个人简介失败")
			return
		}
		u.Bio = bio
	}
	if req.DisplayName != nil {
		name, msg := normalizeDisplayName(*req.DisplayName)
		if msg != "" {
			writeError(w, 400, msg)
			return
		}
		if err := a.store.UpdateUserDisplayName(u.ID, name); err != nil {
			writeError(w, 500, "保存显示名称失败")
			return
		}
		u.DisplayName = name
	}
	a.audit(r, &u, "", "profile_update", "更新个人资料")
	writeJSON(w, 200, map[string]any{"user": u})
}

// userCanSeeGame reports whether viewer may see a game in another user's profile.
func (a *App) userCanSeeGame(viewer User, gameID int64) bool {
	if viewer.Role == "admin" {
		return true
	}
	g, err := a.store.GetGame(gameID)
	if err != nil || !g.Enabled || !gameAvailableNow(g, now()) {
		return false
	}
	if g.AccessMode == gameAccessRestricted {
		allowed, err := a.store.CanUserAccessGame(viewer.ID, gameID)
		return err == nil && allowed
	}
	return true
}

func (a *App) handleUserProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	viewer, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/users/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 2 && parts[1] == "avatar" {
		a.handleUserAvatar(w, r, viewer, parts)
		return
	}
	if len(parts) != 2 || parts[1] != "profile" {
		writeError(w, 404, "not found")
		return
	}
	id, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的用户 ID")
		return
	}
	target, err := a.store.GetUser(id)
	if err != nil {
		writeError(w, 404, "用户不存在")
		return
	}
	if target.Disabled && viewer.ID != target.ID && viewer.Role != "admin" {
		writeError(w, 404, "用户不存在")
		return
	}
	profile, err := a.store.BuildUserProfile(id)
	if err != nil {
		writeError(w, 500, "读取用户资料失败")
		return
	}
	if viewer.Role != "admin" && viewer.ID != target.ID {
		games := make([]ProfileGame, 0, len(profile.Games))
		for _, g := range profile.Games {
			if a.userCanSeeGame(viewer, g.ID) {
				games = append(games, g)
			}
		}
		profile.Games = games
		reviews := make([]ProfileReview, 0, len(profile.Reviews))
		for _, rv := range profile.Reviews {
			if a.userCanSeeGame(viewer, rv.GameID) {
				reviews = append(reviews, rv)
			}
		}
		profile.Reviews = reviews
	}
	writeJSON(w, 200, profile)
}
