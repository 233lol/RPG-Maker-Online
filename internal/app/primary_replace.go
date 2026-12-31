package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func (a *App) handleAdminReplaceGameContent(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	restoreEpoch := a.restoreEpoch.Load()
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	ps, err := a.resolvePrimaryStorage()
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	if _, ok := ps.storedRel(g.StorageKind, g.BackendID, g.RootPath); !ok {
		writeError(w, 400, "该游戏不在主存储后端上")
		return
	}
	if !a.checkDiskSpace(w, a.cfg.DataDir, requestContentLengthNeed(r)) {
		return
	}
	maxBytes := a.diskLimitedUploadBytes(a.cfg.DataDir, a.cfg.ArchiveUploadBytes())
	if maxBytes <= 0 {
		writeError(w, 507, "服务器磁盘空间不足，请清理空间后重试")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	tempRoot := a.archiveUploadTempRoot()
	if err := os.MkdirAll(tempRoot, 0o700); err != nil {
		writeError(w, 500, "创建上传临时目录失败")
		return
	}
	tmpDir, err := os.MkdirTemp(tempRoot, "replace-*")
	if err != nil {
		writeError(w, 500, "创建上传临时目录失败")
		return
	}
	defer os.RemoveAll(tmpDir)
	var tmpPath string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeError(w, 413, "上传文件过大")
			} else {
				writeError(w, 400, "读取上传文件失败")
			}
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		ext := archiveUploadExt(filepath.Base(strings.TrimSpace(part.FileName())))
		if ext == "" {
			part.Close()
			writeError(w, 400, "仅支持上传 zip、7z、tar 等游戏压缩包")
			return
		}
		tmpPath = filepath.Join(tmpDir, "upload"+ext)
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			part.Close()
			writeError(w, 500, "创建上传文件失败")
			return
		}
		n, copyErr := io.Copy(f, io.LimitReader(part, maxBytes+1))
		closeErr := f.Close()
		part.Close()
		if copyErr != nil {
			writeError(w, 500, "读取上传文件失败")
			return
		}
		if closeErr != nil {
			writeError(w, 500, "写入上传文件失败")
			return
		}
		if n > maxBytes {
			writeError(w, 413, "上传文件过大")
			return
		}
		break
	}
	if tmpPath == "" {
		writeError(w, 400, "请选择要上传的压缩包")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.LongOperationTimeout())
	defer cancel()
	outPath := filepath.Join(tmpDir, "new.rmopk")
	res, err := PackToFile(ctx, tmpPath, outPath, packBuildOptions{Write: packWriteOptions{Compress: "auto"}})
	if err != nil {
		if errors.Is(err, errPackNoGame) {
			writeError(w, 400, "上传的压缩包中未检测到 RPG Maker MV / MZ 游戏")
		} else {
			writeError(w, 400, "压缩包转换失败："+truncateUTF8(err.Error(), 200))
		}
		return
	}
	if res.Files == 0 {
		writeError(w, 400, "游戏目录中没有可打包的运行文件")
		return
	}
	if res.Engine != "" && g.Engine != "" && !strings.EqualFold(res.Engine, g.Engine) {
		writeError(w, 400, "上传的游戏引擎与当前游戏不一致")
		return
	}

	// Serialize filesystem/database mutations with database restore and re-check
	// that no restore happened while the archive was uploaded and converted.
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	if a.restoreEpoch.Load() != restoreEpoch {
		writeError(w, 409, "服务器数据已恢复，请重新发起操作")
		return
	}
	g, err = a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	ps, err = a.resolvePrimaryStorage()
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	oldRel, oldRelOK := ps.storedRel(g.StorageKind, g.BackendID, g.RootPath)
	if !oldRelOK {
		writeError(w, 400, "该游戏不在主存储后端上")
		return
	}

	targetRel, err := a.chooseReplaceTargetRel(ctx, ps, g, oldRel)
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	if err := a.deliverReplacePack(ctx, ps, outPath, targetRel); err != nil {
		writePrimaryStorageError(w, err)
		return
	}

	webPrefix := normalizeObjectPrefix(res.WebPrefix)
	var newRoot, newWebRoot string
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(targetRel)
		if err != nil {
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
	newSrc := gameSourceFromFields(g.ID, storageKindPack(), ps.backendID, newRoot, newWebRoot, "", "", webPrefix, activeLabel)
	candidate := gameWithSource(g, newSrc)
	if check := a.checkGameStorage(ctx, candidate); !check.OK {
		if targetRel != oldRel {
			_ = ps.deletePath(context.Background(), targetRel)
		}
		msg := check.Error
		if msg == "" {
			msg = "新内容校验失败"
		}
		writeError(w, 400, "新内容校验失败："+msg)
		return
	}
	a.backupReplacedArchive(g, oldRel)
	oldCacheKey := primaryCacheKeyForGame(g)
	if err := a.store.ApplyStorageLocationChanges([]GameStorageLocationUpdate{{
		GameID: g.ID, OldSourceKey: oldSrc.SourceKey, NewSource: newSrc,
	}}, nil); err != nil {
		if targetRel != oldRel {
			_ = ps.deletePath(context.Background(), targetRel)
		}
		writeError(w, 500, "保存存储切换失败")
		return
	}
	if a.primaryCache != nil {
		a.primaryCache.removeKey(oldCacheKey)
	}
	if oldRel != "" && oldRel != targetRel {
		if refs, refErr := a.primaryPathReferences(ps, oldRel, 0); refErr == nil && len(refs) == 0 {
			if delErr := ps.deletePath(ctx, oldRel); delErr != nil {
				log.Printf("delete replaced primary content %s failed: %v", oldRel, delErr)
			}
		}
	}
	a.clearGameCaches()
	updated, refreshErr := a.RefreshGame(g.ID)
	if refreshErr != nil {
		log.Printf("refresh replaced game #%d failed: %v", g.ID, refreshErr)
		updated, _ = a.store.GetGame(g.ID)
	}
	a.audit(r, &admin, "", "game_replace_content", fmt.Sprintf("%s：替换主存储内容 → %s", g.Name, targetRel))
	writeJSON(w, 200, map[string]any{"game": updated, "sources": a.mustGameSourceViews(updated)})
}

func (a *App) chooseReplaceTargetRel(ctx context.Context, ps *primaryStorage, g Game, oldRel string) (string, error) {
	// Never reuse the existing pack path: the old content must stay intact
	// until the new archive has been delivered, validated and committed to the
	// database. A fresh target also makes cleanup on failure a simple delete.
	if oldRel != "" && isArchiveStorageKind(g.StorageKind) && !strings.EqualFold(path.Ext(oldRel), ".rmopk") {
		cand := strings.TrimSuffix(oldRel, path.Ext(oldRel)) + ".rmopk"
		if cand != oldRel {
			exists, err := ps.exists(ctx, cand)
			if err != nil {
				return "", err
			}
			if !exists {
				return cand, nil
			}
		}
	}
	base := g.Key + ".rmopk"
	for i := 0; i < 8; i++ {
		cand := base
		if i > 0 {
			cand = g.Key + "-" + randomToken(4) + ".rmopk"
		}
		if cand == oldRel {
			continue
		}
		exists, err := ps.exists(ctx, cand)
		if err != nil {
			return "", err
		}
		if !exists {
			return cand, nil
		}
	}
	return "", errors.New("无法分配压缩包目标路径")
}

func (a *App) deliverReplacePack(ctx context.Context, ps *primaryStorage, localFile, targetRel string) error {
	f, err := os.Open(localFile)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("压缩包文件不存在或不是普通文件")
	}
	size := st.Size()
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(targetRel)
		if err != nil {
			return err
		}
		dir := filepath.Dir(abs)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		tmp, err := os.CreateTemp(dir, ".rmo-replace-*")
		if err != nil {
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		tmpName := tmp.Name()
		_, copyErr := io.Copy(tmp, f)
		closeErr := tmp.Close()
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr == nil {
			copyErr = os.Chmod(tmpName, 0o644)
		}
		if copyErr == nil {
			copyErr = os.Rename(tmpName, abs)
		}
		if copyErr != nil {
			_ = os.Remove(tmpName)
			return fmt.Errorf("%w: %v", errStorageUnavailable, copyErr)
		}
		return nil
	case storageBackendKindSMB:
		if parent := path.Dir(targetRel); parent != "." && parent != "/" && parent != "" {
			if err := ps.smb.svc.MkdirAll(ctx, parent); err != nil {
				return classifySMBError(err)
			}
		}
		tmpRel := targetRel + ".replace.tmp"
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := ps.smb.svc.Upload(ctx, tmpRel, f, size); err != nil {
			_ = ps.smb.svc.Remove(context.Background(), tmpRel)
			return classifySMBError(err)
		}
		if err := ps.smb.svc.Rename(ctx, tmpRel, targetRel); err != nil {
			_ = ps.smb.svc.Remove(context.Background(), tmpRel)
			return classifySMBError(err)
		}
		return nil
	case storageBackendKindRemote:
		client, root, err := ps.remoteClient()
		if err != nil {
			return err
		}
		tmpRel := targetRel + ".replace.tmp"
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if _, err := writeRemoteStream(ctx, client, root, tmpRel, f); err != nil {
			_ = client.Delete(context.Background(), root, tmpRel)
			return nodeStorageErr(err)
		}
		if err := client.Move(ctx, root, tmpRel, targetRel); err != nil {
			_ = client.Delete(context.Background(), root, tmpRel)
			return nodeStorageErr(err)
		}
		ps.remote.clearCaches()
		return nil
	default:
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		key := ps.s3FullKey(targetRel)
		if err := ps.s3.svc.Upload(ctx, ps.bucket, key, f, size); err != nil {
			return err
		}
		ps.s3.svc.invalidatePrefix(ps.bucket, key)
		return nil
	}
}
