package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func parseID(s string) (int64, bool) {
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0
}

func (a *App) requireUser(w http.ResponseWriter, r *http.Request) (User, bool) {
	u, ok := a.currentManagerUser(r)
	if !ok {
		writeError(w, 401, "未登录或登录已过期")
		return u, false
	}
	return u, true
}

func (a *App) requireAdmin(w http.ResponseWriter, r *http.Request) (User, bool) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return u, false
	}
	if u.Role != "admin" {
		writeError(w, 403, "需要管理员权限")
		return u, false
	}
	return u, true
}

func (a *App) mutationAllowed(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if !sameOrigin(r) {
		writeError(w, 403, "跨站请求被拒绝")
		return false
	}
	return true
}

// gameAccess returns a game the user is allowed to play/view. Restricted games
// are reported as not found to avoid revealing their existence.
func (a *App) gameAccess(w http.ResponseWriter, r *http.Request, user User, id int64) (Game, bool) {
	g, err := a.store.GetGame(id)
	if err != nil || (!g.Enabled && user.Role != "admin") {
		writeError(w, 404, "游戏不存在")
		return g, false
	}
	if user.Role != "admin" && g.AccessMode == gameAccessRestricted {
		allowed, err := a.store.CanUserAccessGame(user.ID, id)
		if err != nil || !allowed {
			writeError(w, 404, "游戏不存在")
			return g, false
		}
	}
	return g, true
}

// ---------- /api/v1/games ----------

func (a *App) apiGames(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	a.listGames(w, u)
}

func (a *App) listGames(w http.ResponseWriter, u User) {
	games, err := a.store.ListGames(u.Role == "admin")
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	var allowedRestricted map[int64]bool
	if u.Role != "admin" {
		hasRestricted := false
		for _, g := range games {
			if g.AccessMode == gameAccessRestricted {
				hasRestricted = true
				break
			}
		}
		if hasRestricted {
			allowedRestricted, err = a.store.AllowedGameIDs(u.ID)
			if err != nil {
				writeError(w, 500, "读取游戏列表失败")
				return
			}
		}
	}
	states, err := a.store.MapUserGameStates(u.ID)
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	counts, err := a.store.SaveCounts(u.ID)
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	covers, err := a.store.GameCoverIDs()
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	ratings, err := a.store.MapGameRatings()
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	out := make([]map[string]any, 0, len(games))
	for _, g := range games {
		if u.Role != "admin" && g.AccessMode == gameAccessRestricted && !allowedRestricted[g.ID] {
			continue
		}
		st := states[g.ID]
		cnt := counts[g.ID]
		rating := ratings[g.ID]
		out = append(out, map[string]any{
			"id": g.ID, "key": g.Key, "name": g.Name, "engine": g.Engine,
			"title": g.Title, "version": g.Version, "description": g.Description,
			"tags": g.Tags, "enabled": g.Enabled, "has_icon": g.IconPath != "" || covers[g.ID],
			"favorite": st.Favorite, "last_played_at": st.LastPlayedAt, "play_count": st.PlayCount,
			"playtime_seconds": st.PlaytimeSeconds,
			"save_count":       cnt[0], "save_bytes": cnt[1],
			"rating_avg": rating.Average, "rating_count": rating.Count,
		})
	}
	writeJSON(w, 200, map[string]any{"games": out})
}

func (a *App) apiGame(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/games/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的游戏 ID")
		return
	}
	if len(parts) == 1 {
		a.handleGameRoot(w, r, id)
		return
	}
	switch parts[1] {
	case "favorite":
		a.handleFavorite(w, r, id)
	case "icon":
		a.handleGameIcon(w, r, id)
	case "review":
		a.handleGameReview(w, r, id)
	case "reviews":
		a.handleGameReviews(w, r, id, parts[2:])
	case "saves":
		a.handleSaves(w, r, id, parts[2:])
	case "snapshots":
		a.handleSnapshots(w, r, id, parts[2:])
	default:
		writeError(w, 404, "not found")
	}
}

func (a *App) handleGameRoot(w http.ResponseWriter, r *http.Request, id int64) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPatch {
		if u.Role != "admin" {
			writeError(w, 403, "需要管理员权限")
			return
		}
		if !a.mutationAllowed(w, r) {
			return
		}
		g, ok := a.gameAccess(w, r, u, id)
		if !ok {
			return
		}
		_ = g
		var req struct {
			Name        *string `json:"name"`
			Description *string `json:"description"`
			Tags        *string `json:"tags"`
			Enabled     *bool   `json:"enabled"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		if req.Name != nil {
			g.Name = strings.TrimSpace(*req.Name)
			if g.Name == "" || len(g.Name) > 120 {
				writeError(w, 400, "游戏名称需为 1-120 个字符")
				return
			}
		}
		if req.Description != nil {
			g.Description = strings.TrimSpace(*req.Description)
			if len(g.Description) > 2000 {
				writeError(w, 400, "简介太长")
				return
			}
		}
		if req.Tags != nil {
			g.Tags = strings.TrimSpace(*req.Tags)
			if len(g.Tags) > 200 {
				writeError(w, 400, "标签太长")
				return
			}
		}
		if req.Enabled != nil {
			g.Enabled = *req.Enabled
		}
		if err := a.store.UpdateGameFields(id, g.Name, g.Description, g.Tags, g.Enabled); err != nil {
			writeError(w, 500, "保存失败")
			return
		}
		g, _ = a.store.GetGame(id)
		writeJSON(w, 200, map[string]any{"game": g})
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	g, ok := a.gameAccess(w, r, u, id)
	if !ok {
		return
	}
	st, _ := a.store.GetUserGameState(u.ID, id)
	saves, err := a.store.ListSaveMetas(u.ID, id)
	if err != nil {
		writeError(w, 500, "读取存档失败")
		return
	}
	// Never expose server filesystem paths to regular players.
	isAdmin := u.Role == "admin"
	gameOut := g
	if !isAdmin {
		gameOut.RootPath = ""
		gameOut.WebRoot = ""
	}
	saveViews := a.enrichSaveMetas(u.ID, g, saves)
	snapshots, err := a.store.ListSnapshots(u.ID, id)
	if err != nil {
		writeError(w, 500, "读取快照失败")
		return
	}
	customCover := a.store.HasGameCover(id)
	ratingStats, _ := a.store.GetGameRatingStats(id)
	reviews, _ := a.store.ListGameReviews(id, 50)
	myReview, _ := a.store.GetUserReview(u.ID, id)
	if reviews == nil {
		reviews = []GameReview{}
	}
	resp := map[string]any{
		"game": gameOut, "favorite": st.Favorite, "last_played_at": st.LastPlayedAt, "play_count": st.PlayCount,
		"playtime_seconds": st.PlaytimeSeconds,
		"saves":            saveViews, "max_save_bytes": a.cfg.MaxSaveBytes, "is_admin": isAdmin,
		"has_icon": g.IconPath != "" || customCover, "custom_cover": customCover, "history_keep": a.cfg.HistoryKeep,
		"snapshots": snapshots, "snapshot_limit": a.cfg.SnapshotLimit,
		"rating_avg": ratingStats.Average, "rating_count": ratingStats.Count,
		"my_review": myReview, "reviews": reviews,
	}
	if isAdmin {
		resp["root_exists"] = dirExists(g.RootPath)
		events, _ := a.store.ListEvents(id, 20)
		resp["events"] = events
		if mode, ids, err := a.store.GetGameAccess(id); err == nil {
			resp["access_mode"] = mode
			resp["access_user_ids"] = ids
		}
	}
	writeJSON(w, 200, resp)
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func (a *App) handleFavorite(w http.ResponseWriter, r *http.Request, id int64) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	if _, ok := a.gameAccess(w, r, u, id); !ok {
		return
	}
	fav, err := a.store.ToggleFavorite(u.ID, id)
	if err != nil {
		writeError(w, 500, "操作失败")
		return
	}
	writeJSON(w, 200, map[string]any{"favorite": fav})
}

func (a *App) handleGameIcon(w http.ResponseWriter, r *http.Request, id int64) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	g, ok := a.gameAccess(w, r, u, id)
	if !ok {
		return
	}
	if cover, ct, err := a.store.GetGameCover(id); err == nil {
		serveBytesCached(w, r, "cover", cover, ct, "private, max-age=300", "")
		return
	}
	if g.IconPath == "" {
		writeError(w, 404, "no icon")
		return
	}
	root, err := os.OpenRoot(g.RootPath)
	if err != nil {
		writeError(w, 404, "icon missing")
		return
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(g.IconPath))
	if err != nil {
		writeError(w, 404, "icon missing")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() || st.Size() > 8<<20 {
		writeError(w, 404, "icon missing")
		return
	}
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(g.IconPath)))
	if ct == "" {
		ct = "image/png"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.ServeContent(w, r, filepath.Base(g.IconPath), st.ModTime(), f)
}

// ---------- save file management ----------

func (a *App) handleSaves(w http.ResponseWriter, r *http.Request, gameID int64, parts []string) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	game, ok := a.gameAccess(w, r, u, gameID)
	if !ok {
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}

	// /saves
	if len(parts) == 0 || parts[0] == "" {
		switch r.Method {
		case http.MethodGet:
			saves, err := a.store.ListSaveMetas(u.ID, gameID)
			if err != nil {
				writeError(w, 500, "读取存档失败")
				return
			}
			writeJSON(w, 200, map[string]any{"saves": a.enrichSaveMetas(u.ID, game, saves), "max_save_bytes": a.cfg.MaxSaveBytes})
		case http.MethodPost:
			a.importSaves(w, r, u, gameID)
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if parts[0] == "export" && r.Method == http.MethodGet {
		a.exportSaves(w, r, u, gameID)
		return
	}
	if parts[0] == "batch-delete" && r.Method == http.MethodPost {
		a.handleSavesBatchDelete(w, r, u, gameID)
		return
	}
	sid, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的存档 ID")
		return
	}
	f, err := a.store.GetSaveFileByID(sid, u.ID, gameID)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "存档不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取存档失败")
		return
	}
	if len(parts) == 1 {
		if r.Method == http.MethodDelete {
			meta, err := a.store.DeleteSaveFile(u.ID, gameID, f.Name, f.Version)
			if errors.Is(err, errConflict) {
				writeError(w, 409, "存档版本已变化，请刷新后重试")
				return
			}
			if err != nil {
				writeError(w, 500, "删除失败")
				return
			}
			a.audit(r, &u, "", "save_delete", game.Name+" / "+f.Name)
			writeJSON(w, 200, map[string]any{"save": meta})
			return
		}
		writeError(w, 405, "method not allowed")
		return
	}
	switch {
	case parts[1] == "diff" && len(parts) == 2 && r.Method == http.MethodGet:
		a.saveRevisionDiff(w, r, u, game, gameID, f)
	case parts[1] == "download" && r.Method == http.MethodGet:
		a.sendSaveDownload(w, r, f.Name, f.Data, f.SHA256, f.UpdatedAt)
	case parts[1] == "revisions" && len(parts) == 2 && r.Method == http.MethodGet:
		revs, err := a.store.ListRevisions(f.ID)
		if err != nil {
			writeError(w, 500, "读取历史版本失败")
			return
		}
		writeJSON(w, 200, map[string]any{"revisions": revs, "file": map[string]any{"id": f.ID, "name": f.Name, "version": f.Version, "deleted": f.Deleted}})
	case parts[1] == "restore" && r.Method == http.MethodPost:
		var req struct {
			Version int64 `json:"version"`
		}
		if err := readJSON(r, &req); err != nil || req.Version <= 0 {
			writeError(w, 400, "请求格式错误")
			return
		}
		rev, err := a.store.GetRevision(f.ID, req.Version)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "历史版本不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取历史版本失败")
			return
		}
		meta, err := a.store.ManagerPutSave(u.ID, gameID, f.Name, rev.Data, rev.SHA256, "restore", a.cfg.HistoryKeep)
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法恢复该版本")
			return
		}
		if err != nil {
			writeError(w, 500, "恢复失败")
			return
		}
		a.audit(r, &u, "", "save_restore", fmt.Sprintf("%s / %s → v%d", game.Name, f.Name, req.Version))
		writeJSON(w, 200, map[string]any{"save": meta})
	case len(parts) == 4 && parts[1] == "revisions" && parts[3] == "download" && r.Method == http.MethodGet:
		ver, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			writeError(w, 400, "无效版本号")
			return
		}
		rev, err := a.store.GetRevision(f.ID, ver)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "历史版本不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取历史版本失败")
			return
		}
		a.sendSaveDownload(w, r, f.Name, rev.Data, rev.SHA256, rev.CreatedAt)
	default:
		writeError(w, 404, "not found")
	}
}

func (a *App) sendSaveDownload(w http.ResponseWriter, r *http.Request, name string, data []byte, sha string, ts int64) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeASCIIFilename(name)))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func safeASCIIFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' && r != ';' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "save.bin"
	}
	return b.String()
}

func (a *App) importSaves(w http.ResponseWriter, r *http.Request, u User, gameID int64) {
	maxTotal := a.cfg.MaxSaveBytes * 20
	// Cap uploads at 128 MiB by default (while always allowing at least one
	// max-size save). Zip uploads are spooled to a temp file and imported one
	// entry at a time so peak memory stays bounded by a single save file.
	const maxImportTotalBytes int64 = 128 << 20
	if maxTotal > maxImportTotalBytes {
		maxTotal = maxImportTotalBytes
	}
	if maxTotal < a.cfg.MaxSaveBytes {
		maxTotal = a.cfg.MaxSaveBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTotal)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, 400, "请使用 multipart/form-data 上传存档")
		return
	}
	type imported struct {
		Name string `json:"name"`
	}
	done := []imported{}
	skipped := []string{}
	writeImportErr := func(name string, err error) bool {
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法导入："+name)
		} else {
			writeError(w, 500, "保存失败："+name)
		}
		return false
	}
	for count := 0; count < 200; count++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeError(w, 413, "上传内容过大或格式错误")
			return
		}
		rawName := part.FileName()
		if rawName == "" {
			part.Close()
			continue
		}
		rawName = strings.ReplaceAll(rawName, "\\", "/")
		base := filepath.Base(rawName)
		isZip := strings.HasSuffix(strings.ToLower(base), ".zip")
		if isZip {
			zipSkipped, status, msg := importZipFromReader(part, a.cfg.MaxSaveBytes, maxTotal, func(name string, data []byte) error {
				if _, err := a.store.ManagerPutSave(u.ID, gameID, name, data, sha256bytes(data), "import", a.cfg.HistoryKeep); err != nil {
					return err
				}
				done = append(done, imported{Name: name})
				return nil
			})
			part.Close()
			if status != 0 {
				writeError(w, status, msg)
				return
			}
			skipped = append(skipped, zipSkipped...)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, a.cfg.MaxSaveBytes+1))
		part.Close()
		if err != nil {
			writeError(w, 400, "读取上传内容失败")
			return
		}
		if int64(len(data)) > a.cfg.MaxSaveBytes {
			writeError(w, 413, "存档文件过大："+base)
			return
		}
		if !validSaveName(base) {
			writeError(w, 400, "非法存档文件名："+base)
			return
		}
		if _, err := a.store.ManagerPutSave(u.ID, gameID, base, data, sha256bytes(data), "import", a.cfg.HistoryKeep); err != nil {
			writeImportErr(base, err)
			return
		}
		done = append(done, imported{Name: base})
	}
	if len(done) == 0 {
		writeError(w, 400, "没有收到存档文件")
		return
	}
	a.audit(r, &u, "", "save_import", fmt.Sprintf("游戏 #%d：导入 %d 个文件", gameID, len(done)))
	writeJSON(w, 200, map[string]any{"imported": done, "skipped": skipped})
}

type zipSaveEntry struct {
	Name string
	Data []byte
}

// importZipFromReader spools a zip upload to a temporary file, validates its
// entry list, then decompresses and imports one entry at a time.
func importZipFromReader(reader io.Reader, maxFile, maxTotal int64, put func(name string, data []byte) error) (skipped []string, status int, msg string) {
	tmp, err := os.CreateTemp("", "rmo-import-*.zip")
	if err != nil {
		return nil, 500, "创建临时文件失败"
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	written, copyErr := io.Copy(tmp, io.LimitReader(reader, maxTotal+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		return nil, 400, "读取上传内容失败"
	}
	if written > maxTotal {
		return nil, 413, "上传内容超过大小限制"
	}
	if closeErr != nil {
		return nil, 500, "写入临时文件失败"
	}
	zf, err := os.Open(tmpPath)
	if err != nil {
		return nil, 500, "读取上传内容失败"
	}
	defer zf.Close()
	st, err := zf.Stat()
	if err != nil {
		return nil, 500, "读取上传内容失败"
	}
	var putErr error
	var putErrName string
	skipped, err = walkSaveZip(zf, st.Size(), maxFile, maxTotal, func(e zipSaveEntry) error {
		if err := put(e.Name, e.Data); err != nil {
			putErr = err
			putErrName = e.Name
			return err
		}
		return nil
	})
	if putErr != nil {
		if errors.Is(putErr, errQuotaExceeded) {
			return nil, 413, "超出账号存储配额，无法导入：" + putErrName
		}
		return nil, 500, "保存失败：" + putErrName
	}
	if err != nil {
		return nil, 400, err.Error()
	}
	return skipped, 0, ""
}

// walkSaveZip validates every entry before importing the accepted files one at
// a time via fn. It enforces per-file/total uncompressed limits to guard
// against zip bombs while keeping only one decompressed file in memory.
func walkSaveZip(r io.ReaderAt, size, maxFile, maxTotal int64, fn func(zipSaveEntry) error) ([]string, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, errors.New("无法读取 zip 压缩包")
	}
	type pendingEntry struct {
		file *zip.File
		base string
	}
	accepted := []pendingEntry{}
	skipped := []string{}
	seen := map[string]bool{}
	var declaredTotal int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		raw := strings.ReplaceAll(f.Name, "\\", "/")
		clean := path.Clean(strings.TrimPrefix(raw, "./"))
		valid := clean != "" && clean != "." && clean != ".." && !strings.HasPrefix(clean, "/") && !strings.HasPrefix(clean, "../")
		if valid {
			for _, seg := range strings.Split(clean, "/") {
				if seg == "" || strings.HasPrefix(seg, ".") {
					valid = false
					break
				}
			}
		}
		if strings.Contains(raw, "__MACOSX/") || !valid || !validSaveName(clean) {
			skipped = append(skipped, raw)
			continue
		}
		name := clean
		base := name
		if f.UncompressedSize64 > uint64(maxFile) {
			return nil, errors.New("压缩包中的文件过大：" + base)
		}
		if int64(f.UncompressedSize64) > maxTotal-declaredTotal {
			return nil, errors.New("压缩包解压后超过大小限制")
		}
		declaredTotal += int64(f.UncompressedSize64)
		if seen[name] {
			skipped = append(skipped, raw)
			continue
		}
		if len(accepted) >= 200 {
			return nil, errors.New("压缩包中的存档文件过多（最多 200 个）")
		}
		seen[name] = true
		accepted = append(accepted, pendingEntry{file: f, base: name})
	}
	var total int64
	for _, p := range accepted {
		rc, err := p.file.Open()
		if err != nil {
			return nil, errors.New("解压失败：" + p.base)
		}
		b, err := io.ReadAll(io.LimitReader(rc, maxFile+1))
		rc.Close()
		if err != nil {
			return nil, errors.New("解压失败：" + p.base)
		}
		if int64(len(b)) > maxFile {
			return nil, errors.New("压缩包中的文件过大：" + p.base)
		}
		total += int64(len(b))
		if total > maxTotal {
			return nil, errors.New("压缩包解压后超过大小限制")
		}
		if err := fn(zipSaveEntry{Name: p.base, Data: b}); err != nil {
			return nil, err
		}
	}
	return skipped, nil
}

// readSaveZip extracts engine save files from a zip archive. It is kept as a
// small helper around walkSaveZip for callers/tests that want all entries.
func readSaveZip(data []byte, maxFile, maxTotal int64) ([]zipSaveEntry, []string, error) {
	out := []zipSaveEntry{}
	skipped, err := walkSaveZip(bytes.NewReader(data), int64(len(data)), maxFile, maxTotal, func(e zipSaveEntry) error {
		out = append(out, e)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return out, skipped, nil
}

func (a *App) exportSaves(w http.ResponseWriter, r *http.Request, u User, gameID int64) {
	ids, ok := parseIDList(r.URL.Query().Get("ids"))
	if !ok {
		writeError(w, 400, "无效的存档 ID 列表")
		return
	}
	n, err := a.writeSelectedSavesZip(w, r, u.ID, gameID, ids)
	if err != nil {
		writeError(w, 500, "读取存档失败")
		return
	}
	a.audit(r, &u, "", "save_export", fmt.Sprintf("游戏 #%d：导出 %d 个存档文件", gameID, n))
}

// ---------- admin: games & scan ----------

func (a *App) apiAdmin(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/"), "/")
	switch {
	case rest == "info" && r.Method == http.MethodGet:
		roots := a.cfg.LibraryRoots
		if roots == nil {
			roots = []string{}
		}
		writeJSON(w, 200, map[string]any{
			"library_roots": roots, "max_save_mb": a.cfg.MaxSaveBytes >> 20,
			"history_keep": a.cfg.HistoryKeep, "game_domain": a.cfg.GameBaseDomain,
			"game_routing": a.cfg.gameRoutingMode(), "game_path_prefix": a.cfg.gamePathPrefix(),
			"allow_registration": a.cfg.AllowOpenRegistr, "snapshot_limit": a.cfg.SnapshotLimit,
			"password_min_length": a.cfg.PasswordMinLength,
		})
	case rest == "audit" && r.Method == http.MethodGet:
		a.handleAdminAudit(w, r)
	case rest == "overview":
		a.handleAdminOverview(w, r)
	case rest == "announcements" || strings.HasPrefix(rest, "announcements/"):
		a.handleAdminAnnouncements(w, r, u, strings.Trim(strings.TrimPrefix(rest, "announcements"), "/"))
	case rest == "stats/playtime" && r.Method == http.MethodGet:
		a.handleAdminPlaytimeStats(w, r)
	case rest == "backup" && r.Method == http.MethodGet:
		a.handleAdminBackup(w, r)
	case rest == "restore" && r.Method == http.MethodPost:
		a.handleAdminRestore(w, r, u)
	case rest == "scan" && r.Method == http.MethodPost:
		var req struct {
			Path string `json:"path"`
		}
		if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.Path) == "" {
			writeError(w, 400, "请输入服务器上的目录路径")
			return
		}
		cands, err := a.ScanGames(strings.TrimSpace(req.Path))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"candidates": cands})
	case rest == "games" && r.Method == http.MethodPost:
		var req struct {
			Paths []string `json:"paths"`
			Path  string   `json:"path"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		if req.Path != "" {
			req.Paths = append(req.Paths, req.Path)
		}
		if len(req.Paths) == 0 || len(req.Paths) > 500 {
			writeError(w, 400, "请选择 1-500 个游戏")
			return
		}
		added := []Game{}
		skipped := []string{}
		failed := []map[string]string{}
		names := []string{}
		for _, p := range req.Paths {
			g, cand, err := a.RegisterGame(p)
			if err != nil {
				failed = append(failed, map[string]string{"path": p, "error": err.Error()})
				continue
			}
			if cand.Already {
				skipped = append(skipped, g.Name)
				continue
			}
			added = append(added, g)
			names = append(names, g.Name)
		}
		if len(names) > 0 {
			a.audit(r, &u, "", "game_register", "登记游戏："+strings.Join(names, "、"))
		}
		writeJSON(w, 200, map[string]any{"added": added, "skipped": skipped, "failed": failed})
	case rest == "games/batch" && r.Method == http.MethodPost:
		a.handleAdminBatchGames(w, r, u)
	case rest == "users" || strings.HasPrefix(rest, "users/"):
		a.apiAdminUsers(w, r)
	case strings.HasPrefix(rest, "games/"):
		a.apiAdminGame(w, r, u, strings.TrimPrefix(rest, "games/"))
	default:
		writeError(w, 404, "not found")
	}
}

// handleAdminBackup streams a consistent online backup of the SQLite database
// (accounts, games, saves, revisions, snapshots). The backup is generated into
// an isolated temp directory and removed after the response completes.
func (a *App) handleAdminBackup(w http.ResponseWriter, r *http.Request) {
	dir, err := os.MkdirTemp("", "rmo-backup-*")
	if err != nil {
		writeError(w, 500, "创建备份临时目录失败")
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "rmo.db")
	if err := a.store.BackupTo(path); err != nil {
		writeError(w, 500, "生成数据库备份失败")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeError(w, 500, "读取数据库备份失败")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeError(w, 500, "读取数据库备份失败")
		return
	}
	name := "rmo-backup-" + time.Now().Format("20060102-150405") + ".db"
	if me, ok := a.currentManagerUser(r); ok {
		a.audit(r, &me, "", "backup_download", "下载数据库在线备份")
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, f)
	}
}

func (a *App) apiAdminUsers(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users"), "/")
	if rest == "" {
		a.handleAdminUsers(w, r)
		return
	}
	if rest == "batch" && r.Method == http.MethodPost {
		a.handleAdminBatchUsers(w, r)
		return
	}
	if rest == "import" && r.Method == http.MethodPost {
		a.handleAdminImportUsers(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) >= 2 && parts[1] == "games" {
		uid, ok := parseID(parts[0])
		if !ok {
			writeError(w, 400, "无效的用户 ID")
			return
		}
		if len(parts) == 2 {
			a.handleAdminUserGames(w, r, uid)
			return
		}
		if len(parts) >= 4 {
			gid, ok := parseID(parts[2])
			if !ok {
				writeError(w, 400, "无效的游戏 ID")
				return
			}
			switch parts[3] {
			case "saves":
				a.handleAdminUserSaves(w, r, uid, gid, parts[4:])
				return
			case "snapshots":
				a.handleAdminUserSnapshots(w, r, uid, gid, parts[4:])
				return
			}
		}
		writeError(w, 404, "not found")
		return
	}
	a.handleAdminUserByID(w, r)
}

func (a *App) apiAdminGame(w http.ResponseWriter, r *http.Request, admin User, rest string) {
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的游戏 ID")
		return
	}
	if len(parts) == 2 && parts[1] == "cover" {
		a.handleAdminGameCover(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "access" {
		a.handleAdminGameAccess(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "compat" {
		a.handleAdminGameCompat(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "import-local-saves" && r.Method == http.MethodPost {
		g, err := a.store.GetGame(id)
		if err != nil {
			writeError(w, 404, "游戏不存在")
			return
		}
		res, err := a.ImportLocalSaves(admin, g)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		a.audit(r, &admin, "", "import_local_saves", fmt.Sprintf("%s：导入 %d 个（未变化 %d，跳过 %d）", g.Name, len(res.Imported), len(res.Unchanged), len(res.Skipped)))
		writeJSON(w, 200, res)
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		g, err := a.store.GetGame(id)
		if err != nil {
			writeError(w, 404, "游戏不存在")
			return
		}
		if err := a.store.DeleteGame(id); err != nil {
			writeError(w, 500, "删除失败")
			return
		}
		a.audit(r, &admin, "", "game_delete", "移除游戏登记："+g.Name)
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "refresh" && r.Method == http.MethodPost {
		g, err := a.RefreshGame(id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		a.audit(r, &admin, "", "game_refresh", "刷新游戏信息："+g.Name)
		writeJSON(w, 200, map[string]any{"game": g})
		return
	}
	if len(parts) == 2 && parts[1] == "events" {
		switch r.Method {
		case http.MethodGet:
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			before, _ := strconv.ParseInt(r.URL.Query().Get("before_id"), 10, 64)
			level := r.URL.Query().Get("level")
			if level != "error" && level != "warn" && level != "info" {
				level = ""
			}
			events, err := a.store.ListEventsFiltered(id, before, level, limit)
			if err != nil {
				writeError(w, 500, "读取日志失败")
				return
			}
			writeJSON(w, 200, map[string]any{"events": events})
		case http.MethodDelete:
			if err := a.store.ClearEvents(id); err != nil {
				writeError(w, 500, "清空日志失败")
				return
			}
			a.audit(r, &admin, "", "events_clear", fmt.Sprintf("游戏 #%d：清空运行诊断日志", id))
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	writeError(w, 404, "not found")
}

// ---------- launch (manager origin, top-level POST) ----------

func (a *App) handleLaunch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "请从管理器点击开始游戏")
		return
	}
	if !sameOrigin(r) {
		writeError(w, 403, "跨站请求被拒绝")
		return
	}
	u, ok := a.currentManagerUser(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/launch/"), "/")
	id, ok := parseID(idStr)
	if !ok {
		writeError(w, 400, "无效的游戏 ID")
		return
	}
	g, ok := a.gameAccess(w, r, u, id)
	if !ok {
		return
	}
	if !g.Enabled {
		writeError(w, 404, "游戏不存在或已停用")
		return
	}
	if !dirExists(g.RootPath) {
		writeError(w, 409, "游戏原目录不存在："+g.RootPath)
		return
	}
	ticket := randomToken(32)
	if err := a.store.CreateLaunchTicket(sha256hex(ticket), u.ID, g.ID, 2*time.Minute); err != nil {
		writeError(w, 500, "创建启动票据失败")
		return
	}
	target := a.gameOrigin(r, g.Key) + "/_rmo/enter?ticket=" + ticket
	if a.cfg.pathRoutingEnabled() {
		target = a.gamePathBase(g.Key) + "/_rmo/enter?ticket=" + ticket
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func splitGameTags(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func mergeGameTags(existing string, add, remove string) string {
	removeSet := map[string]bool{}
	for _, t := range splitGameTags(remove) {
		removeSet[t] = true
	}
	out := []string{}
	seen := map[string]bool{}
	for _, t := range append(splitGameTags(existing), splitGameTags(add)...) {
		if removeSet[t] || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return strings.Join(out, ", ")
}

func (a *App) handleAdminBatchGames(w http.ResponseWriter, r *http.Request, admin User) {
	var req struct {
		IDs       []int64 `json:"ids"`
		Enabled   *bool   `json:"enabled"`
		TagsAdd   string  `json:"tags_add"`
		TagsRem   string  `json:"tags_remove"`
		ClearTags bool    `json:"clear_tags"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 500 {
		writeError(w, 400, "请选择 1-500 个游戏")
		return
	}
	if req.Enabled == nil && strings.TrimSpace(req.TagsAdd) == "" && strings.TrimSpace(req.TagsRem) == "" && !req.ClearTags {
		writeError(w, 400, "没有需要修改的内容")
		return
	}
	if len(splitGameTags(req.TagsAdd)) > 20 || len(splitGameTags(req.TagsRem)) > 20 {
		writeError(w, 400, "一次最多添加或移除 20 个标签")
		return
	}
	updated := 0
	names := []string{}
	seen := map[int64]bool{}
	for _, id := range req.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		g, err := a.store.GetGame(id)
		if err != nil {
			continue
		}
		enabled := g.Enabled
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		tags := g.Tags
		if req.ClearTags {
			tags = ""
		}
		tags = mergeGameTags(tags, req.TagsAdd, req.TagsRem)
		if len(tags) > 200 {
			writeError(w, 400, "标签太长："+g.Name)
			return
		}
		if err := a.store.UpdateGameFields(g.ID, g.Name, g.Description, tags, enabled); err != nil {
			writeError(w, 500, "保存失败："+g.Name)
			return
		}
		updated++
		names = append(names, g.Name)
	}
	if updated == 0 {
		writeError(w, 404, "没有找到要修改的游戏")
		return
	}
	a.audit(r, &admin, "", "game_batch_update", fmt.Sprintf("批量更新 %d 个游戏：%s", updated, strings.Join(names, "、")))
	writeJSON(w, 200, map[string]any{"updated": updated})
}
