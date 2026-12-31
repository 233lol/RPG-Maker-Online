package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestScanPackDirectoryCombinesPlanAndSkipsOutput(t *testing.T) {
	dir := writePackFixtureDir(t)
	out := filepath.Join(dir, "game.rmopk")
	if err := os.WriteFile(out, []byte("existing output"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "save"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "save", "slot.rpgsave"), []byte("skip"), 0o644); err != nil {
		t.Fatal(err)
	}
	scan, err := scanPackDirectory(context.Background(), dir, out, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.items) != 3 {
		t.Fatalf("scan items = %d, want 3 (output and save/ must be skipped)", len(scan.items))
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("existing output removed: %v", err)
	}

	var gotFiles int
	var gotBytes int64
	packed := out
	res, err := PackToFile(context.Background(), dir, packed, packBuildOptions{
		Write: packWriteOptions{Compress: "none"},
		Force: true,
		SourceScanned: func(files int, totalBytes int64) {
			gotFiles, gotBytes = files, totalBytes
		},
	})
	if err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	if gotFiles != res.Files || gotFiles != 3 {
		t.Fatalf("SourceScanned files = %d, result files = %d, want 3", gotFiles, res.Files)
	}
	if gotBytes != res.TotalBytes || gotBytes <= 0 {
		t.Fatalf("SourceScanned bytes = %d, result total = %d", gotBytes, res.TotalBytes)
	}
}
