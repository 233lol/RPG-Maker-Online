package app

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// packArchiveSourceDirect converts a tar/zip/7z archive exposed through a
// packGameFS without downloading the whole archive to a local temp file. It
// reads the archive index through bounded range requests and streams decoded
// entries through the existing packGameFS entry readers.
func packArchiveSourceDirect(ctx context.Context, pg *packGameFS, outAbs string, opts packBuildOptions) (packBuildResult, error) {
	kind := ""
	switch {
	case strings.HasPrefix(pg.Identity(), "tar|"):
		kind = storageKindTar()
	case strings.HasPrefix(pg.Identity(), "zip|"):
		kind = storageKindZip()
	case strings.HasPrefix(pg.Identity(), "7z|"):
		kind = storageKind7z()
	default:
		return packBuildResult{}, fmt.Errorf("不支持的归档来源：%s", pg.Identity())
	}
	output := outAbs
	if opts.Target != nil && opts.Target.Output != "" {
		output = opts.Target.Output
	}
	res := packBuildResult{Source: pg.src.Identity(), Output: output, InputFormat: kind, CompressMode: opts.Write.Compress}
	idx, err := pg.index(ctx)
	if err != nil {
		return res, err
	}
	if len(idx.Entries) == 0 {
		return res, errPackNoGame
	}
	names := make([]string, len(idx.Entries))
	for i := range idx.Entries {
		names[i] = idx.Entries[i].Name
	}
	prefix := detectPackRootPrefix(names)
	seen := make(map[string]bool, len(idx.Entries))
	files := make([]packFSFile, 0, len(idx.Entries))
	for i := range idx.Entries {
		entryName := idx.Entries[i].Name
		rel, ok := stripArchivePrefix(entryName, prefix)
		if !ok || skipPackArchivePath(rel) {
			continue
		}
		rel, ok = normalizePackEntryName(rel)
		if !ok || rel == "" {
			continue
		}
		if seen[rel] {
			return res, fmt.Errorf("压缩包内存在重复路径：%s", rel)
		}
		seen[rel] = true
		files = append(files, packFSFile{rel: entryName, name: rel, size: idx.Entries[i].Size, sizeKnown: true})
	}
	if len(files) == 0 {
		return res, errPackNoGame
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	writeOpts := opts.Write
	if !opts.DisableDictionary && opts.Write.Compress != "none" && len(writeOpts.Dict) == 0 {
		writeOpts.Dict = samplePackDictionaryFS(ctx, pg, files, writeOpts.DictLevel)
	}
	w, err := openPackBuildWriter(outAbs, writeOpts, opts)
	if err != nil {
		return res, err
	}
	w.Progress = opts.Progress
	workers, maxFile := packPipelineLimits(opts)
	if err := addPackFSFilesConcurrent(ctx, pg, w, files, workers, maxFile); err != nil {
		w.Abort()
		return res, err
	}
	res.ArchivePrefix = prefix
	return finishPackBuild(ctx, w, outAbs, opts, res)
}
