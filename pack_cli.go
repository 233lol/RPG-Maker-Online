package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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
		case "help", "-h", "--help":
			printPackCLIUsage()
			return 0
		}
	}
	return runPackBuildCLI(args)
}

func printPackCLIUsage() {
	fmt.Fprintf(os.Stderr, `Usage:
  rmo pack -src <directory|archive> [-out <file.rmopk>] [-compress auto|none|all] [-chunk-kb 256] [-level 0] [-force] [-verify=true]
  rmo pack verify <file.rmopk> [-quick] [-json]

Build converts an RPG Maker MV/MZ game directory, zip, 7z, tar, tar.gz, tar.zst or tar.bz2 archive
into the custom RMO pack format (.rmopk). Builds verify the output by default.
Verify checks header, index, footer and every entry's size and CRC32 (use -quick to skip entry payloads).
`)
}

func runPackBuildCLI(args []string) int {
	fs := flag.NewFlagSet("pack", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: rmo pack -src <directory|archive> [-out <file.rmopk>] [-compress auto|none|all] [-chunk-kb 256] [-level 0] [-force] [-verify=true]\n\n")
		fmt.Fprintf(os.Stderr, "Convert an RPG Maker MV/MZ game directory, zip, 7z, tar, tar.gz, tar.zst or tar.bz2 archive\n")
		fmt.Fprintf(os.Stderr, "into the custom RMO pack format (.rmopk).\n")
		fmt.Fprintf(os.Stderr, "Use 'rmo pack verify <file.rmopk>' to validate an existing pack.\n\n")
		fs.PrintDefaults()
	}
	var src, out, compress string
	var force, verify bool
	var chunkKB, level int
	fs.StringVar(&src, "src", "", "game directory or archive path")
	fs.StringVar(&out, "out", "", "output .rmopk path (default: <src>.rmopk)")
	fs.StringVar(&compress, "compress", "auto", "entry compression: auto, none or all")
	fs.IntVar(&chunkKB, "chunk-kb", 256, "zstd entry chunk size in KiB (16-4096)")
	fs.IntVar(&level, "level", 0, "zstd compression level (0=default, 1-22)")
	fs.BoolVar(&force, "force", false, "overwrite an existing output file")
	fs.BoolVar(&verify, "verify", true, "verify the produced pack by decoding every entry and checking its size and CRC32 (use -verify=false to skip)")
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
	if strings.TrimSpace(out) == "" {
		out = defaultPackOutput(src)
	}
	started := time.Now()
	lastPrint := time.Time{}
	res, err := PackToFile(context.Background(), src, out, packBuildOptions{
		Write: packWriteOptions{Compress: compress, ChunkSize: int64(chunkKB) << 10, Level: level},
		Force: force,
		Progress: func(files int, bytes int64) {
			now := time.Now()
			if files%500 == 0 || now.Sub(lastPrint) >= 2*time.Second {
				lastPrint = now
				fmt.Fprintf(os.Stderr, "\rpacking: %d files, %d bytes", files, bytes)
			}
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr)
		fmt.Fprintf(os.Stderr, "pack failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "\r%60s\r", "")
	ratio := 0.0
	if res.TotalBytes > 0 {
		ratio = float64(res.StoredBytes) / float64(res.TotalBytes) * 100
	}
	fmt.Printf("packed %s -> %s\n", res.Source, res.Output)
	fmt.Printf("  format: %s, engine: %s, web root: /%s\n", res.InputFormat, res.Engine, res.WebPrefix)
	fmt.Printf("  files: %d, original: %d bytes, pack: %d bytes (%.1f%%)\n", res.Files, res.TotalBytes, res.StoredBytes, ratio)
	if res.ArchivePrefix != "" {
		fmt.Printf("  stripped archive wrapper: %s/\n", res.ArchivePrefix)
	}
	fmt.Printf("  compression: %s, elapsed: %s\n", res.CompressMode, time.Since(started).Round(time.Millisecond))
	if verify {
		vr, err := VerifyPackFile(context.Background(), res.Output, false, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "pack verification failed: %v\n", err)
			return 1
		}
		fmt.Printf("  verified: %d entries, %d bytes original, %d bytes stored entries\n", vr.Entries, vr.TotalBytes, vr.StoredEntryBytes)
	}
	fmt.Printf("  ready: scan/register the .rmopk in the manager admin UI\n")
	return 0
}
