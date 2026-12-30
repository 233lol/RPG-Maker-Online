package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackCLISubcommands(t *testing.T) {
	src := t.TempDir()
	writeFile := func(rel, body string) {
		t.Helper()
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("package.json", `{"name":"cli","version":"1.0.0"}`)
	writeFile("www/index.html", `<html><body><script src="js/rpg_core.js"></script></body></html>`)
	writeFile("www/js/rpg_core.js", `window.RPGMAKER_NAME='MV';`)
	big := strings.Repeat(`{"id":1,"text":"cli repack payload"}`, 2000)
	writeFile("www/data/Big.json", big)
	out := filepath.Join(t.TempDir(), "cli.rmopk")
	if code := runPackCLI([]string{"-src", src, "-out", out, "-compress", "all", "-chunk-kb", "64", "-level", "5", "-dict-level", "5", "-verify=false", "-json"}); code != 0 {
		t.Fatalf("build -json exit=%d", code)
	}
	for _, args := range [][]string{
		{"info", out},
		{"info", out, "-json"},
		{"list", out},
		{"list", out, "-json"},
	} {
		if code := runPackCLI(args); code != 0 {
			t.Fatalf("pack %v exit=%d", args, code)
		}
	}
	dest := filepath.Join(t.TempDir(), "extracted")
	if code := runPackCLI([]string{"extract", out, dest}); code != 0 {
		t.Fatalf("extract exit=%d", code)
	}
	got, err := os.ReadFile(filepath.Join(dest, "www", "data", "Big.json"))
	if err != nil || string(got) != big {
		t.Fatalf("extracted Big.json len=%d err=%v", len(got), err)
	}
	if code := runPackCLI([]string{"extract", out, dest}); code == 0 {
		t.Fatal("extract without -force should refuse overwrite")
	}
	if code := runPackCLI([]string{"extract", out, dest, "-force"}); code != 0 {
		t.Fatalf("extract -force exit=%d", code)
	}
	repacked := filepath.Join(t.TempDir(), "repacked.rmopk")
	if code := runPackCLI([]string{"repack", out, "-out", repacked, "-compress", "none", "-dict-level", "5", "-verify=true", "-json"}); code != 0 {
		t.Fatalf("repack exit=%d", code)
	}
	idx, err := loadPackIndex(t.Context(), newLocalPackSource(repacked), nil)
	if err != nil {
		t.Fatalf("repacked index: %v", err)
	}
	if len(idx.Entries) != 4 {
		t.Fatalf("repacked entries = %d", len(idx.Entries))
	}
	gfs := newPackGameFS(newLocalPackSource(repacked), nil, "", 0)
	data, err := gfs.ReadFile(t.Context(), "www/data/Big.json", 4<<20)
	if err != nil || string(data) != big || !bytes.Equal(data, []byte(big)) {
		t.Fatalf("repacked read len=%d err=%v", len(data), err)
	}
	if code := runPackCLI([]string{"info"}); code != 2 {
		t.Fatalf("info without path exit=%d", code)
	}
	if code := runPackCLI([]string{"extract", out}); code != 2 {
		t.Fatalf("extract missing dest exit=%d", code)
	}
	if code := runPackCLI([]string{"repack"}); code != 2 {
		t.Fatalf("repack without input exit=%d", code)
	}
}

func TestPackCLIRemoteS3Operations(t *testing.T) {
	src := t.TempDir()
	writeFile := func(rel, body string) {
		t.Helper()
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("package.json", `{"name":"remote-cli","version":"1.0.0"}`)
	writeFile("www/index.html", `<html><body><script src="js/rpg_core.js"></script></body></html>`)
	writeFile("www/js/rpg_core.js", `window.RPGMAKER_NAME='MV';`)
	writeFile("www/data/Map.json", strings.Repeat(`{"id":1,"name":"Remote"}`, 100))
	out := filepath.Join(t.TempDir(), "local.rmopk")
	if code := runPackCLI([]string{"-src", src, "-out", out, "-compress", "auto", "-verify=false"}); code != 0 {
		t.Fatalf("build exit=%d", code)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	fake, srv := newFakeS3(t, "bucket")
	const key = "remote/game.rmopk"
	fake.put(key, raw)
	t.Setenv("RMO_S3_ENDPOINT", srv.URL)
	t.Setenv("RMO_S3_REGION", "garage")
	t.Setenv("RMO_S3_BUCKET", "bucket")
	t.Setenv("RMO_S3_ACCESS_KEY", "test-access")
	t.Setenv("RMO_S3_SECRET_KEY", "test-secret")
	t.Setenv("RMO_S3_PATH_STYLE", "true")
	remote := "s3://bucket/" + key
	for _, args := range [][]string{
		{"verify", remote, "-quick"},
		{"info", remote},
		{"list", remote},
	} {
		if code := runPackCLI(args); code != 0 {
			t.Fatalf("pack %v exit=%d", args, code)
		}
	}
	dest := filepath.Join(t.TempDir(), "remote-extract")
	if code := runPackCLI([]string{"extract", remote, dest}); code != 0 {
		t.Fatalf("remote extract exit=%d", code)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "package.json")); err != nil || !strings.Contains(string(data), "remote-cli") {
		t.Fatalf("extracted remote package.json = %q err=%v", data, err)
	}
	repacked := filepath.Join(t.TempDir(), "remote-repacked.rmopk")
	if code := runPackCLI([]string{"repack", remote, "-out", repacked, "-compress", "none", "-verify=true"}); code != 0 {
		t.Fatalf("remote repack exit=%d", code)
	}
	if idx, err := loadPackIndex(t.Context(), newLocalPackSource(repacked), nil); err != nil || len(idx.Entries) != 4 {
		t.Fatalf("repacked remote pack idx=%+v err=%v", idx, err)
	}
}
