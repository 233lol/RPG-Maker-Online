package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Real cached-game benchmarks (run explicitly with -bench):
//
//	RMO_TEST_GAMES_DIR=./test-games go test ./internal/app -run '^$' \
//	  -bench 'BenchmarkPack(Build|Read)RealCache' -benchmem
//
// The cache is fetched by scripts/fetch-test-games.mjs. Benchmarks skip cleanly
// when the cache is absent.

type cachedRealGameFixture struct {
	name string
	dir  string
}

func cachedRealGameFixtures(tb testing.TB) []cachedRealGameFixture {
	tb.Helper()
	root := os.Getenv("RMO_TEST_GAMES_DIR")
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			tb.Fatal(err)
		}
		root = filepath.Join(wd, "..", "..", "test-games")
	}
	root = filepath.Clean(root)
	all := []cachedRealGameFixture{
		{name: "MV_GameDev", dir: filepath.Join(root, "gamedev-the-beginning")},
		{name: "MZ_Hitori", dir: filepath.Join(root, "hitori")},
	}
	var out []cachedRealGameFixture
	for _, g := range all {
		if _, err := os.Stat(filepath.Join(g.dir, "index.html")); err != nil {
			continue
		}
		out = append(out, g)
	}
	if len(out) == 0 {
		tb.Skipf("real game cache not found under %s (run scripts/fetch-test-games.mjs)", root)
	}
	return out
}

func cachedGameScanStats(tb testing.TB, src string) (files int, total int64) {
	tb.Helper()
	out := filepath.Join(benchDataRoot(tb), ".cached-game-scan-dummy.rmopk")
	scan, err := scanPackDirectory(context.Background(), src, out, false, 0)
	if err != nil {
		tb.Fatal(err)
	}
	for i := range scan.items {
		total += scan.items[i].size
	}
	return len(scan.items), total
}

func BenchmarkPackBuildRealCache(b *testing.B) {
	ctx := context.Background()
	for _, game := range cachedRealGameFixtures(b) {
		game := game
		files, total := cachedGameScanStats(b, game.dir)
		b.Run(game.name, func(b *testing.B) {
			for _, mode := range []struct {
				name   string
				verify bool
			}{
				{"Core", false},
				{"CLIIncrementalVerify", true},
			} {
				mode := mode
				b.Run(mode.name, func(b *testing.B) {
					out := filepath.Join(benchTempDir(b, "real-cache-build"), mode.name+".rmopk")
					b.SetBytes(total)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						res, err := PackToFile(ctx, game.dir, out, packBuildOptions{
							Write: packWriteOptions{Compress: "auto", VerifyWrite: mode.verify},
							Force: true,
						})
						if err != nil {
							b.Fatal(err)
						}
						if res.Files != files || res.TotalBytes != total {
							b.Fatalf("build result files=%d/%d bytes=%d/%d", res.Files, files, res.TotalBytes, total)
						}
						if mode.verify {
							if _, err := VerifyPackFile(ctx, out, true, nil); err != nil {
								b.Fatal(err)
							}
						}
					}
				})
			}
		})
	}
}

func BenchmarkPackReadRealCache(b *testing.B) {
	ctx := context.Background()
	for _, game := range cachedRealGameFixtures(b) {
		game := game
		b.Run(game.name, func(b *testing.B) {
			outDir := benchTempDir(b, "real-cache-read")
			packPath := filepath.Join(outDir, game.name+".rmopk")
			res, err := PackToFile(ctx, game.dir, packPath, packBuildOptions{
				Write: packWriteOptions{Compress: "auto"}, Force: true,
			})
			if err != nil {
				b.Fatal(err)
			}
			idx, err := loadPackIndex(ctx, newLocalPackSource(packPath), nil)
			if err != nil {
				b.Fatal(err)
			}
			type readItem struct {
				name string
				size int64
			}
			var items []readItem
			var total int64
			for i := range idx.Entries {
				e := &idx.Entries[i]
				if e.Size <= 0 || e.Size > 1<<20 {
					continue
				}
				items = append(items, readItem{name: e.Name, size: e.Size})
				total += e.Size
			}
			if len(items) == 0 {
				b.Fatal("no small entries in real game pack")
			}
			readers := []struct {
				name string
				fs   gameFS
			}{
				{"LocalDir", newLocalGameFS(game.dir, res.WebPrefix)},
				{"PackZstdAuto", newPackGameFS(newLocalPackSource(packPath), newPackRuntimeCache(Config{}), res.WebPrefix, 0)},
			}
			for _, rd := range readers {
				rd := rd
				b.Run(rd.name, func(b *testing.B) {
					for _, it := range items {
						if _, err := rd.fs.ReadFile(ctx, it.name, 1<<20); err != nil {
							b.Fatal(err)
						}
					}
					b.SetBytes(total)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						for _, it := range items {
							data, err := rd.fs.ReadFile(ctx, it.name, 1<<20)
							if err != nil || int64(len(data)) != it.size {
								b.Fatalf("read %s: len=%d want=%d err=%v", it.name, len(data), it.size, err)
							}
						}
					}
				})
			}
			// Also exercise a streaming large resource (e.g. title movie/audio)
			// when present in the pack.
			var largest *packEntry
			for i := range idx.Entries {
				e := &idx.Entries[i]
				if e.Size > 1<<20 && (largest == nil || e.Size > largest.Size) {
					largest = e
				}
			}
			if largest != nil {
				packFS := readers[1].fs
				b.Run("PackZstdAuto/LargestStream", func(b *testing.B) {
					readStream := func() error {
						rc, _, err := packFS.Open(ctx, largest.Name, 0, -1)
						if err != nil {
							return err
						}
						n, err := io.Copy(io.Discard, rc)
						closeErr := rc.Close()
						if err != nil {
							return err
						}
						if closeErr != nil {
							return closeErr
						}
						if n != largest.Size {
							b.Fatalf("stream %s n=%d want=%d", largest.Name, n, largest.Size)
						}
						return nil
					}
					if err := readStream(); err != nil {
						b.Fatal(err)
					}
					b.SetBytes(largest.Size)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if err := readStream(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}
