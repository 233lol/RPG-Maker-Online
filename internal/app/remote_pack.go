package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"rpgmaker-online/internal/nodeproto"
)

// remotePackSink receives streamed .rmopk bytes and writes them directly to
// the final delivery target (local file or SMB staging file), without creating
// a local pack cache on the main program.
type remotePackSink interface {
	io.Writer
	// PatchHeader writes the finalized pack header at offset 0 and closes the
	// staging output. Used by stream mode, where the header is only known after
	// conversion finishes.
	PatchHeader(header []byte) error
	// Finalize syncs and closes a complete pack received from a cached job.
	Finalize() error
	PackSource() packSource
	Commit(ctx context.Context) error
	Abort()
	PackPath() string
}

// remotePackSinkBufferSize batches the many small writes produced by
// io.Copy/stream readers before hitting the delivery writer. Network targets
// (SMB in particular) issue one synchronous round trip per Write, so writing
// 32 KiB chunks directly cuts throughput by several times.
const remotePackSinkBufferSize = 1 << 20

const remotePackStreamCopyBufferSize = 256 << 10

var remotePackStreamCopyPool = sync.Pool{
	New: func() any {
		b := make([]byte, remotePackStreamCopyBufferSize)
		return &b
	},
}

func copyRemotePackStream(dst io.Writer, src io.Reader) (int64, error) {
	buf := remotePackStreamCopyPool.Get().(*[]byte)
	defer remotePackStreamCopyPool.Put(buf)
	return io.CopyBuffer(dst, src, *buf)
}

type packSinkBuffer struct {
	dst io.Writer
	buf []byte
}

func (b *packSinkBuffer) write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		if len(b.buf) == 0 && len(p) >= remotePackSinkBufferSize {
			n, err := b.dst.Write(p)
			total += n
			if err != nil {
				return total, err
			}
			if n != len(p) {
				return total, io.ErrShortWrite
			}
			p = p[n:]
			continue
		}
		if b.buf == nil {
			b.buf = make([]byte, 0, remotePackSinkBufferSize)
		}
		space := remotePackSinkBufferSize - len(b.buf)
		take := len(p)
		if take > space {
			take = space
		}
		b.buf = append(b.buf, p[:take]...)
		total += take
		p = p[take:]
		if len(b.buf) >= remotePackSinkBufferSize {
			if err := b.flush(); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func (b *packSinkBuffer) flush() error {
	if len(b.buf) == 0 {
		return nil
	}
	data := b.buf
	b.buf = b.buf[:0]
	n, err := b.dst.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return err
}

type localPackSink struct {
	tmpPath   string
	finalPath string
	f         *os.File
	out       packSinkBuffer
	noSync    bool
	written   int64
	closed    bool
	committed bool
}

func newLocalPackSink(finalPath string, noSync bool) (*localPackSink, error) {
	dir := filepath.Dir(finalPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".rmopk-remote-*.tmp")
	if err != nil {
		return nil, err
	}
	s := &localPackSink{tmpPath: f.Name(), finalPath: finalPath, f: f, noSync: noSync}
	s.out.dst = f
	return s, nil
}

func (s *localPackSink) Write(p []byte) (int, error) {
	n, err := s.out.write(p)
	s.written += int64(n)
	return n, err
}

func (s *localPackSink) PatchHeader(header []byte) error {
	if len(header) != packHeaderSize {
		return fmt.Errorf("压缩包文件头长度无效（%d）", len(header))
	}
	if err := s.out.flush(); err != nil {
		return err
	}
	if _, err := s.f.WriteAt(header, 0); err != nil {
		return err
	}
	if err := s.f.Truncate(s.written); err != nil {
		return err
	}
	if !s.noSync {
		if err := s.f.Sync(); err != nil {
			return err
		}
	}
	s.closed = true
	return s.f.Close()
}

func (s *localPackSink) Finalize() error {
	if s.closed {
		return nil
	}
	if err := s.out.flush(); err != nil {
		return err
	}
	if !s.noSync {
		if err := s.f.Sync(); err != nil {
			return err
		}
	}
	s.closed = true
	return s.f.Close()
}

func (s *localPackSink) PackSource() packSource { return newLocalPackSource(s.tmpPath) }

func (s *localPackSink) Commit(ctx context.Context) error {
	if !s.closed {
		if err := s.Finalize(); err != nil {
			return err
		}
	}
	if err := os.Rename(s.tmpPath, s.finalPath); err != nil {
		return err
	}
	s.committed = true
	return nil
}

func (s *localPackSink) Abort() {
	if !s.closed {
		_ = s.f.Close()
		s.closed = true
	}
	if !s.committed {
		_ = os.Remove(s.tmpPath)
	}
}

func (s *localPackSink) PackPath() string { return s.finalPath }

type smbPackSink struct {
	svc       *smbService
	tmpKey    string
	finalKey  string
	out       *smbOutputFile
	buf       packSinkBuffer
	noSync    bool
	written   int64
	closed    bool
	committed bool
}

func newSMBPackSink(ctx context.Context, delivery *packDelivery, noSync bool) (*smbPackSink, error) {
	tmpKey := delivery.smbKey + ".tmp"
	out, err := delivery.smb.svc.OpenOutput(ctx, tmpKey)
	if err != nil {
		return nil, err
	}
	s := &smbPackSink{svc: delivery.smb.svc, tmpKey: tmpKey, finalKey: delivery.smbKey, out: out, noSync: noSync}
	s.buf.dst = out
	return s, nil
}

func (s *smbPackSink) Write(p []byte) (int, error) {
	n, err := s.buf.write(p)
	s.written += int64(n)
	return n, err
}

func (s *smbPackSink) PatchHeader(header []byte) error {
	if len(header) != packHeaderSize {
		return fmt.Errorf("压缩包文件头长度无效（%d）", len(header))
	}
	if err := s.buf.flush(); err != nil {
		return err
	}
	if _, err := s.out.WriteAt(header, 0); err != nil {
		return err
	}
	if err := s.out.Truncate(s.written); err != nil {
		return err
	}
	if !s.noSync {
		if err := s.out.Sync(); err != nil {
			return err
		}
	}
	s.closed = true
	return s.out.Close()
}

func (s *smbPackSink) Finalize() error {
	if s.closed {
		return nil
	}
	if err := s.buf.flush(); err != nil {
		return err
	}
	if !s.noSync {
		if err := s.out.Sync(); err != nil {
			return err
		}
	}
	s.closed = true
	return s.out.Close()
}

func (s *smbPackSink) PackSource() packSource { return newSMBPackSource(s.svc, s.tmpKey) }

func (s *smbPackSink) Commit(ctx context.Context) error {
	if !s.closed {
		if err := s.Finalize(); err != nil {
			return err
		}
	}
	if err := s.svc.Rename(ctx, s.tmpKey, s.finalKey); err != nil {
		return fmt.Errorf("提交压缩包到 SMB 失败：%w", err)
	}
	s.committed = true
	return nil
}

func (s *smbPackSink) Abort() {
	if !s.closed {
		_ = s.out.CloseDiscard()
		s.closed = true
	}
	if !s.committed {
		rmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.svc.Remove(rmCtx, s.tmpKey); err != nil {
			log.Printf("remove SMB pack temp %s failed: %v", s.tmpKey, err)
		}
	}
}

func (s *smbPackSink) PackPath() string { return s.finalKey }

func (a *App) newRemotePackSink(ctx context.Context, delivery *packDelivery, buildPath string, noSync bool) (remotePackSink, error) {
	switch delivery.kind {
	case storageBackendKindLocal:
		return newLocalPackSink(buildPath, noSync)
	case storageBackendKindSMB:
		return newSMBPackSink(ctx, delivery, noSync)
	case storageBackendKindRemote:
		if delivery.remote == nil {
			return nil, errors.New("远程打包目标缺少存储节点配置")
		}
		client, err := delivery.remote.client(a)
		if err != nil {
			return nil, err
		}
		return newRemoteNodePackSink(ctx, a, client, delivery), nil
	default:
		return nil, fmt.Errorf("打包目标 %s 不支持直接写入", delivery.kind)
	}
}

// remoteNodePackSink streams bytes into a staging file on a remote storage
// node using bounded chunked writes, then atomically moves it into place.
type remoteNodePackSink struct {
	ctx       context.Context
	client    nodeClient
	app       *App
	target    *remoteTarget
	root      string
	tmpKey    string
	finalKey  string
	buf       bytes.Buffer
	written   int64
	started   bool
	closed    bool
	committed bool
}

func newRemoteNodePackSink(ctx context.Context, app *App, client nodeClient, delivery *packDelivery) *remoteNodePackSink {
	return &remoteNodePackSink{
		ctx: ctx, client: client, app: app, target: delivery.remote, root: delivery.remote.rootName(),
		tmpKey: delivery.remoteKey + ".tmp", finalKey: delivery.remoteKey,
	}
}

func (s *remoteNodePackSink) flush() error {
	if s.buf.Len() == 0 {
		return nil
	}
	data := append([]byte(nil), s.buf.Bytes()...)
	if err := s.client.Write(s.ctx, s.root, s.tmpKey, s.written, !s.started, data); err != nil {
		return err
	}
	s.started = true
	s.written += int64(len(data))
	s.buf.Reset()
	return nil
}

func (s *remoteNodePackSink) Write(p []byte) (int, error) {
	const chunkSize = 512 << 10
	n, err := s.buf.Write(p)
	if err != nil {
		return n, err
	}
	for s.buf.Len() >= chunkSize {
		if err := s.flush(); err != nil {
			return n, err
		}
	}
	return n, nil
}

func (s *remoteNodePackSink) PatchHeader(header []byte) error {
	if len(header) != packHeaderSize {
		return fmt.Errorf("压缩包文件头长度无效（%d）", len(header))
	}
	if err := s.flush(); err != nil {
		return err
	}
	if err := s.client.Write(s.ctx, s.root, s.tmpKey, 0, false, header); err != nil {
		return err
	}
	s.closed = true
	return nil
}

func (s *remoteNodePackSink) Finalize() error {
	if s.closed {
		return nil
	}
	if err := s.flush(); err != nil {
		return err
	}
	s.closed = true
	return nil
}

func (s *remoteNodePackSink) PackSource() packSource {
	return newRemotePackSource(s.target, s.client, s.root, s.tmpKey)
}

func (s *remoteNodePackSink) Commit(ctx context.Context) error {
	if !s.closed {
		if err := s.Finalize(); err != nil {
			return err
		}
	}
	if err := s.client.Move(ctx, s.root, s.tmpKey, s.finalKey); err != nil {
		return fmt.Errorf("提交压缩包到存储节点失败：%w", nodeStorageErr(err))
	}
	s.committed = true
	return nil
}

func (s *remoteNodePackSink) Abort() {
	if s.committed {
		return
	}
	rmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = s.client.Delete(rmCtx, s.root, s.tmpKey)
}

func (s *remoteNodePackSink) PackPath() string { return s.finalKey }

// chooseRemotePackMode implements the automatic transfer-mode selection:
// targets that accept direct random-access writes use streaming; S3 and
// sequential-only SMB targets use the node-side cached pack so the main
// program never stores a local pack file.
func chooseRemotePackMode(target *remoteTarget, delivery *packDelivery) (string, error) {
	canStream := remoteSupportsStream(delivery)
	switch target.packMode() {
	case "stream":
		if !canStream {
			return "", errors.New("当前打包目标不支持流式直写（S3 或顺序写 SMB），请改用 auto 或 cached 模式")
		}
		return "stream", nil
	case "cached":
		return "cached", nil
	default:
		if canStream {
			return "stream", nil
		}
		return "cached", nil
	}
}

func (a *App) runRemotePackJob(job *packJob, g Game, admin User, ip, buildPath string, target *remoteTarget, client nodeClient, root, rel string, delivery *packDelivery, writeOpts packWriteOptions, chunkKB int) {
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.LongOperationTimeout())
	job.setCancel(cancel)
	defer cancel()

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

	mode, err := chooseRemotePackMode(target, delivery)
	if err != nil {
		fail(err)
		return
	}
	job.update(func(p *PackJob) { p.TransferMode = mode })

	req := nodeproto.PackRequest{
		Root: root, Path: rel, Compress: writeOpts.Compress,
		ChunkKB: chunkKB, Level: writeOpts.Level, DictLevel: writeOpts.DictLevel, Mode: mode,
		MaxCompressMB:   int(writeOpts.MaxCompressBytes >> 20),
		NoSync:          writeOpts.NoSync,
		PrefetchWorkers: a.cfg.EffectivePackPrefetchWorkers(),
		PrefetchMaxKB:   int(a.cfg.PackPrefetchMaxFile() >> 10),
	}
	nj, err := client.PackStart(ctx, req)
	if err != nil {
		fail(fmt.Errorf("启动存储节点打包失败：%w", err))
		return
	}
	jobID := nj.ID
	deleteRemoteJob := func() {
		dctx, dcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dcancel()
		if err := client.PackDelete(dctx, jobID); err != nil {
			log.Printf("pack game %d: delete remote pack job %s failed: %v", g.ID, jobID, err)
		}
	}
	cancelRemoteJob := func() {
		if ctx.Err() == nil {
			return
		}
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		_ = client.PackCancel(cctx, jobID)
	}
	defer cancelRemoteJob()

	updateProgress := func(st nodeproto.PackJob) {
		job.update(func(p *PackJob) {
			if st.ProcessedFiles > 0 || p.ProcessedFiles == 0 {
				p.ProcessedFiles = st.ProcessedFiles
			}
			if st.ProcessedBytes > 0 || p.ProcessedBytes == 0 {
				p.ProcessedBytes = st.ProcessedBytes
			}
		})
	}
	waitJobDone := func() (nodeproto.PackJob, error) {
		for {
			st, err := client.PackStatus(ctx, jobID)
			if err != nil {
				if ctx.Err() != nil {
					return st, ctx.Err()
				}
				return st, fmt.Errorf("查询存储节点打包状态失败：%w", err)
			}
			updateProgress(st)
			switch st.State {
			case "done":
				return st, nil
			case "failed", "canceled":
				msg := st.Error
				if msg == "" {
					msg = "存储节点打包失败"
				}
				if st.State == "canceled" {
					return st, context.Canceled
				}
				return st, errors.New(msg)
			}
			select {
			case <-ctx.Done():
				return st, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
	}

	var status nodeproto.PackJob
	switch mode {
	case "stream":
		status, err = a.runRemoteStreamPack(ctx, job, client, jobID, delivery, buildPath, writeOpts.NoSync, updateProgress, waitJobDone)
	case "cached":
		status, err = a.runRemoteCachedPack(ctx, g, job, client, jobID, delivery, buildPath, writeOpts.NoSync, updateProgress, waitJobDone)
	default:
		err = fmt.Errorf("不支持的传输模式：%s", mode)
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
			markCanceled()
			return
		}
		fail(err)
		return
	}
	// The node cache can be dropped once delivery has fully succeeded.
	deleteRemoteJob()
	a.clearGameCaches()
	rebuild := job.snapshot().Rebuild
	if rebuild {
		a.finishPackRebuild(g.ID)
	}
	job.update(func(p *PackJob) {
		p.Status = "done"
		p.TotalFiles = status.Files
		p.TotalBytes = status.TotalBytes
		p.StoredBytes = status.StoredBytes
		p.WebRoot = packPathDisplay(delivery.rootPath, status.WebPrefix)
		p.FinishedAt = now()
	})
	a.addPackJobHistory(job.snapshot())
	if rebuild {
		detail := fmt.Sprintf("%s：存储节点重新生成压缩包 %d 个文件（%d 字节，包体 %d 字节，%s 模式）→ %s",
			g.Name, status.Files, status.TotalBytes, status.StoredBytes, mode, delivery.rootPath)
		a.store.AddAudit(&admin.ID, admin.Username, "game_pack_rebuild", detail, ip)
		log.Printf("game %s (#%d) regenerated pack on storage node %s: %s (%s, %d files)", g.Name, g.ID, target.cfg.NodeID, delivery.rootPath, mode, status.Files)
		return
	}
	detail := fmt.Sprintf("%s：存储节点打包 %d 个文件（%d 字节，包体 %d 字节，%s 模式）并切换到 %s",
		g.Name, status.Files, status.TotalBytes, status.StoredBytes, mode, delivery.rootPath)
	a.store.AddAudit(&admin.ID, admin.Username, "game_pack", detail, ip)
	log.Printf("game %s (#%d) converted to pack on storage node %s: %s (%s, %d files)", g.Name, g.ID, target.cfg.NodeID, delivery.rootPath, mode, status.Files)
}

// validateReceivedPack checks the received pack index and game detection.
func (a *App) validateReceivedPack(ctx context.Context, src packSource, displayName string, wantFiles int, wantTotal int64) (scannedMeta, error) {
	idx, err := loadPackIndexUncached(ctx, src)
	if err != nil {
		return scannedMeta{}, fmt.Errorf("收到的压缩包校验失败：%w", err)
	}
	if wantFiles > 0 && len(idx.Entries) != wantFiles {
		return scannedMeta{}, fmt.Errorf("收到的压缩包条目数不一致（期望 %d，实际 %d）", wantFiles, len(idx.Entries))
	}
	var total int64
	for i := range idx.Entries {
		total += idx.Entries[i].Size
	}
	if wantTotal > 0 && total != wantTotal {
		return scannedMeta{}, fmt.Errorf("收到的压缩包总大小不一致（期望 %d，实际 %d）", wantTotal, total)
	}
	pfs := newPackGameFS(src, a.packCache, "", 0)
	pfs.loadIndexFunc = func(context.Context) (*packIndex, error) { return idx, nil }
	meta, ok := detectGameFS(ctx, pfs, displayName)
	if !ok {
		return scannedMeta{}, errors.New("收到的压缩包不是可识别的游戏")
	}
	return meta, nil
}

func (a *App) runRemoteStreamPack(ctx context.Context, job *packJob, client nodeClient, jobID string, delivery *packDelivery, buildPath string, noSync bool, updateProgress func(nodeproto.PackJob), waitJobDone func() (nodeproto.PackJob, error)) (nodeproto.PackJob, error) {
	sink, err := a.newRemotePackSink(ctx, delivery, buildPath, noSync)
	if err != nil {
		return nodeproto.PackJob{}, err
	}
	defer sink.Abort()

	rc, err := client.PackStream(ctx, jobID)
	if err != nil {
		return nodeproto.PackJob{}, fmt.Errorf("打开存储节点打包流失败：%w", err)
	}

	// Poll progress while copying the live stream.
	stopPoll := make(chan struct{})
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPoll:
				return
			case <-ticker.C:
				if st, err := client.PackStatus(ctx, jobID); err == nil {
					updateProgress(st)
				}
			}
		}
	}()
	_, copyErr := copyRemotePackStream(sink, rc)
	_ = rc.Close()
	close(stopPoll)
	st, waitErr := waitJobDone()
	if copyErr != nil {
		if waitErr != nil && !errors.Is(waitErr, context.Canceled) {
			return nodeproto.PackJob{}, waitErr
		}
		return nodeproto.PackJob{}, fmt.Errorf("接收存储节点打包流失败：%w", copyErr)
	}
	if waitErr != nil {
		return nodeproto.PackJob{}, waitErr
	}
	if len(st.Header) != packHeaderSize {
		return nodeproto.PackJob{}, fmt.Errorf("存储节点返回的压缩包文件头长度无效（%d）", len(st.Header))
	}
	if err := sink.PatchHeader(st.Header); err != nil {
		return nodeproto.PackJob{}, fmt.Errorf("补写压缩包文件头失败：%w", err)
	}
	meta, err := a.validateReceivedPack(ctx, sink.PackSource(), path.Base(delivery.rootPath), st.Files, st.TotalBytes)
	if err != nil {
		return nodeproto.PackJob{}, err
	}
	st.WebPrefix = meta.WebPrefix
	st.Engine = meta.Engine
	st.Name = meta.Name
	if err := sink.Commit(ctx); err != nil {
		return nodeproto.PackJob{}, err
	}
	if err := a.switchPackDelivery(ctx, job, client, jobID, delivery, &st); err != nil {
		return nodeproto.PackJob{}, err
	}
	return st, nil
}

func (a *App) runRemoteCachedPack(ctx context.Context, g Game, job *packJob, client nodeClient, jobID string, delivery *packDelivery, buildPath string, noSync bool, updateProgress func(nodeproto.PackJob), waitJobDone func() (nodeproto.PackJob, error)) (nodeproto.PackJob, error) {
	// Wait until the node has finished converting and verified the cached pack.
	for {
		st, err := client.PackStatus(ctx, jobID)
		if err != nil {
			if ctx.Err() != nil {
				return nodeproto.PackJob{}, ctx.Err()
			}
			return nodeproto.PackJob{}, fmt.Errorf("查询存储节点打包状态失败：%w", err)
		}
		updateProgress(st)
		if st.State == "done" {
			break
		}
		if st.State == "failed" || st.State == "canceled" {
			if st.State == "canceled" {
				return nodeproto.PackJob{}, context.Canceled
			}
			msg := st.Error
			if msg == "" {
				msg = "存储节点打包失败"
			}
			return nodeproto.PackJob{}, errors.New(msg)
		}
		select {
		case <-ctx.Done():
			return nodeproto.PackJob{}, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	st, err := waitJobDone()
	if err != nil {
		return nodeproto.PackJob{}, err
	}
	if st.Size <= 0 {
		return nodeproto.PackJob{}, errors.New("存储节点缓存打包大小无效")
	}
	switch delivery.kind {
	case storageBackendKindS3:
		if err := a.deliverRemoteCachedToS3(ctx, g, client, jobID, delivery, &st); err != nil {
			return nodeproto.PackJob{}, err
		}
	case storageBackendKindSMB:
		if err := a.deliverRemoteCachedToSMB(ctx, g, client, jobID, delivery, &st); err != nil {
			return nodeproto.PackJob{}, err
		}
	case storageBackendKindRemote:
		if err := a.deliverRemoteCachedToRemote(ctx, g, client, jobID, delivery, &st); err != nil {
			return nodeproto.PackJob{}, err
		}
	case storageBackendKindLocal:
		sink, err := newLocalPackSink(buildPath, noSync)
		if err != nil {
			return nodeproto.PackJob{}, err
		}
		defer sink.Abort()
		rc, total, err := client.PackDownload(ctx, jobID, 0)
		if err != nil {
			return nodeproto.PackJob{}, fmt.Errorf("下载存储节点打包缓存失败：%w", err)
		}
		_, copyErr := copyRemotePackStream(sink, rc)
		_ = rc.Close()
		if copyErr != nil {
			return nodeproto.PackJob{}, fmt.Errorf("下载存储节点打包缓存失败：%w", copyErr)
		}
		if total > 0 && total != st.Size {
			return nodeproto.PackJob{}, fmt.Errorf("存储节点打包缓存大小不一致（%d/%d）", total, st.Size)
		}
		if err := sink.Finalize(); err != nil {
			return nodeproto.PackJob{}, err
		}
		meta, err := a.validateReceivedPack(ctx, sink.PackSource(), path.Base(delivery.rootPath), st.Files, st.TotalBytes)
		if err != nil {
			return nodeproto.PackJob{}, err
		}
		st.WebPrefix = meta.WebPrefix
		st.Engine = meta.Engine
		st.Name = meta.Name
		if err := sink.Commit(ctx); err != nil {
			return nodeproto.PackJob{}, err
		}
		if err := a.switchPackDelivery(ctx, job, client, jobID, delivery, &st); err != nil {
			return nodeproto.PackJob{}, err
		}
	default:
		return nodeproto.PackJob{}, fmt.Errorf("打包目标 %s 不支持后端缓存传输", delivery.kind)
	}
	return st, nil
}

func (a *App) deliverRemoteCachedToRemote(ctx context.Context, g Game, srcClient nodeClient, jobID string, delivery *packDelivery, st *nodeproto.PackJob) error {
	if delivery.remote == nil {
		return errors.New("远程打包目标缺少存储节点配置")
	}
	targetClient, err := delivery.remote.client(a)
	if err != nil {
		return err
	}
	rc, total, err := srcClient.PackDownload(ctx, jobID, 0)
	if err != nil {
		return fmt.Errorf("下载存储节点打包缓存失败：%w", err)
	}
	if total > 0 && total != st.Size {
		_ = rc.Close()
		return fmt.Errorf("存储节点打包缓存大小不一致（%d/%d）", total, st.Size)
	}
	root := delivery.remote.rootName()
	tmpKey := delivery.remoteKey + ".tmp"
	cleanup := func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = targetClient.Delete(rmCtx, root, tmpKey)
	}
	written, upErr := writeRemoteStream(ctx, targetClient, root, tmpKey, rc)
	_ = rc.Close()
	if upErr != nil {
		cleanup()
		return fmt.Errorf("上传压缩包到存储节点失败：%w", nodeStorageErr(upErr))
	}
	if st.Size > 0 && written != st.Size {
		cleanup()
		return fmt.Errorf("上传压缩包到存储节点大小不一致（期望 %d，实际 %d）", st.Size, written)
	}
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer verifyCancel()
	src := newRemotePackSource(delivery.remote, targetClient, root, tmpKey)
	idx, verifyErr := loadPackIndexUncached(verifyCtx, src)
	if verifyErr != nil {
		cleanup()
		return fmt.Errorf("核对上传压缩包失败：%w", verifyErr)
	}
	if st.Files > 0 && len(idx.Entries) != st.Files {
		cleanup()
		return fmt.Errorf("远端条目数不一致（期望 %d，实际 %d）", st.Files, len(idx.Entries))
	}
	var remoteTotal int64
	for i := range idx.Entries {
		remoteTotal += idx.Entries[i].Size
	}
	if st.TotalBytes > 0 && remoteTotal != st.TotalBytes {
		cleanup()
		return fmt.Errorf("远端总大小不一致（期望 %d，实际 %d）", st.TotalBytes, remoteTotal)
	}
	pfs := newPackGameFS(src, a.packCache, "", int64(localPackCacheFileLimit))
	pfs.loadIndexFunc = func(context.Context) (*packIndex, error) { return idx, nil }
	if _, ok := detectGameFS(verifyCtx, pfs, path.Base(delivery.remoteKey)); !ok {
		cleanup()
		return errors.New("上传的文件不是可识别的游戏压缩包")
	}
	if err := targetClient.Move(verifyCtx, root, tmpKey, delivery.remoteKey); err != nil {
		cleanup()
		return fmt.Errorf("提交压缩包到存储节点失败：%w", nodeStorageErr(err))
	}
	webRoot := packPathDisplay(delivery.rootPath, st.WebPrefix)
	if err := a.store.SwitchGameStorageArchiveBackend(g.ID, delivery.backendID, storageKindPack(), delivery.rootPath, webRoot, st.WebPrefix); err != nil {
		return fmt.Errorf("保存存储切换失败：%w", err)
	}
	return nil
}

func (a *App) deliverRemoteCachedToS3(ctx context.Context, g Game, client nodeClient, jobID string, delivery *packDelivery, st *nodeproto.PackJob) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		rc, total, err := client.PackDownload(ctx, jobID, 0)
		if err != nil {
			lastErr = fmt.Errorf("下载存储节点打包缓存失败：%w", err)
			continue
		}
		if total > 0 && total != st.Size {
			_ = rc.Close()
			lastErr = fmt.Errorf("存储节点打包缓存大小不一致（%d/%d）", total, st.Size)
			continue
		}
		uploadErr := delivery.s3.svc.Upload(ctx, delivery.s3Bucket, delivery.s3Key, rc, st.Size)
		_ = rc.Close()
		if uploadErr == nil {
			lastErr = nil
			break
		}
		lastErr = fmt.Errorf("上传压缩包 %s 失败：%w", delivery.s3Key, uploadErr)
	}
	if lastErr != nil {
		return lastErr
	}
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer verifyCancel()
	meta, verifyErr := delivery.s3.svc.HeadObject(verifyCtx, delivery.s3Bucket, delivery.s3Key)
	if verifyErr == nil && meta.Size != st.Size {
		verifyErr = fmt.Errorf("对象大小不一致（本地 %d，远端 %d）", st.Size, meta.Size)
	}
	if verifyErr == nil {
		remoteIdx, idxErr := loadPackIndexUncached(verifyCtx, newS3PackSource(delivery.s3.svc, delivery.s3Bucket, delivery.s3Key))
		if idxErr != nil {
			verifyErr = idxErr
		} else if st.Files > 0 && len(remoteIdx.Entries) != st.Files {
			verifyErr = fmt.Errorf("远端条目数不一致（期望 %d，实际 %d）", st.Files, len(remoteIdx.Entries))
		} else {
			var remoteTotal int64
			for i := range remoteIdx.Entries {
				remoteTotal += remoteIdx.Entries[i].Size
			}
			if st.TotalBytes > 0 && remoteTotal != st.TotalBytes {
				verifyErr = fmt.Errorf("远端总大小不一致（期望 %d，实际 %d）", st.TotalBytes, remoteTotal)
			}
		}
	}
	if verifyErr != nil {
		return fmt.Errorf("核对已上传压缩包失败：%w", verifyErr)
	}
	webRoot := packPathDisplay(delivery.rootPath, st.WebPrefix)
	if err := a.store.SwitchGameStorageArchiveBackend(g.ID, delivery.s3.backendID, storageKindPack(), delivery.rootPath, webRoot, st.WebPrefix); err != nil {
		return fmt.Errorf("保存存储切换失败：%w", err)
	}
	return nil
}

func (a *App) deliverRemoteCachedToSMB(ctx context.Context, g Game, client nodeClient, jobID string, delivery *packDelivery, st *nodeproto.PackJob) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		rc, total, err := client.PackDownload(ctx, jobID, 0)
		if err != nil {
			lastErr = fmt.Errorf("下载存储节点打包缓存失败：%w", err)
			continue
		}
		if total > 0 && total != st.Size {
			_ = rc.Close()
			lastErr = fmt.Errorf("存储节点打包缓存大小不一致（%d/%d）", total, st.Size)
			continue
		}
		uploadErr := delivery.smb.svc.Upload(ctx, delivery.smbKey, rc, st.Size)
		_ = rc.Close()
		if uploadErr == nil {
			lastErr = nil
			break
		}
		lastErr = fmt.Errorf("上传压缩包 %s 失败：%w", delivery.smbKey, uploadErr)
	}
	if lastErr != nil {
		return lastErr
	}
	res := packBuildResult{
		Files: st.Files, TotalBytes: st.TotalBytes, StoredBytes: st.StoredBytes,
		WebPrefix: st.WebPrefix, Engine: st.Engine, Name: st.Name,
	}
	verifyCtx, verifyCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer verifyCancel()
	return a.finishSMBPackDelivery(verifyCtx, g, delivery, res, st.Size)
}

// switchPackDelivery commits the storage switch after the received pack was
// validated. S3/SMB cached deliveries switch inside their own helpers; this
// covers local and SMB stream targets.
func (a *App) switchPackDelivery(ctx context.Context, job *packJob, client nodeClient, jobID string, delivery *packDelivery, st *nodeproto.PackJob) error {
	if delivery.kind == storageBackendKindS3 {
		return nil
	}
	webRoot := packPathDisplay(delivery.rootPath, st.WebPrefix)
	backendID := delivery.backendID
	if delivery.kind == storageBackendKindSMB && delivery.smb != nil {
		backendID = delivery.smb.backendID
	}
	// The game ID is carried in the pack job.
	var gameID int64
	if job != nil {
		gameID = job.snapshot().GameID
	}
	if err := a.store.SwitchGameStorageArchiveBackend(gameID, backendID, storageKindPack(), delivery.rootPath, webRoot, st.WebPrefix); err != nil {
		return fmt.Errorf("保存存储切换失败：%w", err)
	}
	return nil
}
