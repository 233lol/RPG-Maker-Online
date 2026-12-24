package app

import (
	"database/sql"
	"errors"
)

const settingDefaultStorageBackendID = "default_storage_backend_id"

// GetAppSetting returns a stored application setting, or "" when it has not
// been set yet.
func (s *Store) GetAppSetting(key string) (string, error) {
	var value string
	err := s.rdb().QueryRow(`SELECT value FROM app_settings WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// SetAppSetting inserts or replaces an application setting. An empty value is
// stored as-is and callers treat it as "unset".
func (s *Store) SetAppSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO app_settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
