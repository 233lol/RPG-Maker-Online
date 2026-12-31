package app

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"rpgmaker-online/internal/diskfree"
)

const (
	// The decompressed tar spool is an optional cache used to avoid running
	// the (often expensive) compressed-stream decoder a second time. It is
	// bounded so very large archives fall back to a second decompression pass
	// instead of filling the temporary disk.
	packTarSpoolLimitBytes   int64 = 1 << 30
	packTarSpoolMinFreeBytes int64 = 128 << 20
)

func packTarInputFormat(low string) (string, bool) {
	switch {
	case strings.HasSuffix(low, ".tar"):
		return "tar", true
	case strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz"):
		return "tar.gz", true
	case strings.HasSuffix(low, ".tar.zst") || strings.HasSuffix(low, ".tzst"):
		return "tar.zst", true
	case strings.HasSuffix(low, ".tar.bz2") || strings.HasSuffix(low, ".tbz2"):
		return "tar.bz2", true
	default:
		return "", false
	}
}

func packTarInputOpener(format, srcAbs string) func() (io.ReadCloser, error) {
	switch format {
	case "tar":
		return func() (io.ReadCloser, error) { return os.Open(srcAbs) }
	case "tar.gz":
		return func() (io.ReadCloser, error) { return openGzipStream(srcAbs) }
	case "tar.zst":
		return func() (io.ReadCloser, error) { return openZstdStream(srcAbs) }
	case "tar.bz2":
		return func() (io.ReadCloser, error) { return openBzip2Stream(srcAbs) }
	default:
		return nil
	}
}

type packTarScanItem struct {
	name       string
	size       int64
	modTime    time.Time
	dataOffset int64
	hasOffset  bool
}

type packTarSelectedItem struct {
	packTarScanItem
	rel string
}

type packTarReplay struct {
	ra        io.ReaderAt
	closer    io.Closer
	spoolPath string
}

func (r *packTarReplay) Close() {
	if r == nil {
		return
	}
	if r.closer != nil {
		_ = r.closer.Close()
		r.closer = nil
	}
	if r.spoolPath != "" {
		_ = os.Remove(r.spoolPath)
		r.spoolPath = ""
	}
}

type packTarScanResult struct {
	items      []packTarScanItem
	prefix     string
	dictionary []byte
	replay     *packTarReplay
}

func (r *packTarScanResult) Close() {
	if r != nil && r.replay != nil {
		r.replay.Close()
		r.replay = nil
	}
}

type packTarScanOptions struct {
	sampleDictionary bool
	dictLevel        int
	spoolDir         string
}

type packCountingReader struct {
	r io.Reader
	n int64
}

func (r *packCountingReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.n += int64(n)
	return n, err
}

// packTarSpool is a best-effort optional writer that mirrors the decompressed
// tar byte stream to a temporary file. Any write failure or size overflow
// silently disables caching so the scan can keep using the original stream.
type packTarSpool struct {
	f        *os.File
	path     string
	limit    int64
	written  int64
	disabled bool
}

func newPackTarSpool(dir string) *packTarSpool {
	if dir == "" {
		return nil
	}
	limit := packTarSpoolLimitBytes
	if free, ok := diskfree.FreeBytes(dir); ok {
		if free <= uint64(packTarSpoolMinFreeBytes) {
			return nil
		}
		// Keep a generous reserve for the output pack and other writes.
		availU := (free - uint64(packTarSpoolMinFreeBytes)) / 2
		if availU < 16<<20 {
			return nil
		}
		if availU < uint64(limit) {
			limit = int64(availU)
		}
	}
	f, err := os.CreateTemp(dir, ".rmo-tar-*.raw")
	if err != nil {
		return nil
	}
	return &packTarSpool{f: f, path: f.Name(), limit: limit}
}

func (s *packTarSpool) Write(p []byte) (int, error) {
	if s == nil || s.disabled || s.f == nil {
		return len(p), nil
	}
	if s.written+int64(len(p)) > s.limit {
		s.abort()
		return len(p), nil
	}
	n, err := s.f.Write(p)
	if err != nil || n != len(p) {
		s.abort()
		return len(p), nil
	}
	s.written += int64(n)
	return n, nil
}

func (s *packTarSpool) abort() {
	s.disabled = true
	if s.f != nil {
		_ = s.f.Close()
		s.f = nil
	}
	if s.path != "" {
		_ = os.Remove(s.path)
		s.path = ""
	}
}

func (s *packTarSpool) usable() bool {
	return s != nil && !s.disabled && s.f != nil
}

func (s *packTarSpool) take() (io.ReaderAt, io.Closer, string) {
	f, path := s.f, s.path
	s.f, s.path = nil, ""
	return f, f, path
}

func (s *packTarSpool) Close() {
	if s == nil {
		return
	}
	s.abort()
}

// scanPackTar reads tar headers once, optionally samples dictionary text from
// the same pass, and records each regular entry's data offset. Seekable
// sources skip entry payloads through archive/tar's Seek support. Compressed
// streams are mirrored to a bounded temporary spool while scanning so the
// second pass can read the uncompressed tar without decoding it again.
func scanPackTar(ctx context.Context, open func() (io.ReadCloser, error), opts packTarScanOptions) (*packTarScanResult, error) {
	rc, err := open()
	if err != nil {
		return nil, err
	}
	var spool *packTarSpool
	success := false
	defer func() {
		if success {
			return
		}
		if rc != nil {
			_ = rc.Close()
		}
		if spool != nil {
			spool.Close()
		}
	}()

	seeker, seekOK := rc.(io.Seeker)
	if seekOK {
		if _, err := seeker.Seek(0, io.SeekCurrent); err != nil {
			seekOK = false
		}
	}
	readerAt, readerAtOK := rc.(io.ReaderAt)

	var reader io.Reader = rc
	var counter *packCountingReader
	offsetMode := 0 // 1 = seekable source, 2 = counting decompressed spool
	if seekOK {
		offsetMode = 1
	} else if spool = newPackTarSpool(opts.spoolDir); spool != nil {
		counter = &packCountingReader{r: rc}
		reader = io.TeeReader(counter, spool)
		offsetMode = 2
	}

	tr := tar.NewReader(reader)
	var items []packTarScanItem
	var rawNames []string
	sampler := &packDictSampler{}
	allOffsets := offsetMode != 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean, ok := normalizePackEntryName(hdr.Name)
		if !ok || skipPackArchivePath(clean) {
			continue
		}
		var dataOffset int64 = -1
		hasOffset := false
		switch offsetMode {
		case 1:
			if pos, err := seeker.Seek(0, io.SeekCurrent); err == nil && pos >= 0 {
				dataOffset, hasOffset = pos, true
			} else {
				offsetMode = 0
				allOffsets = false
			}
		case 2:
			if counter != nil {
				dataOffset, hasOffset = counter.n, true
			}
		}
		allOffsets = allOffsets && hasOffset
		rawNames = append(rawNames, clean)
		items = append(items, packTarScanItem{
			name: clean, size: hdr.Size, modTime: hdr.ModTime,
			dataOffset: dataOffset, hasOffset: hasOffset,
		})
		if opts.sampleDictionary && packDictionaryCandidate(clean) {
			if hdr.Size > 0 {
				sampler.totalTextBytes += hdr.Size
			}
			if !sampler.full() && hdr.Size >= 16 {
				sampler.add(readPackDictionarySample(tr))
			}
		}
	}

	res := &packTarScanResult{
		items:  items,
		prefix: detectPackRootPrefix(rawNames),
	}
	if opts.sampleDictionary {
		res.dictionary = sampler.build(opts.dictLevel)
	}
	if allOffsets {
		switch {
		case offsetMode == 1 && readerAtOK:
			res.replay = &packTarReplay{ra: readerAt, closer: rc}
			rc = nil
		case offsetMode == 2 && spool != nil && spool.usable():
			ra, closer, path := spool.take()
			res.replay = &packTarReplay{ra: ra, closer: closer, spoolPath: path}
			spool = nil
		}
	}
	if rc != nil {
		_ = rc.Close()
		rc = nil
	}
	if spool != nil {
		spool.Close()
		spool = nil
	}
	success = true
	return res, nil
}

func selectPackTarItems(items []packTarScanItem, prefix string) (map[string]packTarSelectedItem, []packTarSelectedItem, error) {
	selected := make(map[string]packTarSelectedItem, len(items))
	ordered := make([]packTarSelectedItem, 0, len(items))
	for _, it := range items {
		rel, ok := stripArchivePrefix(it.name, prefix)
		if !ok || skipPackArchivePath(rel) {
			continue
		}
		if _, dup := selected[it.name]; dup {
			return nil, nil, fmt.Errorf("压缩包内存在重复路径：%s", it.name)
		}
		sel := packTarSelectedItem{packTarScanItem: it, rel: rel}
		selected[it.name] = sel
		ordered = append(ordered, sel)
	}
	return selected, ordered, nil
}

func writeScannedTar(ctx context.Context, w *packWriter, scan *packTarScanResult, opts packBuildOptions, open func() (io.ReadCloser, error)) (string, error) {
	selected, ordered, err := selectPackTarItems(scan.items, scan.prefix)
	if err != nil {
		return scan.prefix, err
	}
	if len(ordered) == 0 {
		return scan.prefix, errPackNoGame
	}
	workers, maxFile := packPipelineLimits(opts)
	if scan.replay != nil {
		replay := scan.replay
		pipe := make([]packPipelineItem, len(ordered))
		for i, it := range ordered {
			if !it.hasOffset || it.dataOffset < 0 || it.size < 0 {
				return scan.prefix, errPackCorrupt
			}
			off, size := it.dataOffset, it.size
			pipe[i] = packPipelineItem{
				name: it.rel, modTime: it.modTime, size: size,
				open: func() (io.ReadCloser, error) {
					return io.NopCloser(io.NewSectionReader(replay.ra, off, size)), nil
				},
			}
		}
		if err := addPackItemsConcurrent(ctx, w, pipe, workers, maxFile); err != nil {
			return scan.prefix, err
		}
		return scan.prefix, nil
	}
	if err := writePackTarStreaming(ctx, w, open, selected, ordered, workers, maxFile); err != nil {
		return scan.prefix, err
	}
	return scan.prefix, nil
}

// packTarStream converts a tar stream into the already-open pack writer. The
// first scan also caches a decompressed stream when beneficial so compressed
// tar inputs are decoded once instead of once per pass.
func packTarStream(ctx context.Context, w *packWriter, srcAbs string, open func() (io.ReadCloser, error), opts packBuildOptions) (string, error) {
	spoolDir := ""
	if w != nil && w.TmpPath != "" {
		spoolDir = filepath.Dir(w.TmpPath)
	}
	scan, err := scanPackTar(ctx, open, packTarScanOptions{spoolDir: spoolDir})
	if err != nil {
		return "", err
	}
	defer scan.Close()
	return writeScannedTar(ctx, w, scan, opts, open)
}

func packTarToFile(ctx context.Context, outAbs string, opts packBuildOptions, res packBuildResult, open func() (io.ReadCloser, error)) (packBuildResult, error) {
	sampleDict := !opts.DisableDictionary && opts.Write.Compress != "none" && len(opts.Write.Dict) == 0
	scan, err := scanPackTar(ctx, open, packTarScanOptions{
		sampleDictionary: sampleDict,
		dictLevel:        opts.Write.DictLevel,
		spoolDir:         filepath.Dir(outAbs),
	})
	if err != nil {
		return res, err
	}
	defer scan.Close()
	writeOpts := opts.Write
	if sampleDict {
		writeOpts.Dict = scan.dictionary
	}
	w, err := openPackBuildWriter(outAbs, writeOpts, opts)
	if err != nil {
		return res, err
	}
	w.Progress = opts.Progress
	prefix, err := writeScannedTar(ctx, w, scan, opts, open)
	if err != nil {
		w.Abort()
		return res, err
	}
	res.ArchivePrefix = prefix
	return completePackBuild(ctx, w, outAbs, opts, res)
}

func writePackTarStreaming(ctx context.Context, w *packWriter, open func() (io.ReadCloser, error), selected map[string]packTarSelectedItem, ordered []packTarSelectedItem, workers int, maxFile int64) error {
	sizes := make([]int64, len(ordered))
	known := make([]bool, len(ordered))
	for i := range ordered {
		sizes[i] = ordered[i].size
		known[i] = true
	}
	avgSize, sizeKnown := pipelineAverageSmallSize(sizes, known, maxFile)
	workers = resolvePackPrefetchWorkers(workers, len(ordered), maxFile, avgSize, sizeKnown)
	rc, err := open()
	if err != nil {
		return err
	}
	defer rc.Close()
	tr := tar.NewReader(rc)

	maxItems, maxBytes := packPendingWindowLimits(workers, maxFile)
	weights := make([]int64, len(ordered))
	for i := range ordered {
		weights[i] = packPendingItemWeight(ordered[i].size, true, maxFile)
	}
	window := newPackWindow(maxItems, maxBytes)

	encoders := make([]*zstd.Encoder, workers)
	for i := range encoders {
		enc, err := w.NewEntryEncoder()
		if err != nil {
			for j := 0; j < i; j++ {
				w.ReleaseEntryEncoder(encoders[j])
			}
			return err
		}
		encoders[i] = enc
	}
	defer func() {
		for _, enc := range encoders {
			w.ReleaseEntryEncoder(enc)
		}
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type tarSmallJob struct {
		idx     int
		name    string
		modTime time.Time
		data    []byte
	}
	type tarSmallResult struct {
		idx      int
		prepared packPreparedEntry
	}
	type tarBigCommand struct {
		idx     int
		name    string
		modTime time.Time
		size    int64
		ack     chan error
	}
	jobs := make(chan tarSmallJob)
	results := make(chan tarSmallResult, maxItems)
	bigs := make(chan tarBigCommand)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			enc := encoders[worker]
			for job := range jobs {
				prep := w.PrepareEntry(enc, job.name, job.modTime, job.data)
				select {
				case results <- tarSmallResult{idx: job.idx, prepared: prep}:
				case <-ctx.Done():
					return
				}
			}
		}(i)
	}
	producerErr := make(chan error, 1)
	go func() {
		err := func() error {
			idx := 0
			for {
				if err := ctx.Err(); err != nil {
					return err
				}
				hdr, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					return err
				}
				if hdr.Typeflag != tar.TypeReg {
					continue
				}
				clean, ok := normalizePackEntryName(hdr.Name)
				if !ok {
					continue
				}
				it, ok := selected[clean]
				if !ok {
					continue
				}
				if idx >= len(ordered) || ordered[idx].rel != it.rel || ordered[idx].name != it.name || hdr.Size != it.size {
					return fmt.Errorf("压缩包在读取期间发生变化：%s", it.name)
				}
				if it.size > maxFile {
					cmd := tarBigCommand{idx: idx, name: it.rel, modTime: it.modTime, size: it.size, ack: make(chan error, 1)}
					select {
					case bigs <- cmd:
					case <-ctx.Done():
						return ctx.Err()
					}
					select {
					case err := <-cmd.ack:
						if err != nil {
							return err
						}
					case <-ctx.Done():
						return ctx.Err()
					}
					idx++
					continue
				}
				if err := window.acquire(ctx, weights[idx]); err != nil {
					return err
				}
				data := make([]byte, it.size)
				if _, err := io.ReadFull(tr, data); err != nil {
					if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
						return fmt.Errorf("条目大小不一致：%s（声明 %d，实际 %d）", it.name, it.size, len(data))
					}
					return err
				}
				job := tarSmallJob{idx: idx, name: it.rel, modTime: it.modTime, data: data}
				select {
				case jobs <- job:
				case <-ctx.Done():
					return ctx.Err()
				}
				idx++
			}
			if idx != len(ordered) {
				return fmt.Errorf("压缩包在读取期间发生变化：仅读取 %d/%d 个文件", idx, len(ordered))
			}
			return nil
		}()
		close(jobs)
		producerErr <- err
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	pending := map[int]packPreparedEntry{}
	var bigCmd *tarBigCommand
	var writeErr error
	producerDone := false
	resultsClosed := false
	next := 0
	maybeCommit := func() {
		for writeErr == nil {
			if bigCmd != nil && bigCmd.idx == next {
				cmd := bigCmd
				bigCmd = nil
				err := w.Add(cmd.name, cmd.modTime, cmd.size, tr)
				cmd.ack <- err
				if err != nil {
					writeErr = err
					cancel()
					break
				}
				next++
				continue
			}
			prep, ok := pending[next]
			if !ok {
				break
			}
			delete(pending, next)
			if err := w.AddPrepared(prep); err != nil {
				writeErr = err
				cancel()
				break
			}
			window.release(weights[next])
			next++
		}
	}
	for !(producerDone && resultsClosed) {
		select {
		case r, ok := <-results:
			if !ok {
				resultsClosed = true
				continue
			}
			if writeErr != nil {
				continue
			}
			pending[r.idx] = r.prepared
			maybeCommit()
		case cmd := <-bigs:
			if writeErr != nil {
				cmd.ack <- writeErr
				continue
			}
			bigCmd = &cmd
			maybeCommit()
		case err := <-producerErr:
			producerDone = true
			if err != nil && writeErr == nil {
				writeErr = err
				cancel()
			}
		case <-ctx.Done():
			if writeErr == nil && ctx.Err() != nil {
				writeErr = ctx.Err()
			}
		}
		if writeErr != nil && bigCmd != nil {
			bigCmd.ack <- writeErr
			bigCmd = nil
		}
	}
	if bigCmd != nil {
		ackErr := writeErr
		if ackErr == nil {
			if err := ctx.Err(); err != nil {
				ackErr = err
			} else {
				ackErr = errors.New("打包已取消")
			}
		}
		bigCmd.ack <- ackErr
	}
	if writeErr != nil {
		return writeErr
	}
	if next < len(ordered) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("打包中断：仅写入 %d/%d 个文件", next, len(ordered))
	}
	return nil
}
