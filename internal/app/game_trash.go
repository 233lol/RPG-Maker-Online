package app

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// TrashGame is a soft-deleted game shown in the admin recycle bin.
type TrashGame struct {
	ID          int64  `json:"id"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	Engine      string `json:"engine"`
	StorageKind string `json:"storage_kind"`
	RootPath    string `json:"root_path,omitempty"`
	RootExists  *bool  `json:"root_exists,omitempty"`
	DeletedAt   int64  `json:"deleted_at"`
	SaveCount   int64  `json:"save_count"`
	SaveBytes   int64  `json:"save_bytes"`
}

// SoftDeleteGame moves a game to the recycle bin without touching saves,
// snapshots or storage files.
func (s *Store) SoftDeleteGame(id int64) error {
	res, err := s.db.Exec(`UPDATE games SET deleted_at=?, enabled=0, updated_at=? WHERE id=? AND deleted_at=0`, now(), now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	s.invalidateGameCache()
	return nil
}

// RestoreGame takes a game out of the recycle bin.
func (s *Store) RestoreGame(id int64) error {
	res, err := s.db.Exec(`UPDATE games SET deleted_at=0, updated_at=? WHERE id=? AND deleted_at<>0`, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	s.invalidateGameCache()
	return nil
}

// PurgeTrashedGame permanently removes a game (database rows only) that is
// already in the recycle bin. Storage files are left untouched.
func (s *Store) PurgeTrashedGame(id int64) error {
	err := s.withTx(func(tx *sql.Tx) error {
		var deletedAt int64
		if err := tx.QueryRow(`SELECT deleted_at FROM games WHERE id=?`, id).Scan(&deletedAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errNotFound
			}
			return err
		}
		if deletedAt == 0 {
			return errors.New("游戏尚未移入回收站")
		}
		for _, q := range []string{
			`DELETE FROM game_sources WHERE game_id=?`,
			`DELETE FROM game_content_versions WHERE game_id=?`,
			`DELETE FROM game_health WHERE game_id=?`,
			`DELETE FROM game_content_backups WHERE game_id=?`,
		} {
			if _, err := tx.Exec(q, id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`DELETE FROM games WHERE id=?`, id)
		return err
	})
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// ListTrashedGames returns soft-deleted games, newest deletion first.
func (s *Store) ListTrashedGames() ([]TrashGame, error) {
	rows, err := s.rdb().Query(`
		SELECT g.id, g.key, g.name, g.engine, g.storage_kind, g.root_path, g.deleted_at,
		       (SELECT COUNT(*) FROM save_files sf WHERE sf.game_id=g.id AND sf.deleted_at IS NULL),
		       (SELECT COALESCE(SUM(size),0) FROM save_files sf WHERE sf.game_id=g.id AND sf.deleted_at IS NULL)
		FROM games g WHERE g.deleted_at>0 ORDER BY g.deleted_at DESC, g.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrashGame{}
	for rows.Next() {
		var t TrashGame
		if err := rows.Scan(&t.ID, &t.Key, &t.Name, &t.Engine, &t.StorageKind, &t.RootPath, &t.DeletedAt, &t.SaveCount, &t.SaveBytes); err != nil {
			return nil, err
		}
		t.StorageKind = normalizeStorageKind(t.StorageKind)
		out = append(out, t)
	}
	return out, rows.Err()
}

// PurgeExpiredTrash permanently removes recycle-bin games older than the
// configured trash retention window.
func (a *App) PurgeExpiredTrash(at time.Time) (int, error) {
	if a.cfg.TrashRetentionDays <= 0 {
		return 0, nil
	}
	cutoff := at.Unix() - int64(a.cfg.TrashRetentionDays)*86400
	rows, err := a.store.rdb().Query(`SELECT id FROM games WHERE deleted_at>0 AND deleted_at<?`, cutoff)
	if err != nil {
		return 0, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	purged := 0
	for _, id := range ids {
		if err := a.store.PurgeTrashedGame(id); err != nil {
			continue
		}
		a.DeleteGameContentBackupFiles(id)
		purged++
	}
	if purged > 0 {
		a.clearGameCaches()
	}
	return purged, nil
}

// handleAdminGameTrashBatch restores or permanently purges multiple trashed
// games in one request.
func (a *App) handleAdminGameTrashBatch(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var req struct {
		IDs    []int64 `json:"ids"`
		Action string  `json:"action"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 500 {
		writeError(w, 400, "请选择 1-500 个游戏")
		return
	}
	done := 0
	failed := []int64{}
	switch req.Action {
	case "restore":
		for _, id := range req.IDs {
			if err := a.store.RestoreGame(id); err != nil {
				failed = append(failed, id)
				continue
			}
			done++
		}
		a.clearGameCaches()
		a.audit(r, &admin, "", "game_restore", "批量从回收站恢复游戏 "+strconv.Itoa(done)+" 个")
	case "purge":
		for _, id := range req.IDs {
			if err := a.store.PurgeTrashedGame(id); err != nil {
				failed = append(failed, id)
				continue
			}
			a.DeleteGameContentBackupFiles(id)
			done++
		}
		a.clearGameCaches()
		a.audit(r, &admin, "", "game_purge", "批量彻底删除回收站游戏 "+strconv.Itoa(done)+" 个")
	default:
		writeError(w, 400, "无效的批量操作")
		return
	}
	writeJSON(w, 200, map[string]any{"updated": done, "failed": failed})
}

func (a *App) handleAdminGameTrash(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	games, err := a.store.ListTrashedGames()
	if err != nil {
		writeError(w, 500, "读取回收站失败")
		return
	}
	for i := range games {
		root := strings.TrimSpace(games[i].RootPath)
		lower := strings.ToLower(root)
		if root == "" || strings.HasPrefix(lower, "s3://") || strings.HasPrefix(lower, "smb://") || isSMBRootPath(root) {
			continue
		}
		_, statErr := os.Stat(root)
		exists := statErr == nil
		games[i].RootExists = &exists
	}
	writeJSON(w, 200, map[string]any{"games": games})
}

func (a *App) handleAdminGameRestore(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if err := a.store.RestoreGame(id); err != nil {
		writeError(w, 404, "回收站中不存在该游戏")
		return
	}
	a.clearGameCaches()
	a.audit(r, &admin, "", "game_restore", "从回收站恢复游戏登记")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleAdminGamePurge(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	if r.Method != http.MethodDelete {
		writeError(w, 405, "method not allowed")
		return
	}
	g, err := a.store.GetGame(id)
	_ = g
	if err == nil {
		writeError(w, 400, "请先将游戏移入回收站")
		return
	}
	if err := a.store.PurgeTrashedGame(id); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "回收站中不存在该游戏")
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	a.clearGameCaches()
	a.DeleteGameContentBackupFiles(id)
	a.audit(r, &admin, "", "game_purge", "彻底删除回收站游戏 #"+strconv.FormatInt(id, 10))
	writeJSON(w, 200, map[string]any{"ok": true})
}
