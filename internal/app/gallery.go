package app

import (
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"rpgmaker-online/internal/httpcache"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxGalleryImageBytes = 2 << 20
	maxGalleryImages     = 12
	galleryCaptionMax    = 200
)

type GameGalleryImage struct {
	ID          int64  `json:"id"`
	GameID      int64  `json:"game_id"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Caption     string `json:"caption"`
	CreatedAt   int64  `json:"created_at"`
}

type GameGalleryImageWithData struct {
	GameGalleryImage
	Data []byte
}

func (s *Store) ListGameImages(gameID int64) ([]GameGalleryImage, error) {
	rows, err := s.rdb().Query(`SELECT id,game_id,content_type,size,caption,created_at FROM game_images WHERE game_id=? ORDER BY id`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameGalleryImage{}
	for rows.Next() {
		var img GameGalleryImage
		if err := rows.Scan(&img.ID, &img.GameID, &img.ContentType, &img.Size, &img.Caption, &img.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, img)
	}
	return out, rows.Err()
}

func (s *Store) AddGameImage(gameID int64, data []byte, contentType, caption string) (GameGalleryImage, error) {
	img := GameGalleryImage{GameID: gameID, ContentType: contentType, Size: int64(len(data)), Caption: caption, CreatedAt: now()}
	if err := s.db.QueryRow(`INSERT INTO game_images(game_id,data,content_type,size,caption,created_at) VALUES(?,?,?,?,?,?) RETURNING id`,
		gameID, data, contentType, len(data), caption, img.CreatedAt).Scan(&img.ID); err != nil {
		return img, err
	}
	s.bumpGameDetailCache(gameID)
	return img, nil
}

func (s *Store) GetGameImage(gameID, imageID int64) (GameGalleryImageWithData, error) {
	var img GameGalleryImageWithData
	err := s.rdb().QueryRow(`SELECT id,game_id,content_type,size,caption,created_at,data FROM game_images WHERE id=? AND game_id=?`, imageID, gameID).
		Scan(&img.ID, &img.GameID, &img.ContentType, &img.Size, &img.Caption, &img.CreatedAt, &img.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return img, errNotFound
	}
	return img, err
}

func (s *Store) CountGameImages(gameID int64) (int, error) {
	var n int
	err := s.rdb().QueryRow(`SELECT COUNT(*) FROM game_images WHERE game_id=?`, gameID).Scan(&n)
	return n, err
}

func (s *Store) UpdateGameImageCaption(gameID, imageID int64, caption string) (bool, error) {
	res, err := s.db.Exec(`UPDATE game_images SET caption=? WHERE id=? AND game_id=?`, caption, imageID, gameID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.bumpGameDetailCache(gameID)
	}
	return n > 0, nil
}

func (s *Store) DeleteGameImage(gameID, imageID int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM game_images WHERE id=? AND game_id=?`, imageID, gameID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.bumpGameDetailCache(gameID)
	}
	return n > 0, nil
}

func detectGalleryImage(data []byte) (string, bool) {
	ct := http.DetectContentType(data)
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	switch ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return ct, true
	}
	return "", false
}

func (a *App) handleAdminGameGallery(w http.ResponseWriter, r *http.Request, admin User, gameID int64, rest []string) {
	g, err := a.store.GetGame(gameID)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodGet:
			images, err := a.store.ListGameImages(gameID)
			if err != nil {
				writeError(w, 500, "读取截图画廊失败")
				return
			}
			writeJSON(w, 200, map[string]any{"images": images})
		case http.MethodPost:
			if n, err := a.store.CountGameImages(gameID); err == nil && n >= maxGalleryImages {
				writeError(w, 400, "画廊图片数量已达上限")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxGalleryImageBytes+(1<<20))
			caption := ""
			var data []byte
			if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
				if err := r.ParseMultipartForm(maxGalleryImageBytes + (1 << 20)); err != nil {
					writeError(w, 400, "上传内容过大或格式错误")
					return
				}
				caption = strings.TrimSpace(r.FormValue("caption"))
				file, _, err := r.FormFile("image")
				if err != nil {
					writeError(w, 400, "请选择截图图片")
					return
				}
				data, err = io.ReadAll(io.LimitReader(file, maxGalleryImageBytes+1))
				file.Close()
				if err != nil {
					writeError(w, 400, "读取截图图片失败")
					return
				}
			} else {
				caption = strings.TrimSpace(r.URL.Query().Get("caption"))
				data, err = io.ReadAll(io.LimitReader(r.Body, maxGalleryImageBytes+1))
				if err != nil {
					writeError(w, 400, "读取截图图片失败")
					return
				}
			}
			if len(data) == 0 {
				writeError(w, 400, "截图内容为空")
				return
			}
			if len(data) > maxGalleryImageBytes {
				writeError(w, 413, "截图图片不能超过 2 MB")
				return
			}
			if utf8.RuneCountInString(caption) > galleryCaptionMax {
				writeError(w, 400, "截图说明不能超过 200 个字符")
				return
			}
			ct, ok := detectGalleryImage(data)
			if !ok {
				writeError(w, 400, "仅支持 PNG / JPEG / GIF / WebP 图片")
				return
			}
			img, err := a.store.AddGameImage(gameID, data, ct, caption)
			if err != nil {
				writeError(w, 500, "保存截图失败")
				return
			}
			a.audit(r, &admin, "", "game_gallery_add", "添加游戏截图："+g.Name)
			writeJSON(w, 201, map[string]any{"image": img})
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if len(rest) == 1 {
		imageID, ok := parseID(rest[0])
		if !ok {
			writeError(w, 400, "无效的截图 ID")
			return
		}
		switch r.Method {
		case http.MethodPatch:
			var req struct {
				Caption string `json:"caption"`
			}
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			caption := strings.TrimSpace(req.Caption)
			if utf8.RuneCountInString(caption) > galleryCaptionMax {
				writeError(w, 400, "截图说明不能超过 200 个字符")
				return
			}
			found, err := a.store.UpdateGameImageCaption(gameID, imageID, caption)
			if err != nil {
				writeError(w, 500, "保存截图说明失败")
				return
			}
			if !found {
				writeError(w, 404, "截图不存在")
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		case http.MethodDelete:
			found, err := a.store.DeleteGameImage(gameID, imageID)
			if err != nil {
				writeError(w, 500, "删除截图失败")
				return
			}
			if !found {
				writeError(w, 404, "截图不存在")
				return
			}
			a.audit(r, &admin, "", "game_gallery_delete", "删除游戏截图："+g.Name)
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	writeError(w, 404, "not found")
}

func (a *App) handleGameGalleryImage(w http.ResponseWriter, r *http.Request, gameID, imageID int64, u User) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, 405, "method not allowed")
		return
	}
	if _, ok := a.gameAccess(w, r, u, gameID); !ok {
		return
	}
	img, err := a.store.GetGameImage(gameID, imageID)
	if err != nil {
		if !errors.Is(err, errNotFound) {
			log.Printf("gallery image read error: %v", err)
		}
		writeError(w, 404, "截图不存在")
		return
	}
	etag := `"` + strconv.FormatInt(img.ID, 10) + `-` + strconv.FormatInt(img.CreatedAt, 10) + `-` + strconv.FormatInt(img.Size, 10) + `"`
	httpcache.ServeBytesCached(w, r, "gallery", img.Data, img.ContentType, "private, max-age=300", etag)
}
