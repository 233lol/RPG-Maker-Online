package app

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"sort"
	"testing"
	"time"
)

const (
	realBenchFixtureVersion = "v1"
	realBenchModTimeUnix    = 1700000000
	realBenchHugeRel        = "www/movies/opening.webm"
)

var realBenchModTime = time.Unix(realBenchModTimeUnix, 0)

type realBenchFileKind uint8

const (
	realBenchFileText realBenchFileKind = iota
	realBenchFileRandom
)

type realBenchFileSpec struct {
	rel     string
	kind    realBenchFileKind
	size    int64
	seed    int64
	literal string
}

type realBenchEntry struct {
	rel  string
	size int64
}

type realBenchFixture struct {
	dir          string
	entries      []realBenchEntry
	smallEntries []realBenchEntry
	smallRel     string
	smallSize    int64
	hugeRel      string
	hugeSize     int64
	totalBytes   int64
}

type realBenchArtifacts struct {
	packStorePath string
	packAutoPath  string
	tarPath       string
	packStoreSize int64
	packAutoSize  int64
	tarSize       int64
}

func realBenchStableRand(seed, idx int64) int64 {
	r := rand.New(rand.NewSource(seed + idx*104729))
	return r.Int63()
}

// buildRealBenchSpec describes a synthetic but realistically sized MV game:
// roughly 550 MiB, ~3,000 files, a 256 MiB movie, ~200 MiB of PNG/OGG media,
// plus thousands of small JSON/JS files. Sizes are deterministic so repeated
// runs reuse the same fixture and produce comparable results.
func buildRealBenchSpec() []realBenchFileSpec {
	specs := make([]realBenchFileSpec, 0, 3200)
	addLiteral := func(rel, content string) {
		specs = append(specs, realBenchFileSpec{
			rel: rel, kind: realBenchFileText, size: int64(len(content)), literal: content,
		})
	}
	addLiteral("package.json", `{"name":"real-bench-game","version":"1.0.0"}`)
	addLiteral("www/index.html", `<!doctype html><html><head><meta charset="utf-8"><title>Real Bench Game</title></head><body><script src="js/rpg_core.js"></script><script src="js/rpg_managers.js"></script></body></html>`)
	addLiteral("www/js/rpg_core.js", `window.RPGMAKER_NAME='MV';`)
	addLiteral("www/js/rpg_managers.js", `function SceneManager(){};`)
	addLiteral("www/js/rpg_objects.js", `function Game_Map(){};`)
	addLiteral("www/js/rpg_scenes.js", `function Scene_Map(){};`)
	addLiteral("www/js/rpg_sprites.js", `function Sprite_Character(){};`)
	addLiteral("www/js/rpg_windows.js", `function Window_Base(){};`)
	addLiteral("www/js/plugins.js", `var $plugins = [];`)
	addLiteral("www/js/main.js", `function main(){ new Scene_Boot(); }`)
	addLiteral("www/css/game.css", `body{margin:0;background:#000;color:#fff;}`)
	addLiteral("www/data/System.json", `{"gameTitle":"Real Bench Game","versionId":1,"locale":"en_US"}`)
	addLiteral("www/data/MapInfos.json", `[null,{"id":1,"name":"Start","parentId":0,"order":1}]`)
	addLiteral("www/data/Actors.json", `[null,{"id":1,"name":"Hero","note":"benchmark actor"}]`)
	addLiteral("www/data/Classes.json", `[null,{"id":1,"name":"Warrior"}]`)
	addLiteral("www/data/Skills.json", `[null,{"id":1,"name":"Attack"}]`)
	addLiteral("www/data/Items.json", `[null,{"id":1,"name":"Potion"}]`)
	addLiteral("www/data/Weapons.json", `[null,{"id":1,"name":"Sword"}]`)
	addLiteral("www/data/Armors.json", `[null,{"id":1,"name":"Shield"}]`)
	addLiteral("www/data/Enemies.json", `[null,{"id":1,"name":"Slime"}]`)
	addLiteral("www/data/Troops.json", `[null,{"id":1,"name":"Slime*2"}]`)
	addLiteral("www/data/States.json", `[null,{"id":1,"name":"Normal"}]`)
	addLiteral("www/data/Animations.json", `[]`)
	addLiteral("www/data/Tilesets.json", `[null,{"id":1,"name":"Outside"}]`)
	addLiteral("www/data/CommonEvents.json", `[]`)

	addBulk := func(pattern string, count int, minSize, spread int64, kind realBenchFileKind, seed int64) {
		for i := 0; i < count; i++ {
			rel := fmt.Sprintf(pattern, i)
			size := minSize + realBenchStableRand(seed, int64(i))%spread
			specs = append(specs, realBenchFileSpec{
				rel: rel, kind: kind, size: size, seed: seed + int64(i)*31,
			})
		}
	}
	// Maps and scripts: highly compressible text, ~30 MiB.
	addBulk("www/data/Map%03d.json", 2400, 6<<10, 12<<10, realBenchFileText, 1001)
	addBulk("www/js/plugins/Plugin%03d.js", 120, 4<<10, 12<<10, realBenchFileText, 2002)
	// Images and audio: incompressible media, ~265 MiB.
	addBulk("www/img/characters/char_%03d.png", 400, 32<<10, 128<<10, realBenchFileRandom, 3003)
	addBulk("www/img/pictures/pic_%02d.png", 32, 1<<20, 3<<20, realBenchFileRandom, 4004)
	addBulk("www/audio/se/se_%03d.ogg", 40, 16<<10, 112<<10, realBenchFileRandom, 5005)
	addBulk("www/audio/bgm/bgm_%02d.ogg", 24, 2<<20, 6<<20, realBenchFileRandom, 6006)
	addBulk("www/audio/me/me_%02d.ogg", 12, 1<<20, 2<<20, realBenchFileRandom, 7007)
	specs = append(specs, realBenchFileSpec{
		rel: realBenchHugeRel, kind: realBenchFileRandom, size: 256 << 20, seed: 8008,
	})

	sort.Slice(specs, func(i, j int) bool { return specs[i].rel < specs[j].rel })
	return specs
}

func writeRealBenchRandomFile(path string, size, seed int64, buf []byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	rng := rand.New(rand.NewSource(seed))
	remaining := size
	for remaining > 0 {
		n := int64(len(buf))
		if n > remaining {
			n = remaining
		}
		if _, err := rng.Read(buf[:n]); err != nil {
			f.Close()
			return err
		}
		if _, err := f.Write(buf[:n]); err != nil {
			f.Close()
			return err
		}
		remaining -= n
	}
	return f.Close()
}

func writeRealBenchTextFile(path string, size, seed int64) error {
	pattern := []byte(fmt.Sprintf(`{"id":%d,"name":"bench_%d","note":"0123456789 abcdefghijklmnopqrstuvwxyz"},`, seed, seed))
	buf := make([]byte, size)
	for off := 0; off < len(buf); {
		off += copy(buf[off:], pattern)
	}
	return os.WriteFile(path, buf, 0o644)
}

func buildRealBenchFixtureMeta(dir string, specs []realBenchFileSpec) realBenchFixture {
	fx := realBenchFixture{dir: dir, hugeRel: realBenchHugeRel}
	for _, sp := range specs {
		e := realBenchEntry{rel: sp.rel, size: sp.size}
		fx.entries = append(fx.entries, e)
		fx.totalBytes += sp.size
		if sp.rel == realBenchHugeRel {
			fx.hugeSize = sp.size
		}
		if sp.size <= 256<<10 {
			fx.smallEntries = append(fx.smallEntries, e)
		}
		if sp.rel == "www/data/Map001.json" {
			fx.smallRel = sp.rel
			fx.smallSize = sp.size
		}
	}
	if fx.smallRel == "" && len(fx.smallEntries) > 0 {
		fx.smallRel = fx.smallEntries[0].rel
		fx.smallSize = fx.smallEntries[0].size
	}
	return fx
}

func ensureRealBenchFixture(tb testing.TB) realBenchFixture {
	tb.Helper()
	root := filepath.Join(benchDataRoot(tb), "real-game-"+realBenchFixtureVersion)
	dir := filepath.Join(root, "game")
	marker := filepath.Join(root, ".ready")
	specs := buildRealBenchSpec()
	rebuild := config.EnvBool("RMO_BENCH_REBUILD", false)
	_, markerErr := os.Stat(marker)
	if rebuild || markerErr != nil {
		if err := os.RemoveAll(root); err != nil {
			tb.Fatal(err)
		}
		start := time.Now()
		buf := make([]byte, 1<<20)
		for _, sp := range specs {
			p := filepath.Join(dir, filepath.FromSlash(sp.rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				tb.Fatal(err)
			}
			var err error
			switch {
			case sp.literal != "":
				err = os.WriteFile(p, []byte(sp.literal), 0o644)
			case sp.kind == realBenchFileText:
				err = writeRealBenchTextFile(p, sp.size, sp.seed)
			default:
				err = writeRealBenchRandomFile(p, sp.size, sp.seed, buf)
			}
			if err != nil {
				tb.Fatalf("write fixture %s: %v", sp.rel, err)
			}
		}
		if err := os.WriteFile(marker, []byte(realBenchFixtureVersion+"\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
		var total int64
		for _, sp := range specs {
			total += sp.size
		}
		tb.Logf("created real game fixture %s: %d files, %.1f MiB in %v", dir, len(specs), float64(total)/(1<<20), time.Since(start))
	} else {
		tb.Logf("reusing real game fixture %s", dir)
	}
	return buildRealBenchFixtureMeta(dir, specs)
}

func writeRealBenchTar(tb testing.TB, fx realBenchFixture, path string) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(f)
	for _, e := range fx.entries {
		src, err := os.Open(filepath.Join(fx.dir, filepath.FromSlash(e.rel)))
		if err != nil {
			tw.Close()
			f.Close()
			os.Remove(tmp)
			return err
		}
		hdr := &tar.Header{
			Name: e.rel, Mode: 0o644, Size: e.size,
			ModTime: realBenchModTime, Format: tar.FormatUSTAR,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			src.Close()
			tw.Close()
			f.Close()
			os.Remove(tmp)
			return err
		}
		n, copyErr := io.Copy(tw, src)
		closeErr := src.Close()
		if copyErr != nil || closeErr != nil || n != e.size {
			tw.Close()
			f.Close()
			os.Remove(tmp)
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			return fmt.Errorf("tar copy %s: copied %d want %d", e.rel, n, e.size)
		}
	}
	if err := tw.Close(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	_ = os.Remove(path)
	return os.Rename(tmp, path)
}

func ensureRealBenchArtifacts(tb testing.TB, fx realBenchFixture) realBenchArtifacts {
	tb.Helper()
	root := filepath.Join(benchDataRoot(tb), "real-game-artifacts-"+realBenchFixtureVersion)
	if err := os.MkdirAll(root, 0o755); err != nil {
		tb.Fatal(err)
	}
	art := realBenchArtifacts{
		packStorePath: filepath.Join(root, "game-store.rmopk"),
		packAutoPath:  filepath.Join(root, "game-auto.rmopk"),
		tarPath:       filepath.Join(root, "game.tar"),
	}
	rebuild := config.EnvBool("RMO_BENCH_REBUILD", false)
	exists := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && st.Size() > 0
	}
	ctx := context.Background()
	if rebuild || !exists(art.packStorePath) {
		start := time.Now()
		res, err := PackToFile(ctx, fx.dir, art.packStorePath, packBuildOptions{
			Write: packWriteOptions{Compress: "none"}, Force: true,
		})
		if err != nil {
			tb.Fatalf("build pack store: %v", err)
		}
		st, _ := os.Stat(art.packStorePath)
		if st == nil {
			tb.Fatalf("stat pack store failed")
		}
		art.packStoreSize = st.Size()
		tb.Logf("built PackStore %.1f MiB (%d files, original %.1f MiB) in %v", float64(res.StoredBytes)/(1<<20), res.Files, float64(res.TotalBytes)/(1<<20), time.Since(start))
	} else {
		st, _ := os.Stat(art.packStorePath)
		art.packStoreSize = st.Size()
		tb.Logf("reusing PackStore artifact %.1f MiB", float64(art.packStoreSize)/(1<<20))
	}
	if rebuild || !exists(art.packAutoPath) {
		start := time.Now()
		res, err := PackToFile(ctx, fx.dir, art.packAutoPath, packBuildOptions{
			Write: packWriteOptions{Compress: "auto"}, Force: true,
		})
		if err != nil {
			tb.Fatalf("build pack auto: %v", err)
		}
		st, _ := os.Stat(art.packAutoPath)
		if st == nil {
			tb.Fatalf("stat pack auto failed")
		}
		art.packAutoSize = st.Size()
		tb.Logf("built PackZstdAuto %.1f MiB (%d files, original %.1f MiB) in %v", float64(res.StoredBytes)/(1<<20), res.Files, float64(res.TotalBytes)/(1<<20), time.Since(start))
	} else {
		st, _ := os.Stat(art.packAutoPath)
		art.packAutoSize = st.Size()
		tb.Logf("reusing PackZstdAuto artifact %.1f MiB", float64(art.packAutoSize)/(1<<20))
	}
	if rebuild || !exists(art.tarPath) {
		start := time.Now()
		if err := writeRealBenchTar(tb, fx, art.tarPath); err != nil {
			tb.Fatalf("build tar: %v", err)
		}
		st, _ := os.Stat(art.tarPath)
		if st == nil {
			tb.Fatalf("stat tar failed")
		}
		art.tarSize = st.Size()
		tb.Logf("built TAR %.1f MiB in %v", float64(art.tarSize)/(1<<20), time.Since(start))
	} else {
		st, _ := os.Stat(art.tarPath)
		art.tarSize = st.Size()
		tb.Logf("reusing TAR artifact %.1f MiB", float64(art.tarSize)/(1<<20))
	}
	return art
}

type realBenchBackend struct {
	name  string
	fs    gameFS
	reset func()
	// drop evicts the bytes backing a game file (or byte range) from the OS
	// page cache so cold-disk scenarios can be measured.
	drop func(rel string, off, length int64) error
}

func realBenchArchiveDrop(b *testing.B, ctx context.Context, gfs *packGameFS, archivePath string) func(string, int64, int64) error {
	b.Helper()
	idx, err := gfs.index(ctx)
	if err != nil {
		b.Fatal(err)
	}
	entries := make(map[string]packEntry, len(idx.Entries))
	for _, e := range idx.Entries {
		entries[e.Name] = e
	}
	return func(rel string, off, length int64) error {
		e, ok := entries[rel]
		if !ok {
			return fmt.Errorf("drop cache: missing entry %s", rel)
		}
		if e.Method == packMethodZstd {
			return realBenchDropCache(archivePath, e.Offset, e.CompSize)
		}
		if off < 0 {
			off = 0
		}
		if off >= e.Size {
			return nil
		}
		if length <= 0 || off+length > e.Size {
			length = e.Size - off
		}
		return realBenchDropCache(archivePath, e.Offset+off, length)
	}
}

func newRealBenchBackends(b *testing.B, ctx context.Context, fx realBenchFixture, art realBenchArtifacts) []realBenchBackend {
	b.Helper()
	packStoreCache := newPackRuntimeCache(Config{})
	packAutoCache := newPackRuntimeCache(Config{})
	tarCache := newPackRuntimeCache(Config{})

	localFS := newLocalGameFS(fx.dir, "www")
	localDrop := func(rel string, off, length int64) error {
		if off < 0 {
			off = 0
		}
		return realBenchDropCache(filepath.Join(fx.dir, filepath.FromSlash(rel)), off, length)
	}

	packStoreFS := newPackGameFS(newLocalPackSource(art.packStorePath), packStoreCache, "www", 0)
	packAutoFS := newPackGameFS(newLocalPackSource(art.packAutoPath), packAutoCache, "www", 0)
	tarFS := newTarGameFS(newLocalPackSource(art.tarPath), tarCache, "www", 0)
	return []realBenchBackend{
		{
			name: "LocalDir",
			fs:   localFS,
			drop: localDrop,
		},
		{
			name:  "PackStore",
			fs:    packStoreFS,
			reset: manifestClear(packStoreCache),
			drop:  realBenchArchiveDrop(b, ctx, packStoreFS, art.packStorePath),
		},
		{
			name:  "PackZstdAuto",
			fs:    packAutoFS,
			reset: manifestClear(packAutoCache),
			drop:  realBenchArchiveDrop(b, ctx, packAutoFS, art.packAutoPath),
		},
		{
			name:  "TarDirect",
			fs:    tarFS,
			reset: manifestClear(tarCache),
			drop:  realBenchArchiveDrop(b, ctx, tarFS, art.tarPath),
		},
	}
}

func manifestClear(cache *packRuntimeCache) func() {
	return func() { cache.clear() }
}

func realBenchWarmIndex(b *testing.B, ctx context.Context, be realBenchBackend, rel string) {
	b.Helper()
	if _, err := be.fs.Stat(ctx, rel); err != nil {
		b.Fatalf("warm %s index via %s: %v", be.name, rel, err)
	}
}

func realBenchStreamFull(ctx context.Context, gfs gameFS, rel string, want int64) error {
	rc, info, err := gfs.Open(ctx, rel, -1, -1)
	if err != nil {
		return fmt.Errorf("Open(%s): %w", rel, err)
	}
	n, readErr := io.Copy(io.Discard, rc)
	closeErr := rc.Close()
	if readErr != nil {
		return fmt.Errorf("read %s: %w", rel, readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close %s: %w", rel, closeErr)
	}
	if n != want || info.Size != want {
		return fmt.Errorf("read %s: n=%d info=%d want=%d", rel, n, info.Size, want)
	}
	return nil
}

func realBenchRange(ctx context.Context, gfs gameFS, rel string, off, length, size int64) error {
	rc, _, err := gfs.Open(ctx, rel, off, length)
	if err != nil {
		return fmt.Errorf("Open(%s,%d,%d): %w", rel, off, length, err)
	}
	n, readErr := io.Copy(io.Discard, rc)
	closeErr := rc.Close()
	if readErr != nil {
		return fmt.Errorf("range %s: %w", rel, readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("range close %s: %w", rel, closeErr)
	}
	want := length
	if off+want > size {
		want = size - off
	}
	if n != want {
		return fmt.Errorf("range %s: n=%d want=%d", rel, n, want)
	}
	return nil
}

func realBenchReadFile(ctx context.Context, gfs gameFS, rel string, want int64) error {
	data, err := gfs.ReadFile(ctx, rel, 1<<20)
	if err != nil {
		return fmt.Errorf("ReadFile(%s): %w", rel, err)
	}
	if int64(len(data)) != want {
		return fmt.Errorf("ReadFile(%s): len=%d want=%d", rel, len(data), want)
	}
	return nil
}

func realBenchReadRuntime(ctx context.Context, gfs gameFS, e realBenchEntry) error {
	if e.size <= 1<<20 {
		return realBenchReadFile(ctx, gfs, e.rel, e.size)
	}
	return realBenchStreamFull(ctx, gfs, e.rel, e.size)
}

func realBenchOffsets(size, chunk int64, count int) []int64 {
	out := make([]int64, count)
	r := rand.New(rand.NewSource(0x5eed01))
	maxOff := size - chunk
	if maxOff < 0 {
		maxOff = 0
	}
	for i := range out {
		if maxOff > 0 {
			out[i] = r.Int63n(maxOff + 1)
		}
	}
	return out
}

func realBenchSmallPicks(count, pickCount int) []int {
	out := make([]int, pickCount)
	r := rand.New(rand.NewSource(0x5eed02))
	for i := range out {
		out[i] = r.Intn(count)
	}
	return out
}

// BenchmarkPackRealGame compares production local directory, .rmopk (store
// and zstd auto), and direct .tar reads on a disk-backed fixture of roughly
// 550 MiB / 3,000 files. Fixtures and archives live under ./bench-data
// (override with RMO_BENCH_DIR), never /tmp.
func BenchmarkPackRealGame(b *testing.B) {
	fx := ensureRealBenchFixture(b)
	art := ensureRealBenchArtifacts(b, fx)
	realBenchSync()
	b.Logf("real game fixture: dir=%s files=%d total=%.1f MiB smallFiles=%d huge=%s(%.0f MiB); artifacts: packStore=%.1f MiB packAuto=%.1f MiB tar=%.1f MiB",
		fx.dir, len(fx.entries), float64(fx.totalBytes)/(1<<20), len(fx.smallEntries), fx.hugeRel,
		float64(fx.hugeSize)/(1<<20), float64(art.packStoreSize)/(1<<20), float64(art.packAutoSize)/(1<<20), float64(art.tarSize)/(1<<20))

	ctx := context.Background()
	backends := newRealBenchBackends(b, ctx, fx, art)

	b.Run("Sequential", func(b *testing.B) {
		b.Run("Huge256MiB", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					realBenchWarmIndex(b, ctx, be, fx.hugeRel)
					if err := realBenchStreamFull(ctx, be.fs, fx.hugeRel, fx.hugeSize); err != nil {
						b.Fatal(err)
					}
					b.SetBytes(fx.hugeSize)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if err := realBenchStreamFull(ctx, be.fs, fx.hugeRel, fx.hugeSize); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
		b.Run("AllFiles", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					realBenchWarmIndex(b, ctx, be, fx.smallRel)
					for _, e := range fx.entries {
						if err := realBenchReadRuntime(ctx, be.fs, e); err != nil {
							b.Fatal(err)
						}
					}
					b.SetBytes(fx.totalBytes)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						for _, e := range fx.entries {
							if err := realBenchReadRuntime(ctx, be.fs, e); err != nil {
								b.Fatal(err)
							}
						}
					}
				})
			}
		})
	})

	b.Run("Random", func(b *testing.B) {
		for _, tc := range []struct {
			name  string
			chunk int64
		}{
			{"Range4KiB", 4 << 10},
			{"Range64KiB", 64 << 10},
			{"Range1MiB", 1 << 20},
		} {
			tc := tc
			b.Run(tc.name, func(b *testing.B) {
				offsets := realBenchOffsets(fx.hugeSize, tc.chunk, 2048)
				for _, be := range backends {
					be := be
					b.Run(be.name, func(b *testing.B) {
						realBenchWarmIndex(b, ctx, be, fx.hugeRel)
						b.SetBytes(tc.chunk)
						b.ReportAllocs()
						b.ResetTimer()
						for i := 0; i < b.N; i++ {
							off := offsets[i%len(offsets)]
							if err := realBenchRange(ctx, be.fs, fx.hugeRel, off, tc.chunk, fx.hugeSize); err != nil {
								b.Fatal(err)
							}
						}
					})
				}
			})
		}
		b.Run("SmallFile", func(b *testing.B) {
			picks := realBenchSmallPicks(len(fx.smallEntries), 4096)
			var cycleBytes int64
			for _, idx := range picks {
				cycleBytes += fx.smallEntries[idx].size
			}
			avgBytes := cycleBytes / int64(len(picks))
			if avgBytes < 1 {
				avgBytes = 1
			}
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					realBenchWarmIndex(b, ctx, be, fx.smallRel)
					b.SetBytes(avgBytes)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						e := fx.smallEntries[picks[i%len(picks)]]
						if err := realBenchReadFile(ctx, be.fs, e.rel, e.size); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	})

	b.Run("ColdStart", func(b *testing.B) {
		b.Run("StatIndex", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if be.reset != nil {
							b.StopTimer()
							be.reset()
							b.StartTimer()
						}
						if _, err := be.fs.Stat(ctx, fx.smallRel); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
		b.Run("FirstSmallFile", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					b.SetBytes(fx.smallSize)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if be.reset != nil {
							b.StopTimer()
							be.reset()
							b.StartTimer()
						}
						if err := realBenchReadFile(ctx, be.fs, fx.smallRel, fx.smallSize); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	})

	b.Run("ColdDisk", func(b *testing.B) {
		b.Run("Sequential/Huge256MiB", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					realBenchWarmIndex(b, ctx, be, fx.hugeRel)
					b.SetBytes(fx.hugeSize)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						b.StopTimer()
						if err := be.drop(fx.hugeRel, 0, fx.hugeSize); err != nil {
							b.Fatalf("drop cache: %v", err)
						}
						b.StartTimer()
						if err := realBenchStreamFull(ctx, be.fs, fx.hugeRel, fx.hugeSize); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
		b.Run("Random/Range64KiB", func(b *testing.B) {
			const chunk = int64(64 << 10)
			offsets := realBenchOffsets(fx.hugeSize, chunk, 2048)
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					realBenchWarmIndex(b, ctx, be, fx.hugeRel)
					b.SetBytes(chunk)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						off := offsets[i%len(offsets)]
						b.StopTimer()
						if err := be.drop(fx.hugeRel, off, chunk); err != nil {
							b.Fatalf("drop cache: %v", err)
						}
						b.StartTimer()
						if err := realBenchRange(ctx, be.fs, fx.hugeRel, off, chunk, fx.hugeSize); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
		b.Run("Random/SmallFile", func(b *testing.B) {
			picks := realBenchSmallPicks(len(fx.smallEntries), 4096)
			var cycleBytes int64
			for _, idx := range picks {
				cycleBytes += fx.smallEntries[idx].size
			}
			avgBytes := cycleBytes / int64(len(picks))
			if avgBytes < 1 {
				avgBytes = 1
			}
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					realBenchWarmIndex(b, ctx, be, fx.smallRel)
					b.SetBytes(avgBytes)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						e := fx.smallEntries[picks[i%len(picks)]]
						b.StopTimer()
						if err := be.drop(e.rel, 0, e.size); err != nil {
							b.Fatalf("drop cache: %v", err)
						}
						b.StartTimer()
						if err := realBenchReadFile(ctx, be.fs, e.rel, e.size); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	})
}
