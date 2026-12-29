package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"rpgmaker-online/internal/backupcrypto"
	"rpgmaker-online/internal/gamemeta"
)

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
			"game_routing": a.cfg.GameRoutingMode(), "game_path_prefix": a.cfg.EffectiveGamePathPrefix(),
			"allow_registration": a.cfg.AllowOpenRegistr, "snapshot_limit": a.cfg.SnapshotLimit,
			"password_min_length":        a.cfg.PasswordMinLength,
			"s3_configured":              a.cfg.S3Configured() && a.s3 != nil,
			"s3_endpoint":                a.cfg.S3Endpoint,
			"s3_region":                  a.cfg.S3Region,
			"s3_bucket":                  a.cfg.S3Bucket,
			"s3_prefix":                  normalizeObjectPrefix(a.cfg.S3Prefix),
			"s3_path_style":              a.cfg.S3PathStyle,
			"pack_dir":                   a.cfg.PackDirectory(),
			"max_archive_upload_mb":      a.cfg.ArchiveUploadBytes() >> 20,
			"database_driver":            a.store.DatabaseDriver(),
			"default_storage_backend_id": a.defaultStorageBackendID(),
			"primary_storage_backend_id": a.defaultStorageBackendID(),
		})
	case rest == "storage-browse" && r.Method == http.MethodGet:
		a.handleAdminStorageBrowse(w, r)
	case rest == "primary-storage" || strings.HasPrefix(rest, "primary-storage/"):
		a.handleAdminPrimaryStorage(w, r, u, strings.TrimPrefix(rest, "primary-storage"))
	case rest == "primary-cache" || strings.HasPrefix(rest, "primary-cache/"):
		a.handleAdminPrimaryCache(w, r, u, strings.TrimPrefix(rest, "primary-cache"))
	case rest == "storage-backends" || strings.HasPrefix(rest, "storage-backends/"):
		a.handleAdminStorageBackends(w, r, u, strings.Trim(strings.TrimPrefix(rest, "storage-backends"), "/"))
	case rest == "audit" && r.Method == http.MethodGet:
		a.handleAdminAudit(w, r)
	case rest == "events/stream" && r.Method == http.MethodGet:
		a.handleAdminEventStream(w, r)
	case rest == "overview":
		a.handleAdminOverview(w, r)
	case rest == "tasks" && r.Method == http.MethodGet:
		a.handleAdminTasks(w, r, "")
	case strings.HasPrefix(rest, "tasks/") && (r.Method == http.MethodDelete || r.Method == http.MethodPost):
		a.handleAdminTasks(w, r, strings.TrimPrefix(rest, "tasks/"))
	case rest == "pack/jobs" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"jobs": a.recentPackJobs(50)})
	case rest == "s3/stats" && r.Method == http.MethodGet:
		writeJSON(w, 200, a.s3Stats())
	case rest == "announcements" || strings.HasPrefix(rest, "announcements/"):
		a.handleAdminAnnouncements(w, r, u, strings.Trim(strings.TrimPrefix(rest, "announcements"), "/"))
	case rest == "stats/playtime" && r.Method == http.MethodGet:
		a.handleAdminPlaytimeStats(w, r)
	case rest == "backup" && r.Method == http.MethodGet:
		a.handleAdminBackup(w, r)
	case rest == "backup/verify" && r.Method == http.MethodPost:
		a.handleAdminBackupVerify(w, r)
	case rest == "usage" && r.Method == http.MethodGet:
		a.handleAdminStorageUsage(w, r)
	case rest == "usage/cleanup" && r.Method == http.MethodPost:
		a.handleAdminStorageUsageCleanup(w, r)
	case rest == "restore" && r.Method == http.MethodPost:
		a.handleAdminRestore(w, r, u)
	case rest == "scan/jobs" || strings.HasPrefix(rest, "scan/jobs/"):
		a.handleGameScanJobs(w, r, strings.TrimPrefix(rest, "scan/jobs"))
	case rest == "scan/rules":
		a.handleGameScanRules(w, r)
	case rest == "scan/ignores":
		a.handleGameScanIgnores(w, r)
	case rest == "scan" && r.Method == http.MethodPost:
		var req gameScanRequest
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		backendID := req.BackendID
		if backendID == 0 {
			backendID = req.StorageBackendID
		}
		source := strings.ToLower(strings.TrimSpace(req.Source))
		smbBackendScan := (source == "smb" || source == "cifs" || source == "network") && backendID > 0
		remoteBackendScan := (source == "remote" || source == "node" || source == "agent") && backendID > 0
		if remoteBackendScan {
			rel := strings.TrimSpace(req.Path)
			if rel == "" {
				rel = strings.TrimSpace(req.Prefix)
			}
			cands, err := a.ScanRemoteBackendGames(backendID, rel)
			if err != nil {
				a.writeStorageScanError(w, "远程存储", backendID, err)
				return
			}
			writeJSON(w, 200, map[string]any{"candidates": cands})
			return
		}
		if smbBackendScan {
			rel := strings.TrimSpace(req.Path)
			if rel == "" {
				rel = strings.TrimSpace(req.Prefix)
			}
			cands, err := a.ScanSMBBackendGames(backendID, rel)
			if err != nil {
				a.writeStorageScanError(w, "SMB", backendID, err)
				return
			}
			writeJSON(w, 200, map[string]any{"candidates": cands})
			return
		}
		if backendID > 0 {
			if rt, ok := a.backendRuntimeByID(backendID); ok && rt.rec.Kind == storageBackendKindLocal {
				targetPath := strings.TrimSpace(req.Path)
				if targetPath == "" {
					targetPath = strings.TrimSpace(req.Prefix)
				}
				cands, err := a.ScanLocalBackendGames(backendID, targetPath)
				if err != nil {
					a.writeStorageScanError(w, "本地存储", backendID, err)
					return
				}
				writeJSON(w, 200, map[string]any{"candidates": cands})
				return
			}
		}
		// SMB/UNC shares use the same local filesystem scan path (the OS
		// handles mounting and authentication), but accept the explicit source
		// names sent by the admin UI or API clients.
		if source == "smb" || source == "cifs" || source == "network" {
			source = "local"
		}
		if source == "s3" || source == "object" || source == "object_storage" || source == "storage" ||
			(source == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.Path)), "s3://")) {
			prefix := strings.TrimSpace(req.Prefix)
			if prefix == "" {
				prefix = strings.TrimSpace(req.Path)
			}
			cands, err := a.ScanS3BackendGames(backendID, prefix)
			if err != nil {
				a.writeStorageScanError(w, "对象存储", backendID, err)
				return
			}
			writeJSON(w, 200, map[string]any{"candidates": cands})
			return
		}
		if strings.TrimSpace(req.Path) == "" {
			writeError(w, 400, "请输入服务器上的目录路径")
			return
		}
		cands, err := a.ScanGames(strings.TrimSpace(req.Path))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"candidates": cands})
	case rest == "games/query" && r.Method == http.MethodGet:
		a.handleAdminGameQuery(w, r, u)
	case rest == "games/health/check" && r.Method == http.MethodPost:
		a.handleAdminGamesHealthCheck(w, r, u)
	case rest == "games/health/check/jobs" && r.Method == http.MethodPost:
		a.handleGameHealthJob(w, r, "")
	case strings.HasPrefix(rest, "games/health/check/jobs/"):
		a.handleGameHealthJob(w, r, strings.TrimPrefix(rest, "games/health/check/jobs/"))
	case rest == "games/catalog/export" && r.Method == http.MethodGet:
		a.handleGameCatalogExport(w, r, u)
	case rest == "games/catalog/import" && r.Method == http.MethodPost:
		a.handleGameCatalogImport(w, r, u)
	case rest == "games/trash" && r.Method == http.MethodGet:
		a.handleAdminGameTrash(w, r)
	case rest == "games/trash/batch" && r.Method == http.MethodPost:
		a.handleAdminGameTrashBatch(w, r, u)
	case rest == "groups" || strings.HasPrefix(rest, "groups/"):
		a.handleAdminGroups(w, r, u, strings.Trim(strings.TrimPrefix(rest, "groups"), "/"))
	case rest == "games" && r.Method == http.MethodPost:
		var req struct {
			Paths            []string `json:"paths"`
			Path             string   `json:"path"`
			BackendID        int64    `json:"backend_id"`
			StorageBackendID int64    `json:"storage_backend_id"`
			Items            []struct {
				Path             string `json:"path"`
				BackendID        int64  `json:"backend_id"`
				StorageBackendID int64  `json:"storage_backend_id"`
			} `json:"items"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		backendID := req.BackendID
		if backendID == 0 {
			backendID = req.StorageBackendID
		}
		type registerItem struct {
			path      string
			backendID int64
		}
		items := make([]registerItem, 0, len(req.Paths)+len(req.Items)+1)
		if req.Path != "" {
			req.Paths = append(req.Paths, req.Path)
		}
		for _, p := range req.Paths {
			items = append(items, registerItem{path: p, backendID: backendID})
		}
		for _, it := range req.Items {
			bid := it.BackendID
			if bid == 0 {
				bid = it.StorageBackendID
			}
			if bid == 0 {
				bid = backendID
			}
			items = append(items, registerItem{path: it.Path, backendID: bid})
		}
		if len(items) == 0 || len(items) > 500 {
			writeError(w, 400, "请选择 1-500 个游戏")
			return
		}
		added := []Game{}
		skipped := []string{}
		failed := []map[string]string{}
		names := []string{}
		for _, item := range items {
			p := item.path
			g, cand, err := a.RegisterGameWithBackend(p, item.backendID)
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
	case rest == "metadata/fetch" && r.Method == http.MethodPost:
		a.handleAdminMetadataFetch(w, r, u)
	case rest == "dlsite-settings":
		a.handleAdminDlsiteSettings(w, r, u)
	case rest == "games/metadata/refresh" || strings.HasPrefix(rest, "games/metadata/refresh/"):
		a.handleAdminMetadataRefresh(w, r, strings.TrimPrefix(rest, "games/metadata/refresh"))
	case rest == "games/batch" && r.Method == http.MethodPost:
		a.handleAdminBatchGames(w, r, u)
	case rest == "games/upload" && r.Method == http.MethodPost:
		a.handleAdminUploadGameArchive(w, r, u)
	case rest == "games/upload/init" && r.Method == http.MethodPost:
		a.handleInitArchiveUpload(w, r, u)
	case strings.HasPrefix(rest, "games/upload/sessions/"):
		a.handleArchiveUploadSession(w, r, u, strings.TrimPrefix(rest, "games/upload/sessions/"))
	case strings.HasPrefix(rest, "games/upload/") && (r.Method == http.MethodGet || r.Method == http.MethodDelete):
		jobID := strings.TrimPrefix(rest, "games/upload/")
		if jobID == "" || strings.Contains(jobID, "/") {
			writeError(w, 404, "任务不存在")
			return
		}
		job, ok := a.getArchiveUploadJob(jobID)
		if !ok {
			writeError(w, 404, "任务不存在")
			return
		}
		if r.Method == http.MethodDelete {
			if job.Status != "converting" {
				writeError(w, 409, "转换任务已结束")
				return
			}
			_ = a.cancelArchiveUploadJob(jobID)
			writeJSON(w, 202, map[string]any{"job": job})
			return
		}
		writeJSON(w, 200, map[string]any{"job": job})
	case rest == "users" || strings.HasPrefix(rest, "users/"):
		a.apiAdminUsers(w, r)
	case strings.HasPrefix(rest, "games/"):
		a.apiAdminGame(w, r, u, strings.TrimPrefix(rest, "games/"))
	default:
		writeError(w, 404, "not found")
	}
}

func (a *App) writeStorageScanError(w http.ResponseWriter, label string, backendID int64, err error) {
	switch {
	case errors.Is(err, errObjectStorageNotConfigured):
		writeError(w, 400, "对象存储未配置")
	case errors.Is(err, errStorageBackendNotFound):
		writeError(w, 404, "存储后端不存在")
	case errors.Is(err, errStorageBackendDisabled):
		writeError(w, 400, "存储后端已停用")
	case isStorageUnavailable(err):
		log.Printf("%s scan failed (backend %d): %v", label, backendID, err)
		writeError(w, 503, "无法访问该存储源")
	default:
		writeError(w, 400, err.Error())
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
	if err := a.ensureDiskSpaceAt(dir, a.databaseBytes()); err != nil {
		writeError(w, 507, "服务器磁盘空间不足，请清理空间后重试")
		return
	}
	path := filepath.Join(dir, "rmo.db")
	if err := a.store.BackupTo(path); err != nil {
		writeError(w, 500, "生成数据库备份失败")
		return
	}
	if err := verifySQLiteBackup(path); err != nil {
		writeError(w, 500, "生成数据库备份失败")
		return
	}
	encrypted := strings.TrimSpace(a.cfg.BackupEncryptionKey) != ""
	if encrypted {
		encPath := filepath.Join(dir, "rmo.db.enc")
		if _, err := backupcrypto.EncryptBackupFile(path, encPath, a.cfg.BackupEncryptionKey); err != nil {
			writeError(w, 500, "加密数据库备份失败")
			return
		}
		_ = os.Remove(path)
		path = encPath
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
	detail := "下载数据库在线备份"
	if encrypted {
		name += ".enc"
		detail += "（已加密）"
	}
	if me, ok := a.currentManagerUser(r); ok {
		a.audit(r, &me, "", "backup_download", detail)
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
	if len(parts) >= 2 && parts[1] == "gallery" {
		a.handleAdminGameGallery(w, r, admin, id, parts[2:])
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
	if len(parts) == 2 && parts[1] == "check-storage" && r.Method == http.MethodGet {
		a.handleAdminCheckStorage(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "upload-s3" {
		a.handleAdminUploadS3(w, r, admin, id)
		return
	}
	if len(parts) >= 2 && parts[1] == "sources" {
		a.handleAdminGameSources(w, r, admin, id, parts[2:])
		return
	}
	if len(parts) >= 2 && parts[1] == "content" {
		a.handleAdminGameContent(w, r, admin, id, parts[2:])
		return
	}
	if len(parts) == 2 && parts[1] == "health" {
		a.handleAdminGameHealthCheck(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "stats" {
		a.handleAdminGameStats(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "restore" {
		a.handleAdminGameRestore(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "purge" {
		a.handleAdminGamePurge(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "replace-content" && r.Method == http.MethodPost {
		a.handleAdminReplaceGameContent(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "primary-cache" {
		a.handleAdminGamePrimaryCache(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "pack" {
		a.handleAdminPackGame(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "download" {
		a.handleAdminDownloadGame(w, r, admin, id)
		return
	}
	if len(parts) == 2 && parts[1] == "import-local-saves" && r.Method == http.MethodPost {
		g, err := a.store.GetGame(id)
		if err != nil {
			writeError(w, 404, "游戏不存在")
			return
		}
		if a.rejectDisabledSaves(w, g) {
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
		deleteFiles := r.URL.Query().Get("delete_files") == "1" || r.URL.Query().Get("delete_files") == "true"
		purge := r.URL.Query().Get("purge") == "1" || r.URL.Query().Get("purge") == "true"
		if !deleteFiles && !purge {
			if err := a.store.SoftDeleteGame(id); err != nil {
				writeError(w, 500, "删除失败")
				return
			}
			a.audit(r, &admin, "", "game_delete", "移入回收站："+g.Name)
			writeJSON(w, 200, map[string]any{"ok": true, "trashed": true})
			return
		}
		deletedPrimaryRel := ""
		if deleteFiles {
			ps, err := a.resolvePrimaryStorage()
			if err != nil {
				writePrimaryStorageError(w, err)
				return
			}
			rel, ok := ps.storedRel(g.StorageKind, g.BackendID, g.RootPath)
			if !ok {
				writeError(w, 400, "该游戏不在主存储后端上")
				return
			}
			if rel == "" {
				writeError(w, 400, "无法确定主存储路径")
				return
			}
			refs, err := a.primaryPathReferences(ps, rel, g.ID)
			if err != nil {
				writeError(w, 500, "读取游戏引用失败")
				return
			}
			if len(refs) > 0 {
				writeError(w, 409, "该存储位置仍被其他游戏引用，无法删除文件："+strings.Join(refs, "、"))
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), a.cfg.LongOperationTimeout())
			err = ps.deletePath(ctx, rel)
			cancel()
			if err != nil {
				writePrimaryStorageError(w, err)
				return
			}
			deletedPrimaryRel = rel
		}
		if err := a.store.DeleteGame(id); err != nil {
			writeError(w, 500, "删除失败")
			return
		}
		a.DeleteGameContentBackupFiles(g.ID)
		if a.primaryCache != nil {
			a.primaryCache.removeForGame(g.ID)
		}
		if deleteFiles {
			a.clearGameCaches()
		}
		detail := "移除游戏登记：" + g.Name
		if deletedPrimaryRel != "" {
			detail += "，并删除主存储文件：" + deletedPrimaryRel
		}
		a.audit(r, &admin, "", "game_delete", detail)
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "refresh" && r.Method == http.MethodPost {
		g, err := a.RefreshGame(id)
		if err != nil {
			if errors.Is(err, errObjectStorageNotConfigured) {
				writeError(w, 400, "对象存储未配置")
				return
			}
			if isStorageUnavailable(err) {
				log.Printf("refresh game #%d failed: %v", id, err)
				writeError(w, 503, "无法访问该存储源")
				return
			}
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
		IDs               []int64   `json:"ids"`
		Enabled           *bool     `json:"enabled"`
		TagsAdd           string    `json:"tags_add"`
		TagsRem           string    `json:"tags_remove"`
		ClearTags         bool      `json:"clear_tags"`
		AccessMode        string    `json:"access_mode"`
		Refresh           bool      `json:"refresh"`
		HealthCheck       bool      `json:"health_check"`
		AvailableFrom     *int64    `json:"available_from"`
		AvailableUntil    *int64    `json:"available_until"`
		SaveQuotaMB       *int64    `json:"save_quota_mb"`
		HistoryKeep       *int      `json:"history_keep"`
		MaxSaveMB         *int64    `json:"max_save_mb"`
		DisableSaves      *bool     `json:"disable_saves"`
		DisableCheat      *bool     `json:"disable_cheat"`
		ContentCheckFiles *[]string `json:"content_check_files"`
		FetchMetadata     bool      `json:"fetch_metadata"`
		CoverAction       string    `json:"cover_action"`
		CoverAspect       string    `json:"cover_aspect"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 500 {
		writeError(w, 400, "请选择 1-500 个游戏")
		return
	}
	accessMode := strings.ToLower(strings.TrimSpace(req.AccessMode))
	if accessMode != "" && accessMode != gameAccessPublic && accessMode != gameAccessRestricted {
		writeError(w, 400, "无效的访问权限模式")
		return
	}
	hasRuntimeUpdate := req.AvailableFrom != nil || req.AvailableUntil != nil || req.SaveQuotaMB != nil ||
		req.HistoryKeep != nil || req.MaxSaveMB != nil || req.DisableSaves != nil || req.DisableCheat != nil ||
		req.ContentCheckFiles != nil
	if req.SaveQuotaMB != nil && !validRuntimeConfigMB(*req.SaveQuotaMB) {
		writeError(w, 400, "无效的存档配额")
		return
	}
	if req.HistoryKeep != nil && (*req.HistoryKeep < 0 || *req.HistoryKeep > 1000) {
		writeError(w, 400, "无效的历史版本保留数")
		return
	}
	if req.MaxSaveMB != nil && !validRuntimeConfigMB(*req.MaxSaveMB) {
		writeError(w, 400, "无效的存档上限")
		return
	}
	var batchContentCheckFiles []string
	if req.ContentCheckFiles != nil {
		files, ok := normalizeGameContentCheckFiles(*req.ContentCheckFiles)
		if !ok {
			writeError(w, 400, "无效的内容检查文件")
			return
		}
		batchContentCheckFiles = files
	}
	if req.AvailableFrom != nil && *req.AvailableFrom < 0 || req.AvailableUntil != nil && *req.AvailableUntil < 0 {
		writeError(w, 400, "无效的开放时间范围")
		return
	}
	if req.AvailableFrom != nil || req.AvailableUntil != nil {
		for _, id := range req.IDs {
			target, err := a.store.GetGame(id)
			if err != nil {
				continue
			}
			cfg := parseRuntimeConfig(target.RuntimeConfig)
			if req.AvailableFrom != nil {
				cfg.AvailableFrom = *req.AvailableFrom
			}
			if req.AvailableUntil != nil {
				cfg.AvailableUntil = *req.AvailableUntil
			}
			if cfg.AvailableFrom > 0 && cfg.AvailableUntil > 0 && cfg.AvailableUntil <= cfg.AvailableFrom {
				writeError(w, 400, "无效的开放时间范围")
				return
			}
		}
	}
	coverAction := strings.ToLower(strings.TrimSpace(req.CoverAction))
	if coverAction != "" && coverAction != "clear" && coverAction != "fill" && coverAction != "crop" {
		writeError(w, 400, "无效的封面操作")
		return
	}
	coverAspect := strings.TrimSpace(req.CoverAspect)
	if coverAction == "crop" {
		if coverAspect == "" {
			coverAspect = "3:4"
		}
		if _, err := parseCoverAspect(coverAspect); err != nil {
			writeError(w, 400, "无效的封面裁剪比例")
			return
		}
	}
	hasFieldUpdate := req.Enabled != nil || strings.TrimSpace(req.TagsAdd) != "" || strings.TrimSpace(req.TagsRem) != "" ||
		req.ClearTags || accessMode != "" || hasRuntimeUpdate || coverAction != ""
	if !hasFieldUpdate && !req.Refresh && !req.HealthCheck && !req.FetchMetadata {
		writeError(w, 400, "没有需要修改的内容")
		return
	}
	if len(splitGameTags(req.TagsAdd)) > 20 || len(splitGameTags(req.TagsRem)) > 20 {
		writeError(w, 400, "一次最多添加或移除 20 个标签")
		return
	}
	updated := 0
	found := 0
	names := []string{}
	results := []map[string]any{}
	seen := map[int64]bool{}
	for _, id := range req.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		g, err := a.store.GetGame(id)
		if err != nil {
			results = append(results, map[string]any{"id": id, "ok": false, "error": "游戏不存在"})
			continue
		}
		found++
		itemErr := ""
		if hasFieldUpdate {
			existingTags, _ := a.store.GameTagsFor(g)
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
			if err := a.store.ReplaceGameTags(g.ID, mergeLocalizedTagsWithLegacy(existingTags, tags)); err != nil {
				writeError(w, 500, "保存失败："+g.Name)
				return
			}
			if accessMode != "" {
				if err := a.store.UpdateGameAccessMode(g.ID, accessMode); err != nil {
					writeError(w, 500, "保存失败："+g.Name)
					return
				}
			}
			if coverAction == "clear" {
				if err := a.store.DeleteGameCover(g.ID); err != nil {
					writeError(w, 500, "保存失败："+g.Name)
					return
				}
				a.clearGameCaches()
			}
			if coverAction == "fill" {
				ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
				err := a.fillGameCover(ctx, g)
				cancel()
				if err != nil {
					itemErr = err.Error()
				}
			}
			if coverAction == "crop" {
				if err := a.cropGameCover(g, coverAspect); err != nil {
					itemErr = err.Error()
				}
			}
			if hasRuntimeUpdate {
				cfg := parseRuntimeConfig(g.RuntimeConfig)
				if req.AvailableFrom != nil {
					cfg.AvailableFrom = *req.AvailableFrom
				}
				if req.AvailableUntil != nil {
					cfg.AvailableUntil = *req.AvailableUntil
				}
				if cfg.AvailableFrom > 0 && cfg.AvailableUntil > 0 && cfg.AvailableUntil <= cfg.AvailableFrom {
					writeError(w, 400, "无效的开放时间范围")
					return
				}
				if req.SaveQuotaMB != nil {
					cfg.SaveQuotaMB = *req.SaveQuotaMB
				}
				if req.HistoryKeep != nil {
					cfg.HistoryKeep = *req.HistoryKeep
				}
				if req.MaxSaveMB != nil {
					cfg.MaxSaveMB = *req.MaxSaveMB
				}
				if req.DisableSaves != nil {
					cfg.DisableSaves = *req.DisableSaves
				}
				if req.DisableCheat != nil {
					cfg.DisableCheat = *req.DisableCheat
				}
				if req.ContentCheckFiles != nil {
					cfg.ContentCheckFiles = batchContentCheckFiles
				}
				raw, _ := json.Marshal(cfg)
				if err := a.store.UpdateGameRuntimeConfig(g.ID, string(raw)); err != nil {
					writeError(w, 500, "保存失败："+g.Name)
					return
				}
			}
		}
		if req.Refresh {
			if _, err := a.RefreshGame(g.ID); err != nil {
				itemErr = a.batchGameOpError(err)
			}
		}
		if req.HealthCheck {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			h := a.checkAndRecordGameHealth(ctx, g)
			cancel()
			if !h.OK() && itemErr == "" {
				itemErr = h.Message
			}
		}
		if req.FetchMetadata {
			if err := a.batchFetchGameMetadata(r.Context(), g); err != nil {
				if itemErr == "" {
					itemErr = err.Error()
				}
			}
		}
		updated++
		names = append(names, g.Name)
		entry := map[string]any{"id": g.ID, "name": g.Name, "ok": itemErr == ""}
		if itemErr != "" {
			entry["error"] = itemErr
		}
		results = append(results, entry)
	}
	if found == 0 {
		writeError(w, 404, "没有找到要修改的游戏")
		return
	}
	a.audit(r, &admin, "", "game_batch_update", fmt.Sprintf("批量操作 %d 个游戏：%s", updated, strings.Join(names, "、")))
	writeJSON(w, 200, map[string]any{"updated": updated, "results": results})
}

func (a *App) batchFetchGameMetadata(parent context.Context, g Game) error {
	url := strings.TrimSpace(g.SourceURL)
	if url == "" {
		return errors.New("未设置来源链接")
	}
	fetcher := a.metadataFetcher
	if fetcher == nil {
		fetcher = gamemeta.NewFetcher(a.cfg.MetadataProxy)
	}
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	meta, err := fetcher.Fetch(ctx, url)
	if err != nil {
		return errors.New("获取元数据失败：" + err.Error())
	}
	name := strings.TrimSpace(meta.Title)
	if name == "" {
		name = g.Name
	}
	if len(name) > 120 {
		name = truncateGameBytes(name, 120)
	}
	description := strings.TrimSpace(meta.Description)
	if len(description) > 2000 {
		description = truncateGameBytes(description, 2000)
	}
	tags := strings.Join(meta.Tags, ", ")
	tags = truncateGameBytes(strings.TrimSpace(tags), 200)
	developer := truncateGameBytes(strings.TrimSpace(meta.Developer), 200)
	publisher := truncateGameBytes(strings.TrimSpace(meta.Publisher), 200)
	releaseDate := truncateGameBytes(strings.TrimSpace(meta.ReleaseDate), 40)
	sourceURL := strings.TrimSpace(meta.SourceURL)
	if sourceURL == "" {
		sourceURL = url
	}
	if err := a.store.UpdateGameMetadata(g.ID, GameMetadataUpdate{
		Name: name, Description: description, Tags: tags, Developer: developer, Publisher: publisher,
		ReleaseDate: releaseDate, SourceURL: sourceURL, Enabled: g.Enabled,
	}); err != nil {
		return err
	}
	existingTags, _ := a.store.GameTagsFor(g)
	if err := a.store.ReplaceGameTags(g.ID, mergeLocalizedTagsWithLegacy(existingTags, tags)); err != nil {
		return err
	}
	if meta.Page != nil {
		_ = a.store.SaveGameSourcePage(g.ID, *meta.Page)
	}
	return nil
}

func (a *App) batchGameOpError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errObjectStorageNotConfigured):
		return "对象存储未配置"
	case isStorageUnavailable(err):
		return "无法访问该存储源"
	default:
		return err.Error()
	}
}
