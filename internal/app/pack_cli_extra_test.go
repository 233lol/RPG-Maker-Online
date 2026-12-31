package app

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackCLIHelpersAndEdgeCommands(t *testing.T) {
	dir := t.TempDir()
	// defaultPackOutput variants.
	for _, tc := range []struct {
		in, want string
	}{
		{"game.tar.gz", "game.rmopk"},
		{"game.tar.zst", "game.rmopk"},
		{"game.tar.bz2", "game.rmopk"},
		{"game.tgz", "game.rmopk"},
		{"game.tzst", "game.rmopk"},
		{"game.tbz2", "game.rmopk"},
		{"game.zip", "game.rmopk"},
		{"game", "game.rmopk"},
	} {
		if got := defaultPackOutput(filepath.Join(dir, tc.in)); got != filepath.Join(dir, tc.want) {
			t.Errorf("defaultPackOutput(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	gameDir := filepath.Join(dir, "game")
	if err := os.MkdirAll(filepath.Join(gameDir, "www", "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := defaultPackOutput(gameDir); got != gameDir+".rmopk" {
		t.Errorf("defaultPackOutput(dir) = %q", got)
	}
	if !isS3PackLocation(" S3://bucket/key.rmopk ") || isS3PackLocation("local/file.rmopk") {
		t.Fatal("isS3PackLocation broken")
	}
	if _, err := openCliPackSource("s3://bucket-only"); err == nil {
		t.Fatal("invalid s3 reference accepted")
	}
	t.Setenv("RMO_S3_ENDPOINT", "")
	t.Setenv("RMO_S3_ACCESS_KEY", "")
	t.Setenv("RMO_S3_SECRET_KEY", "")
	if _, err := openCliPackSource("s3://bucket/key.rmopk"); err == nil {
		t.Fatal("unconfigured S3 source accepted")
	}
	if src, err := openCliPackSource(filepath.Join(dir, "x.rmopk")); err != nil || src == nil {
		t.Fatalf("local CLI source = %v, %v", src, err)
	}
	if _, err := verifyCliPackLocation(t.Context(), "s3://bucket/key.rmopk", true, nil); err == nil {
		t.Fatal("unconfigured S3 verify accepted")
	}

	// estimatePackSource handles missing paths, directories and archives.
	if files, bytes := estimatePackSource(filepath.Join(dir, "missing")); files != 0 || bytes != 0 {
		t.Fatalf("missing estimate = %d/%d", files, bytes)
	}
	writeFile := func(rel, body string) {
		t.Helper()
		p := filepath.Join(gameDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("package.json", `{"name":"cli-extra","version":"1.0.0"}`)
	writeFile("www/index.html", "<html></html>")
	writeFile("www/js/rpg_core.js", "// core")
	writeFile(".git/config", "ignored")
	files, bytes := estimatePackSource(gameDir)
	if files < 2 || bytes <= 0 {
		t.Fatalf("directory estimate = %d files %d bytes", files, bytes)
	}
	zipPath := filepath.Join(dir, "game.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	for name, body := range map[string]string{"www/index.html": "<html></html>", "www/js/rpg_core.js": "// core"} {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}
	if zf, zt := estimatePackSource(zipPath); zf < 2 || zt <= 0 {
		t.Fatalf("zip estimate = %d files %d bytes", zf, zt)
	}
	sevenPath := filepath.Join(dir, "game.7z")
	if err := os.WriteFile(sevenPath, test7zFixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if sf, st := estimatePackSource(sevenPath); sf == 0 || st <= 0 {
		t.Fatalf("7z estimate = %d files %d bytes", sf, st)
	}
	// Corrupt archives simply estimate as zero.
	badZip := filepath.Join(dir, "bad.zip")
	if err := os.WriteFile(badZip, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if f, b := estimatePackSource(badZip); f != 0 || b != 0 {
		t.Fatalf("corrupt zip estimate = %d/%d", f, b)
	}
	badSeven := filepath.Join(dir, "bad.7z")
	if err := os.WriteFile(badSeven, []byte("not a 7z"), 0o644); err != nil {
		t.Fatal(err)
	}
	if f, b := estimatePackSource(badSeven); f != 0 || b != 0 {
		t.Fatalf("corrupt 7z estimate = %d/%d", f, b)
	}

	// Help / invalid argument paths.
	for _, args := range [][]string{
		{"help"}, {"-h"}, {"--help"},
		{"verify", "-h"}, {"info", "-h"}, {"list", "-h"}, {"extract", "-h"}, {"repack", "-h"},
	} {
		if code := runPackCLI(args); code != 0 {
			t.Errorf("runPackCLI(%v) = %d, want 0", args, code)
		}
	}
	for _, args := range [][]string{
		{}, {"-bogus"}, {"verify"}, {"info"}, {"info", "a", "b"}, {"list"},
		{"extract", "only-one"}, {"repack"},
		{"-src", gameDir, "-max-compress-mb", "65537"},
		{"-src", gameDir, "-max-compress-mb", "-1"},
	} {
		if code := runPackCLI(args); code != 2 {
			t.Errorf("runPackCLI(%v) = %d, want 2", args, code)
		}
	}
	missing := filepath.Join(dir, "missing.rmopk")
	for _, args := range [][]string{
		{"-src", filepath.Join(dir, "no-such-game"), "-out", filepath.Join(dir, "out.rmopk")},
		{"info", missing}, {"list", missing}, {"extract", missing, filepath.Join(dir, "x")},
		{"repack", missing, "-out", filepath.Join(dir, "out.rmopk")},
		{"verify", missing},
	} {
		if code := runPackCLI(args); code != 1 {
			t.Errorf("runPackCLI(%v) = %d, want 1", args, code)
		}
	}

	// Build to JSON with verification enabled.
	out := filepath.Join(dir, "cli-json.rmopk")
	if code := runPackCLI([]string{"-src", gameDir, "-out", out, "-json"}); code != 0 {
		t.Fatalf("build -json verified exit=%d", code)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("built pack missing: %v", err)
	}
	// Existing output needs -force.
	if code := runPackCLI([]string{"-src", gameDir, "-out", out}); code != 1 {
		t.Fatalf("overwrite without -force exit=%d", code)
	}
	if code := runPackCLI([]string{"-src", gameDir, "-out", out, "-force", "-verify=false", "-no-sync"}); code != 0 {
		t.Fatalf("overwrite with -force exit=%d", code)
	}

	// Extract with prefix and exclude filters.
	extractDest := filepath.Join(dir, "filtered")
	if code := runPackCLI([]string{"extract", out, extractDest, "-prefix", "www/js", "-exclude", "core"}); code != 0 {
		t.Fatalf("filtered extract exit=%d", code)
	}
	if _, err := os.Stat(filepath.Join(extractDest, "www", "js", "rpg_core.js")); !os.IsNotExist(err) {
		t.Fatalf("excluded file was extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(extractDest, "www", "index.html")); !os.IsNotExist(err) {
		t.Fatalf("non-prefixed file was extracted: %v", err)
	}
	// Extract with only prefix filter writes the matching file.
	prefixDest := filepath.Join(dir, "prefixed")
	if code := runPackCLI([]string{"extract", out, prefixDest, "-prefix", "www/index"}); code != 0 {
		t.Fatalf("prefixed extract exit=%d", code)
	}
	if data, err := os.ReadFile(filepath.Join(prefixDest, "www", "index.html")); err != nil || string(data) != "<html></html>" {
		t.Fatalf("prefixed extracted data = %q err=%v", data, err)
	}

	// Repack validation errors and default output naming.
	if code := runPackCLI([]string{"repack", out, "-out", out}); code != 1 {
		t.Fatalf("repack onto itself exit=%d", code)
	}
	existing := filepath.Join(dir, "existing.rmopk")
	if err := os.WriteFile(existing, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runPackCLI([]string{"repack", out, "-out", existing}); code != 1 {
		t.Fatalf("repack over existing output exit=%d", code)
	}
	if code := runPackCLI([]string{"repack", out, "-out", filepath.Join(dir, "bad.rmopk"), "-compress", "bogus"}); code != 1 {
		t.Fatalf("repack bad compress exit=%d", code)
	}
	// Default output naming (same basename in same directory) plus -force is
	// used on a copy to avoid colliding with other outputs.
	srcCopy := filepath.Join(dir, "copy.rmopk")
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcCopy, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runPackCLI([]string{"repack", srcCopy, "-verify=false"}); code != 0 {
		t.Fatalf("repack default output exit=%d", code)
	}
	if _, err := os.Stat(strings.TrimSuffix(srcCopy, ".rmopk") + ".repack.rmopk"); err != nil {
		t.Fatalf("default repack output missing: %v", err)
	}
}
