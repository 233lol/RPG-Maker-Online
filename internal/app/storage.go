package app

import (
	"database/sql"
	"errors"
	"rpgmaker-online/internal/config"
	"strings"
)

var (
	errStorageLimit   = errors.New("storage limit exceeded")
	errStorageInvalid = errors.New("invalid storage key")
)

const (
	storageMaxKeyLen     = 512
	storageMaxValueBytes = config.StorageMaxValueBytes
	storageMaxEntries    = config.StorageMaxEntries
	storageMaxTotalBytes = config.StorageMaxTotalBytes
)

// StorageEntry is a single synced plugin storage key/value pair.
type StorageEntry struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Version int64  `json:"version"`
	Deleted bool   `json:"deleted,omitempty"`
}

// StorageChange is a client change carrying the version it was based on.
type StorageChange struct {
	Key         string  `json:"key"`
	Value       *string `json:"value"`
	BaseVersion int64   `json:"base_version"`
}

type StorageUpdateResult struct {
	Applied   []StorageEntry `json:"applied"`
	Conflicts []StorageEntry `json:"conflicts"`
}

func validStorageKey(key string) bool {
	if key == "" || len(key) > storageMaxKeyLen {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] == 0 {
			return false
		}
	}
	return true
}

func (s *Store) ListStorage(userID, gameID int64) ([]StorageEntry, error) {
	rows, err := s.rdb().Query(`SELECT storage_key,value,version FROM game_storage
		WHERE user_id=? AND game_id=? ORDER BY storage_key`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StorageEntry{}
	for rows.Next() {
		var e StorageEntry
		if err := rows.Scan(&e.Key, &e.Value, &e.Version); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// StorageVersion is a lightweight storage key/version pair used to compute
// boot snapshot fingerprints without reading stored values.
type StorageVersion struct {
	Key     string
	Version int64
}

func (s *Store) ListStorageVersions(userID, gameID int64) ([]StorageVersion, error) {
	rows, err := s.rdb().Query(`SELECT storage_key,version FROM game_storage
		WHERE user_id=? AND game_id=? ORDER BY storage_key`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StorageVersion{}
	for rows.Next() {
		var v StorageVersion
		if err := rows.Scan(&v.Key, &v.Version); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ApplyStorageChanges applies optimistic-concurrency per-key changes for a
// user's plugin storage. Conflicting keys are returned with their current state.
func (s *Store) ApplyStorageChanges(userID, gameID int64, changes []StorageChange) (StorageUpdateResult, error) {
	res := StorageUpdateResult{Applied: []StorageEntry{}, Conflicts: []StorageEntry{}}
	if len(changes) == 0 {
		return res, nil
	}
	limits := s.StorageLimits()
	if len(changes) > limits.MaxEntries*2 {
		return res, errStorageLimit
	}
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, userID); err != nil {
			return err
		}

		type existingRow struct {
			version int64
			size    int
		}
		existing := map[string]existingRow{}
		rows, err := tx.Query(`SELECT storage_key,version,`+s.storageValueBytesExpr()+` FROM game_storage WHERE user_id=? AND game_id=?`, userID, gameID)
		if err != nil {
			return err
		}
		count, total := 0, 0
		for rows.Next() {
			var key string
			var row existingRow
			if err := rows.Scan(&key, &row.version, &row.size); err != nil {
				rows.Close()
				return err
			}
			existing[key] = row
			count++
			total += row.size
		}
		if err := rows.Close(); err != nil {
			return err
		}

		ts := now()
		for _, ch := range changes {
			if !validStorageKey(ch.Key) {
				return errStorageInvalid
			}
			cur, ok := existing[ch.Key]
			if (ok && cur.version != ch.BaseVersion) || (!ok && ch.BaseVersion != 0) {
				if ok {
					var val string
					if err := tx.QueryRow(`SELECT value FROM game_storage WHERE user_id=? AND game_id=? AND storage_key=?`, userID, gameID, ch.Key).Scan(&val); err != nil {
						if errors.Is(err, sql.ErrNoRows) {
							res.Conflicts = append(res.Conflicts, StorageEntry{Key: ch.Key, Version: 0, Deleted: true})
							continue
						}
						return err
					}
					res.Conflicts = append(res.Conflicts, StorageEntry{Key: ch.Key, Value: val, Version: cur.version})
				} else {
					res.Conflicts = append(res.Conflicts, StorageEntry{Key: ch.Key, Version: 0, Deleted: true})
				}
				continue
			}
			if ch.Value == nil {
				if ok {
					var oldVal string
					if err := tx.QueryRow(`SELECT value FROM game_storage WHERE user_id=? AND game_id=? AND storage_key=?`, userID, gameID, ch.Key).Scan(&oldVal); err == nil {
						if err := recordStorageHistoryTx(tx, userID, gameID, ch.Key, cur.version, oldVal, ts); err != nil {
							return err
						}
					} else if !errors.Is(err, sql.ErrNoRows) {
						return err
					}
					if _, err := tx.Exec(`DELETE FROM game_storage WHERE user_id=? AND game_id=? AND storage_key=?`, userID, gameID, ch.Key); err != nil {
						return err
					}
					delete(existing, ch.Key)
					count--
					total -= cur.size
					res.Applied = append(res.Applied, StorageEntry{Key: ch.Key, Version: cur.version + 1, Deleted: true})
				} else {
					res.Applied = append(res.Applied, StorageEntry{Key: ch.Key, Version: 0, Deleted: true})
				}
				continue
			}
			val := *ch.Value
			if len(val) > limits.MaxValueBytes {
				return errStorageLimit
			}
			newSize := len(val)
			if !ok && count+1 > limits.MaxEntries {
				return errStorageLimit
			}
			if ok {
				if total-cur.size+newSize > limits.MaxTotalBytes {
					return errStorageLimit
				}
			} else if total+newSize > limits.MaxTotalBytes {
				return errStorageLimit
			}
			newVersion := cur.version + 1
			if ok {
				var oldVal string
				if err := tx.QueryRow(`SELECT value FROM game_storage WHERE user_id=? AND game_id=? AND storage_key=?`, userID, gameID, ch.Key).Scan(&oldVal); err == nil {
					if err := recordStorageHistoryTx(tx, userID, gameID, ch.Key, cur.version, oldVal, ts); err != nil {
						return err
					}
				} else if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if _, err := tx.Exec(`UPDATE game_storage SET value=?, version=?, updated_at=? WHERE user_id=? AND game_id=? AND storage_key=?`,
					val, newVersion, ts, userID, gameID, ch.Key); err != nil {
					return err
				}
				total = total - cur.size + newSize
				existing[ch.Key] = existingRow{version: newVersion, size: newSize}
			} else {
				if _, err := tx.Exec(`INSERT INTO game_storage(user_id,game_id,storage_key,value,version,updated_at) VALUES(?,?,?,?,?,?)`,
					userID, gameID, ch.Key, val, newVersion, ts); err != nil {
					return err
				}
				count++
				total += newSize
				existing[ch.Key] = existingRow{version: newVersion, size: newSize}
			}
			res.Applied = append(res.Applied, StorageEntry{Key: ch.Key, Value: val, Version: newVersion})
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	s.invalidateBoot(userID, gameID)
	return res, nil
}

const storageHistoryMaxPerGame = 500

func recordStorageHistoryTx(tx *sql.Tx, userID, gameID int64, key string, version int64, value string, ts int64) error {
	if _, err := tx.Exec(`INSERT INTO game_storage_history(user_id,game_id,storage_key,version,value,size_bytes,deleted,created_at)
		VALUES(?,?,?,?,?,?,0,?)`, userID, gameID, key, version, value, len(value), ts); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM game_storage_history WHERE user_id=? AND game_id=? AND id NOT IN (
		SELECT id FROM game_storage_history WHERE user_id=? AND game_id=? ORDER BY id DESC LIMIT ?)`,
		userID, gameID, userID, gameID, storageHistoryMaxPerGame)
	return err
}

// StorageHistoryEntry is one historical version of a plugin storage key.
type StorageHistoryEntry struct {
	ID        int64  `json:"id"`
	Key       string `json:"key"`
	Version   int64  `json:"version"`
	Size      int    `json:"size"`
	Value     string `json:"value,omitempty"`
	Deleted   bool   `json:"deleted"`
	CreatedAt int64  `json:"created_at"`
}

func (s *Store) ListStorageHistory(userID, gameID int64, key string, limit int, includeValue bool) ([]StorageHistoryEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT id,storage_key,version,size_bytes,deleted,created_at`
	if includeValue {
		q += `,value`
	}
	q += ` FROM game_storage_history WHERE user_id=? AND game_id=?`
	args := []any{userID, gameID}
	if key != "" {
		q += ` AND storage_key=?`
		args = append(args, key)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.rdb().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StorageHistoryEntry{}
	for rows.Next() {
		var e StorageHistoryEntry
		var del int
		if includeValue {
			if err := rows.Scan(&e.ID, &e.Key, &e.Version, &e.Size, &del, &e.CreatedAt, &e.Value); err != nil {
				return nil, err
			}
		} else {
			if err := rows.Scan(&e.ID, &e.Key, &e.Version, &e.Size, &del, &e.CreatedAt); err != nil {
				return nil, err
			}
		}
		e.Deleted = del != 0
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) GetStorageHistoryEntry(userID, gameID, id int64) (StorageHistoryEntry, error) {
	var e StorageHistoryEntry
	var del int
	err := s.rdb().QueryRow(`SELECT id,storage_key,version,size_bytes,value,deleted,created_at
		FROM game_storage_history WHERE id=? AND user_id=? AND game_id=?`, id, userID, gameID).
		Scan(&e.ID, &e.Key, &e.Version, &e.Size, &e.Value, &del, &e.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return e, errNotFound
	}
	if err != nil {
		return e, err
	}
	e.Deleted = del != 0
	return e, nil
}

// StorageExportEntry is one key/value pair in a plugin storage export file.
type StorageExportEntry struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Version int64  `json:"version"`
}

func (s *Store) ExportStorage(userID, gameID int64) ([]StorageExportEntry, error) {
	entries, err := s.ListStorage(userID, gameID)
	if err != nil {
		return nil, err
	}
	out := make([]StorageExportEntry, 0, len(entries))
	for _, e := range entries {
		if e.Deleted {
			continue
		}
		out = append(out, StorageExportEntry{Key: e.Key, Value: e.Value, Version: e.Version})
	}
	return out, nil
}

// ImportStorage applies exported entries on top of the current plugin
// storage. Entries not present in the import are left untouched.
func (s *Store) ImportStorage(userID, gameID int64, entries []StorageExportEntry) (StorageUpdateResult, error) {
	if len(entries) == 0 {
		return StorageUpdateResult{Applied: []StorageEntry{}, Conflicts: []StorageEntry{}}, nil
	}
	versions, err := s.ListStorageVersions(userID, gameID)
	if err != nil {
		return StorageUpdateResult{}, err
	}
	cur := map[string]int64{}
	for _, v := range versions {
		cur[v.Key] = v.Version
	}
	changes := make([]StorageChange, 0, len(entries))
	for _, e := range entries {
		key := strings.TrimSpace(e.Key)
		if !validStorageKey(key) {
			return StorageUpdateResult{}, errStorageInvalid
		}
		val := e.Value
		changes = append(changes, StorageChange{Key: key, Value: &val, BaseVersion: cur[key]})
	}
	return s.ApplyStorageChanges(userID, gameID, changes)
}

// RestoreStorageHistoryEntry writes a historical value back as a new current
// version (recording the overwritten value in history as usual).
func (s *Store) RestoreStorageHistoryEntry(userID, gameID, historyID int64) (StorageUpdateResult, error) {
	entry, err := s.GetStorageHistoryEntry(userID, gameID, historyID)
	if err != nil {
		return StorageUpdateResult{}, err
	}
	versions, err := s.ListStorageVersions(userID, gameID)
	if err != nil {
		return StorageUpdateResult{}, err
	}
	var base int64
	for _, v := range versions {
		if v.Key == entry.Key {
			base = v.Version
			break
		}
	}
	val := entry.Value
	return s.ApplyStorageChanges(userID, gameID, []StorageChange{{Key: entry.Key, Value: &val, BaseVersion: base}})
}
