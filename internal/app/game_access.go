package app

import (
	"fmt"
	"net/http"
	"strings"
)

func (a *App) describeGameAccessForAudit(mode string, ids, groupIDs []int64) string {
	if normalizeGameAccessMode(mode) != gameAccessRestricted {
		return "所有玩家"
	}
	parts := []string{}
	if len(ids) > 0 {
		names := make([]string, 0, len(ids))
		for _, id := range ids {
			if u, err := a.store.GetUser(id); err == nil {
				names = append(names, u.Username)
			}
		}
		parts = append(parts, fmt.Sprintf("%d 名玩家（%s）", len(ids), strings.Join(names, "、")))
	}
	if len(groupIDs) > 0 {
		names := make([]string, 0, len(groupIDs))
		for _, id := range groupIDs {
			if g, err := a.store.GetUserGroup(id); err == nil {
				names = append(names, g.Name)
			}
		}
		parts = append(parts, fmt.Sprintf("%d 个分组（%s）", len(groupIDs), strings.Join(names, "、")))
	}
	if len(parts) == 0 {
		return "指定访问（未选择玩家或分组）"
	}
	return "指定访问：" + strings.Join(parts, "；")
}

func (a *App) handleAdminGameAccess(w http.ResponseWriter, r *http.Request, admin User, gameID int64) {
	g, err := a.store.GetGame(gameID)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	switch r.Method {
	case http.MethodGet:
		mode, ids, groupIDs, err := a.store.GetGameAccess(gameID)
		if err != nil {
			writeError(w, 500, "读取访问权限失败")
			return
		}
		writeJSON(w, 200, map[string]any{"access_mode": mode, "user_ids": ids, "group_ids": groupIDs})
	case http.MethodPut:
		var req struct {
			AccessMode string  `json:"access_mode"`
			UserIDs    []int64 `json:"user_ids"`
			GroupIDs   []int64 `json:"group_ids"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		mode := strings.TrimSpace(req.AccessMode)
		if mode != gameAccessPublic && mode != gameAccessRestricted {
			writeError(w, 400, "无效的访问权限模式")
			return
		}
		ids, groupIDs := []int64{}, []int64{}
		if mode == gameAccessRestricted {
			var msg string
			ids, msg = a.validateUserIDs(req.UserIDs)
			if msg != "" {
				writeError(w, 400, msg)
				return
			}
			groupIDs, msg = a.validateGroupIDs(req.GroupIDs)
			if msg != "" {
				writeError(w, 400, msg)
				return
			}
		}
		oldMode, oldIDs, oldGroupIDs, _ := a.store.GetGameAccess(gameID)
		if err := a.store.SetGameAccess(gameID, mode, ids, groupIDs); err != nil {
			writeError(w, 500, "保存访问权限失败")
			return
		}
		oldDetail := a.describeGameAccessForAudit(oldMode, oldIDs, oldGroupIDs)
		newDetail := a.describeGameAccessForAudit(mode, ids, groupIDs)
		a.audit(r, &admin, "", "game_access_update", fmt.Sprintf("%s：访问权限 %s → %s", g.Name, oldDetail, newDetail))
		writeJSON(w, 200, map[string]any{"ok": true, "access_mode": mode, "user_ids": ids, "group_ids": groupIDs})
	default:
		writeError(w, 405, "method not allowed")
	}
}
