package app

import (
	"encoding/json"
	"log"
	"strings"
	"unicode/utf8"
)

const (
	eventKeep      = 2000
	eventTrimSlack = 500
)

// AddEvent stores one runtime diagnostic event. Trimming happens in batches
// when the cached row count crosses eventKeep instead of issuing a full-table
// DELETE on every insert.
func (s *Store) AddEvent(gameID int64, userID *int64, level, message string) {
	if utf8.RuneCountInString(message) > 2000 {
		message = string([]rune(message)[:2000])
	}
	if _, err := s.db.Exec(`INSERT INTO game_events(game_id,user_id,level,message,created_at) VALUES(?,?,?,?,?)`, gameID, userID, level, message, now()); err != nil {
		return
	}
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	if !s.eventCountKnown {
		var n int64
		if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM game_events`).Scan(&n); err != nil {
			return
		}
		s.eventCount = n
		s.eventCountKnown = true
		return
	}
	s.eventCount++
	if s.eventCount <= eventKeep {
		return
	}
	deleted, err := s.trimEventsLocked(eventKeep - eventTrimSlack)
	if err != nil {
		log.Printf("event trim failed: %v", err)
		s.eventCountKnown = false
		return
	}
	s.eventCount -= deleted
	if s.eventCount < 0 {
		s.eventCount = 0
	}
}

// trimEventsLocked deletes all but the newest keep rows. Caller holds eventMu.
func (s *Store) trimEventsLocked(keep int64) (int64, error) {
	if keep < 1 {
		keep = 1
	}
	res, err := s.db.Exec(`DELETE FROM game_events WHERE id NOT IN (
		SELECT id FROM game_events ORDER BY id DESC LIMIT ?)`, keep)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) invalidateEventCount() {
	s.eventMu.Lock()
	s.eventCountKnown = false
	s.eventMu.Unlock()
}

func (s *Store) ListEvents(gameID int64, limit int) ([]map[string]any, error) {
	return s.ListEventsFiltered(gameID, 0, "", limit)
}

// ListEventsFiltered returns runtime diagnostics for a game newest first, with
// optional level filtering and before_id pagination.
func (s *Store) ListEventsFiltered(gameID, beforeID int64, level string, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	q := `SELECT id,level,message,created_at FROM game_events WHERE game_id=?`
	args := []any{gameID}
	if level != "" && level != "all" {
		q += ` AND level=?`
		args = append(args, level)
	}
	if beforeID > 0 {
		q += ` AND id<?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.rdb().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, created int64
		var level, message string
		if err := rows.Scan(&id, &level, &message, &created); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "level": level, "message": message, "created_at": created})
	}
	return out, rows.Err()
}

// PruneOldEvents deletes runtime diagnostics created before cutoff (Unix seconds).
func (s *Store) PruneOldEvents(cutoff int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM game_events WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err == nil && n > 0 {
		s.invalidateEventCount()
	}
	return n, err
}

// PruneOldPlaytime deletes daily playtime rows whose day (YYYY-MM-DD) is before cutoffDay.
func (s *Store) PruneOldPlaytime(cutoffDay string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM playtime_daily WHERE day < ?`, cutoffDay)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneOldAuditLogs deletes audit entries created before cutoff (Unix seconds).
func (s *Store) PruneOldAuditLogs(cutoff int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM audit_logs WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err == nil && n > 0 {
		s.invalidateAuditCount()
	}
	return n, err
}

// ClearEvents removes all runtime diagnostics recorded for a game.
func (s *Store) ClearEvents(gameID int64) error {
	_, err := s.db.Exec(`DELETE FROM game_events WHERE game_id=?`, gameID)
	if err == nil {
		s.invalidateEventCount()
	}
	return err
}

// metaJSON is a tiny helper for any future game metadata storage.
func metaJSON(v any) string {
	b, _ := json.Marshal(v)
	return strings.TrimSpace(string(b))
}
