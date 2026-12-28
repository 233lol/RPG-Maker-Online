package app

import (
	"net/http"
	"strconv"
	"time"
)

type StorageUsageTotals struct {
	SaveBytes     int64 `json:"save_bytes"`
	SaveCount     int64 `json:"save_count"`
	RevisionBytes int64 `json:"revision_bytes"`
	RevisionCount int64 `json:"revision_count"`
	SnapshotBytes int64 `json:"snapshot_bytes"`
	SnapshotCount int64 `json:"snapshot_count"`
	PluginBytes   int64 `json:"plugin_bytes"`
	PluginCount   int64 `json:"plugin_count"`
	CoverBytes    int64 `json:"cover_bytes"`
	CoverCount    int64 `json:"cover_count"`
	GalleryBytes  int64 `json:"gallery_bytes"`
	GalleryCount  int64 `json:"gallery_count"`
	BlobBytes     int64 `json:"blob_bytes"`
	BlobCount     int64 `json:"blob_count"`
	DatabaseBytes int64 `json:"database_bytes"`
}

type StorageUsageGame struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Engine        string `json:"engine"`
	SaveBytes     int64  `json:"save_bytes"`
	SaveCount     int64  `json:"save_count"`
	RevisionBytes int64  `json:"revision_bytes"`
	RevisionCount int64  `json:"revision_count"`
	SnapshotBytes int64  `json:"snapshot_bytes"`
	SnapshotCount int64  `json:"snapshot_count"`
	PluginBytes   int64  `json:"plugin_bytes"`
	PluginCount   int64  `json:"plugin_count"`
	CoverBytes    int64  `json:"cover_bytes"`
	GalleryBytes  int64  `json:"gallery_bytes"`
	GalleryCount  int64  `json:"gallery_count"`
	TotalBytes    int64  `json:"total_bytes"`
}

type StorageUsageUser struct {
	UserID        int64  `json:"user_id"`
	Username      string `json:"username"`
	QuotaBytes    int64  `json:"quota_bytes"`
	SaveBytes     int64  `json:"save_bytes"`
	SaveCount     int64  `json:"save_count"`
	RevisionBytes int64  `json:"revision_bytes"`
	RevisionCount int64  `json:"revision_count"`
	SnapshotBytes int64  `json:"snapshot_bytes"`
	SnapshotCount int64  `json:"snapshot_count"`
	TotalBytes    int64  `json:"total_bytes"`
}

type CleanupSuggestion struct {
	ID     string `json:"id"`
	Count  int64  `json:"count"`
	Bytes  int64  `json:"bytes"`
	Action string `json:"action,omitempty"`
}

type StorageUsageReport struct {
	Totals      StorageUsageTotals  `json:"totals"`
	Games       []StorageUsageGame  `json:"games"`
	Users       []StorageUsageUser  `json:"users"`
	Suggestions []CleanupSuggestion `json:"suggestions"`
	CheckedAt   int64               `json:"checked_at"`
}

func (s *Store) BuildStorageUsageReport() (StorageUsageReport, error) {
	nowTS := now()
	rep := StorageUsageReport{CheckedAt: nowTS, Games: []StorageUsageGame{}, Users: []StorageUsageUser{}, Suggestions: []CleanupSuggestion{}}
	if err := s.rdb().QueryRow(`SELECT
		(SELECT COUNT(*) FROM save_files WHERE deleted_at IS NULL),
		(SELECT COALESCE(SUM(size),0) FROM save_files WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM save_revisions),
		(SELECT COALESCE(SUM(size),0) FROM save_revisions),
		(SELECT COUNT(*) FROM save_snapshots),
		(SELECT COALESCE(SUM(total_size),0) FROM save_snapshots),
		(SELECT COUNT(*) FROM game_storage),
		(SELECT COALESCE(SUM(`+s.storageValueBytesExpr()+`),0) FROM game_storage),
		(SELECT COUNT(*) FROM game_covers),
		(SELECT COALESCE(SUM(size),0) FROM game_covers),
		(SELECT COUNT(*) FROM game_images),
		(SELECT COALESCE(SUM(size),0) FROM game_images),
		(SELECT COUNT(*) FROM save_blobs),
		(SELECT COALESCE(SUM(size),0) FROM save_blobs)`).
		Scan(&rep.Totals.SaveCount, &rep.Totals.SaveBytes,
			&rep.Totals.RevisionCount, &rep.Totals.RevisionBytes,
			&rep.Totals.SnapshotCount, &rep.Totals.SnapshotBytes,
			&rep.Totals.PluginCount, &rep.Totals.PluginBytes,
			&rep.Totals.CoverCount, &rep.Totals.CoverBytes,
			&rep.Totals.GalleryCount, &rep.Totals.GalleryBytes,
			&rep.Totals.BlobCount, &rep.Totals.BlobBytes); err != nil {
		return rep, err
	}
	rep.Totals.DatabaseBytes = s.DatabaseBytes()

	gameRows, err := s.rdb().Query(`SELECT g.id,g.name,g.engine,
		COALESCE(sf.bytes,0),COALESCE(sf.cnt,0),
		COALESCE(rv.bytes,0),COALESCE(rv.cnt,0),
		COALESCE(sn.bytes,0),COALESCE(sn.cnt,0),
		COALESCE(pl.bytes,0),COALESCE(pl.cnt,0),
		COALESCE(cv.size,0),
		COALESCE(ga.bytes,0),COALESCE(ga.cnt,0)
		FROM games g
		LEFT JOIN (SELECT game_id, SUM(size) bytes, COUNT(*) cnt FROM save_files WHERE deleted_at IS NULL GROUP BY game_id) sf ON sf.game_id=g.id
		LEFT JOIN (SELECT f.game_id AS game_id, SUM(r.size) bytes, COUNT(*) cnt FROM save_revisions r JOIN save_files f ON f.id=r.save_file_id GROUP BY f.game_id) rv ON rv.game_id=g.id
		LEFT JOIN (SELECT game_id, SUM(total_size) bytes, COUNT(*) cnt FROM save_snapshots GROUP BY game_id) sn ON sn.game_id=g.id
		LEFT JOIN (SELECT game_id, SUM(` + s.storageValueBytesExpr() + `) bytes, COUNT(*) cnt FROM game_storage GROUP BY game_id) pl ON pl.game_id=g.id
		LEFT JOIN game_covers cv ON cv.game_id=g.id
		LEFT JOIN (SELECT game_id, SUM(size) bytes, COUNT(*) cnt FROM game_images GROUP BY game_id) ga ON ga.game_id=g.id
		WHERE g.deleted_at=0
		ORDER BY (COALESCE(sf.bytes,0)+COALESCE(rv.bytes,0)+COALESCE(sn.bytes,0)+COALESCE(pl.bytes,0)+COALESCE(cv.size,0)+COALESCE(ga.bytes,0)) DESC
		LIMIT 100`)
	if err != nil {
		return rep, err
	}
	for gameRows.Next() {
		var g StorageUsageGame
		if err := gameRows.Scan(&g.ID, &g.Name, &g.Engine,
			&g.SaveBytes, &g.SaveCount, &g.RevisionBytes, &g.RevisionCount,
			&g.SnapshotBytes, &g.SnapshotCount, &g.PluginBytes, &g.PluginCount,
			&g.CoverBytes, &g.GalleryBytes, &g.GalleryCount); err != nil {
			gameRows.Close()
			return rep, err
		}
		g.TotalBytes = g.SaveBytes + g.RevisionBytes + g.SnapshotBytes + g.PluginBytes + g.CoverBytes + g.GalleryBytes
		rep.Games = append(rep.Games, g)
	}
	if err := gameRows.Close(); err != nil {
		return rep, err
	}
	if err := gameRows.Err(); err != nil {
		return rep, err
	}

	userRows, err := s.rdb().Query(`SELECT u.id,u.username,u.quota_bytes,
		COALESCE(sf.bytes,0),COALESCE(sf.cnt,0),
		COALESCE(rv.bytes,0),COALESCE(rv.cnt,0),
		COALESCE(sn.bytes,0),COALESCE(sn.cnt,0)
		FROM users u
		LEFT JOIN (SELECT user_id, SUM(size) bytes, COUNT(*) cnt FROM save_files WHERE deleted_at IS NULL GROUP BY user_id) sf ON sf.user_id=u.id
		LEFT JOIN (SELECT f.user_id AS user_id, SUM(r.size) bytes, COUNT(*) cnt FROM save_revisions r JOIN save_files f ON f.id=r.save_file_id GROUP BY f.user_id) rv ON rv.user_id=u.id
		LEFT JOIN (SELECT user_id, SUM(total_size) bytes, COUNT(*) cnt FROM save_snapshots GROUP BY user_id) sn ON sn.user_id=u.id
		ORDER BY (COALESCE(sf.bytes,0)+COALESCE(rv.bytes,0)+COALESCE(sn.bytes,0)) DESC
		LIMIT 50`)
	if err != nil {
		return rep, err
	}
	for userRows.Next() {
		var u StorageUsageUser
		if err := userRows.Scan(&u.UserID, &u.Username, &u.QuotaBytes, &u.SaveBytes, &u.SaveCount, &u.RevisionBytes, &u.RevisionCount, &u.SnapshotBytes, &u.SnapshotCount); err != nil {
			userRows.Close()
			return rep, err
		}
		u.TotalBytes = u.SaveBytes + u.RevisionBytes + u.SnapshotBytes
		rep.Users = append(rep.Users, u)
	}
	if err := userRows.Close(); err != nil {
		return rep, err
	}
	if err := userRows.Err(); err != nil {
		return rep, err
	}

	var orphanCount, orphanBytes int64
	if err := s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(size),0) FROM save_blobs b
		WHERE NOT EXISTS(SELECT 1 FROM save_files f WHERE f.sha256=b.sha256)
		  AND NOT EXISTS(SELECT 1 FROM save_revisions r WHERE r.sha256=b.sha256)
		  AND NOT EXISTS(SELECT 1 FROM save_snapshot_files sf WHERE sf.sha256=b.sha256)`).Scan(&orphanCount, &orphanBytes); err == nil && orphanCount > 0 {
		rep.Suggestions = append(rep.Suggestions, CleanupSuggestion{ID: "orphan_blobs", Count: orphanCount, Bytes: orphanBytes, Action: "orphan_blobs"})
	}

	var expiredSessions, expiredBytes, expiredArchive, archiveBytes int64
	_ = s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(received),0) FROM upload_sessions WHERE created_at<?`, nowTS-uploadSessionTTL).Scan(&expiredSessions, &expiredBytes)
	_ = s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(received),0) FROM archive_upload_sessions WHERE created_at<?`, nowTS-int64(archiveUploadSessionTTL.Seconds())).Scan(&expiredArchive, &archiveBytes)
	if expiredSessions+expiredArchive > 0 {
		rep.Suggestions = append(rep.Suggestions, CleanupSuggestion{ID: "expired_uploads", Count: expiredSessions + expiredArchive, Bytes: expiredBytes + archiveBytes, Action: "expired_uploads"})
	}

	var trashCount, trashBytes int64
	if err := s.rdb().QueryRow(`SELECT COUNT(*), COALESCE((SELECT SUM(f.size) FROM save_files f JOIN games g2 ON g2.id=f.game_id WHERE g2.deleted_at<>0 AND f.deleted_at IS NULL),0) FROM games WHERE deleted_at<>0`).Scan(&trashCount, &trashBytes); err == nil && trashCount > 0 {
		rep.Suggestions = append(rep.Suggestions, CleanupSuggestion{ID: "trash_games", Count: trashCount, Bytes: trashBytes})
	}

	var oldRevs, oldRevBytes int64
	if err := s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(size),0) FROM save_revisions WHERE created_at<?`, nowTS-int64((30*24*time.Hour).Seconds())).Scan(&oldRevs, &oldRevBytes); err == nil && oldRevs > 0 {
		rep.Suggestions = append(rep.Suggestions, CleanupSuggestion{ID: "old_revisions", Count: oldRevs, Bytes: oldRevBytes})
	}

	var oldAutoSnaps, oldAutoBytes int64
	if err := s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(total_size),0) FROM save_snapshots WHERE auto=1 AND created_at<?`, nowTS-int64((90*24*time.Hour).Seconds())).Scan(&oldAutoSnaps, &oldAutoBytes); err == nil && oldAutoSnaps > 0 {
		rep.Suggestions = append(rep.Suggestions, CleanupSuggestion{ID: "old_auto_snapshots", Count: oldAutoSnaps, Bytes: oldAutoBytes})
	}
	return rep, nil
}

func (a *App) handleAdminStorageUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	rep, err := a.store.BuildStorageUsageReport()
	if err != nil {
		writeError(w, 500, "读取存储用量失败")
		return
	}
	writeJSON(w, 200, rep)
}

func (a *App) handleAdminStorageUsageCleanup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	admin, _ := a.currentManagerUser(r)
	freed := int64(0)
	switch req.Action {
	case "orphan_blobs":
		_ = a.store.rdb().QueryRow(`SELECT COALESCE(SUM(size),0) FROM save_blobs b
			WHERE NOT EXISTS(SELECT 1 FROM save_files f WHERE f.sha256=b.sha256)
			  AND NOT EXISTS(SELECT 1 FROM save_revisions r WHERE r.sha256=b.sha256)
			  AND NOT EXISTS(SELECT 1 FROM save_snapshot_files sf WHERE sf.sha256=b.sha256)`).Scan(&freed)
		if err := a.store.CleanupOrphanBlobs(); err != nil {
			writeError(w, 500, "清理孤立存档块失败")
			return
		}
		a.audit(r, &admin, "", "usage_cleanup", "清理孤立存档块，释放约 "+strconv.FormatInt(freed, 10)+" 字节")
	case "expired_uploads":
		a.cleanupExpiredUploads()
		a.cleanupExpiredArchiveUploadJobs()
		a.cleanupExpiredArchiveUploadSessions()
		a.audit(r, &admin, "", "usage_cleanup", "清理过期的上传会话与临时任务")
	default:
		writeError(w, 400, "无效的清理操作")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "freed_bytes": freed})
}
