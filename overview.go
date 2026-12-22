package main

import (
	"net/http"
	"os"
	"path/filepath"
)

// AdminOverview aggregates site-wide counts shown on the admin dashboard.
type AdminOverview struct {
	Users                 int                `json:"users"`
	Admins                int                `json:"admins"`
	DisabledUsers         int                `json:"disabled_users"`
	Games                 int                `json:"games"`
	EnabledGames          int                `json:"enabled_games"`
	SaveFiles             int                `json:"save_files"`
	SaveBytes             int64              `json:"save_bytes"`
	Revisions             int                `json:"revisions"`
	Snapshots             int                `json:"snapshots"`
	Reviews               int                `json:"reviews"`
	RatingAvg             float64            `json:"rating_avg"`
	Announcements         int                `json:"announcements"`
	ActiveAnnouncements   int                `json:"active_announcements"`
	ActiveSessions        int                `json:"active_sessions"`
	ActiveRuntimeSessions int                `json:"active_runtime_sessions"`
	BlobCount             int                `json:"blob_count"`
	BlobBytes             int64              `json:"blob_bytes"`
	PlaytimeSeconds       int64              `json:"playtime_seconds"`
	ErrorEvents           int                `json:"error_events"`
	AuditLogs             int                `json:"audit_logs"`
	DBBytes               int64              `json:"db_bytes"`
	TopGames              []OverviewGame     `json:"top_games"`
	RecentAudit           []AuditLog         `json:"recent_audit"`
	Cache                 *RuntimeCacheStats `json:"cache,omitempty"`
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
	// All scalar counters are folded into one round-trip because the store uses
	// a single SQLite connection and every extra QueryRow adds latency.
	const scalarQuery = `
		SELECT
			(SELECT COUNT(*) FROM users),
			(SELECT COUNT(*) FROM users WHERE role='admin'),
			(SELECT COUNT(*) FROM users WHERE disabled<>0),
			(SELECT COUNT(*) FROM games),
			(SELECT COUNT(*) FROM games WHERE enabled<>0),
			(SELECT COUNT(*) FROM save_files WHERE deleted_at IS NULL),
			(SELECT COALESCE(SUM(size),0) FROM save_files WHERE deleted_at IS NULL),
			(SELECT COUNT(*) FROM save_revisions),
			(SELECT COUNT(*) FROM save_snapshots),
			(SELECT COUNT(*) FROM game_reviews),
			(SELECT COUNT(*) FROM announcements),
			(SELECT COUNT(*) FROM announcements WHERE active=1),
			(SELECT COUNT(*) FROM sessions WHERE expires_at>?),
			(SELECT COUNT(*) FROM runtime_sessions WHERE expires_at>?),
			(SELECT COUNT(*) FROM save_blobs),
			(SELECT COALESCE(SUM(size),0) FROM save_blobs),
			(SELECT COALESCE(SUM(playtime_seconds),0) FROM user_games),
			(SELECT COUNT(*) FROM game_events WHERE level='error'),
			(SELECT COUNT(*) FROM audit_logs),
			(SELECT COALESCE(AVG(rating),0) FROM game_reviews)`
	var avg float64
	if err := s.db.QueryRow(scalarQuery, ts, ts).Scan(
		&o.Users,
		&o.Admins,
		&o.DisabledUsers,
		&o.Games,
		&o.EnabledGames,
		&o.SaveFiles,
		&o.SaveBytes,
		&o.Revisions,
		&o.Snapshots,
		&o.Reviews,
		&o.Announcements,
		&o.ActiveAnnouncements,
		&o.ActiveSessions,
		&o.ActiveRuntimeSessions,
		&o.BlobCount,
		&o.BlobBytes,
		&o.PlaytimeSeconds,
		&o.ErrorEvents,
		&o.AuditLogs,
		&avg,
	); err != nil {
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
	cacheStats := a.cacheStats()
	overview.Cache = &cacheStats
	writeJSON(w, 200, overview)
}
