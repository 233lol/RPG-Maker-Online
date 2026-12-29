package app

import (
	"archive/tar"
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/klauspost/compress/zstd"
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

func (s *packDictSampler) build() []byte {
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
		Level:    zstd.SpeedDefault,
	})
	if err != nil || len(dict) == 0 || len(dict) > packMaxDictionaryBytes {
		return nil
	}
	if s.total <= 0 || s.totalTextBytes <= 0 {
		return nil
	}
	// Measure the dictionary's benefit on the samples and scale it to the
	// game's text volume. The dictionary is stored in the pack itself, so skip
	// it unless the estimated entry savings cover its size.
	plainEnc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil
	}
	dictEnc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1), zstd.WithEncoderDict(dict))
	if err != nil {
		plainEnc.Close()
		return nil
	}
	var plainTotal, dictTotal int64
	for _, c := range s.contents {
		plainTotal += int64(len(plainEnc.EncodeAll(c, nil)))
		dictTotal += int64(len(dictEnc.EncodeAll(c, nil)))
	}
	plainEnc.Close()
	dictEnc.Close()
	if dictTotal >= plainTotal {
		return nil
	}
	estimatedSaving := (plainTotal - dictTotal) * s.totalTextBytes / int64(s.total)
	if estimatedSaving < int64(len(dict))*2 {
		return nil
	}
	return dict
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

func samplePackDictionaryDir(ctx context.Context, srcAbs, outAbs string) []byte {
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
	for _, p := range packPickUniform(paths, packDictionaryMaxSamples) {
		if ctx.Err() != nil || sampler.full() {
			break
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(f, packDictionaryMaxSample))
		f.Close()
		sampler.add(data)
	}
	return sampler.build()
}

func samplePackDictionaryZip(ctx context.Context, srcAbs string) []byte {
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
		data, _ := io.ReadAll(io.LimitReader(rc, packDictionaryMaxSample))
		rc.Close()
		sampler.add(data)
	}
	return sampler.build()
}

func samplePackDictionary7z(ctx context.Context, srcAbs string) (out []byte) {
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
		data, _ := io.ReadAll(io.LimitReader(rc, packDictionaryMaxSample))
		rc.Close()
		sampler.add(data)
	}
	return sampler.build()
}

const packDictionaryFSSamples = 32

func samplePackDictionaryFS(ctx context.Context, gfs gameFS, files []packFSFile) []byte {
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
		data, _ := io.ReadAll(io.LimitReader(rc, packDictionaryMaxSample))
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
	return sampler.build()
}

func samplePackDictionaryTar(ctx context.Context, srcAbs string, open func() (io.ReadCloser, error)) []byte {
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
			data, _ := io.ReadAll(io.LimitReader(tr, packDictionaryMaxSample))
			sampler.add(data)
		}
	}
	sampler.totalTextBytes = totalText
	return sampler.build()
}

func packSampleDictionaryPath(ctx context.Context, srcAbs, outAbs string, st os.FileInfo) []byte {
	if st.IsDir() {
		return samplePackDictionaryDir(ctx, srcAbs, outAbs)
	}
	low := strings.ToLower(srcAbs)
	switch {
	case strings.HasSuffix(low, ".zip"):
		return samplePackDictionaryZip(ctx, srcAbs)
	case strings.HasSuffix(low, ".7z"):
		return samplePackDictionary7z(ctx, srcAbs)
	case strings.HasSuffix(low, ".tar"):
		return samplePackDictionaryTar(ctx, srcAbs, func() (io.ReadCloser, error) { return os.Open(srcAbs) })
	case strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz"):
		return samplePackDictionaryTar(ctx, srcAbs, func() (io.ReadCloser, error) { return openGzipStream(srcAbs) })
	case strings.HasSuffix(low, ".tar.zst") || strings.HasSuffix(low, ".tzst"):
		return samplePackDictionaryTar(ctx, srcAbs, func() (io.ReadCloser, error) { return openZstdStream(srcAbs) })
	case strings.HasSuffix(low, ".tar.bz2") || strings.HasSuffix(low, ".tbz2"):
		return samplePackDictionaryTar(ctx, srcAbs, func() (io.ReadCloser, error) { return openBzip2Stream(srcAbs) })
	default:
		return nil
	}
}
