package app

import (
	"net/http"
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
	RevisionBytes         int64              `json:"revision_bytes"`
	SnapshotBytes         int64              `json:"snapshot_bytes"`
	PluginBytes           int64              `json:"plugin_bytes"`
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
	Backup                *BackupStatus      `json:"backup,omitempty"`
	PackJobs              []PackJob          `json:"pack_jobs,omitempty"`
	UploadJobs            []S3UploadProgress `json:"upload_jobs,omitempty"`
	ArchiveUploadJobs     []ArchiveUploadJob `json:"archive_upload_jobs,omitempty"`
	Disk                  *DiskStatus        `json:"disk,omitempty"`
	Health                *OverviewHealth    `json:"health,omitempty"`
	RemoteNodes           []RemoteNodeStatus `json:"remote_nodes,omitempty"`
}

// OverviewHealth summarizes the latest recorded storage health checks.
type OverviewHealth struct {
	Checked       int                     `json:"checked"`
	OK            int                     `json:"ok"`
	Failed        int                     `json:"failed"`
	Unchecked     int                     `json:"unchecked"`
	LastCheckedAt int64                   `json:"last_checked_at"`
	Problems      []OverviewHealthProblem `json:"problems"`
}

// OverviewHealthProblem is one failed game in the overview health summary.
type OverviewHealthProblem struct {
	GameID      int64  `json:"game_id"`
	Name        string `json:"name"`
	Message     string `json:"message"`
	StorageKind string `json:"storage_kind"`
	BackendID   int64  `json:"storage_backend_id,omitempty"`
	CheckedAt   int64  `json:"checked_at"`
}

func (s *Store) AdminHealthOverview(totalGames int) OverviewHealth {
	out := OverviewHealth{Problems: []OverviewHealthProblem{}}
	rows, err := s.rdb().Query(`SELECT h.game_id, g.name, h.status, h.message, g.storage_kind, g.storage_backend_id, h.checked_at
		FROM game_health h JOIN games g ON g.id=h.game_id WHERE g.deleted_at=0 ORDER BY h.checked_at DESC`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var p OverviewHealthProblem
		var status string
		if err := rows.Scan(&p.GameID, &p.Name, &status, &p.Message, &p.StorageKind, &p.BackendID, &p.CheckedAt); err != nil {
			continue
		}
		out.Checked++
		if p.CheckedAt > out.LastCheckedAt {
			out.LastCheckedAt = p.CheckedAt
		}
		if status == "ok" {
			out.OK++
			continue
		}
		out.Failed++
		p.StorageKind = normalizeStorageKind(p.StorageKind)
		out.Problems = append(out.Problems, p)
	}
	if unchecked := totalGames - out.Checked; unchecked > 0 {
		out.Unchecked = unchecked
	}
	return out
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
	scalarQuery := `
		SELECT
			(SELECT COUNT(*) FROM users),
			(SELECT COUNT(*) FROM users WHERE role='admin'),
			(SELECT COUNT(*) FROM users WHERE disabled<>0),
			(SELECT COUNT(*) FROM games WHERE deleted_at=0),
			(SELECT COUNT(*) FROM games WHERE deleted_at=0 AND enabled<>0),
			(SELECT COUNT(*) FROM save_files WHERE deleted_at IS NULL),
			(SELECT COALESCE(SUM(size),0) FROM save_files WHERE deleted_at IS NULL),
			(SELECT COALESCE(SUM(size),0) FROM save_revisions),
			(SELECT COALESCE(SUM(total_size),0) FROM save_snapshots),
			(SELECT COALESCE(SUM(` + s.storageValueBytesExpr() + `),0) FROM game_storage),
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
			(SELECT COALESCE(AVG(CAST(rating AS REAL)),0) FROM game_reviews)`
	var avg float64
	if err := s.rdb().QueryRow(scalarQuery, ts, ts).Scan(
		&o.Users,
		&o.Admins,
		&o.DisabledUsers,
		&o.Games,
		&o.EnabledGames,
		&o.SaveFiles,
		&o.SaveBytes,
		&o.RevisionBytes,
		&o.SnapshotBytes,
		&o.PluginBytes,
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

	rows, err := s.rdb().Query(`
		SELECT g.id, g.name, g.engine,
		       COALESCE(SUM(ug.playtime_seconds),0), COALESCE(SUM(ug.play_count),0)
		FROM games g LEFT JOIN user_games ug ON ug.game_id=g.id
		WHERE g.deleted_at=0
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
	return a.store.DatabaseBytes()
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
	health := a.store.AdminHealthOverview(overview.Games)
	overview.Health = &health
	cacheStats := a.cacheStats()
	overview.Cache = &cacheStats
	overview.PackJobs = a.recentPackJobs(10)
	overview.UploadJobs = a.recentUploadJobs(10)
	overview.ArchiveUploadJobs = a.recentArchiveUploadJobs(10)
	backupStatus := a.backupStatusView()
	overview.Backup = &backupStatus
	overview.RemoteNodes = a.remoteNodeStatuses(false)
	diskStatus := a.diskStatus()
	overview.Disk = &diskStatus
	writeJSON(w, 200, overview)
}
