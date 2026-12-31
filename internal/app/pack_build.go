package app

import (
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bodgit/sevenzip"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/text/encoding/simplifiedchinese"
)

var errPackNoGame = errors.New("未检测到 RPG Maker MV / MZ 游戏")

type packBuildResult struct {
	Source        string `json:"source"`
	Output        string `json:"output"`
	InputFormat   string `json:"input_format"`
	Files         int    `json:"files"`
	TotalBytes    int64  `json:"total_bytes"`
	StoredBytes   int64  `json:"stored_bytes"`
	Engine        string `json:"engine"`
	Name          string `json:"name"`
	WebPrefix     string `json:"web_prefix"`
	WebRoot       string `json:"web_root"`
	Compressed    bool   `json:"compressed"`
	CompressMode  string `json:"compress_mode"`
	ArchivePrefix string `json:"archive_prefix,omitempty"`
}

type packBuildOptions struct {
	Write             packWriteOptions
	Force             bool
	Progress          func(files int, bytes int64)
	PrefetchWorkers   int
	PrefetchMaxFile   int64
	DisableDictionary bool
	ArchiveDirect     bool
	Target            *packOutputTarget
}

// resolvePackMaxCompressBytes returns the effective compression size cap for
// a pack operation: an explicit per-request MiB value wins, otherwise the
// server default is used (0 keeps the packfmt per-mode defaults).
func resolvePackMaxCompressBytes(cfg Config, requestedMB int) int64 {
	if requestedMB > 0 {
		return int64(requestedMB) << 20
	}
	return cfg.PackMaxCompressBytes()
}

func skipPackDirSegment(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" || strings.HasPrefix(low, ".") {
		return true
	}
	switch low {
	case "save", "cheat-settings", "_rmo", "node_modules", "__macosx":
		return true
	}
	return false
}

func skipPackFileSegment(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" || strings.HasPrefix(low, ".") {
		return true
	}
	switch low {
	case "thumbs.db", "desktop.ini":
		return true
	}
	return false
}

// skipPackArchivePath reports whether a normalized archive path should be
// skipped (hidden/junk dirs, desktop saves, cheat settings, node_modules, OS
// metadata).
func skipPackArchivePath(p string) bool {
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		if i == len(segs)-1 {
			if skipPackFileSegment(seg) {
				return true
			}
		} else if skipPackDirSegment(seg) {
			return true
		}
	}
	return false
}

func isPackGameNameSet(names map[string]bool) bool {
	has := func(n string) bool { return names[n] }
	if has("www/index.html") && (has("www/js/rmmz_core.js") || has("www/js/rpg_core.js")) {
		return true
	}
	if has("index.html") && (has("js/rmmz_core.js") || has("js/rpg_core.js")) {
		return true
	}
	return false
}

// detectPackRootPrefix finds a wrapper directory inside an archive that
// contains the actual game root. It returns "" when the archive root is the
// game root. Only up to two wrapper levels are considered.
func detectPackRootPrefix(names []string) string {
	set := make(map[string]bool, len(names))
	prefixes := map[string]bool{"": true}
	for _, n := range names {
		set[n] = true
		segs := strings.Split(n, "/")
		if len(segs) >= 2 {
			prefixes[segs[0]] = true
		}
		if len(segs) >= 3 {
			prefixes[segs[0]+"/"+segs[1]] = true
		}
	}
	cands := make([]string, 0, len(prefixes))
	for p := range prefixes {
		cands = append(cands, p)
	}
	sort.Slice(cands, func(i, j int) bool {
		di, dj := strings.Count(cands[i], "/"), strings.Count(cands[j], "/")
		if cands[i] == "" {
			di = -1
		}
		if cands[j] == "" {
			dj = -1
		}
		if di != dj {
			return di < dj
		}
		return cands[i] < cands[j]
	})
	for _, p := range cands {
		if p == "" {
			if isPackGameNameSet(set) {
				return ""
			}
			continue
		}
		pref := p + "/"
		sub := make(map[string]bool)
		for n := range set {
			if strings.HasPrefix(n, pref) {
				sub[strings.TrimPrefix(n, pref)] = true
			}
		}
		if isPackGameNameSet(sub) {
			return p
		}
	}
	return ""
}

func decodeZipEntryName(raw string, nonUTF8 bool) string {
	if utf8.ValidString(raw) {
		return raw
	}
	if dec := simplifiedchinese.GBK.NewDecoder(); dec != nil {
		if b, err := dec.Bytes([]byte(raw)); err == nil && utf8.ValidString(string(b)) {
			return string(b)
		}
	}
	return raw
}

func newLocalPackSourceFile(path string) (packSource, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("不是压缩包文件：%s", path)
	}
	return newLocalPackSource(path), nil
}

// PackToFile converts a game directory or archive (zip/tar/tar.gz/tar.zst/
// tar.bz2/7z) into the custom RMO pack format.
func PackToFile(ctx context.Context, srcPath, outPath string, opts packBuildOptions) (packBuildResult, error) {
	mode := normalizePackCompress(opts.Write.Compress)
	if mode == "" {
		return packBuildResult{}, fmt.Errorf("不支持的压缩模式：%s", opts.Write.Compress)
	}
	opts.Write.Compress = mode
	if strings.TrimSpace(srcPath) == "" || strings.TrimSpace(outPath) == "" {
		return packBuildResult{}, errors.New("源路径和输出路径不能为空")
	}
	srcAbs, err := filepath.Abs(srcPath)
	if err != nil {
		return packBuildResult{}, err
	}
	outAbs, err := filepath.Abs(outPath)
	if err != nil {
		return packBuildResult{}, err
	}
	if opts.Target == nil {
		if outAbs == srcAbs {
			return packBuildResult{}, errors.New("输出路径不能与源文件相同")
		}
		if _, err := os.Stat(outAbs); err == nil && !opts.Force {
			return packBuildResult{}, fmt.Errorf("输出文件已存在：%s（使用 -force 覆盖）", outAbs)
		}
	}
	st, err := os.Stat(srcAbs)
	if err != nil {
		return packBuildResult{}, err
	}
	output := outAbs
	if opts.Target != nil && opts.Target.Output != "" {
		output = opts.Target.Output
	}
	res := packBuildResult{Source: srcAbs, Output: output, CompressMode: mode}
	if !st.IsDir() {
		if format, ok := packTarInputFormat(strings.ToLower(srcAbs)); ok {
			res.InputFormat = format
			return packTarToFile(ctx, outAbs, opts, res, packTarInputOpener(format, srcAbs))
		}
	}
	writeOpts := opts.Write
	if !opts.DisableDictionary && mode != "none" && len(writeOpts.Dict) == 0 {
		writeOpts.Dict = packSampleDictionaryPath(ctx, srcAbs, outAbs, st, writeOpts.DictLevel)
	}
	w, err := openPackBuildWriter(outAbs, writeOpts, opts)
	if err != nil {
		return res, err
	}
	w.Progress = opts.Progress
	var prefix string
	if st.IsDir() {
		res.InputFormat = "directory"
		err = packDirectory(ctx, w, srcAbs, outAbs, opts)
	} else {
		low := strings.ToLower(srcAbs)
		switch {
		case strings.HasSuffix(low, ".zip"):
			res.InputFormat = "zip"
			prefix, err = packZip(ctx, w, srcAbs, opts)
		case strings.HasSuffix(low, ".7z"):
			res.InputFormat = "7z"
			prefix, err = pack7z(ctx, w, srcAbs, opts)
		default:
			w.Abort()
			return res, fmt.Errorf("不支持的输入格式：%s（支持目录、zip、7z、tar、tar.gz、tar.zst、tar.bz2，其他压缩包请先转换）", filepath.Base(srcAbs))
		}
	}
	if err != nil {
		w.Abort()
		return res, err
	}
	res.ArchivePrefix = prefix
	return completePackBuild(ctx, w, outAbs, opts, res)
}

func packDirectory(ctx context.Context, w *packWriter, srcAbs, outAbs string, opts packBuildOptions) error {
	outDir := filepath.Dir(outAbs)
	type dirItem struct {
		path    string
		entry   string
		modTime time.Time
		size    int64
	}
	var items []dirItem
	err := filepath.WalkDir(srcAbs, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(srcAbs, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipPackDirSegment(name) {
				return filepath.SkipDir
			}
			if abs, err := filepath.Abs(p); err == nil && abs == outDir {
				return filepath.SkipDir
			}
			return nil
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return err
		}
		if abs == outAbs || (filepath.Dir(abs) == outDir && strings.HasPrefix(name, ".rmopk-") && strings.HasSuffix(name, ".tmp")) {
			return nil
		}
		if skipPackFileSegment(name) {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry, ok := normalizePackEntryName(filepath.ToSlash(rel))
		if !ok || skipPackArchivePath(entry) {
			return nil
		}
		items = append(items, dirItem{path: p, entry: entry, modTime: info.ModTime(), size: info.Size()})
		return nil
	})
	if err != nil {
		return err
	}
	// Write entries in normalized path order so co-located game data (for
	// example www/data/*.json and www/js) stays contiguous in the pack.
	sort.Slice(items, func(i, j int) bool { return items[i].entry < items[j].entry })
	pipe := make([]packPipelineItem, len(items))
	for i, it := range items {
		path := it.path
		pipe[i] = packPipelineItem{
			name: it.entry, modTime: it.modTime, size: it.size,
			open: func() (io.ReadCloser, error) { return os.Open(path) },
		}
	}
	workers, maxFile := packPipelineLimits(opts)
	return addPackItemsConcurrent(ctx, w, pipe, workers, maxFile)
}

type packPipelineItem struct {
	name    string
	modTime time.Time
	size    int64
	open    func() (io.ReadCloser, error)
}

func packPipelineLimits(opts packBuildOptions) (workers int, maxFile int64) {
	workers = opts.PrefetchWorkers
	if workers < 1 {
		workers = defaultPackPrefetchWorkers
	}
	if workers > 32 {
		workers = 32
	}
	maxFile = opts.PrefetchMaxFile
	if maxFile <= 0 {
		maxFile = defaultPackPrefetchMaxFile
	}
	return workers, maxFile
}

// addPackItemsConcurrent reads and compresses small items on a bounded worker
// pool, then writes them in path order. The pending window is byte-bounded so
// additional small files can be prefetched while a slow head item is still in
// flight. Items above maxFile are streamed sequentially in the writer to keep
// memory bounded.
func addPackItemsConcurrent(ctx context.Context, w *packWriter, items []packPipelineItem, workers int, maxFile int64) error {
	if len(items) == 0 {
		return nil
	}
	if workers < 1 {
		workers = 1
	}
	if workers > len(items) {
		workers = len(items)
	}
	maxItems, maxBytes := packPendingWindowLimits(workers, maxFile)
	weights := make([]int64, len(items))
	for i := range items {
		weights[i] = packPendingItemWeight(items[i].size, items[i].size >= 0, maxFile)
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
	type pipelineResult struct {
		idx      int
		prepared packPreparedEntry
		big      bool
		err      error
	}
	jobs := make(chan int)
	results := make(chan pipelineResult, maxItems)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			enc := encoders[worker]
			for idx := range jobs {
				it := items[idx]
				if it.size > maxFile {
					results <- pipelineResult{idx: idx, big: true}
					continue
				}
				rc, err := it.open()
				if err != nil {
					results <- pipelineResult{idx: idx, err: err}
					continue
				}
				var data []byte
				var readErr error
				if it.size >= 0 {
					data, readErr = readPackFileBytes(rc, it.size)
				} else {
					data, readErr = io.ReadAll(io.LimitReader(rc, maxFile+1))
				}
				closeErr := rc.Close()
				if readErr == nil {
					readErr = closeErr
				}
				if readErr != nil {
					results <- pipelineResult{idx: idx, err: readErr}
					continue
				}
				if it.size >= 0 && int64(len(data)) != it.size {
					results <- pipelineResult{idx: idx, err: fmt.Errorf("文件大小在转换期间发生变化：%s", it.name)}
					continue
				}
				if it.size < 0 && int64(len(data)) > maxFile {
					results <- pipelineResult{idx: idx, big: true}
					continue
				}
				prep := w.PrepareEntry(enc, it.name, it.modTime, data)
				results <- pipelineResult{idx: idx, prepared: prep}
			}
		}(i)
	}
	go func() {
		defer close(jobs)
		for i := range items {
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
	pending := map[int]pipelineResult{}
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
			it := items[next]
			if cur.big {
				rc, err := it.open()
				if err != nil {
					writeErr = err
					cancel()
					break
				}
				var addErr error
				if it.size >= 0 {
					addErr = w.Add(it.name, it.modTime, it.size, rc)
				} else {
					addErr = w.Add(it.name, it.modTime, -1, rc)
				}
				closeErr := rc.Close()
				if addErr == nil {
					addErr = closeErr
				}
				if addErr != nil {
					writeErr = addErr
					cancel()
					break
				}
			} else if err := w.AddPrepared(cur.prepared); err != nil {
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
	if next < len(items) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("打包中断：仅写入 %d/%d 个文件", next, len(items))
	}
	return nil
}

func stripArchivePrefix(name, prefix string) (string, bool) {
	if prefix == "" {
		return name, true
	}
	p := prefix + "/"
	if !strings.HasPrefix(name, p) {
		return "", false
	}
	out := strings.TrimPrefix(name, p)
	if out == "" {
		return "", false
	}
	return out, true
}

func packZip(ctx context.Context, w *packWriter, srcAbs string, opts packBuildOptions) (string, error) {
	zr, err := zip.OpenReader(srcAbs)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	type item struct {
		file *zip.File
		name string
	}
	items := make([]item, 0, len(zr.File))
	rawNames := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") || f.FileInfo().Mode()&fs.ModeSymlink != 0 {
			continue
		}
		if !f.FileInfo().Mode().IsRegular() && f.FileInfo().Mode() != 0 {
			continue
		}
		name := decodeZipEntryName(f.Name, f.NonUTF8)
		clean, ok := normalizePackEntryName(name)
		if !ok || skipPackArchivePath(clean) {
			continue
		}
		items = append(items, item{file: f, name: clean})
		rawNames = append(rawNames, clean)
	}
	prefix := detectPackRootPrefix(rawNames)
	selected := make([]packPipelineItem, 0, len(items))
	for _, it := range items {
		rel, ok := stripArchivePrefix(it.name, prefix)
		if !ok || skipPackArchivePath(rel) {
			continue
		}
		file := it.file
		selected = append(selected, packPipelineItem{
			name: rel, size: file.FileInfo().Size(), modTime: file.Modified,
			open: file.Open,
		})
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].name < selected[j].name })
	workers, maxFile := packPipelineLimits(opts)
	if err := addPackItemsConcurrent(ctx, w, selected, workers, maxFile); err != nil {
		return prefix, err
	}
	return prefix, nil
}

func pack7z(ctx context.Context, w *packWriter, srcAbs string, opts packBuildOptions) (prefix string, err error) {
	defer func() {
		if r := recover(); r != nil {
			prefix = ""
			err = fmt.Errorf("7z archive parser panic: %v", r)
		}
	}()
	zr, err := sevenzip.OpenReader(srcAbs)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	type item struct {
		file *sevenzip.File
		name string
	}
	items := make([]item, 0, len(zr.File))
	rawNames := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		clean, ok := normalizePackEntryName(f.Name)
		if !ok || skipPackArchivePath(clean) {
			continue
		}
		items = append(items, item{file: f, name: clean})
		rawNames = append(rawNames, clean)
	}
	prefix = detectPackRootPrefix(rawNames)
	selected := make([]packPipelineItem, 0, len(items))
	for _, it := range items {
		rel, ok := stripArchivePrefix(it.name, prefix)
		if !ok || skipPackArchivePath(rel) {
			continue
		}
		file := it.file
		selected = append(selected, packPipelineItem{
			name: rel, size: file.FileInfo().Size(), modTime: file.Modified,
			open: func() (io.ReadCloser, error) { return openSevenzipFile(file) },
		})
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].name < selected[j].name })
	workers, maxFile := packPipelineLimits(opts)
	if err := addPackItemsConcurrent(ctx, w, selected, workers, maxFile); err != nil {
		return prefix, err
	}
	return prefix, nil
}

func openGzipStream(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	gr, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &packMultiCloser{Reader: gr, closers: []io.Closer{gr, f}}, nil
}

func openZstdStream(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	dec, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
	if err != nil {
		f.Close()
		return nil, err
	}
	return &packMultiCloser{Reader: dec, closers: []io.Closer{closeFunc(func() error { dec.Close(); return nil }), f}}, nil
}

func openBzip2Stream(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &packMultiCloser{Reader: bzip2.NewReader(f), closers: []io.Closer{f}}, nil
}
