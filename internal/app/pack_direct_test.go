package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPackToDirectTargetDoesNotCreateLocalTempPack(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	outDir := t.TempDir()
	outPath := filepath.Join(outDir, "direct.rmopk")
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	target := &packOutputTarget{
		Output: outPath,
		OpenWriter: func(opts packWriteOptions) (*packWriter, error) {
			return newPackWriterToFile(f, opts)
		},
		Validate: func(ctx context.Context) (packSource, *packIndex, error) {
			src := newLocalPackSource(outPath)
			idx, err := loadPackIndex(ctx, src, nil)
			if err != nil {
				return nil, nil, err
			}
			return src, idx, nil
		},
		Commit: func(ctx context.Context) error { return nil },
		Abort:  func() {},
	}
	hintDir := t.TempDir()
	hintPath := filepath.Join(hintDir, "hint.rmopk")
	res, err := PackToFile(context.Background(), env.gameDir, hintPath, packBuildOptions{
		Target: target,
		Write:  packWriteOptions{Compress: "none"},
		Force:  true,
	})
	if err != nil {
		t.Fatalf("PackToFile direct target: %v", err)
	}
	if res.Output != outPath || res.Files == 0 || res.WebPrefix == "" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(hintPath); !os.IsNotExist(err) {
		t.Fatalf("local hint/temp pack was created: err=%v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(hintDir, ".rmopk-*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("unexpected local temp files: %v", matches)
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(outPath), nil)
	if err != nil {
		t.Fatalf("load direct pack index: %v", err)
	}
	if len(idx.Entries) != res.Files {
		t.Fatalf("direct pack entries = %d, want %d", len(idx.Entries), res.Files)
	}
}
