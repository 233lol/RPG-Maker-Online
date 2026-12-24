package main

import (
	"database/sql"
	"log"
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

const (
	auditKeep = 5000
	// When the log grows past auditKeep, the oldest entries are removed in one
	// batch down to auditKeep-auditTrimSlack so the table stays bounded without
	// running a DELETE statement on every insert.
	auditTrimSlack = 500
)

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

// AddAudit appends an audit entry and keeps the log bounded to at most
// auditKeep rows. Trimming happens in batches only when the cached row count
// crosses the limit instead of issuing a DELETE on every insert.
func (s *Store) AddAudit(userID *int64, username, action, detail, ip string) {
	username = truncateUTF8(username, 64)
	action = truncateUTF8(action, 64)
	detail = truncateUTF8(detail, 500)
	ip = truncateUTF8(ip, 64)
	if _, err := s.db.Exec(`INSERT INTO audit_logs(user_id,username,action,detail,ip,created_at) VALUES(?,?,?,?,?,?)`,
		userID, username, action, detail, ip, now()); err != nil {
		log.Printf("audit insert failed: %v", err)
		return
	}
	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	if !s.auditCountKnown {
		var n int64
		if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM audit_logs`).Scan(&n); err != nil {
			log.Printf("audit count failed: %v", err)
			return
		}
		s.auditCount = n
		s.auditCountKnown = true
		return
	}
	s.auditCount++
	if s.auditCount <= auditKeep {
		return
	}
	deleted, err := s.trimAuditToLocked(int64(auditKeep - auditTrimSlack))
	if err != nil {
		log.Printf("audit trim failed: %v", err)
		s.auditCountKnown = false
		return
	}
	s.auditCount -= deleted
	if s.auditCount < 0 {
		s.auditCount = 0
	}
}

// trimAuditToLocked deletes all but the newest keep rows. Caller holds auditMu.
func (s *Store) trimAuditToLocked(keep int64) (int64, error) {
	if keep < 1 {
		keep = 1
	}
	res, err := s.db.Exec(`DELETE FROM audit_logs WHERE id NOT IN (
		SELECT id FROM audit_logs ORDER BY id DESC LIMIT ?)`, keep)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// TrimAudit prunes the audit log to the hard limit using the authoritative row
// count. It is called from maintenance as a safety net and after backups.
func (s *Store) TrimAudit() error {
	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	var n int64
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM audit_logs`).Scan(&n); err != nil {
		return err
	}
	if n <= auditKeep {
		s.auditCount = n
		s.auditCountKnown = true
		return nil
	}
	deleted, err := s.trimAuditToLocked(int64(auditKeep - auditTrimSlack))
	if err != nil {
		s.auditCountKnown = false
		return err
	}
	s.auditCount = n - deleted
	s.auditCountKnown = true
	return nil
}

// invalidateAuditCount forces the next AddAudit/TrimAudit call to recount rows.
// Used after restoring a backup that replaced the audit_logs table contents.
func (s *Store) invalidateAuditCount() {
	s.auditMu.Lock()
	s.auditCountKnown = false
	s.auditMu.Unlock()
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
