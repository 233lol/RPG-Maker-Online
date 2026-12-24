package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildVerifyTestPack(t *testing.T, compress string, dict []byte) (string, map[string]string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "verify.rmopk")
	w, err := newPackWriter(out, packWriteOptions{Compress: compress, Dict: dict})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"www/index.html":             "<html><body>" + strings.Repeat("welcome ", 200) + "</body></html>",
		"www/data/Map001.json":       `{"name":"Map001","notes":["` + strings.Repeat("event data ", 150) + `"]}`,
		"www/js/plugins/Foo.js":      "/* " + strings.Repeat("plugin source code ", 120) + " */",
		"www/img/pictures/scene.png": "\x89PNG\r\n\x1a\n" + strings.Repeat("binary", 40),
		"www/audio/empty.txt":        "",
		"www/data/duplicate-a.json":  strings.Repeat(`{"x":"same-content"}`, 80),
		"www/data/duplicate-b.json":  strings.Repeat(`{"x":"same-content"}`, 80),
	}
	mt := time.Unix(1700000000, 0)
	for name, body := range files {
		if err := w.Add(name, mt, int64(len(body)), strings.NewReader(body)); err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out, files
}

func TestVerifyPackFileFullAndQuick(t *testing.T) {
	path, files := buildVerifyTestPack(t, "all", nil)
	res, err := VerifyPackFile(context.Background(), path, false, nil)
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if res.Entries != len(files) || res.CompressedEntries == 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	var wantTotal int64
	for _, body := range files {
		wantTotal += int64(len(body))
	}
	if res.TotalBytes != wantTotal {
		t.Fatalf("total bytes = %d, want %d", res.TotalBytes, wantTotal)
	}
	if res.FileBytes <= res.StoredEntryBytes {
		t.Fatalf("file bytes %d should include metadata beyond stored entries %d", res.FileBytes, res.StoredEntryBytes)
	}

	quick, err := VerifyPackFile(context.Background(), path, true, nil)
	if err != nil {
		t.Fatalf("quick verify failed: %v", err)
	}
	if !quick.Quick || quick.Entries != res.Entries || quick.TotalBytes != res.TotalBytes {
		t.Fatalf("quick result = %+v", quick)
	}

	// Progress reports every entry.
	seen := 0
	if _, err := VerifyPackFile(context.Background(), path, false, func(done, total int) {
		if total != len(files) || done != seen+1 {
			t.Fatalf("progress done=%d total=%d, previous=%d", done, total, seen)
		}
		seen = done
	}); err != nil {
		t.Fatal(err)
	}
	if seen != len(files) {
		t.Fatalf("progress calls = %d, want %d", seen, len(files))
	}

	emptyDictPath, _ := buildVerifyTestPack(t, "none", nil)
	if res, err := VerifyPackFile(context.Background(), emptyDictPath, false, nil); err != nil {
		t.Fatal(err)
	} else if res.CompressedEntries != 0 || res.StoredEntries != len(files) || res.DictionaryBytes != 0 {
		t.Fatalf("store verify result = %+v", res)
	}
}

func TestVerifyPackFileDetectsCorruption(t *testing.T) {
	path, _ := buildVerifyTestPack(t, "all", nil)
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(path), nil)
	if err != nil {
		t.Fatal(err)
	}
	var target *packEntry
	for i := range idx.Entries {
		if idx.Entries[i].CompSize > 4 && idx.Entries[i].Name == "www/data/Map001.json" {
			target = &idx.Entries[i]
			break
		}
	}
	if target == nil {
		t.Fatal("target entry missing")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	corruptPacked := append([]byte(nil), raw...)
	corruptPacked[target.Offset+target.CompSize/2] ^= 0xff
	corruptPath := filepath.Join(t.TempDir(), "corrupt-entry.rmopk")
	if err := os.WriteFile(corruptPath, corruptPacked, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPackFile(context.Background(), corruptPath, false, nil); err == nil || !errors.Is(err, errPackCorrupt) {
		t.Fatalf("full verify of corrupt entry error = %v, want errPackCorrupt", err)
	}
	// Quick verification only inspects structure, so payload corruption passes.
	if _, err := VerifyPackFile(context.Background(), corruptPath, true, nil); err != nil {
		t.Fatalf("quick verify of corrupt payload failed: %v", err)
	}

	badFooter := append([]byte(nil), raw...)
	badFooter[len(badFooter)-10] ^= 0xff
	badFooterPath := filepath.Join(t.TempDir(), "corrupt-footer.rmopk")
	_ = os.WriteFile(badFooterPath, badFooter, 0o644)
	if _, err := VerifyPackFile(context.Background(), badFooterPath, true, nil); err == nil {
		t.Fatal("corrupt footer should fail verification")
	}

	trailingPath := filepath.Join(t.TempDir(), "trailing.rmopk")
	_ = os.WriteFile(trailingPath, append(append([]byte(nil), raw...), 0), 0o644)
	if _, err := VerifyPackFile(context.Background(), trailingPath, true, nil); err == nil {
		t.Fatal("trailing byte should fail verification")
	}

	truncatedPath := filepath.Join(t.TempDir(), "truncated.rmopk")
	_ = os.WriteFile(truncatedPath, raw[:len(raw)-20], 0o644)
	if _, err := VerifyPackFile(context.Background(), truncatedPath, true, nil); err == nil {
		t.Fatal("truncated file should fail verification")
	}
}

func TestPackCLIVerifyAndBuildVerifyDefault(t *testing.T) {
	path, _ := buildVerifyTestPack(t, "all", nil)
	if code := runPackCLI([]string{"verify", path}); code != 0 {
		t.Fatalf("rmo pack verify exit=%d, want 0", code)
	}
	if code := runPackCLI([]string{"verify", path, "-quick", "-json"}); code != 0 {
		t.Fatalf("rmo pack verify -quick -json exit=%d, want 0", code)
	}
	if code := runPackCLI([]string{"verify"}); code != 2 {
		t.Fatalf("rmo pack verify without path exit=%d, want 2", code)
	}
	if code := runPackCLI([]string{"verify", filepath.Join(t.TempDir(), "missing.rmopk")}); code != 1 {
		t.Fatalf("rmo pack verify missing file exit=%d, want 1", code)
	}

	// Build command verifies the produced pack by default.
	src := t.TempDir()
	for name, body := range map[string]string{
		"www/index.html":       "<html><body>game</body></html>",
		"www/js/rpg_core.js":   "// rpg core",
		"www/data/System.json": `{"gameTitle":"CLI Verify Game"}`,
	} {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(t.TempDir(), "cli.rmopk")
	if code := runPackCLI([]string{"-src", src, "-out", out, "-compress", "all"}); code != 0 {
		t.Fatalf("rmo pack build exit=%d, want 0", code)
	}
	if _, err := VerifyPackFile(context.Background(), out, false, nil); err != nil {
		t.Fatalf("built pack failed verification: %v", err)
	}
	// -verify=false still produces a valid pack.
	out2 := filepath.Join(t.TempDir(), "cli-noverify.rmopk")
	if code := runPackCLI([]string{"-src", src, "-out", out2, "-verify=false"}); code != 0 {
		t.Fatalf("rmo pack -verify=false exit=%d, want 0", code)
	}
	if _, err := VerifyPackFile(context.Background(), out2, false, nil); err != nil {
		t.Fatalf("pack built with -verify=false invalid: %v", err)
	}
}
