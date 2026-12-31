package app

import (
	"archive/tar"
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
		case strings.HasSuffix(low, ".tar"):
			res.InputFormat = "tar"
			prefix, err = packTarStream(ctx, w, srcAbs, func() (io.ReadCloser, error) {
				return os.Open(srcAbs)
			}, opts)
		case strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz"):
			res.InputFormat = "tar.gz"
			prefix, err = packTarStream(ctx, w, srcAbs, func() (io.ReadCloser, error) {
				return openGzipStream(srcAbs)
			}, opts)
		case strings.HasSuffix(low, ".tar.zst") || strings.HasSuffix(low, ".tzst"):
			res.InputFormat = "tar.zst"
			prefix, err = packTarStream(ctx, w, srcAbs, func() (io.ReadCloser, error) {
				return openZstdStream(srcAbs)
			}, opts)
		case strings.HasSuffix(low, ".tar.bz2") || strings.HasSuffix(low, ".tbz2"):
			res.InputFormat = "tar.bz2"
			prefix, err = packTarStream(ctx, w, srcAbs, func() (io.ReadCloser, error) {
				return openBzip2Stream(srcAbs)
			}, opts)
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
// pool, then writes them in path order. Items above maxFile are streamed
// sequentially in the writer to keep memory bounded.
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
	encoders := make([]*zstd.Encoder, workers)
	for i := range encoders {
		enc, err := w.NewEntryEncoder()
		if err != nil {
			for j := 0; j < i; j++ {
				encoders[j].Close()
			}
			return err
		}
		encoders[i] = enc
	}
	defer func() {
		for _, enc := range encoders {
			enc.Close()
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
	results := make(chan pipelineResult, workers)
	slots := make(chan struct{}, workers)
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
				prep := w.PrepareEntry(enc, it.name, it.modTime, data)
				results <- pipelineResult{idx: idx, prepared: prep}
			}
		}(i)
	}
	go func() {
		defer close(jobs)
		for i := range items {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			select {
			case jobs <- i:
			case <-ctx.Done():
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
				addErr := w.Add(it.name, it.modTime, it.size, rc)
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
			<-slots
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

type tarItemMeta struct {
	name    string
	rel     string
	size    int64
	modTime time.Time
}

func packTarStream(ctx context.Context, w *packWriter, srcAbs string, open func() (io.ReadCloser, error), opts packBuildOptions) (string, error) {
	// First pass: list regular files and find a wrapper directory.
	var items []tarItemMeta
	rawNames := []string{}
	rc, err := open()
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(rc)
	for {
		if err := ctx.Err(); err != nil {
			rc.Close()
			return "", err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			rc.Close()
			return "", err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean, ok := normalizePackEntryName(hdr.Name)
		if !ok || skipPackArchivePath(clean) {
			continue
		}
		items = append(items, tarItemMeta{name: clean, size: hdr.Size, modTime: hdr.ModTime})
		rawNames = append(rawNames, clean)
	}
	rc.Close()
	prefix := detectPackRootPrefix(rawNames)
	// Select entries and keep them in archive order for the second pass.
	selected := map[string]tarItemMeta{}
	ordered := make([]tarItemMeta, 0, len(items))
	for _, it := range items {
		rel, ok := stripArchivePrefix(it.name, prefix)
		if !ok || skipPackArchivePath(rel) {
			continue
		}
		if _, dup := selected[it.name]; dup {
			return prefix, fmt.Errorf("压缩包内存在重复路径：%s", it.name)
		}
		it.rel = rel
		selected[it.name] = it
		ordered = append(ordered, it)
	}
	if len(selected) == 0 {
		return prefix, errPackNoGame
	}
	rc, err = open()
	if err != nil {
		return prefix, err
	}
	defer rc.Close()
	tr = tar.NewReader(rc)

	workers, maxFile := packPipelineLimits(opts)
	if workers > len(ordered) {
		workers = len(ordered)
	}
	if workers < 1 {
		workers = 1
	}
	encoders := make([]*zstd.Encoder, workers)
	for i := range encoders {
		enc, err := w.NewEntryEncoder()
		if err != nil {
			for j := 0; j < i; j++ {
				encoders[j].Close()
			}
			return prefix, err
		}
		encoders[i] = enc
	}
	defer func() {
		for _, enc := range encoders {
			enc.Close()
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
	results := make(chan tarSmallResult, workers)
	bigs := make(chan tarBigCommand)
	slots := make(chan struct{}, workers)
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
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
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
			<-slots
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
		return prefix, writeErr
	}
	if next < len(ordered) {
		if err := ctx.Err(); err != nil {
			return prefix, err
		}
		return prefix, fmt.Errorf("打包中断：仅写入 %d/%d 个文件", next, len(ordered))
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
