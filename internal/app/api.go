package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"rpgmaker-online/internal/gamemeta"
	"rpgmaker-online/internal/httpcache"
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
	if user.Role != "admin" && !gameAvailableNow(g, now()) {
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
	games, err := a.store.ListGameCards(u.ID, u.Role == "admin")
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	tagsByGame, _ := a.store.ListAllGameTags()
	out := make([]map[string]any, 0, len(games))
	for _, card := range games {
		if u.Role != "admin" && !gameAvailableNow(card.Game, now()) {
			continue
		}
		out = append(out, gameCardItem(card, tagsByGame[card.ID]))
	}
	writeJSON(w, 200, map[string]any{"games": out})
}

// gameCardItem builds the manager-facing JSON row for one aggregated game
// card. Shared by the library list and the admin game query endpoint.
func gameCardItem(card GameListEntry, locTags []LocalizedTag) map[string]any {
	g := card.Game
	if len(locTags) == 0 {
		locTags = legacyLocalizedTags(g.Tags)
	}
	return map[string]any{
		"id": g.ID, "key": g.Key, "name": g.Name, "engine": g.Engine,
		"title": g.Title, "version": g.Version, "description": g.Description,
		"tags": g.Tags, "localized_tags": locTags,
		"developer": g.Developer, "publisher": g.Publisher,
		"release_date": g.ReleaseDate, "source_url": g.SourceURL,
		"enabled": g.Enabled, "access_mode": g.AccessMode,
		"storage_kind":       normalizeStorageKind(g.StorageKind),
		"has_icon":           g.IconPath != "" || card.HasCover,
		"storage_backend_id": g.BackendID,
		"smb": (normalizeStorageKind(g.StorageKind) == storageKindSMB() ||
			(normalizeStorageKind(g.StorageKind) == storageKindLocal() && isSMBLocalPath(g.RootPath))),
		"favorite": card.Favorite, "last_played_at": card.LastPlayedAt, "play_count": card.PlayCount,
		"playtime_seconds": card.PlaytimeSeconds,
		"status":           card.Status, "status_updated_at": card.StatusUpdatedAt,
		"save_count": card.SaveCount, "save_bytes": card.SaveBytes,
		"rating_avg": card.RatingAvg, "rating_count": card.RatingCount,
		"created_at": g.CreatedAt, "updated_at": g.UpdatedAt,
	}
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
	case "progress":
		a.handleGameProgress(w, r, id)
	case "gallery":
		if len(parts) == 3 {
			if imageID, ok := parseID(parts[2]); ok {
				if u, ok := a.requireUser(w, r); ok {
					a.handleGameGalleryImage(w, r, id, imageID, u)
					return
				}
				return
			}
			writeError(w, 400, "无效的截图 ID")
			return
		}
		writeError(w, 404, "not found")
	case "icon":
		a.handleGameIcon(w, r, id)
	case "review":
		a.handleGameReview(w, r, id)
	case "reviews":
		a.handleGameReviews(w, r, id, parts[2:])
	case "storage":
		a.handleGameStorage(w, r, id, parts[2:])
	case "saves":
		a.handleSaves(w, r, id, parts[2:])
	case "snapshots":
		a.handleSnapshots(w, r, id, parts[2:])
	case "dlsite":
		a.handleGameDlsite(w, r, id, parts[2:])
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
		before := g
		existingTags, _ := a.store.GameTagsFor(g)
		var req struct {
			Name          *string         `json:"name"`
			Description   *string         `json:"description"`
			Tags          *string         `json:"tags"`
			Developer     *string         `json:"developer"`
			Publisher     *string         `json:"publisher"`
			ReleaseDate   *string         `json:"release_date"`
			SourceURL     *string         `json:"source_url"`
			Enabled       *bool           `json:"enabled"`
			LocalizedTags *[]LocalizedTag `json:"localized_tags"`
			SourcePage    json.RawMessage `json:"source_page"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		var newLocalizedTags []LocalizedTag
		if req.LocalizedTags != nil {
			newLocalizedTags = sanitizeGameLocalizedTags(*req.LocalizedTags)
			if req.Tags == nil {
				names := make([]string, 0, len(newLocalizedTags))
				for _, tag := range newLocalizedTags {
					if name := firstGameTagName(tag); name != "" {
						names = append(names, name)
					}
				}
				g.Tags = truncateGameBytes(strings.Join(names, " "), 200)
			}
		}
		var sourcePage *gamemeta.Page
		clearSourcePage := false
		if len(req.SourcePage) > 0 {
			rawPage := strings.TrimSpace(string(req.SourcePage))
			if rawPage == "null" {
				clearSourcePage = true
			} else {
				if len(req.SourcePage) > 512*1024 {
					writeError(w, 400, "页面内容太大")
					return
				}
				var page gamemeta.Page
				if err := json.Unmarshal(req.SourcePage, &page); err != nil {
					writeError(w, 400, "页面内容格式错误")
					return
				}
				page = gamemeta.SanitizePage(page)
				if page.Source != "dlsite" || (page.SourceKey == "" && page.SourceURL == "") || len(page.Languages) == 0 {
					writeError(w, 400, "页面内容格式错误")
					return
				}
				sourcePage = &page
			}
		}
		if req.Name != nil {
			g.Name = strings.TrimSpace(*req.Name)
			if g.Name == "" || utf8.RuneCountInString(g.Name) > 120 {
				writeError(w, 400, "游戏名称需为 1-120 个字符")
				return
			}
		}
		if req.Description != nil {
			g.Description = strings.TrimSpace(*req.Description)
			if utf8.RuneCountInString(g.Description) > 2000 {
				writeError(w, 400, "简介太长")
				return
			}
		}
		if req.Tags != nil {
			g.Tags = strings.TrimSpace(*req.Tags)
			if utf8.RuneCountInString(g.Tags) > 200 {
				writeError(w, 400, "标签太长")
				return
			}
		}
		if req.Developer != nil {
			g.Developer = strings.TrimSpace(*req.Developer)
			if utf8.RuneCountInString(g.Developer) > 200 {
				writeError(w, 400, "制作厂商信息太长")
				return
			}
		}
		if req.Publisher != nil {
			g.Publisher = strings.TrimSpace(*req.Publisher)
			if utf8.RuneCountInString(g.Publisher) > 200 {
				writeError(w, 400, "发行商信息太长")
				return
			}
		}
		if req.ReleaseDate != nil {
			g.ReleaseDate = strings.TrimSpace(*req.ReleaseDate)
			if utf8.RuneCountInString(g.ReleaseDate) > 40 {
				writeError(w, 400, "发行日期太长")
				return
			}
		}
		if req.SourceURL != nil {
			g.SourceURL = strings.TrimSpace(*req.SourceURL)
			if utf8.RuneCountInString(g.SourceURL) > 500 {
				writeError(w, 400, "来源链接太长")
				return
			}
			if g.SourceURL != "" && !validHTTPURL(g.SourceURL) {
				writeError(w, 400, "来源链接需为 http/https 链接")
				return
			}
		}
		if req.Enabled != nil {
			g.Enabled = *req.Enabled
		}
		replaceTags := false
		var tagsToReplace []LocalizedTag
		if req.LocalizedTags != nil {
			replaceTags = true
			tagsToReplace = newLocalizedTags
		} else if req.Tags != nil {
			replaceTags = true
			tagsToReplace = mergeLocalizedTagsWithLegacy(existingTags, g.Tags)
		}
		if err := a.store.UpdateGameAdminMetadata(id, GameAdminMetadataUpdate{
			Metadata: GameMetadataUpdate{
				Name: g.Name, Description: g.Description, Tags: g.Tags,
				Developer: g.Developer, Publisher: g.Publisher,
				ReleaseDate: g.ReleaseDate, SourceURL: g.SourceURL,
				Enabled: g.Enabled,
			},
			ReplaceTags:     replaceTags,
			Tags:            tagsToReplace,
			ClearSourcePage: clearSourcePage,
			SourcePage:      sourcePage,
		}); err != nil {
			writeError(w, 500, "保存失败")
			return
		}
		if sourcePage != nil && a.dlsiteImageMode() == dlsiteImageModePrimary {
			pageCopy := *sourcePage
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				defer cancel()
				a.cacheDlsiteImagesToPrimary(ctx, id, pageCopy)
			}()
		}
		g, _ = a.store.GetGame(id)
		if detail := gameMetadataAuditDetail(before, g, req.LocalizedTags != nil, clearSourcePage || sourcePage != nil); detail != "" {
			a.audit(r, &u, "", "game_update", g.Name+"："+detail)
		}
		tagsOut, _ := a.store.GameTagsFor(g)
		pageOut, _, _ := a.store.GetGameSourcePage(id)
		writeJSON(w, 200, map[string]any{"game": g, "localized_tags": tagsOut, "source_page": pageOut})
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
	savesPage, savesSize, savesPaged := parsePagedQuery(r, "saves_page", "saves_page_size", 50, 200)
	snapPage, snapSize, snapPaged := parsePagedQuery(r, "snapshots_page", "snapshots_page_size", 50, 200)
	var saves []SaveMeta
	var savesTotal int
	var err error
	if savesPaged {
		saves, savesTotal, err = a.store.ListSaveMetasPage(u.ID, id, savesSize, pagedOffset(savesPage, savesSize))
	} else {
		saves, err = a.store.ListSaveMetas(u.ID, id)
		savesTotal = len(saves)
	}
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
		gameOut.S3Bucket = ""
		gameOut.S3Prefix = ""
		gameOut.WebPrefix = ""
		gameOut.BackendID = 0
	}
	saveViews := a.enrichSaveMetas(u.ID, g, saves)
	var snapshots []Snapshot
	var snapshotsTotal int
	if snapPaged {
		snapshots, snapshotsTotal, err = a.store.ListSnapshotsPage(u.ID, id, snapSize, pagedOffset(snapPage, snapSize))
	} else {
		snapshots, err = a.store.ListSnapshots(u.ID, id)
		snapshotsTotal = len(snapshots)
	}
	if err != nil {
		writeError(w, 500, "读取快照失败")
		return
	}
	staticData := a.gameDetailStaticFor(g)
	var myReview *GameReview
	for i := range staticData.Reviews {
		if staticData.Reviews[i].UserID == u.ID {
			cp := staticData.Reviews[i]
			myReview = &cp
			break
		}
	}
	if myReview == nil {
		myReview, _ = a.store.GetUserReview(u.ID, id)
	}
	collectionBriefs, _ := a.store.UserCollectionBriefs(u.ID, id)
	resp := map[string]any{
		"collections": collectionBriefs,
		"game":        gameOut, "favorite": st.Favorite, "last_played_at": st.LastPlayedAt, "play_count": st.PlayCount,
		"playtime_seconds": st.PlaytimeSeconds,
		"status":           st.Status, "status_updated_at": st.StatusUpdatedAt,
		"saves": saveViews, "max_save_bytes": a.gameMaxSaveBytes(g), "is_admin": isAdmin,
		"has_icon": g.IconPath != "" || staticData.CustomCover, "custom_cover": staticData.CustomCover, "history_keep": a.cfg.HistoryKeep,
		"snapshots": snapshots, "snapshot_limit": a.gameSnapshotLimit(g),
		"auto_snapshot_max_bytes": a.cfg.AutoSnapshotMaxBytes(), "history_file_max_bytes": a.cfg.HistoryFileMaxBytes(),
		"gallery":    staticData.Gallery,
		"rating_avg": staticData.RatingAvg, "rating_count": staticData.RatingCount,
		"my_review": myReview, "reviews": staticData.Reviews,
		"localized_tags": staticData.Tags, "source_page": staticData.SourcePage,
		"dlsite_image_mode": a.dlsiteImageMode(),
	}
	if savesPaged {
		resp["saves_paged"] = true
		resp["saves_total"] = savesTotal
		resp["saves_page"] = savesPage
		resp["saves_page_size"] = savesSize
	}
	if snapPaged {
		resp["snapshots_paged"] = true
		resp["snapshots_total"] = snapshotsTotal
		resp["snapshots_page"] = snapPage
		resp["snapshots_page_size"] = snapSize
	}
	if savesPaged || snapPaged {
		if activeCount, activeBytes, err := a.store.SaveActiveStats(u.ID, id); err == nil {
			resp["saves_active_count"] = activeCount
			resp["saves_active_bytes"] = activeBytes
		}
	}
	if isAdmin {
		exists, statusErr := a.gameStorageStatus(g)
		resp["root_exists"] = exists
		if statusErr != nil {
			resp["storage_error"] = storageStatusMessage(statusErr)
		}
		events, _ := a.store.ListEvents(id, 20)
		resp["events"] = events
		if mode, ids, groupIDs, err := a.store.GetGameAccess(id); err == nil {
			resp["access_mode"] = mode
			resp["access_user_ids"] = ids
			resp["access_group_ids"] = groupIDs
		}
	}
	writeJSON(w, 200, resp)
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func storageStatusMessage(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errObjectStorageNotConfigured):
		return "对象存储未配置"
	case errors.Is(err, errStorageBackendNotFound):
		return "存储后端不存在"
	case errors.Is(err, errStorageBackendDisabled):
		return "存储后端已停用"
	case errors.Is(err, errStorageUnavailable):
		return "无法访问该存储源"
	default:
		return "游戏存储不可用"
	}
}

// gameStorageStatus reports whether the game's entry page is reachable. For
// local games this keeps the historical directory-exists check while exposing
// non-missing filesystem failures (for example an offline SMB share).
func (a *App) gameStorageStatus(g Game) (bool, error) {
	if normalizeStorageKind(g.StorageKind) == storageKindLocal() {
		st, err := os.Stat(normalizeLocalPathInput(g.RootPath))
		if err == nil {
			return st.IsDir(), nil
		}
		if errors.Is(err, os.ErrNotExist) {
			if g.BackendID > 0 || isSMBLocalPath(g.RootPath) {
				return false, fmt.Errorf("%w: %v", errStorageUnavailable, err)
			}
			return false, nil
		}
		return false, fmt.Errorf("%w: 无法访问游戏目录：%v", errStorageUnavailable, err)
	}
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = gfs.Stat(ctx, joinGameRel(gameWebPrefix(g), "index.html"))
	if err == nil {
		return true, nil
	}
	if storageErrorIsNotFound(err) {
		return false, nil
	}
	return false, err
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
		httpcache.ServeBytesCached(w, r, "cover", cover, ct, "private, max-age=300", "")
		return
	}
	if g.IconPath == "" {
		writeError(w, 404, "no icon")
		return
	}
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		if isStorageUnavailable(err) {
			log.Printf("game storage unavailable reading icon for %s: %v", g.Key, err)
			writeError(w, 503, "无法访问该存储源")
			return
		}
		writeError(w, 404, "icon missing")
		return
	}
	ctx := r.Context()
	info, err := gfs.Stat(ctx, g.IconPath)
	if err != nil {
		if isStorageUnavailable(err) {
			log.Printf("game storage error reading icon for %s: %v", g.Key, err)
			writeError(w, 503, "无法访问该存储源")
			return
		}
		writeError(w, 404, "icon missing")
		return
	}
	if info.Size > 8<<20 {
		writeError(w, 404, "icon missing")
		return
	}
	data, err := gfs.ReadFile(ctx, g.IconPath, 8<<20)
	if err != nil {
		if isStorageUnavailable(err) {
			writeError(w, 503, "无法访问该存储源")
			return
		}
		writeError(w, 404, "icon missing")
		return
	}
	ct := mime.TypeByExtension(strings.ToLower(path.Ext(g.IconPath)))
	if ct == "" {
		ct = "image/png"
	}
	httpcache.ServeBytesCached(w, r, path.Base(g.IconPath), data, ct, "private, max-age=300", info.ETag)
}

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
	if normalizeStorageKind(g.StorageKind) != storageKindLocal() {
		isPack := isArchiveStorageKind(g.StorageKind)
		gfs, err := a.gameStorageFor(g)
		if err != nil {
			if isPack {
				if storageErrorIsNotFound(err) {
					writeError(w, 409, "游戏压缩包不存在："+g.RootPath)
				} else {
					writeError(w, 503, "无法访问该存储源")
				}
			} else {
				writeError(w, 503, "无法访问该存储源")
			}
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if _, err := gfs.Stat(ctx, joinGameRel(gameWebPrefix(g), "index.html")); err != nil {
			if storageErrorIsNotFound(err) {
				if isPack {
					writeError(w, 409, "游戏压缩包中找不到游戏首页文件："+g.RootPath)
				} else {
					writeError(w, 409, "存储源中找不到游戏首页文件："+g.RootPath)
				}
				return
			}
			log.Printf("game storage launch check failed for %s: %v", g.Key, err)
			if isPack {
				writeError(w, 503, "无法访问该存储源")
			} else {
				writeError(w, 503, "无法访问该存储源")
			}
			return
		}
	} else if !dirExists(g.RootPath) {
		if g.BackendID > 0 || isSMBLocalPath(g.RootPath) {
			writeError(w, 503, "无法访问该存储源")
		} else {
			writeError(w, 409, "游戏原目录不存在："+g.RootPath)
		}
		return
	}
	ticket := randomToken(32)
	if err := a.store.CreateLaunchTicket(sha256hex(ticket), u.ID, g.ID, 2*time.Minute); err != nil {
		writeError(w, 500, "创建启动票据失败")
		return
	}
	target := a.gameOrigin(r, g.Key) + "/_rmo/enter?ticket=" + ticket
	if a.cfg.PathRoutingEnabled() {
		target = a.gamePathBase(g.Key) + "/_rmo/enter?ticket=" + ticket
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusSeeOther)
}
