package app

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"strings"
)

// packOutputTarget lets a pack build write directly to a remote seekable
// target (for example SMB) instead of creating a local temporary .rmopk file.
type packOutputTarget struct {
	// Output is the user-facing path/URL recorded in packBuildResult.
	Output string
	// OpenWriter returns a writer that writes into the target staging file.
	OpenWriter func(opts packWriteOptions) (*packWriter, error)
	// Validate opens the finished output for index loading and game detection.
	Validate func(ctx context.Context) (packSource, *packIndex, error)
	// Commit makes the validated staging output visible at the final path.
	Commit func(ctx context.Context) error
	// Abort removes an unfinished staging output. It must be idempotent and
	// become a no-op after a successful Commit.
	Abort func()
}

func openPackBuildWriter(outAbs string, writeOpts packWriteOptions, opts packBuildOptions) (*packWriter, error) {
	if opts.Target != nil && opts.Target.OpenWriter != nil {
		return opts.Target.OpenWriter(writeOpts)
	}
	return newPackWriter(outAbs, writeOpts)
}

func completePackBuild(ctx context.Context, w *packWriter, outAbs string, opts packBuildOptions, res packBuildResult) (packBuildResult, error) {
	files := len(w.Entries)
	if files == 0 {
		w.Abort()
		return res, errPackNoGame
	}
	if err := w.Finalize(); err != nil {
		w.Abort()
		return res, err
	}
	var src packSource
	var idx *packIndex
	var err error
	display := outAbs
	baseName := filepath.Base(outAbs)
	if opts.Target != nil {
		if opts.Target.Validate == nil {
			return res, errors.New("打包输出目标缺少校验回调")
		}
		src, idx, err = opts.Target.Validate(ctx)
		if opts.Target.Output != "" {
			display = opts.Target.Output
			baseName = path.Base(strings.TrimRight(opts.Target.Output, "/"))
		}
	} else {
		src = newLocalPackSource(w.TmpPath)
		idx, err = loadPackIndex(ctx, src, nil)
	}
	if err != nil {
		w.Abort()
		return res, err
	}
	packFS := newPackGameFS(src, nil, "", 0)
	packFS.loadIndexFunc = func(context.Context) (*packIndex, error) { return idx, nil }
	meta, ok := detectGameFS(ctx, packFS, strings.TrimSuffix(baseName, filepath.Ext(baseName)))
	if !ok {
		w.Abort()
		return res, errPackNoGame
	}
	_, totalBytes, storedBytes := packIndexStats(idx)
	if opts.Target != nil {
		if opts.Target.Commit != nil {
			if err := opts.Target.Commit(ctx); err != nil {
				return res, err
			}
		}
		res.Output = opts.Target.Output
	} else {
		if err := w.CommitTemp(); err != nil {
			w.Abort()
			return res, err
		}
	}
	res.WebPrefix = meta.WebPrefix
	res.WebRoot = packPathDisplay(display, meta.WebPrefix)
	res.Engine = meta.Engine
	res.Name = meta.Name
	res.Files = files
	res.TotalBytes = totalBytes
	res.StoredBytes = storedBytes
	res.Compressed = storedBytes < totalBytes
	return res, nil
}
