package app

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
)

// AdminStreamEvent is one normalized entry in the admin event timeline, which
// merges audit log entries (source "audit") with game runtime diagnostics
// (source "runtime").
type AdminStreamEvent struct {
	Source    string `json:"source"`
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Level     string `json:"level"`
	UserID    *int64 `json:"user_id,omitempty"`
	Username  string `json:"username"`
	GameID    int64  `json:"game_id,omitempty"`
	GameName  string `json:"game_name,omitempty"`
	Message   string `json:"message"`
	Detail    string `json:"detail,omitempty"`
	IP        string `json:"ip,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// EventStreamCursor points to the last event of a page for keyset pagination.
type EventStreamCursor struct {
	CreatedAt int64  `json:"created_at"`
	Source    string `json:"source"`
	ID        int64  `json:"id"`
}

// AdminEventStreamFilter controls the merged event stream query.
type AdminEventStreamFilter struct {
	Limit  int
	Before *EventStreamCursor
	Source string
	GameID int64
	UserID int64
	Query  string
}

func escapeLikePattern(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

// ListEventStream returns audit and runtime events newest first, with optional
// source/game/user/keyword filters and keyset pagination.
func (s *Store) ListEventStream(f AdminEventStreamFilter) ([]AdminStreamEvent, bool, *EventStreamCursor, error) {
	if f.Limit <= 0 {
		f.Limit = 80
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	base := `SELECT source,id,type,level,user_id,username,game_id,game_name,message,detail,ip,created_at FROM (
		SELECT 'audit' AS source, a.id AS id, a.action AS type, 'info' AS level, a.user_id AS user_id,
			a.username AS username, 0 AS game_id, '' AS game_name, a.detail AS message, a.detail AS detail,
			a.ip AS ip, a.created_at AS created_at
		FROM audit_logs a
		UNION ALL
		SELECT 'runtime' AS source, e.id AS id, e.level AS type, e.level AS level, e.user_id AS user_id,
			COALESCE(u.username, '') AS username, e.game_id AS game_id, COALESCE(g.name, '') AS game_name,
			e.message AS message, '' AS detail, '' AS ip, e.created_at AS created_at
		FROM game_events e
		LEFT JOIN users u ON u.id=e.user_id
		LEFT JOIN games g ON g.id=e.game_id
	) s`
	conds := []string{}
	args := []any{}
	if f.Source == "audit" || f.Source == "runtime" {
		conds = append(conds, "source=?")
		args = append(args, f.Source)
	}
	if f.GameID > 0 {
		conds = append(conds, "game_id=?")
		args = append(args, f.GameID)
	}
	if f.UserID > 0 {
		conds = append(conds, "user_id=?")
		args = append(args, f.UserID)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + escapeLikePattern(strings.ToLower(q)) + "%"
		conds = append(conds, `(LOWER(message) LIKE ? ESCAPE '\' OR LOWER(username) LIKE ? ESCAPE '\' OR LOWER(game_name) LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	if f.Before != nil {
		conds = append(conds, `(created_at<? OR (created_at=? AND (source>? OR (source=? AND id<?))))`)
		args = append(args, f.Before.CreatedAt, f.Before.CreatedAt, f.Before.Source, f.Before.Source, f.Before.ID)
	}
	q := base
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += ` ORDER BY created_at DESC, source ASC, id DESC LIMIT ?`
	args = append(args, f.Limit+1)
	rows, err := s.rdb().Query(q, args...)
	if err != nil {
		return nil, false, nil, err
	}
	defer rows.Close()
	out := []AdminStreamEvent{}
	hasMore := false
	for rows.Next() {
		var e AdminStreamEvent
		var uid sql.NullInt64
		if err := rows.Scan(&e.Source, &e.ID, &e.Type, &e.Level, &uid, &e.Username, &e.GameID, &e.GameName, &e.Message, &e.Detail, &e.IP, &e.CreatedAt); err != nil {
			return nil, false, nil, err
		}
		if uid.Valid {
			v := uid.Int64
			e.UserID = &v
		}
		if len(out) == f.Limit {
			hasMore = true
			break
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, nil, err
	}
	var next *EventStreamCursor
	if len(out) > 0 {
		last := out[len(out)-1]
		next = &EventStreamCursor{CreatedAt: last.CreatedAt, Source: last.Source, ID: last.ID}
	}
	return out, hasMore, next, nil
}

func (a *App) handleAdminEventStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	q := r.URL.Query()
	f := AdminEventStreamFilter{
		Source: strings.ToLower(strings.TrimSpace(q.Get("source"))),
		Query:  truncateUTF8(strings.TrimSpace(q.Get("q")), 100),
	}
	if f.Source != "audit" && f.Source != "runtime" {
		f.Source = ""
	}
	if v, err := strconv.Atoi(q.Get("limit")); err == nil {
		f.Limit = v
	}
	if v, err := strconv.ParseInt(q.Get("game_id"), 10, 64); err == nil && v > 0 {
		f.GameID = v
	}
	if v, err := strconv.ParseInt(q.Get("user_id"), 10, 64); err == nil && v > 0 {
		f.UserID = v
	}
	if beforeAt, err := strconv.ParseInt(q.Get("before_at"), 10, 64); err == nil && beforeAt > 0 {
		source := strings.ToLower(strings.TrimSpace(q.Get("before_source")))
		if source != "audit" && source != "runtime" {
			source = "audit"
		}
		id, _ := strconv.ParseInt(q.Get("before_id"), 10, 64)
		f.Before = &EventStreamCursor{CreatedAt: beforeAt, Source: source, ID: id}
	}
	events, hasMore, next, err := a.store.ListEventStream(f)
	if err != nil {
		writeError(w, 500, "读取事件流失败")
		return
	}
	writeJSON(w, 200, map[string]any{"events": events, "has_more": hasMore, "next": next})
}
