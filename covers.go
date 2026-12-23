package main

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
)

const maxCoverBytes = 2 << 20

func (s *Store) SetGameCover(gameID int64, data []byte, contentType string) error {
	_, err := s.db.Exec(`INSERT INTO game_covers(game_id,data,content_type,size,updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(game_id) DO UPDATE SET data=excluded.data, content_type=excluded.content_type, size=excluded.size, updated_at=excluded.updated_at`,
		gameID, data, contentType, len(data), now())
	return err
}

func (s *Store) GetGameCover(gameID int64) ([]byte, string, error) {
	var data []byte
	var ct string
	err := s.rdb().QueryRow(`SELECT data,content_type FROM game_covers WHERE game_id=?`, gameID).Scan(&data, &ct)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", errNotFound
	}
	return data, ct, err
}

func (s *Store) DeleteGameCover(gameID int64) error {
	_, err := s.db.Exec(`DELETE FROM game_covers WHERE game_id=?`, gameID)
	return err
}

func (s *Store) HasGameCover(gameID int64) bool {
	var one int
	return s.rdb().QueryRow(`SELECT 1 FROM game_covers WHERE game_id=?`, gameID).Scan(&one) == nil
}

func (s *Store) GameCoverIDs() (map[int64]bool, error) {
	rows, err := s.rdb().Query(`SELECT game_id FROM game_covers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// handleAdminGameCover lets an admin upload or remove a custom game cover image.
func (a *App) handleAdminGameCover(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	switch r.Method {
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, maxCoverBytes+(1<<20))
		var data []byte
		if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
			if err := r.ParseMultipartForm(maxCoverBytes + (1 << 20)); err != nil {
				writeError(w, 400, "上传内容过大或格式错误")
				return
			}
			file, _, err := r.FormFile("cover")
			if err != nil {
				writeError(w, 400, "请选择封面图片")
				return
			}
			data, err = io.ReadAll(io.LimitReader(file, maxCoverBytes+1))
			file.Close()
			if err != nil {
				writeError(w, 400, "读取封面图片失败")
				return
			}
		} else {
			data, err = io.ReadAll(io.LimitReader(r.Body, maxCoverBytes+1))
			if err != nil {
				writeError(w, 400, "读取封面图片失败")
				return
			}
		}
		if len(data) == 0 {
			writeError(w, 400, "封面内容为空")
			return
		}
		if len(data) > maxCoverBytes {
			writeError(w, 413, "封面图片不能超过 2 MB")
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
		if err := a.store.SetGameCover(id, data, ct); err != nil {
			writeError(w, 500, "保存封面失败")
			return
		}
		a.audit(r, &admin, "", "game_cover_update", "更新游戏封面："+g.Name)
		writeJSON(w, 200, map[string]any{"ok": true, "has_icon": true, "custom_cover": true})
	case http.MethodDelete:
		if err := a.store.DeleteGameCover(id); err != nil {
			writeError(w, 500, "移除封面失败")
			return
		}
		a.audit(r, &admin, "", "game_cover_delete", "移除自定义封面："+g.Name)
		writeJSON(w, 200, map[string]any{"ok": true, "has_icon": g.IconPath != "", "custom_cover": false})
	default:
		writeError(w, 405, "method not allowed")
	}
}
