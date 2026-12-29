package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"rpgmaker-online/internal/gamemeta"
)

func validHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}

// handleAdminMetadataFetch accepts a bgm.tv or DLsite URL and returns the
// metadata parsed by the server (optionally through the configured proxy).
func (a *App) handleAdminMetadataFetch(w http.ResponseWriter, r *http.Request, admin User) {
	var req struct {
		URL string `json:"url"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	raw := strings.TrimSpace(req.URL)
	if raw == "" {
		writeError(w, 400, "请输入元数据链接")
		return
	}
	if len(raw) > 1000 {
		writeError(w, 400, "元数据链接过长")
		return
	}
	fetcher := a.metadataFetcher
	if fetcher == nil {
		fetcher = gamemeta.NewFetcher(a.cfg.MetadataProxy)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	meta, err := fetcher.Fetch(ctx, raw)
	if err != nil {
		switch {
		case errors.Is(err, gamemeta.ErrInvalidURL):
			writeError(w, 400, "元数据链接无效")
		case errors.Is(err, gamemeta.ErrUnsupportedSource):
			writeError(w, 400, "不支持的元数据来源（支持 bgm.tv、DLsite、Steam 和 VNDB 链接）")
		case errors.Is(err, gamemeta.ErrInvalidProxy):
			writeError(w, 500, "元数据代理配置无效")
		case errors.Is(err, gamemeta.ErrParseFailed):
			writeError(w, 502, "解析元数据失败")
		default:
			writeError(w, 502, "获取元数据失败："+err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]any{"metadata": meta})
}

func (a *App) handleGameDlsite(w http.ResponseWriter, r *http.Request, id int64, rest []string) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	if _, ok := a.gameAccess(w, r, u, id); !ok {
		return
	}
	if len(rest) == 0 {
		page, exists, err := a.store.GetGameSourcePage(id)
		if err != nil {
			writeError(w, 500, "读取游戏页面失败")
			return
		}
		if !exists || page == nil || page.Source != "dlsite" {
			writeError(w, 404, "游戏页面不存在")
			return
		}
		writeJSON(w, 200, map[string]any{"page": page})
		return
	}
	if len(rest) == 1 && rest[0] == "image" {
		a.handleGameDlsiteImage(w, r, id)
		return
	}
	writeError(w, 404, "not found")
}

func isDLsiteImageHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	for _, suffix := range []string{"dlsite.com", "dlsite.jp"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func (a *App) handleGameDlsiteImage(w http.ResponseWriter, r *http.Request, id int64) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" || len(raw) > 1000 || !gamemeta.ValidHTTPURL(raw) || !isDLsiteImageHost(raw) {
		writeError(w, 400, "无效的图片链接")
		return
	}
	page, exists, err := a.store.GetGameSourcePage(id)
	if err != nil {
		writeError(w, 500, "读取游戏页面失败")
		return
	}
	if !exists || page == nil {
		writeError(w, 404, "游戏页面不存在")
		return
	}
	allowed := false
	for _, content := range page.Languages {
		for _, img := range content.Images {
			if img == raw {
				allowed = true
				break
			}
		}
		if !allowed {
			for _, section := range content.Sections {
				for _, img := range section.Images {
					if img == raw {
						allowed = true
						break
					}
				}
				if !allowed {
					for _, block := range section.Blocks {
						if block.Type == "image" && block.URL == raw {
							allowed = true
							break
						}
					}
				}
				if allowed {
					break
				}
			}
		}
		if allowed {
			break
		}
	}
	if !allowed {
		writeError(w, 400, "无效的图片链接")
		return
	}
	a.serveDlsiteImage(w, r, id, raw)
}
