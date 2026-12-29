package app

import (
	"database/sql"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	reviewCommentMaxRunes = 500
	reviewListDefault     = 50
	reviewListMax         = 100
)

// GameReview is a player's rating and optional comment for a game. Each user
// has at most one review per game; posting again updates it.
type GameReview struct {
	GameID      int64  `json:"game_id"`
	UserID      int64  `json:"user_id"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Rating      int    `json:"rating"`
	Comment     string `json:"comment"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// GameRatingStats is the aggregate rating shown on library cards/details.
type GameRatingStats struct {
	Average float64 `json:"average"`
	Count   int     `json:"count"`
}

func roundRating(v float64) float64 {
	return math.Round(v*100) / 100
}

// MapGameRatings returns average rating and review count per game.
func (s *Store) MapGameRatings() (map[int64]GameRatingStats, error) {
	rows, err := s.rdb().Query(`SELECT game_id, AVG(CAST(rating AS REAL)), COUNT(*) FROM game_reviews GROUP BY game_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]GameRatingStats{}
	for rows.Next() {
		var gid int64
		var avg float64
		var cnt int
		if err := rows.Scan(&gid, &avg, &cnt); err != nil {
			return nil, err
		}
		out[gid] = GameRatingStats{Average: roundRating(avg), Count: cnt}
	}
	return out, rows.Err()
}

func (s *Store) GetGameRatingStats(gameID int64) (GameRatingStats, error) {
	var stats GameRatingStats
	var avg sql.NullFloat64
	err := s.rdb().QueryRow(`SELECT AVG(CAST(rating AS REAL)), COUNT(*) FROM game_reviews WHERE game_id=?`, gameID).Scan(&avg, &stats.Count)
	if err != nil {
		return stats, err
	}
	if avg.Valid {
		stats.Average = roundRating(avg.Float64)
	}
	return stats, nil
}

// GetUserReview returns the user's review for a game, or (nil, nil) when none exists.
func (s *Store) GetUserReview(userID, gameID int64) (*GameReview, error) {
	var r GameReview
	err := s.rdb().QueryRow(`
		SELECT r.game_id, r.user_id, COALESCE(u.username,''), COALESCE(u.display_name,''), r.rating, r.comment, r.created_at, r.updated_at
		FROM game_reviews r LEFT JOIN users u ON u.id=r.user_id
		WHERE r.user_id=? AND r.game_id=?`, userID, gameID).
		Scan(&r.GameID, &r.UserID, &r.Username, &r.DisplayName, &r.Rating, &r.Comment, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) ListGameReviews(gameID int64, limit int) ([]GameReview, error) {
	if limit <= 0 {
		limit = reviewListDefault
	}
	if limit > reviewListMax {
		limit = reviewListMax
	}
	rows, err := s.rdb().Query(`
		SELECT r.game_id, r.user_id, COALESCE(u.username,''), COALESCE(u.display_name,''), r.rating, r.comment, r.created_at, r.updated_at
		FROM game_reviews r LEFT JOIN users u ON u.id=r.user_id
		WHERE r.game_id=?
		ORDER BY r.updated_at DESC, r.user_id ASC LIMIT ?`, gameID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameReview{}
	for rows.Next() {
		var r GameReview
		if err := rows.Scan(&r.GameID, &r.UserID, &r.Username, &r.DisplayName, &r.Rating, &r.Comment, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpsertGameReview(userID, gameID int64, rating int, comment string) error {
	ts := now()
	_, err := s.db.Exec(`
		INSERT INTO game_reviews(game_id,user_id,rating,comment,created_at,updated_at)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(game_id,user_id) DO UPDATE SET
			rating=excluded.rating, comment=excluded.comment, updated_at=excluded.updated_at`,
		gameID, userID, rating, comment, ts, ts)
	if err == nil {
		s.bumpGameDetailCache(gameID)
	}
	return err
}

func (s *Store) DeleteGameReview(gameID, userID int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM game_reviews WHERE game_id=? AND user_id=?`, gameID, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.bumpGameDetailCache(gameID)
	}
	return n > 0, nil
}

func reviewValidation(rating int, comment string) (string, string) {
	comment = strings.TrimSpace(comment)
	if rating < 1 || rating > 5 {
		return "", "评分需为 1-5 星"
	}
	if utf8.RuneCountInString(comment) > reviewCommentMaxRunes {
		return "", "评价内容不能超过 500 个字符"
	}
	return comment, ""
}

// handleGameReview handles POST/PUT/DELETE /api/v1/games/{id}/review for the
// caller's own review.
func (a *App) handleGameReview(w http.ResponseWriter, r *http.Request, gameID int64) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodDelete {
		writeError(w, 405, "method not allowed")
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	if _, ok := a.gameAccess(w, r, u, gameID); !ok {
		return
	}
	if r.Method == http.MethodDelete {
		if _, err := a.store.DeleteGameReview(gameID, u.ID); err != nil {
			writeError(w, 500, "删除评价失败")
			return
		}
		stats, _ := a.store.GetGameRatingStats(gameID)
		writeJSON(w, 200, map[string]any{"deleted": true, "rating_avg": stats.Average, "rating_count": stats.Count})
		return
	}
	var req struct {
		Rating  int    `json:"rating"`
		Comment string `json:"comment"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	comment, msg := reviewValidation(req.Rating, req.Comment)
	if msg != "" {
		writeError(w, 400, msg)
		return
	}
	if err := a.store.UpsertGameReview(u.ID, gameID, req.Rating, comment); err != nil {
		writeError(w, 500, "保存评价失败")
		return
	}
	review, err := a.store.GetUserReview(u.ID, gameID)
	if err != nil || review == nil {
		writeError(w, 500, "保存评价失败")
		return
	}
	stats, _ := a.store.GetGameRatingStats(gameID)
	writeJSON(w, 200, map[string]any{
		"review": review, "my_review": review,
		"rating_avg": stats.Average, "rating_count": stats.Count,
	})
}

// handleGameReviews serves GET /api/v1/games/{id}/reviews and the admin-only
// DELETE /api/v1/games/{id}/reviews/{userId}.
func (a *App) handleGameReviews(w http.ResponseWriter, r *http.Request, gameID int64, parts []string) {
	if len(parts) >= 1 {
		admin, ok := a.requireAdmin(w, r)
		if !ok {
			return
		}
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !a.mutationAllowed(w, r) {
			return
		}
		targetID, ok := parseID(parts[0])
		if !ok {
			writeError(w, 400, "无效的用户 ID")
			return
		}
		g, err := a.store.GetGame(gameID)
		if err != nil {
			writeError(w, 404, "游戏不存在")
			return
		}
		target, _ := a.store.GetUser(targetID)
		deleted, err := a.store.DeleteGameReview(gameID, targetID)
		if err != nil {
			writeError(w, 500, "删除评价失败")
			return
		}
		if !deleted {
			writeError(w, 404, "评价不存在")
			return
		}
		name := target.Username
		if name == "" {
			name = strconv.FormatInt(targetID, 10)
		}
		a.audit(r, &admin, "", "review_delete", "删除评价："+g.Name+" / 用户 "+name)
		stats, _ := a.store.GetGameRatingStats(gameID)
		writeJSON(w, 200, map[string]any{"ok": true, "rating_avg": stats.Average, "rating_count": stats.Count})
		return
	}
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	if _, ok := a.gameAccess(w, r, u, gameID); !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	reviews, err := a.store.ListGameReviews(gameID, limit)
	if err != nil {
		writeError(w, 500, "读取评价失败")
		return
	}
	stats, err := a.store.GetGameRatingStats(gameID)
	if err != nil {
		writeError(w, 500, "读取评价失败")
		return
	}
	myReview, _ := a.store.GetUserReview(u.ID, gameID)
	writeJSON(w, 200, map[string]any{
		"reviews": reviews, "rating_avg": stats.Average, "rating_count": stats.Count,
		"my_review": myReview,
	})
}
