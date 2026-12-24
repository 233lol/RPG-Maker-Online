package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkPackLocalDecodedCache(b *testing.B) {
	fx := newBenchFixture(b)
	outDir := benchTempDir(b, "local-cache-bench")
	path := filepath.Join(outDir, "cache.rmopk")
	if _, err := PackToFile(context.Background(), fx.dir, path, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	}); err != nil {
		b.Fatal(err)
	}
	want := fx.files[fx.smallRel]
	for _, tc := range []struct {
		name  string
		limit int64
	}{
		{"NoCache", 0},
		{"DecodedCache", 1 << 20},
	} {
		gfs := newPackGameFS(newLocalPackSource(path), newPackRuntimeCache(Config{}), "www", tc.limit)
		read := func() ([]byte, error) {
			return gfs.ReadFile(context.Background(), fx.smallRel, 4<<20)
		}
		if tc.limit > 0 {
			if _, err := read(); err != nil {
				b.Fatal(err)
			}
		}
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(want)))
			for i := 0; i < b.N; i++ {
				data, err := read()
				if err != nil || !bytes.Equal(data, want) {
					b.Fatalf("ReadFile len=%d err=%v", len(data), err)
				}
			}
		})
	}
}

func BenchmarkPackChunkedRangeRead(b *testing.B) {
	dir := filepath.Join(benchTempDir(b, "chunk-range"), "ChunkBench")
	write := func(rel string, data []byte) {
		b.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	write("package.json", []byte(`{"name":"chunk-bench","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	var buf strings.Builder
	for buf.Len() < 4<<20 {
		buf.WriteString(`{"id":1,"name":"BenchMap","events":[{"code":101,"parameters":["chunked range benchmark payload"]}]}` + "\n")
	}
	write("www/data/Large.json", []byte(buf.String()))
	out := filepath.Join(benchTempDir(b, "chunk-range-out"), "chunk.rmopk")
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true, DisableDictionary: true,
	}); err != nil {
		b.Fatal(err)
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(out), nil)
	if err != nil {
		b.Fatal(err)
	}
	e, ok := idx.Lookup("www/data/Large.json")
	if !ok || e.Method != packMethodZstd {
		b.Fatalf("entry = %+v ok=%v", e, ok)
	}
	gfs := newPackGameFS(newLocalPackSource(out), newPackRuntimeCache(Config{}), "www", 0)
	const readLen = 64 << 10
	offset := int64(3<<20 + 12345)
	b.Run("Chunked64KB", func(b *testing.B) {
		b.SetBytes(readLen)
		for i := 0; i < b.N; i++ {
			rc, _, err := gfs.Open(context.Background(), "www/data/Large.json", offset, readLen)
			if err != nil {
				b.Fatal(err)
			}
			n, err := io.Copy(io.Discard, rc)
			rc.Close()
			if err != nil || n != readLen {
				b.Fatalf("read n=%d err=%v", n, err)
			}
		}
	})
}
