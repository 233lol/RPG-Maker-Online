package app

import (
	"archive/zip"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// handleAdminUserGames lists all games with the target user's playtime/save stats.
func (a *App) handleAdminUserGames(w http.ResponseWriter, r *http.Request, uid int64) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	target, err := a.store.GetUser(uid)
	if err != nil {
		writeError(w, 404, "用户不存在")
		return
	}
	games, err := a.store.ListGames(true)
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	states, _ := a.store.MapUserGameStates(uid)
	counts, _ := a.store.SaveCounts(uid)
	covers, _ := a.store.GameCoverIDs()
	out := make([]map[string]any, 0, len(games))
	for _, g := range games {
		st := states[g.ID]
		cnt := counts[g.ID]
		out = append(out, map[string]any{
			"id": g.ID, "name": g.Name, "engine": g.Engine, "enabled": g.Enabled,
			"has_icon":   g.IconPath != "" || covers[g.ID],
			"save_count": cnt[0], "save_bytes": cnt[1],
			"playtime_seconds": st.PlaytimeSeconds, "last_played_at": st.LastPlayedAt,
		})
	}
	writeJSON(w, 200, map[string]any{
		"user": map[string]any{
			"id": target.ID, "username": target.Username, "role": target.Role,
			"disabled": target.Disabled, "quota_bytes": target.QuotaBytes, "created_at": target.CreatedAt,
		},
		"games": out,
	})
}

// handleAdminUserSaves lets an administrator inspect and manage another user's
// cloud saves of a game (list, download, delete, revision history and restore).
func (a *App) handleAdminUserSaves(w http.ResponseWriter, r *http.Request, uid, gid int64, parts []string) {
	admin, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	target, err := a.store.GetUser(uid)
	if err != nil {
		writeError(w, 404, "用户不存在")
		return
	}
	game, err := a.store.GetGame(gid)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	if len(parts) == 0 || parts[0] == "" {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		savesPage, savesSize, savesPaged := parsePagedQuery(r, "saves_page", "saves_page_size", 50, 200)
		snapPage, snapSize, snapPaged := parsePagedQuery(r, "snapshots_page", "snapshots_page_size", 50, 200)
		var saves []SaveMeta
		var savesTotal int
		var err error
		if savesPaged {
			saves, savesTotal, err = a.store.ListSaveMetasPage(uid, gid, savesSize, pagedOffset(savesPage, savesSize))
		} else {
			saves, err = a.store.ListSaveMetas(uid, gid)
			savesTotal = len(saves)
		}
		if err != nil {
			writeError(w, 500, "读取存档失败")
			return
		}
		var snaps []Snapshot
		var snapsTotal int
		if snapPaged {
			snaps, snapsTotal, err = a.store.ListSnapshotsPage(uid, gid, snapSize, pagedOffset(snapPage, snapSize))
		} else {
			snaps, err = a.store.ListSnapshots(uid, gid)
			snapsTotal = len(snaps)
		}
		if err != nil {
			writeError(w, 500, "读取快照失败")
			return
		}
		counts, _ := a.store.SaveCounts(uid)
		states, _ := a.store.MapUserGameStates(uid)
		st := states[gid]
		resp := map[string]any{
			"user": map[string]any{
				"id": target.ID, "username": target.Username, "role": target.Role,
				"disabled": target.Disabled, "quota_bytes": target.QuotaBytes, "created_at": target.CreatedAt,
			},
			"game": map[string]any{
				"id": game.ID, "key": game.Key, "name": game.Name, "engine": game.Engine,
			},
			"saves":                   a.enrichSaveMetas(uid, game, saves),
			"snapshots":               snaps,
			"snapshot_limit":          a.cfg.SnapshotLimit,
			"history_keep":            a.cfg.HistoryKeep,
			"auto_snapshot_max_bytes": a.cfg.autoSnapshotMaxBytes(),
			"history_file_max_bytes":  a.cfg.historyFileMaxBytes(),
			"max_save_bytes":          a.cfg.MaxSaveBytes,
			"save_count":              counts[gid][0],
			"save_bytes":              counts[gid][1],
			"playtime_seconds":        st.PlaytimeSeconds,
			"last_played_at":          st.LastPlayedAt,
		}
		if savesPaged {
			resp["saves_paged"] = true
			resp["saves_total"] = savesTotal
			resp["saves_page"] = savesPage
			resp["saves_page_size"] = savesSize
		}
		if snapPaged {
			resp["snapshots_paged"] = true
			resp["snapshots_total"] = snapsTotal
			resp["snapshots_page"] = snapPage
			resp["snapshots_page_size"] = snapSize
		}
		if savesPaged || snapPaged {
			if activeCount, activeBytes, err := a.store.SaveActiveStats(uid, gid); err == nil {
				resp["saves_active_count"] = activeCount
				resp["saves_active_bytes"] = activeBytes
			}
		}
		writeJSON(w, 200, resp)
		return
	}
	detailPrefix := fmt.Sprintf("用户 %s / 游戏 %s", target.Username, game.Name)
	if parts[0] == "batch-delete" && len(parts) == 1 && r.Method == http.MethodPost {
		if a.rejectDisabledSaves(w, game) {
			return
		}
		var req struct {
			IDs []int64 `json:"ids"`
		}
		if err := readJSON(r, &req); err != nil || len(req.IDs) == 0 || len(req.IDs) > 500 {
			writeError(w, 400, "请选择 1-500 个存档文件")
			return
		}
		deleted, skipped, err := a.deleteSavesBatch(uid, gid, req.IDs)
		if err != nil {
			writeError(w, 500, "批量删除失败")
			return
		}
		if len(deleted) > 0 {
			a.audit(r, &admin, "", "admin_save_batch_delete", fmt.Sprintf("%s：批量删除 %d 个存档（%s）", detailPrefix, len(deleted), strings.Join(deleted, "、")))
		}
		writeJSON(w, 200, map[string]any{"deleted": deleted, "skipped": skipped})
		return
	}
	if parts[0] == "export" && len(parts) == 1 && r.Method == http.MethodGet {
		ids, ok := parseIDList(r.URL.Query().Get("ids"))
		if !ok {
			writeError(w, 400, "无效的存档 ID 列表")
			return
		}
		n, err := a.writeSelectedSavesZip(w, r, uid, gid, ids)
		if err != nil {
			writeError(w, 500, "读取存档失败")
			return
		}
		a.audit(r, &admin, "", "admin_save_export", fmt.Sprintf("%s：导出 %d 个存档文件", detailPrefix, n))
		return
	}
	sid, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的存档 ID")
		return
	}
	f, err := a.store.GetSaveFileByID(sid, uid, gid)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "存档不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取存档失败")
		return
	}
	if len(parts) == 1 {
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if a.rejectDisabledSaves(w, game) {
			return
		}
		meta, err := a.store.DeleteSaveFile(uid, gid, f.Name, f.Version)
		if errors.Is(err, errConflict) {
			writeError(w, 409, "存档版本已变化，请刷新后重试")
			return
		}
		if err != nil {
			writeError(w, 500, "删除失败")
			return
		}
		a.audit(r, &admin, "", "admin_save_delete", detailPrefix+" / "+f.Name)
		writeJSON(w, 200, map[string]any{"save": meta})
		return
	}
	switch {
	case parts[1] == "download" && r.Method == http.MethodGet:
		a.sendSaveDownload(w, r, f.Name, f.Data, f.SHA256, f.UpdatedAt)
	case parts[1] == "revisions" && len(parts) == 2 && r.Method == http.MethodGet:
		revs, err := a.store.ListRevisions(f.ID)
		if err != nil {
			writeError(w, 500, "读取历史版本失败")
			return
		}
		writeJSON(w, 200, map[string]any{
			"revisions": revs,
			"file":      map[string]any{"id": f.ID, "name": f.Name, "version": f.Version, "deleted": f.Deleted},
		})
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
		if !a.checkDiskSpace(w, a.cfg.DataDir, int64(len(rev.Data))) {
			return
		}
		if a.gameSavesDisabled(game) {
			writeError(w, 403, "该游戏已禁用存档")
			return
		}
		meta, err := a.store.ManagerPutSave(uid, gid, f.Name, rev.Data, rev.SHA256, "restore", a.gameHistoryKeep(game))
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "目标用户超出账号存储配额，无法恢复该版本")
			return
		}
		if err != nil {
			writeError(w, 500, "恢复失败")
			return
		}
		a.audit(r, &admin, "", "admin_save_restore", fmt.Sprintf("%s / %s → v%d", detailPrefix, f.Name, req.Version))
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

// handleAdminUserSnapshots lets an administrator list/download/restore/delete
// another user's cloud snapshots for a game.
func (a *App) handleAdminUserSnapshots(w http.ResponseWriter, r *http.Request, uid, gid int64, parts []string) {
	admin, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	target, err := a.store.GetUser(uid)
	if err != nil {
		writeError(w, 404, "用户不存在")
		return
	}
	game, err := a.store.GetGame(gid)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	detailPrefix := fmt.Sprintf("用户 %s / 游戏 %s", target.Username, game.Name)
	if len(parts) == 0 || parts[0] == "" {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snaps, err := a.store.ListSnapshots(uid, gid)
		if err != nil {
			writeError(w, 500, "读取快照失败")
			return
		}
		writeJSON(w, 200, map[string]any{
			"snapshots":               snaps,
			"snapshot_limit":          a.cfg.SnapshotLimit,
			"auto_snapshot_max_bytes": a.cfg.autoSnapshotMaxBytes(),
		})
		return
	}
	if parts[0] == "batch-delete" && len(parts) == 1 && r.Method == http.MethodPost {
		a.handleSnapshotsBatchDelete(w, r, admin, uid, gid, "admin_snapshot_batch_delete", detailPrefix)
		return
	}
	sid, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的快照 ID")
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodDelete:
		force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
		if err := a.store.DeleteSnapshot(uid, gid, sid, force); errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		} else if errors.Is(err, errSnapshotLocked) {
			writeError(w, 409, "快照已锁定，请先解锁或确认强制删除")
			return
		} else if err != nil {
			writeError(w, 500, "删除快照失败")
			return
		}
		a.audit(r, &admin, "", "admin_snapshot_delete", fmt.Sprintf("%s / 快照 #%d", detailPrefix, sid))
		writeJSON(w, 200, map[string]any{"ok": true})
	case len(parts) == 2 && parts[1] == "restore" && r.Method == http.MethodPost:
		if !a.checkDiskSpace(w, a.cfg.DataDir, 0) {
			return
		}
		if a.gameSavesDisabled(game) {
			writeError(w, 403, "该游戏已禁用存档")
			return
		}
		restored, removed, err := a.store.RestoreSnapshot(uid, gid, sid, a.gameHistoryKeep(game))
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		}
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "目标用户超出账号存储配额，无法回滚该快照")
			return
		}
		if err != nil {
			writeError(w, 500, "回滚快照失败")
			return
		}
		a.audit(r, &admin, "", "admin_snapshot_restore", fmt.Sprintf("%s / 快照 #%d（恢复 %d，移除 %d）", detailPrefix, sid, len(restored), len(removed)))
		writeJSON(w, 200, map[string]any{"restored": restored, "removed": removed})
	case len(parts) == 2 && parts[1] == "download" && r.Method == http.MethodGet:
		snap, err := a.store.GetSnapshotMeta(uid, gid, sid)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取快照失败")
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="user-%d-game-%d-snapshot-%d.zip"`, uid, gid, snap.ID))
		w.Header().Set("Cache-Control", "no-store")
		zw := zip.NewWriter(w)
		if _, err := a.store.WriteSnapshotZip(zw, snap.ID); err != nil {
			_ = zw.Close()
			return
		}
		_ = zw.Close()
	default:
		writeError(w, 404, "not found")
	}
}
