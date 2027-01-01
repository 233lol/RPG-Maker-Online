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
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type PackJob struct {
	GameID         int64  `json:"game_id"`
	GameName       string `json:"game_name"`
	Status         string `json:"status"`
	OutputPath     string `json:"output_path"`
	ProcessedFiles int    `json:"processed_files"`
	ProcessedBytes int64  `json:"processed_bytes"`
	TotalFiles     int    `json:"total_files"`
	TotalBytes     int64  `json:"total_bytes"`
	StoredBytes    int64  `json:"stored_bytes"`
	WebRoot        string `json:"web_root,omitempty"`
	TransferMode   string `json:"transfer_mode,omitempty"`
	Rebuild        bool   `json:"rebuild,omitempty"`
	Error          string `json:"error,omitempty"`
	StartedAt      int64  `json:"started_at"`
	FinishedAt     int64  `json:"finished_at,omitempty"`
}

type packJob struct {
	mu     sync.Mutex
	p      PackJob
	cancel context.CancelFunc
}

func (j *packJob) setCancel(cancel context.CancelFunc) {
	j.mu.Lock()
	j.cancel = cancel
	j.mu.Unlock()
}

func (j *packJob) cancelJob() bool {
	j.mu.Lock()
	cancel := j.cancel
	j.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

const packJobRetention = time.Hour

// cleanupExpiredPackJobs removes finished pack jobs whose results are older
// than packJobRetention so completed job records do not accumulate forever.
func (a *App) cleanupExpiredPackJobs() {
	cutoff := now() - int64(packJobRetention.Seconds())
	a.packMu.Lock()
	for id, job := range a.packJobs {
		snap := job.snapshot()
		if snap.Status == "running" {
			continue
		}
		finished := snap.FinishedAt
		if finished == 0 {
			finished = snap.StartedAt
		}
		if finished < cutoff {
			delete(a.packJobs, id)
		}
	}
	kept := a.packJobHistory[:0]
	for _, snap := range a.packJobHistory {
		finished := snap.FinishedAt
		if finished == 0 {
			finished = snap.StartedAt
		}
		if finished >= cutoff {
			kept = append(kept, snap)
		}
	}
	a.packJobHistory = kept
	a.packMu.Unlock()
}

func (j *packJob) update(fn func(*PackJob)) {
	j.mu.Lock()
	fn(&j.p)
	j.mu.Unlock()
}

func (j *packJob) snapshot() PackJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.p
}

func (a *App) addPackJobHistory(p PackJob) {
	a.packMu.Lock()
	a.packJobHistory = append([]PackJob{p}, a.packJobHistory...)
	if len(a.packJobHistory) > 50 {
		a.packJobHistory = a.packJobHistory[:50]
	}
	a.packMu.Unlock()
}

func (a *App) recentPackJobs(limit int) []PackJob {
	a.packMu.Lock()
	defer a.packMu.Unlock()
	if limit <= 0 || limit > len(a.packJobHistory) {
		limit = len(a.packJobHistory)
	}
	out := make([]PackJob, limit)
	copy(out, a.packJobHistory[:limit])
	return out
}

func (a *App) getPackJob(gameID int64) (PackJob, bool) {
	a.packMu.Lock()
	job := a.packJobs[gameID]
	a.packMu.Unlock()
	if job == nil {
		return PackJob{}, false
	}
	return job.snapshot(), true
}

func (a *App) cancelPackJob(gameID int64) bool {
	a.packMu.Lock()
	job := a.packJobs[gameID]
	a.packMu.Unlock()
	if job == nil {
		return false
	}
	return job.cancelJob()
}

func (a *App) cancelPackJobAt(gameID, startedAt int64) bool {
	a.packMu.Lock()
	job := a.packJobs[gameID]
	a.packMu.Unlock()
	if job == nil {
		return false
	}
	snap := job.snapshot()
	if snap.Status != "running" || snap.StartedAt != startedAt {
		return false
	}
	return job.cancelJob()
}

// packDelivery describes where the freshly built .rmopk file is stored and how
// the game row is switched after the build succeeds. Sources are never
// modified or removed.
type packDelivery struct {
	kind        string // "local", "smb" or "s3"
	backendID   int64
	backendKind string
	backendName string

	localPath    string // local target path when kind == "local"
	smb          *smbTarget
	smbKey       string
	smbLocalTemp bool // build locally then upload instead of SMB random-write
	s3           *s3Target
	s3Bucket     string
	s3Key        string
	remote       *remoteTarget
	remoteRoot   string
	remoteKey    string

	rootPath    string
	displayPath string
}

// resolvePackDelivery picks the configured default storage backend when set,
// otherwise keeps the historical behavior (S3 sources stay in their S3
// backend, everything else is stored in the built-in local pack directory).
func (a *App) resolvePackDelivery(g Game) (*packDelivery, error) {
	rt, hasDefault, err := a.defaultStorageBackendRuntime()
	if err != nil {
		return nil, err
	}
	if hasDefault {
		if !rt.rec.Enabled {
			return nil, errStorageBackendDisabled
		}
		switch normalizeStorageBackendKind(rt.rec.Kind) {
		case storageBackendKindRemote:
			target, err := a.resolveRemoteTarget(rt.rec.ID)
			if err != nil {
				return nil, err
			}
			key := g.Key + ".rmopk"
			rootURL := canonicalRemoteRoot(target.backendID, key)
			return &packDelivery{
				kind: storageBackendKindRemote, backendID: target.backendID, backendKind: storageBackendKindRemote,
				backendName: target.backendName, remote: target, remoteRoot: target.rootName(), remoteKey: key,
				rootPath: rootURL, displayPath: rootURL,
			}, nil
		case storageBackendKindLocal:
			target, err := a.resolveLocalBackendTarget(rt.rec.ID)
			if err != nil {
				return nil, err
			}
			st, err := os.Stat(target.rootPath)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
			}
			if !st.IsDir() {
				return nil, fmt.Errorf("%w: 本地存储后端根目录不是目录", errStorageUnavailable)
			}
			localPath := filepath.Join(target.rootPath, g.Key+".rmopk")
			return &packDelivery{
				kind: storageBackendKindLocal, backendID: target.backendID, backendKind: storageBackendKindLocal,
				backendName: target.backendName, localPath: localPath, rootPath: localPath, displayPath: localPath,
			}, nil
		case storageBackendKindSMB:
			target, err := a.resolveSMBTarget(rt.rec.ID)
			if err != nil {
				return nil, err
			}
			key := g.Key + ".rmopk"
			rootURL := canonicalSMBRoot(target.backendID, key)
			return &packDelivery{
				kind: storageBackendKindSMB, backendID: target.backendID, backendKind: storageBackendKindSMB,
				backendName: target.backendName, smb: target, smbKey: key,
				smbLocalTemp: effectiveBackendBool(rt.cfg.PackLocalTemp, a.cfg.SMBPackLocalTemp),
				rootPath:     rootURL, displayPath: rootURL,
			}, nil
		case storageBackendKindS3:
			target, err := a.resolveS3Target(rt.rec.ID)
			if err != nil {
				return nil, err
			}
			key := joinGameRel(target.defaultPrefix, g.Key+".rmopk")
			rootURL := canonicalS3Root(target.bucket, key)
			return &packDelivery{
				kind: storageBackendKindS3, backendID: target.backendID, backendKind: storageBackendKindS3,
				backendName: target.backendName, s3: target, s3Bucket: target.bucket, s3Key: key,
				rootPath: rootURL, displayPath: rootURL,
			}, nil
		default:
			return nil, errStorageBackendNotFound
		}
	}
	kind := normalizeStorageKind(g.StorageKind)
	onS3 := kind == storageKindS3() || (isArchiveStorageKind(kind) && isPackRootPath(g.RootPath))
	if onS3 {
		target, err := a.resolveS3Target(g.BackendID)
		if err != nil {
			return nil, err
		}
		bucket := strings.TrimSpace(g.S3Bucket)
		if isArchiveStorageKind(kind) {
			if b, _, ok := parseS3Ref(g.RootPath); ok {
				bucket = b
			}
		}
		if bucket == "" {
			bucket = target.bucket
		}
		if !strings.EqualFold(bucket, target.bucket) {
			return nil, fmt.Errorf("%w: bucket mismatch", errStorageUnavailable)
		}
		key := joinGameRel(target.defaultPrefix, g.Key+".rmopk")
		rootURL := canonicalS3Root(bucket, key)
		return &packDelivery{
			kind: storageBackendKindS3, backendID: target.backendID, backendKind: storageBackendKindS3,
			backendName: target.backendName, s3: target, s3Bucket: bucket, s3Key: key,
			rootPath: rootURL, displayPath: rootURL,
		}, nil
	}
	localPath := filepath.Join(a.cfg.PackDirectory(), g.Key+".rmopk")
	return &packDelivery{
		kind: storageBackendKindLocal, backendName: "内置 pack 目录",
		localPath: localPath, rootPath: localPath, displayPath: localPath,
	}, nil
}

func (a *App) validatePackDelivery(g Game, d *packDelivery) error {
	if other, err := a.store.GetGameByRoot(d.rootPath); err == nil && other.ID != g.ID {
		return fmt.Errorf("目标压缩包路径已被其他游戏占用：%s", d.rootPath)
	}
	if d.kind != storageBackendKindS3 {
		return nil
	}
	games, err := a.store.ListGames(true)
	if err != nil {
		return err
	}
	for _, other := range games {
		if other.ID == g.ID || normalizeStorageKind(other.StorageKind) != storageKindS3() || other.BackendID != d.s3.backendID {
			continue
		}
		otherBucket := other.S3Bucket
		if otherBucket == "" {
			if b, _, ok := parseS3Ref(other.RootPath); ok {
				otherBucket = b
			}
		}
		if !strings.EqualFold(otherBucket, d.s3Bucket) {
			continue
		}
		if s3PrefixesOverlap(d.s3Key, normalizeObjectPrefix(other.S3Prefix)) {
			return fmt.Errorf("目标对象前缀与其他游戏的对象前缀重叠：%s", d.rootPath)
		}
	}
	return nil
}

func (a *App) writePackStartError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errObjectStorageNotConfigured), errors.Is(err, errStorageBackendNotFound),
		errors.Is(err, errStorageBackendDisabled):
		a.writeBackendResolveError(w, err)
	case isStorageUnavailable(err):
		writeError(w, 503, "无法访问该存储源")
	default:
		writeError(w, 400, err.Error())
	}
}

// resolvePackRebuildSource picks the source to repack an existing .rmopk game
// from. An explicit source_id is honored; otherwise the first non-active
// source is used, preferring non-pack sources (typically the retained local
// game folder that receives updates).
func (a *App) resolvePackRebuildSource(g Game, sourceID int64) (GameSource, error) {
	activeKey := gameSourceFromGame(g).SourceKey
	valid := func(src GameSource) error {
		if src.SourceKey == activeKey {
			return errors.New("请选择当前压缩包以外的存储源作为重新打包来源")
		}
		if normalizeStorageKind(src.StorageKind) == storageKindPack() &&
			strings.EqualFold(strings.TrimSpace(src.RootPath), strings.TrimSpace(g.RootPath)) {
			return errors.New("重新打包来源不能是当前压缩包本身")
		}
		return nil
	}
	if sourceID > 0 {
		src, err := a.store.GetGameSource(g.ID, sourceID)
		if err != nil {
			if errors.Is(err, errNotFound) {
				return GameSource{}, errors.New("存储源不存在")
			}
			return GameSource{}, errors.New("读取存储源失败")
		}
		if err := valid(src); err != nil {
			return GameSource{}, err
		}
		return src, nil
	}
	_ = a.store.EnsureGameSource(g)
	sources, err := a.store.ListGameSources(g.ID)
	if err != nil {
		return GameSource{}, errors.New("读取存储源失败")
	}
	var fallback *GameSource
	for i := range sources {
		src := sources[i]
		if valid(src) != nil {
			continue
		}
		if normalizeStorageKind(src.StorageKind) != storageKindPack() {
			return src, nil
		}
		if fallback == nil {
			fallback = &src
		}
	}
	if fallback != nil {
		return *fallback, nil
	}
	return GameSource{}, errors.New("没有可用于重新生成压缩包的存储源，请先添加存储源")
}

// existingPackDelivery builds a delivery target that overwrites the game's
// current .rmopk path instead of resolving the configured default backend.
func (a *App) existingPackDelivery(g Game) (*packDelivery, error) {
	root := strings.TrimSpace(g.RootPath)
	if root == "" {
		return nil, errors.New("当前压缩包路径为空")
	}
	if isPackRootPath(root) {
		bucket, key, ok := parseS3Ref(root)
		if !ok || key == "" {
			return nil, errors.New("对象存储压缩包地址无效")
		}
		target, err := a.resolveS3Target(g.BackendID)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(bucket, target.bucket) {
			return nil, fmt.Errorf("%w: bucket mismatch", errStorageUnavailable)
		}
		rootURL := canonicalS3Root(bucket, key)
		return &packDelivery{
			kind: storageBackendKindS3, backendID: target.backendID, backendKind: storageBackendKindS3,
			backendName: target.backendName, s3: target, s3Bucket: bucket, s3Key: key,
			rootPath: rootURL, displayPath: rootURL,
		}, nil
	}
	if isSMBRootPath(root) {
		refID, rel, ok := parseSMBRef(root)
		if !ok || rel == "" {
			return nil, errors.New("SMB 压缩包地址无效")
		}
		if g.BackendID > 0 && g.BackendID != refID {
			return nil, fmt.Errorf("%w: smb backend mismatch", errStorageUnavailable)
		}
		target, err := a.resolveSMBTarget(refID)
		if err != nil {
			return nil, err
		}
		smbLocalTemp := a.cfg.SMBPackLocalTemp
		if rt, ok := a.backendRuntimeByID(refID); ok {
			smbLocalTemp = effectiveBackendBool(rt.cfg.PackLocalTemp, a.cfg.SMBPackLocalTemp)
		}
		rootURL := canonicalSMBRoot(refID, rel)
		return &packDelivery{
			kind: storageBackendKindSMB, backendID: target.backendID, backendKind: storageBackendKindSMB,
			backendName: target.backendName, smb: target, smbKey: rel, smbLocalTemp: smbLocalTemp,
			rootPath: rootURL, displayPath: rootURL,
		}, nil
	}
	if isRemoteRootPath(root) {
		refID, rel, ok := parseRemoteRef(root)
		if !ok || rel == "" {
			return nil, errors.New("远程压缩包地址无效")
		}
		if g.BackendID > 0 && g.BackendID != refID {
			return nil, fmt.Errorf("%w: remote backend mismatch", errStorageUnavailable)
		}
		target, err := a.resolveRemoteTarget(refID)
		if err != nil {
			return nil, err
		}
		rootURL := canonicalRemoteRoot(refID, rel)
		return &packDelivery{
			kind: storageBackendKindRemote, backendID: target.backendID, backendKind: storageBackendKindRemote,
			backendName: target.backendName, remote: target, remoteRoot: target.rootName(), remoteKey: rel,
			rootPath: rootURL, displayPath: rootURL,
		}, nil
	}
	if g.BackendID > 0 {
		target, err := a.resolveLocalBackendTarget(g.BackendID)
		if err != nil {
			return nil, err
		}
		if _, ok := relativeWithinRoot(target.rootPath, root); !ok {
			return nil, errors.New("当前压缩包不在本地主存储后端根目录内")
		}
		return &packDelivery{
			kind: storageBackendKindLocal, backendID: target.backendID, backendKind: storageBackendKindLocal,
			backendName: target.backendName, localPath: root, rootPath: root, displayPath: root,
		}, nil
	}
	return &packDelivery{
		kind: storageBackendKindLocal, backendName: "内置 pack 目录",
		localPath: root, rootPath: root, displayPath: root,
	}, nil
}

// finishPackRebuild refreshes derived metadata and removes stale source rows
// left behind when the regenerated pack's web prefix changed.
func (a *App) finishPackRebuild(gameID int64) {
	current, err := a.store.GetGame(gameID)
	if err != nil {
		return
	}
	activeKey := gameSourceFromGame(current).SourceKey
	if sources, err := a.store.ListGameSources(gameID); err == nil {
		for _, src := range sources {
			if src.SourceKey == activeKey {
				continue
			}
			if normalizeStorageKind(src.StorageKind) == storageKindPack() &&
				strings.EqualFold(strings.TrimSpace(src.RootPath), strings.TrimSpace(current.RootPath)) {
				if err := a.store.DeleteGameSource(gameID, src.ID); err != nil {
					log.Printf("remove stale pack source #%d for game %d: %v", src.ID, gameID, err)
				}
			}
		}
	}
	if _, err := a.RefreshGame(gameID); err != nil {
		log.Printf("refresh regenerated game #%d failed: %v", gameID, err)
	}
	a.invalidateBootCache(0, gameID)
}

func (a *App) handleAdminPackGame(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	if r.Method == http.MethodGet {
		job, ok := a.getPackJob(id)
		if !ok {
			writeJSON(w, 200, map[string]any{"job": nil})
			return
		}
		writeJSON(w, 200, map[string]any{"job": job})
		return
	}
	if r.Method == http.MethodDelete {
		job, ok := a.getPackJob(id)
		if !ok {
			writeError(w, 404, "打包任务不存在")
			return
		}
		if job.Status != "running" {
			writeError(w, 409, "打包任务已结束")
			return
		}
		_ = a.cancelPackJob(id)
		writeJSON(w, 202, map[string]any{"job": job})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	restoreEpoch := a.restoreEpoch.Load()
	var req struct {
		Compress      string `json:"compress"`
		ChunkKB       int    `json:"chunk_kb"`
		Level         int    `json:"level"`
		DictLevel     int    `json:"dict_level"`
		MaxCompressMB int    `json:"max_compress_mb"`
		SourceID      int64  `json:"source_id"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, 400, "请求格式错误")
			return
		}
	}
	compress := normalizePackCompress(req.Compress)
	if compress == "" {
		writeError(w, 400, "不支持的压缩模式（可用 auto / none / all）")
		return
	}
	if req.ChunkKB < 0 || req.ChunkKB > 4096 || (req.ChunkKB > 0 && req.ChunkKB < 16) {
		writeError(w, 400, "分块大小无效（0 表示自动，或 16–4096 KiB）")
		return
	}
	if req.Level < 0 || req.Level > 22 {
		writeError(w, 400, "压缩级别无效（0 表示默认，或 1–22）")
		return
	}
	if req.DictLevel < 0 || req.DictLevel > 22 {
		writeError(w, 400, "字典训练级别无效（0 表示最快默认，或 1–22）")
		return
	}
	if req.MaxCompressMB < 0 || req.MaxCompressMB > maxPackCompressMB {
		writeError(w, 400, "最大压缩文件大小无效（0 表示默认，或 1–65536 MiB）")
		return
	}
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	kind := normalizeStorageKind(g.StorageKind)
	rebuilding := kind == storageKindPack()
	sourceGame := g
	if rebuilding {
		src, srcErr := a.resolvePackRebuildSource(g, req.SourceID)
		if srcErr != nil {
			writeError(w, 409, srcErr.Error())
			return
		}
		sourceGame = gameWithSource(g, src)
	}
	sourceKind := normalizeStorageKind(sourceGame.StorageKind)

	sourceIsLocalDir := sourceKind == storageKindLocal()
	var gfs gameFS
	if sourceIsLocalDir {
		if !dirExists(sourceGame.RootPath) {
			if sourceGame.BackendID > 0 || isSMBLocalPath(sourceGame.RootPath) {
				writeError(w, 503, "无法访问该存储源")
			} else {
				writeError(w, 409, "游戏原目录不存在："+sourceGame.RootPath)
			}
			return
		}
	} else {
		if isArchiveStorageKind(sourceKind) && !isPackRootPath(sourceGame.RootPath) && !isSMBRootPath(sourceGame.RootPath) && !isRemoteRootPath(sourceGame.RootPath) {
			if st, statErr := os.Stat(sourceGame.RootPath); statErr != nil || !st.Mode().IsRegular() {
				writeError(w, 409, "原游戏压缩包已不存在："+sourceGame.RootPath)
				return
			}
		}
		fs, storageErr := a.gameStorageFor(sourceGame)
		if storageErr != nil {
			if isStorageUnavailable(storageErr) {
				a.writePackStartError(w, storageErr)
			} else {
				writeError(w, 409, storageStatusMessage(storageErr))
			}
			return
		}
		gfs = fs
	}

	var delivery *packDelivery
	if rebuilding {
		delivery, err = a.existingPackDelivery(g)
	} else {
		delivery, err = a.resolvePackDelivery(g)
	}
	if err != nil {
		a.writePackStartError(w, err)
		return
	}
	if err := a.validatePackDelivery(g, delivery); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	var remoteSrc *remoteTarget
	var remoteClient nodeClient
	var remoteRoot, remoteRel string
	remoteSource := sourceKind == storageKindRemote()
	if remoteSource {
		target, root, rel, refErr := a.remoteRefForGame(sourceGame)
		if refErr != nil {
			a.writePackStartError(w, refErr)
			return
		}
		client, clientErr := target.client(a)
		if clientErr != nil {
			a.writePackStartError(w, clientErr)
			return
		}
		remoteSrc, remoteClient, remoteRoot, remoteRel = target, client, root, rel
	}
	buildPath := filepath.Join(a.cfg.PackDirectory(), g.Key+".rmopk")
	if delivery.kind == storageBackendKindLocal {
		buildPath = delivery.localPath
	}
	if delivery.kind == storageBackendKindLocal {
		if other, err := a.store.GetGameByRoot(delivery.rootPath); err == nil && other.ID != g.ID {
			writeError(w, 409, "目标压缩包路径已被其他游戏占用："+delivery.rootPath)
			return
		}
	}
	if !remoteSource || delivery.kind == storageBackendKindLocal {
		if err := a.ensureDiskSpaceAt(filepath.Dir(buildPath), 0); err != nil {
			writeError(w, 507, "服务器磁盘空间不足，请清理空间后重试")
			return
		}
	}

	a.maintenanceMu.Lock()
	if a.restoreEpoch.Load() != restoreEpoch {
		a.maintenanceMu.Unlock()
		writeError(w, 409, "服务器数据已恢复，请重新发起操作")
		return
	}
	a.packMu.Lock()
	if existing := a.packJobs[g.ID]; existing != nil {
		st := existing.snapshot().Status
		if st == "running" {
			a.packMu.Unlock()
			a.maintenanceMu.Unlock()
			writeError(w, 409, "该游戏已有打包任务正在进行")
			return
		}
	}
	job := &packJob{p: PackJob{
		GameID: g.ID, GameName: g.Name, Status: "running",
		OutputPath: delivery.displayPath, Rebuild: rebuilding, StartedAt: now(),
	}}
	a.packJobs[g.ID] = job
	a.packMu.Unlock()
	adminCopy := admin
	ip := a.clientIP(r)
	reqOpts := packWriteOptions{
		Compress:         compress,
		ChunkSize:        int64(req.ChunkKB) << 10,
		Level:            req.Level,
		DictLevel:        req.DictLevel,
		MaxCompressBytes: resolvePackMaxCompressBytes(a.cfg, req.MaxCompressMB),
		NoSync:           a.cfg.PackNoSync,
	}
	chunkKB := req.ChunkKB
	if remoteSource {
		a.startBackgroundJob(func() {
			a.runRemotePackJob(job, sourceGame, adminCopy, ip, buildPath, remoteSrc, remoteClient, remoteRoot, remoteRel, delivery, reqOpts, chunkKB)
		})
	} else {
		a.startBackgroundJob(func() {
			a.runPackJob(job, sourceGame, adminCopy, ip, buildPath, gfs, sourceIsLocalDir, delivery, reqOpts)
		})
	}
	a.maintenanceMu.Unlock()
	writeJSON(w, 202, map[string]any{"job": job.snapshot()})
}

// s3ArchiveDirectForGame returns the effective direct-archive-conversion
// setting for the source game's S3 backend, falling back to the global default.
func (a *App) s3ArchiveDirectForGame(g Game) bool {
	if g.BackendID > 0 {
		if rt, ok := a.backendRuntimeByID(g.BackendID); ok && normalizeStorageKind(rt.rec.Kind) == storageBackendKindS3 {
			return effectiveBackendBool(rt.cfg.ArchiveDirect, a.cfg.S3ArchiveDirect)
		}
	}
	return a.cfg.S3ArchiveDirect
}

func (a *App) runPackJob(job *packJob, g Game, admin User, ip, buildPath string, gfs gameFS, sourceIsLocalDir bool, delivery *packDelivery, writeOpts packWriteOptions) {
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.LongOperationTimeout())
	job.setCancel(cancel)
	defer cancel()
	smbLocalTemp := delivery.kind == storageBackendKindSMB && delivery.smbLocalTemp
	if delivery.kind != storageBackendKindLocal && (delivery.kind != storageBackendKindSMB || smbLocalTemp) {
		defer os.Remove(buildPath)
	}
	var target *packOutputTarget
	if delivery.kind == storageBackendKindSMB {
		if err := os.MkdirAll(filepath.Dir(buildPath), 0o755); err != nil {
			msg := "创建临时目录失败：" + err.Error()
			job.update(func(p *PackJob) {
				p.Status = "failed"
				p.Error = msg
				p.FinishedAt = now()
			})
			a.addPackJobHistory(job.snapshot())
			log.Printf("pack game %d (%s) failed: %s", g.ID, g.Name, msg)
			return
		}
		if !smbLocalTemp {
			target = a.newSMBPackOutputTarget(ctx, delivery)
			defer target.Abort()
		}
	}
	markCanceled := func() {
		job.update(func(p *PackJob) {
			p.Status = "canceled"
			p.Error = "任务已取消"
			p.FinishedAt = now()
		})
		a.addPackJobHistory(job.snapshot())
		log.Printf("pack game %d (%s) canceled", g.ID, g.Name)
	}
	fail := func(err error) {
		if errors.Is(ctx.Err(), context.Canceled) {
			markCanceled()
			return
		}
		msg := truncateUTF8(err.Error(), 500)
		job.update(func(p *PackJob) {
			p.Status = "failed"
			p.Error = msg
			p.FinishedAt = now()
		})
		a.addPackJobHistory(job.snapshot())
		log.Printf("pack game %d (%s) failed: %v", g.ID, g.Name, err)
	}
	progress := newPackProgressBatcher(func(files int, bytes int64) {
		job.update(func(p *PackJob) {
			p.ProcessedFiles = files
			p.ProcessedBytes = bytes
		})
	}, packProgressBatchInterval, packProgressBatchFiles)
	defer progress.Flush()
	opts := packBuildOptions{
		Write:           writeOpts,
		Force:           true,
		PrefetchWorkers: a.cfg.EffectivePackPrefetchWorkers(),
		PrefetchMaxFile: a.cfg.PackPrefetchMaxFile(),
		ArchiveDirect:   a.s3ArchiveDirectForGame(g),
		Target:          target,
		Progress:        progress.Report,
	}
	var res packBuildResult
	var err error
	if sourceIsLocalDir {
		res, err = PackToFile(ctx, g.RootPath, buildPath, opts)
	} else {
		res, err = PackGameFSToFile(ctx, gfs, buildPath, opts)
	}
	progress.Flush()
	if err != nil {
		markCanceledIf(ctx, markCanceled)
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		fail(fmt.Errorf("打包失败：%w", err))
		return
	}
	if res.Files == 0 {
		fail(errors.New("游戏目录中没有可打包的运行文件"))
		return
	}

	switch delivery.kind {
	case storageBackendKindSMB:
		var deliverErr error
		if smbLocalTemp {
			deliverErr = a.deliverPackToSMB(ctx, g, delivery, buildPath, res)
		} else {
			// completePackBuild already validated the SMB staging file index and
			// game metadata before the atomic rename; avoid re-reading it.
			deliverErr = a.switchSMBPackStorage(g, delivery, res.WebPrefix)
		}
		if deliverErr != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				markCanceled()
				return
			}
			fail(deliverErr)
			return
		}
	case storageBackendKindS3:
		if err := a.deliverPackToS3(ctx, g, delivery, buildPath, res); err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				markCanceled()
				return
			}
			fail(err)
			return
		}
	case storageBackendKindRemote:
		if err := a.deliverPackToRemote(ctx, g, delivery, buildPath, res); err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				markCanceled()
				return
			}
			fail(err)
			return
		}
	default:
		webRoot := res.WebRoot
		if err := a.store.SwitchGameStorageArchiveBackend(g.ID, delivery.backendID, storageKindPack(), delivery.localPath, webRoot, res.WebPrefix); err != nil {
			fail(fmt.Errorf("保存存储切换失败：%w", err))
			return
		}
	}
	a.clearGameCaches()
	rebuild := job.snapshot().Rebuild
	if rebuild {
		a.finishPackRebuild(g.ID)
	}
	job.update(func(p *PackJob) {
		p.Status = "done"
		p.TotalFiles = res.Files
		p.TotalBytes = res.TotalBytes
		p.StoredBytes = res.StoredBytes
		p.WebRoot = res.WebRoot
		p.FinishedAt = now()
	})
	a.addPackJobHistory(job.snapshot())
	if rebuild {
		detail := fmt.Sprintf("%s：重新生成压缩包 %d 个文件（%d 字节，包体 %d 字节）→ %s",
			g.Name, res.Files, res.TotalBytes, res.StoredBytes, delivery.rootPath)
		a.store.AddAudit(&admin.ID, admin.Username, "game_pack_rebuild", detail, ip)
		log.Printf("game %s (#%d) regenerated pack: %s (%d files, %d bytes)", g.Name, g.ID, delivery.rootPath, res.Files, res.TotalBytes)
		return
	}
	detail := fmt.Sprintf("%s：打包 %d 个文件（%d 字节，包体 %d 字节）并切换到 %s",
		g.Name, res.Files, res.TotalBytes, res.StoredBytes, delivery.rootPath)
	a.store.AddAudit(&admin.ID, admin.Username, "game_pack", detail, ip)
	log.Printf("game %s (#%d) converted to pack: %s (%d files, %d bytes)", g.Name, g.ID, delivery.rootPath, res.Files, res.TotalBytes)
}

func markCanceledIf(ctx context.Context, markCanceled func()) {
	if errors.Is(ctx.Err(), context.Canceled) {
		markCanceled()
	}
}

func (a *App) deliverPackToS3(ctx context.Context, g Game, d *packDelivery, localPath string, res packBuildResult) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("读取本地压缩包失败：%w", err)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return errors.New("压缩包文件不存在或不是普通文件")
	}
	size := st.Size()
	uploadErr := d.s3.svc.Upload(ctx, d.s3Bucket, d.s3Key, f, size)
	f.Close()
	if uploadErr != nil {
		return fmt.Errorf("上传压缩包 %s 失败：%w", d.s3Key, uploadErr)
	}
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer verifyCancel()
	meta, verifyErr := d.s3.svc.HeadObject(verifyCtx, d.s3Bucket, d.s3Key)
	if verifyErr == nil && meta.Size != size {
		verifyErr = fmt.Errorf("对象大小不一致（本地 %d，远端 %d）", size, meta.Size)
	}
	if verifyErr == nil {
		remoteIdx, idxErr := loadPackIndexUncached(verifyCtx, newS3PackSource(d.s3.svc, d.s3Bucket, d.s3Key))
		if idxErr != nil {
			verifyErr = idxErr
		} else if len(remoteIdx.Entries) != res.Files {
			verifyErr = fmt.Errorf("远端条目数不一致（本地 %d，远端 %d）", res.Files, len(remoteIdx.Entries))
		} else {
			var remoteTotal int64
			for i := range remoteIdx.Entries {
				remoteTotal += remoteIdx.Entries[i].Size
			}
			if remoteTotal != res.TotalBytes {
				verifyErr = fmt.Errorf("远端总大小不一致（本地 %d，远端 %d）", res.TotalBytes, remoteTotal)
			}
		}
	}
	if verifyErr != nil {
		return fmt.Errorf("核对已上传压缩包失败：%w", verifyErr)
	}
	webRoot := packPathDisplay(d.rootPath, res.WebPrefix)
	if err := a.store.SwitchGameStorageArchiveBackend(g.ID, d.s3.backendID, storageKindPack(), d.rootPath, webRoot, res.WebPrefix); err != nil {
		return fmt.Errorf("保存存储切换失败：%w", err)
	}
	return nil
}

func (a *App) deliverPackToSMB(ctx context.Context, g Game, d *packDelivery, localPath string, res packBuildResult) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("读取本地压缩包失败：%w", err)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return errors.New("压缩包文件不存在或不是普通文件")
	}
	size := st.Size()
	uploadErr := d.smb.svc.Upload(ctx, d.smbKey, f, size)
	f.Close()
	if uploadErr != nil {
		return fmt.Errorf("上传压缩包 %s 失败：%w", d.smbKey, uploadErr)
	}
	return a.finishSMBPackDelivery(ctx, g, d, res, size)
}

// deliverPackToRemote uploads a locally built .rmopk to a storage node's
// staging path, verifies its index, then atomically renames it into place.
func (a *App) deliverPackToRemote(ctx context.Context, g Game, d *packDelivery, localPath string, res packBuildResult) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("读取本地压缩包失败：%w", err)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return errors.New("压缩包文件不存在或不是普通文件")
	}
	size := st.Size()
	client, err := d.remote.client(a)
	if err != nil {
		f.Close()
		return err
	}
	root := d.remote.rootName()
	tmpKey := d.remoteKey + ".tmp"
	cleanup := func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = client.Delete(rmCtx, root, tmpKey)
	}
	written, uploadErr := writeRemoteStream(ctx, client, root, tmpKey, f)
	f.Close()
	if uploadErr != nil {
		cleanup()
		return fmt.Errorf("上传压缩包到存储节点 %s 失败：%w", d.remote.cfg.NodeID, nodeStorageErr(uploadErr))
	}
	if written != size {
		cleanup()
		return fmt.Errorf("上传压缩包到存储节点大小不一致（本地 %d，远端 %d）", size, written)
	}
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer verifyCancel()
	src := newRemotePackSource(d.remote, client, root, tmpKey)
	idx, verifyErr := loadPackIndexUncached(verifyCtx, src)
	if verifyErr != nil {
		cleanup()
		return fmt.Errorf("核对上传压缩包失败：%w", verifyErr)
	}
	if len(idx.Entries) != res.Files {
		cleanup()
		return fmt.Errorf("核对上传压缩包失败：远端条目数不一致（本地 %d，远端 %d）", res.Files, len(idx.Entries))
	}
	var remoteTotal int64
	for i := range idx.Entries {
		remoteTotal += idx.Entries[i].Size
	}
	if remoteTotal != res.TotalBytes {
		cleanup()
		return fmt.Errorf("核对上传压缩包失败：远端总大小不一致（本地 %d，远端 %d）", res.TotalBytes, remoteTotal)
	}
	pfs := newPackGameFS(src, a.packCache, "", int64(localPackCacheFileLimit))
	pfs.loadIndexFunc = func(context.Context) (*packIndex, error) { return idx, nil }
	if _, ok := detectGameFS(ctx, pfs, path.Base(d.remoteKey)); !ok {
		cleanup()
		return errors.New("核对上传压缩包失败：上传的文件不是可识别的游戏压缩包")
	}
	if err := client.Move(verifyCtx, root, tmpKey, d.remoteKey); err != nil {
		cleanup()
		return fmt.Errorf("提交压缩包到存储节点失败：%w", nodeStorageErr(err))
	}
	d.remote.clearCaches()
	webRoot := packPathDisplay(d.rootPath, res.WebPrefix)
	if err := a.store.SwitchGameStorageArchiveBackend(g.ID, d.backendID, storageKindPack(), d.rootPath, webRoot, res.WebPrefix); err != nil {
		return fmt.Errorf("保存存储切换失败：%w", err)
	}
	return nil
}

func (a *App) verifySMBPackDelivery(ctx context.Context, d *packDelivery, res packBuildResult, expectedSize int64) error {
	info, err := d.smb.svc.Stat(ctx, d.smbKey)
	if err != nil {
		return fmt.Errorf("核对上传压缩包失败：%w", err)
	}
	if expectedSize > 0 && info.Size != expectedSize {
		return fmt.Errorf("核对上传压缩包失败：压缩包大小不一致（本地 %d，远端 %d）", expectedSize, info.Size)
	}
	src := newSMBPackSource(d.smb.svc, d.smbKey)
	remoteIdx, err := loadPackIndexUncached(ctx, src)
	if err != nil {
		return fmt.Errorf("核对上传压缩包失败：%w", err)
	}
	if len(remoteIdx.Entries) != res.Files {
		return fmt.Errorf("核对上传压缩包失败：远端条目数不一致（本地 %d，远端 %d）", res.Files, len(remoteIdx.Entries))
	}
	var remoteTotal int64
	for i := range remoteIdx.Entries {
		remoteTotal += remoteIdx.Entries[i].Size
	}
	if remoteTotal != res.TotalBytes {
		return fmt.Errorf("核对上传压缩包失败：远端总大小不一致（本地 %d，远端 %d）", res.TotalBytes, remoteTotal)
	}
	pfs := newPackGameFS(src, a.packCache, "", int64(localPackCacheFileLimit))
	pfs.loadIndexFunc = func(context.Context) (*packIndex, error) { return remoteIdx, nil }
	if _, ok := detectGameFS(ctx, pfs, path.Base(d.smbKey)); !ok {
		return errors.New("核对上传压缩包失败：上传的文件不是可识别的游戏压缩包")
	}
	return nil
}

func (a *App) switchSMBPackStorage(g Game, d *packDelivery, webPrefix string) error {
	webRoot := packPathDisplay(d.rootPath, webPrefix)
	if err := a.store.SwitchGameStorageArchiveBackend(g.ID, d.smb.backendID, storageKindPack(), d.rootPath, webRoot, webPrefix); err != nil {
		return fmt.Errorf("保存存储切换失败：%w", err)
	}
	return nil
}

func (a *App) finishSMBPackDelivery(ctx context.Context, g Game, d *packDelivery, res packBuildResult, expectedSize int64) error {
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer verifyCancel()
	if err := a.verifySMBPackDelivery(verifyCtx, d, res, expectedSize); err != nil {
		return err
	}
	return a.switchSMBPackStorage(g, d, res.WebPrefix)
}

// newSMBPackOutputTarget writes the .rmopk directly into an SMB staging file
// and atomically renames it over the final object after verification, so no
// local temporary pack file is created.
func (a *App) newSMBPackOutputTarget(ctx context.Context, d *packDelivery) *packOutputTarget {
	// Deterministic staging name so a temp file left by a crashed previous
	// conversion is overwritten/cleaned by the next attempt instead of piling up.
	tmpKey := d.smbKey + ".tmp"
	aborted := false
	abort := func() {
		if aborted {
			return
		}
		aborted = true
		rmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := d.smb.svc.Remove(rmCtx, tmpKey); err != nil {
			log.Printf("remove SMB pack temp %s failed: %v", tmpKey, err)
		}
	}
	return &packOutputTarget{
		Output: d.rootPath,
		OpenWriter: func(opts packWriteOptions) (*packWriter, error) {
			f, err := d.smb.svc.OpenOutput(ctx, tmpKey)
			if err != nil {
				return nil, err
			}
			w, err := newPackWriterToFile(f, opts)
			if err != nil {
				_ = f.Close()
				abort()
				return nil, err
			}
			return w, nil
		},
		Validate: func(vctx context.Context) (packSource, *packIndex, error) {
			src := newSMBPackSource(d.smb.svc, tmpKey)
			idx, err := loadPackIndexUncached(vctx, src)
			if err != nil {
				return nil, nil, err
			}
			return src, idx, nil
		},
		Commit: func(cctx context.Context) error {
			if err := d.smb.svc.Rename(cctx, tmpKey, d.smbKey); err != nil {
				return fmt.Errorf("提交压缩包到 SMB 失败：%w", err)
			}
			aborted = true
			return nil
		},
		Abort: abort,
	}
}
