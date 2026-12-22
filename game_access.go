package main

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

func (a *App) handleAdminGameAccess(w http.ResponseWriter, r *http.Request, admin User, gameID int64) {
	g, err := a.store.GetGame(gameID)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	switch r.Method {
	case http.MethodGet:
		mode, ids, err := a.store.GetGameAccess(gameID)
		if err != nil {
			writeError(w, 500, "读取访问权限失败")
			return
		}
		writeJSON(w, 200, map[string]any{"access_mode": mode, "user_ids": ids})
	case http.MethodPut:
		var req struct {
			AccessMode string  `json:"access_mode"`
			UserIDs    []int64 `json:"user_ids"`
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
		ids := []int64{}
		if mode == gameAccessRestricted {
			if len(req.UserIDs) > 5000 {
				writeError(w, 400, "指定的用户数量过多")
				return
			}
			users, err := a.store.ListUsers()
			if err != nil {
				writeError(w, 500, "读取用户列表失败")
				return
			}
			valid := make(map[int64]bool, len(users))
			for _, u := range users {
				valid[u.ID] = true
			}
			seen := map[int64]bool{}
			for _, id := range req.UserIDs {
				if !valid[id] {
					writeError(w, 400, "包含不存在的用户")
					return
				}
				if seen[id] {
					continue
				}
				seen[id] = true
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
		if err := a.store.SetGameAccess(gameID, mode, ids); err != nil {
			writeError(w, 500, "保存访问权限失败")
			return
		}
		detail := "所有玩家"
		if mode == gameAccessRestricted {
			names := make([]string, 0, len(ids))
			for _, id := range ids {
				if u, err := a.store.GetUser(id); err == nil {
					names = append(names, u.Username)
				}
			}
			detail = fmt.Sprintf("指定玩家（%d 人）", len(ids))
			if len(names) > 0 {
				detail += "：" + strings.Join(names, "、")
			}
		}
		a.audit(r, &admin, "", "game_access_update", fmt.Sprintf("%s：访问权限设为 %s", g.Name, detail))
		writeJSON(w, 200, map[string]any{"ok": true, "access_mode": mode, "user_ids": ids})
	default:
		writeError(w, 405, "method not allowed")
	}
}
