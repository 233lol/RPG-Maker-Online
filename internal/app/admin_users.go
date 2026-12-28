package app

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type AdminUserView struct {
	User
	StorageUsage
}

func parsePagedQuery(r *http.Request, pageKey, sizeKey string, defaultSize, maxSize int) (page, size int, paged bool) {
	q := r.URL.Query()
	_, hasPage := q[pageKey]
	_, hasSize := q[sizeKey]
	if !hasPage && !hasSize {
		return 1, 0, false
	}
	page = 1
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get(pageKey))); err == nil && v > 0 {
		page = v
	}
	size = defaultSize
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get(sizeKey))); err == nil && v > 0 {
		size = v
	}
	if maxSize > 0 && size > maxSize {
		size = maxSize
	}
	if size < 1 {
		size = 1
	}
	return page, size, true
}

func pagedOffset(page, size int) int {
	offset := (page - 1) * size
	if offset < 0 {
		return 0
	}
	return offset
}

func (a *App) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		page, pageSize, paged := parsePagedQuery(r, "page", "page_size", 50, 200)
		if paged {
			users, total, err := a.store.ListUsersPage(pageSize, pagedOffset(page, pageSize))
			if err != nil {
				writeError(w, 500, "读取用户失败")
				return
			}
			ids := make([]int64, len(users))
			for i, u := range users {
				ids[i] = u.ID
			}
			usage, _ := a.store.MapUserStorageUsageForIDs(ids)
			views := make([]AdminUserView, 0, len(users))
			for _, u := range users {
				views = append(views, AdminUserView{User: u, StorageUsage: usage[u.ID]})
			}
			writeJSON(w, 200, map[string]any{"users": views, "total": total, "page": page, "page_size": pageSize})
			return
		}
		users, err := a.store.ListUsers()
		if err != nil {
			writeError(w, 500, "读取用户失败")
			return
		}
		usage, _ := a.store.MapUserStorageUsage()
		views := make([]AdminUserView, 0, len(users))
		for _, u := range users {
			views = append(views, AdminUserView{User: u, StorageUsage: usage[u.ID]})
		}
		writeJSON(w, 200, map[string]any{"users": views, "total": len(views)})
	case http.MethodPost:
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Role     string `json:"role"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		req.Username = strings.TrimSpace(req.Username)
		if !validUsername(req.Username) {
			writeError(w, 400, "用户名需为 3-32 位字母、数字、下划线、横线或点")
			return
		}
		if msg := a.passwordPolicyError(req.Password); msg != "" {
			writeError(w, 400, msg)
			return
		}
		if req.Role != "admin" {
			req.Role = "user"
		}
		hash, err := hashPassword(req.Password)
		if err != nil {
			writeError(w, 500, "密码处理失败")
			return
		}
		u, err := a.store.CreateUser(req.Username, hash, req.Role)
		if err != nil {
			if isUniqueConstraintError(err) {
				writeError(w, 409, "用户名已存在")
			} else {
				writeError(w, 500, "创建账号失败")
			}
			return
		}
		me, _ := a.currentManagerUser(r)
		a.audit(r, &me, "", "user_create", fmt.Sprintf("创建用户 %s（角色 %s）", req.Username, req.Role))
		writeJSON(w, 201, map[string]any{"user": u})
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (a *App) handleAdminUserByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || len(parts) > 2 {
		writeError(w, 400, "bad id")
		return
	}
	me, _ := a.currentManagerUser(r)
	if len(parts) == 2 && parts[1] == "logout" && r.Method == http.MethodPost {
		if id == me.ID {
			writeError(w, 400, "请在顶部栏退出当前账号")
			return
		}
		target, err := a.store.GetUser(id)
		if err != nil {
			writeError(w, 404, "用户不存在")
			return
		}
		if err := a.store.DeleteSessionsByUser(id); err != nil {
			writeError(w, 500, "退出登录失败")
			return
		}
		a.store.DeleteLoginChallengesByUser(id)
		a.store.DeleteRuntimeSessionsByUser(id)
		a.audit(r, &me, "", "user_force_logout", "强制用户 "+target.Username+" 下线")
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if r.Method == http.MethodPatch {
		var req struct {
			Role       *string `json:"role"`
			Disabled   *bool   `json:"disabled"`
			Password   *string `json:"password"`
			QuotaBytes *int64  `json:"quota_bytes"`
			ResetTOTP  *bool   `json:"reset_totp"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		if req.QuotaBytes != nil && *req.QuotaBytes < 0 {
			writeError(w, 400, "存储配额不能为负数")
			return
		}
		target, err := a.store.GetUser(id)
		if err != nil {
			writeError(w, 404, "用户不存在")
			return
		}
		role := target.Role
		if req.Role != nil && (*req.Role == "admin" || *req.Role == "user") {
			role = *req.Role
		}
		disabled := target.Disabled
		if req.Disabled != nil {
			disabled = *req.Disabled
		}
		if target.ID == me.ID && (disabled || role != "admin") {
			writeError(w, 400, "不能禁用自己或移除自己的管理员权限")
			return
		}
		if target.ID == me.ID && req.ResetTOTP != nil && *req.ResetTOTP {
			writeError(w, 400, "请通过顶部栏“两步验证”关闭自己的两步验证")
			return
		}
		hash := ""
		if req.Password != nil {
			if msg := a.passwordPolicyError(*req.Password); msg != "" {
				writeError(w, 400, msg)
				return
			}
			hash, err = hashPassword(*req.Password)
			if err != nil {
				writeError(w, 500, "密码处理失败")
				return
			}
		}
		if err := a.store.UpdateUser(id, role, disabled, hash); err != nil {
			writeError(w, 500, "更新失败")
			return
		}
		if req.QuotaBytes != nil {
			if err := a.store.UpdateUserQuota(id, *req.QuotaBytes); err != nil {
				writeError(w, 500, "更新配额失败")
				return
			}
		}
		if req.ResetTOTP != nil && *req.ResetTOTP {
			if err := a.store.DisableUserTOTP(id); err != nil {
				writeError(w, 500, "重置两步验证失败")
				return
			}
		}
		if disabled {
			a.store.DeleteLoginChallengesByUser(id)
			a.store.DeleteRuntimeSessionsByUser(id)
			_ = a.store.DeleteSessionsByUser(id)
			_ = a.store.DeleteLaunchTicketsByUser(id)
		}
		if req.Password != nil {
			// Resetting another user's password must also end their existing
			// logins and game runtime sessions.
			a.store.DeleteLoginChallengesByUser(id)
			if id == me.ID {
				if tok := bearerOrCookie(r); tok != "" {
					_ = a.store.DeleteOtherSessions(id, sha256hex(tok))
				}
			} else {
				_ = a.store.DeleteSessionsByUser(id)
			}
			a.store.DeleteRuntimeSessionsByUser(id)
		}
		changes := []string{}
		if role != target.Role {
			changes = append(changes, "角色 "+target.Role+"→"+role)
		}
		if disabled != target.Disabled {
			if disabled {
				changes = append(changes, "禁用账号")
			} else {
				changes = append(changes, "启用账号")
			}
		}
		if req.QuotaBytes != nil {
			changes = append(changes, fmt.Sprintf("配额=%d", *req.QuotaBytes))
		}
		if req.Password != nil {
			changes = append(changes, "重置密码")
		}
		if req.ResetTOTP != nil && *req.ResetTOTP && target.TOTPEnabled {
			changes = append(changes, "重置两步验证")
		}
		if len(changes) > 0 {
			a.audit(r, &me, "", "user_update", "用户 "+target.Username+"："+strings.Join(changes, "，"))
		}
		u, _ := a.store.GetUser(id)
		writeJSON(w, 200, map[string]any{"user": u})
		return
	}
	if r.Method == http.MethodDelete {
		if id == me.ID {
			writeError(w, 400, "不能删除自己")
			return
		}
		target, err := a.store.GetUser(id)
		if err != nil {
			writeError(w, 404, "用户不存在")
			return
		}
		if err := a.store.DeleteUser(id); err != nil {
			writeError(w, 500, "删除失败")
			return
		}
		a.audit(r, &me, "", "user_delete", "删除用户 "+target.Username)
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	writeError(w, 405, "method not allowed")
}

var _ = time.Now

func (a *App) handleAdminBatchUsers(w http.ResponseWriter, r *http.Request) {
	me, _ := a.currentManagerUser(r)
	var req struct {
		IDs        []int64 `json:"ids"`
		Disabled   *bool   `json:"disabled"`
		QuotaBytes *int64  `json:"quota_bytes"`
		Role       *string `json:"role"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 500 {
		writeError(w, 400, "请选择 1-500 个用户")
		return
	}
	if req.Disabled == nil && req.QuotaBytes == nil && req.Role == nil {
		writeError(w, 400, "没有需要修改的内容")
		return
	}
	if req.QuotaBytes != nil && *req.QuotaBytes < 0 {
		writeError(w, 400, "存储配额不能为负数")
		return
	}
	if req.Role != nil && *req.Role != "admin" && *req.Role != "user" {
		writeError(w, 400, "无效的角色")
		return
	}
	seen := map[int64]bool{}
	updated := 0
	names := []string{}
	for _, id := range req.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		target, err := a.store.GetUser(id)
		if err != nil {
			continue
		}
		if target.ID == me.ID {
			if req.Disabled != nil && *req.Disabled {
				writeError(w, 400, "不能禁用自己")
				return
			}
			if req.Role != nil && *req.Role != "admin" {
				writeError(w, 400, "不能移除自己的管理员权限")
				return
			}
		}
		role := target.Role
		if req.Role != nil {
			role = *req.Role
		}
		disabled := target.Disabled
		if req.Disabled != nil {
			disabled = *req.Disabled
		}
		if err := a.store.UpdateUser(target.ID, role, disabled, ""); err != nil {
			writeError(w, 500, "更新失败："+target.Username)
			return
		}
		if req.QuotaBytes != nil {
			if err := a.store.UpdateUserQuota(target.ID, *req.QuotaBytes); err != nil {
				writeError(w, 500, "更新配额失败："+target.Username)
				return
			}
		}
		if disabled {
			a.store.DeleteLoginChallengesByUser(target.ID)
			a.store.DeleteRuntimeSessionsByUser(target.ID)
			_ = a.store.DeleteSessionsByUser(target.ID)
			_ = a.store.DeleteLaunchTicketsByUser(target.ID)
		}
		updated++
		names = append(names, target.Username)
	}
	if updated == 0 {
		writeError(w, 404, "没有找到要修改的用户")
		return
	}
	a.audit(r, &me, "", "user_batch_update", fmt.Sprintf("批量更新 %d 个用户：%s", updated, strings.Join(names, "、")))
	writeJSON(w, 200, map[string]any{"updated": updated})
}

func (a *App) handleAdminImportUsers(w http.ResponseWriter, r *http.Request) {
	me, _ := a.currentManagerUser(r)
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	lines := strings.Split(strings.ReplaceAll(req.Text, "\r\n", "\n"), "\n")
	type row struct {
		line     int
		username string
		password string
		role     string
		quota    int64
	}
	existing, err := a.store.ListUsers()
	if err != nil {
		writeError(w, 500, "读取用户失败")
		return
	}
	seen := map[string]bool{}
	for _, u := range existing {
		seen[strings.ToLower(u.Username)] = true
	}
	rows := []row{}
	errs := []string{}
	for i, raw := range lines {
		lineNo := i + 1
		line := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ",")
		for j := range fields {
			fields[j] = strings.TrimSpace(fields[j])
		}
		if lineNo == 1 && strings.EqualFold(fields[0], "username") {
			continue
		}
		if len(fields) < 2 {
			errs = append(errs, fmt.Sprintf("第 %d 行：格式应为 username,password[,role[,quota_mb]]", lineNo))
			continue
		}
		username, password := fields[0], fields[1]
		if !validUsername(username) {
			errs = append(errs, fmt.Sprintf("第 %d 行：用户名 %q 需为 3-32 位字母、数字、下划线、横线或点", lineNo, username))
			continue
		}
		if msg := a.passwordPolicyError(password); msg != "" {
			errs = append(errs, fmt.Sprintf("第 %d 行：%s", lineNo, msg))
			continue
		}
		key := strings.ToLower(username)
		if seen[key] {
			errs = append(errs, fmt.Sprintf("第 %d 行：用户名 %q 已存在或重复", lineNo, username))
			continue
		}
		role := "user"
		if len(fields) >= 3 && fields[2] != "" {
			if fields[2] != "admin" && fields[2] != "user" {
				errs = append(errs, fmt.Sprintf("第 %d 行：无效角色 %q", lineNo, fields[2]))
				continue
			}
			role = fields[2]
		}
		var quota int64
		if len(fields) >= 4 && fields[3] != "" {
			mb, err := strconv.ParseFloat(fields[3], 64)
			if err != nil || mb < 0 {
				errs = append(errs, fmt.Sprintf("第 %d 行：无效配额 %q", lineNo, fields[3]))
				continue
			}
			quota = int64(mb * 1024 * 1024)
		}
		seen[key] = true
		rows = append(rows, row{line: lineNo, username: username, password: password, role: role, quota: quota})
	}
	if len(errs) > 0 {
		msgErrs := errs
		if len(msgErrs) > 5 {
			msgErrs = append(append([]string{}, msgErrs[:5]...), fmt.Sprintf("…其余 %d 项错误", len(errs)-5))
		}
		writeJSON(w, 400, map[string]any{"error": "导入数据校验失败：" + strings.Join(msgErrs, "；"), "code": "invalid_import", "errors": errs})
		return
	}
	if len(rows) == 0 {
		writeError(w, 400, "没有可导入的用户")
		return
	}
	if len(rows) > 200 {
		writeError(w, 400, "一次最多导入 200 个用户")
		return
	}
	created := []string{}
	for _, row := range rows {
		hash, err := hashPassword(row.password)
		if err != nil {
			writeError(w, 500, "密码处理失败")
			return
		}
		u, err := a.store.CreateUser(row.username, hash, row.role)
		if err != nil {
			writeError(w, 409, "创建用户失败："+row.username)
			return
		}
		if row.quota > 0 {
			if err := a.store.UpdateUserQuota(u.ID, row.quota); err != nil {
				writeError(w, 500, "设置配额失败："+row.username)
				return
			}
		}
		created = append(created, row.username)
	}
	a.audit(r, &me, "", "user_import", fmt.Sprintf("批量导入 %d 个用户：%s", len(created), strings.Join(created, "、")))
	writeJSON(w, 201, map[string]any{"created": created, "count": len(created)})
}
