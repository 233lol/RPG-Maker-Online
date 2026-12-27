package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"rpgmaker-online/internal/gamemeta"
)

const (
	settingDlsiteImageMode = "dlsite_image_mode"
	dlsiteImageModeRemote  = "remote"
	dlsiteImageModePrimary = "primary"

	maxDlsiteImageBytes = 8 << 20
	dlsiteImageDir      = "_rmo_dlsite_images"
)

func normalizeDlsiteImageMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case dlsiteImageModePrimary:
		return dlsiteImageModePrimary
	case dlsiteImageModeRemote:
		return dlsiteImageModeRemote
	default:
		return ""
	}
}

// dlsiteImageMode returns the configured DLsite image delivery mode. The
// default uses the original DLsite URL without writing to storage.
func (a *App) dlsiteImageMode() string {
	raw, err := a.store.GetAppSetting(settingDlsiteImageMode)
	if err != nil {
		return dlsiteImageModeRemote
	}
	mode := normalizeDlsiteImageMode(raw)
	if mode == "" {
		return dlsiteImageModeRemote
	}
	return mode
}

func (a *App) dlsiteSettingsPayload() map[string]any {
	return map[string]any{
		"image_mode":           a.dlsiteImageMode(),
		"primary_backend_id":   a.defaultStorageBackendID(),
		"primary_configured":   a.defaultStorageBackendID() > 0,
		"primary_backend_name": a.backendName(a.defaultStorageBackendID()),
	}
}

func (a *App) handleAdminDlsiteSettings(w http.ResponseWriter, r *http.Request, admin User) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, a.dlsiteSettingsPayload())
	case http.MethodPut, http.MethodPost:
		var req struct {
			ImageMode string `json:"image_mode"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		mode := normalizeDlsiteImageMode(req.ImageMode)
		if mode == "" {
			writeError(w, 400, "无效的图片设置")
			return
		}
		if mode == dlsiteImageModePrimary && a.defaultStorageBackendID() <= 0 {
			writeError(w, 400, "请先设置主存储后端")
			return
		}
		if err := a.store.SetAppSetting(settingDlsiteImageMode, mode); err != nil {
			writeError(w, 500, "保存图片设置失败")
			return
		}
		a.audit(r, &admin, "", "dlsite_settings", "DLsite 图片加载方式："+mode)
		writeJSON(w, 200, a.dlsiteSettingsPayload())
	default:
		writeError(w, 405, "method not allowed")
	}
}

func dlsiteImageRel(gameID int64, rawURL string) string {
	u, _ := url.Parse(rawURL)
	ext := ""
	if u != nil {
		ext = strings.ToLower(path.Ext(u.Path))
	}
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp":
	default:
		ext = ".img"
	}
	return path.Join(dlsiteImageDir, strconv.FormatInt(gameID, 10), sha256hex(rawURL)+ext)
}

func dlsiteImageContentType(rawURL string, data []byte) string {
	if len(data) > 0 {
		if sniffed := http.DetectContentType(data); strings.HasPrefix(sniffed, "image/") {
			return sniffed
		}
	}
	if u, err := url.Parse(rawURL); err == nil {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".png":
			return "image/png"
		case ".webp":
			return "image/webp"
		case ".gif":
			return "image/gif"
		}
	}
	return "image/jpeg"
}

func writeDlsiteImage(w http.ResponseWriter, rawURL string, data []byte) {
	w.Header().Set("Content-Type", dlsiteImageContentType(rawURL, data))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

func (a *App) fetchDlsiteImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	if !gamemeta.ValidHTTPURL(rawURL) || !isDLsiteImageHost(rawURL) {
		return nil, "", errors.New("invalid image url")
	}
	fetcher := a.metadataFetcher
	if fetcher == nil {
		fetcher = gamemeta.NewFetcher(a.cfg.MetadataProxy)
	}
	client := fetcher.Client
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("image returned HTTP %d", resp.StatusCode)
	}
	declared := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDlsiteImageBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxDlsiteImageBytes {
		return nil, "", errors.New("image too large")
	}
	if len(data) == 0 {
		return nil, "", errors.New("empty image")
	}
	ct := dlsiteImageContentType(rawURL, data)
	if !strings.HasPrefix(declared, "image/") {
		sniffed := http.DetectContentType(data)
		if !strings.HasPrefix(sniffed, "image/") {
			return nil, "", errors.New("not an image")
		}
		ct = sniffed
	}
	return data, ct, nil
}

func (a *App) proxyDlsiteImage(w http.ResponseWriter, r *http.Request, rawURL string) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	data, _, err := a.fetchDlsiteImage(ctx, rawURL)
	if err != nil {
		writeError(w, 502, "获取图片失败")
		return
	}
	writeDlsiteImage(w, rawURL, data)
}

// serveDlsiteImage serves a validated DLsite image. In primary mode images are
// read from (and cached into) the primary storage backend; in remote mode the
// request redirects to the original DLsite URL.
func (a *App) serveDlsiteImage(w http.ResponseWriter, r *http.Request, gameID int64, rawURL string) {
	mode := a.dlsiteImageMode()
	if mode == dlsiteImageModeRemote {
		// The manager UI uses the original DLsite URL directly in this mode;
		// keep this endpoint working as an authenticated proxy fallback.
		a.proxyDlsiteImage(w, r, rawURL)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ps, err := a.resolvePrimaryStorage()
	if err != nil {
		log.Printf("dlsite image: primary storage unavailable, falling back to proxy: %v", err)
		a.proxyDlsiteImage(w, r, rawURL)
		return
	}
	data, err := a.loadPrimaryDlsiteImage(ctx, ps, gameID, rawURL)
	if err != nil {
		log.Printf("dlsite image: fetch %s failed: %v", rawURL, err)
		writeError(w, 502, "获取图片失败")
		return
	}
	writeDlsiteImage(w, rawURL, data)
}

// loadPrimaryDlsiteImage reads an image from primary storage, lazily fetching
// and caching it on a miss. Concurrent callers (for example the background
// page-image pre-cache and an on-demand request) coalesce onto one download
// and one atomic write so Windows never sees the destination file replaced
// while another request is reading it.
func (a *App) loadPrimaryDlsiteImage(ctx context.Context, ps *primaryStorage, gameID int64, rawURL string) ([]byte, error) {
	rel := dlsiteImageRel(gameID, rawURL)
	if data, err := ps.readFile(ctx, rel, maxDlsiteImageBytes); err == nil {
		return data, nil
	} else if !errors.Is(err, errGameFileNotFound) {
		log.Printf("dlsite image: read primary storage %s failed: %v", rel, err)
	}
	key := fmt.Sprintf("%d|%s", ps.backendID, rel)
	return a.dlsiteImageFlight.Do(key, func() ([]byte, error) {
		if data, err := ps.readFile(ctx, rel, maxDlsiteImageBytes); err == nil {
			return data, nil
		}
		data, _, err := a.fetchDlsiteImage(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		if err := ps.writeFile(ctx, rel, data); err != nil {
			log.Printf("dlsite image: write primary storage %s failed: %v", rel, err)
		}
		return data, nil
	})
}

func collectDlsitePageImages(page *gamemeta.Page) []string {
	if page == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] || !gamemeta.ValidHTTPURL(raw) || !isDLsiteImageHost(raw) {
			return
		}
		seen[raw] = true
		out = append(out, raw)
	}
	for _, content := range page.Languages {
		for _, img := range content.Images {
			add(img)
		}
		for _, section := range content.Sections {
			for _, img := range section.Images {
				add(img)
			}
			for _, block := range section.Blocks {
				if block.Type == "image" {
					add(block.URL)
				}
			}
		}
	}
	return out
}

// cacheDlsiteImagesToPrimary downloads all page images into the primary storage
// backend. It is best-effort and skips images already stored.
func (a *App) cacheDlsiteImagesToPrimary(ctx context.Context, gameID int64, page gamemeta.Page) {
	ps, err := a.resolvePrimaryStorage()
	if err != nil {
		log.Printf("dlsite images: primary storage unavailable: %v", err)
		return
	}
	for _, rawURL := range collectDlsitePageImages(&page) {
		if ctx.Err() != nil {
			return
		}
		rel := dlsiteImageRel(gameID, rawURL)
		if exists, err := ps.exists(ctx, rel); err == nil && exists {
			continue
		}
		if _, err := a.loadPrimaryDlsiteImage(ctx, ps, gameID, rawURL); err != nil {
			log.Printf("dlsite images: fetch %s failed: %v", rawURL, err)
		}
	}
}
