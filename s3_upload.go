package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type S3UploadProgress struct {
	GameID         int64  `json:"game_id"`
	GameName       string `json:"game_name"`
	Status         string `json:"status"`
	Bucket         string `json:"bucket"`
	Prefix         string `json:"prefix"`
	TargetURL      string `json:"target_url"`
	TotalFiles     int    `json:"total_files"`
	TotalBytes     int64  `json:"total_bytes"`
	ProcessedFiles int    `json:"processed_files"`
	ProcessedBytes int64  `json:"processed_bytes"`
	UploadedFiles  int    `json:"uploaded_files"`
	UploadedBytes  int64  `json:"uploaded_bytes"`
	SkippedFiles   int    `json:"skipped_files"`
	SkippedBytes   int64  `json:"skipped_bytes"`
	Error          string `json:"error,omitempty"`
	StartedAt      int64  `json:"started_at"`
	FinishedAt     int64  `json:"finished_at,omitempty"`
}

type s3UploadJob struct {
	mu     sync.Mutex
	p      S3UploadProgress
	cancel context.CancelFunc
}

func (j *s3UploadJob) setCancel(cancel context.CancelFunc) {
	j.mu.Lock()
	j.cancel = cancel
	j.mu.Unlock()
}

func (j *s3UploadJob) cancelJob() bool {
	j.mu.Lock()
	cancel := j.cancel
	j.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (j *s3UploadJob) update(fn func(*S3UploadProgress)) {
	j.mu.Lock()
	fn(&j.p)
	j.mu.Unlock()
}

func (j *s3UploadJob) snapshot() S3UploadProgress {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.p
}

func (a *App) runStartupS3Check() {
	if a.s3 == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.s3.Check(ctx); err != nil {
		log.Printf("S3 connectivity check failed (S3 games may be unavailable): %v", err)
		return
	}
	log.Printf("S3 connectivity OK: endpoint=%s bucket=%s prefix=%q path_style=%t",
		a.cfg.S3Endpoint, a.cfg.S3Bucket, normalizeObjectPrefix(a.cfg.S3Prefix), a.cfg.S3PathStyle)
}

func (a *App) recordUploadJobHistory(p S3UploadProgress) {
	a.uploadMu.Lock()
	a.uploadJobHistory = append([]S3UploadProgress{p}, a.uploadJobHistory...)
	if len(a.uploadJobHistory) > 50 {
		a.uploadJobHistory = a.uploadJobHistory[:50]
	}
	a.uploadMu.Unlock()
}

func (a *App) recentUploadJobs(limit int) []S3UploadProgress {
	a.uploadMu.Lock()
	defer a.uploadMu.Unlock()
	if limit <= 0 || limit > len(a.uploadJobHistory) {
		limit = len(a.uploadJobHistory)
	}
	out := make([]S3UploadProgress, limit)
	copy(out, a.uploadJobHistory[:limit])
	return out
}

func (a *App) cancelUploadJob(gameID int64) bool {
	a.uploadMu.Lock()
	job := a.uploadJobs[gameID]
	a.uploadMu.Unlock()
	if job == nil {
		return false
	}
	return job.cancelJob()
}

func (a *App) handleAdminUploadS3(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	if r.Method == http.MethodGet {
		job, ok := a.getUploadJob(id)
		if !ok {
			writeJSON(w, 200, map[string]any{"job": nil})
			return
		}
		writeJSON(w, 200, map[string]any{"job": job})
		return
	}
	if r.Method == http.MethodDelete {
		job, ok := a.getUploadJob(id)
		if !ok {
			writeError(w, 404, "上传任务不存在")
			return
		}
		if job.Status != "running" && job.Status != "verifying" {
			writeError(w, 409, "上传任务已结束")
			return
		}
		_ = a.cancelUploadJob(id)
		writeJSON(w, 202, map[string]any{"job": job})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !a.cfg.s3Configured() || a.s3 == nil {
		writeError(w, 400, "对象存储未配置")
		return
	}
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	kind := normalizeStorageKind(g.StorageKind)
	if kind == storageKindS3() {
		writeError(w, 409, "游戏已在对象存储中")
		return
	}
	bucket := a.cfg.S3Bucket
	isArchiveUpload := isArchiveStorageKind(kind)
	if isArchiveUpload && isPackRootPath(g.RootPath) {
		writeError(w, 409, "游戏压缩包已在对象存储中")
		return
	}
	if isArchiveUpload {
		if st, err := os.Stat(g.RootPath); err != nil || !st.Mode().IsRegular() {
			writeError(w, 409, "游戏压缩包不存在："+g.RootPath)
			return
		}
	} else if !dirExists(g.RootPath) {
		writeError(w, 409, "游戏原目录不存在："+g.RootPath)
		return
	}
	var prefix string
	var rootURL string
	var objectKey string
	if isArchiveUpload {
		ext := ".rmopk"
		if kind == storageKindTar() {
			ext = ".tar"
		}
		objectKey = joinGameRel(a.cfg.S3Prefix, g.Key+ext)
		prefix = objectKey
		rootURL = canonicalS3Root(bucket, objectKey)
	} else {
		prefix = normalizeObjectPrefix(joinGameRel(a.cfg.S3Prefix, g.Key))
		if prefix == "" {
			prefix = g.Key
		}
		rootURL = canonicalS3Root(bucket, prefix)
	}
	if games, err := a.store.ListGames(true); err == nil {
		for _, other := range games {
			if other.ID == g.ID || normalizeStorageKind(other.StorageKind) != storageKindS3() || other.S3Bucket != bucket {
				continue
			}
			if s3PrefixesOverlap(prefix, normalizeObjectPrefix(other.S3Prefix)) {
				writeError(w, 409, "目标对象前缀与其他游戏的对象前缀重叠："+canonicalS3Root(bucket, other.S3Prefix))
				return
			}
		}
	}
	a.uploadMu.Lock()
	if existing := a.uploadJobs[g.ID]; existing != nil {
		st := existing.snapshot().Status
		if st == "running" || st == "verifying" {
			a.uploadMu.Unlock()
			writeError(w, 409, "该游戏已有上传任务正在进行")
			return
		}
	}
	job := &s3UploadJob{p: S3UploadProgress{
		GameID:    g.ID,
		GameName:  g.Name,
		Status:    "running",
		Bucket:    bucket,
		Prefix:    prefix,
		TargetURL: rootURL,
		StartedAt: now(),
	}}
	a.uploadJobs[g.ID] = job
	a.uploadMu.Unlock()

	adminCopy := admin
	ip := a.clientIP(r)
	if isArchiveUpload {
		go a.runArchiveS3Upload(job, g, adminCopy, ip, objectKey)
	} else {
		go a.runS3Upload(job, g, adminCopy, ip)
	}
	writeJSON(w, 202, map[string]any{"job": job.snapshot()})
}

func (a *App) getUploadJob(gameID int64) (S3UploadProgress, bool) {
	a.uploadMu.Lock()
	job := a.uploadJobs[gameID]
	a.uploadMu.Unlock()
	if job == nil {
		return S3UploadProgress{}, false
	}
	return job.snapshot(), true
}

type uploadManifestFile struct {
	rel  string
	abs  string
	size int64
}

func s3PrefixesOverlap(a, b string) bool {
	a = normalizeObjectPrefix(a)
	b = normalizeObjectPrefix(b)
	if a == b {
		return true
	}
	if a == "" || b == "" {
		return true
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func skipUploadDirName(name string) bool {
	low := strings.ToLower(name)
	if strings.HasPrefix(low, ".") {
		return true
	}
	switch low {
	case "save", "cheat-settings", "_rmo", "node_modules":
		return true
	}
	return false
}

func skipUploadFileName(name string) bool {
	low := strings.ToLower(name)
	if strings.HasPrefix(low, ".") {
		return true
	}
	switch low {
	case "thumbs.db", "desktop.ini":
		return true
	}
	return false
}

func (a *App) runS3Upload(job *s3UploadJob, g Game, admin User, ip string) {
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.longOperationTimeout())
	job.setCancel(cancel)
	defer cancel()
	fail := func(err error) {
		if errors.Is(err, context.Canceled) {
			job.update(func(p *S3UploadProgress) {
				p.Status = "canceled"
				p.Error = "任务已取消"
				p.FinishedAt = now()
			})
			a.recordUploadJobHistory(job.snapshot())
			log.Printf("S3 upload canceled for game %d (%s)", g.ID, g.Name)
			return
		}
		msg := truncateUTF8(err.Error(), 500)
		job.update(func(p *S3UploadProgress) {
			p.Status = "failed"
			p.Error = msg
			p.FinishedAt = now()
		})
		a.recordUploadJobHistory(job.snapshot())
		log.Printf("S3 upload failed for game %d (%s): %v", g.ID, g.Name, err)
	}
	targetPrefix := job.snapshot().Prefix
	bucket := job.snapshot().Bucket
	rootURL := job.snapshot().TargetURL

	// Collect the runtime manifest: skip desktop save/, cheat-settings/, VCS
	// metadata, hidden entries and node_modules.
	manifest := []uploadManifestFile{}
	var totalBytes int64
	walkErr := filepath.WalkDir(g.RootPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == g.RootPath {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipUploadDirName(name) {
				return filepath.SkipDir
			}
			return nil
		}
		if skipUploadFileName(name) {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(g.RootPath, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if clean, ok := cleanGameRel(rel); !ok || clean != rel {
			if !ok {
				return nil
			}
			rel = clean
		}
		manifest = append(manifest, uploadManifestFile{rel: rel, abs: p, size: info.Size()})
		totalBytes += info.Size()
		return nil
	})
	if walkErr != nil {
		fail(fmt.Errorf("遍历游戏目录失败：%w", walkErr))
		return
	}
	if len(manifest) == 0 {
		fail(errors.New("游戏目录中没有可上传的运行文件"))
		return
	}

	webPrefix := gameWebPrefix(g)
	indexRel := joinGameRel(webPrefix, "index.html")
	coreName := "js/rpg_core.js"
	if g.Engine == "mz" {
		coreName = "js/rmmz_core.js"
	}
	coreRel := joinGameRel(webPrefix, coreName)
	haveIndex, haveCore := false, false
	for _, f := range manifest {
		if f.rel == indexRel {
			haveIndex = true
		}
		if f.rel == coreRel {
			haveCore = true
		}
	}
	if !haveIndex {
		fail(fmt.Errorf("本地游戏缺少首页文件：%s", indexRel))
		return
	}
	if !haveCore {
		fail(fmt.Errorf("本地游戏缺少核心脚本：%s", coreRel))
		return
	}

	job.update(func(p *S3UploadProgress) {
		p.TotalFiles = len(manifest)
		p.TotalBytes = totalBytes
	})

	// List existing objects once instead of issuing a HeadObject per file.
	// Already uploaded objects with matching size are skipped on reruns.
	listPrefix := ""
	if targetPrefix != "" {
		listPrefix = targetPrefix + "/"
	}
	existing := map[string]int64{}
	listed, err := a.s3.ListAllObjects(ctx, bucket, listPrefix)
	if err != nil {
		fail(fmt.Errorf("列举目标前缀下已有对象失败：%w", err))
		return
	}
	for _, obj := range listed {
		if listPrefix != "" && !strings.HasPrefix(obj.Key, listPrefix) {
			continue
		}
		rel := strings.TrimPrefix(obj.Key, listPrefix)
		if rel == "" || strings.HasSuffix(rel, "/") {
			continue
		}
		existing[rel] = obj.Size
	}

	failErrCh := make(chan error, 1)
	recordFail := func(err error) {
		select {
		case failErrCh <- err:
		default:
		}
		cancel()
	}

	jobs := make(chan uploadManifestFile)
	var wg sync.WaitGroup
	workers := a.cfg.s3UploadWorkers()
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range jobs {
				if ctx.Err() != nil {
					return
				}
				key := targetPrefix + "/" + f.rel
				if targetPrefix == "" {
					key = f.rel
				}
				skipped := false
				if size, ok := existing[f.rel]; ok && size == f.size {
					skipped = true
				}
				if !skipped {
					file, openErr := os.Open(f.abs)
					if openErr != nil {
						recordFail(fmt.Errorf("读取本地文件 %s 失败：%w", f.rel, openErr))
						return
					}
					upErr := a.s3.Upload(ctx, bucket, key, file, f.size)
					file.Close()
					if upErr != nil {
						recordFail(fmt.Errorf("上传 %s 失败：%w", f.rel, upErr))
						return
					}
				}
				job.update(func(p *S3UploadProgress) {
					p.ProcessedFiles++
					p.ProcessedBytes += f.size
					if skipped {
						p.SkippedFiles++
						p.SkippedBytes += f.size
					} else {
						p.UploadedFiles++
						p.UploadedBytes += f.size
					}
				})
			}
		}()
	}
sendLoop:
	for _, f := range manifest {
		select {
		case <-ctx.Done():
			break sendLoop
		case jobs <- f:
		}
	}
	close(jobs)
	wg.Wait()
	select {
	case err := <-failErrCh:
		fail(err)
		return
	default:
	}
	if ctx.Err() != nil {
		fail(ctx.Err())
		return
	}

	job.update(func(p *S3UploadProgress) { p.Status = "verifying" })

	verifyCtx, verifyCancel := context.WithTimeout(ctx, 5*time.Minute)
	defer verifyCancel()
	listed, err = a.s3.ListAllObjects(verifyCtx, bucket, targetPrefix+"/")
	if err != nil {
		fail(fmt.Errorf("核对已上传对象失败：%w", err))
		return
	}
	expected := make(map[string]int64, len(manifest))
	for _, f := range manifest {
		expected[f.rel] = f.size
	}
	remote := make(map[string]int64, len(manifest))
	var extras []string
	for _, obj := range listed {
		rel := strings.TrimPrefix(obj.Key, targetPrefix+"/")
		if rel == obj.Key {
			extras = append(extras, obj.Key)
			continue
		}
		if _, ok := expected[rel]; !ok {
			extras = append(extras, obj.Key)
			continue
		}
		remote[rel] = obj.Size
	}
	if len(extras) > 0 {
		if err := a.s3.DeleteObjects(verifyCtx, bucket, extras); err != nil {
			fail(fmt.Errorf("清理目标前缀下的多余对象失败：%w", err))
			return
		}
	}
	var verifiedBytes int64
	for _, f := range manifest {
		sz, ok := remote[f.rel]
		if !ok {
			fail(fmt.Errorf("校验失败：对象缺失 %s", f.rel))
			return
		}
		if sz != f.size {
			fail(fmt.Errorf("校验失败：对象大小不一致 %s（本地 %d，远端 %d）", f.rel, f.size, sz))
			return
		}
		verifiedBytes += sz
	}
	if len(remote) != len(manifest) || verifiedBytes != totalBytes {
		fail(fmt.Errorf("校验失败：文件数量或总大小不一致（本地 %d 个 / %d 字节，远端 %d 个 / %d 字节）",
			len(manifest), totalBytes, len(remote), verifiedBytes))
		return
	}
	if _, ok := remote[indexRel]; !ok {
		fail(fmt.Errorf("校验失败：对象存储中缺少 %s", indexRel))
		return
	}
	if _, ok := remote[coreRel]; !ok {
		fail(fmt.Errorf("校验失败：对象存储中缺少 %s", coreRel))
		return
	}

	webRootURL := canonicalS3WebRoot(bucket, targetPrefix, webPrefix)
	if err := a.store.SwitchGameStorage(g.ID, bucket, targetPrefix, webPrefix, rootURL, webRootURL); err != nil {
		fail(fmt.Errorf("保存存储切换失败：%w", err))
		return
	}
	a.clearGameCaches()
	snap := job.snapshot()
	detail := fmt.Sprintf("%s：上传 %d 个文件（%d 字节，跳过 %d 个）并切换到 %s",
		g.Name, snap.UploadedFiles, snap.UploadedBytes, snap.SkippedFiles, rootURL)
	a.store.AddAudit(&admin.ID, admin.Username, "game_upload_s3", detail, ip)
	job.update(func(p *S3UploadProgress) {
		p.Status = "done"
		p.FinishedAt = now()
	})
	a.recordUploadJobHistory(job.snapshot())
	log.Printf("game %s (#%d) switched to object storage: %s", g.Name, g.ID, rootURL)
}

type uploadProgressReader struct {
	r       io.Reader
	done    int64
	last    int64
	onBytes func(int64)
}

func (u *uploadProgressReader) Read(p []byte) (int, error) {
	n, err := u.r.Read(p)
	u.done += int64(n)
	if u.done-u.last >= 1<<20 || (err == io.EOF && u.done != u.last) {
		u.last = u.done
		if u.onBytes != nil {
			u.onBytes(u.done)
		}
	}
	return n, err
}

// runArchiveS3Upload uploads a local .rmopk/.tar as one S3 object and switches
// the game to reading that archive via HTTP Range requests.
func (a *App) runArchiveS3Upload(job *s3UploadJob, g Game, admin User, ip, objectKey string) {
	kind := normalizeStorageKind(g.StorageKind)
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.longOperationTimeout())
	job.setCancel(cancel)
	defer cancel()
	fail := func(err error) {
		if errors.Is(err, context.Canceled) {
			job.update(func(p *S3UploadProgress) {
				p.Status = "canceled"
				p.Error = "任务已取消"
				p.FinishedAt = now()
			})
			a.recordUploadJobHistory(job.snapshot())
			log.Printf("pack S3 upload canceled for game %d (%s)", g.ID, g.Name)
			return
		}
		msg := truncateUTF8(err.Error(), 500)
		job.update(func(p *S3UploadProgress) {
			p.Status = "failed"
			p.Error = msg
			p.FinishedAt = now()
		})
		a.recordUploadJobHistory(job.snapshot())
		log.Printf("pack S3 upload failed for game %d (%s): %v", g.ID, g.Name, err)
	}
	snap := job.snapshot()
	bucket, rootURL := snap.Bucket, snap.TargetURL
	f, err := os.Open(g.RootPath)
	if err != nil {
		fail(fmt.Errorf("读取本地压缩包失败：%w", err))
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		fail(errors.New("游戏压缩包不存在或不是普通文件"))
		return
	}
	size := st.Size()
	job.update(func(p *S3UploadProgress) {
		p.TotalFiles = 1
		p.TotalBytes = size
	})
	reader := &uploadProgressReader{r: f, onBytes: func(done int64) {
		job.update(func(p *S3UploadProgress) { p.ProcessedBytes = done })
	}}
	if err := a.s3.Upload(ctx, bucket, objectKey, reader, size); err != nil {
		fail(fmt.Errorf("上传压缩包 %s 失败：%w", objectKey, err))
		return
	}
	job.update(func(p *S3UploadProgress) {
		p.Status = "verifying"
		p.ProcessedFiles = 1
		p.ProcessedBytes = size
		p.UploadedFiles = 1
		p.UploadedBytes = size
	})
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer verifyCancel()
	meta, err := a.s3.HeadObject(verifyCtx, bucket, objectKey)
	if err != nil {
		fail(fmt.Errorf("核对已上传压缩包失败：%w", err))
		return
	}
	if meta.Size != size {
		fail(fmt.Errorf("校验失败：对象大小不一致（本地 %d，远端 %d）", size, meta.Size))
		return
	}
	cache := newPackRuntimeCache(a.cfg)
	src := newS3PackSource(a.s3, bucket, objectKey)
	var metaGame scannedMeta
	var ok bool
	if kind == storageKindTar() {
		metaGame, ok, err = detectTarGameFS(verifyCtx, newTarGameFS(src, cache, "", a.cfg.s3CacheEntryLimit()), filepath.Base(objectKey))
		if err != nil {
			fail(fmt.Errorf("校验已上传压缩包失败：%w", err))
			return
		}
	} else {
		metaGame, ok = detectGameFS(verifyCtx, newPackGameFS(src, cache, "", a.cfg.s3CacheEntryLimit()), filepath.Base(objectKey))
	}
	if !ok {
		fail(errors.New("校验失败：上传的对象不是可识别的游戏压缩包"))
		return
	}
	webPrefix := metaGame.WebPrefix
	if err := a.store.SwitchGameStorageArchive(g.ID, kind, rootURL, packPathDisplay(rootURL, webPrefix), webPrefix); err != nil {
		fail(fmt.Errorf("保存存储切换失败：%w", err))
		return
	}
	a.clearGameCaches()
	job.update(func(p *S3UploadProgress) {
		p.Status = "done"
		p.FinishedAt = now()
	})
	a.recordUploadJobHistory(job.snapshot())
	detail := fmt.Sprintf("%s：上传压缩包 %s（%d 字节）并切换到 %s", g.Name, objectKey, size, rootURL)
	a.store.AddAudit(&admin.ID, admin.Username, "game_upload_s3", detail, ip)
	log.Printf("game %s (#%d) switched to S3 %s: %s", g.Name, g.ID, kind, rootURL)
}

type StorageCheck struct {
	OK          bool   `json:"ok"`
	StorageKind string `json:"storage_kind"`
	RootPath    string `json:"root_path,omitempty"`
	IndexExists bool   `json:"index_exists"`
	CoreExists  bool   `json:"core_exists"`
	Error       string `json:"error,omitempty"`
}

func (a *App) handleAdminCheckStorage(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	kind := normalizeStorageKind(g.StorageKind)
	resp := StorageCheck{StorageKind: kind, RootPath: g.RootPath}
	if kind == storageKindS3() && (!a.cfg.s3Configured() || a.s3 == nil) {
		resp.Error = "对象存储未配置"
		writeJSON(w, 200, resp)
		return
	}
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		resp.Error = storageStatusMessage(err)
		writeJSON(w, 200, resp)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	webRel := gameWebPrefix(g)
	indexRel := joinGameRel(webRel, "index.html")
	coreRel := joinGameRel(webRel, "js/rpg_core.js")
	if g.Engine == "mz" {
		coreRel = joinGameRel(webRel, "js/rmmz_core.js")
	}
	indexExists := true
	if _, err := gfs.Stat(ctx, indexRel); err != nil {
		if isStorageUnavailable(err) {
			log.Printf("storage check failed for game #%d: %v", id, err)
			resp.Error = "存储暂时不可用"
			writeJSON(w, 200, resp)
			return
		}
		indexExists = false
	}
	coreExists := true
	if _, err := gfs.Stat(ctx, coreRel); err != nil {
		if isStorageUnavailable(err) {
			log.Printf("storage check failed for game #%d: %v", id, err)
			resp.Error = "存储暂时不可用"
			writeJSON(w, 200, resp)
			return
		}
		coreExists = false
	}
	resp.IndexExists = indexExists
	resp.CoreExists = coreExists
	if indexExists && coreExists {
		resp.OK = true
	} else if !indexExists {
		resp.Error = "找不到 " + indexRel
	} else {
		resp.Error = "找不到核心脚本 " + coreRel
	}
	writeJSON(w, 200, resp)
}
