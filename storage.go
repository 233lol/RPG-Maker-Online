package main

import (
	"database/sql"
	"errors"
)

var (
	errStorageLimit   = errors.New("storage limit exceeded")
	errStorageInvalid = errors.New("invalid storage key")
)

const (
	storageMaxKeyLen     = 512
	storageMaxValueBytes = 256 << 10
	storageMaxEntries    = 500
	storageMaxTotalBytes = 4 << 20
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
