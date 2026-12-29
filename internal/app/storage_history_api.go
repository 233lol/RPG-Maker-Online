package app

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// handleGameStorage handles manager-facing plugin storage endpoints under
// /api/v1/games/{id}/storage: list, export, import, history and history restore.
func (a *App) handleGameStorage(w http.ResponseWriter, r *http.Request, gameID int64, parts []string) {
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
	if len(parts) == 0 || (len(parts) == 1 && parts[0] == "") {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		entries, err := a.store.ListStorage(u.ID, gameID)
		if err != nil {
			writeError(w, 500, "读取插件存储失败")
			return
		}
		limits := a.store.StorageLimits()
		writeJSON(w, 200, map[string]any{
			"entries": entries,
			"limits": map[string]any{
				"max_entries": limits.MaxEntries, "max_total_bytes": limits.MaxTotalBytes, "max_value_bytes": limits.MaxValueBytes,
			},
		})
		return
	}
	switch parts[0] {
	case "export":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		entries, err := a.store.ExportStorage(u.ID, gameID)
		if err != nil {
			writeError(w, 500, "导出插件存储失败")
			return
		}
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="game-%d-plugin-storage.json"`, gameID))
		writeJSON(w, 200, map[string]any{"version": 1, "game_id": gameID, "entries": entries})
	case "import":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		var req struct {
			Entries []StorageExportEntry `json:"entries"`
		}
		if err := readJSONLimit(r, &req, storageRequestBodyLimit(a.store.StorageLimits())*2); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		if len(req.Entries) > a.store.StorageLimits().MaxEntries+100 {
			writeError(w, 413, storageLimitError(a.store.StorageLimits()))
			return
		}
		res, err := a.store.ImportStorage(u.ID, gameID, req.Entries)
		if errors.Is(err, errStorageInvalid) {
			writeError(w, 400, "非法的插件存储键")
			return
		}
		if errors.Is(err, errStorageLimit) {
			writeError(w, 413, storageLimitError(a.store.StorageLimits()))
			return
		}
		if err != nil {
			writeError(w, 500, "导入插件存储失败")
			return
		}
		a.audit(r, &u, "", "storage_import", fmt.Sprintf("%s：导入插件存储 %d 项", game.Name, len(req.Entries)))
		writeJSON(w, 200, res)
	case "history":
		if len(parts) == 3 && parts[2] == "restore" {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			id, ok := parseID(parts[1])
			if !ok {
				writeError(w, 400, "无效的历史记录 ID")
				return
			}
			res, err := a.store.RestoreStorageHistoryEntry(u.ID, gameID, id)
			if errors.Is(err, errNotFound) {
				writeError(w, 404, "插件存储历史记录不存在")
				return
			}
			if errors.Is(err, errStorageLimit) {
				writeError(w, 413, storageLimitError(a.store.StorageLimits()))
				return
			}
			if err != nil {
				writeError(w, 500, "恢复插件存储历史失败")
				return
			}
			a.audit(r, &u, "", "storage_history_restore", fmt.Sprintf("%s：恢复插件存储历史 #%d", game.Name, id))
			writeJSON(w, 200, res)
			return
		}
		if len(parts) != 1 {
			writeError(w, 404, "not found")
			return
		}
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		key := strings.TrimSpace(r.URL.Query().Get("key"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		entries, err := a.store.ListStorageHistory(u.ID, gameID, key, limit, false)
		if err != nil {
			writeError(w, 500, "读取插件存储历史失败")
			return
		}
		writeJSON(w, 200, map[string]any{"entries": entries})
	default:
		writeError(w, 404, "not found")
	}
}
