package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"
)

type UserGroup struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Note      string  `json:"note"`
	MemberIDs []int64 `json:"member_ids"`
	CreatedAt int64   `json:"created_at"`
	UpdatedAt int64   `json:"updated_at"`
}

func normalizeMemberIDs(ids []int64) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func scanUserGroup(sc interface{ Scan(...any) error }) (UserGroup, error) {
	var g UserGroup
	err := sc.Scan(&g.ID, &g.Name, &g.Note, &g.CreatedAt, &g.UpdatedAt)
	g.MemberIDs = []int64{}
	if errors.Is(err, sql.ErrNoRows) {
		return g, errNotFound
	}
	return g, err
}

func (s *Store) loadGroupMembers(groups map[int64]*UserGroup) error {
	rows, err := s.rdb().Query(`SELECT group_id,user_id FROM user_group_members ORDER BY group_id,user_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var gid, uid int64
		if err := rows.Scan(&gid, &uid); err != nil {
			return err
		}
		if g, ok := groups[gid]; ok {
			g.MemberIDs = append(g.MemberIDs, uid)
		}
	}
	return rows.Err()
}

func (s *Store) ListUserGroups() ([]UserGroup, error) {
	rows, err := s.rdb().Query(`SELECT id,name,note,created_at,updated_at FROM user_groups ORDER BY LOWER(name)`)
	if err != nil {
		return nil, err
	}
	out := []UserGroup{}
	byID := map[int64]*UserGroup{}
	for rows.Next() {
		g, err := scanUserGroup(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, g)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		byID[out[i].ID] = &out[i]
	}
	if len(out) > 0 {
		if err := s.loadGroupMembers(byID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) GetUserGroup(id int64) (UserGroup, error) {
	g, err := scanUserGroup(s.rdb().QueryRow(`SELECT id,name,note,created_at,updated_at FROM user_groups WHERE id=?`, id))
	if err != nil {
		return g, err
	}
	rows, err := s.rdb().Query(`SELECT user_id FROM user_group_members WHERE group_id=? ORDER BY user_id`, id)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid int64
		if err := rows.Scan(&uid); err != nil {
			return g, err
		}
		g.MemberIDs = append(g.MemberIDs, uid)
	}
	return g, rows.Err()
}

func insertGroupMembersTx(tx *sql.Tx, groupID int64, ids []int64) error {
	for _, uid := range normalizeMemberIDs(ids) {
		if _, err := tx.Exec(`INSERT INTO user_group_members(group_id,user_id,created_at) VALUES(?,?,?)`, groupID, uid, now()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateUserGroup(name, note string, memberIDs []int64) (UserGroup, error) {
	ts := now()
	g := UserGroup{Name: name, Note: note, MemberIDs: normalizeMemberIDs(memberIDs), CreatedAt: ts, UpdatedAt: ts}
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockAccessTx(tx); err != nil {
			return err
		}
		if err := tx.QueryRow(`INSERT INTO user_groups(name,note,created_at,updated_at) VALUES(?,?,?,?) RETURNING id`, name, note, ts, ts).Scan(&g.ID); err != nil {
			return err
		}
		if len(g.MemberIDs) > 0 {
			if err := insertGroupMembersTx(tx, g.ID, g.MemberIDs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return g, err
	}
	return g, nil
}

func (s *Store) UpdateUserGroup(id int64, name, note string) (UserGroup, error) {
	g, err := s.GetUserGroup(id)
	if err != nil {
		return g, err
	}
	ts := now()
	res, err := s.db.Exec(`UPDATE user_groups SET name=?,note=?,updated_at=? WHERE id=?`, name, note, ts, id)
	if err != nil {
		return g, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return g, errNotFound
	}
	g.Name, g.Note, g.UpdatedAt = name, note, ts
	return g, nil
}

// SetUserGroupMembers replaces group membership. Removing a member revokes
// their active runtime sessions and pending launch tickets for restricted games
// granted through this group so membership changes take effect immediately.
func (s *Store) SetUserGroupMembers(groupID int64, memberIDs []int64) (UserGroup, error) {
	g, err := s.GetUserGroup(groupID)
	if err != nil {
		return g, err
	}
	next := normalizeMemberIDs(memberIDs)
	nextSet := map[int64]bool{}
	for _, id := range next {
		nextSet[id] = true
	}
	removed := []int64{}
	for _, id := range g.MemberIDs {
		if !nextSet[id] {
			removed = append(removed, id)
		}
	}
	ts := now()
	err = s.withTx(func(tx *sql.Tx) error {
		if err := s.lockAccessTx(tx); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE user_groups SET updated_at=? WHERE id=?`, ts, groupID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM user_group_members WHERE group_id=?`, groupID); err != nil {
			return err
		}
		if len(next) > 0 {
			if err := insertGroupMembersTx(tx, groupID, next); err != nil {
				return err
			}
		}
		for _, uid := range removed {
			if _, err := tx.Exec(`DELETE FROM runtime_sessions
				WHERE user_id=? AND game_id IN (SELECT game_id FROM game_group_access WHERE group_id=?)`, uid, groupID); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM launch_tickets
				WHERE user_id=? AND game_id IN (SELECT game_id FROM game_group_access WHERE group_id=?)`, uid, groupID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return g, err
	}
	if len(removed) > 0 {
		s.clearRuntimeSessionCache()
	}
	g.MemberIDs = next
	g.UpdatedAt = ts
	return g, nil
}

func (s *Store) DeleteUserGroup(id int64) error {
	gameIDs := []int64{}
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockAccessTx(tx); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT DISTINCT game_id FROM game_group_access WHERE group_id=?`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var gid int64
			if err := rows.Scan(&gid); err != nil {
				rows.Close()
				return err
			}
			gameIDs = append(gameIDs, gid)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, gid := range gameIDs {
			if _, err := tx.Exec(`DELETE FROM runtime_sessions WHERE game_id=?`, gid); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM launch_tickets WHERE game_id=?`, gid); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM game_group_access WHERE group_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM user_group_members WHERE group_id=?`, id); err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM user_groups WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(gameIDs) > 0 {
		s.clearRuntimeSessionCache()
	}
	return nil
}

func (a *App) validateUserIDs(ids []int64) ([]int64, string) {
	if len(ids) > 5000 {
		return nil, "指定的用户数量过多"
	}
	users, err := a.store.ListUsers()
	if err != nil {
		return nil, "读取用户列表失败"
	}
	valid := make(map[int64]bool, len(users))
	for _, u := range users {
		valid[u.ID] = true
	}
	out := []int64{}
	seen := map[int64]bool{}
	for _, id := range ids {
		if !valid[id] {
			return nil, "包含不存在的用户"
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, ""
}

func (a *App) validateGroupIDs(ids []int64) ([]int64, string) {
	if len(ids) > 1000 {
		return nil, "指定的分组数量过多"
	}
	groups, err := a.store.ListUserGroups()
	if err != nil {
		return nil, "读取分组失败"
	}
	valid := make(map[int64]bool, len(groups))
	for _, g := range groups {
		valid[g.ID] = true
	}
	out := []int64{}
	seen := map[int64]bool{}
	for _, id := range ids {
		if !valid[id] {
			return nil, "包含不存在的分组"
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, ""
}

func validGroupName(name string) bool {
	n := utf8.RuneCountInString(name)
	return n >= 1 && n <= 64
}

func validateGroupNote(note string) bool {
	return utf8.RuneCountInString(note) <= 500
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToUpper(err.Error())
	return strings.Contains(msg, "UNIQUE") || strings.Contains(msg, "DUPLICATE KEY")
}

func (a *App) handleAdminGroups(w http.ResponseWriter, r *http.Request, admin User, rest string) {
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			groups, err := a.store.ListUserGroups()
			if err != nil {
				writeError(w, 500, "读取分组失败")
				return
			}
			writeJSON(w, 200, map[string]any{"groups": groups})
		case http.MethodPost:
			var req struct {
				Name    string  `json:"name"`
				Note    string  `json:"note"`
				UserIDs []int64 `json:"user_ids"`
			}
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			req.Name, req.Note = strings.TrimSpace(req.Name), strings.TrimSpace(req.Note)
			if !validGroupName(req.Name) {
				writeError(w, 400, "分组名称需为 1-64 个字符")
				return
			}
			if !validateGroupNote(req.Note) {
				writeError(w, 400, "分组备注过长")
				return
			}
			ids, msg := a.validateUserIDs(req.UserIDs)
			if msg != "" {
				writeError(w, 400, msg)
				return
			}
			g, err := a.store.CreateUserGroup(req.Name, req.Note, ids)
			if err != nil {
				if isUniqueConstraintError(err) {
					writeError(w, 409, "分组名称已存在")
					return
				}
				writeError(w, 500, "创建分组失败")
				return
			}
			a.audit(r, &admin, "", "user_group_create", fmt.Sprintf("创建用户分组 %s（%d 人）", g.Name, len(g.MemberIDs)))
			writeJSON(w, 201, map[string]any{"group": g})
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的分组 ID")
		return
	}
	if len(parts) == 2 && parts[1] == "members" {
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		var req struct {
			UserIDs []int64 `json:"user_ids"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		ids, msg := a.validateUserIDs(req.UserIDs)
		if msg != "" {
			writeError(w, 400, msg)
			return
		}
		g, err := a.store.SetUserGroupMembers(id, ids)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "分组不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "保存分组成员失败")
			return
		}
		a.audit(r, &admin, "", "user_group_members", fmt.Sprintf("更新分组成员 %s（%d 人）", g.Name, len(g.MemberIDs)))
		writeJSON(w, 200, map[string]any{"ok": true, "group": g})
		return
	}
	if len(parts) != 1 {
		writeError(w, 404, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		g, err := a.store.GetUserGroup(id)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "分组不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取分组失败")
			return
		}
		writeJSON(w, 200, map[string]any{"group": g})
	case http.MethodPatch:
		current, err := a.store.GetUserGroup(id)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "分组不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取分组失败")
			return
		}
		var req struct {
			Name *string `json:"name"`
			Note *string `json:"note"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		name, note := current.Name, current.Note
		if req.Name != nil {
			name = strings.TrimSpace(*req.Name)
		}
		if req.Note != nil {
			note = strings.TrimSpace(*req.Note)
		}
		if !validGroupName(name) {
			writeError(w, 400, "分组名称需为 1-64 个字符")
			return
		}
		if !validateGroupNote(note) {
			writeError(w, 400, "分组备注过长")
			return
		}
		g, err := a.store.UpdateUserGroup(id, name, note)
		if err != nil {
			if isUniqueConstraintError(err) {
				writeError(w, 409, "分组名称已存在")
				return
			}
			writeError(w, 500, "更新分组失败")
			return
		}
		a.audit(r, &admin, "", "user_group_update", fmt.Sprintf("更新用户分组 %s（%d 人）", g.Name, len(g.MemberIDs)))
		writeJSON(w, 200, map[string]any{"group": g})
	case http.MethodDelete:
		g, err := a.store.GetUserGroup(id)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "分组不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取分组失败")
			return
		}
		if err := a.store.DeleteUserGroup(id); err != nil {
			if errors.Is(err, errNotFound) {
				writeError(w, 404, "分组不存在")
				return
			}
			writeError(w, 500, "删除分组失败")
			return
		}
		a.audit(r, &admin, "", "user_group_delete", "删除用户分组 "+g.Name)
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeError(w, 405, "method not allowed")
	}
}
