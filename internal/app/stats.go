package app

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RecordPlayHeartbeat extends the runtime session and credits active playtime
// based on the gap since the previous heartbeat, capped at maxDelta seconds.
// idleSeconds is time the page spent hidden/backgrounded and is subtracted
// from the credited delta.
func (s *Store) RecordPlayHeartbeat(tokenHash string, gameID int64, ttl time.Duration, maxDelta, idleSeconds int64) (int64, error) {
	// Resolve the owning user first so the transaction can take that user's
	// advisory lock before reading the previous heartbeat timestamp.
	var sessionUserID int64
	err := s.rdb().QueryRow(`SELECT user_id FROM runtime_sessions WHERE token_hash=? AND game_id=?`, tokenHash, gameID).Scan(&sessionUserID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNotFound
	}
	if err != nil {
		return 0, err
	}
	var result int64
	err = s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, sessionUserID); err != nil {
			return err
		}
		var userID, expires, lastHB int64
		var disabled int
		err = tx.QueryRow(`SELECT rs.user_id, rs.expires_at, rs.last_heartbeat_at, u.disabled
			FROM runtime_sessions rs JOIN users u ON u.id=rs.user_id
			WHERE rs.token_hash=? AND rs.game_id=?`, tokenHash, gameID).Scan(&userID, &expires, &lastHB, &disabled)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		ts := now()
		if expires < ts || disabled != 0 {
			return errNotFound
		}
		var added int64
		if lastHB > 0 && ts > lastHB {
			added = ts - lastHB
			if added > maxDelta {
				added = maxDelta
			}
			if idleSeconds > 0 {
				added -= idleSeconds
				if added < 0 {
					added = 0
				}
			}
		}
		if added > 0 {
			day := time.Unix(ts, 0).Format("2006-01-02")
			if _, err := tx.Exec(`INSERT INTO playtime_daily(user_id,game_id,day,seconds) VALUES(?,?,?,?)
				ON CONFLICT(user_id,game_id,day) DO UPDATE SET seconds=playtime_daily.seconds+excluded.seconds`,
				userID, gameID, day, added); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO user_games(user_id,game_id,last_played_at,play_count,playtime_seconds) VALUES(?,?,?,0,?)
				ON CONFLICT(user_id,game_id) DO UPDATE SET playtime_seconds=user_games.playtime_seconds+excluded.playtime_seconds`,
				userID, gameID, ts, added); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE runtime_sessions SET expires_at=?, last_seen_at=?, last_heartbeat_at=? WHERE token_hash=?`,
			ts+int64(ttl.Seconds()), ts, ts, tokenHash); err != nil {
			return err
		}
		result = added
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.runtimeMu.Lock()
	key := runtimeSessionCacheKey{tokenHash: tokenHash, gameID: gameID}
	if entry, ok := s.runtimeCache[key]; ok {
		entry.expires = now() + int64(ttl.Seconds())
		s.runtimeCache[key] = entry
	}
	s.runtimeMu.Unlock()
	return result, nil
}

type PlaytimeDay struct {
	Day     string `json:"day"`
	Seconds int64  `json:"seconds"`
}

type GamePlaytime struct {
	GameID       int64  `json:"game_id"`
	Name         string `json:"name"`
	Engine       string `json:"engine"`
	Seconds      int64  `json:"seconds"`
	LastPlayedAt *int64 `json:"last_played_at"`
	PlayCount    int    `json:"play_count"`
}

type UserPlaytime struct {
	UserID    int64  `json:"user_id"`
	Username  string `json:"username"`
	Seconds   int64  `json:"seconds"`
	PlayCount int    `json:"play_count"`
}

type PlaytimeReport struct {
	Days         int                   `json:"days"`
	TotalSeconds int64                 `json:"total_seconds"`
	TodaySeconds int64                 `json:"today_seconds"`
	Daily        []PlaytimeDay         `json:"daily"`
	Games        []GamePlaytime        `json:"games"`
	Users        []UserPlaytime        `json:"users,omitempty"`
	Achievements []AchievementProgress `json:"achievements,omitempty"`
}

func clampDays(days int) int {
	if days <= 0 {
		return 30
	}
	if days > 365 {
		return 365
	}
	return days
}

func daySequence(days int) []string {
	nowT := time.Now()
	out := make([]string, 0, days)
	for i := days - 1; i >= 0; i-- {
		out = append(out, nowT.AddDate(0, 0, -i).Format("2006-01-02"))
	}
	return out
}

func fillDaily(days int, values map[string]int64) []PlaytimeDay {
	seq := daySequence(days)
	out := make([]PlaytimeDay, 0, len(seq))
	for _, d := range seq {
		out = append(out, PlaytimeDay{Day: d, Seconds: values[d]})
	}
	return out
}

// UserPlaytimeReport aggregates a single user's playtime for the last N days.
func (s *Store) UserPlaytimeReport(userID int64, days int) (PlaytimeReport, error) {
	days = clampDays(days)
	rep := PlaytimeReport{Days: days, Daily: []PlaytimeDay{}, Games: []GamePlaytime{}}
	today := time.Now().Format("2006-01-02")

	if err := s.rdb().QueryRow(`SELECT COALESCE(SUM(playtime_seconds),0) FROM user_games WHERE user_id=?`, userID).Scan(&rep.TotalSeconds); err != nil {
		return rep, err
	}
	_ = s.rdb().QueryRow(`SELECT COALESCE(SUM(seconds),0) FROM playtime_daily WHERE user_id=? AND day=?`, userID, today).Scan(&rep.TodaySeconds)

	start := time.Now().AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	rows, err := s.rdb().Query(`SELECT day, COALESCE(SUM(seconds),0) FROM playtime_daily
		WHERE user_id=? AND day>=? AND day<=? GROUP BY day`, userID, start, today)
	if err != nil {
		return rep, err
	}
	byDay := map[string]int64{}
	for rows.Next() {
		var day string
		var sec int64
		if err := rows.Scan(&day, &sec); err != nil {
			rows.Close()
			return rep, err
		}
		byDay[day] = sec
	}
	if err := rows.Close(); err != nil {
		return rep, err
	}
	rep.Daily = fillDaily(days, byDay)

	grows, err := s.rdb().Query(`SELECT ug.game_id, g.name, g.engine, ug.playtime_seconds, ug.last_played_at, ug.play_count
		FROM user_games ug JOIN games g ON g.id=ug.game_id
		WHERE ug.user_id=? AND (ug.playtime_seconds>0 OR ug.last_played_at IS NOT NULL)
		ORDER BY ug.playtime_seconds DESC, ug.last_played_at DESC LIMIT 100`, userID)
	if err != nil {
		return rep, err
	}
	defer grows.Close()
	for grows.Next() {
		var g GamePlaytime
		var lp sql.NullInt64
		if err := grows.Scan(&g.GameID, &g.Name, &g.Engine, &g.Seconds, &lp, &g.PlayCount); err != nil {
			return rep, err
		}
		if lp.Valid {
			v := lp.Int64
			g.LastPlayedAt = &v
		}
		rep.Games = append(rep.Games, g)
	}
	return rep, grows.Err()
}

// GlobalPlaytimeReport aggregates playtime across all users and games.
func (s *Store) GlobalPlaytimeReport(days int) (PlaytimeReport, error) {
	days = clampDays(days)
	rep := PlaytimeReport{Days: days, Daily: []PlaytimeDay{}, Games: []GamePlaytime{}, Users: []UserPlaytime{}}
	today := time.Now().Format("2006-01-02")

	if err := s.rdb().QueryRow(`SELECT COALESCE(SUM(playtime_seconds),0) FROM user_games`).Scan(&rep.TotalSeconds); err != nil {
		return rep, err
	}
	_ = s.rdb().QueryRow(`SELECT COALESCE(SUM(seconds),0) FROM playtime_daily WHERE day=?`, today).Scan(&rep.TodaySeconds)

	start := time.Now().AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	rows, err := s.rdb().Query(`SELECT day, COALESCE(SUM(seconds),0) FROM playtime_daily
		WHERE day>=? AND day<=? GROUP BY day`, start, today)
	if err != nil {
		return rep, err
	}
	byDay := map[string]int64{}
	for rows.Next() {
		var day string
		var sec int64
		if err := rows.Scan(&day, &sec); err != nil {
			rows.Close()
			return rep, err
		}
		byDay[day] = sec
	}
	if err := rows.Close(); err != nil {
		return rep, err
	}
	rep.Daily = fillDaily(days, byDay)

	grows, err := s.rdb().Query(`SELECT g.id, g.name, g.engine, COALESCE(SUM(ug.playtime_seconds),0) AS secs,
			MAX(ug.last_played_at), COALESCE(SUM(ug.play_count),0)
		FROM games g LEFT JOIN user_games ug ON ug.game_id=g.id
		GROUP BY g.id HAVING COALESCE(SUM(ug.playtime_seconds),0)>0 OR MAX(ug.last_played_at) IS NOT NULL
		ORDER BY secs DESC, MAX(ug.last_played_at) DESC LIMIT 100`)
	if err != nil {
		return rep, err
	}
	for grows.Next() {
		var g GamePlaytime
		var lp sql.NullInt64
		if err := grows.Scan(&g.GameID, &g.Name, &g.Engine, &g.Seconds, &lp, &g.PlayCount); err != nil {
			grows.Close()
			return rep, err
		}
		if lp.Valid {
			v := lp.Int64
			g.LastPlayedAt = &v
		}
		rep.Games = append(rep.Games, g)
	}
	if err := grows.Close(); err != nil {
		return rep, err
	}

	urows, err := s.rdb().Query(`SELECT u.id, u.username, COALESCE(SUM(ug.playtime_seconds),0) AS secs, COALESCE(SUM(ug.play_count),0)
		FROM users u LEFT JOIN user_games ug ON ug.user_id=u.id
		GROUP BY u.id HAVING COALESCE(SUM(ug.playtime_seconds),0)>0 ORDER BY secs DESC LIMIT 50`)
	if err != nil {
		return rep, err
	}
	defer urows.Close()
	for urows.Next() {
		var up UserPlaytime
		if err := urows.Scan(&up.UserID, &up.Username, &up.Seconds, &up.PlayCount); err != nil {
			return rep, err
		}
		rep.Users = append(rep.Users, up)
	}
	return rep, urows.Err()
}

func parseStatsDays(r *http.Request) int {
	n, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("days")))
	return clampDays(n)
}

func (a *App) handlePlaytimeStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	rep, err := a.store.UserPlaytimeReport(u.ID, parseStatsDays(r))
	if err != nil {
		writeError(w, 500, "读取游玩统计失败")
		return
	}
	if ach, err := a.store.EvaluateAchievements(u.ID); err == nil {
		rep.Achievements = ach
	}
	writeJSON(w, 200, rep)
}

func (a *App) handleAdminPlaytimeStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	rep, err := a.store.GlobalPlaytimeReport(parseStatsDays(r))
	if err != nil {
		writeError(w, 500, "读取全站游玩统计失败")
		return
	}
	writeJSON(w, 200, rep)
}
