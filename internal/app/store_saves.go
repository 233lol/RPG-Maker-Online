package app

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

type SaveMeta struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Version   int64  `json:"version"`
	Deleted   bool   `json:"deleted"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

func scanSaveMeta(sc interface{ Scan(...any) error }) (SaveMeta, error) {
	var m SaveMeta
	var deleted sql.NullInt64
	err := sc.Scan(&m.ID, &m.Name, &m.Size, &m.SHA256, &m.Version, &deleted, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return m, errNotFound
	}
	if deleted.Valid {
		m.Deleted = true
	}
	return m, err
}

func (s *Store) ListSaveMetas(userID, gameID int64) ([]SaveMeta, error) {
	rows, err := s.rdb().Query(`SELECT id,name,size,sha256,version,deleted_at,created_at,updated_at FROM save_files WHERE user_id=? AND game_id=? ORDER BY name`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SaveMeta{}
	for rows.Next() {
		m, err := scanSaveMeta(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListSaveMetasPage returns one page of save metadata rows plus the total row count.
func (s *Store) ListSaveMetasPage(userID, gameID int64, limit, offset int) ([]SaveMeta, int, error) {
	var total int
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM save_files WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.rdb().Query(`SELECT id,name,size,sha256,version,deleted_at,created_at,updated_at FROM save_files
		WHERE user_id=? AND game_id=? ORDER BY name LIMIT ? OFFSET ?`, userID, gameID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []SaveMeta{}
	for rows.Next() {
		m, err := scanSaveMeta(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}

// SaveActiveStats returns the active (non-deleted) save count and logical bytes for one user/game.
func (s *Store) SaveActiveStats(userID, gameID int64) (count, bytes int64, err error) {
	err = s.rdb().QueryRow(`SELECT COUNT(*), COALESCE(SUM(size),0) FROM save_files
		WHERE user_id=? AND game_id=? AND deleted_at IS NULL`, userID, gameID).Scan(&count, &bytes)
	return count, bytes, err
}

// SaveCounts returns per-game active save counts and total bytes for a user.
func (s *Store) SaveCounts(userID int64) (map[int64][2]int64, error) {
	rows, err := s.rdb().Query(`SELECT game_id, COUNT(*), COALESCE(SUM(size),0) FROM save_files WHERE user_id=? AND deleted_at IS NULL GROUP BY game_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][2]int64{}
	for rows.Next() {
		var gid, cnt, total int64
		if err := rows.Scan(&gid, &cnt, &total); err != nil {
			return nil, err
		}
		out[gid] = [2]int64{cnt, total}
	}
	return out, rows.Err()
}

type SnapshotFile struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
	Data    []byte `json:"-"`
}

type SnapshotTombstone struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
}

// SnapshotTombstones returns deleted save names and their tombstone versions so
// clients can safely recreate a previously deleted file without a false conflict.
func (s *Store) SnapshotTombstones(userID, gameID int64) ([]SnapshotTombstone, error) {
	rows, err := s.rdb().Query(`SELECT name,version FROM save_files WHERE user_id=? AND game_id=? AND deleted_at IS NOT NULL ORDER BY name`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SnapshotTombstone{}
	for rows.Next() {
		var t SnapshotTombstone
		if err := rows.Scan(&t.Name, &t.Version); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SnapshotFiles returns all active save files (with data) for runtime boot.
func (s *Store) SnapshotFiles(userID, gameID int64) ([]SnapshotFile, error) {
	rows, err := s.rdb().Query(`SELECT f.name,f.version,b.data FROM save_files f
		JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.user_id=? AND f.game_id=? AND f.deleted_at IS NULL ORDER BY f.name`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SnapshotFile{}
	for rows.Next() {
		var f SnapshotFile
		var raw []byte
		if err := rows.Scan(&f.Name, &f.Version, &raw); err != nil {
			return nil, err
		}
		plain, err := s.decodeBlobData(raw)
		if err != nil {
			return nil, err
		}
		f.Data = plain
		out = append(out, f)
	}
	return out, rows.Err()
}

// LoadBootData reads the runtime boot snapshot (all save metadata/tombstones,
// active save data and plugin storage) inside one read transaction so the
// resulting payload is internally consistent.
func (s *Store) LoadBootData(userID, gameID int64) ([]SaveMeta, []SnapshotFile, []StorageEntry, error) {
	tx, err := s.beginReadTx()
	if err != nil {
		return nil, nil, nil, err
	}
	defer tx.Rollback()

	metas := []SaveMeta{}
	rows, err := tx.Query(`SELECT id,name,size,sha256,version,deleted_at,created_at,updated_at FROM save_files
		WHERE user_id=? AND game_id=? ORDER BY name`, userID, gameID)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		m, err := scanSaveMeta(rows)
		if err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		metas = append(metas, m)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	files := []SnapshotFile{}
	rows, err = tx.Query(`SELECT f.name,f.version,b.data FROM save_files f
		JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.user_id=? AND f.game_id=? AND f.deleted_at IS NULL ORDER BY f.name`, userID, gameID)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		var f SnapshotFile
		var raw []byte
		if err := rows.Scan(&f.Name, &f.Version, &raw); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		plain, err := s.decodeBlobData(raw)
		if err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		f.Data = plain
		files = append(files, f)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	storage := []StorageEntry{}
	rows, err = tx.Query(`SELECT storage_key,value,version FROM game_storage
		WHERE user_id=? AND game_id=? ORDER BY storage_key`, userID, gameID)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		var e StorageEntry
		if err := rows.Scan(&e.Key, &e.Value, &e.Version); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		storage = append(storage, e)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, nil, err
	}
	return metas, files, storage, nil
}

func (s *Store) GetSaveFileByName(userID, gameID int64, name string) (SaveFile, error) {
	var f SaveFile
	var deleted sql.NullInt64
	err := s.rdb().QueryRow(`SELECT f.id,f.user_id,f.game_id,f.name,b.data,f.size,f.sha256,f.version,f.deleted_at,f.created_at,f.updated_at
		FROM save_files f JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.user_id=? AND f.game_id=? AND f.name=?`, userID, gameID, name).
		Scan(&f.ID, &f.UserID, &f.GameID, &f.Name, &f.Data, &f.Size, &f.SHA256, &f.Version, &deleted, &f.CreatedAt, &f.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return f, errNotFound
	}
	if err != nil {
		return f, err
	}
	if deleted.Valid {
		f.Deleted = true
		f.DeletedAt = &deleted.Int64
	}
	if plain, err := s.decodeBlobData(f.Data); err != nil {
		return f, err
	} else {
		f.Data = plain
	}
	return f, nil
}

// SaveFileDataByIDs loads the active blob data for the requested save rows in
// one query per chunk, avoiding an N+1 lookup when enriching save metadata.
func (s *Store) SaveFileDataByIDs(userID, gameID int64, ids []int64) (map[int64][]byte, error) {
	out := map[int64][]byte{}
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		if len(chunk) == 0 {
			continue
		}
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+2)
		args = append(args, userID, gameID)
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		rows, err := s.rdb().Query(`SELECT f.id,b.data FROM save_files f
			JOIN save_blobs b ON b.sha256=f.sha256
			WHERE f.user_id=? AND f.game_id=? AND f.id IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var data []byte
			if err := rows.Scan(&id, &data); err != nil {
				rows.Close()
				return nil, err
			}
			plain, err := s.decodeBlobData(data)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = plain
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) GetSaveFileByID(id, userID, gameID int64) (SaveFile, error) {
	var f SaveFile
	var deleted sql.NullInt64
	err := s.rdb().QueryRow(`SELECT f.id,f.user_id,f.game_id,f.name,b.data,f.size,f.sha256,f.version,f.deleted_at,f.created_at,f.updated_at
		FROM save_files f JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.id=? AND f.user_id=? AND f.game_id=?`, id, userID, gameID).
		Scan(&f.ID, &f.UserID, &f.GameID, &f.Name, &f.Data, &f.Size, &f.SHA256, &f.Version, &deleted, &f.CreatedAt, &f.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return f, errNotFound
	}
	if deleted.Valid {
		f.Deleted = true
		f.DeletedAt = &deleted.Int64
	}
	if err != nil {
		return f, err
	}
	if plain, decErr := s.decodeBlobData(f.Data); decErr != nil {
		return f, decErr
	} else {
		f.Data = plain
	}
	return f, nil
}

// checkQuota verifies that replacing/adding a save file keeps the user's active
// saves within quota_bytes, and optionally within the per-game save_quota_mb
// override. excludeFileID removes the file being overwritten from the active
// totals. A zero/negative quota means unlimited.
func checkQuota(tx *sql.Tx, userID, gameID, excludeFileID, addBytes int64) error {
	var quota int64
	if err := tx.QueryRow(`SELECT quota_bytes FROM users WHERE id=?`, userID).Scan(&quota); err != nil {
		return err
	}
	var runtimeRaw string
	if gameID > 0 {
		if err := tx.QueryRow(`SELECT runtime_config FROM games WHERE id=?`, gameID).Scan(&runtimeRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	gameQuota := runtimeConfigMBBytes(parseRuntimeConfig(runtimeRaw).SaveQuotaMB)
	if quota <= 0 && gameQuota <= 0 {
		return nil
	}
	sumSaves := func(byGame bool) (int64, error) {
		q := `SELECT COALESCE(SUM(size),0) FROM save_files WHERE user_id=? AND deleted_at IS NULL`
		args := []any{userID}
		if byGame {
			q += ` AND game_id=?`
			args = append(args, gameID)
		}
		if excludeFileID > 0 {
			q += ` AND id<>?`
			args = append(args, excludeFileID)
		}
		var used int64
		err := tx.QueryRow(q, args...).Scan(&used)
		return used, err
	}
	if quota > 0 {
		used, err := sumSaves(false)
		if err != nil {
			return err
		}
		if used+addBytes > quota {
			return errQuotaExceeded
		}
	}
	if gameQuota > 0 {
		used, err := sumSaves(true)
		if err != nil {
			return err
		}
		if used+addBytes > gameQuota {
			return errQuotaExceeded
		}
	}
	return nil
}

// PutSaveFile writes a save file transactionally with optimistic concurrency.
// baseVersion == 0 means "must not currently exist (or must be a fresh tombstone/never created)".
func (s *Store) PutSaveFile(userID, gameID int64, name string, data []byte, sha string, baseVersion int64, reason string, keep int) (SaveMeta, error) {
	var meta SaveMeta
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		ts := now()
		var id, version int64
		var deleted sql.NullInt64
		err := tx.QueryRow(`SELECT id,version,deleted_at FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).Scan(&id, &version, &deleted)
		if errors.Is(err, sql.ErrNoRows) {
			if baseVersion != 0 {
				return errConflict
			}
			if err := checkQuota(tx, userID, gameID, 0, int64(len(data))); err != nil {
				return err
			}
			if err := s.putBlobTx(tx, sha, data); err != nil {
				return err
			}
			newVersion := int64(1)
			if err := tx.QueryRow(`INSERT INTO save_files(user_id,game_id,name,size,sha256,version,deleted_at,created_at,updated_at) VALUES(?,?,?,?,?,?,NULL,?,?) RETURNING id`,
				userID, gameID, name, len(data), sha, newVersion, ts, ts).Scan(&id); err != nil {
				return err
			}
			version = newVersion
			if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,size,sha256,reason,created_at) VALUES(?,?,?,?,?,?)`,
				id, version, len(data), sha, reason, ts); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if version != baseVersion {
				return errConflict
			}
			if err := checkQuota(tx, userID, gameID, id, int64(len(data))); err != nil {
				return err
			}
			if err := s.putBlobTx(tx, sha, data); err != nil {
				return err
			}
			newVersion := version + 1
			if _, err := tx.Exec(`UPDATE save_files SET size=?, sha256=?, version=?, deleted_at=NULL, updated_at=? WHERE id=?`,
				len(data), sha, newVersion, ts, id); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,size,sha256,reason,created_at) VALUES(?,?,?,?,?,?)`,
				id, newVersion, len(data), sha, reason, ts); err != nil {
				return err
			}
			version = newVersion
		}
		if err := s.trimRevisions(tx, id, keep); err != nil {
			return err
		}
		meta = SaveMeta{ID: id, Name: name, Size: int64(len(data)), SHA256: sha, Version: version, CreatedAt: ts, UpdatedAt: ts}
		return nil
	})
	if err != nil {
		return SaveMeta{}, err
	}
	s.invalidateBoot(userID, gameID)
	return meta, nil
}

func trimRevisions(tx *sql.Tx, fileID int64, keep int) error {
	if keep < 1 {
		keep = 1
	}
	_, err := tx.Exec(`DELETE FROM save_revisions WHERE save_file_id=? AND id NOT IN (
		SELECT id FROM save_revisions WHERE save_file_id=? ORDER BY version DESC LIMIT ?)`, fileID, fileID, keep)
	return err
}

// trimRevisions enforces the per-file revision count and optional history size
// cap. Always keeps the newest revision, even if it alone exceeds maxBytes.
func (s *Store) trimRevisions(tx *sql.Tx, fileID int64, keep int) error {
	if err := trimRevisions(tx, fileID, keep); err != nil {
		return err
	}
	if maxBytes := s.RetentionLimits().HistoryFileMaxBytes; maxBytes > 0 {
		_, err := trimRevisionsToBytes(tx, fileID, maxBytes)
		return err
	}
	return nil
}

// trimRevisionsToBytes deletes the oldest revisions of a file until the total
// size of its remaining revisions is within maxBytes. The newest revision is
// never deleted. Returns the number of deleted rows.
func trimRevisionsToBytes(tx *sql.Tx, fileID, maxBytes int64) (int64, error) {
	if maxBytes <= 0 {
		return 0, nil
	}
	rows, err := tx.Query(`SELECT id,size FROM save_revisions WHERE save_file_id=? ORDER BY version DESC`, fileID)
	if err != nil {
		return 0, err
	}
	type rev struct {
		id   int64
		size int64
	}
	var revs []rev
	for rows.Next() {
		var r rev
		if err := rows.Scan(&r.id, &r.size); err != nil {
			rows.Close()
			return 0, err
		}
		revs = append(revs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	var total int64
	var deleteIDs []int64
	for i, r := range revs {
		if i == 0 {
			total = r.size
			continue
		}
		if total+r.size > maxBytes {
			deleteIDs = append(deleteIDs, r.id)
			continue
		}
		total += r.size
	}
	var deleted int64
	for start := 0; start < len(deleteIDs); start += 200 {
		end := start + 200
		if end > len(deleteIDs) {
			end = len(deleteIDs)
		}
		chunk := deleteIDs[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		res, err := tx.Exec(`DELETE FROM save_revisions WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			return deleted, err
		}
		n, _ := res.RowsAffected()
		deleted += n
	}
	return deleted, nil
}

// PruneOldRevisions deletes revision history entries older than maxAge while
// always keeping the newest revision of every save file. maxAge <= 0 is a no-op.
func (s *Store) PruneOldRevisions(maxAge time.Duration, ts int64) (int64, error) {
	if maxAge <= 0 {
		return 0, nil
	}
	cutoff := ts - int64(maxAge.Seconds())
	res, err := s.db.Exec(`DELETE FROM save_revisions WHERE created_at < ? AND EXISTS (
		SELECT 1 FROM save_revisions newer
		WHERE newer.save_file_id = save_revisions.save_file_id AND newer.version > save_revisions.version)`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteSaveFile soft-deletes a save file by bumping its version (tombstone).
func (s *Store) DeleteSaveFile(userID, gameID int64, name string, baseVersion int64) (SaveMeta, error) {
	var meta SaveMeta
	changed := false
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		ts := now()
		var id, version, size, createdAt int64
		var sha string
		var deleted sql.NullInt64
		err := tx.QueryRow(`SELECT id,version,size,sha256,deleted_at,created_at FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).Scan(&id, &version, &size, &sha, &deleted, &createdAt)
		if errors.Is(err, sql.ErrNoRows) {
			if baseVersion == 0 {
				meta = SaveMeta{Name: name, Deleted: true, Version: 0, UpdatedAt: ts}
				return nil
			}
			return errConflict
		}
		if err != nil {
			return err
		}
		if version != baseVersion {
			return errConflict
		}
		if deleted.Valid {
			meta = SaveMeta{ID: id, Name: name, Size: size, SHA256: sha, Version: version, Deleted: true, CreatedAt: createdAt, UpdatedAt: deleted.Int64}
			return nil
		}
		newVersion := version + 1
		if _, err := tx.Exec(`UPDATE save_files SET version=?, deleted_at=?, updated_at=? WHERE id=?`, newVersion, ts, ts, id); err != nil {
			return err
		}
		changed = true
		meta = SaveMeta{ID: id, Name: name, Size: size, SHA256: sha, Version: newVersion, Deleted: true, CreatedAt: createdAt, UpdatedAt: ts}
		return nil
	})
	if err != nil {
		return SaveMeta{}, err
	}
	if changed {
		s.invalidateBoot(userID, gameID)
	}
	return meta, nil
}

// CurrentSaveVersion returns current version and deletion state (0,true if absent).
func (s *Store) CurrentSaveVersion(userID, gameID int64, name string) (int64, bool, error) {
	var v int64
	var deleted sql.NullInt64
	err := s.rdb().QueryRow(`SELECT version,deleted_at FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).Scan(&v, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, true, nil
	}
	if err != nil {
		return 0, true, err
	}
	return v, deleted.Valid, nil
}

// ListRevisions lists all content revisions of a save file, newest first.
func (s *Store) ListRevisions(fileID int64) ([]Revision, error) {
	rows, err := s.rdb().Query(`SELECT id,version,size,sha256,reason,created_at FROM save_revisions WHERE save_file_id=? ORDER BY version DESC`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.ID, &r.Version, &r.Size, &r.SHA256, &r.Reason, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRevision(fileID, version int64) (Revision, error) {
	var r Revision
	err := s.rdb().QueryRow(`SELECT r.id,r.version,r.size,r.sha256,r.reason,r.created_at,b.data
		FROM save_revisions r JOIN save_blobs b ON b.sha256=r.sha256
		WHERE r.save_file_id=? AND r.version=?`, fileID, version).
		Scan(&r.ID, &r.Version, &r.Size, &r.SHA256, &r.Reason, &r.CreatedAt, &r.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNotFound
	}
	if err != nil {
		return r, err
	}
	plain, err := s.decodeBlobData(r.Data)
	if err != nil {
		return r, err
	}
	r.Data = plain
	return r, nil
}

// ManagerPutSave overwrites/restores a save file from the manager UI. It ignores
// optimistic concurrency because the caller is the manager acting on current state.
func (s *Store) ManagerPutSave(userID, gameID int64, name string, data []byte, sha, reason string, keep int) (SaveMeta, error) {
	var meta SaveMeta
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		ts := now()
		var id, version int64
		err := tx.QueryRow(`SELECT id,version FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).Scan(&id, &version)
		if errors.Is(err, sql.ErrNoRows) {
			if err := checkQuota(tx, userID, gameID, 0, int64(len(data))); err != nil {
				return err
			}
			if err := s.putBlobTx(tx, sha, data); err != nil {
				return err
			}
			version = 1
			if err := tx.QueryRow(`INSERT INTO save_files(user_id,game_id,name,size,sha256,version,deleted_at,created_at,updated_at) VALUES(?,?,?,?,?,?,NULL,?,?) RETURNING id`,
				userID, gameID, name, len(data), sha, version, ts, ts).Scan(&id); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if err := checkQuota(tx, userID, gameID, id, int64(len(data))); err != nil {
				return err
			}
			if err := s.putBlobTx(tx, sha, data); err != nil {
				return err
			}
			version++
			if _, err := tx.Exec(`UPDATE save_files SET size=?, sha256=?, version=?, deleted_at=NULL, updated_at=? WHERE id=?`, len(data), sha, version, ts, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,size,sha256,reason,created_at) VALUES(?,?,?,?,?,?)`, id, version, len(data), sha, reason, ts); err != nil {
			return err
		}
		if err := s.trimRevisions(tx, id, keep); err != nil {
			return err
		}
		meta = SaveMeta{ID: id, Name: name, Size: int64(len(data)), SHA256: sha, Version: version, CreatedAt: ts, UpdatedAt: ts}
		return nil
	})
	if err != nil {
		return SaveMeta{}, err
	}
	s.invalidateBoot(userID, gameID)
	return meta, nil
}

func (s *Store) DeleteAllSaves(userID, gameID int64) error {
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM save_files WHERE user_id=? AND game_id=?`, userID, gameID)
		return err
	})
	if err == nil {
		s.invalidateBoot(userID, gameID)
	}
	return err
}
