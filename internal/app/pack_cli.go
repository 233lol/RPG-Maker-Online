package app

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bodgit/sevenzip"
	"rpgmaker-online/internal/config"
)

func isS3PackLocation(loc string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(loc)), "s3://")
}

func openCliPackSource(location string) (packSource, error) {
	if !isS3PackLocation(location) {
		return newLocalPackSource(location), nil
	}
	bucket, key, ok := parseS3Ref(location)
	if !ok || bucket == "" || key == "" {
		return nil, fmt.Errorf("无效的对象存储压缩包路径：%s", location)
	}
	cfg := config.LoadEnvConfig()
	if cfg.S3Endpoint == "" || cfg.S3AccessKey == "" || cfg.S3SecretKey == "" {
		return nil, errors.New("对象存储未配置（需要 RMO_S3_ENDPOINT / RMO_S3_ACCESS_KEY / RMO_S3_SECRET_KEY）")
	}
	if cfg.S3Bucket == "" {
		cfg.S3Bucket = bucket
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		return nil, err
	}
	return newS3PackSource(svc, bucket, key), nil
}

func loadCliPackIndex(ctx context.Context, src packSource) (*packIndex, error) {
	idx, _, err := loadPackIndexVersioned(ctx, src, nil)
	return idx, err
}

func verifyCliPackLocation(ctx context.Context, location string, quick bool, progress func(done, total int)) (PackVerifyResult, error) {
	if !isS3PackLocation(location) {
		return VerifyPackFile(ctx, location, quick, progress)
	}
	src, err := openCliPackSource(location)
	if err != nil {
		return PackVerifyResult{}, err
	}
	return VerifyPackSource(ctx, src, location, quick, progress)
}

func defaultPackOutput(src string) string {
	src = filepath.Clean(src)
	low := strings.ToLower(src)
	for _, suffix := range []string{".tar.gz", ".tar.zst", ".tar.bz2", ".tgz", ".tzst", ".tbz2"} {
		if strings.HasSuffix(low, suffix) {
			return src[:len(src)-len(suffix)] + ".rmopk"
		}
	}
	if st, err := os.Stat(src); err == nil && st.IsDir() {
		return src + ".rmopk"
	}
	return strings.TrimSuffix(src, filepath.Ext(src)) + ".rmopk"
}

func runPackCLI(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "verify":
			return runPackVerifyCLI(args[1:])
		case "info":
			return runPackInfoCLI(args[1:])
		case "list":
			return runPackListCLI(args[1:])
		case "extract":
			return runPackExtractCLI(args[1:])
		case "repack":
			return runPackRepackCLI(args[1:])
		case "help", "-h", "--help":
			printPackCLIUsage()
			return 0
		}
	}
	return runPackBuildCLI(args)
}

func printPackCLIUsage() {
	fmt.Fprintf(os.Stderr, `Usage:
  rmo pack -src <directory|archive> [-out <file.rmopk>] [-compress auto|none|all] [-chunk-kb 0] [-level 0] [-dict-level 0] [-max-compress-mb 0] [-no-sync] [-force] [-verify=true] [-json]
  rmo pack verify <file.rmopk|s3://bucket/key.rmopk> [-quick] [-json]
  rmo pack info <file.rmopk|s3://bucket/key.rmopk> [-json]
  rmo pack list <file.rmopk|s3://bucket/key.rmopk> [-json]
  rmo pack extract <file.rmopk|s3://bucket/key.rmopk> <dest-dir> [-prefix path] [-exclude a,b] [-force]
  rmo pack repack <file.rmopk|s3://bucket/key.rmopk> [-out <file.rmopk>] [-compress auto|none|all] [-chunk-kb 0] [-level 0] [-dict-level 0] [-max-compress-mb 0] [-no-sync] [-force] [-verify=true] [-json]

Build converts an RPG Maker MV/MZ game directory, zip, 7z, tar, tar.gz, tar.zst or tar.bz2 archive
into the custom RMO pack format (.rmopk). Builds verify the output by default.
Verify checks header, index, footer and every entry's size and CRC32 (use -quick to skip entry payloads).
Info prints pack summary; list prints index entries; extract unpacks entries; repack re-encodes a pack.
Remote s3:// paths use RMO_S3_ENDPOINT / RMO_S3_ACCESS_KEY / RMO_S3_SECRET_KEY (and optional RMO_S3_REGION / RMO_S3_PATH_STYLE).
`)
}

func estimatePackSource(src string) (files int, totalBytes int64) {
	defer func() {
		if r := recover(); r != nil {
			files, totalBytes = 0, 0
		}
	}()
	st, err := os.Stat(src)
	if err != nil {
		return 0, 0
	}
	if st.IsDir() {
		_ = filepath.WalkDir(src, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			rel, err := filepath.Rel(src, p)
			if err != nil || rel == "." {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if skipPackDirSegment(name) {
					return filepath.SkipDir
				}
				return nil
			}
			if skipPackFileSegment(name) || !d.Type().IsRegular() {
				return nil
			}
			if entry, ok := normalizePackEntryName(filepath.ToSlash(rel)); ok && !skipPackArchivePath(entry) {
				if info, err := d.Info(); err == nil {
					files++
					totalBytes += info.Size()
				}
			}
			return nil
		})
		return files, totalBytes
	}
	low := strings.ToLower(src)
	switch {
	case strings.HasSuffix(low, ".zip"):
		if zr, err := zip.OpenReader(src); err == nil {
			defer zr.Close()
			for _, f := range zr.File {
				if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
					continue
				}
				clean, ok := normalizePackEntryName(decodeZipEntryName(f.Name, f.NonUTF8))
				if ok && !skipPackArchivePath(clean) {
					files++
					totalBytes += f.FileInfo().Size()
				}
			}
			return files, totalBytes
		}
	case strings.HasSuffix(low, ".7z"):
		if zr, err := sevenzip.OpenReader(src); err == nil {
			defer zr.Close()
			for _, f := range zr.File {
				if f.FileInfo().IsDir() {
					continue
				}
				if clean, ok := normalizePackEntryName(f.Name); ok && !skipPackArchivePath(clean) {
					files++
					totalBytes += f.FileInfo().Size()
				}
			}
			return files, totalBytes
		}
	}
	return 0, 0
}

func runPackBuildCLI(args []string) int {
	fs := flag.NewFlagSet("pack", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: rmo pack -src <directory|archive> [-out <file.rmopk>] [-compress auto|none|all] [-chunk-kb 0] [-level 0] [-dict-level 0] [-max-compress-mb 0] [-no-sync] [-force] [-verify=true] [-json]\n\n")
		fmt.Fprintf(os.Stderr, "Convert an RPG Maker MV/MZ game directory, zip, 7z, tar, tar.gz, tar.zst or tar.bz2 archive\n")
		fmt.Fprintf(os.Stderr, "into the custom RMO pack format (.rmopk).\n")
		fmt.Fprintf(os.Stderr, "Use 'rmo pack verify <file.rmopk>' to validate an existing pack.\n\n")
		fs.PrintDefaults()
	}
	var src, out, compress string
	var force, verify, jsonOut, noSync bool
	var chunkKB, level, dictLevel, maxCompressMB int
	fs.StringVar(&src, "src", "", "game directory or archive path")
	fs.StringVar(&out, "out", "", "output .rmopk path (default: <src>.rmopk)")
	fs.StringVar(&compress, "compress", "auto", "entry compression: auto, none or all")
	fs.IntVar(&chunkKB, "chunk-kb", 0, "zstd entry chunk size in KiB (0=auto, 16-4096)")
	fs.IntVar(&level, "level", 0, "zstd compression level (0=default, 1-22)")
	fs.IntVar(&dictLevel, "dict-level", 0, "zstd dictionary training level (0=fastest, 1-22)")
	fs.IntVar(&maxCompressMB, "max-compress-mb", config.EnvNonNegInt("RMO_PACK_MAX_COMPRESS_MB", 0), "maximum file size in MiB eligible for compression (0 uses mode defaults: auto 16, all 64)")
	fs.BoolVar(&noSync, "no-sync", config.EnvBool("RMO_PACK_NO_SYNC", false), "skip the final fsync for locally built temporary packs (direct outputs still sync)")
	fs.BoolVar(&jsonOut, "json", false, "print build result as JSON")
	fs.BoolVar(&force, "force", false, "overwrite an existing output file")
	fs.BoolVar(&verify, "verify", true, "verify entry payloads incrementally while writing and check final pack structure (use -verify=false to skip)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(src) == "" {
		fmt.Fprintln(os.Stderr, "pack: -src is required")
		fs.Usage()
		return 2
	}
	if maxCompressMB < 0 || maxCompressMB > maxPackCompressMB {
		fmt.Fprintln(os.Stderr, "pack: -max-compress-mb must be 0 or 1-65536")
		return 2
	}
	if strings.TrimSpace(out) == "" {
		out = defaultPackOutput(src)
	}
	started := time.Now()
	var estFiles int
	var estBytes int64
	if st, statErr := os.Stat(src); statErr != nil || !st.IsDir() {
		estFiles, estBytes = estimatePackSource(src)
	}
	lastPrint := time.Time{}
	res, err := PackToFile(context.Background(), src, out, packBuildOptions{
		Write: packWriteOptions{Compress: compress, ChunkSize: int64(chunkKB) << 10, Level: level, DictLevel: dictLevel, MaxCompressBytes: int64(maxCompressMB) << 20, NoSync: noSync, VerifyWrite: verify},
		Force: force,
		SourceScanned: func(files int, totalBytes int64) {
			estFiles, estBytes = files, totalBytes
		},
		Progress: func(files int, bytes int64) {
			now := time.Now()
			if files%200 == 0 || now.Sub(lastPrint) >= 500*time.Millisecond {
				lastPrint = now
				elapsed := now.Sub(started)
				line := fmt.Sprintf("\rpacking: %d files, %.1f MiB", files, float64(bytes)/(1<<20))
				if estFiles > 0 {
					line += fmt.Sprintf(" / %d", estFiles)
				}
				if estBytes > 0 {
					line += fmt.Sprintf(" (%.0f%%)", float64(bytes)*100/float64(estBytes))
					if bytes > 0 && elapsed > time.Second {
						remain := time.Duration(float64(elapsed) * float64(estBytes-bytes) / float64(bytes))
						if remain > 0 {
							line += fmt.Sprintf(", ETA %s", remain.Round(time.Second))
						}
					}
				} else if elapsed > time.Second && bytes > 0 {
					line += fmt.Sprintf(", %.1f MiB/s", float64(bytes)/(1<<20)/elapsed.Seconds())
				}
				fmt.Fprint(os.Stderr, line)
			}
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr)
		fmt.Fprintf(os.Stderr, "pack failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "\r%60s\r", "")
	if verify {
		// Payload CRCs were verified incrementally while writing; this pass
		// checks the finalized header/footer/index structure without decoding
		// every entry a second time.
		vr, verr := VerifyPackFile(context.Background(), res.Output, true, nil)
		if verr != nil {
			fmt.Fprintf(os.Stderr, "pack verification failed: %v\n", verr)
			return 1
		}
		if jsonOut {
			payload := map[string]any{"build": res, "verified": vr}
			out, _ := json.MarshalIndent(payload, "", "  ")
			fmt.Println(string(out))
			return 0
		}
		fmt.Printf("packed %s -> %s\n", res.Source, res.Output)
		_ = vr
	} else if jsonOut {
		out, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(out))
		return 0
	} else {
		fmt.Printf("packed %s -> %s\n", res.Source, res.Output)
	}
	ratio := 0.0
	if res.TotalBytes > 0 {
		ratio = float64(res.StoredBytes) / float64(res.TotalBytes) * 100
	}
	if jsonOut {
		// already printed above
		return 0
	}
	fmt.Printf("  format: %s, engine: %s, web root: /%s\n", res.InputFormat, res.Engine, res.WebPrefix)
	fmt.Printf("  files: %d, original: %d bytes, pack: %d bytes (%.1f%%)\n", res.Files, res.TotalBytes, res.StoredBytes, ratio)
	if res.ArchivePrefix != "" {
		fmt.Printf("  stripped archive wrapper: %s/\n", res.ArchivePrefix)
	}
	fmt.Printf("  compression: %s, elapsed: %s\n", res.CompressMode, time.Since(started).Round(time.Millisecond))
	fmt.Printf("  ready: scan/register the .rmopk in the manager admin UI\n")
	return 0
}

func runPackInfoCLI(args []string) int {
	fs := flag.NewFlagSet("pack info", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var jsonOut bool
	fs.BoolVar(&jsonOut, "json", false, "print info as JSON")
	var flagArgs, positional []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
		} else {
			positional = append(positional, arg)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "pack info: exactly one .rmopk file is required")
		return 2
	}
	res, err := verifyCliPackLocation(context.Background(), positional[0], true, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack info failed: %v\n", err)
		return 1
	}
	if jsonOut {
		out, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(out))
		return 0
	}
	ratio := 0.0
	if res.FileBytes > 0 {
		ratio = float64(res.TotalBytes) / float64(res.FileBytes)
	}
	fmt.Printf("pack %s\n", res.Path)
	fmt.Printf("  entries: %d (stored %d, zstd %d), original: %d bytes, stored entries: %d bytes, file: %d bytes\n",
		res.Entries, res.StoredEntries, res.CompressedEntries, res.TotalBytes, res.StoredEntryBytes, res.FileBytes)
	fmt.Printf("  index: %s, dictionary: %d bytes, expansion ratio: %.2fx\n",
		map[bool]string{true: "zstd", false: "uncompressed"}[res.IndexCompressed], res.DictionaryBytes, ratio)
	return 0
}

func runPackListCLI(args []string) int {
	fs := flag.NewFlagSet("pack list", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var jsonOut bool
	fs.BoolVar(&jsonOut, "json", false, "print entries as JSON")
	var flagArgs, positional []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
		} else {
			positional = append(positional, arg)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "pack list: exactly one .rmopk file is required")
		return 2
	}
	src, err := openCliPackSource(positional[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack list failed: %v\n", err)
		return 1
	}
	idx, err := loadCliPackIndex(context.Background(), src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack list failed: %v\n", err)
		return 1
	}
	if jsonOut {
		out, _ := json.MarshalIndent(idx.Entries, "", "  ")
		fmt.Println(string(out))
		return 0
	}
	for _, e := range idx.Entries {
		method := "store"
		if e.Method == packMethodZstd {
			method = "zstd"
		}
		fmt.Printf("%s\t%s\t%d\t%d\t%d\t%08x\n", e.Name, method, e.Size, e.CompSize, e.Offset, e.CRC32)
	}
	return 0
}

func runPackExtractCLI(args []string) int {
	fs := flag.NewFlagSet("pack extract", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var force bool
	var prefixFilter, excludeFilter string
	fs.BoolVar(&force, "force", false, "overwrite existing files")
	fs.StringVar(&prefixFilter, "prefix", "", "only extract entries starting with this path prefix")
	fs.StringVar(&excludeFilter, "exclude", "", "comma-separated path substrings to skip")
	var flagArgs, positional []string
	valueFlags := map[string]bool{"prefix": true, "exclude": true}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			name := strings.TrimLeft(arg, "-")
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else {
			positional = append(positional, arg)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if len(positional) != 2 {
		fmt.Fprintln(os.Stderr, "pack extract: <file.rmopk> <dest-dir> are required")
		return 2
	}
	src, err := openCliPackSource(positional[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack extract failed: %v\n", err)
		return 1
	}
	idx, err := loadCliPackIndex(context.Background(), src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack extract failed: %v\n", err)
		return 1
	}
	dest := positional[1]
	absDest, err := filepath.Abs(dest)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack extract failed: %v\n", err)
		return 1
	}
	gfs := newPackGameFS(src, nil, "", 0)
	gfs.loadIndexFunc = func(context.Context) (*packIndex, error) { return idx, nil }
	ctx := context.Background()
	var excludes []string
	for _, part := range strings.Split(excludeFilter, ",") {
		if f := strings.TrimSpace(part); f != "" {
			excludes = append(excludes, f)
		}
	}
	extracted := 0
	for i := range idx.Entries {
		e := &idx.Entries[i]
		if prefixFilter != "" && !strings.HasPrefix(e.Name, prefixFilter) {
			continue
		}
		skip := false
		for _, ex := range excludes {
			if strings.Contains(e.Name, ex) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		target := filepath.Join(absDest, filepath.FromSlash(e.Name))
		rel, err := filepath.Rel(absDest, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			fmt.Fprintf(os.Stderr, "pack extract failed: unsafe entry %q\n", e.Name)
			return 1
		}
		if _, statErr := os.Stat(target); statErr == nil && !force {
			fmt.Fprintf(os.Stderr, "pack extract: %s already exists (use -force to overwrite)\n", target)
			return 1
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "pack extract failed: %v\n", err)
			return 1
		}
		rc, _, err := gfs.Open(ctx, e.Name, 0, -1)
		if err != nil {
			fmt.Fprintf(os.Stderr, "pack extract %s failed: %v\n", e.Name, err)
			return 1
		}
		f, err := os.Create(target)
		if err != nil {
			rc.Close()
			fmt.Fprintf(os.Stderr, "pack extract failed: %v\n", err)
			return 1
		}
		_, copyErr := io.Copy(f, rc)
		closeErr := f.Close()
		rc.Close()
		if copyErr != nil {
			fmt.Fprintf(os.Stderr, "pack extract %s failed: %v\n", e.Name, copyErr)
			return 1
		}
		if closeErr != nil {
			fmt.Fprintf(os.Stderr, "pack extract failed: %v\n", closeErr)
			return 1
		}
		mt := time.Unix(e.ModTime, 0)
		if e.ModTime != 0 {
			_ = os.Chtimes(target, mt, mt)
		}
		extracted++
	}
	fmt.Printf("extracted %d entries to %s\n", extracted, absDest)
	return 0
}

func runPackRepackCLI(args []string) int {
	fs := flag.NewFlagSet("pack repack", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var out, compress string
	var chunkKB, level, dictLevel, maxCompressMB int
	var force, verify, jsonOut, noSync bool
	fs.StringVar(&out, "out", "", "output .rmopk path")
	fs.StringVar(&compress, "compress", "auto", "entry compression: auto, none or all")
	fs.IntVar(&chunkKB, "chunk-kb", 0, "zstd entry chunk size in KiB (0=auto, 16-4096)")
	fs.IntVar(&level, "level", 0, "zstd compression level (0=default, 1-22)")
	fs.IntVar(&dictLevel, "dict-level", 0, "zstd dictionary training level (0=fastest, 1-22)")
	fs.IntVar(&maxCompressMB, "max-compress-mb", config.EnvNonNegInt("RMO_PACK_MAX_COMPRESS_MB", 0), "maximum file size in MiB eligible for compression (0 uses mode defaults: auto 16, all 64)")
	fs.BoolVar(&noSync, "no-sync", config.EnvBool("RMO_PACK_NO_SYNC", false), "skip the final fsync for locally built temporary packs (direct outputs still sync)")
	fs.BoolVar(&force, "force", false, "overwrite an existing output file")
	fs.BoolVar(&verify, "verify", true, "verify entry payloads incrementally while writing and check final pack structure")
	fs.BoolVar(&jsonOut, "json", false, "print result as JSON")
	var flagArgs, positional []string
	valueFlags := map[string]bool{"out": true, "compress": true, "chunk-kb": true, "level": true, "dict-level": true, "max-compress-mb": true}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			name := strings.TrimLeft(arg, "-")
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else {
			positional = append(positional, arg)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "pack repack: exactly one input .rmopk file is required")
		return 2
	}
	if maxCompressMB < 0 || maxCompressMB > maxPackCompressMB {
		fmt.Fprintln(os.Stderr, "pack repack: -max-compress-mb must be 0 or 1-65536")
		return 2
	}
	in := positional[0]
	if out == "" {
		if isS3PackLocation(in) {
			out = strings.TrimSuffix(filepath.Base(in), filepath.Ext(in)) + ".repack.rmopk"
		} else {
			out = strings.TrimSuffix(in, filepath.Ext(in)) + ".repack.rmopk"
		}
	}
	inAbs := in
	var err error
	if !isS3PackLocation(in) {
		inAbs, err = filepath.Abs(in)
		if err != nil {
			fmt.Fprintf(os.Stderr, "pack repack failed: %v\n", err)
			return 1
		}
	}
	outAbs, err := filepath.Abs(out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack repack failed: %v\n", err)
		return 1
	}
	if !isS3PackLocation(in) && inAbs == outAbs {
		fmt.Fprintln(os.Stderr, "pack repack: output path must differ from input")
		return 1
	}
	if _, err := os.Stat(outAbs); err == nil && !force {
		fmt.Fprintf(os.Stderr, "pack repack: output file exists: %s (use -force)\n", outAbs)
		return 1
	}
	var src packSource
	if isS3PackLocation(in) {
		src, err = openCliPackSource(in)
	} else {
		src = newLocalPackSource(inAbs)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack repack failed: %v\n", err)
		return 1
	}
	idx, err := loadCliPackIndex(context.Background(), src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack repack failed: %v\n", err)
		return 1
	}
	gfs := newPackGameFS(src, nil, "", 0)
	gfs.loadIndexFunc = func(context.Context) (*packIndex, error) { return idx, nil }
	writeOpts := packWriteOptions{Compress: compress, ChunkSize: int64(chunkKB) << 10, Level: level, DictLevel: dictLevel, MaxCompressBytes: int64(maxCompressMB) << 20, NoSync: noSync, VerifyWrite: verify}
	if mode := normalizePackCompress(compress); mode == "" {
		fmt.Fprintf(os.Stderr, "pack repack failed: 不支持的压缩模式：%s\n", compress)
		return 1
	} else if mode != "none" {
		files := make([]packFSFile, len(idx.Entries))
		for i := range idx.Entries {
			files[i] = packFSFile{rel: idx.Entries[i].Name, name: idx.Entries[i].Name, size: idx.Entries[i].Size, sizeKnown: true}
		}
		writeOpts.Dict = samplePackDictionaryFS(context.Background(), gfs, files, writeOpts.DictLevel)
	}
	w, err := newPackWriter(outAbs, writeOpts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pack repack failed: %v\n", err)
		return 1
	}
	ctx := context.Background()
	for i := range idx.Entries {
		e := &idx.Entries[i]
		rc, _, err := gfs.Open(ctx, e.Name, 0, -1)
		if err != nil {
			w.Abort()
			fmt.Fprintf(os.Stderr, "pack repack %s failed: %v\n", e.Name, err)
			return 1
		}
		addErr := w.Add(e.Name, time.Unix(e.ModTime, 0), e.Size, rc)
		rc.Close()
		if addErr != nil {
			w.Abort()
			fmt.Fprintf(os.Stderr, "pack repack %s failed: %v\n", e.Name, addErr)
			return 1
		}
	}
	if err := w.Close(); err != nil {
		w.Abort()
		fmt.Fprintf(os.Stderr, "pack repack failed: %v\n", err)
		return 1
	}
	files, total, stored := packIndexStats(idx)
	_ = total
	fi, _ := os.Stat(outAbs)
	var outBytes int64
	if fi != nil {
		outBytes = fi.Size()
	}
	var vr *PackVerifyResult
	if verify {
		// Entry payloads were verified while writing; verify the final pack
		// structure quickly instead of decoding every entry again.
		r, verr := VerifyPackFile(ctx, outAbs, true, nil)
		if verr != nil {
			fmt.Fprintf(os.Stderr, "pack verification failed: %v\n", verr)
			return 1
		}
		vr = &r
	}
	if jsonOut {
		payload := map[string]any{"source": inAbs, "output": outAbs, "files": files, "original_bytes": total, "pack_bytes": outBytes}
		if vr != nil {
			payload["verified"] = vr
		}
		encoded, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Println(string(encoded))
		return 0
	}
	fmt.Printf("repacked %s -> %s\n", inAbs, outAbs)
	fmt.Printf("  files: %d, original: %d bytes, pack: %d bytes%s\n", files, total, outBytes, map[bool]string{true: " (verified)", false: ""}[verify])
	_ = stored
	return 0
}
