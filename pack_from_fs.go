package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	packPrefetchWorkers = 4
	packPrefetchMaxFile = 8 << 20
)

type packFSFile struct {
	rel  string // path passed to gameFS
	name string // normalized pack entry name
}

type packPrefetchResult struct {
	rel  string
	name string
	data []byte
	info gameFileInfo
	big  bool
	err  error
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
	if _, err := os.Stat(outAbs); err == nil && !opts.Force {
		return packBuildResult{}, fmt.Errorf("输出文件已存在：%s（使用 -force 覆盖）", outAbs)
	}
	// Archive-backed gameFS (S3/local tar) is converted by streaming the
	// underlying archive sequentially instead of issuing one range request per
	// file.
	if pg, ok := gfs.(*packGameFS); ok && strings.HasPrefix(pg.Identity(), "tar|") {
		return packTarSourceToFile(ctx, pg, outAbs, opts)
	}
	res := packBuildResult{Source: gfs.Identity(), Output: outAbs, InputFormat: "gamefs", CompressMode: mode}
	files, err := collectPackFSFiles(ctx, gfs)
	if err != nil {
		return res, err
	}
	if len(files) == 0 {
		return res, errPackNoGame
	}
	w, err := newPackWriter(outAbs, opts.Write)
	if err != nil {
		return res, err
	}
	w.progress = opts.Progress
	if err := addPackFSFilesConcurrent(ctx, gfs, w, files); err != nil {
		w.Abort()
		return res, err
	}
	return finishPackBuild(ctx, w, outAbs, res)
}

// packTarSourceToFile streams a tar archive from a packSource (local or S3)
// twice: once to build the entry index and once to copy into the pack.
func packTarSourceToFile(ctx context.Context, pg *packGameFS, outAbs string, opts packBuildOptions) (packBuildResult, error) {
	res := packBuildResult{Source: pg.src.Identity(), Output: outAbs, InputFormat: "tar", CompressMode: opts.Write.Compress}
	w, err := newPackWriter(outAbs, opts.Write)
	if err != nil {
		return res, err
	}
	w.progress = opts.Progress
	prefix, err := packTarStream(ctx, w, "", func() (io.ReadCloser, error) {
		return pg.src.OpenRange(ctx, 0, -1)
	})
	if err != nil {
		w.Abort()
		return res, err
	}
	res.ArchivePrefix = prefix
	return finishPackBuild(ctx, w, outAbs, res)
}

func finishPackBuild(ctx context.Context, w *packWriter, outAbs string, res packBuildResult) (packBuildResult, error) {
	files := len(w.entries)
	if files == 0 {
		w.Abort()
		return res, errPackNoGame
	}
	if err := w.finalize(); err != nil {
		w.Abort()
		return res, err
	}
	tmpPath := w.tmpPath
	packFS := newPackGameFS(newLocalPackSource(tmpPath), nil, "", 0)
	meta, ok := detectGameFS(ctx, packFS, strings.TrimSuffix(filepath.Base(outAbs), filepath.Ext(outAbs)))
	if !ok {
		w.Abort()
		return res, errPackNoGame
	}
	_, totalBytes, storedBytes, err := packIndexDescription(tmpPath)
	if err != nil {
		w.Abort()
		return res, err
	}
	if err := w.commitTemp(); err != nil {
		w.Abort()
		return res, err
	}
	res.WebPrefix = meta.WebPrefix
	res.WebRoot = packPathDisplay(outAbs, meta.WebPrefix)
	res.Engine = meta.Engine
	res.Name = meta.Name
	res.Files = files
	res.TotalBytes = totalBytes
	res.StoredBytes = storedBytes
	res.Compressed = storedBytes < totalBytes
	return res, nil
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
			out = append(out, packFSFile{rel: child, name: clean})
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	return out, nil
}

// addPackFSFilesConcurrent fetches small files in bounded parallel batches and
// writes them in the original order. Files above packPrefetchMaxFile are
// streamed sequentially to keep memory usage bounded.
func addPackFSFilesConcurrent(ctx context.Context, gfs gameFS, w *packWriter, files []packFSFile) error {
	for start := 0; start < len(files); start += packPrefetchWorkers {
		end := start + packPrefetchWorkers
		if end > len(files) {
			end = len(files)
		}
		batch := files[start:end]
		results := make([]packPrefetchResult, len(batch))
		var wg sync.WaitGroup
		for i := range batch {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				f := batch[i]
				r := packPrefetchResult{rel: f.rel, name: f.name}
				info, err := gfs.Stat(ctx, f.rel)
				if err != nil {
					r.err = err
					results[i] = r
					return
				}
				if info.Size > packPrefetchMaxFile {
					r.big = true
					r.info = info
					results[i] = r
					return
				}
				rc, openedInfo, err := gfs.Open(ctx, f.rel, 0, -1)
				if err != nil {
					r.err = err
					results[i] = r
					return
				}
				if openedInfo.Size > packPrefetchMaxFile {
					_ = rc.Close()
					r.big = true
					r.info = openedInfo
					results[i] = r
					return
				}
				data, readErr := io.ReadAll(io.LimitReader(rc, openedInfo.Size+1))
				closeErr := rc.Close()
				if readErr == nil {
					readErr = closeErr
				}
				if readErr != nil {
					r.err = readErr
					results[i] = r
					return
				}
				if int64(len(data)) != openedInfo.Size {
					r.err = fmt.Errorf("文件大小在转换期间发生变化：%s", f.rel)
					results[i] = r
					return
				}
				r.data = data
				r.info = openedInfo
				results[i] = r
			}(i)
		}
		wg.Wait()
		for _, r := range results {
			if r.err != nil {
				return r.err
			}
			if r.big {
				rc, info, err := gfs.Open(ctx, r.rel, 0, -1)
				if err != nil {
					return err
				}
				addErr := w.Add(r.name, info.ModTime, info.Size, rc)
				closeErr := rc.Close()
				if addErr != nil {
					return addErr
				}
				if closeErr != nil {
					return closeErr
				}
				continue
			}
			if err := w.Add(r.name, r.info.ModTime, r.info.Size, bytes.NewReader(r.data)); err != nil {
				return err
			}
		}
	}
	return nil
}
