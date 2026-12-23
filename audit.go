package main

import (
	"database/sql"
	"net/http"
	"strconv"
)

// AuditLog records a security-relevant action by a user or administrator.
// Username is a snapshot so entries remain readable after an account is deleted.
type AuditLog struct {
	ID        int64  `json:"id"`
	UserID    *int64 `json:"user_id,omitempty"`
	Username  string `json:"username"`
	Action    string `json:"action"`
	Detail    string `json:"detail"`
	IP        string `json:"ip"`
	CreatedAt int64  `json:"created_at"`
}

const auditKeep = 5000

func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) > max {
		r = r[:max]
	}
	return string(r)
}

// AddAudit appends an audit entry and trims the log to the most recent auditKeep rows.
func (s *Store) AddAudit(userID *int64, username, action, detail, ip string) {
	username = truncateUTF8(username, 64)
	action = truncateUTF8(action, 64)
	detail = truncateUTF8(detail, 500)
	ip = truncateUTF8(ip, 64)
	if _, err := s.db.Exec(`INSERT INTO audit_logs(user_id,username,action,detail,ip,created_at) VALUES(?,?,?,?,?,?)`,
		userID, username, action, detail, ip, now()); err != nil {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM audit_logs WHERE id NOT IN (SELECT id FROM audit_logs ORDER BY id DESC LIMIT ?)`, auditKeep)
}

// ListAudit returns audit entries newest first. beforeID paginates older entries.
func (s *Store) ListAudit(limit int, beforeID int64) ([]AuditLog, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	q := `SELECT id,user_id,username,action,detail,ip,created_at FROM audit_logs`
	args := []any{}
	if beforeID > 0 {
		q += ` WHERE id<?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.rdb().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditLog{}
	for rows.Next() {
		var e AuditLog
		var uid sql.NullInt64
		if err := rows.Scan(&e.ID, &uid, &e.Username, &e.Action, &e.Detail, &e.IP, &e.CreatedAt); err != nil {
			return nil, err
		}
		if uid.Valid {
			v := uid.Int64
			e.UserID = &v
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// audit records an action from an HTTP handler. u may be nil for failed logins.
func (a *App) audit(r *http.Request, u *User, username, action, detail string) {
	var uid *int64
	if u != nil {
		id := u.ID
		uid = &id
		if username == "" {
			username = u.Username
		}
	}
	ip := ""
	if r != nil {
		ip = a.clientIP(r)
	}
	a.store.AddAudit(uid, username, action, detail, ip)
}

func (a *App) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	before, _ := strconv.ParseInt(r.URL.Query().Get("before_id"), 10, 64)
	logs, err := a.store.ListAudit(limit, before)
	if err != nil {
		writeError(w, 500, "读取审计日志失败")
		return
	}
	writeJSON(w, 200, map[string]any{"logs": logs})
}
