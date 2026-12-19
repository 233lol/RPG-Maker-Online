package main

import (
	"net/http"
	"os"
	"path/filepath"
)

// AdminOverview aggregates site-wide counts shown on the admin dashboard.
type AdminOverview struct {
	Users                 int            `json:"users"`
	Admins                int            `json:"admins"`
	DisabledUsers         int            `json:"disabled_users"`
	Games                 int            `json:"games"`
	EnabledGames          int            `json:"enabled_games"`
	SaveFiles             int            `json:"save_files"`
	SaveBytes             int64          `json:"save_bytes"`
	Revisions             int            `json:"revisions"`
	Snapshots             int            `json:"snapshots"`
	Reviews               int            `json:"reviews"`
	RatingAvg             float64        `json:"rating_avg"`
	Announcements         int            `json:"announcements"`
	ActiveAnnouncements   int            `json:"active_announcements"`
	ActiveSessions        int            `json:"active_sessions"`
	ActiveRuntimeSessions int            `json:"active_runtime_sessions"`
	BlobCount             int            `json:"blob_count"`
	BlobBytes             int64          `json:"blob_bytes"`
	PlaytimeSeconds       int64          `json:"playtime_seconds"`
	ErrorEvents           int            `json:"error_events"`
	AuditLogs             int            `json:"audit_logs"`
	DBBytes               int64          `json:"db_bytes"`
	TopGames              []OverviewGame `json:"top_games"`
	RecentAudit           []AuditLog     `json:"recent_audit"`
}

// OverviewGame is a compact row in the admin dashboard's game ranking.
type OverviewGame struct {
	GameID          int64  `json:"game_id"`
	Name            string `json:"name"`
	Engine          string `json:"engine"`
	PlaytimeSeconds int64  `json:"playtime_seconds"`
	PlayCount       int64  `json:"play_count"`
}

func (s *Store) AdminOverview() (AdminOverview, error) {
	ts := now()
	o := AdminOverview{TopGames: []OverviewGame{}, RecentAudit: []AuditLog{}}
	queries := []struct {
		dest any
		q    string
		args []any
	}{
		{&o.Users, `SELECT COUNT(*) FROM users`, nil},
		{&o.Admins, `SELECT COUNT(*) FROM users WHERE role='admin'`, nil},
		{&o.DisabledUsers, `SELECT COUNT(*) FROM users WHERE disabled<>0`, nil},
		{&o.Games, `SELECT COUNT(*) FROM games`, nil},
		{&o.EnabledGames, `SELECT COUNT(*) FROM games WHERE enabled<>0`, nil},
		{&o.SaveFiles, `SELECT COUNT(*) FROM save_files WHERE deleted_at IS NULL`, nil},
		{&o.SaveBytes, `SELECT COALESCE(SUM(size),0) FROM save_files WHERE deleted_at IS NULL`, nil},
		{&o.Revisions, `SELECT COUNT(*) FROM save_revisions`, nil},
		{&o.Snapshots, `SELECT COUNT(*) FROM save_snapshots`, nil},
		{&o.Reviews, `SELECT COUNT(*) FROM game_reviews`, nil},
		{&o.Announcements, `SELECT COUNT(*) FROM announcements`, nil},
		{&o.ActiveAnnouncements, `SELECT COUNT(*) FROM announcements WHERE active=1`, nil},
		{&o.ActiveSessions, `SELECT COUNT(*) FROM sessions WHERE expires_at>?`, []any{ts}},
		{&o.ActiveRuntimeSessions, `SELECT COUNT(*) FROM runtime_sessions WHERE expires_at>?`, []any{ts}},
		{&o.BlobCount, `SELECT COUNT(*) FROM save_blobs`, nil},
		{&o.BlobBytes, `SELECT COALESCE(SUM(size),0) FROM save_blobs`, nil},
		{&o.PlaytimeSeconds, `SELECT COALESCE(SUM(playtime_seconds),0) FROM user_games`, nil},
		{&o.ErrorEvents, `SELECT COUNT(*) FROM game_events WHERE level='error'`, nil},
		{&o.AuditLogs, `SELECT COUNT(*) FROM audit_logs`, nil},
	}
	for _, q := range queries {
		if err := s.db.QueryRow(q.q, q.args...).Scan(q.dest); err != nil {
			return o, err
		}
	}
	var avg float64
	if err := s.db.QueryRow(`SELECT COALESCE(AVG(rating),0) FROM game_reviews`).Scan(&avg); err != nil {
		return o, err
	}
	o.RatingAvg = roundRating(avg)

	rows, err := s.db.Query(`
		SELECT g.id, g.name, g.engine,
		       COALESCE(SUM(ug.playtime_seconds),0), COALESCE(SUM(ug.play_count),0)
		FROM games g LEFT JOIN user_games ug ON ug.game_id=g.id
		GROUP BY g.id
		ORDER BY 4 DESC, 5 DESC, g.name ASC
		LIMIT 5`)
	if err != nil {
		return o, err
	}
	for rows.Next() {
		var g OverviewGame
		if err := rows.Scan(&g.GameID, &g.Name, &g.Engine, &g.PlaytimeSeconds, &g.PlayCount); err != nil {
			rows.Close()
			return o, err
		}
		o.TopGames = append(o.TopGames, g)
	}
	if err := rows.Close(); err != nil {
		return o, err
	}
	return o, nil
}

func (a *App) databaseBytes() int64 {
	var total int64
	for _, name := range []string{"rmo.db", "rmo.db-wal", "rmo.db-shm"} {
		if st, err := os.Stat(filepath.Join(a.cfg.DataDir, name)); err == nil && !st.IsDir() {
			total += st.Size()
		}
	}
	return total
}

func (a *App) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	overview, err := a.store.AdminOverview()
	if err != nil {
		writeError(w, 500, "读取管理概览失败")
		return
	}
	overview.DBBytes = a.databaseBytes()
	overview.RecentAudit, _ = a.store.ListAudit(8, 0)
	writeJSON(w, 200, overview)
}
