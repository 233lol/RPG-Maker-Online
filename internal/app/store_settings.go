package app

import (
	"database/sql"
	"errors"
)

const settingDefaultStorageBackendID = "default_storage_backend_id"

// GetAppSetting returns a stored application setting, or "" when it has not
// been set yet.
func (s *Store) GetAppSetting(key string) (string, error) {
	s.settingsMu.RLock()
	if s.settingsCache != nil {
		if value, ok := s.settingsCache[key]; ok {
			s.settingsMu.RUnlock()
			return value, nil
		}
	}
	s.settingsMu.RUnlock()
	var value string
	err := s.rdb().QueryRow(`SELECT value FROM app_settings WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		value = ""
	} else if err != nil {
		return "", err
	}
	s.settingsMu.Lock()
	if s.settingsCache == nil {
		s.settingsCache = map[string]string{}
	}
	s.settingsCache[key] = value
	s.settingsMu.Unlock()
	return value, nil
}

func (s *Store) invalidateAppSetting(key string) {
	s.settingsMu.Lock()
	delete(s.settingsCache, key)
	s.settingsMu.Unlock()
}

func (s *Store) invalidateAllAppSettings() {
	s.settingsMu.Lock()
	clear(s.settingsCache)
	s.settingsMu.Unlock()
}

// SetAppSetting inserts or replaces an application setting. An empty value is
// stored as-is and callers treat it as "unset".
func (s *Store) SetAppSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO app_settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	if err == nil {
		s.invalidateAppSetting(key)
	}
	return err
}
