package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

const runtimePrefsMaxBytes = 16 << 10

// GetRuntimePrefs returns the stored per-user/game runtime preferences (a JSON
// object), its version, and the update timestamp. Missing prefs return "{}".
func (s *Store) GetRuntimePrefs(userID, gameID int64) (json.RawMessage, int64, error) {
	var raw string
	var version int64
	err := s.rdb().QueryRow(`SELECT prefs,version FROM runtime_prefs WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&raw, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return json.RawMessage("{}"), 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if !json.Valid([]byte(raw)) {
		raw = "{}"
	}
	return json.RawMessage(raw), version, nil
}

// PutRuntimePrefs overwrites the preferences object for a user/game and bumps
// its version. The caller validates that prefs is a JSON object within limits.
func (s *Store) PutRuntimePrefs(userID, gameID int64, prefs []byte) (int64, error) {
	ts := now()
	_, err := s.db.Exec(`INSERT INTO runtime_prefs(user_id,game_id,prefs,version,updated_at) VALUES(?,?,?,1,?)
		ON CONFLICT(user_id,game_id) DO UPDATE SET prefs=excluded.prefs, version=runtime_prefs.version+1, updated_at=excluded.updated_at`,
		userID, gameID, string(prefs), ts)
	if err != nil {
		return 0, err
	}
	s.invalidateBoot(userID, gameID)
	var version int64
	if err := s.db.QueryRow(`SELECT version FROM runtime_prefs WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&version); err != nil {
		return 0, err
	}
	return version, nil
}

// GetGlobalRuntimePrefs returns the per-user default runtime preferences used
// for games that have no saved per-game preferences yet.
func (s *Store) GetGlobalRuntimePrefs(userID int64) (json.RawMessage, int64, error) {
	var raw string
	var version int64
	err := s.rdb().QueryRow(`SELECT prefs,version FROM global_runtime_prefs WHERE user_id=?`, userID).Scan(&raw, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return json.RawMessage("{}"), 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if !json.Valid([]byte(raw)) {
		raw = "{}"
	}
	return json.RawMessage(raw), version, nil
}

// PutGlobalRuntimePrefs overwrites the user's default runtime preferences.
func (s *Store) PutGlobalRuntimePrefs(userID int64, prefs []byte) (int64, error) {
	ts := now()
	_, err := s.db.Exec(`INSERT INTO global_runtime_prefs(user_id,prefs,version,updated_at) VALUES(?,?,1,?)
		ON CONFLICT(user_id) DO UPDATE SET prefs=excluded.prefs, version=global_runtime_prefs.version+1, updated_at=excluded.updated_at`,
		userID, string(prefs), ts)
	if err != nil {
		return 0, err
	}
	s.invalidateBoot(userID, 0)
	var version int64
	if err := s.db.QueryRow(`SELECT version FROM global_runtime_prefs WHERE user_id=?`, userID).Scan(&version); err != nil {
		return 0, err
	}
	return version, nil
}

func readRuntimePrefsBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, runtimePrefsMaxBytes*2)
	var req struct {
		Prefs json.RawMessage `json:"prefs"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return nil, false
	}
	raw := []byte(req.Prefs)
	if len(raw) == 0 || len(raw) > runtimePrefsMaxBytes {
		writeError(w, 400, "运行偏好为空或过大")
		return nil, false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		writeError(w, 400, "运行偏好必须是 JSON 对象")
		return nil, false
	}
	return raw, true
}

func (a *App) handleRuntimePrefs(w http.ResponseWriter, r *http.Request, u User, g Game) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		prefs, version, err := a.store.GetRuntimePrefs(u.ID, g.ID)
		if err != nil {
			writeError(w, 500, "读取运行偏好失败")
			return
		}
		writeJSON(w, 200, map[string]any{"prefs": prefs, "version": version})
	case http.MethodPost:
		raw, ok := readRuntimePrefsBody(w, r)
		if !ok {
			return
		}
		version, err := a.store.PutRuntimePrefs(u.ID, g.ID, raw)
		if err != nil {
			writeError(w, 500, "保存运行偏好失败")
			return
		}
		writeJSON(w, 200, map[string]any{"prefs": json.RawMessage(raw), "version": version, "updated_at": time.Now().Unix()})
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (a *App) handleGlobalRuntimePrefs(w http.ResponseWriter, r *http.Request, u User) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		prefs, version, err := a.store.GetGlobalRuntimePrefs(u.ID)
		if err != nil {
			writeError(w, 500, "读取运行偏好失败")
			return
		}
		writeJSON(w, 200, map[string]any{"prefs": prefs, "version": version})
	case http.MethodPost:
		raw, ok := readRuntimePrefsBody(w, r)
		if !ok {
			return
		}
		version, err := a.store.PutGlobalRuntimePrefs(u.ID, raw)
		if err != nil {
			writeError(w, 500, "保存运行偏好失败")
			return
		}
		writeJSON(w, 200, map[string]any{"prefs": json.RawMessage(raw), "version": version, "updated_at": time.Now().Unix()})
	default:
		writeError(w, 405, "method not allowed")
	}
}
