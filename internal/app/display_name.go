package app

import (
	"net/http"
	"strings"
	"unicode/utf8"
)

const displayNameMaxRunes = 50

func normalizeDisplayName(raw string) (string, string) {
	name := strings.TrimSpace(raw)
	if utf8.RuneCountInString(name) > displayNameMaxRunes {
		return "", "显示名称不能超过 50 个字符"
	}
	return name, ""
}

// handleMeDisplayName handles PATCH /api/v1/me/display-name.
func (a *App) handleMeDisplayName(w http.ResponseWriter, r *http.Request) {
	if _, viaToken := patAuthFromRequest(r); viaToken {
		writeError(w, 403, "该接口不支持使用访问令牌")
		return
	}
	u, ok := a.currentManagerUser(r)
	if !ok {
		writeError(w, 401, "未登录")
		return
	}
	if r.Method != http.MethodPatch && r.Method != http.MethodPost && r.Method != http.MethodPut {
		writeError(w, 405, "method not allowed")
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	var req struct {
		DisplayName string `json:"display_name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	name, msg := normalizeDisplayName(req.DisplayName)
	if msg != "" {
		writeError(w, 400, msg)
		return
	}
	if err := a.store.UpdateUserDisplayName(u.ID, name); err != nil {
		writeError(w, 500, "保存显示名称失败")
		return
	}
	u.DisplayName = name
	a.audit(r, &u, "", "profile_update", "更新显示名称")
	writeJSON(w, 200, map[string]any{"user": u})
}
