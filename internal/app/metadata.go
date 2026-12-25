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
			writeError(w, 400, "不支持的元数据来源（支持 bgm.tv 和 DLsite 链接）")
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
