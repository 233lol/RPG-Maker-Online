package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"rpgmaker-online/internal/gamemeta"
)

const maxCoverBytes = 2 << 20

func (s *Store) SetGameCover(gameID int64, data []byte, contentType string) error {
	_, err := s.db.Exec(`INSERT INTO game_covers(game_id,data,content_type,size,updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(game_id) DO UPDATE SET data=excluded.data, content_type=excluded.content_type, size=excluded.size, updated_at=excluded.updated_at`,
		gameID, data, contentType, len(data), now())
	if err == nil {
		s.bumpGameDetailCache(gameID)
	}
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
	if err == nil {
		s.bumpGameDetailCache(gameID)
	}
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

func parseCoverAspect(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "3:4"
	}
	parts := strings.Split(raw, ":")
	if len(parts) != 2 {
		return 0, errors.New("无效的封面裁剪比例")
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil || w <= 0 || h <= 0 || w > 100 || h > 100 {
		return 0, errors.New("无效的封面裁剪比例")
	}
	return float64(w) / float64(h), nil
}

func sourcePageFirstImage(page *gamemeta.Page) string {
	if page == nil {
		return ""
	}
	langs := make([]string, 0, len(page.Languages))
	for lang := range page.Languages {
		langs = append(langs, lang)
	}
	sort.Strings(langs)
	for _, lang := range langs {
		content := page.Languages[lang]
		for _, img := range content.Images {
			if u := strings.TrimSpace(img); u != "" {
				return u
			}
		}
		for _, sec := range content.Sections {
			for _, img := range sec.Images {
				if u := strings.TrimSpace(img); u != "" {
					return u
				}
			}
		}
	}
	return ""
}

func (a *App) metadataHTTPClient() *http.Client {
	fetcher := a.metadataFetcher
	if fetcher == nil {
		fetcher = gamemeta.NewFetcher(a.cfg.MetadataProxy)
	}
	if fetcher != nil && fetcher.Client != nil {
		return fetcher.Client
	}
	return &http.Client{Timeout: 25 * time.Second}
}

func (a *App) fetchCoverImageBytes(ctx context.Context, rawURL string) ([]byte, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", errors.New("封面图片地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")
	resp, err := a.metadataHTTPClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("图片返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxCoverBytes {
		return nil, "", errors.New("封面图片不能超过 2 MB")
	}
	if len(data) == 0 {
		return nil, "", errors.New("封面内容为空")
	}
	ct := http.DetectContentType(data)
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	switch ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil, "", errors.New("仅支持 PNG / JPEG / GIF / WebP 图片")
	}
	return data, ct, nil
}

// fillGameCover fetches the first image from the game's stored catalog page
// (or its source URL when no page snapshot exists) and saves it as the cover.
func (a *App) fillGameCover(ctx context.Context, g Game) error {
	imageURL := ""
	if page, ok, err := a.store.GetGameSourcePage(g.ID); err == nil && ok {
		imageURL = sourcePageFirstImage(page)
	}
	if imageURL == "" {
		sourceURL := strings.TrimSpace(g.SourceURL)
		if sourceURL == "" {
			return errors.New("未设置来源链接，且没有可用的页面图片")
		}
		fetcher := a.metadataFetcher
		if fetcher == nil {
			fetcher = gamemeta.NewFetcher(a.cfg.MetadataProxy)
		}
		result, fetchErr := fetcher.Fetch(ctx, sourceURL)
		if fetchErr != nil {
			return fmt.Errorf("获取来源页面图片失败：%v", fetchErr)
		}
		if result.Page != nil {
			imageURL = sourcePageFirstImage(result.Page)
			_ = a.store.SaveGameSourcePage(g.ID, *result.Page)
		}
	}
	if imageURL == "" {
		return errors.New("来源页面没有可用图片")
	}
	data, ct, err := a.fetchCoverImageBytes(ctx, imageURL)
	if err != nil {
		return fmt.Errorf("下载封面图片失败：%v", err)
	}
	if err := a.store.SetGameCover(g.ID, data, ct); err != nil {
		return errors.New("保存封面失败")
	}
	a.clearGameCaches()
	return nil
}

// cropGameCover center-crops the stored cover to the requested aspect ratio.
func (a *App) cropGameCover(g Game, aspect string) error {
	ratio, err := parseCoverAspect(aspect)
	if err != nil {
		return err
	}
	data, ct, err := a.store.GetGameCover(g.ID)
	if err != nil {
		return errors.New("没有自定义封面可裁剪")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return errors.New("该封面格式不支持裁剪（请使用 PNG / JPEG / GIF）")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return errors.New("封面尺寸无效")
	}
	cropW, cropH := w, h
	if float64(w)/float64(h) > ratio {
		cropW = int(float64(h) * ratio)
	} else {
		cropH = int(float64(w) / ratio)
	}
	if cropW < 1 {
		cropW = 1
	}
	if cropH < 1 {
		cropH = 1
	}
	x0 := b.Min.X + (w-cropW)/2
	y0 := b.Min.Y + (h-cropH)/2
	dst := image.NewRGBA(image.Rect(0, 0, cropW, cropH))
	draw.Draw(dst, dst.Bounds(), img, image.Pt(x0, y0), draw.Src)
	var out bytes.Buffer
	outCT := ct
	if ct == "image/png" || ct == "image/gif" || ct == "image/webp" {
		if err := png.Encode(&out, dst); err != nil {
			return errors.New("生成封面失败")
		}
		outCT = "image/png"
	} else {
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 90}); err != nil {
			return errors.New("生成封面失败")
		}
		outCT = "image/jpeg"
	}
	if out.Len() > maxCoverBytes {
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80}); err != nil {
			return errors.New("生成封面失败")
		}
		outCT = "image/jpeg"
	}
	if err := a.store.SetGameCover(g.ID, out.Bytes(), outCT); err != nil {
		return errors.New("保存封面失败")
	}
	a.clearGameCaches()
	return nil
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
