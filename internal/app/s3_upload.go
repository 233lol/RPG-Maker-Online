package app

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type S3UploadProgress struct {
	GameID         int64  `json:"game_id"`
	GameName       string `json:"game_name"`
	Status         string `json:"status"`
	Bucket         string `json:"bucket"`
	Prefix         string `json:"prefix"`
	TargetURL      string `json:"target_url"`
	BackendID      int64  `json:"backend_id,omitempty"`
	BackendKind    string `json:"backend_kind,omitempty"`
	BackendName    string `json:"backend_name,omitempty"`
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
	restoreEpoch := a.restoreEpoch.Load()
	var req struct {
		BackendID        int64 `json:"backend_id"`
		StorageBackendID int64 `json:"storage_backend_id"`
	}
	if r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0 {
		if err := readJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, 400, "请求格式错误")
			return
		}
	}
	backendID := req.BackendID
	if backendID == 0 {
		backendID = req.StorageBackendID
	}
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	kind := normalizeStorageKind(g.StorageKind)
	if kind == storageKindS3() || kind == storageKindSMB() || kind == storageKindRemote() {
		writeError(w, 409, "游戏已在远程存储中")
		return
	}
	isArchiveUpload := isArchiveStorageKind(kind)
	if isArchiveUpload && (isPackRootPath(g.RootPath) || isSMBRootPath(g.RootPath) || isRemoteRootPath(g.RootPath)) {
		writeError(w, 409, "游戏压缩包已在远程存储中")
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
	var s3TargetRef *s3Target
	var smbTargetRef *smbTarget
	backendName, backendKind := "", ""
	if backendID > 0 {
		rt, ok := a.backendRuntimeByID(backendID)
		if !ok {
			writeError(w, 404, "存储后端不存在")
			return
		}
		if !rt.rec.Enabled {
			writeError(w, 400, "存储后端已停用")
			return
		}
		switch rt.rec.Kind {
		case storageBackendKindS3:
			t, e := a.resolveS3Target(backendID)
			if e != nil {
				a.writeBackendResolveError(w, e)
				return
			}
			s3TargetRef, backendName, backendKind = t, t.backendName, storageBackendKindS3
		case storageBackendKindSMB:
			t, e := a.resolveSMBTarget(backendID)
			if e != nil {
				a.writeBackendResolveError(w, e)
				return
			}
			smbTargetRef, backendName, backendKind = t, t.backendName, storageBackendKindSMB
		default:
			writeError(w, 400, "不支持的存储后端类型")
			return
		}
	} else {
		t, e := a.resolveS3Target(0)
		if e != nil {
			a.writeBackendResolveError(w, e)
			return
		}
		s3TargetRef, backendName, backendKind = t, "默认对象存储", storageBackendKindS3
	}
	var bucket, prefix, rootURL, objectKey string
	if s3TargetRef != nil {
		bucket = s3TargetRef.bucket
		if isArchiveUpload {
			ext := archiveStorageExt(kind)
			objectKey = joinGameRel(s3TargetRef.defaultPrefix, g.Key+ext)
			prefix = objectKey
			rootURL = canonicalS3Root(bucket, objectKey)
		} else {
			prefix = normalizeObjectPrefix(joinGameRel(s3TargetRef.defaultPrefix, g.Key))
			if prefix == "" {
				prefix = g.Key
			}
			rootURL = canonicalS3Root(bucket, prefix)
		}
		if games, err := a.store.ListGames(true); err == nil {
			for _, other := range games {
				if other.ID == g.ID || normalizeStorageKind(other.StorageKind) != storageKindS3() ||
					other.S3Bucket != bucket || other.BackendID != s3TargetRef.backendID {
					continue
				}
				if s3PrefixesOverlap(prefix, normalizeObjectPrefix(other.S3Prefix)) {
					writeError(w, 409, "目标对象前缀与其他游戏的对象前缀重叠："+canonicalS3Root(bucket, other.S3Prefix))
					return
				}
			}
		}
	} else {
		rel := g.Key
		if isArchiveUpload {
			rel = g.Key + archiveStorageExt(kind)
		}
		rel = strings.Trim(normalizeExtensionPath(rel), "/")
		objectKey = rel
		prefix = rel
		rootURL = canonicalSMBRoot(smbTargetRef.backendID, rel)
		if other, err := a.store.GetGameByRoot(rootURL); err == nil && other.ID != g.ID {
			writeError(w, 409, "目标路径已被其他游戏占用："+rootURL)
			return
		}
	}
	a.maintenanceMu.Lock()
	if a.restoreEpoch.Load() != restoreEpoch {
		a.maintenanceMu.Unlock()
		writeError(w, 409, "服务器数据已恢复，请重新发起操作")
		return
	}
	a.uploadMu.Lock()
	if existing := a.uploadJobs[g.ID]; existing != nil {
		st := existing.snapshot().Status
		if st == "running" || st == "verifying" {
			a.uploadMu.Unlock()
			a.maintenanceMu.Unlock()
			writeError(w, 409, "该游戏已有上传任务正在进行")
			return
		}
	}
	job := &s3UploadJob{p: S3UploadProgress{
		GameID:      g.ID,
		GameName:    g.Name,
		Status:      "running",
		Bucket:      bucket,
		Prefix:      prefix,
		TargetURL:   rootURL,
		BackendID:   backendID,
		BackendKind: backendKind,
		BackendName: backendName,
		StartedAt:   now(),
	}}
	a.uploadJobs[g.ID] = job
	a.uploadMu.Unlock()

	adminCopy := admin
	ip := a.clientIP(r)
	if s3TargetRef != nil {
		if isArchiveUpload {
			a.startBackgroundJob(func() { a.runArchiveS3Upload(job, g, adminCopy, ip, objectKey, s3TargetRef) })
		} else {
			a.startBackgroundJob(func() { a.runS3Upload(job, g, adminCopy, ip, s3TargetRef) })
		}
	} else {
		a.startBackgroundJob(func() { a.runSMBUpload(job, g, adminCopy, ip, smbTargetRef, objectKey, isArchiveUpload) })
	}
	a.maintenanceMu.Unlock()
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
	rel   string
	abs   string
	size  int64
	md5   string
	etags []string
}

var s3HashBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 256<<10)
		return &b
	},
}

// localFileHashes computes the whole-file MD5 and the S3 ETag variants the
// uploader may produce (single-part MD5, and the AWS multipart ETag shape).
func localFileHashes(path string, size int64) (string, []string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	bufp := s3HashBufPool.Get().(*[]byte)
	defer s3HashBufPool.Put(bufp)
	buf := *bufp
	// Small files are uploaded as a single part, so the whole-file MD5 is the
	// only ETag candidate. Hash once instead of maintaining a duplicate part
	// hash for every small game file in the manifest.
	if size >= 0 && size <= s3UploadPartSize {
		h := md5.New()
		n, copyErr := io.CopyBuffer(h, f, buf)
		if copyErr != nil {
			return "", nil, copyErr
		}
		if n <= s3UploadPartSize {
			wholeHex := hex.EncodeToString(h.Sum(nil))
			return wholeHex, []string{`"` + wholeHex + `"`}, nil
		}
		if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
			return "", nil, seekErr
		}
	}
	whole := md5.New()
	part := md5.New()
	concat := md5.New()
	partRemaining := int64(s3UploadPartSize)
	parts := 0
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			whole.Write(buf[:n])
			chunk := buf[:n]
			for len(chunk) > 0 {
				take := int64(len(chunk))
				if take > partRemaining {
					take = partRemaining
				}
				part.Write(chunk[:take])
				partRemaining -= take
				chunk = chunk[take:]
				if partRemaining == 0 {
					concat.Write(part.Sum(nil))
					part.Reset()
					parts++
					partRemaining = s3UploadPartSize
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", nil, readErr
		}
	}
	if partRemaining != s3UploadPartSize {
		concat.Write(part.Sum(nil))
		parts++
	}
	wholeHex := hex.EncodeToString(whole.Sum(nil))
	etags := []string{`"` + wholeHex + `"`}
	if parts > 1 {
		etags = append(etags, `"`+hex.EncodeToString(concat.Sum(nil))+"-"+strconv.Itoa(parts)+`"`)
	}
	return wholeHex, etags, nil
}

func s3ETagMatches(remote string, candidates []string) bool {
	r := strings.ToLower(strings.TrimSpace(remote))
	if r == "" {
		return false
	}
	for _, c := range candidates {
		if r == strings.ToLower(c) {
			return true
		}
	}
	return false
}

func etagLooksLikeMD5(remote string) bool {
	r := strings.Trim(strings.ToLower(strings.TrimSpace(remote)), `"`)
	if r == "" {
		return false
	}
	if i := strings.IndexByte(r, '-'); i >= 0 {
		if i != 32 {
			return false
		}
		for _, ch := range r[i+1:] {
			if ch < '0' || ch > '9' {
				return false
			}
		}
		r = r[:i]
	}
	if len(r) != 32 {
		return false
	}
	_, err := hex.DecodeString(r)
	return err == nil
}

func remoteSMBMD5(ctx context.Context, svc *smbService, rel string, size int64) (string, error) {
	rc, err := svc.OpenRange(ctx, rel, 0, -1)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	h := md5.New()
	n, err := io.Copy(h, io.LimitReader(rc, size+1))
	if err != nil {
		return "", err
	}
	if n != size {
		return "", fmt.Errorf("大小不一致（预期 %d，实际 %d）", size, n)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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

func collectUploadManifest(rootPath string) ([]uploadManifestFile, int64, error) {
	manifest := []uploadManifestFile{}
	var totalBytes int64
	walkErr := filepath.WalkDir(rootPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == rootPath {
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
		rel, err := filepath.Rel(rootPath, p)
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
		md5Hex, etags, hashErr := localFileHashes(p, info.Size())
		if hashErr != nil {
			return hashErr
		}
		manifest = append(manifest, uploadManifestFile{rel: rel, abs: p, size: info.Size(), md5: md5Hex, etags: etags})
		totalBytes += info.Size()
		return nil
	})
	return manifest, totalBytes, walkErr
}

func uploadManifestHas(manifest []uploadManifestFile, rel string) bool {
	for _, f := range manifest {
		if f.rel == rel {
			return true
		}
	}
	return false
}

func (a *App) runSMBUpload(job *s3UploadJob, g Game, admin User, ip string, target *smbTarget, targetRel string, isArchive bool) {
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.LongOperationTimeout())
	job.setCancel(cancel)
	defer cancel()
	fail := func(err error) {
		if errors.Is(err, context.Canceled) {
			job.update(func(p *S3UploadProgress) {
				p.Status = "canceled"
				p.Error = "上传已取消"
				p.FinishedAt = now()
			})
			a.recordUploadJobHistory(job.snapshot())
			log.Printf("SMB upload canceled for game %d (%s)", g.ID, g.Name)
			return
		}
		msg := truncateUTF8(err.Error(), 500)
		job.update(func(p *S3UploadProgress) {
			p.Status = "failed"
			p.Error = msg
			p.FinishedAt = now()
		})
		a.recordUploadJobHistory(job.snapshot())
		log.Printf("SMB upload failed for game %d (%s): %v", g.ID, g.Name, err)
	}
	rootURL := canonicalSMBRoot(target.backendID, targetRel)
	if isArchive {
		kind := normalizeStorageKind(g.StorageKind)
		f, err := os.Open(g.RootPath)
		if err != nil {
			fail(fmt.Errorf("读取游戏压缩包失败：%w", err))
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
		// Hash the archive while uploading instead of reading the whole file a
		// second time before the upload starts.
		localHash := md5.New()
		reader := &uploadProgressReader{r: io.TeeReader(f, localHash), onBytes: func(done int64) {
			job.update(func(p *S3UploadProgress) { p.ProcessedBytes = done })
		}}
		if err := target.svc.Upload(ctx, targetRel, reader, size); err != nil {
			fail(fmt.Errorf("上传压缩包 %s 失败：%w", targetRel, err))
			return
		}
		localMD5 := hex.EncodeToString(localHash.Sum(nil))
		job.update(func(p *S3UploadProgress) {
			p.Status = "verifying"
			p.ProcessedFiles = 1
			p.ProcessedBytes = size
			p.UploadedFiles = 1
			p.UploadedBytes = size
		})
		verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
		defer verifyCancel()
		info, err := target.svc.Stat(verifyCtx, targetRel)
		if err != nil {
			fail(fmt.Errorf("核对上传压缩包失败：%w", err))
			return
		}
		if info.Size != size {
			fail(fmt.Errorf("校验失败：压缩包大小不一致（本地 %d，远端 %d）", size, info.Size))
			return
		}
		remoteMD5, md5Err := remoteSMBMD5(verifyCtx, target.svc, targetRel, size)
		if md5Err != nil {
			fail(fmt.Errorf("核对已上传压缩包失败：%w", md5Err))
			return
		}
		if remoteMD5 != localMD5 {
			fail(errors.New("校验失败：压缩包内容哈希不一致"))
			return
		}
		cache := newPackRuntimeCache(a.cfg)
		src := newSMBPackSource(target.svc, targetRel)
		var metaGame scannedMeta
		var ok bool
		if kind == storageKindPack() {
			metaGame, ok = detectGameFS(verifyCtx, newPackGameFS(src, cache, "", int64(localPackCacheFileLimit)), path.Base(targetRel))
		} else {
			metaGame, ok, err = detectDirectArchiveGameFS(verifyCtx, newArchiveGameFSForKind(kind, src, cache, "", int64(localPackCacheFileLimit)), path.Base(targetRel))
			if err != nil {
				fail(fmt.Errorf("校验上传压缩包失败：%w", err))
				return
			}
		}
		if !ok {
			fail(errors.New("校验失败：上传的对象不是可识别的游戏压缩包"))
			return
		}
		webPrefix := metaGame.WebPrefix
		if err := a.store.SwitchGameStorageArchiveBackend(g.ID, target.backendID, kind, rootURL, packPathDisplay(rootURL, webPrefix), webPrefix); err != nil {
			fail(fmt.Errorf("存储切换失败：%w", err))
			return
		}
		a.clearGameCaches()
		job.update(func(p *S3UploadProgress) {
			p.Status = "done"
			p.FinishedAt = now()
		})
		a.recordUploadJobHistory(job.snapshot())
		detail := fmt.Sprintf("%s 上传压缩包到 SMB %s（%d 字节），已切换到 %s", g.Name, targetRel, size, rootURL)
		a.store.AddAudit(&admin.ID, admin.Username, "game_upload_storage", detail, ip)
		log.Printf("game %s (#%d) switched to SMB %s: %s", g.Name, g.ID, kind, rootURL)
		return
	}

	manifest, totalBytes, err := collectUploadManifest(g.RootPath)
	if err != nil {
		fail(fmt.Errorf("遍历游戏目录失败：%w", err))
		return
	}
	if len(manifest) == 0 {
		fail(errors.New("游戏目录里没有可上传的文件"))
		return
	}
	webPrefix := gameWebPrefix(g)
	indexRel := joinGameRel(webPrefix, "index.html")
	coreName := "js/rpg_core.js"
	if g.Engine == "mz" {
		coreName = "js/rmmz_core.js"
	}
	coreRel := joinGameRel(webPrefix, coreName)
	if !uploadManifestHas(manifest, indexRel) {
		fail(fmt.Errorf("游戏目录缺少首页文件：%s", indexRel))
		return
	}
	if !uploadManifestHas(manifest, coreRel) {
		fail(fmt.Errorf("游戏目录缺少核心脚本：%s", coreRel))
		return
	}
	job.update(func(p *S3UploadProgress) {
		p.TotalFiles = len(manifest)
		p.TotalBytes = totalBytes
	})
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
	workers := a.cfg.EffectiveS3UploadWorkers()
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range jobs {
				if ctx.Err() != nil {
					return
				}
				remoteRel := joinGameRel(targetRel, f.rel)
				skipped := false
				if info, statErr := target.svc.Stat(ctx, remoteRel); statErr == nil {
					if info.Size == f.size {
						remoteMD5, md5Err := remoteSMBMD5(ctx, target.svc, remoteRel, f.size)
						if md5Err != nil {
							recordFail(fmt.Errorf("检查远端文件 %s 失败：%w", f.rel, md5Err))
							return
						}
						if remoteMD5 == f.md5 {
							skipped = true
						}
					}
				} else if !storageErrorIsNotFound(statErr) {
					recordFail(fmt.Errorf("检查远端文件 %s 失败：%w", f.rel, statErr))
					return
				}
				if !skipped {
					file, openErr := os.Open(f.abs)
					if openErr != nil {
						recordFail(fmt.Errorf("读取本地文件 %s 失败：%w", f.rel, openErr))
						return
					}
					upErr := target.svc.Upload(ctx, remoteRel, file, f.size)
					_ = file.Close()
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
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer verifyCancel()
	// Verify many uploaded files in parallel with the same bounded worker count
	// used for uploads; each worker checks size and streams the remote hash.
	type smbVerifyResult struct {
		idx int
		err error
	}
	verifyJobs := make(chan int)
	verifyResults := make(chan smbVerifyResult, len(manifest))
	verifyWorkers := a.cfg.EffectiveS3UploadWorkers()
	if verifyWorkers > len(manifest) {
		verifyWorkers = len(manifest)
	}
	if verifyWorkers < 1 {
		verifyWorkers = 1
	}
	var verifyWG sync.WaitGroup
	for i := 0; i < verifyWorkers; i++ {
		verifyWG.Add(1)
		go func() {
			defer verifyWG.Done()
			for idx := range verifyJobs {
				f := manifest[idx]
				remoteRel := joinGameRel(targetRel, f.rel)
				info, err := target.svc.Stat(verifyCtx, remoteRel)
				if err != nil {
					if storageErrorIsNotFound(err) {
						verifyResults <- smbVerifyResult{idx: idx, err: fmt.Errorf("校验失败：远端缺失 %s", f.rel)}
					} else {
						verifyResults <- smbVerifyResult{idx: idx, err: fmt.Errorf("校验远端文件 %s 失败：%w", f.rel, err)}
					}
					continue
				}
				if info.Size != f.size {
					verifyResults <- smbVerifyResult{idx: idx, err: fmt.Errorf("校验失败：远端大小不一致 %s（本地 %d，远端 %d）", f.rel, f.size, info.Size)}
					continue
				}
				remoteMD5, md5Err := remoteSMBMD5(verifyCtx, target.svc, remoteRel, f.size)
				if md5Err != nil {
					verifyResults <- smbVerifyResult{idx: idx, err: fmt.Errorf("校验远端文件 %s 失败：%w", f.rel, md5Err)}
					continue
				}
				if remoteMD5 != f.md5 {
					verifyResults <- smbVerifyResult{idx: idx, err: fmt.Errorf("校验失败：远端文件内容哈希不一致 %s", f.rel)}
					continue
				}
				verifyResults <- smbVerifyResult{idx: idx}
			}
		}()
	}
	go func() {
		defer close(verifyJobs)
		for i := range manifest {
			verifyJobs <- i
		}
	}()
	go func() {
		verifyWG.Wait()
		close(verifyResults)
	}()
	verifyErrs := make([]error, len(manifest))
	verified := make([]bool, len(manifest))
	for res := range verifyResults {
		verifyErrs[res.idx] = res.err
		verified[res.idx] = res.err == nil
	}
	var verifiedBytes int64
	for i, f := range manifest {
		if verifyErrs[i] != nil {
			fail(verifyErrs[i])
			return
		}
		if verified[i] {
			verifiedBytes += f.size
		}
	}
	if verifiedBytes != totalBytes {
		fail(fmt.Errorf("校验失败：文件总大小不一致（本地 %d 字节，远端 %d 字节）", totalBytes, verifiedBytes))
		return
	}
	webRootURL := canonicalSMBWebRoot(target.backendID, targetRel, webPrefix)
	if err := a.store.SwitchGameStorageSMB(g.ID, target.backendID, rootURL, webRootURL, webPrefix); err != nil {
		fail(fmt.Errorf("存储切换失败：%w", err))
		return
	}
	a.clearGameCaches()
	snap := job.snapshot()
	detail := fmt.Sprintf("%s 上传 %d 个文件（%d 字节，跳过 %d 个）到 SMB，已切换到 %s",
		g.Name, snap.UploadedFiles, snap.UploadedBytes, snap.SkippedFiles, rootURL)
	a.store.AddAudit(&admin.ID, admin.Username, "game_upload_storage", detail, ip)
	job.update(func(p *S3UploadProgress) {
		p.Status = "done"
		p.FinishedAt = now()
	})
	a.recordUploadJobHistory(job.snapshot())
	log.Printf("game %s (#%d) switched to SMB storage: %s", g.Name, g.ID, rootURL)
}

func (a *App) runS3Upload(job *s3UploadJob, g Game, admin User, ip string, target *s3Target) {
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.LongOperationTimeout())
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
		md5Hex, etags, hashErr := localFileHashes(p, info.Size())
		if hashErr != nil {
			return hashErr
		}
		manifest = append(manifest, uploadManifestFile{rel: rel, abs: p, size: info.Size(), md5: md5Hex, etags: etags})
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
	existingETags := map[string]string{}
	listed, err := target.svc.ListAllObjects(ctx, bucket, listPrefix)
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
		existingETags[rel] = obj.ETag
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
	workers := a.cfg.EffectiveS3UploadWorkers()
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
				if size, ok := existing[f.rel]; ok && size == f.size && s3ETagMatches(existingETags[f.rel], f.etags) {
					skipped = true
				}
				if !skipped {
					file, openErr := os.Open(f.abs)
					if openErr != nil {
						recordFail(fmt.Errorf("读取本地文件 %s 失败：%w", f.rel, openErr))
						return
					}
					upErr := target.svc.Upload(ctx, bucket, key, file, f.size)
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
	listed, err = target.svc.ListAllObjects(verifyCtx, bucket, targetPrefix+"/")
	if err != nil {
		fail(fmt.Errorf("核对已上传对象失败：%w", err))
		return
	}
	expected := make(map[string]int64, len(manifest))
	for _, f := range manifest {
		expected[f.rel] = f.size
	}
	remote := make(map[string]int64, len(manifest))
	remoteETags := make(map[string]string, len(manifest))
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
		remoteETags[rel] = obj.ETag
	}
	if len(extras) > 0 {
		if err := target.svc.DeleteObjects(verifyCtx, bucket, extras); err != nil {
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
		if etag := remoteETags[f.rel]; etagLooksLikeMD5(etag) && !s3ETagMatches(etag, f.etags) {
			fail(fmt.Errorf("校验失败：对象内容哈希不一致 %s", f.rel))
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
	if err := a.store.SwitchGameStorageBackend(g.ID, target.backendID, bucket, targetPrefix, webPrefix, rootURL, webRootURL); err != nil {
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

// uploadProgressFile is a seekable/ReaderAt progress wrapper. Implementing
// io.ReaderAt + io.Seeker lets the AWS uploader stream multipart ranges
// directly from the file concurrently instead of buffering every part in
// memory through the non-seekable fallback path.
type uploadProgressFile struct {
	f       *os.File
	done    atomic.Int64
	last    atomic.Int64
	mu      sync.Mutex
	onBytes func(int64)
}

var (
	_ io.Reader   = (*uploadProgressFile)(nil)
	_ io.ReaderAt = (*uploadProgressFile)(nil)
	_ io.Seeker   = (*uploadProgressFile)(nil)
)

func (u *uploadProgressFile) add(n int) {
	if n <= 0 {
		return
	}
	u.done.Add(int64(n))
	if u.done.Load()-u.last.Load() < 1<<20 {
		return
	}
	u.mu.Lock()
	done := u.done.Load()
	if done-u.last.Load() >= 1<<20 {
		u.last.Store(done)
		if u.onBytes != nil {
			u.onBytes(done)
		}
	}
	u.mu.Unlock()
}

func (u *uploadProgressFile) Read(p []byte) (int, error) {
	n, err := u.f.Read(p)
	u.add(n)
	return n, err
}

func (u *uploadProgressFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := u.f.ReadAt(p, off)
	u.add(n)
	return n, err
}

func (u *uploadProgressFile) Seek(offset int64, whence int) (int64, error) {
	return u.f.Seek(offset, whence)
}

// runArchiveS3Upload uploads a local .rmopk/.tar as one S3 object and switches
// the game to reading that archive via HTTP Range requests.
func (a *App) runArchiveS3Upload(job *s3UploadJob, g Game, admin User, ip, objectKey string, target *s3Target) {
	kind := normalizeStorageKind(g.StorageKind)
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.LongOperationTimeout())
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
	// Hash the archive concurrently with the network upload; verification
	// only needs the result after the object is uploaded. This hides the
	// whole-file MD5 pass behind the S3 transfer.
	type hashResult struct {
		etags []string
		err   error
	}
	hashCh := make(chan hashResult, 1)
	go func() {
		_, etags, err := localFileHashes(g.RootPath, size)
		hashCh <- hashResult{etags: etags, err: err}
	}()
	reader := &uploadProgressFile{f: f, onBytes: func(done int64) {
		job.update(func(p *S3UploadProgress) { p.ProcessedBytes = done })
	}}
	if err := target.svc.Upload(ctx, bucket, objectKey, reader, size); err != nil {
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
	meta, err := target.svc.HeadObject(verifyCtx, bucket, objectKey)
	if err != nil {
		fail(fmt.Errorf("核对已上传压缩包失败：%w", err))
		return
	}
	if meta.Size != size {
		fail(fmt.Errorf("校验失败：对象大小不一致（本地 %d，远端 %d）", size, meta.Size))
		return
	}
	hashed := <-hashCh
	if hashed.err != nil {
		fail(fmt.Errorf("读取本地压缩包失败：%w", hashed.err))
		return
	}
	if etagLooksLikeMD5(meta.ETag) && !s3ETagMatches(meta.ETag, hashed.etags) {
		fail(errors.New("校验失败：对象内容哈希不一致"))
		return
	}
	cache := newPackRuntimeCache(a.cfg)
	src := newS3PackSource(target.svc, bucket, objectKey)
	var metaGame scannedMeta
	var ok bool
	if kind == storageKindPack() {
		metaGame, ok = detectGameFS(verifyCtx, newPackGameFS(src, cache, "", a.cfg.S3CacheEntryLimit()), filepath.Base(objectKey))
	} else {
		metaGame, ok, err = detectDirectArchiveGameFS(verifyCtx, newArchiveGameFSForKind(kind, src, cache, "", a.cfg.S3CacheEntryLimit()), filepath.Base(objectKey))
		if err != nil {
			fail(fmt.Errorf("校验已上传压缩包失败：%w", err))
			return
		}
	}
	if !ok {
		fail(errors.New("校验失败：上传的对象不是可识别的游戏压缩包"))
		return
	}
	webPrefix := metaGame.WebPrefix
	if err := a.store.SwitchGameStorageArchiveBackend(g.ID, target.backendID, kind, rootURL, packPathDisplay(rootURL, webPrefix), webPrefix); err != nil {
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
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	writeJSON(w, 200, a.checkGameStorage(ctx, g))
}

// checkGameStorage validates that the configured storage for g is reachable
// and contains the engine's index and core script.
func (a *App) checkGameStorage(ctx context.Context, g Game) StorageCheck {
	kind := normalizeStorageKind(g.StorageKind)
	resp := StorageCheck{StorageKind: kind, RootPath: g.RootPath}
	if kind == storageKindS3() && g.BackendID == 0 && (!a.cfg.S3Configured() || a.s3 == nil) {
		resp.Error = "对象存储未配置"
		return resp
	}
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		resp.Error = storageStatusMessage(err)
		return resp
	}
	webRel := gameWebPrefix(g)
	indexRel := joinGameRel(webRel, "index.html")
	coreRel := joinGameRel(webRel, "js/rpg_core.js")
	if g.Engine == "mz" {
		coreRel = joinGameRel(webRel, "js/rmmz_core.js")
	}
	indexExists := true
	if _, err := gfs.Stat(ctx, indexRel); err != nil {
		if isStorageUnavailable(err) {
			log.Printf("storage check failed for game #%d: %v", g.ID, err)
			resp.Error = "无法访问该存储源"
			return resp
		}
		indexExists = false
	}
	coreExists := true
	if _, err := gfs.Stat(ctx, coreRel); err != nil {
		if isStorageUnavailable(err) {
			log.Printf("storage check failed for game #%d: %v", g.ID, err)
			resp.Error = "无法访问该存储源"
			return resp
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
	return resp
}
