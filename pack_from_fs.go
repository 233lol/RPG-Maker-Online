package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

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
	res := packBuildResult{Source: gfs.Identity(), Output: outAbs, InputFormat: "gamefs", CompressMode: mode}
	w, err := newPackWriter(outAbs, opts.Write)
	if err != nil {
		return res, err
	}
	w.progress = opts.Progress
	files := 0
	total := int64(0)
	startRel := ""
	stripPrefix := ""
	if pg, ok := gfs.(*packGameFS); ok && strings.HasPrefix(pg.Identity(), "tar|") {
		if idx, err := pg.index(ctx); err == nil {
			if p := detectTarRootPrefix(idx); p != "" {
				startRel = p
				stripPrefix = p + "/"
			}
		}
	}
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
			packName := child
			if stripPrefix != "" {
				packName = strings.TrimPrefix(child, stripPrefix)
			}
			if e.IsDir {
				if skipPackDirSegment(e.Name) {
					continue
				}
				if _, ok := normalizePackEntryName(packName); !ok {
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
			clean, ok := normalizePackEntryName(packName)
			if !ok || skipPackArchivePath(clean) {
				continue
			}
			rc, info, err := gfs.Open(ctx, child, 0, -1)
			if err != nil {
				return err
			}
			addErr := w.Add(clean, info.ModTime, info.Size, rc)
			rc.Close()
			if addErr != nil {
				return addErr
			}
			files++
			total += info.Size
			if opts.Progress != nil {
				opts.Progress(files, total)
			}
		}
		return nil
	}
	if err := walk(startRel); err != nil {
		w.Abort()
		return res, err
	}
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
