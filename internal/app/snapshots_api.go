package app

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ---------- API handlers ----------

func (a *App) handleSnapshots(w http.ResponseWriter, r *http.Request, gameID int64, parts []string) {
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
	if len(parts) == 0 || parts[0] == "" {
		switch r.Method {
		case http.MethodGet:
			snaps, err := a.store.ListSnapshots(u.ID, gameID)
			if err != nil {
				writeError(w, 500, "读取快照失败")
				return
			}
			writeJSON(w, 200, map[string]any{
				"snapshots":               snaps,
				"limit":                   a.gameSnapshotLimit(game),
				"auto_snapshot_max_bytes": a.cfg.autoSnapshotMaxBytes(),
			})
		case http.MethodPost:
			a.createSnapshot(w, r, u, game, gameID)
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if parts[0] == "import" && len(parts) == 1 {
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		a.importSnapshot(w, r, u, game, gameID)
		return
	}
	if parts[0] == "batch-delete" && len(parts) == 1 {
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		a.handleSnapshotsBatchDelete(w, r, u, u.ID, gameID, "snapshot_batch_delete", fmt.Sprintf("游戏 #%d", gameID))
		return
	}
	if parts[0] == "diff" && len(parts) == 1 {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		a.snapshotDiff(w, r, u, game, gameID)
		return
	}
	sid, ok := parseID(parts[0])
	if !ok {
		writeError(w, 400, "无效的快照 ID")
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodPatch:
		a.updateSnapshot(w, r, u, gameID, sid)
	case len(parts) == 1 && r.Method == http.MethodDelete:
		force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
		if err := a.store.DeleteSnapshot(u.ID, gameID, sid, force); errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		} else if errors.Is(err, errSnapshotLocked) {
			writeError(w, 409, "快照已锁定，请先解锁或确认强制删除")
			return
		} else if err != nil {
			writeError(w, 500, "删除快照失败")
			return
		}
		a.audit(r, &u, "", "snapshot_delete", fmt.Sprintf("游戏 #%d：删除快照 #%d", gameID, sid))
		writeJSON(w, 200, map[string]any{"ok": true})
	case len(parts) == 2 && parts[1] == "restore" && r.Method == http.MethodPost:
		if !a.checkDiskSpace(w, a.cfg.DataDir, 0) {
			return
		}
		if a.gameSavesDisabled(game) {
			writeError(w, 403, "该游戏已禁用存档")
			return
		}
		restored, removed, err := a.store.RestoreSnapshot(u.ID, gameID, sid, a.gameHistoryKeep(game))
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		}
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法回滚该快照")
			return
		}
		if err != nil {
			writeError(w, 500, "回滚快照失败")
			return
		}
		a.audit(r, &u, "", "snapshot_restore", fmt.Sprintf("游戏 #%d：回滚快照 #%d（恢复 %d，移除 %d）", gameID, sid, len(restored), len(removed)))
		writeJSON(w, 200, map[string]any{"restored": restored, "removed": removed})
	case len(parts) == 2 && parts[1] == "files" && r.Method == http.MethodGet:
		snap, err := a.store.GetSnapshotMeta(u.ID, gameID, sid)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取快照失败")
			return
		}
		entries, err := a.store.GetSnapshotEntriesMeta(snap.ID)
		if err != nil {
			writeError(w, 500, "读取快照文件失败")
			return
		}
		type snapshotFileView struct {
			Name    string `json:"name"`
			Size    int64  `json:"size"`
			Version int64  `json:"version"`
		}
		files := make([]snapshotFileView, 0, len(entries))
		for _, f := range entries {
			files = append(files, snapshotFileView{Name: f.Name, Size: f.Size, Version: f.Version})
		}
		writeJSON(w, 200, map[string]any{"files": files})
	case len(parts) == 2 && parts[1] == "file" && r.Method == http.MethodGet:
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			writeError(w, 400, "无效的存档文件名")
			return
		}
		snap, err := a.store.GetSnapshotMeta(u.ID, gameID, sid)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取快照失败")
			return
		}
		entries, err := a.store.GetSnapshotEntriesMeta(snap.ID)
		if err != nil {
			writeError(w, 500, "读取快照文件失败")
			return
		}
		var target *SnapshotEntry
		for i := range entries {
			if entries[i].Name == name {
				target = &entries[i]
				break
			}
		}
		if target == nil {
			writeError(w, 404, "快照中不存在该存档文件")
			return
		}
		data, err := a.store.GetSnapshotFileData(snap.ID, target.Name, target.SHA256)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照文件内容不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取快照文件失败")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(int64(len(data)), 10))
		filename := path.Base(target.Name)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(filename, `"`, "")))
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	case len(parts) == 2 && parts[1] == "restore-file" && r.Method == http.MethodPost:
		if a.gameSavesDisabled(game) {
			writeError(w, 403, "该游戏已禁用存档")
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			writeError(w, 400, "无效的存档文件名")
			return
		}
		meta, restored, err := a.store.RestoreSnapshotFile(u.ID, gameID, sid, name, a.gameHistoryKeep(game))
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照或存档文件不存在")
			return
		}
		if errors.Is(err, errQuotaExceeded) {
			writeError(w, 413, "超出账号存储配额，无法恢复该存档文件")
			return
		}
		if err != nil {
			writeError(w, 500, "恢复快照文件失败")
			return
		}
		a.audit(r, &u, "", "snapshot_restore_file", fmt.Sprintf("游戏 #%d：从快照 #%d 恢复存档 %s", gameID, sid, name))
		writeJSON(w, 200, map[string]any{"ok": true, "restored": restored, "name": meta.Name, "version": meta.Version})
	case len(parts) == 2 && parts[1] == "download" && r.Method == http.MethodGet:
		snap, err := a.store.GetSnapshotMeta(u.ID, gameID, sid)
		if errors.Is(err, errNotFound) {
			writeError(w, 404, "快照不存在")
			return
		}
		if err != nil {
			writeError(w, 500, "读取快照失败")
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="game-%d-snapshot-%d.zip"`, gameID, snap.ID))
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

func (a *App) createSnapshot(w http.ResponseWriter, r *http.Request, u User, game Game, gameID int64) {
	if !a.checkDiskSpace(w, a.cfg.DataDir, 0) {
		return
	}
	var req struct {
		Name string `json:"name"`
		Note string `json:"note"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "快照 " + time.Now().Format("2006-01-02 15:04:05")
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(name) > 120 {
		writeError(w, 400, "快照名称不能超过 120 个字符")
		return
	}
	if utf8.RuneCountInString(note) > 500 {
		writeError(w, 400, "快照备注不能超过 500 个字符")
		return
	}
	snap, err := a.store.CreateSnapshot(u.ID, gameID, name, note, a.gameSnapshotLimit(game))
	if errors.Is(err, errNoSaves) {
		writeError(w, 400, "当前没有可快照的云端存档")
		return
	}
	if errors.Is(err, errSnapshotLimit) {
		writeError(w, 409, "快照数量已达上限（"+strconv.Itoa(a.gameSnapshotLimit(game))+" 个），请先删除旧快照")
		return
	}
	if err != nil {
		writeError(w, 500, "创建快照失败")
		return
	}
	a.audit(r, &u, "", "snapshot_create", fmt.Sprintf("游戏 #%d：创建快照 #%d（%s，%d 个文件）", gameID, snap.ID, snap.Name, snap.FileCount))
	writeJSON(w, 201, map[string]any{"snapshot": snap})
}

// importSnapshot accepts a multipart upload containing a snapshot zip (the
// same format as the snapshot download endpoint) and creates a new manual
// snapshot from its save files.
func (a *App) importSnapshot(w http.ResponseWriter, r *http.Request, u User, game Game, gameID int64) {
	if !a.checkDiskSpace(w, a.cfg.DataDir, requestContentLengthNeed(r)) {
		return
	}
	maxTotal := a.cfg.MaxSaveBytes * 20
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
		writeError(w, 400, "请使用 multipart/form-data 上传快照 zip")
		return
	}
	var name, note string
	var files []zipSaveEntry
	gotArchive := false
	for count := 0; count < 20; count++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeError(w, 413, "上传内容过大或格式错误")
			return
		}
		field := part.FormName()
		switch field {
		case "name":
			b, readErr := io.ReadAll(io.LimitReader(part, 1025))
			part.Close()
			if readErr != nil {
				writeError(w, 400, "读取上传内容失败")
				return
			}
			name = strings.TrimSpace(string(b))
		case "note":
			b, readErr := io.ReadAll(io.LimitReader(part, 4097))
			part.Close()
			if readErr != nil {
				writeError(w, 400, "读取上传内容失败")
				return
			}
			note = strings.TrimSpace(string(b))
		default:
			if gotArchive {
				part.Close()
				writeError(w, 400, "一次只能导入一个快照压缩包")
				return
			}
			var collected []zipSaveEntry
			_, status, msg := importZipFromReader(part, a.cfg.MaxSaveBytes, maxTotal, func(fileName string, data []byte) error {
				collected = append(collected, zipSaveEntry{Name: fileName, Data: data})
				return nil
			})
			part.Close()
			if status != 0 {
				writeError(w, status, msg)
				return
			}
			if len(collected) == 0 {
				writeError(w, 400, "快照压缩包中没有有效的存档文件")
				return
			}
			files = collected
			gotArchive = true
		}
	}
	if !gotArchive || len(files) == 0 {
		writeError(w, 400, "快照压缩包中没有有效的存档文件")
		return
	}
	if name == "" {
		name = "导入快照 " + time.Now().Format("2006-01-02 15:04:05")
	}
	if utf8.RuneCountInString(name) > 120 {
		writeError(w, 400, "快照名称不能超过 120 个字符")
		return
	}
	if utf8.RuneCountInString(note) > 500 {
		writeError(w, 400, "快照备注不能超过 500 个字符")
		return
	}
	snap, err := a.store.ImportSnapshot(u.ID, gameID, name, note, files, a.gameSnapshotLimit(game))
	if errors.Is(err, errSnapshotLimit) {
		writeError(w, 409, "快照数量已达上限（"+strconv.Itoa(a.gameSnapshotLimit(game))+" 个），请先删除旧快照")
		return
	}
	if err != nil {
		writeError(w, 500, "创建快照失败")
		return
	}
	a.audit(r, &u, "", "snapshot_import", fmt.Sprintf("游戏 #%d：导入快照 #%d（%s，%d 个文件）", gameID, snap.ID, snap.Name, snap.FileCount))
	writeJSON(w, 201, map[string]any{"snapshot": snap})
}

func (a *App) updateSnapshot(w http.ResponseWriter, r *http.Request, u User, gameID, sid int64) {
	var req struct {
		Name   *string `json:"name"`
		Note   *string `json:"note"`
		Locked *bool   `json:"locked"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	snap, err := a.store.GetSnapshotMeta(u.ID, gameID, sid)
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "快照不存在")
		return
	}
	if err != nil {
		writeError(w, 500, "读取快照失败")
		return
	}
	name := snap.Name
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if name == "" || utf8.RuneCountInString(name) > 120 {
			writeError(w, 400, "快照名称需为 1-120 个字符")
			return
		}
	}
	note := snap.Note
	if req.Note != nil {
		note = strings.TrimSpace(*req.Note)
		if utf8.RuneCountInString(note) > 500 {
			writeError(w, 400, "快照备注不能超过 500 个字符")
			return
		}
	}
	locked := snap.Locked
	if req.Locked != nil {
		locked = *req.Locked
	}
	updated, err := a.store.UpdateSnapshot(u.ID, gameID, sid, name, note, locked)
	if err != nil {
		writeError(w, 500, "保存快照失败")
		return
	}
	a.audit(r, &u, "", "snapshot_update", fmt.Sprintf("游戏 #%d：更新快照 #%d（锁定=%t）", gameID, sid, locked))
	writeJSON(w, 200, map[string]any{"snapshot": updated})
}
