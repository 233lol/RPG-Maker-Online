package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	announcementTitleMaxRunes = 120
	announcementBodyMaxRunes  = 2000
	announcementListDefault   = 10
	announcementListMax       = 200
)

// Announcement is a manager notice shown to signed-in players. Inactive
// announcements are hidden from players but stay visible to administrators.
type Announcement struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Level     string `json:"level"`
	Active    bool   `json:"active"`
	CreatedBy int64  `json:"created_by,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

func validAnnouncementLevel(level string) bool {
	switch level {
	case "info", "success", "warning", "error":
		return true
	}
	return false
}

func normalizeAnnouncement(title, body, level string, active bool) (string, string, string, bool, string) {
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	level = strings.TrimSpace(strings.ToLower(level))
	if level == "" {
		level = "info"
	}
	if title == "" || utf8.RuneCountInString(title) > announcementTitleMaxRunes {
		return "", "", "", false, "公告标题需为 1-120 个字符"
	}
	if body == "" || utf8.RuneCountInString(body) > announcementBodyMaxRunes {
		return "", "", "", false, "公告内容需为 1-2000 个字符"
	}
	if !validAnnouncementLevel(level) {
		return "", "", "", false, "公告级别无效"
	}
	return title, body, level, active, ""
}

const announcementCols = `id,title,body,level,active,COALESCE(created_by,0),created_at,updated_at`

func scanAnnouncement(row interface{ Scan(...any) error }) (Announcement, error) {
	var a Announcement
	var active int
	err := row.Scan(&a.ID, &a.Title, &a.Body, &a.Level, &active, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return a, errNotFound
	}
	a.Active = active != 0
	return a, err
}

func (s *Store) ListAnnouncements(activeOnly bool, limit int) ([]Announcement, error) {
	if limit <= 0 {
		limit = announcementListDefault
	}
	if limit > announcementListMax {
		limit = announcementListMax
	}
	q := `SELECT ` + announcementCols + ` FROM announcements`
	if activeOnly {
		q += ` WHERE active=1`
	}
	q += ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	rows, err := s.rdb().Query(q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Announcement{}
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetAnnouncement(id int64) (Announcement, error) {
	return scanAnnouncement(s.rdb().QueryRow(`SELECT `+announcementCols+` FROM announcements WHERE id=?`, id))
}

func (s *Store) CreateAnnouncement(title, body, level string, active bool, createdBy int64) (Announcement, error) {
	ts := now()
	var id int64
	if err := s.db.QueryRow(`INSERT INTO announcements(title,body,level,active,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?) RETURNING id`,
		title, body, level, boolInt(active), createdBy, ts, ts).Scan(&id); err != nil {
		return Announcement{}, err
	}
	return s.GetAnnouncement(id)
}

func (s *Store) UpdateAnnouncement(id int64, title, body, level string, active bool) (Announcement, error) {
	// Bump updated_at strictly past the previous value even when an edit happens
	// in the same second; player-side dismissal is keyed by updated_at so an
	// edited announcement must re-appear and list ordering stays stable.
	ts := now()
	res, err := s.db.Exec(`UPDATE announcements SET title=?, body=?, level=?, active=?,
		updated_at=CASE WHEN updated_at+1 > ? THEN updated_at+1 ELSE ? END WHERE id=?`,
		title, body, level, boolInt(active), ts, ts, id)
	if err != nil {
		return Announcement{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Announcement{}, errNotFound
	}
	return s.GetAnnouncement(id)
}

func (s *Store) DeleteAnnouncement(id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM announcements WHERE id=?`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// handleAnnouncements returns active announcements to signed-in users.
func (a *App) handleAnnouncements(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireUser(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	list, err := a.store.ListAnnouncements(true, 5)
	if err != nil {
		writeError(w, 500, "读取公告失败")
		return
	}
	writeJSON(w, 200, map[string]any{"announcements": list})
}

// handleAdminAnnouncements supports listing, creating, updating and deleting
// announcements. Updates accept partial fields so toggling "active" is easy.
func (a *App) handleAdminAnnouncements(w http.ResponseWriter, r *http.Request, admin User, rest string) {
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			list, err := a.store.ListAnnouncements(false, announcementListMax)
			if err != nil {
				writeError(w, 500, "读取公告失败")
				return
			}
			writeJSON(w, 200, map[string]any{"announcements": list})
		case http.MethodPost:
			var req struct {
				Title  string `json:"title"`
				Body   string `json:"body"`
				Level  string `json:"level"`
				Active *bool  `json:"active"`
			}
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			active := true
			if req.Active != nil {
				active = *req.Active
			}
			title, body, level, active, msg := normalizeAnnouncement(req.Title, req.Body, req.Level, active)
			if msg != "" {
				writeError(w, 400, msg)
				return
			}
			item, err := a.store.CreateAnnouncement(title, body, level, active, admin.ID)
			if err != nil {
				writeError(w, 500, "创建公告失败")
				return
			}
			a.audit(r, &admin, "", "announcement_create", "发布公告："+item.Title)
			writeJSON(w, 201, map[string]any{"announcement": item})
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	id, ok := parseID(rest)
	if !ok {
		writeError(w, 400, "无效的公告 ID")
		return
	}
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		current, err := a.store.GetAnnouncement(id)
		if err != nil {
			writeError(w, 404, "公告不存在")
			return
		}
		var req struct {
			Title  *string `json:"title"`
			Body   *string `json:"body"`
			Level  *string `json:"level"`
			Active *bool   `json:"active"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		title, body, level, active := current.Title, current.Body, current.Level, current.Active
		if req.Title != nil {
			title = *req.Title
		}
		if req.Body != nil {
			body = *req.Body
		}
		if req.Level != nil {
			level = *req.Level
		}
		if req.Active != nil {
			active = *req.Active
		}
		title, body, level, active, msg := normalizeAnnouncement(title, body, level, active)
		if msg != "" {
			writeError(w, 400, msg)
			return
		}
		item, err := a.store.UpdateAnnouncement(id, title, body, level, active)
		if err != nil {
			writeError(w, 500, "更新公告失败")
			return
		}
		detail := "更新公告：" + item.Title
		if !item.Active {
			detail += "（已停用）"
		}
		a.audit(r, &admin, "", "announcement_update", detail)
		writeJSON(w, 200, map[string]any{"announcement": item})
	case http.MethodDelete:
		current, err := a.store.GetAnnouncement(id)
		if err != nil {
			writeError(w, 404, "公告不存在")
			return
		}
		if _, err := a.store.DeleteAnnouncement(id); err != nil {
			writeError(w, 500, "删除公告失败")
			return
		}
		a.audit(r, &admin, "", "announcement_delete", "删除公告："+current.Title)
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeError(w, 405, "method not allowed")
	}
}
