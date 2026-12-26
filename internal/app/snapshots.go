package app

import (
	"archive/zip"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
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

// GetSnapshotFileData reads one snapshot file's payload by hash, with an inline
// row fallback for legacy databases.
func (s *Store) GetSnapshotFileData(snapshotID int64, name, sha string) ([]byte, error) {
	data, err := s.blobDataBySHA(sha)
	if !errors.Is(err, errNotFound) {
		return data, err
	}
	err = s.rdb().QueryRow(`SELECT COALESCE(b.data,f.data) FROM save_snapshot_files f
		LEFT JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.snapshot_id=? AND f.name=? AND f.sha256=?`, snapshotID, name, sha).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return data, err
}

func (s *Store) GetSnapshot(userID, gameID, snapshotID int64) (Snapshot, []SnapshotEntry, error) {
	snap, err := s.GetSnapshotMeta(userID, gameID, snapshotID)
	if err != nil {
		return snap, nil, err
	}
	rows, err := s.rdb().Query(`SELECT f.name,f.size,f.sha256,f.version,COALESCE(b.data,f.data)
		FROM save_snapshot_files f LEFT JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.snapshot_id=? ORDER BY f.name`, snapshotID)
	if err != nil {
		return snap, nil, err
	}
	defer rows.Close()
	files := []SnapshotEntry{}
	for rows.Next() {
		var f SnapshotEntry
		if err := rows.Scan(&f.Name, &f.Size, &f.SHA256, &f.Version, &f.Data); err != nil {
			return snap, nil, err
		}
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

		// Copy legacy inline data (if any) into save_blobs before linking rows.
		if _, err := tx.Exec(`INSERT INTO save_blobs(sha256,data,size)
			SELECT sha256,data,size FROM save_files
			WHERE user_id=? AND game_id=? AND deleted_at IS NULL AND length(data)>0
			ON CONFLICT(sha256) DO NOTHING`, userID, gameID); err != nil {
			return err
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
		if _, err := tx.Exec(`INSERT INTO save_snapshot_files(snapshot_id,name,data,size,sha256,version)
			SELECT ?,name,?,size,sha256,version FROM save_files
			WHERE user_id=? AND game_id=? AND deleted_at IS NULL ORDER BY name`,
			id, emptyBlob, userID, gameID); err != nil {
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
			if err := putBlobTx(tx, f.sha, f.data); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO save_snapshot_files(snapshot_id,name,data,size,sha256,version) VALUES(?,?,?,?,?,?)`,
				id, f.name, emptyBlob, len(f.data), f.sha, 0); err != nil {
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
			if _, err := tx.Exec(`INSERT INTO save_snapshot_files(snapshot_id,name,data,size,sha256,version) VALUES(?,?,?,?,?,?)`,
				id, f.Name, emptyBlob, f.Size, f.SHA256, f.Version); err != nil {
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
	var locked int
	err := s.db.QueryRow(`SELECT locked FROM save_snapshots WHERE id=? AND user_id=? AND game_id=?`, snapshotID, userID, gameID).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if locked != 0 && !force {
		return errSnapshotLocked
	}
	_, err = s.db.Exec(`DELETE FROM save_snapshots WHERE id=? AND user_id=? AND game_id=?`, snapshotID, userID, gameID)
	return err
}

// UpdateSnapshot edits a snapshot's name, note and locked flag.
func (s *Store) UpdateSnapshot(userID, gameID, snapshotID int64, name, note string, locked bool) (Snapshot, error) {
	res, err := s.db.Exec(`UPDATE save_snapshots SET name=?, note=?, locked=? WHERE id=? AND user_id=? AND game_id=?`,
		name, note, boolInt(locked), snapshotID, userID, gameID)
	if err != nil {
		return Snapshot{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Snapshot{}, errNotFound
	}
	snap, err := s.GetSnapshotMeta(userID, gameID, snapshotID)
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

		// Ensure legacy inline snapshot data is present in save_blobs before rows
		// are linked; normal saves are already content-addressed.
		if _, err := tx.Exec(`INSERT INTO save_blobs(sha256,data,size)
			SELECT sha256,data,size FROM save_snapshot_files
			WHERE snapshot_id=? AND length(data)>0
			ON CONFLICT(sha256) DO NOTHING`, snapshotID); err != nil {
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
				if err := tx.QueryRow(`INSERT INTO save_files(user_id,game_id,name,data,size,sha256,version,deleted_at,created_at,updated_at)
					VALUES(?,?,?,?,?,?,1,NULL,?,?) RETURNING id`, userID, gameID, f.Name, emptyBlob, f.Size, f.SHA256, ts, ts).Scan(&id); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,data,size,sha256,reason,created_at)
					VALUES(?,?,?,?,?,?,?)`, id, 1, emptyBlob, f.Size, f.SHA256, "snapshot", ts); err != nil {
					return err
				}
				restored = append(restored, f.Name)
				continue
			}
			if !c.deleted && c.sha256 == f.SHA256 {
				continue
			}
			newVersion := c.version + 1
			if _, err := tx.Exec(`UPDATE save_files SET data=?, size=?, sha256=?, version=?, deleted_at=NULL, updated_at=? WHERE id=?`,
				emptyBlob, f.Size, f.SHA256, newVersion, ts, c.id); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,data,size,sha256,reason,created_at)
				VALUES(?,?,?,?,?,?,?)`, c.id, newVersion, emptyBlob, f.Size, f.SHA256, "snapshot", ts); err != nil {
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

// ---------- API handlers ----------

func (a *App) handleSnapshots(w http.ResponseWriter, r *http.Request, gameID int64, parts []string) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	game, ok := a.gameAccess(w, r, u, gameID)
	if !ok {
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	if len(parts) == 0 || parts[0] == "" {
		switch r.Method {
		case http.MethodGet:
			snaps, err := a.store.ListSnapshots(u.ID, gameID)
			if err != nil {
				writeError(w, 500, "读取快照失败")
				return
			}
			writeJSON(w, 200, map[string]any{
				"snapshots":               snaps,
				"limit":                   a.cfg.SnapshotLimit,
				"auto_snapshot_max_bytes": a.cfg.autoSnapshotMaxBytes(),
			})
		case http.MethodPost:
			a.createSnapshot(w, r, u, gameID)
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if parts[0] == "import" && len(parts) == 1 {
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		a.importSnapshot(w, r, u, gameID)
		return
	}
	if parts[0] == "batch-delete" && len(parts) == 1 {
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		a.handleSnapshotsBatchDelete(w, r, u, u.ID, gameID, "snapshot_batch_delete", fmt.Sprintf("游戏 #%d", gameID))
		return
	}
	if parts[0] == "diff" && len(parts) == 1 {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		a.snapshotDiff(w, r, u, game, gameID)
		return
	}
	sid, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的快照 ID")
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodPatch:
		a.updateSnapshot(w, r, u, gameID, sid)
	case len(parts) == 1 && r.Method == http.MethodDelete:
		force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
		if err := a.store.DeleteSnapshot(u.ID, gameID, sid, force); errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		} else if errors.Is(err, errSnapshotLocked) {
			writeError(w, 409, "快照已锁定，请先解锁或确认强制删除")
			return
		} else if err != nil {
			writeError(w, 500, "删除快照失败")
			return
		}
		a.audit(r, &u, "", "snapshot_delete", fmt.Sprintf("游戏 #%d：删除快照 #%d", gameID, sid))
		writeJSON(w, 200, map[string]any{"ok": true})
	case len(parts) == 2 && parts[1] == "restore" && r.Method == http.MethodPost:
		if !a.checkDiskSpace(w, a.cfg.DataDir, 0) {
			return
		}
		if a.gameSavesDisabled(game) {
			writeError(w, 403, "该游戏已禁用存档")
			return
		}
		restored, removed, err := a.store.RestoreSnapshot(u.ID, gameID, sid, a.cfg.HistoryKeep)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		}
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法回滚该快照")
			return
		}
		if err != nil {
			writeError(w, 500, "回滚快照失败")
			return
		}
		a.audit(r, &u, "", "snapshot_restore", fmt.Sprintf("游戏 #%d：回滚快照 #%d（恢复 %d，移除 %d）", gameID, sid, len(restored), len(removed)))
		writeJSON(w, 200, map[string]any{"restored": restored, "removed": removed})
	case len(parts) == 2 && parts[1] == "download" && r.Method == http.MethodGet:
		snap, err := a.store.GetSnapshotMeta(u.ID, gameID, sid)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取快照失败")
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="game-%d-snapshot-%d.zip"`, gameID, snap.ID))
		w.Header().Set("Cache-Control", "no-store")
		zw := zip.NewWriter(w)
		if _, err := a.store.WriteSnapshotZip(zw, snap.ID); err != nil {
			_ = zw.Close()
			return
		}
		_ = zw.Close()
	default:
		writeError(w, 404, "not found")
	}
}

func (a *App) createSnapshot(w http.ResponseWriter, r *http.Request, u User, gameID int64) {
	if !a.checkDiskSpace(w, a.cfg.DataDir, 0) {
		return
	}
	var req struct {
		Name string `json:"name"`
		Note string `json:"note"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "快照 " + time.Now().Format("2006-01-02 15:04:05")
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(name) > 120 {
		writeError(w, 400, "快照名称不能超过 120 个字符")
		return
	}
	if utf8.RuneCountInString(note) > 500 {
		writeError(w, 400, "快照备注不能超过 500 个字符")
		return
	}
	snap, err := a.store.CreateSnapshot(u.ID, gameID, name, note, a.cfg.SnapshotLimit)
	if errors.Is(err, errNoSaves) {
		writeError(w, 400, "当前没有可快照的云端存档")
		return
	}
	if errors.Is(err, errSnapshotLimit) {
		writeError(w, 409, "快照数量已达上限（"+strconv.Itoa(a.cfg.SnapshotLimit)+" 个），请先删除旧快照")
		return
	}
	if err != nil {
		writeError(w, 500, "创建快照失败")
		return
	}
	a.audit(r, &u, "", "snapshot_create", fmt.Sprintf("游戏 #%d：创建快照 #%d（%s，%d 个文件）", gameID, snap.ID, snap.Name, snap.FileCount))
	writeJSON(w, 201, map[string]any{"snapshot": snap})
}

// importSnapshot accepts a multipart upload containing a snapshot zip (the
// same format as the snapshot download endpoint) and creates a new manual
// snapshot from its save files.
func (a *App) importSnapshot(w http.ResponseWriter, r *http.Request, u User, gameID int64) {
	if !a.checkDiskSpace(w, a.cfg.DataDir, requestContentLengthNeed(r)) {
		return
	}
	maxTotal := a.cfg.MaxSaveBytes * 20
	const maxImportTotalBytes int64 = 128 << 20
	if maxTotal > maxImportTotalBytes {
		maxTotal = maxImportTotalBytes
	}
	if maxTotal < a.cfg.MaxSaveBytes {
		maxTotal = a.cfg.MaxSaveBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTotal)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, 400, "请使用 multipart/form-data 上传快照 zip")
		return
	}
	var name, note string
	var files []zipSaveEntry
	gotArchive := false
	for count := 0; count < 20; count++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeError(w, 413, "上传内容过大或格式错误")
			return
		}
		field := part.FormName()
		switch field {
		case "name":
			b, readErr := io.ReadAll(io.LimitReader(part, 1025))
			part.Close()
			if readErr != nil {
				writeError(w, 400, "读取上传内容失败")
				return
			}
			name = strings.TrimSpace(string(b))
		case "note":
			b, readErr := io.ReadAll(io.LimitReader(part, 4097))
			part.Close()
			if readErr != nil {
				writeError(w, 400, "读取上传内容失败")
				return
			}
			note = strings.TrimSpace(string(b))
		default:
			if gotArchive {
				part.Close()
				writeError(w, 400, "一次只能导入一个快照压缩包")
				return
			}
			var collected []zipSaveEntry
			_, status, msg := importZipFromReader(part, a.cfg.MaxSaveBytes, maxTotal, func(fileName string, data []byte) error {
				collected = append(collected, zipSaveEntry{Name: fileName, Data: data})
				return nil
			})
			part.Close()
			if status != 0 {
				writeError(w, status, msg)
				return
			}
			if len(collected) == 0 {
				writeError(w, 400, "快照压缩包中没有有效的存档文件")
				return
			}
			files = collected
			gotArchive = true
		}
	}
	if !gotArchive || len(files) == 0 {
		writeError(w, 400, "快照压缩包中没有有效的存档文件")
		return
	}
	if name == "" {
		name = "导入快照 " + time.Now().Format("2006-01-02 15:04:05")
	}
	if utf8.RuneCountInString(name) > 120 {
		writeError(w, 400, "快照名称不能超过 120 个字符")
		return
	}
	if utf8.RuneCountInString(note) > 500 {
		writeError(w, 400, "快照备注不能超过 500 个字符")
		return
	}
	snap, err := a.store.ImportSnapshot(u.ID, gameID, name, note, files, a.cfg.SnapshotLimit)
	if errors.Is(err, errSnapshotLimit) {
		writeError(w, 409, "快照数量已达上限（"+strconv.Itoa(a.cfg.SnapshotLimit)+" 个），请先删除旧快照")
		return
	}
	if err != nil {
		writeError(w, 500, "创建快照失败")
		return
	}
	a.audit(r, &u, "", "snapshot_import", fmt.Sprintf("游戏 #%d：导入快照 #%d（%s，%d 个文件）", gameID, snap.ID, snap.Name, snap.FileCount))
	writeJSON(w, 201, map[string]any{"snapshot": snap})
}

func (a *App) updateSnapshot(w http.ResponseWriter, r *http.Request, u User, gameID, sid int64) {
	var req struct {
		Name   *string `json:"name"`
		Note   *string `json:"note"`
		Locked *bool   `json:"locked"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	snap, err := a.store.GetSnapshotMeta(u.ID, gameID, sid)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "快照不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取快照失败")
		return
	}
	name := snap.Name
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if name == "" || utf8.RuneCountInString(name) > 120 {
			writeError(w, 400, "快照名称需为 1-120 个字符")
			return
		}
	}
	note := snap.Note
	if req.Note != nil {
		note = strings.TrimSpace(*req.Note)
		if utf8.RuneCountInString(note) > 500 {
			writeError(w, 400, "快照备注不能超过 500 个字符")
			return
		}
	}
	locked := snap.Locked
	if req.Locked != nil {
		locked = *req.Locked
	}
	updated, err := a.store.UpdateSnapshot(u.ID, gameID, sid, name, note, locked)
	if err != nil {
		writeError(w, 500, "保存快照失败")
		return
	}
	a.audit(r, &u, "", "snapshot_update", fmt.Sprintf("游戏 #%d：更新快照 #%d（锁定=%t）", gameID, sid, locked))
	writeJSON(w, 200, map[string]any{"snapshot": updated})
}
