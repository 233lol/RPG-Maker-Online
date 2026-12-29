package app

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"
)

// Snapshot is a user-named point-in-time copy of all active cloud saves of a game.
type Snapshot struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Note      string `json:"note"`
	FileCount int    `json:"file_count"`
	TotalSize int64  `json:"total_size"`
	Auto      bool   `json:"auto"`
	Locked    bool   `json:"locked"`
	CreatedAt int64  `json:"created_at"`
}

// SnapshotEntry is a single save file stored inside a snapshot.
type SnapshotEntry struct {
	Name    string
	Size    int64
	SHA256  string
	Version int64
	Data    []byte
}

func (s *Store) ListSnapshots(userID, gameID int64) ([]Snapshot, error) {
	rows, err := s.rdb().Query(`SELECT id,name,note,file_count,total_size,auto,locked,created_at
		FROM save_snapshots WHERE user_id=? AND game_id=? ORDER BY id DESC`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		var snap Snapshot
		var auto, locked int
		if err := rows.Scan(&snap.ID, &snap.Name, &snap.Note, &snap.FileCount, &snap.TotalSize, &auto, &locked, &snap.CreatedAt); err != nil {
			return nil, err
		}
		snap.Auto = auto != 0
		snap.Locked = locked != 0
		out = append(out, snap)
	}
	return out, rows.Err()
}

// ListSnapshotsPage returns one page of snapshots plus the total count.
func (s *Store) ListSnapshotsPage(userID, gameID int64, limit, offset int) ([]Snapshot, int, error) {
	var total int
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM save_snapshots WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.rdb().Query(`SELECT id,name,note,file_count,total_size,auto,locked,created_at
		FROM save_snapshots WHERE user_id=? AND game_id=? ORDER BY id DESC LIMIT ? OFFSET ?`, userID, gameID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		var snap Snapshot
		var auto, locked int
		if err := rows.Scan(&snap.ID, &snap.Name, &snap.Note, &snap.FileCount, &snap.TotalSize, &auto, &locked, &snap.CreatedAt); err != nil {
			return nil, 0, err
		}
		snap.Auto = auto != 0
		snap.Locked = locked != 0
		out = append(out, snap)
	}
	return out, total, rows.Err()
}

// GetSnapshotMeta loads a snapshot's metadata without reading any file data.
func (s *Store) GetSnapshotMeta(userID, gameID, snapshotID int64) (Snapshot, error) {
	var snap Snapshot
	var auto, locked int
	err := s.rdb().QueryRow(`SELECT id,name,note,file_count,total_size,auto,locked,created_at
		FROM save_snapshots WHERE id=? AND user_id=? AND game_id=?`, snapshotID, userID, gameID).
		Scan(&snap.ID, &snap.Name, &snap.Note, &snap.FileCount, &snap.TotalSize, &auto, &locked, &snap.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return snap, errNotFound
	}
	if err != nil {
		return snap, err
	}
	snap.Auto = auto != 0
	snap.Locked = locked != 0
	return snap, nil
}

// GetSnapshotEntriesMeta lists a snapshot's files without loading data. It is
// used by diff/download paths that only need names, sizes and hashes.
func (s *Store) GetSnapshotEntriesMeta(snapshotID int64) ([]SnapshotEntry, error) {
	rows, err := s.rdb().Query(`SELECT name,size,sha256,version FROM save_snapshot_files
		WHERE snapshot_id=? ORDER BY name`, snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []SnapshotEntry{}
	for rows.Next() {
		var f SnapshotEntry
		if err := rows.Scan(&f.Name, &f.Size, &f.SHA256, &f.Version); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

// GetSnapshotFileData reads one snapshot file's payload by hash.
func (s *Store) GetSnapshotFileData(snapshotID int64, name, sha string) ([]byte, error) {
	var data []byte
	err := s.rdb().QueryRow(`SELECT b.data FROM save_snapshot_files f
		JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.snapshot_id=? AND f.name=? AND f.sha256=?`, snapshotID, name, sha).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.decodeBlobData(data)
}

func (s *Store) GetSnapshot(userID, gameID, snapshotID int64) (Snapshot, []SnapshotEntry, error) {
	snap, err := s.GetSnapshotMeta(userID, gameID, snapshotID)
	if err != nil {
		return snap, nil, err
	}
	rows, err := s.rdb().Query(`SELECT f.name,f.size,f.sha256,f.version,b.data
		FROM save_snapshot_files f JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.snapshot_id=? ORDER BY f.name`, snapshotID)
	if err != nil {
		return snap, nil, err
	}
	defer rows.Close()
	files := []SnapshotEntry{}
	for rows.Next() {
		var f SnapshotEntry
		var raw []byte
		if err := rows.Scan(&f.Name, &f.Size, &f.SHA256, &f.Version, &raw); err != nil {
			return snap, nil, err
		}
		plain, err := s.decodeBlobData(raw)
		if err != nil {
			return snap, nil, err
		}
		f.Data = plain
		files = append(files, f)
	}
	return snap, files, rows.Err()
}

// CreateSnapshot freezes all active saves of the user's game into a new snapshot.
// When the per-game snapshot limit is reached, the oldest automatic snapshot is
// evicted to make room for a manual one.
func (s *Store) CreateSnapshot(userID, gameID int64, name, note string, limit int) (Snapshot, error) {
	return s.createSnapshot(userID, gameID, name, note, limit, false, now())
}

func (s *Store) createSnapshot(userID, gameID int64, name, note string, limit int, auto bool, ts int64) (Snapshot, error) {
	var snap Snapshot
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		if limit > 0 {
			for {
				var count int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM save_snapshots WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&count); err != nil {
					return err
				}
				if count < limit {
					break
				}
				res, err := tx.Exec(`DELETE FROM save_snapshots WHERE id = (
					SELECT id FROM save_snapshots WHERE user_id=? AND game_id=? AND auto=1 AND locked=0 ORDER BY id ASC LIMIT 1)`, userID, gameID)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n == 0 {
					return errSnapshotLimit
				}
			}
		}

		var fileCount int
		var total int64
		if err := tx.QueryRow(`SELECT COUNT(*),COALESCE(SUM(size),0) FROM save_files
			WHERE user_id=? AND game_id=? AND deleted_at IS NULL`, userID, gameID).Scan(&fileCount, &total); err != nil {
			return err
		}
		if fileCount == 0 {
			return errNoSaves
		}

		var id int64
		if err := tx.QueryRow(`INSERT INTO save_snapshots(user_id,game_id,name,note,file_count,total_size,auto,created_at)
			VALUES(?,?,?,?,?,?,?,?) RETURNING id`, userID, gameID, name, note, fileCount, total, boolInt(auto), ts).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO save_snapshot_files(snapshot_id,name,size,sha256,version)
			SELECT ?,name,size,sha256,version FROM save_files
			WHERE user_id=? AND game_id=? AND deleted_at IS NULL ORDER BY name`,
			id, userID, gameID); err != nil {
			return err
		}
		snap = Snapshot{ID: id, Name: name, Note: note, FileCount: fileCount, TotalSize: total, Auto: auto, CreatedAt: ts}
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// ImportSnapshot creates a manual snapshot from imported save files (for
// example a previously downloaded snapshot zip). It follows the same snapshot
// limit/eviction rules as CreateSnapshot and stores file content in save_blobs.
func (s *Store) ImportSnapshot(userID, gameID int64, name, note string, files []zipSaveEntry, limit int) (Snapshot, error) {
	type preparedFile struct {
		name string
		sha  string
		data []byte
	}
	seen := map[string]bool{}
	prepared := make([]preparedFile, 0, len(files))
	var total int64
	for _, f := range files {
		if f.Name == "" || seen[f.Name] || !validSaveName(f.Name) {
			return Snapshot{}, fmt.Errorf("invalid snapshot file name: %q", f.Name)
		}
		seen[f.Name] = true
		prepared = append(prepared, preparedFile{name: f.Name, sha: sha256bytes(f.Data), data: f.Data})
		total += int64(len(f.Data))
	}
	if len(prepared) == 0 {
		return Snapshot{}, errNoSaves
	}
	ts := now()
	var snap Snapshot
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		if limit > 0 {
			for {
				var count int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM save_snapshots WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&count); err != nil {
					return err
				}
				if count < limit {
					break
				}
				res, err := tx.Exec(`DELETE FROM save_snapshots WHERE id = (
					SELECT id FROM save_snapshots WHERE user_id=? AND game_id=? AND auto=1 AND locked=0 ORDER BY id ASC LIMIT 1)`, userID, gameID)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n == 0 {
					return errSnapshotLimit
				}
			}
		}
		var id int64
		if err := tx.QueryRow(`INSERT INTO save_snapshots(user_id,game_id,name,note,file_count,total_size,auto,created_at)
			VALUES(?,?,?,?,?,?,0,?) RETURNING id`, userID, gameID, name, note, len(prepared), total, ts).Scan(&id); err != nil {
			return err
		}
		for _, f := range prepared {
			if err := s.putBlobTx(tx, f.sha, f.data); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO save_snapshot_files(snapshot_id,name,size,sha256,version) VALUES(?,?,?,?,?)`,
				id, f.name, len(f.data), f.sha, 0); err != nil {
				return err
			}
		}
		snap = Snapshot{ID: id, Name: name, Note: note, FileCount: len(prepared), TotalSize: total, Auto: false, CreatedAt: ts}
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// CreateAutoSnapshots creates due automatic snapshots for every user/game pair
// with active saves. A new snapshot is only taken when the active save content
// differs from the latest automatic snapshot and the interval has elapsed.
// Automatic snapshots beyond keep are pruned.
func (s *Store) CreateAutoSnapshots(interval time.Duration, keep, limit int, ts int64) (int, error) {
	if interval <= 0 {
		return 0, nil
	}
	if keep < 1 {
		keep = 1
	}
	rows, err := s.rdb().Query(`SELECT DISTINCT user_id, game_id FROM save_files WHERE deleted_at IS NULL ORDER BY user_id, game_id`)
	if err != nil {
		return 0, err
	}
	type pair struct{ userID, gameID int64 }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.userID, &p.gameID); err != nil {
			rows.Close()
			return 0, err
		}
		pairs = append(pairs, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	created := 0
	for _, p := range pairs {
		ok, err := s.createAutoSnapshot(p.userID, p.gameID, interval, keep, limit, ts)
		if err != nil {
			return created, err
		}
		if ok {
			created++
		}
	}
	return created, nil
}

func (s *Store) createAutoSnapshot(userID, gameID int64, interval time.Duration, keep, limit int, ts int64) (bool, error) {
	created := false
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		var lastID, lastCreated int64
		hasLast := true
		err := tx.QueryRow(`SELECT id,created_at FROM save_snapshots WHERE user_id=? AND game_id=? AND auto=1 ORDER BY id DESC LIMIT 1`, userID, gameID).Scan(&lastID, &lastCreated)
		if errors.Is(err, sql.ErrNoRows) {
			hasLast = false
		} else if err != nil {
			return err
		}
		if hasLast && ts-lastCreated < int64(interval.Seconds()) {
			return nil
		}

		rows, err := tx.Query(`SELECT name,size,sha256,version FROM save_files
			WHERE user_id=? AND game_id=? AND deleted_at IS NULL ORDER BY name`, userID, gameID)
		if err != nil {
			return err
		}
		files := []SnapshotEntry{}
		var total int64
		for rows.Next() {
			var f SnapshotEntry
			if err := rows.Scan(&f.Name, &f.Size, &f.SHA256, &f.Version); err != nil {
				rows.Close()
				return err
			}
			total += f.Size
			files = append(files, f)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(files) == 0 {
			return nil
		}

		if hasLast {
			rows, err := tx.Query(`SELECT name,sha256 FROM save_snapshot_files WHERE snapshot_id=? ORDER BY name`, lastID)
			if err != nil {
				return err
			}
			same := true
			i := 0
			for rows.Next() {
				var name, sha string
				if err := rows.Scan(&name, &sha); err != nil {
					rows.Close()
					return err
				}
				if i >= len(files) || files[i].Name != name || files[i].SHA256 != sha {
					same = false
				}
				i++
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				return err
			}
			if same && i == len(files) {
				return nil
			}
		}

		if limit > 0 {
			for {
				var count int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM save_snapshots WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&count); err != nil {
					return err
				}
				if count < limit {
					break
				}
				res, err := tx.Exec(`DELETE FROM save_snapshots WHERE id = (
					SELECT id FROM save_snapshots WHERE user_id=? AND game_id=? AND auto=1 AND locked=0 ORDER BY id ASC LIMIT 1)`, userID, gameID)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n == 0 {
					return nil
				}
			}
		}

		name := "自动快照 " + time.Unix(ts, 0).Format("2006-01-02 15:04:05")
		var id int64
		if err := tx.QueryRow(`INSERT INTO save_snapshots(user_id,game_id,name,note,file_count,total_size,auto,created_at)
			VALUES(?,?,?,?,?,?,1,?) RETURNING id`, userID, gameID, name, "", len(files), total, ts).Scan(&id); err != nil {
			return err
		}
		for _, f := range files {
			if _, err := tx.Exec(`INSERT INTO save_snapshot_files(snapshot_id,name,size,sha256,version) VALUES(?,?,?,?,?)`,
				id, f.Name, f.Size, f.SHA256, f.Version); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM save_snapshots WHERE user_id=? AND game_id=? AND auto=1 AND locked=0 AND id NOT IN (
			SELECT id FROM save_snapshots WHERE user_id=? AND game_id=? AND auto=1 ORDER BY id DESC LIMIT ?)`,
			userID, gameID, userID, gameID, keep); err != nil {
			return err
		}
		if _, err := s.enforceAutoSnapshotSizeTx(tx, userID, gameID, id); err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return created, nil
}

// enforceAutoSnapshotSizeTx prunes the oldest unlocked automatic snapshots of
// a user+game until their total logical size fits the configured cap. keepID
// (the newest or just-created automatic snapshot) is never deleted, and locked
// snapshots are skipped. Returns the number of deleted snapshots.
func (s *Store) enforceAutoSnapshotSizeTx(tx *sql.Tx, userID, gameID, keepID int64) (int64, error) {
	maxBytes := s.RetentionLimits().AutoSnapshotMaxBytes
	if maxBytes <= 0 {
		return 0, nil
	}
	var total int64
	if err := tx.QueryRow(`SELECT COALESCE(SUM(total_size),0) FROM save_snapshots
		WHERE user_id=? AND game_id=? AND auto=1`, userID, gameID).Scan(&total); err != nil {
		return 0, err
	}
	if total <= maxBytes {
		return 0, nil
	}
	rows, err := tx.Query(`SELECT id,total_size FROM save_snapshots
		WHERE user_id=? AND game_id=? AND auto=1 AND locked=0 AND id<>?
		ORDER BY id ASC`, userID, gameID, keepID)
	if err != nil {
		return 0, err
	}
	type candidate struct{ id, size int64 }
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.size); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	var deleted int64
	for _, c := range candidates {
		if total <= maxBytes {
			break
		}
		res, err := tx.Exec(`DELETE FROM save_snapshots WHERE id=?`, c.id)
		if err != nil {
			return deleted, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total -= c.size
			deleted += n
		}
	}
	return deleted, nil
}

// EnforceRetentionLimits applies configured size caps to existing automatic
// snapshots and per-file revision history. It is called from maintenance so
// newly lowered limits take effect without waiting for new writes.
func (s *Store) EnforceRetentionLimits() (snapshotsDeleted, revisionsDeleted int64, err error) {
	limits := s.RetentionLimits()
	if limits.AutoSnapshotMaxBytes <= 0 && limits.HistoryFileMaxBytes <= 0 {
		return 0, 0, nil
	}
	snapshotGamesByUser := map[int64][]int64{}
	revisionFilesByUser := map[int64][]int64{}
	if limits.AutoSnapshotMaxBytes > 0 {
		rows, err := s.rdb().Query(`SELECT DISTINCT user_id, game_id FROM save_snapshots WHERE auto=1 ORDER BY user_id, game_id`)
		if err != nil {
			return 0, 0, err
		}
		for rows.Next() {
			var uid, gid int64
			if err := rows.Scan(&uid, &gid); err != nil {
				rows.Close()
				return 0, 0, err
			}
			snapshotGamesByUser[uid] = append(snapshotGamesByUser[uid], gid)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if err := rows.Close(); err != nil {
			return 0, 0, err
		}
	}
	if limits.HistoryFileMaxBytes > 0 {
		rows, err := s.rdb().Query(`SELECT DISTINCT f.user_id, r.save_file_id
			FROM save_revisions r JOIN save_files f ON f.id=r.save_file_id
			ORDER BY f.user_id, r.save_file_id`)
		if err != nil {
			return 0, 0, err
		}
		for rows.Next() {
			var uid, fileID int64
			if err := rows.Scan(&uid, &fileID); err != nil {
				rows.Close()
				return 0, 0, err
			}
			revisionFilesByUser[uid] = append(revisionFilesByUser[uid], fileID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if err := rows.Close(); err != nil {
			return 0, 0, err
		}
	}
	userSet := map[int64]bool{}
	for uid := range snapshotGamesByUser {
		userSet[uid] = true
	}
	for uid := range revisionFilesByUser {
		userSet[uid] = true
	}
	users := make([]int64, 0, len(userSet))
	for uid := range userSet {
		users = append(users, uid)
	}
	sort.Slice(users, func(i, j int) bool { return users[i] < users[j] })
	for _, uid := range users {
		var txSnapshots, txRevisions int64
		err := s.withTx(func(tx *sql.Tx) error {
			if err := s.lockUserTx(tx, uid); err != nil {
				return err
			}
			for _, gid := range snapshotGamesByUser[uid] {
				var newest int64
				err := tx.QueryRow(`SELECT id FROM save_snapshots
					WHERE user_id=? AND game_id=? AND auto=1 ORDER BY id DESC LIMIT 1`, uid, gid).Scan(&newest)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
				n, err := s.enforceAutoSnapshotSizeTx(tx, uid, gid, newest)
				if err != nil {
					return err
				}
				txSnapshots += n
			}
			for _, fileID := range revisionFilesByUser[uid] {
				n, err := trimRevisionsToBytes(tx, fileID, limits.HistoryFileMaxBytes)
				if err != nil {
					return err
				}
				txRevisions += n
			}
			return nil
		})
		if err != nil {
			return snapshotsDeleted, revisionsDeleted, err
		}
		snapshotsDeleted += txSnapshots
		revisionsDeleted += txRevisions
	}
	return snapshotsDeleted, revisionsDeleted, nil
}

// RunAutoSnapshots creates due automatic snapshots using the configured interval.
func (a *App) RunAutoSnapshots(ts time.Time) (int, error) {
	if a.cfg.AutoSnapshotHours <= 0 {
		return 0, nil
	}
	return a.store.CreateAutoSnapshots(time.Duration(a.cfg.AutoSnapshotHours)*time.Hour, a.cfg.AutoSnapshotKeep, a.cfg.SnapshotLimit, ts.Unix())
}

func (s *Store) DeleteSnapshot(userID, gameID, snapshotID int64, force bool) error {
	return s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		var locked int
		err := tx.QueryRow(`SELECT locked FROM save_snapshots WHERE id=? AND user_id=? AND game_id=?`, snapshotID, userID, gameID).Scan(&locked)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if locked != 0 && !force {
			return errSnapshotLocked
		}
		_, err = tx.Exec(`DELETE FROM save_snapshots WHERE id=? AND user_id=? AND game_id=?`, snapshotID, userID, gameID)
		return err
	})
}

// UpdateSnapshot edits a snapshot's name, note and locked flag.
func (s *Store) UpdateSnapshot(userID, gameID, snapshotID int64, name, note string, locked bool) (Snapshot, error) {
	var snap Snapshot
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE save_snapshots SET name=?, note=?, locked=? WHERE id=? AND user_id=? AND game_id=?`,
			name, note, boolInt(locked), snapshotID, userID, gameID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		var auto, lockedInt int
		err = tx.QueryRow(`SELECT id,name,note,file_count,total_size,auto,locked,created_at
			FROM save_snapshots WHERE id=? AND user_id=? AND game_id=?`, snapshotID, userID, gameID).
			Scan(&snap.ID, &snap.Name, &snap.Note, &snap.FileCount, &snap.TotalSize, &auto, &lockedInt, &snap.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		snap.Auto = auto != 0
		snap.Locked = lockedInt != 0
		return nil
	})
	return snap, err
}

// RestoreSnapshot rolls the game's cloud saves back to exactly the snapshot's
// file set: snapshot files get new versions (reason "snapshot") and active
// files created after the snapshot are tombstoned. Existing history is kept.
func (s *Store) RestoreSnapshot(userID, gameID, snapshotID int64, keep int) ([]string, []string, error) {
	var restoredResult, removedResult []string
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}

		var exists int64
		if err := tx.QueryRow(`SELECT id FROM save_snapshots WHERE id=? AND user_id=? AND game_id=?`, snapshotID, userID, gameID).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errNotFound
			}
			return err
		}

		rows, err := tx.Query(`SELECT f.name,f.size,f.sha256
			FROM save_snapshot_files f WHERE f.snapshot_id=? ORDER BY f.name`, snapshotID)
		if err != nil {
			return err
		}
		snapFiles := []SnapshotEntry{}
		snapSet := map[string]bool{}
		var snapTotal int64
		for rows.Next() {
			var f SnapshotEntry
			if err := rows.Scan(&f.Name, &f.Size, &f.SHA256); err != nil {
				rows.Close()
				return err
			}
			snapFiles = append(snapFiles, f)
			snapSet[f.Name] = true
			snapTotal += f.Size
		}
		if err := rows.Close(); err != nil {
			return err
		}

		// Enforce quota against the post-restore total (other games + snapshot size).
		var quota int64
		if err := tx.QueryRow(`SELECT quota_bytes FROM users WHERE id=?`, userID).Scan(&quota); err != nil {
			return err
		}
		if quota > 0 {
			var other int64
			if err := tx.QueryRow(`SELECT COALESCE(SUM(size),0) FROM save_files
				WHERE user_id=? AND game_id<>? AND deleted_at IS NULL`, userID, gameID).Scan(&other); err != nil {
				return err
			}
			if other+snapTotal > quota {
				return errQuotaExceeded
			}
		}
		var runtimeRaw string
		if err := tx.QueryRow(`SELECT runtime_config FROM games WHERE id=?`, gameID).Scan(&runtimeRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if gameQuota := runtimeConfigMBBytes(parseRuntimeConfig(runtimeRaw).SaveQuotaMB); gameQuota > 0 && snapTotal > gameQuota {
			return errQuotaExceeded
		}

		type curFile struct {
			id      int64
			version int64
			sha256  string
			deleted bool
		}
		cur := map[string]curFile{}
		rows, err = tx.Query(`SELECT id,name,version,sha256,deleted_at FROM save_files WHERE user_id=? AND game_id=?`, userID, gameID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, version int64
			var name, sha string
			var deleted sql.NullInt64
			if err := rows.Scan(&id, &name, &version, &sha, &deleted); err != nil {
				rows.Close()
				return err
			}
			cur[name] = curFile{id: id, version: version, sha256: sha, deleted: deleted.Valid}
		}
		if err := rows.Close(); err != nil {
			return err
		}

		ts := now()
		restored := []string{}
		removed := []string{}
		for _, f := range snapFiles {
			c, ok := cur[f.Name]
			if !ok {
				var id int64
				if err := tx.QueryRow(`INSERT INTO save_files(user_id,game_id,name,size,sha256,version,deleted_at,created_at,updated_at)
					VALUES(?,?,?,?,?,1,NULL,?,?) RETURNING id`, userID, gameID, f.Name, f.Size, f.SHA256, ts, ts).Scan(&id); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,size,sha256,reason,created_at)
					VALUES(?,?,?,?,?,?)`, id, 1, f.Size, f.SHA256, "snapshot", ts); err != nil {
					return err
				}
				restored = append(restored, f.Name)
				continue
			}
			if !c.deleted && c.sha256 == f.SHA256 {
				continue
			}
			newVersion := c.version + 1
			if _, err := tx.Exec(`UPDATE save_files SET size=?, sha256=?, version=?, deleted_at=NULL, updated_at=? WHERE id=?`,
				f.Size, f.SHA256, newVersion, ts, c.id); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,size,sha256,reason,created_at)
				VALUES(?,?,?,?,?,?)`, c.id, newVersion, f.Size, f.SHA256, "snapshot", ts); err != nil {
				return err
			}
			if err := s.trimRevisions(tx, c.id, keep); err != nil {
				return err
			}
			restored = append(restored, f.Name)
		}

		for name, c := range cur {
			if snapSet[name] || c.deleted {
				continue
			}
			newVersion := c.version + 1
			if _, err := tx.Exec(`UPDATE save_files SET version=?, deleted_at=?, updated_at=? WHERE id=?`, newVersion, ts, ts, c.id); err != nil {
				return err
			}
			removed = append(removed, name)
		}

		sort.Strings(restored)
		sort.Strings(removed)
		restoredResult = restored
		removedResult = removed
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	s.invalidateBoot(userID, gameID)
	return restoredResult, removedResult, nil
}

// RestoreSnapshotFile restores a single save file from a snapshot as a new
// version, leaving all other active saves untouched.
func (s *Store) RestoreSnapshotFile(userID, gameID, snapshotID int64, name string, keep int) (SaveMeta, bool, error) {
	var meta SaveMeta
	restored := false
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}
		var exists int64
		if err := tx.QueryRow(`SELECT id FROM save_snapshots WHERE id=? AND user_id=? AND game_id=?`, snapshotID, userID, gameID).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errNotFound
			}
			return err
		}
		var size int64
		var sha string
		err := tx.QueryRow(`SELECT size,sha256 FROM save_snapshot_files WHERE snapshot_id=? AND name=?`, snapshotID, name).Scan(&size, &sha)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		var fileID, version int64
		var curSha string
		var deleted sql.NullInt64
		ts := now()
		err = tx.QueryRow(`SELECT id,version,sha256,deleted_at FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).
			Scan(&fileID, &version, &curSha, &deleted)
		if errors.Is(err, sql.ErrNoRows) {
			if err := checkQuota(tx, userID, gameID, 0, size); err != nil {
				return err
			}
			if err := tx.QueryRow(`INSERT INTO save_files(user_id,game_id,name,size,sha256,version,deleted_at,created_at,updated_at)
				VALUES(?,?,?,?,?,1,NULL,?,?) RETURNING id`, userID, gameID, name, size, sha, ts, ts).Scan(&fileID); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,size,sha256,reason,created_at)
				VALUES(?,?,?,?,?,?)`, fileID, 1, size, sha, "snapshot", ts); err != nil {
				return err
			}
			version = 1
			restored = true
		} else if err != nil {
			return err
		} else {
			if !deleted.Valid && curSha == sha {
				meta = SaveMeta{ID: fileID, Name: name, Size: size, SHA256: sha, Version: version, UpdatedAt: ts}
				return nil
			}
			if err := checkQuota(tx, userID, gameID, fileID, size); err != nil {
				return err
			}
			newVersion := version + 1
			if _, err := tx.Exec(`UPDATE save_files SET size=?, sha256=?, version=?, deleted_at=NULL, updated_at=? WHERE id=?`,
				size, sha, newVersion, ts, fileID); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,size,sha256,reason,created_at)
				VALUES(?,?,?,?,?,?)`, fileID, newVersion, size, sha, "snapshot", ts); err != nil {
				return err
			}
			if err := s.trimRevisions(tx, fileID, keep); err != nil {
				return err
			}
			version = newVersion
			restored = true
		}
		meta = SaveMeta{ID: fileID, Name: name, Size: size, SHA256: sha, Version: version, CreatedAt: ts, UpdatedAt: ts}
		return nil
	})
	if err != nil {
		return SaveMeta{}, false, err
	}
	if restored {
		s.invalidateBoot(userID, gameID)
	}
	return meta, restored, nil
}
