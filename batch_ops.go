package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// parseIDList parses a comma-separated list of positive IDs (used for batch
// download query parameters).
func parseIDList(raw string) ([]int64, bool) {
	out := []int64{}
	seen := map[int64]bool{}
	if strings.TrimSpace(raw) == "" {
		return out, true
	}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, ok := parseID(part)
		if !ok {
			return nil, false
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
		if len(out) > 500 {
			return nil, false
		}
	}
	return out, true
}

// deleteSavesBatch soft-deletes the selected active save files, preserving
// revisions and tombstones. It returns the names deleted and any skipped IDs.
func (a *App) deleteSavesBatch(userID, gameID int64, ids []int64) ([]string, []int64, error) {
	deleted := []string{}
	skipped := []int64{}
	for _, id := range ids {
		f, err := a.store.GetSaveFileByID(id, userID, gameID)
		if errors.Is(err, errNotFound) || f.Deleted {
			skipped = append(skipped, id)
			continue
		}
		if err != nil {
			return deleted, skipped, err
		}
		if _, err := a.store.DeleteSaveFile(userID, gameID, f.Name, f.Version); err != nil {
			if errors.Is(err, errConflict) {
				skipped = append(skipped, id)
				continue
			}
			return deleted, skipped, err
		}
		deleted = append(deleted, f.Name)
	}
	return deleted, skipped, nil
}

// writeSelectedSavesZip writes the selected active save files as a zip. When
// ids is empty it behaves like "export all".
func (a *App) writeSelectedSavesZip(w http.ResponseWriter, r *http.Request, userID, gameID int64, ids []int64) (int, error) {
	var files []zipSaveEntry
	if len(ids) == 0 {
		snapFiles, err := a.store.SnapshotFiles(userID, gameID)
		if err != nil {
			return 0, err
		}
		for _, f := range snapFiles {
			files = append(files, zipSaveEntry{Name: f.Name, Data: f.Data})
		}
	} else {
		seen := map[string]bool{}
		for _, id := range ids {
			f, err := a.store.GetSaveFileByID(id, userID, gameID)
			if errors.Is(err, errNotFound) || f.Deleted || seen[f.Name] {
				continue
			}
			if err != nil {
				return 0, err
			}
			seen[f.Name] = true
			files = append(files, zipSaveEntry{Name: f.Name, Data: f.Data})
		}
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="game-%d-saves.zip"`, gameID))
	w.Header().Set("Cache-Control", "no-store")
	zw := zip.NewWriter(w)
	for _, f := range files {
		fw, err := zw.Create(f.Name)
		if err != nil {
			return len(files), err
		}
		_, _ = fw.Write(f.Data)
	}
	if err := zw.Close(); err != nil {
		return len(files), err
	}
	return len(files), nil
}

func (a *App) handleSavesBatchDelete(w http.ResponseWriter, r *http.Request, u User, gameID int64) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) == 0 || len(req.IDs) > 500 {
		writeError(w, 400, "请选择 1-500 个存档文件")
		return
	}
	deleted, skipped, err := a.deleteSavesBatch(u.ID, gameID, req.IDs)
	if err != nil {
		writeError(w, 500, "批量删除失败")
		return
	}
	if len(deleted) > 0 {
		a.audit(r, &u, "", "save_batch_delete", fmt.Sprintf("游戏 #%d：批量删除 %d 个存档（%s）", gameID, len(deleted), strings.Join(deleted, "、")))
	}
	writeJSON(w, 200, map[string]any{"deleted": deleted, "skipped": skipped})
}

func (a *App) handleSnapshotsBatchDelete(w http.ResponseWriter, r *http.Request, actor User, targetUserID, gameID int64, action, detailPrefix string) {
	var req struct {
		IDs   []int64 `json:"ids"`
		Force bool    `json:"force"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) == 0 || len(req.IDs) > 500 {
		writeError(w, 400, "请选择 1-500 个快照")
		return
	}
	deleted := []int64{}
	locked := []int64{}
	for _, id := range req.IDs {
		err := a.store.DeleteSnapshot(targetUserID, gameID, id, req.Force)
		if errors.Is(err, errNotFound) {
			continue
		}
		if errors.Is(err, errSnapshotLocked) {
			locked = append(locked, id)
			continue
		}
		if err != nil {
			writeError(w, 500, "批量删除快照失败")
			return
		}
		deleted = append(deleted, id)
	}
	if len(deleted) > 0 {
		a.audit(r, &actor, "", action, fmt.Sprintf("%s：批量删除 %d 个快照", detailPrefix, len(deleted)))
	}
	writeJSON(w, 200, map[string]any{"deleted": deleted, "locked": locked})
}

func (a *App) writeBatchError(w http.ResponseWriter, err error) {
	if errors.Is(err, errNotFound) {
		writeError(w, 404, "存档不存在")
		return
	}
	writeError(w, 500, "读取存档失败")
}
