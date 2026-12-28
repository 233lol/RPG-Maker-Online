package app

import (
	"net/http"
	"strings"
)

// StorageUsage is the full-lifecycle per-user storage breakdown. Bytes are
// logical bytes (content-addressed blobs are counted once per reference), so
// this is useful for accounting/visibility rather than exact DB file size.
type StorageUsage struct {
	SaveCount     int64 `json:"save_count"`
	SaveBytes     int64 `json:"save_bytes"`
	RevisionCount int64 `json:"revision_count"`
	RevisionBytes int64 `json:"revision_bytes"`
	SnapshotCount int64 `json:"snapshot_count"`
	SnapshotBytes int64 `json:"snapshot_bytes"`
	PluginCount   int64 `json:"plugin_count"`
	PluginBytes   int64 `json:"plugin_bytes"`
	TotalBytes    int64 `json:"total_bytes"`
}

func (u *StorageUsage) finalize() {
	u.TotalBytes = u.SaveBytes + u.RevisionBytes + u.SnapshotBytes + u.PluginBytes
}

// UserStorageUsage returns the storage breakdown for one user.
func (s *Store) UserStorageUsage(userID int64) (StorageUsage, error) {
	var u StorageUsage
	if err := s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(size),0) FROM save_files WHERE user_id=? AND deleted_at IS NULL`, userID).
		Scan(&u.SaveCount, &u.SaveBytes); err != nil {
		return u, err
	}
	if err := s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(r.size),0) FROM save_revisions r
		JOIN save_files f ON f.id=r.save_file_id WHERE f.user_id=?`, userID).
		Scan(&u.RevisionCount, &u.RevisionBytes); err != nil {
		return u, err
	}
	if err := s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(total_size),0) FROM save_snapshots WHERE user_id=?`, userID).
		Scan(&u.SnapshotCount, &u.SnapshotBytes); err != nil {
		return u, err
	}
	if err := s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(`+s.storageValueBytesExpr()+`),0) FROM game_storage WHERE user_id=?`, userID).
		Scan(&u.PluginCount, &u.PluginBytes); err != nil {
		return u, err
	}
	u.finalize()
	return u, nil
}

// MapUserStorageUsageForIDs is the paginated variant of MapUserStorageUsage:
// it only scans rows belonging to the requested user IDs.
func (s *Store) MapUserStorageUsageForIDs(ids []int64) (map[int64]StorageUsage, error) {
	out := map[int64]StorageUsage{}
	if len(ids) == 0 {
		return out, nil
	}
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		in := strings.Join(placeholders, ",")
		run := func(q string, apply func(id, count, bytes int64)) error {
			rows, err := s.rdb().Query(q, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id, count, bytes int64
				if err := rows.Scan(&id, &count, &bytes); err != nil {
					return err
				}
				apply(id, count, bytes)
			}
			return rows.Err()
		}
		if err := run(`SELECT user_id, COUNT(*), COALESCE(SUM(size),0) FROM save_files
			WHERE deleted_at IS NULL AND user_id IN (`+in+`) GROUP BY user_id`,
			func(id, count, bytes int64) {
				u := out[id]
				u.SaveCount, u.SaveBytes = count, bytes
				out[id] = u
			}); err != nil {
			return nil, err
		}
		if err := run(`SELECT f.user_id, COUNT(*), COALESCE(SUM(r.size),0) FROM save_revisions r
			JOIN save_files f ON f.id=r.save_file_id WHERE f.user_id IN (`+in+`) GROUP BY f.user_id`,
			func(id, count, bytes int64) {
				u := out[id]
				u.RevisionCount, u.RevisionBytes = count, bytes
				out[id] = u
			}); err != nil {
			return nil, err
		}
		if err := run(`SELECT user_id, COUNT(*), COALESCE(SUM(total_size),0) FROM save_snapshots
			WHERE user_id IN (`+in+`) GROUP BY user_id`,
			func(id, count, bytes int64) {
				u := out[id]
				u.SnapshotCount, u.SnapshotBytes = count, bytes
				out[id] = u
			}); err != nil {
			return nil, err
		}
		if err := run(`SELECT user_id, COUNT(*), COALESCE(SUM(`+s.storageValueBytesExpr()+`),0) FROM game_storage
			WHERE user_id IN (`+in+`) GROUP BY user_id`,
			func(id, count, bytes int64) {
				u := out[id]
				u.PluginCount, u.PluginBytes = count, bytes
				out[id] = u
			}); err != nil {
			return nil, err
		}
	}
	for id, u := range out {
		u.finalize()
		out[id] = u
	}
	return out, nil
}

// MapUserStorageUsage returns full-lifecycle storage breakdowns for all users.
func (s *Store) MapUserStorageUsage() (map[int64]StorageUsage, error) {
	out := map[int64]StorageUsage{}
	run := func(q string, apply func(id, count, bytes int64)) error {
		rows, err := s.rdb().Query(q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, count, bytes int64
			if err := rows.Scan(&id, &count, &bytes); err != nil {
				return err
			}
			apply(id, count, bytes)
		}
		return rows.Err()
	}
	if err := run(`SELECT user_id, COUNT(*), COALESCE(SUM(size),0) FROM save_files WHERE deleted_at IS NULL GROUP BY user_id`,
		func(id, count, bytes int64) {
			u := out[id]
			u.SaveCount, u.SaveBytes = count, bytes
			out[id] = u
		}); err != nil {
		return nil, err
	}
	if err := run(`SELECT f.user_id, COUNT(*), COALESCE(SUM(r.size),0) FROM save_revisions r
		JOIN save_files f ON f.id=r.save_file_id GROUP BY f.user_id`,
		func(id, count, bytes int64) {
			u := out[id]
			u.RevisionCount, u.RevisionBytes = count, bytes
			out[id] = u
		}); err != nil {
		return nil, err
	}
	if err := run(`SELECT user_id, COUNT(*), COALESCE(SUM(total_size),0) FROM save_snapshots GROUP BY user_id`,
		func(id, count, bytes int64) {
			u := out[id]
			u.SnapshotCount, u.SnapshotBytes = count, bytes
			out[id] = u
		}); err != nil {
		return nil, err
	}
	if err := run(`SELECT user_id, COUNT(*), COALESCE(SUM(`+s.storageValueBytesExpr()+`),0) FROM game_storage GROUP BY user_id`,
		func(id, count, bytes int64) {
			u := out[id]
			u.PluginCount, u.PluginBytes = count, bytes
			out[id] = u
		}); err != nil {
		return nil, err
	}
	for id, u := range out {
		u.finalize()
		out[id] = u
	}
	return out, nil
}

// handleMeStorage returns the signed-in user's storage breakdown and quota.
func (a *App) handleMeStorage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	usage, err := a.store.UserStorageUsage(u.ID)
	if err != nil {
		writeError(w, 500, "读取存储占用失败")
		return
	}
	writeJSON(w, 200, map[string]any{
		"storage":     usage,
		"quota_bytes": u.QuotaBytes,
	})
}
