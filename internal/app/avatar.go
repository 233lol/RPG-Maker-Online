package app

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"rpgmaker-online/internal/httpcache"
	"strings"
)

const maxAvatarBytes = 1 << 20 // 1 MiB

// SetUserAvatar stores a user's uploaded avatar image and bumps the version
// timestamp so browsers refresh cached copies.
func (s *Store) SetUserAvatar(userID int64, data []byte, contentType string) (int64, error) {
	ts := now()
	err := s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO user_avatars(user_id,data,content_type,size,updated_at) VALUES(?,?,?,?,?)
			ON CONFLICT(user_id) DO UPDATE SET data=excluded.data, content_type=excluded.content_type, size=excluded.size, updated_at=excluded.updated_at`,
			userID, data, contentType, len(data), ts); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE users SET avatar_updated_at=? WHERE id=?`, ts, userID)
		return err
	})
	if err != nil {
		return 0, err
	}
	s.clearManagerSessionCache()
	s.clearRuntimeSessionCache()
	return ts, nil
}

// DeleteUserAvatar removes the uploaded avatar; the UI falls back to initials.
func (s *Store) DeleteUserAvatar(userID int64) (int64, error) {
	ts := now()
	err := s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM user_avatars WHERE user_id=?`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE users SET avatar_updated_at=? WHERE id=?`, ts, userID)
		return err
	})
	if err != nil {
		return 0, err
	}
	s.clearManagerSessionCache()
	s.clearRuntimeSessionCache()
	return ts, nil
}

func (s *Store) GetUserAvatar(userID int64) ([]byte, string, int64, error) {
	var data []byte
	var ct string
	var updated int64
	err := s.rdb().QueryRow(`SELECT data,content_type,updated_at FROM user_avatars WHERE user_id=?`, userID).
		Scan(&data, &ct, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", 0, errNotFound
	}
	return data, ct, updated, err
}

// handleMeAvatar handles POST/DELETE /api/v1/me/avatar for the signed-in user.
func (a *App) handleMeAvatar(w http.ResponseWriter, r *http.Request) {
	if _, viaToken := patAuthFromRequest(r); viaToken {
		writeError(w, 403, "该接口不支持使用访问令牌")
		return
	}
	u, ok := a.currentManagerUser(r)
	if !ok {
		writeError(w, 401, "未登录")
		return
	}
	switch r.Method {
	case http.MethodPost:
		if !a.mutationAllowed(w, r) {
			return
		}
		ctHeader := strings.ToLower(r.Header.Get("Content-Type"))
		r.Body = http.MaxBytesReader(w, r.Body, maxAvatarBytes+(1<<20))
		var data []byte
		if strings.HasPrefix(ctHeader, "multipart/") {
			if err := r.ParseMultipartForm(maxAvatarBytes + (1 << 20)); err != nil {
				writeError(w, 400, "上传内容过大或格式错误")
				return
			}
			file, _, err := r.FormFile("avatar")
			if err != nil {
				writeError(w, 400, "请选择头像图片")
				return
			}
			data, err = io.ReadAll(io.LimitReader(file, maxAvatarBytes+1))
			file.Close()
			if err != nil {
				writeError(w, 400, "读取头像图片失败")
				return
			}
		} else {
			var err error
			data, err = io.ReadAll(io.LimitReader(r.Body, maxAvatarBytes+1))
			if err != nil {
				writeError(w, 400, "读取头像图片失败")
				return
			}
		}
		if len(data) == 0 {
			writeError(w, 400, "头像内容为空")
			return
		}
		if len(data) > maxAvatarBytes {
			writeError(w, 413, "头像图片不能超过 1 MB")
			return
		}
		ct := http.DetectContentType(data)
		if i := strings.IndexByte(ct, ';'); i >= 0 {
			ct = strings.TrimSpace(ct[:i])
		}
		switch ct {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			writeError(w, 400, "仅支持 PNG / JPEG / GIF / WebP 图片")
			return
		}
		ts, err := a.store.SetUserAvatar(u.ID, data, ct)
		if err != nil {
			writeError(w, 500, "保存头像失败")
			return
		}
		u.AvatarUpdatedAt = ts
		a.audit(r, &u, "", "avatar_update", "更新用户头像")
		writeJSON(w, 200, map[string]any{"ok": true, "user": u})
	case http.MethodDelete:
		if !a.mutationAllowed(w, r) {
			return
		}
		ts, err := a.store.DeleteUserAvatar(u.ID)
		if err != nil {
			writeError(w, 500, "移除头像失败")
			return
		}
		u.AvatarUpdatedAt = ts
		a.audit(r, &u, "", "avatar_delete", "移除用户头像")
		writeJSON(w, 200, map[string]any{"ok": true, "user": u})
	default:
		writeError(w, 405, "method not allowed")
	}
}

// handleUserAvatar serves GET /api/v1/users/{id}/avatar.
func (a *App) handleUserAvatar(w http.ResponseWriter, r *http.Request, viewer User, parts []string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, 405, "method not allowed")
		return
	}
	if len(parts) != 2 {
		writeError(w, 404, "not found")
		return
	}
	id, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的用户 ID")
		return
	}
	target, err := a.store.GetUser(id)
	if err != nil {
		writeError(w, 404, "用户不存在")
		return
	}
	if target.Disabled && viewer.ID != target.ID && viewer.Role != "admin" {
		writeError(w, 404, "用户不存在")
		return
	}
	data, ct, _, err := a.store.GetUserAvatar(id)
	if err != nil {
		writeError(w, 404, "no avatar")
		return
	}
	httpcache.ServeBytesCached(w, r, "avatar", data, ct, "private, max-age=300", "")
}
