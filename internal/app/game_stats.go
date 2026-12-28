package app

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
)

// GameDailyPlaytime is one day of aggregated playtime for a game.
type GameDailyPlaytime struct {
	Day     string `json:"day"`
	Seconds int64  `json:"seconds"`
}

// GameAdminStats aggregates per-game operational statistics for the admin
// game detail page.
type GameAdminStats struct {
	GameID             int64               `json:"game_id"`
	Players            int                 `json:"players"`
	Favorites          int                 `json:"favorites"`
	PlayCount          int64               `json:"play_count"`
	PlaytimeSeconds    int64               `json:"playtime_seconds"`
	SaveCount          int64               `json:"save_count"`
	SaveBytes          int64               `json:"save_bytes"`
	RevisionCount      int64               `json:"revision_count"`
	RevisionBytes      int64               `json:"revision_bytes"`
	SnapshotCount      int64               `json:"snapshot_count"`
	SnapshotBytes      int64               `json:"snapshot_bytes"`
	RatingAvg          float64             `json:"rating_avg"`
	RatingCount        int                 `json:"rating_count"`
	RatingDistribution [5]int64            `json:"rating_distribution"`
	ContentVersions    int                 `json:"content_versions"`
	StorageEntries     int64               `json:"storage_entries"`
	StorageBytes       int64               `json:"storage_bytes"`
	Health             *GameHealth         `json:"health"`
	DailyPlaytime      []GameDailyPlaytime `json:"daily_playtime"`
}

func (s *Store) GameAdminStats(gameID int64) (GameAdminStats, error) {
	out := GameAdminStats{GameID: gameID, DailyPlaytime: []GameDailyPlaytime{}}
	var avg sql.NullFloat64
	var fav int
	if err := s.rdb().QueryRow(`
		SELECT
			(SELECT COUNT(*) FROM user_games WHERE game_id=? AND (play_count>0 OR playtime_seconds>0 OR favorite<>0)),
			(SELECT COUNT(*) FROM user_games WHERE game_id=? AND favorite<>0),
			(SELECT COALESCE(SUM(play_count),0) FROM user_games WHERE game_id=?),
			(SELECT COALESCE(SUM(playtime_seconds),0) FROM user_games WHERE game_id=?),
			(SELECT COUNT(*) FROM save_files WHERE game_id=? AND deleted_at IS NULL),
			(SELECT COALESCE(SUM(size),0) FROM save_files WHERE game_id=? AND deleted_at IS NULL),
			(SELECT COUNT(*) FROM save_revisions sr JOIN save_files sf ON sf.id=sr.save_file_id WHERE sf.game_id=?),
			(SELECT COALESCE(SUM(sr.size),0) FROM save_revisions sr JOIN save_files sf ON sf.id=sr.save_file_id WHERE sf.game_id=?),
			(SELECT COUNT(*) FROM save_snapshots WHERE game_id=?),
			(SELECT COALESCE(SUM(total_size),0) FROM save_snapshots WHERE game_id=?),
			(SELECT AVG(CAST(rating AS REAL)) FROM game_reviews WHERE game_id=?),
			(SELECT COUNT(*) FROM game_reviews WHERE game_id=?),
			(SELECT COUNT(*) FROM game_content_versions WHERE game_id=?),
			(SELECT COUNT(*) FROM game_storage WHERE game_id=?),
			(SELECT COALESCE(SUM(`+s.storageValueBytesExpr()+`),0) FROM game_storage WHERE game_id=?),
			(SELECT COUNT(*) FROM user_games WHERE game_id=? AND favorite<>0)
	`, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID, gameID).Scan(
		&out.Players, &out.Favorites, &out.PlayCount, &out.PlaytimeSeconds,
		&out.SaveCount, &out.SaveBytes, &out.RevisionCount, &out.RevisionBytes,
		&out.SnapshotCount, &out.SnapshotBytes, &avg, &out.RatingCount,
		&out.ContentVersions, &out.StorageEntries, &out.StorageBytes, &fav,
	); err != nil {
		return out, err
	}
	if avg.Valid {
		out.RatingAvg = roundRating(avg.Float64)
	}
	_ = fav
	if h, ok, err := s.GetGameHealth(gameID); err == nil && ok {
		out.Health = &h
	}
	if rows, err := s.rdb().Query(`SELECT rating, COUNT(*) FROM game_reviews WHERE game_id=? GROUP BY rating`, gameID); err == nil {
		for rows.Next() {
			var rating int
			var cnt int64
			if err := rows.Scan(&rating, &cnt); err == nil && rating >= 1 && rating <= 5 {
				out.RatingDistribution[rating-1] = cnt
			}
		}
		rows.Close()
	}
	cutoff := time.Now().AddDate(0, 0, -29).Format("2006-01-02")
	rows, err := s.rdb().Query(`SELECT day, COALESCE(SUM(seconds),0) FROM playtime_daily WHERE game_id=? AND day>=? GROUP BY day ORDER BY day`, gameID, cutoff)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var d GameDailyPlaytime
			if err := rows.Scan(&d.Day, &d.Seconds); err == nil {
				out.DailyPlaytime = append(out.DailyPlaytime, d)
			}
		}
	}
	return out, nil
}

func (a *App) handleAdminGameStats(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	if _, err := a.store.GetGame(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, 404, "游戏不存在")
			return
		}
		writeError(w, 404, "游戏不存在")
		return
	}
	stats, err := a.store.GameAdminStats(id)
	if err != nil {
		writeError(w, 500, "读取游戏统计失败")
		return
	}
	writeJSON(w, 200, stats)
}
