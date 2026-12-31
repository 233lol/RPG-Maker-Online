package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"rpgmaker-online/internal/diskfree"

	"github.com/klauspost/compress/zstd"
	"rpgmaker-online/internal/config"
)

const (
	defaultPackPrefetchWorkers = config.DefaultPackPrefetchWorkers
	defaultPackPrefetchMaxFile = config.DefaultPackPrefetchMaxFile
)

type packFSFile struct {
	rel       string // path passed to gameFS
	name      string // normalized pack entry name
	size      int64  // listed size when sizeKnown is true
	sizeKnown bool
}

type packPrefetchResult struct {
	idx      int
	rel      string
	name     string
	data     []byte
	info     gameFileInfo
	prepared packPreparedEntry
	big      bool
	err      error
}

// PackGameFSToFile converts any game exposed through gameFS (for example an
// S3 directory game or an archive-backed game) into a local .rmopk file.
func PackGameFSToFile(ctx context.Context, gfs gameFS, outPath string, opts packBuildOptions) (packBuildResult, error) {
	mode := normalizePackCompress(opts.Write.Compress)
	if mode == "" {
		return packBuildResult{}, fmt.Errorf("不支持的压缩模式：%s", opts.Write.Compress)
	}
	opts.Write.Compress = mode
	if strings.TrimSpace(outPath) == "" {
		return packBuildResult{}, fmt.Errorf("输出路径不能为空")
	}
	outAbs, err := filepath.Abs(outPath)
	if err != nil {
		return packBuildResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(outAbs), 0o755); err != nil {
		return packBuildResult{}, err
	}
	if opts.Target == nil {
		if _, err := os.Stat(outAbs); err == nil && !opts.Force {
			return packBuildResult{}, fmt.Errorf("输出文件已存在：%s（使用 -force 覆盖）", outAbs)
		}
	}
	// Archive-backed gameFS (S3/local tar/zip/7z) is converted through the
	// archive-aware path instead of issuing one range request per file and
	// losing the wrapper-directory detection.
	if pg, ok := gfs.(*packGameFS); ok {
		if opts.ArchiveDirect {
			if _, isS3 := pg.src.(*s3PackSource); isS3 {
				if strings.HasPrefix(pg.Identity(), "tar|") || strings.HasPrefix(pg.Identity(), "zip|") || strings.HasPrefix(pg.Identity(), "7z|") {
					return packArchiveSourceDirect(ctx, pg, outAbs, opts)
				}
			}
		}
		if strings.HasPrefix(pg.Identity(), "tar|") {
			return packTarSourceToFile(ctx, pg, outAbs, opts)
		}
		if strings.HasPrefix(pg.Identity(), "zip|") || strings.HasPrefix(pg.Identity(), "7z|") {
			return packZip7zSourceToFile(ctx, pg, outAbs, opts)
		}
	}
	output := outAbs
	if opts.Target != nil && opts.Target.Output != "" {
		output = opts.Target.Output
	}
	res := packBuildResult{Source: gfs.Identity(), Output: output, InputFormat: "gamefs", CompressMode: mode}
	files, err := collectPackFSFiles(ctx, gfs)
	if err != nil {
		return res, err
	}
	if len(files) == 0 {
		return res, errPackNoGame
	}
	writeOpts := opts.Write
	if !opts.DisableDictionary && mode != "none" && len(writeOpts.Dict) == 0 {
		writeOpts.Dict = samplePackDictionaryFS(ctx, gfs, files, writeOpts.DictLevel)
	}
	w, err := openPackBuildWriter(outAbs, writeOpts, opts)
	if err != nil {
		return res, err
	}
	w.Progress = opts.Progress
	workers, maxFile := packPipelineLimits(opts)
	if err := addPackFSFilesConcurrent(ctx, gfs, w, files, workers, maxFile); err != nil {
		w.Abort()
		return res, err
	}
	return finishPackBuild(ctx, w, outAbs, opts, res)
}

const packTarDiskMargin int64 = 64 << 20

// ensureDiskSpace returns an error when the filesystem containing dir does not
// have at least need bytes free. It is a no-op where free space cannot be
// queried.
func ensureDiskSpace(dir string, need int64) error {
	if need <= 0 {
		return nil
	}
	free, ok := diskfree.FreeBytes(dir)
	if !ok {
		return nil
	}
	if uint64(need) > free {
		return fmt.Errorf("临时目录磁盘空间不足：需要约 %d MiB，可用 %d MiB（可通过 -pack-dir 更换转换临时目录）",
			(uint64(need)+(1<<20)-1)>>20, free>>20)
	}
	return nil
}

// packTarSourceToFile streams a tar archive from a packSource (local or S3)
// into the pack. S3 sources are downloaded once to a local temp file first so
// the two sequential tar passes only transfer the object over the network
// once.
func packTarSourceToFile(ctx context.Context, pg *packGameFS, outAbs string, opts packBuildOptions) (packBuildResult, error) {
	output := outAbs
	if opts.Target != nil && opts.Target.Output != "" {
		output = opts.Target.Output
	}
	res := packBuildResult{Source: pg.src.Identity(), Output: output, InputFormat: "tar", CompressMode: opts.Write.Compress}
	w, err := openPackBuildWriter(outAbs, opts.Write, opts)
	if err != nil {
		return res, err
	}
	w.Progress = opts.Progress
	open := func() (io.ReadCloser, error) {
		return pg.src.OpenRange(ctx, 0, -1)
	}
	if _, isS3 := pg.src.(*s3PackSource); isS3 {
		meta, err := pg.src.ReadMeta(ctx)
		if err != nil {
			w.Abort()
			return res, err
		}
		if err := ensureDiskSpace(filepath.Dir(outAbs), meta.Size+packTarDiskMargin); err != nil {
			w.Abort()
			return res, err
		}
		tmp, err := os.CreateTemp(filepath.Dir(outAbs), ".rmo-tar-*.src")
		if err != nil {
			w.Abort()
			return res, err
		}
		tmpName := tmp.Name()
		rc, err := pg.src.OpenRange(ctx, 0, -1)
		if err == nil {
			_, err = io.Copy(tmp, rc)
			_ = rc.Close()
		}
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(tmpName)
			w.Abort()
			return res, err
		}
		defer os.Remove(tmpName)
		open = func() (io.ReadCloser, error) {
			return os.Open(tmpName)
		}
	}
	prefix, err := packTarStream(ctx, w, "", open, opts)
	if err != nil {
		w.Abort()
		return res, err
	}
	res.ArchivePrefix = prefix
	return finishPackBuild(ctx, w, outAbs, opts, res)
}

// packZip7zSourceToFile converts a zip/7z archive from a packSource (local or
// S3) into a pack. S3 objects are downloaded once to a temp file with the
// matching extension so the existing archive-aware converter can strip any
// wrapper directory and train the dictionary.
func packZip7zSourceToFile(ctx context.Context, pg *packGameFS, outAbs string, opts packBuildOptions) (packBuildResult, error) {
	kind := storageKindZip()
	if strings.HasPrefix(pg.Identity(), "7z|") {
		kind = storageKind7z()
	}
	ext := archiveStorageExt(kind)
	srcPath := ""
	if ls, ok := pg.src.(*localPackSource); ok {
		srcPath = ls.path
	} else {
		meta, err := pg.src.ReadMeta(ctx)
		if err != nil {
			return packBuildResult{}, err
		}
		if err := ensureDiskSpace(filepath.Dir(outAbs), meta.Size+packTarDiskMargin); err != nil {
			return packBuildResult{}, err
		}
		tmp, err := os.CreateTemp(filepath.Dir(outAbs), ".rmo-archive-*"+ext)
		if err != nil {
			return packBuildResult{}, err
		}
		tmpName := tmp.Name()
		rc, err := pg.src.OpenRange(ctx, 0, -1)
		if err == nil {
			_, err = io.Copy(tmp, rc)
			_ = rc.Close()
		}
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(tmpName)
			return packBuildResult{}, err
		}
		defer os.Remove(tmpName)
		srcPath = tmpName
	}
	res, err := PackToFile(ctx, srcPath, outAbs, opts)
	if err != nil {
		return res, err
	}
	res.Source = pg.src.Identity()
	return res, nil
}

func finishPackBuild(ctx context.Context, w *packWriter, outAbs string, opts packBuildOptions, res packBuildResult) (packBuildResult, error) {
	return completePackBuild(ctx, w, outAbs, opts, res)
}

func collectPackFSFiles(ctx context.Context, gfs gameFS) ([]packFSFile, error) {
	var out []packFSFile
	var walk func(rel string) error
	walk = func(rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := gfs.List(ctx, rel)
		if err != nil {
			return err
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
		for _, e := range entries {
			child := e.Name
			if rel != "" {
				child = rel + "/" + e.Name
			}
			if e.IsDir {
				if skipPackDirSegment(e.Name) {
					continue
				}
				if _, ok := normalizePackEntryName(child); !ok {
					continue
				}
				if err := walk(child); err != nil {
					return err
				}
				continue
			}
			if skipPackFileSegment(e.Name) {
				continue
			}
			clean, ok := normalizePackEntryName(child)
			if !ok || skipPackArchivePath(clean) {
				continue
			}
			out = append(out, packFSFile{rel: child, name: clean, size: e.Size, sizeKnown: e.Size > 0})
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	// Match the deterministic path ordering used by directory/zip conversion
	// so small game data and scripts are contiguous in the pack.
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// readPackFileBytes reads exactly size bytes without io.ReadAll's geometric
// buffer growth, while still reading one extra byte to detect files that grew
// during conversion. Short reads return the partial slice with a nil error;
// callers compare the length against size.
func readPackFileBytes(r io.Reader, size int64) ([]byte, error) {
	data := make([]byte, size+1)
	n, err := io.ReadFull(r, data)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return data[:n], nil
}

func fetchPackFSFile(ctx context.Context, gfs gameFS, f packFSFile, idx int, maxFile int64) packPrefetchResult {
	r := packPrefetchResult{idx: idx, rel: f.rel, name: f.name}
	if !f.sizeKnown {
		info, err := gfs.Stat(ctx, f.rel)
		if err != nil {
			r.err = err
			return r
		}
		if info.Size > maxFile {
			r.big = true
			r.info = info
			return r
		}
	} else if f.size > maxFile {
		// The directory listing already supplied the size; the writer streams
		// this entry later, so no Stat/Open is needed during prefetch.
		r.big = true
		return r
	}
	rc, openedInfo, err := gfs.Open(ctx, f.rel, 0, -1)
	if err != nil {
		r.err = err
		return r
	}
	if openedInfo.Size > maxFile {
		_ = rc.Close()
		r.big = true
		r.info = openedInfo
		return r
	}
	data, readErr := readPackFileBytes(rc, openedInfo.Size)
	closeErr := rc.Close()
	if readErr == nil {
		readErr = closeErr
	}
	if readErr != nil {
		r.err = readErr
		return r
	}
	if int64(len(data)) != openedInfo.Size {
		r.err = fmt.Errorf("文件大小在转换期间发生变化：%s", f.rel)
		return r
	}
	r.data = data
	r.info = openedInfo
	return r
}

// addPackFSFilesConcurrent prefetches small files with a sliding pipeline of
// bounded workers and writes them in the original order. The pending window
// is bounded by both item count and bytes; small known-size files can be
// prefetched ahead of a slow head entry while large or unknown-size files
// reserve the full per-file budget.
func addPackFSFilesConcurrent(ctx context.Context, gfs gameFS, w *packWriter, files []packFSFile, workers int, maxFile int64) error {
	if len(files) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sizes := make([]int64, len(files))
	known := make([]bool, len(files))
	for i := range files {
		sizes[i] = files[i].size
		known[i] = files[i].sizeKnown
	}
	avgSize, sizeKnown := pipelineAverageSmallSize(sizes, known, maxFile)
	workers = resolvePackPrefetchWorkers(workers, len(files), maxFile, avgSize, sizeKnown)
	maxItems, maxBytes := packPendingWindowLimits(workers, maxFile)
	weights := make([]int64, len(files))
	for i := range files {
		weights[i] = packPendingItemWeight(files[i].size, files[i].sizeKnown, maxFile)
	}
	window := newPackWindow(maxItems, maxBytes)
	jobs := make(chan int)
	results := make(chan packPrefetchResult, maxItems)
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
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			enc := encoders[worker]
			for idx := range jobs {
				f := files[idx]
				r := fetchPackFSFile(ctx, gfs, f, idx, maxFile)
				if r.err == nil && !r.big {
					r.prepared = w.PrepareEntry(enc, f.name, r.info.ModTime, r.data)
				}
				select {
				case results <- r:
				case <-ctx.Done():
					return
				}
			}
		}(i)
	}
	go func() {
		defer close(jobs)
		for i := range files {
			if err := window.acquire(ctx, weights[i]); err != nil {
				return
			}
			select {
			case jobs <- i:
			case <-ctx.Done():
				window.release(weights[i])
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()
	pending := map[int]packPrefetchResult{}
	next := 0
	var writeErr error
	for r := range results {
		if writeErr != nil {
			continue
		}
		if r.err != nil {
			writeErr = r.err
			cancel()
			continue
		}
		pending[r.idx] = r
		for {
			cur, ok := pending[next]
			if !ok {
				break
			}
			delete(pending, next)
			if err := writePrefetchedPackFile(ctx, gfs, w, files[next], cur); err != nil {
				writeErr = err
				cancel()
				break
			}
			window.release(weights[next])
			next++
		}
	}
	if writeErr != nil {
		return writeErr
	}
	if next < len(files) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("打包中断：仅写入 %d/%d 个文件", next, len(files))
	}
	return nil
}

func writePrefetchedPackFile(ctx context.Context, gfs gameFS, w *packWriter, f packFSFile, r packPrefetchResult) error {
	if !r.big {
		return w.AddPrepared(r.prepared)
	}
	rc, info, err := gfs.Open(ctx, r.rel, 0, -1)
	if err != nil {
		return err
	}
	rc = wrapPackReadAhead(rc, info.Size)
	addErr := w.Add(f.name, info.ModTime, info.Size, rc)
	closeErr := rc.Close()
	if addErr != nil {
		return addErr
	}
	return closeErr
}
