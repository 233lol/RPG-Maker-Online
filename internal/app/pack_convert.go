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
	var req struct {
		Compress string `json:"compress"`
		ChunkKB  int    `json:"chunk_kb"`
		Level    int    `json:"level"`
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
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	kind := normalizeStorageKind(g.StorageKind)
	if kind == storageKindPack() {
		writeError(w, 409, "游戏已经是压缩包存储")
		return
	}
	var gfs gameFS
	var packTarget *s3Target
	var uploadBucket, uploadKey, targetRoot string
	switch kind {
	case storageKindTar(), storageKindZip(), storageKind7z():
		if isPackRootPath(g.RootPath) {
			target, resolveErr := a.resolveS3Target(g.BackendID)
			if resolveErr != nil {
				a.writeBackendResolveError(w, resolveErr)
				return
			}
			fs, err := a.gameStorageFor(g)
			if err != nil {
				writeError(w, 409, storageStatusMessage(err))
				return
			}
			gfs = fs
			bucket, _, ok := parseS3Ref(g.RootPath)
			if !ok || bucket == "" {
				writeError(w, 409, "无效的对象存储地址")
				return
			}
			if !strings.EqualFold(bucket, target.bucket) {
				writeError(w, 409, "无效的对象存储地址")
				return
			}
			packTarget = target
			uploadBucket = bucket
			uploadKey = joinGameRel(target.defaultPrefix, g.Key+".rmopk")
			targetRoot = canonicalS3Root(bucket, uploadKey)
		} else if isSMBRootPath(g.RootPath) {
			fs, err := a.gameStorageFor(g)
			if err != nil {
				writeError(w, 409, storageStatusMessage(err))
				return
			}
			gfs = fs
		} else if st, err := os.Stat(g.RootPath); err != nil || !st.Mode().IsRegular() {
			writeError(w, 409, "原游戏压缩包已不存在："+g.RootPath)
			return
		}
	case storageKindS3():
		target, resolveErr := a.resolveS3Target(g.BackendID)
		if resolveErr != nil {
			a.writeBackendResolveError(w, resolveErr)
			return
		}
		fs, err := a.gameStorageFor(g)
		if err != nil {
			writeError(w, 409, storageStatusMessage(err))
			return
		}
		gfs = fs
		bucket := strings.TrimSpace(g.S3Bucket)
		if bucket == "" {
			if b, _, ok := parseS3Ref(g.RootPath); ok {
				bucket = b
			}
		}
		if bucket == "" {
			bucket = target.bucket
		}
		packTarget = target
		uploadBucket = bucket
		uploadKey = joinGameRel(target.defaultPrefix, g.Key+".rmopk")
		targetRoot = canonicalS3Root(bucket, uploadKey)
	case storageKindSMB():
		fs, err := a.gameStorageFor(g)
		if err != nil {
			writeError(w, 409, storageStatusMessage(err))
			return
		}
		gfs = fs
	default:
		if !dirExists(g.RootPath) {
			writeError(w, 409, "游戏原目录不存在："+g.RootPath)
			return
		}
	}
	outPath := filepath.Join(a.cfg.packDir(), g.Key+".rmopk")
	displayPath := outPath
	if targetRoot != "" {
		displayPath = targetRoot
		if other, err := a.store.GetGameByRoot(targetRoot); err == nil && other.ID != g.ID {
			writeError(w, 409, "目标压缩包路径已被其他游戏占用："+targetRoot)
			return
		}
		if games, err := a.store.ListGames(true); err == nil {
			for _, other := range games {
				if other.ID == g.ID || normalizeStorageKind(other.StorageKind) != storageKindS3() || other.S3Bucket != uploadBucket ||
					(packTarget != nil && other.BackendID != packTarget.backendID) {
					continue
				}
				if s3PrefixesOverlap(uploadKey, normalizeObjectPrefix(other.S3Prefix)) {
					writeError(w, 409, "目标对象路径与其他游戏的对象前缀重叠："+targetRoot)
					return
				}
			}
		}
	} else if other, err := a.store.GetGameByRoot(outPath); err == nil && other.ID != g.ID {
		writeError(w, 409, "目标压缩包路径已被其他游戏占用："+outPath)
		return
	}
	a.packMu.Lock()
	if existing := a.packJobs[g.ID]; existing != nil {
		st := existing.snapshot().Status
		if st == "running" {
			a.packMu.Unlock()
			writeError(w, 409, "该游戏已有打包任务正在进行")
			return
		}
	}
	job := &packJob{p: PackJob{
		GameID: g.ID, GameName: g.Name, Status: "running",
		OutputPath: displayPath, StartedAt: now(),
	}}
	a.packJobs[g.ID] = job
	a.packMu.Unlock()
	adminCopy := admin
	ip := a.clientIP(r)
	go a.runPackJob(job, g, adminCopy, ip, outPath, gfs, packTarget, uploadBucket, uploadKey, targetRoot, packWriteOptions{
		Compress:  compress,
		ChunkSize: int64(req.ChunkKB) << 10,
		Level:     req.Level,
	})
	writeJSON(w, 202, map[string]any{"job": job.snapshot()})
}

func (a *App) runPackJob(job *packJob, g Game, admin User, ip, outPath string, gfs gameFS, target *s3Target, uploadBucket, uploadKey, targetRoot string, writeOpts packWriteOptions) {
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.longOperationTimeout())
	job.setCancel(cancel)
	defer cancel()
	fail := func(err error) {
		msg := truncateUTF8(err.Error(), 500)
		job.update(func(p *PackJob) {
			p.Status = "failed"
			p.Error = msg
			p.FinishedAt = now()
		})
		a.addPackJobHistory(job.snapshot())
		log.Printf("pack game %d (%s) failed: %v", g.ID, g.Name, err)
	}
	opts := packBuildOptions{
		Write:           writeOpts,
		Force:           true,
		PrefetchWorkers: a.cfg.packPrefetchWorkers(),
		PrefetchMaxFile: a.cfg.packPrefetchMaxFile(),
		Progress: func(files int, bytes int64) {
			job.update(func(p *PackJob) {
				p.ProcessedFiles = files
				p.ProcessedBytes = bytes
			})
		},
	}
	var res packBuildResult
	var err error
	if gfs != nil {
		res, err = PackGameFSToFile(ctx, gfs, outPath, opts)
	} else {
		res, err = PackToFile(ctx, g.RootPath, outPath, opts)
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			job.update(func(p *PackJob) {
				p.Status = "canceled"
				p.Error = "任务已取消"
				p.FinishedAt = now()
			})
			a.addPackJobHistory(job.snapshot())
			_ = os.Remove(outPath)
			log.Printf("pack game %d (%s) canceled", g.ID, g.Name)
			return
		}
		fail(fmt.Errorf("打包失败：%w", err))
		return
	}
	if res.Files == 0 {
		fail(errors.New("游戏目录中没有可打包的运行文件"))
		return
	}
	rootPath, webRoot := res.Output, res.WebRoot
	if uploadKey != "" {
		defer os.Remove(outPath)
		f, err := os.Open(outPath)
		if err != nil {
			fail(fmt.Errorf("读取本地压缩包失败：%w", err))
			return
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			f.Close()
			fail(errors.New("压缩包文件不存在或不是普通文件"))
			return
		}
		size := st.Size()
		uploadErr := target.svc.Upload(ctx, uploadBucket, uploadKey, f, size)
		f.Close()
		if uploadErr != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				job.update(func(p *PackJob) {
					p.Status = "canceled"
					p.Error = "任务已取消"
					p.FinishedAt = now()
				})
				a.addPackJobHistory(job.snapshot())
				return
			}
			fail(fmt.Errorf("上传压缩包 %s 失败：%w", uploadKey, uploadErr))
			return
		}
		verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
		meta, verifyErr := target.svc.HeadObject(verifyCtx, uploadBucket, uploadKey)
		if verifyErr == nil && meta.Size != size {
			verifyErr = fmt.Errorf("对象大小不一致（本地 %d，远端 %d）", size, meta.Size)
		}
		if verifyErr == nil {
			remoteIdx, idxErr := loadPackIndexUncached(verifyCtx, newS3PackSource(target.svc, uploadBucket, uploadKey))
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
		verifyCancel()
		if verifyErr != nil {
			fail(fmt.Errorf("核对已上传压缩包失败：%w", verifyErr))
			return
		}
		rootPath = targetRoot
		webRoot = packPathDisplay(targetRoot, res.WebPrefix)
		if err := a.store.SwitchGameStorageArchiveBackend(g.ID, target.backendID, storageKindPack(), rootPath, webRoot, res.WebPrefix); err != nil {
			fail(fmt.Errorf("保存存储切换失败：%w", err))
			return
		}
	} else if err := a.store.SwitchGameStoragePack(g.ID, rootPath, webRoot, res.WebPrefix); err != nil {
		fail(fmt.Errorf("保存存储切换失败：%w", err))
		return
	}
	a.clearGameCaches()
	job.update(func(p *PackJob) {
		p.Status = "done"
		p.TotalFiles = res.Files
		p.TotalBytes = res.TotalBytes
		p.StoredBytes = res.StoredBytes
		p.WebRoot = res.WebRoot
		p.FinishedAt = now()
	})
	a.addPackJobHistory(job.snapshot())
	detail := fmt.Sprintf("%s：打包 %d 个文件（%d 字节，包体 %d 字节）并切换到 %s",
		g.Name, res.Files, res.TotalBytes, res.StoredBytes, rootPath)
	a.store.AddAudit(&admin.ID, admin.Username, "game_pack", detail, ip)
	log.Printf("game %s (#%d) converted to pack: %s (%d files, %d bytes)", g.Name, g.ID, rootPath, res.Files, res.TotalBytes)
}
