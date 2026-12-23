package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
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
	mu sync.Mutex
	p  PackJob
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

func (a *App) getPackJob(gameID int64) (PackJob, bool) {
	a.packMu.Lock()
	job := a.packJobs[gameID]
	a.packMu.Unlock()
	if job == nil {
		return PackJob{}, false
	}
	return job.snapshot(), true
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
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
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
	if kind == storageKindTar() {
		if isPackRootPath(g.RootPath) {
			writeError(w, 409, "对象存储中的 TAR 压缩包暂不支持网页直接转换；请使用离线 pack 命令")
			return
		}
		if st, err := os.Stat(g.RootPath); err != nil || !st.Mode().IsRegular() {
			writeError(w, 409, "原游戏压缩包已不存在："+g.RootPath)
			return
		}
	} else if kind == storageKindS3() {
		writeError(w, 409, "对象存储游戏暂不支持直接转换；请转换本地原目录后再上传，或使用离线 pack 命令")
		return
	} else if !dirExists(g.RootPath) {
		writeError(w, 409, "游戏原目录不存在："+g.RootPath)
		return
	}
	outPath := filepath.Join(a.cfg.packDir(), g.Key+".rmopk")
	if other, err := a.store.GetGameByRoot(outPath); err == nil && other.ID != g.ID {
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
		OutputPath: outPath, StartedAt: now(),
	}}
	a.packJobs[g.ID] = job
	a.packMu.Unlock()
	adminCopy := admin
	ip := a.clientIP(r)
	go a.runPackJob(job, g, adminCopy, ip, outPath)
	writeJSON(w, 202, map[string]any{"job": job.snapshot()})
}

func (a *App) runPackJob(job *packJob, g Game, admin User, ip, outPath string) {
	fail := func(err error) {
		msg := truncateUTF8(err.Error(), 500)
		job.update(func(p *PackJob) {
			p.Status = "failed"
			p.Error = msg
			p.FinishedAt = now()
		})
		log.Printf("pack game %d (%s) failed: %v", g.ID, g.Name, err)
	}
	res, err := PackToFile(context.Background(), g.RootPath, outPath, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"},
		Force: true,
		Progress: func(files int, bytes int64) {
			job.update(func(p *PackJob) {
				p.ProcessedFiles = files
				p.ProcessedBytes = bytes
			})
		},
	})
	if err != nil {
		fail(fmt.Errorf("打包失败：%w", err))
		return
	}
	if res.Files == 0 {
		fail(errors.New("游戏目录中没有可打包的运行文件"))
		return
	}
	if err := a.store.SwitchGameStoragePack(g.ID, res.Output, res.WebRoot, res.WebPrefix); err != nil {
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
	detail := fmt.Sprintf("%s：打包 %d 个文件（%d 字节，包体 %d 字节）并切换到 %s",
		g.Name, res.Files, res.TotalBytes, res.StoredBytes, res.Output)
	a.store.AddAudit(&admin.ID, admin.Username, "game_pack", detail, ip)
	log.Printf("game %s (#%d) converted to pack: %s (%d files, %d bytes)", g.Name, g.ID, res.Output, res.Files, res.TotalBytes)
}
