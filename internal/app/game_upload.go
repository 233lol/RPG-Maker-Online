package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"strings"
	"sync"
	"time"
)

// defaultMaxArchiveUploadBytes caps the compressed archive size accepted from
// the admin web upload.
const defaultMaxArchiveUploadBytes int64 = config.DefaultMaxArchiveUploadBytes

const (
	archiveUploadJobRetention = time.Hour
	archiveUploadTempTTL      = 24 * time.Hour
)

var archiveUploadExts = []string{".zip", ".7z", ".tar", ".tar.gz", ".tgz", ".tar.zst", ".tzst", ".tar.bz2", ".tbz2"}

func archiveUploadExt(filename string) string {
	low := strings.ToLower(strings.TrimSpace(filename))
	for _, ext := range archiveUploadExts {
		if strings.HasSuffix(low, ext) {
			return ext
		}
	}
	return ""
}

// ArchiveUploadJob reports the progress of an uploaded archive being converted
// into a .rmopk pack and registered as a game.
type ArchiveUploadJob struct {
	ID             string `json:"id"`
	Filename       string `json:"filename"`
	Status         string `json:"status"` // converting | done | failed
	ProcessedFiles int    `json:"processed_files"`
	ProcessedBytes int64  `json:"processed_bytes"`
	TotalFiles     int    `json:"total_files"`
	TotalBytes     int64  `json:"total_bytes"`
	StoredBytes    int64  `json:"stored_bytes"`
	GameID         int64  `json:"game_id,omitempty"`
	GameName       string `json:"game_name,omitempty"`
	Error          string `json:"error,omitempty"`
	StartedAt      int64  `json:"started_at"`
	FinishedAt     int64  `json:"finished_at,omitempty"`
}

type archiveUploadJob struct {
	mu     sync.Mutex
	p      ArchiveUploadJob
	tmpDir string
	cancel context.CancelFunc
}

func (j *archiveUploadJob) setCancel(cancel context.CancelFunc) {
	j.mu.Lock()
	j.cancel = cancel
	j.mu.Unlock()
}

func (j *archiveUploadJob) cancelJob() bool {
	j.mu.Lock()
	cancel := j.cancel
	j.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (a *App) archiveUploadTempRoot() string {
	return filepath.Join(a.cfg.DataDir, "archive-uploads")
}

// cleanupArchiveUploadTemps removes leftover temporary upload directories.
// When all is true every inactive directory is removed (startup cleanup);
// otherwise only directories older than archiveUploadTempTTL are removed.
func (a *App) cleanupArchiveUploadTemps(all bool) {
	root := a.archiveUploadTempRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	a.archiveUploadMu.Lock()
	active := map[string]bool{}
	for _, job := range a.archiveUploadJobs {
		if job.p.Status == "converting" && job.tmpDir != "" {
			active[job.tmpDir] = true
		}
	}
	for _, session := range a.archiveUploadSessions {
		if session.tmpDir != "" {
			active[session.tmpDir] = true
		}
	}
	a.archiveUploadMu.Unlock()
	cutoff := time.Now().Add(-archiveUploadTempTTL)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		full := filepath.Join(root, e.Name())
		if active[full] {
			continue
		}
		if !all {
			info, err := e.Info()
			if err != nil || !info.ModTime().Before(cutoff) {
				continue
			}
		}
		_ = os.RemoveAll(full)
	}
}

func (j *archiveUploadJob) update(fn func(*ArchiveUploadJob)) {
	j.mu.Lock()
	fn(&j.p)
	j.mu.Unlock()
}

func (j *archiveUploadJob) snapshot() ArchiveUploadJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.p
}

func (a *App) getArchiveUploadJob(id string) (ArchiveUploadJob, bool) {
	a.archiveUploadMu.Lock()
	job := a.archiveUploadJobs[id]
	a.archiveUploadMu.Unlock()
	if job == nil {
		return ArchiveUploadJob{}, false
	}
	return job.snapshot(), true
}

// cleanupExpiredArchiveUploadJobs drops finished upload jobs after the
// retention window so job records do not accumulate forever.
func (a *App) cleanupExpiredArchiveUploadJobs() {
	cutoff := now() - int64(archiveUploadJobRetention.Seconds())
	a.archiveUploadMu.Lock()
	for id, job := range a.archiveUploadJobs {
		snap := job.snapshot()
		if snap.Status == "converting" {
			continue
		}
		finished := snap.FinishedAt
		if finished == 0 {
			finished = snap.StartedAt
		}
		if finished < cutoff {
			delete(a.archiveUploadJobs, id)
		}
	}
	a.archiveUploadMu.Unlock()
}

func (a *App) newArchiveOutPath() string {
	for i := 0; i < 8; i++ {
		cand := filepath.Join(a.cfg.PackDirectory(), randomGameKey()+".rmopk")
		if _, err := os.Stat(cand); err == nil {
			continue
		}
		if _, err := a.store.GetGameByRoot(cand); err == nil {
			continue
		}
		return cand
	}
	return ""
}

func (a *App) handleAdminUploadGameArchive(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	restoreEpoch := a.restoreEpoch.Load()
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
	tmpDir, err := os.MkdirTemp(tempRoot, "job-*")
	if err != nil {
		writeError(w, 500, "创建上传临时目录失败")
		return
	}
	keepTmpDir := false
	defer func() {
		if !keepTmpDir {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	var tmpPath, filename string
	var written int64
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
		filename = filepath.Base(strings.TrimSpace(part.FileName()))
		ext := archiveUploadExt(filename)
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
		written = n
		if copyErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(copyErr, &maxErr) {
				writeError(w, 413, "上传文件过大")
			} else {
				writeError(w, 400, "读取上传文件失败")
			}
			return
		}
		if n > maxBytes {
			writeError(w, 413, "上传文件过大")
			return
		}
		if closeErr != nil {
			writeError(w, 500, "写入上传文件失败")
			return
		}
		break
	}
	if tmpPath == "" {
		writeError(w, 400, "请选择要上传的压缩包")
		return
	}

	a.maintenanceMu.Lock()
	if a.restoreEpoch.Load() != restoreEpoch {
		a.maintenanceMu.Unlock()
		writeError(w, 409, "服务器数据已恢复，请重新发起操作")
		return
	}
	outPath := a.newArchiveOutPath()
	if outPath == "" {
		a.maintenanceMu.Unlock()
		writeError(w, 500, "无法分配压缩包路径")
		return
	}
	job := &archiveUploadJob{
		tmpDir: tmpDir,
		p: ArchiveUploadJob{
			ID:        randomToken(16),
			Filename:  filename,
			Status:    "converting",
			StartedAt: now(),
		},
	}
	a.archiveUploadMu.Lock()
	if a.archiveUploadJobs == nil {
		a.archiveUploadJobs = map[string]*archiveUploadJob{}
	}
	a.archiveUploadJobs[job.p.ID] = job
	a.archiveUploadMu.Unlock()
	keepTmpDir = true
	adminCopy := admin
	ip := a.clientIP(r)
	a.startBackgroundJob(func() {
		a.runArchiveUploadJob(job, tmpDir, tmpPath, filename, outPath, written, adminCopy, ip)
	})
	a.maintenanceMu.Unlock()
	writeJSON(w, 202, map[string]any{"job": job.snapshot()})
}

func (a *App) recordArchiveUploadHistory(p ArchiveUploadJob) {
	a.archiveUploadMu.Lock()
	a.archiveUploadHistory = append([]ArchiveUploadJob{p}, a.archiveUploadHistory...)
	if len(a.archiveUploadHistory) > 50 {
		a.archiveUploadHistory = a.archiveUploadHistory[:50]
	}
	a.archiveUploadMu.Unlock()
}

func (a *App) recentArchiveUploadJobs(limit int) []ArchiveUploadJob {
	a.archiveUploadMu.Lock()
	defer a.archiveUploadMu.Unlock()
	if limit <= 0 || limit > len(a.archiveUploadHistory) {
		limit = len(a.archiveUploadHistory)
	}
	out := make([]ArchiveUploadJob, limit)
	copy(out, a.archiveUploadHistory[:limit])
	return out
}

func (a *App) cancelArchiveUploadJob(id string) bool {
	a.archiveUploadMu.Lock()
	job := a.archiveUploadJobs[id]
	a.archiveUploadMu.Unlock()
	if job == nil {
		return false
	}
	return job.cancelJob()
}

func (a *App) runArchiveUploadJob(job *archiveUploadJob, tmpDir, tmpPath, filename, outPath string, uploadedBytes int64, admin User, ip string) {
	defer os.RemoveAll(tmpDir)
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.LongOperationTimeout())
	job.setCancel(cancel)
	defer cancel()
	fail := func(err error) {
		_ = os.Remove(outPath)
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			job.update(func(p *ArchiveUploadJob) {
				p.Status = "canceled"
				p.Error = "任务已取消"
				p.FinishedAt = now()
			})
			a.recordArchiveUploadHistory(job.snapshot())
			log.Printf("archive upload %q canceled", filename)
			return
		}
		msg := truncateUTF8(err.Error(), 500)
		job.update(func(p *ArchiveUploadJob) {
			p.Status = "failed"
			p.Error = msg
			p.FinishedAt = now()
		})
		a.recordArchiveUploadHistory(job.snapshot())
		log.Printf("archive upload %q failed: %v", filename, err)
	}
	progress := newPackProgressBatcher(func(files int, bytes int64) {
		job.update(func(p *ArchiveUploadJob) {
			p.ProcessedFiles = files
			p.ProcessedBytes = bytes
		})
	}, packProgressBatchInterval, packProgressBatchFiles)
	defer progress.Flush()
	res, err := PackToFile(ctx, tmpPath, outPath, packBuildOptions{
		Write:    packWriteOptions{Compress: "auto"},
		Progress: progress.Report,
	})
	progress.Flush()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			fail(errors.New("压缩包转换超时"))
		} else if errors.Is(err, errPackNoGame) {
			fail(errors.New("上传的压缩包中未检测到 RPG Maker MV / MZ 游戏"))
		} else {
			fail(fmt.Errorf("压缩包转换失败：%s", truncateUTF8(err.Error(), 200)))
		}
		return
	}
	g, _, err := a.RegisterGame(outPath)
	if err != nil {
		fail(fmt.Errorf("登记游戏失败：%s", truncateUTF8(err.Error(), 200)))
		return
	}
	detail := fmt.Sprintf("%s：上传 %s（%d 字节，%d 个文件）创建压缩包游戏", g.Name, filename, uploadedBytes, res.Files)
	a.store.AddAudit(&admin.ID, admin.Username, "game_upload_archive", detail, ip)
	job.update(func(p *ArchiveUploadJob) {
		p.Status = "done"
		p.ProcessedFiles = res.Files
		p.ProcessedBytes = res.TotalBytes
		p.TotalFiles = res.Files
		p.TotalBytes = res.TotalBytes
		p.StoredBytes = res.StoredBytes
		p.GameID = g.ID
		p.GameName = g.Name
		p.FinishedAt = now()
	})
	a.recordArchiveUploadHistory(job.snapshot())
	log.Printf("uploaded archive %q created game %s (#%d): %s (%d files, %d bytes)", filename, g.Name, g.ID, g.RootPath, res.Files, res.TotalBytes)
}
