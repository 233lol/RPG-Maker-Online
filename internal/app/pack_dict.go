package app

import (
	"archive/tar"
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bodgit/sevenzip"
	"github.com/klauspost/compress/zstd"

	"rpgmaker-online/internal/packfmt"
)

const (
	// The dictionary is stored in the pack header region and is used for all
	// compressible entries. It is only trained when the game has enough text
	// to amortize its size.
	packDictionaryTargetSize   = 64 << 10
	packDictionaryMaxSample    = 8 << 10
	packDictionaryMaxSamples   = 128
	packDictionaryMaxSampleSum = 1 << 20
	packDictionaryMinSamples   = 8
	packDictionaryMinSampleSum = 128 << 10
	packDictionaryID           = 1
)

var packDictSampleBufPool = sync.Pool{
	New: func() any { return make([]byte, packDictionaryMaxSample) },
}

// readPackDictionarySample reads at most packDictionaryMaxSample bytes using a
// pooled fixed-size buffer and returns an owned copy. Dictionary sampling only
// needs the prefix of each candidate file.
func readPackDictionarySample(r io.Reader) []byte {
	buf := packDictSampleBufPool.Get().([]byte)
	if cap(buf) < packDictionaryMaxSample {
		buf = make([]byte, packDictionaryMaxSample)
	} else {
		buf = buf[:packDictionaryMaxSample]
	}
	n, _ := io.ReadFull(r, buf)
	out := append([]byte(nil), buf[:n]...)
	packDictSampleBufPool.Put(buf)
	return out
}

var packDictionaryExtensions = map[string]bool{
	".json": true, ".js": true, ".mjs": true, ".cjs": true, ".jsx": true,
	".ts": true, ".tsx": true, ".html": true, ".htm": true, ".css": true,
	".scss": true, ".xml": true, ".svg": true, ".txt": true, ".csv": true,
	".tsv": true, ".map": true, ".md": true, ".ini": true, ".cfg": true,
	".yml": true, ".yaml": true, ".toml": true, ".plist": true, ".fnt": true,
	".glsl": true, ".vert": true, ".frag": true, ".tmx": true, ".rpy": true,
	".rmmzplugin": true, ".rmmvplugin": true,
}

func packDictionaryCandidate(name string) bool {
	return packDictionaryExtensions[filepath.Ext(strings.ToLower(name))]
}

type packDictSampler struct {
	contents       [][]byte
	total          int
	totalTextBytes int64
}

func (s *packDictSampler) full() bool {
	return len(s.contents) >= packDictionaryMaxSamples || s.total >= packDictionaryMaxSampleSum
}

func (s *packDictSampler) add(data []byte) {
	if len(data) < 16 || s.full() {
		return
	}
	if len(data) > packDictionaryMaxSample {
		data = data[:packDictionaryMaxSample]
	}
	s.contents = append(s.contents, append([]byte(nil), data...))
	s.total += len(data)
}

func (s *packDictSampler) build(dictLevel int) []byte {
	if len(s.contents) < packDictionaryMinSamples || s.total < packDictionaryMinSampleSum {
		return nil
	}
	history := make([]byte, 0, packDictionaryTargetSize)
	per := packDictionaryTargetSize / len(s.contents)
	if per < 256 {
		per = 256
	}
	for _, c := range s.contents {
		if len(history) >= packDictionaryTargetSize {
			break
		}
		n := len(c)
		if n > per {
			n = per
		}
		if remain := packDictionaryTargetSize - len(history); n > remain {
			n = remain
		}
		history = append(history, c[:n]...)
	}
	if len(history) < 8 {
		return nil
	}
	dict, err := zstd.BuildDict(zstd.BuildDictOptions{
		ID:       packDictionaryID,
		Contents: s.contents,
		History:  history,
		Level:    packDictEncoderLevel(dictLevel),
	})
	if err != nil || len(dict) == 0 || len(dict) > packMaxDictionaryBytes {
		return nil
	}
	if s.total <= 0 || s.totalTextBytes <= 0 {
		return nil
	}
	// Measure the dictionary's benefit on the samples and scale it to the
	// game's text volume. The dictionary is stored in the pack itself, so skip
	// it unless the estimated entry savings cover its size. Encode samples in
	// parallel because each EncodeAll call runs on one goroutine.
	plainTotal, dictTotal, ok := measurePackDictionarySamples(s.contents, dict)
	if !ok || dictTotal >= plainTotal {
		return nil
	}
	estimatedSaving := (plainTotal - dictTotal) * s.totalTextBytes / int64(s.total)
	if estimatedSaving < int64(len(dict))*2 {
		return nil
	}
	return dict
}

// packSampleEncoderWindow returns the smallest power-of-two zstd window that
// can hold the dictionary plus one bounded sample. The samples are tiny, so
// using the library's 8 MiB default would only allocate unused history per
// encoder.
func packSampleEncoderWindow(dictLen int) int {
	need := int64(dictLen) + int64(packDictionaryMaxSample)
	window := int64(zstd.MinWindowSize)
	for window < need && window < 1<<20 {
		window <<= 1
	}
	if window < 128<<10 {
		window = 128 << 10
	}
	if window > 1<<20 {
		window = 1 << 20
	}
	return int(window)
}

// measurePackDictionarySamples compares zstd output with and without dict
// across the sampled contents using a small worker pool. Each worker owns its
// encoder pair, keeping results identical to the sequential loop.
func measurePackDictionarySamples(contents [][]byte, dict []byte) (plainTotal, dictTotal int64, ok bool) {
	if len(contents) == 0 {
		return 0, 0, true
	}
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > 8 {
		workers = 8
	}
	if workers > len(contents) {
		workers = len(contents)
	}
	windowSize := packSampleEncoderWindow(len(dict))
	plainCfg := packfmt.ZstdEncoderConfig{Level: zstd.SpeedFastest, WindowSize: windowSize}
	dictCfg := packfmt.ZstdEncoderConfig{Level: zstd.SpeedFastest, WindowSize: windowSize, Dict: dict}
	var next atomic.Int64
	var mu sync.Mutex
	var failed atomic.Bool
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Measurement only needs a relative estimate, so the fastest
			// level keeps this probe cheap while tracking real dictionary
			// savings closely.
			plainEnc, err := packfmt.AcquireZstdEncoder(plainCfg)
			if err != nil {
				failed.Store(true)
				return
			}
			defer packfmt.ReleaseZstdEncoder(plainEnc, plainCfg)
			dictEnc, err := packfmt.AcquireZstdEncoder(dictCfg)
			if err != nil {
				failed.Store(true)
				return
			}
			defer packfmt.ReleaseZstdEncoder(dictEnc, dictCfg)
			var plain, dictSum int64
			for {
				idx := int(next.Add(1) - 1)
				if idx >= len(contents) {
					break
				}
				c := contents[idx]
				plain += int64(len(plainEnc.EncodeAll(c, nil)))
				dictSum += int64(len(dictEnc.EncodeAll(c, nil)))
			}
			mu.Lock()
			plainTotal += plain
			dictTotal += dictSum
			mu.Unlock()
		}()
	}
	wg.Wait()
	if failed.Load() {
		return 0, 0, false
	}
	return plainTotal, dictTotal, true
}

// samplePackDictionaryDir samples a bounded amount of text from a game
// directory. Sampling is best-effort: errors leave the pack without a
// dictionary rather than failing conversion.
func packPickUniform[T any](items []T, max int) []T {
	if max <= 0 || len(items) <= max {
		return items
	}
	out := make([]T, 0, max)
	for i := 0; i < max; i++ {
		out = append(out, items[i*len(items)/max])
	}
	return out
}

func samplePackDictionaryDir(ctx context.Context, srcAbs, outAbs string, dictLevel int) []byte {
	outDir := filepath.Dir(outAbs)
	var paths []string
	var totalText int64
	_ = filepath.WalkDir(srcAbs, func(p string, d os.DirEntry, walkErr error) error {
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
		if skipPackFileSegment(name) || !d.Type().IsRegular() {
			return nil
		}
		entry, ok := normalizePackEntryName(filepath.ToSlash(rel))
		if !ok || skipPackArchivePath(entry) || !packDictionaryCandidate(entry) {
			return nil
		}
		paths = append(paths, p)
		if info, err := d.Info(); err == nil && info.Size() > 0 {
			totalText += info.Size()
		}
		return nil
	})
	sampler := packDictSampler{totalTextBytes: totalText}
	selected := packPickUniform(paths, packDictionaryMaxSamples)
	samples := readPackDictionarySamples(ctx, selected)
	for _, data := range samples {
		if ctx.Err() != nil || sampler.full() {
			break
		}
		sampler.add(data)
	}
	return sampler.build(dictLevel)
}

// readPackDictionarySamples reads bounded samples from selected local files
// in parallel while preserving their order for deterministic dictionary
// training.
func readPackDictionarySamples(ctx context.Context, paths []string) [][]byte {
	out := make([][]byte, len(paths))
	if len(paths) == 0 {
		return out
	}
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > 8 {
		workers = 8
	}
	if workers > len(paths) {
		workers = len(paths)
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idx := int(next.Add(1) - 1)
				if idx >= len(paths) || ctx.Err() != nil {
					return
				}
				f, err := os.Open(paths[idx])
				if err != nil {
					continue
				}
				out[idx] = readPackDictionarySample(f)
				f.Close()
			}
		}()
	}
	wg.Wait()
	return out
}

func samplePackDictionaryZip(ctx context.Context, srcAbs string, dictLevel int) []byte {
	zr, err := zip.OpenReader(srcAbs)
	if err != nil {
		return nil
	}
	defer zr.Close()
	type candidate struct {
		file *zip.File
		name string
		size int64
	}
	var all []candidate
	var totalText int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		clean, ok := normalizePackEntryName(decodeZipEntryName(f.Name, f.NonUTF8))
		if !ok || skipPackArchivePath(clean) || !packDictionaryCandidate(clean) {
			continue
		}
		size := f.FileInfo().Size()
		all = append(all, candidate{file: f, name: clean, size: size})
		if size > 0 {
			totalText += size
		}
	}
	sampler := packDictSampler{totalTextBytes: totalText}
	for _, it := range packPickUniform(all, packDictionaryMaxSamples) {
		if ctx.Err() != nil || sampler.full() {
			break
		}
		rc, err := it.file.Open()
		if err != nil {
			continue
		}
		data := readPackDictionarySample(rc)
		rc.Close()
		sampler.add(data)
	}
	return sampler.build(dictLevel)
}

func samplePackDictionary7z(ctx context.Context, srcAbs string, dictLevel int) (out []byte) {
	defer func() {
		if r := recover(); r != nil {
			out = nil
		}
	}()
	zr, err := sevenzip.OpenReader(srcAbs)
	if err != nil {
		return nil
	}
	defer zr.Close()
	type candidate struct {
		file *sevenzip.File
		name string
		size int64
	}
	var all []candidate
	var totalText int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		clean, ok := normalizePackEntryName(f.Name)
		if !ok || skipPackArchivePath(clean) || !packDictionaryCandidate(clean) {
			continue
		}
		size := f.FileInfo().Size()
		all = append(all, candidate{file: f, name: clean, size: size})
		if size > 0 {
			totalText += size
		}
	}
	sampler := packDictSampler{totalTextBytes: totalText}
	for _, it := range packPickUniform(all, packDictionaryMaxSamples) {
		if ctx.Err() != nil || sampler.full() {
			break
		}
		rc, err := openSevenzipFile(it.file)
		if err != nil {
			continue
		}
		data := readPackDictionarySample(rc)
		rc.Close()
		sampler.add(data)
	}
	return sampler.build(dictLevel)
}

const packDictionaryFSSamples = 32

func samplePackDictionaryFS(ctx context.Context, gfs gameFS, files []packFSFile, dictLevel int) []byte {
	var candidates []packFSFile
	for _, f := range files {
		if packDictionaryCandidate(f.name) {
			candidates = append(candidates, f)
		}
	}
	var sampler packDictSampler
	selected := packPickUniform(candidates, packDictionaryFSSamples)
	var sampledFull int64
	opened := 0
	for _, f := range selected {
		if ctx.Err() != nil || sampler.full() {
			break
		}
		rc, info, err := gfs.Open(ctx, f.rel, 0, packDictionaryMaxSample)
		if err != nil {
			continue
		}
		data := readPackDictionarySample(rc)
		rc.Close()
		opened++
		if info.Size > 0 {
			sampledFull += info.Size
		}
		sampler.add(data)
	}
	if opened > 0 {
		sampler.totalTextBytes = sampledFull * int64(len(candidates)) / int64(opened)
	}
	return sampler.build(dictLevel)
}

func samplePackDictionaryTar(ctx context.Context, srcAbs string, open func() (io.ReadCloser, error), dictLevel int) []byte {
	rc, err := open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	sampler := packDictSampler{}
	var totalText int64
	for {
		if ctx.Err() != nil {
			break
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean, ok := normalizePackEntryName(hdr.Name)
		if !ok || skipPackArchivePath(clean) || !packDictionaryCandidate(clean) {
			continue
		}
		if hdr.Size > 0 {
			totalText += hdr.Size
		}
		if !sampler.full() && hdr.Size >= 16 {
			sampler.add(readPackDictionarySample(tr))
		}
	}
	sampler.totalTextBytes = totalText
	return sampler.build(dictLevel)
}

func packSampleDictionaryPath(ctx context.Context, srcAbs, outAbs string, st os.FileInfo, dictLevel int) []byte {
	if st.IsDir() {
		return samplePackDictionaryDir(ctx, srcAbs, outAbs, dictLevel)
	}
	low := strings.ToLower(srcAbs)
	switch {
	case strings.HasSuffix(low, ".zip"):
		return samplePackDictionaryZip(ctx, srcAbs, dictLevel)
	case strings.HasSuffix(low, ".7z"):
		return samplePackDictionary7z(ctx, srcAbs, dictLevel)
	case strings.HasSuffix(low, ".tar"):
		return samplePackDictionaryTar(ctx, srcAbs, func() (io.ReadCloser, error) { return os.Open(srcAbs) }, dictLevel)
	case strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz"):
		return samplePackDictionaryTar(ctx, srcAbs, func() (io.ReadCloser, error) { return openGzipStream(srcAbs) }, dictLevel)
	case strings.HasSuffix(low, ".tar.zst") || strings.HasSuffix(low, ".tzst"):
		return samplePackDictionaryTar(ctx, srcAbs, func() (io.ReadCloser, error) { return openZstdStream(srcAbs) }, dictLevel)
	case strings.HasSuffix(low, ".tar.bz2") || strings.HasSuffix(low, ".tbz2"):
		return samplePackDictionaryTar(ctx, srcAbs, func() (io.ReadCloser, error) { return openBzip2Stream(srcAbs) }, dictLevel)
	default:
		return nil
	}
}
