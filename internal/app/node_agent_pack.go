package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"rpgmaker-online/internal/nodeproto"
	"rpgmaker-online/internal/packfmt"
)

const nodeStreamQueueMaxBytes = 2 << 20

const nodePackChunkSize = 64 << 10

var nodePackChunkPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, nodePackChunkSize)
		return &b
	},
}

type packChunk struct {
	data []byte
	buf  *[]byte
}

func releasePackChunk(c *packChunk) {
	if c == nil || c.buf == nil {
		return
	}
	*c.buf = (*c.buf)[:0]
	nodePackChunkPool.Put(c.buf)
	c.buf = nil
	c.data = nil
}

// packChunkQueue is a bounded byte queue connecting the streaming pack writer
// to the transport reader. Write blocks when the unread buffer is full, giving
// natural backpressure without keeping the whole pack in memory.
type packChunkQueue struct {
	mu       sync.Mutex
	cond     *sync.Cond
	chunks   []packChunk
	buffered int64
	max      int64
	closed   bool
	err      error
}

func newPackChunkQueue(max int64) *packChunkQueue {
	q := &packChunkQueue{max: max}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *packChunkQueue) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > nodePackChunkSize {
			chunk = chunk[:nodePackChunkSize]
		}
		q.mu.Lock()
		for !q.closed && q.buffered >= q.max {
			q.cond.Wait()
		}
		if q.closed {
			q.mu.Unlock()
			return total, io.ErrClosedPipe
		}
		buf := nodePackChunkPool.Get().(*[]byte)
		data := append((*buf)[:0], chunk...)
		*buf = data
		q.chunks = append(q.chunks, packChunk{data: data, buf: buf})
		q.buffered += int64(len(chunk))
		q.cond.Broadcast()
		q.mu.Unlock()
		total += len(chunk)
		p = p[len(chunk):]
	}
	return total, nil
}

func (q *packChunkQueue) Read(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.chunks) == 0 {
		if q.closed {
			if q.err != nil {
				return 0, q.err
			}
			return 0, io.EOF
		}
		q.cond.Wait()
	}
	chunk := &q.chunks[0]
	n := copy(p, chunk.data)
	if n == len(chunk.data) {
		q.chunks = q.chunks[1:]
		releasePackChunk(chunk)
	} else {
		chunk.data = chunk.data[n:]
	}
	q.buffered -= int64(n)
	q.cond.Broadcast()
	return n, nil
}

func (q *packChunkQueue) CloseWithError(err error) {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		q.err = err
		q.cond.Broadcast()
	}
	q.mu.Unlock()
}

type nodePackJob struct {
	mu     sync.Mutex
	view   nodeproto.PackJob
	cancel context.CancelFunc

	queue      *packChunkQueue
	streamUsed bool
	cachePath  string
}

func (j *nodePackJob) update(fn func(*nodeproto.PackJob)) {
	j.mu.Lock()
	fn(&j.view)
	j.mu.Unlock()
}

func (j *nodePackJob) snapshot() nodeproto.PackJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.view
}

func (j *nodePackJob) setCancel(cancel context.CancelFunc) {
	j.mu.Lock()
	j.cancel = cancel
	j.mu.Unlock()
}

func (j *nodePackJob) cancelJob() {
	j.mu.Lock()
	cancel := j.cancel
	q := j.queue
	j.mu.Unlock()
	if q != nil {
		q.CloseWithError(context.Canceled)
	}
	if cancel != nil {
		cancel()
	}
}

func (j *nodePackJob) finish(state string, err error) {
	nowUnix := now()
	errMsg := ""
	rpcErr := error(nil)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			state = "canceled"
		}
		errMsg = err.Error()
		if state == "canceled" {
			errMsg = "任务已取消"
		}
		rpcErr = err
		if errors.Is(err, context.Canceled) {
			rpcErr = context.Canceled
		}
	}
	j.mu.Lock()
	j.view.State = state
	j.view.Error = truncateUTF8(errMsg, 500)
	j.view.FinishedAt = nowUnix
	j.cancel = nil
	q := j.queue
	j.mu.Unlock()
	if q != nil {
		q.CloseWithError(rpcErr)
	}
}

type nodeStreamReader struct {
	job *nodePackJob
	q   *packChunkQueue
}

func (r *nodeStreamReader) Read(p []byte) (int, error) { return r.q.Read(p) }

func (r *nodeStreamReader) Close() error {
	snap := r.job.snapshot()
	if snap.State == "running" {
		r.job.cancelJob()
	} else if snap.State == "failed" || snap.State == "canceled" {
		// cleanup is handled by the job itself.
	}
	return nil
}

func (j *nodePackJob) attachStreamReader() (io.ReadCloser, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.view.Mode != "stream" {
		return nil, nodeproto.Errorf(nodeproto.CodeConflict, "该打包任务不是流式模式")
	}
	if j.streamUsed {
		return nil, nodeproto.Errorf(nodeproto.CodeConflict, "流式打包输出已被读取")
	}
	if j.queue == nil {
		return nil, nodeproto.Errorf(nodeproto.CodeUnavailable, "打包流不可用")
	}
	j.streamUsed = true
	return &nodeStreamReader{job: j, q: j.queue}, nil
}

func (j *nodePackJob) openDownload(offset int64) (any, io.ReadCloser, error) {
	j.mu.Lock()
	snap := j.view
	path := j.cachePath
	j.mu.Unlock()
	if snap.Mode != "cached" {
		return nil, nil, nodeproto.Errorf(nodeproto.CodeConflict, "该打包任务不是缓存模式")
	}
	if snap.State != "done" {
		return nil, nil, nodeproto.Errorf(nodeproto.CodeConflict, "打包任务尚未完成")
	}
	if path == "" {
		return nil, nil, nodeproto.Errorf(nodeproto.CodeNotFound, "打包缓存不存在")
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nodeproto.Errorf(nodeproto.CodeNotFound, "打包缓存不存在")
		}
		return nil, nil, nodeproto.Errorf(nodeproto.CodeUnavailable, "读取打包缓存失败：%v", err)
	}
	if offset < 0 {
		offset = 0
	}
	if offset > snap.Size {
		_ = f.Close()
		return nil, nil, nodeproto.Errorf(nodeproto.CodeInvalid, "下载偏移超出文件大小")
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, nil, nodeproto.Errorf(nodeproto.CodeInternal, "定位打包缓存失败：%v", err)
		}
	}
	return nodeproto.FileMeta{Size: snap.Size, ModTime: snap.FinishedAt * int64(time.Second)}, f, nil
}

func (a *nodeAgent) lookupJob(id string) (*nodePackJob, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "缺少打包任务 ID")
	}
	a.jobsMu.Lock()
	job := a.jobs[id]
	a.jobsMu.Unlock()
	if job == nil {
		return nil, nodeproto.Errorf(nodeproto.CodeNotFound, "打包任务不存在")
	}
	return job, nil
}

func (a *nodeAgent) deleteJob(id string) error {
	job, err := a.lookupJob(id)
	if err != nil {
		return err
	}
	job.cancelJob()
	a.jobsMu.Lock()
	delete(a.jobs, id)
	a.jobsMu.Unlock()
	job.mu.Lock()
	cachePath := job.cachePath
	job.cachePath = ""
	job.mu.Unlock()
	if cachePath != "" {
		_ = os.Remove(cachePath)
	}
	return nil
}

func (a *nodeAgent) closeAllPackJobs() {
	a.jobsMu.Lock()
	jobs := make([]*nodePackJob, 0, len(a.jobs))
	for _, j := range a.jobs {
		jobs = append(jobs, j)
	}
	a.jobsMu.Unlock()
	for _, j := range jobs {
		j.cancelJob()
	}
}

func (a *nodeAgent) startPack(req nodeproto.PackRequest) (*nodePackJob, error) {
	mode := strings.TrimSpace(req.Mode)
	if mode != "stream" && mode != "cached" {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "不支持的传输模式：%s", req.Mode)
	}
	compress := normalizePackCompress(req.Compress)
	if compress == "" {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "不支持的压缩模式：%s", req.Compress)
	}
	if req.ChunkKB < 0 || req.ChunkKB > 4096 || (req.ChunkKB > 0 && req.ChunkKB < 16) {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "分块大小无效（0 表示自动，或 16–4096 KiB）")
	}
	if req.Level < 0 || req.Level > 22 {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "压缩级别无效（0 表示默认，或 1–22）")
	}
	if req.DictLevel < 0 || req.DictLevel > 22 {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "字典训练级别无效（0 表示最快默认，或 1–22）")
	}
	if req.MaxCompressMB < 0 || req.MaxCompressMB > maxPackCompressMB {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "最大压缩文件大小无效（0 表示默认，或 1–65536 MiB）")
	}
	_, root, _, rootErr := a.resolveRoot(req.Root)
	if rootErr != nil {
		return nil, rootErr
	}
	rel, ok := cleanGameRel(req.Path)
	if !ok {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "路径无效")
	}
	srcAbs := root
	if rel != "" {
		srcAbs = filepath.Join(root, filepath.FromSlash(rel))
	}
	if _, ok := relativeWithinRoot(root, srcAbs); !ok {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "路径必须位于根目录内")
	}
	st, err := os.Stat(srcAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nodeproto.Errorf(nodeproto.CodeNotFound, "游戏目录不存在")
		}
		return nil, nodeproto.Errorf(nodeproto.CodeUnavailable, "无法访问游戏目录：%v", err)
	}
	if !st.IsDir() {
		return nil, nodeproto.Errorf(nodeproto.CodeInvalid, "仅支持转换存储节点上的游戏目录")
	}

	id := randomNodeJobID()
	job := &nodePackJob{view: nodeproto.PackJob{
		ID: id, State: "running", Mode: mode, StartedAt: now(),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	job.setCancel(cancel)
	if mode == "stream" {
		job.queue = newPackChunkQueue(nodeStreamQueueMaxBytes)
	} else {
		a.cleanupPackCache()
	}
	a.jobsMu.Lock()
	a.jobs[id] = job
	a.jobsMu.Unlock()
	writeOpts := packWriteOptions{
		Compress:         compress,
		ChunkSize:        int64(req.ChunkKB) << 10,
		Level:            req.Level,
		DictLevel:        req.DictLevel,
		MaxCompressBytes: int64(req.MaxCompressMB) << 20,
		NoSync:           req.NoSync,
	}
	workers := req.PrefetchWorkers
	if workers < 0 {
		workers = 0
	}
	if workers > 32 {
		workers = 32
	}
	maxFile := int64(req.PrefetchMaxKB) << 10
	if maxFile <= 0 {
		maxFile = defaultPackPrefetchMaxFile
	}
	opts := packBuildOptions{
		Write:           writeOpts,
		Force:           true,
		PrefetchWorkers: workers,
		PrefetchMaxFile: maxFile,
		Progress: func(files int, bytes int64) {
			job.update(func(p *nodeproto.PackJob) {
				p.ProcessedFiles = files
				p.ProcessedBytes = bytes
			})
		},
	}
	if mode == "stream" {
		go a.runStreamPackJob(ctx, job, srcAbs, opts)
	} else {
		go a.runCachedPackJob(ctx, job, srcAbs, opts)
	}
	return job, nil
}

func (a *nodeAgent) runStreamPackJob(ctx context.Context, job *nodePackJob, srcAbs string, opts packBuildOptions) {
	defer func() {
		if r := recover(); r != nil {
			job.finish("failed", rpcErrorFromAny(r))
		}
	}()
	writeOpts := opts.Write
	sampleDict := writeOpts.Compress != "none" && len(writeOpts.Dict) == 0
	dummy := filepath.Join(a.cfg.CacheDir, ".stream-out-"+job.view.ID+".rmopk")
	scan, err := scanPackDirectory(ctx, srcAbs, dummy, sampleDict, writeOpts.DictLevel)
	if err != nil {
		job.finish("failed", err)
		return
	}
	meta, ok := detectGameFromPackScan(ctx, srcAbs, scan)
	if !ok {
		job.finish("failed", errors.New("未检测到 RPG Maker MV / MZ 游戏"))
		return
	}
	if sampleDict {
		writeOpts.Dict = scan.dictionary
	}
	sw, err := packfmt.NewStreamWriter(job.queue, writeOpts)
	if err != nil {
		job.finish("failed", err)
		return
	}
	progress := newPackProgressBatcher(opts.Progress, packProgressBatchInterval, packProgressBatchFiles)
	defer progress.Flush()
	sw.Progress = progress.Report
	opts.Write = writeOpts
	err = packDirectoryItems(ctx, sw, scan, opts)
	progress.Flush()
	if err == nil {
		err = sw.Finalize()
	}
	if err != nil {
		sw.Abort()
		job.finish("failed", err)
		return
	}
	header := sw.FinalHeader()
	if len(header) == 0 {
		job.finish("failed", errors.New("流式打包未生成文件头"))
		return
	}
	var totalBytes int64
	var storedBytes int64
	for _, e := range sw.Entries {
		totalBytes += e.Size
		storedBytes += e.CompSize
	}
	job.update(func(p *nodeproto.PackJob) {
		p.Header = header
		p.Files = len(sw.Entries)
		p.TotalBytes = totalBytes
		p.StoredBytes = storedBytes
		p.WebPrefix = meta.WebPrefix
		p.Engine = meta.Engine
		p.Name = meta.Name
	})
	job.finish("done", nil)
}

func (a *nodeAgent) runCachedPackJob(ctx context.Context, job *nodePackJob, srcAbs string, opts packBuildOptions) {
	defer func() {
		if r := recover(); r != nil {
			job.finish("failed", rpcErrorFromAny(r))
		}
	}()
	if err := os.MkdirAll(a.cfg.CacheDir, 0o755); err != nil {
		job.finish("failed", err)
		return
	}
	snap := job.snapshot()
	cachePath := filepath.Join(a.cfg.CacheDir, snap.ID+".rmopk")
	job.mu.Lock()
	job.cachePath = cachePath
	job.mu.Unlock()
	opts.Force = true
	opts.DisableDictionary = false
	progress := newPackProgressBatcher(opts.Progress, packProgressBatchInterval, packProgressBatchFiles)
	defer progress.Flush()
	opts.Progress = progress.Report
	res, err := PackToFile(ctx, srcAbs, cachePath, opts)
	progress.Flush()
	if err != nil {
		_ = os.Remove(cachePath)
		job.finish("failed", err)
		return
	}
	sum, size, err := sha256File(cachePath)
	if err != nil {
		_ = os.Remove(cachePath)
		job.finish("failed", err)
		return
	}
	job.update(func(p *nodeproto.PackJob) {
		p.Files = res.Files
		p.TotalBytes = res.TotalBytes
		p.StoredBytes = res.StoredBytes
		p.Size = size
		p.SHA256 = sum
		p.WebPrefix = res.WebPrefix
		p.Engine = res.Engine
		p.Name = res.Name
	})
	job.finish("done", nil)
}

func rpcErrorFromAny(v any) error {
	if err, ok := v.(error); ok {
		return err
	}
	return errors.New("打包任务异常终止")
}

// cleanupPackCache removes expired cached packs and enforces the byte cap,
// evicting the least recently used finished cache files first.
func (a *nodeAgent) cleanupPackCache() {
	entries, err := os.ReadDir(a.cfg.CacheDir)
	if err != nil {
		return
	}
	ttl := time.Duration(a.cfg.CacheTTLHours) * time.Hour
	cutoff := time.Now().Add(-ttl)
	type cacheFile struct {
		path string
		size int64
		mod  time.Time
	}
	active := map[string]bool{}
	a.jobsMu.Lock()
	for id, j := range a.jobs {
		if j.snapshot().State == "running" {
			active[id+".rmopk"] = true
		}
	}
	a.jobsMu.Unlock()
	var files []cacheFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if filepath.Ext(name) != ".rmopk" {
			continue
		}
		info, err := e.Info()
		if err != nil || active[name] {
			continue
		}
		p := filepath.Join(a.cfg.CacheDir, name)
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(p)
			continue
		}
		files = append(files, cacheFile{path: p, size: info.Size(), mod: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	var total int64
	maxBytes := int64(a.cfg.CacheMaxMB) << 20
	for _, f := range files {
		if total+f.size > maxBytes {
			_ = os.Remove(f.path)
			continue
		}
		total += f.size
	}
}

// scanGameFS answers Stat probes from the entries collected by
// scanPackDirectory, avoiding a second filesystem pass during node-side
// streaming game detection. File reads still use the local filesystem.
type scanGameFS struct {
	*localGameFS
	files map[string]gameFileInfo
}

func (s *scanGameFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	clean, ok := cleanGameRel(rel)
	if !ok || clean == "" {
		return gameFileInfo{}, errGameFileNotFound
	}
	info, ok := s.files[clean]
	if !ok {
		return gameFileInfo{}, errGameFileNotFound
	}
	return info, nil
}

func detectGameFromPackScan(ctx context.Context, srcAbs string, scan *packDirScan) (scannedMeta, bool) {
	files := make(map[string]gameFileInfo, len(scan.items))
	for i := range scan.items {
		it := scan.items[i]
		files[it.entry] = gameFileInfo{Size: it.size, ModTime: it.modTime}
	}
	gfs := &scanGameFS{localGameFS: newLocalGameFS(srcAbs, ""), files: files}
	return detectGameFS(ctx, gfs, filepath.Base(srcAbs))
}
