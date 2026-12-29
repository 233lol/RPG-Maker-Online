package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"time"
)

const gameContentBackupKeep = 10

// GameContentBackup is a stored copy of a game's previous archive content,
// created before an admin replaces the primary content.
type GameContentBackup struct {
	ID                int64  `json:"id"`
	GameID            int64  `json:"game_id"`
	StorageKind       string `json:"storage_kind"`
	RootPath          string `json:"root_path,omitempty"`
	WebRoot           string `json:"web_root,omitempty"`
	WebPrefix         string `json:"web_prefix,omitempty"`
	BackendID         int64  `json:"storage_backend_id,omitempty"`
	File              string `json:"-"`
	Size              int64  `json:"size"`
	SourceVersion     string `json:"source_version,omitempty"`
	SourceFingerprint string `json:"source_fingerprint,omitempty"`
	Note              string `json:"note,omitempty"`
	CreatedAt         int64  `json:"created_at"`
}

func gameContentBackupDir(dataDir string, gameID int64) string {
	return filepath.Join(dataDir, "game-backups", strconv.FormatInt(gameID, 10))
}

func (a *App) openPrimaryArchiveSource(ps *primaryStorage, rel string) (packSource, error) {
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(rel)
		if err != nil {
			return nil, err
		}
		return newLocalPackSource(abs), nil
	case storageBackendKindSMB:
		return newSMBPackSource(ps.smb.svc, rel), nil
	case storageBackendKindS3:
		return newS3PackSource(ps.s3.svc, ps.bucket, ps.s3FullKey(rel)), nil
	case storageBackendKindRemote:
		client, root, err := ps.remoteClient()
		if err != nil {
			return nil, err
		}
		return newRemotePackSource(ps.remote, client, root, rel), nil
	default:
		return nil, errors.New("不支持的主存储后端")
	}
}

func (a *App) backupReplacedArchive(g Game, oldRel string) {
	if oldRel == "" || !isArchiveStorageKind(g.StorageKind) {
		return
	}
	ps, err := a.resolvePrimaryStorage()
	if err != nil {
		log.Printf("backup replaced archive for game #%d failed: %v", g.ID, err)
		return
	}
	src, err := a.openPrimaryArchiveSource(ps, oldRel)
	if err != nil {
		log.Printf("backup replaced archive for game #%d: %v", g.ID, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	meta, err := src.ReadMeta(ctx)
	if err != nil {
		log.Printf("backup replaced archive for game #%d failed: %v", g.ID, err)
		return
	}
	size := meta.Size
	dir := gameContentBackupDir(a.cfg.DataDir, g.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("backup replaced archive for game #%d failed: %v", g.ID, err)
		return
	}
	baseName := path.Base(filepath.ToSlash(oldRel))
	var name, dest string
	for {
		name = fmt.Sprintf("%d-%s-%s", now(), randomToken(4), baseName)
		dest = filepath.Join(dir, name)
		if _, statErr := os.Stat(dest); os.IsNotExist(statErr) {
			break
		}
	}
	rc, err := src.OpenRange(ctx, 0, -1)
	if err != nil {
		log.Printf("backup replaced archive for game #%d failed: %v", g.ID, err)
		return
	}
	defer rc.Close()
	tmp, err := os.CreateTemp(dir, ".backup-*")
	if err != nil {
		log.Printf("backup replaced archive for game #%d failed: %v", g.ID, err)
		return
	}
	if _, err := io.Copy(tmp, rc); err != nil {
		tmp.Close()
		_ = os.Remove(tmp.Name())
		log.Printf("backup replaced archive for game #%d failed: %v", g.ID, err)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		_ = os.Remove(tmp.Name())
		log.Printf("backup replaced archive for game #%d failed: %v", g.ID, err)
		return
	}
	backup := GameContentBackup{
		GameID: g.ID, StorageKind: normalizeStorageKind(g.StorageKind),
		RootPath: g.RootPath, WebRoot: g.WebRoot, WebPrefix: g.WebPrefix, BackendID: g.BackendID,
		File: name, Size: size, CreatedAt: now(),
	}
	if latest, ok, err := a.store.LatestGameContentVersion(g.ID); err == nil && ok {
		backup.SourceVersion = latest.Version
		backup.SourceFingerprint = latest.Fingerprint
	}
	if _, err := a.store.InsertGameContentBackup(backup); err != nil {
		_ = os.Remove(dest)
		log.Printf("backup replaced archive for game #%d failed to record: %v", g.ID, err)
		return
	}
	a.store.PruneGameContentBackups(a.cfg.DataDir, g.ID, gameContentBackupKeep)
}

func (s *Store) InsertGameContentBackup(b GameContentBackup) (GameContentBackup, error) {
	if b.CreatedAt == 0 {
		b.CreatedAt = now()
	}
	err := s.withTx(func(tx *sql.Tx) error {
		return tx.QueryRow(`INSERT INTO game_content_backups
			(game_id,storage_kind,root_path,web_root,web_prefix,backend_id,backup_file,size,source_version,source_fingerprint,note,created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
			b.GameID, b.StorageKind, b.RootPath, b.WebRoot, b.WebPrefix, b.BackendID, b.File, b.Size, b.SourceVersion, b.SourceFingerprint, b.Note, b.CreatedAt,
		).Scan(&b.ID)
	})
	return b, err
}

func scanGameContentBackup(sc interface{ Scan(...any) error }) (GameContentBackup, error) {
	var b GameContentBackup
	err := sc.Scan(&b.ID, &b.GameID, &b.StorageKind, &b.RootPath, &b.WebRoot, &b.WebPrefix, &b.BackendID, &b.File, &b.Size, &b.SourceVersion, &b.SourceFingerprint, &b.Note, &b.CreatedAt)
	if err == nil {
		b.StorageKind = normalizeStorageKind(b.StorageKind)
	}
	return b, err
}

func (s *Store) ListGameContentBackups(gameID int64) ([]GameContentBackup, error) {
	rows, err := s.rdb().Query(`SELECT id,game_id,storage_kind,root_path,web_root,web_prefix,backend_id,backup_file,size,source_version,source_fingerprint,note,created_at
		FROM game_content_backups WHERE game_id=? ORDER BY id DESC`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameContentBackup{}
	for rows.Next() {
		b, err := scanGameContentBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) GetGameContentBackup(gameID, id int64) (GameContentBackup, bool, error) {
	b, err := scanGameContentBackup(s.rdb().QueryRow(`SELECT id,game_id,storage_kind,root_path,web_root,web_prefix,backend_id,backup_file,size,source_version,source_fingerprint,note,created_at
		FROM game_content_backups WHERE game_id=? AND id=?`, gameID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return GameContentBackup{}, false, nil
	}
	if err != nil {
		return GameContentBackup{}, false, err
	}
	return b, true, nil
}

// PruneGameContentBackups keeps the newest keep records for gameID and
// removes the stored files of older backups.
func (s *Store) PruneGameContentBackups(dataDir string, gameID int64, keep int) {
	if keep < 1 {
		return
	}
	backups, err := s.ListGameContentBackups(gameID)
	if err != nil || len(backups) <= keep {
		return
	}
	for _, old := range backups[keep:] {
		if old.File != "" {
			_ = os.Remove(filepath.Join(gameContentBackupDir(dataDir, gameID), filepath.Base(old.File)))
		}
		_, _ = s.db.Exec(`DELETE FROM game_content_backups WHERE id=?`, old.ID)
	}
}

// cleanupOrphanGameBackupDirs removes backup directories whose game row no
// longer exists (including trashed games, which keep their backups).
func (a *App) cleanupOrphanGameBackupDirs() {
	root := filepath.Join(a.cfg.DataDir, "game-backups")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		id, err := strconv.ParseInt(e.Name(), 10, 64)
		if err != nil {
			continue
		}
		var exists int
		if err := a.store.rdb().QueryRow(`SELECT COUNT(*) FROM games WHERE id=?`, id).Scan(&exists); err != nil {
			continue
		}
		if exists == 0 {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

// DeleteGameContentBackup removes one content backup record.
func (s *Store) DeleteGameContentBackup(gameID, id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM game_content_backups WHERE game_id=? AND id=?`, gameID, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DeleteGameContentBackupFiles removes all stored backup files for a game.
func (a *App) DeleteGameContentBackupFiles(gameID int64) {
	_ = os.RemoveAll(gameContentBackupDir(a.cfg.DataDir, gameID))
}

func (a *App) handleAdminGameContentRollback(w http.ResponseWriter, r *http.Request, admin User, g Game) {
	restoreEpoch := a.restoreEpoch.Load()
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var req struct {
		BackupID int64 `json:"backup_id"`
	}
	if err := readJSON(r, &req); err != nil || req.BackupID <= 0 {
		writeError(w, 400, "请求格式错误")
		return
	}
	backup, ok, err := a.store.GetGameContentBackup(g.ID, req.BackupID)
	if err != nil {
		writeError(w, 500, "读取内容备份失败")
		return
	}
	if !ok {
		writeError(w, 404, "内容备份不存在")
		return
	}
	if !isArchiveStorageKind(backup.StorageKind) {
		writeError(w, 400, "该备份不支持回滚")
		return
	}
	backupPath := filepath.Join(gameContentBackupDir(a.cfg.DataDir, g.ID), filepath.Base(backup.File))
	if st, err := os.Stat(backupPath); err != nil || !st.Mode().IsRegular() {
		writeError(w, 404, "内容备份文件不存在")
		return
	}
	if _, err := a.resolvePrimaryStorage(); err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.longOperationTimeout())
	defer cancel()
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	if a.restoreEpoch.Load() != restoreEpoch {
		writeError(w, 409, "服务器数据已恢复，请重新发起操作")
		return
	}
	g, err = a.store.GetGame(g.ID)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	ps, err := a.resolvePrimaryStorage()
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	oldRel, oldRelOK := ps.storedRel(g.StorageKind, g.BackendID, g.RootPath)
	if !oldRelOK {
		oldRel = ""
	}
	targetRel, err := a.chooseReplaceTargetRel(ctx, ps, g, oldRel)
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	if err := a.deliverReplacePack(ctx, ps, backupPath, targetRel); err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	webPrefix := normalizeObjectPrefix(backup.WebPrefix)
	var newRoot, newWebRoot string
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(targetRel)
		if err != nil {
			_ = ps.deletePath(context.Background(), targetRel)
			writePrimaryStorageError(w, err)
			return
		}
		newRoot = abs
		newWebRoot = packPathDisplay(newRoot, webPrefix)
	case storageBackendKindSMB:
		newRoot = canonicalSMBRoot(ps.backendID, targetRel)
		newWebRoot = packPathDisplay(newRoot, webPrefix)
	case storageBackendKindS3:
		newRoot = canonicalS3Root(ps.bucket, ps.s3FullKey(targetRel))
		newWebRoot = packPathDisplay(newRoot, webPrefix)
	case storageBackendKindRemote:
		newRoot = canonicalRemoteRoot(ps.backendID, targetRel)
		newWebRoot = packPathDisplay(newRoot, webPrefix)
	}
	oldSrc := gameSourceFromGame(g)
	activeLabel := ""
	if existing, listErr := a.store.ListGameSources(g.ID); listErr == nil {
		for _, src := range existing {
			if src.SourceKey == oldSrc.SourceKey {
				activeLabel = src.Label
				break
			}
		}
	}
	newSrc := gameSourceFromFields(g.ID, backup.StorageKind, ps.backendID, newRoot, newWebRoot, "", "", webPrefix, activeLabel)
	candidate := gameWithSource(g, newSrc)
	if check := a.checkGameStorage(ctx, candidate); !check.OK {
		_ = ps.deletePath(context.Background(), targetRel)
		msg := check.Error
		if msg == "" {
			msg = "回滚内容校验失败"
		}
		writeError(w, 400, "回滚内容校验失败："+msg)
		return
	}
	oldCacheKey := primaryCacheKeyForGame(g)
	if err := a.store.ApplyStorageLocationChanges([]GameStorageLocationUpdate{{
		GameID: g.ID, OldSourceKey: oldSrc.SourceKey, NewSource: newSrc,
	}}, nil); err != nil {
		_ = ps.deletePath(context.Background(), targetRel)
		writeError(w, 500, "保存存储切换失败")
		return
	}
	if a.primaryCache != nil {
		a.primaryCache.removeKey(oldCacheKey)
	}
	if oldRel != "" && oldRel != targetRel {
		if refs, refErr := a.primaryPathReferences(ps, oldRel, 0); refErr == nil && len(refs) == 0 {
			if delErr := ps.deletePath(ctx, oldRel); delErr != nil {
				log.Printf("delete rolled-back primary content %s failed: %v", oldRel, delErr)
			}
		}
	}
	a.clearGameCaches()
	updated, refreshErr := a.RefreshGame(g.ID)
	if refreshErr != nil {
		log.Printf("refresh rolled-back game #%d failed: %v", g.ID, refreshErr)
		updated, _ = a.store.GetGame(g.ID)
	}
	a.audit(r, &admin, "", "game_content_rollback", fmt.Sprintf("%s：回滚到内容备份 #%d（%s）", g.Name, backup.ID, shortHash(backup.File)))
	writeJSON(w, 200, map[string]any{"game": updated, "sources": a.mustGameSourceViews(updated)})
}
