package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPackTarPipelineMixedSizes(t *testing.T) {
	dir := t.TempDir()
	tarPath := filepath.Join(dir, "mixed.tar.gz")
	f, err := os.Create(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	small := func(name string) []byte {
		return []byte(strings.Repeat("small compressible tar entry "+name+"\n", 200))
	}
	bigCompressible := []byte(strings.Repeat("large compressible tar entry line\n", 8000))
	bigRandom := make([]byte, 180<<10)
	for i := range bigRandom {
		bigRandom[i] = byte(i*31 + i/7)
	}
	entries := []struct {
		name string
		data []byte
	}{
		{"Wrapper/www/index.html", []byte("<html><body><script src=\"js/rpg_core.js\"></script></body></html>")},
		{"Wrapper/www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';")},
		{"Wrapper/www/data/small1.txt", small("1")},
		{"Wrapper/www/data/big1.txt", bigCompressible},
		{"Wrapper/www/data/small2.txt", small("2")},
		{"Wrapper/www/data/big2.bin", bigRandom},
		{"Wrapper/www/data/small3.txt", small("3")},
	}
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.data)), ModTime: time.Unix(1700000000, 0), Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "mixed.rmopk")
	res, err := PackToFile(context.Background(), tarPath, out, packBuildOptions{
		Write:           packWriteOptions{Compress: "auto"},
		Force:           true,
		PrefetchWorkers: 2,
		PrefetchMaxFile: 64 << 10,
	})
	if err != nil {
		t.Fatalf("PackToFile tar.gz: %v", err)
	}
	if res.ArchivePrefix != "Wrapper" || res.Files != len(entries) {
		t.Fatalf("tar result = %+v", res)
	}
	if _, err := VerifyPackFile(context.Background(), out, false, nil); err != nil {
		t.Fatalf("verify tar pack: %v", err)
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(out), nil)
	if err != nil {
		t.Fatal(err)
	}
	var lastOffset int64 = -1
	for _, e := range entries {
		name := strings.TrimPrefix(e.name, "Wrapper/")
		got, ok := idx.Lookup(name)
		if !ok {
			t.Fatalf("missing tar entry %s", name)
		}
		if got.Offset < lastOffset {
			t.Fatalf("tar entry order changed: %s offset=%d previous=%d", name, got.Offset, lastOffset)
		}
		lastOffset = got.Offset
	}
	gfs := newPackGameFS(newLocalPackSource(out), nil, "", 0)
	for _, e := range entries {
		name := strings.TrimPrefix(e.name, "Wrapper/")
		got, err := gfs.ReadFile(context.Background(), name, 0)
		if err != nil || !bytes.Equal(got, e.data) {
			t.Fatalf("tar entry %s read len=%d err=%v", name, len(got), err)
		}
	}
}
