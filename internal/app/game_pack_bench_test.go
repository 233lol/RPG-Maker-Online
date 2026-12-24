package app

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"hash/crc32"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// benchDataRoot keeps benchmark fixtures and archives in a disk-backed
// directory under the repository (gitignored), instead of /tmp which is often
// a RAM disk and produces misleading I/O numbers. Override with RMO_BENCH_DIR.
func benchDataRoot(tb testing.TB) string {
	tb.Helper()
	root := strings.TrimSpace(os.Getenv("RMO_BENCH_DIR"))
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			tb.Fatal(err)
		}
		root = filepath.Join(wd, "..", "..", "bench-data")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		tb.Fatal(err)
	}
	return abs
}

func benchTempDir(tb testing.TB, label string) string {
	tb.Helper()
	dir, err := os.MkdirTemp(benchDataRoot(tb), label+"-*")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

type benchFormat struct {
	name   string
	read   func(rel string) ([]byte, error)
	range_ func(rel string, off, n int64) ([]byte, error)
}

func benchDeterministicBytes(n int, seed int64) []byte {
	r := rand.New(rand.NewSource(seed))
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(r.Intn(256))
	}
	return out
}

type benchFixture struct {
	dir      string
	files    map[string][]byte
	smallRel string
	mediaRel string
}

func newBenchFixture(b testing.TB) benchFixture {
	b.Helper()
	dir := filepath.Join(benchTempDir(b, "fixture"), "BenchGame")
	small := []byte(strings.Repeat(`[null,{"id":1,"name":"Start","note":"benchmark data"}],`, 600))
	media := benchDeterministicBytes(4<<20, 42)
	text := []byte(strings.Repeat("function benchPlugin(){ return 123456789; }\n", 3000))
	files := map[string][]byte{
		"package.json":            []byte(`{"name":"bench","version":"1.0.0"}`),
		"www/index.html":          []byte(`<!doctype html><html><head><title>Bench</title></head><body><script src="js/rpg_core.js"></script></body></html>`),
		"www/js/rpg_core.js":      []byte("window.RPGMAKER_NAME='MV';"),
		"www/js/plugins.js":       text,
		"www/data/Actors.json":    small,
		"www/data/MapInfos.json":  []byte(`[null,{"id":1,"name":"Start"}]`),
		"www/img/pics/bg.png":     media,
		"www/img/pics/icon.png":   benchDeterministicBytes(32<<10, 7),
		"www/audio/bgm/theme.ogg": benchDeterministicBytes(2<<20, 99),
		"www/css/style.css":       []byte(strings.Repeat("body{color:#fff;background:#111;}\n", 200)),
	}
	for rel, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	return benchFixture{dir: dir, files: files, smallRel: "www/data/Actors.json", mediaRel: "www/img/pics/bg.png"}
}

func benchGameFSAdapter(gfs gameFS) (func(string) ([]byte, error), func(string, int64, int64) ([]byte, error)) {
	ctx := context.Background()
	read := func(rel string) ([]byte, error) {
		return gfs.ReadFile(ctx, rel, 32<<20)
	}
	rng := func(rel string, off, n int64) ([]byte, error) {
		rc, _, err := gfs.Open(ctx, rel, off, n)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		return data, err
	}
	return read, rng
}

func benchZipAdapter(b *testing.B, zipPath string) benchFormat {
	b.Helper()
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		b.Fatal(err)
	}
	byName := map[string]*zip.File{}
	for _, f := range zr.File {
		byName[f.Name] = f
	}
	read := func(rel string) ([]byte, error) {
		f, ok := byName[rel]
		if !ok {
			return nil, fmt.Errorf("missing %s", rel)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		return data, err
	}
	rng := func(rel string, off, n int64) ([]byte, error) {
		f, ok := byName[rel]
		if !ok {
			return nil, fmt.Errorf("missing %s", rel)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		if off > 0 {
			if _, err := io.CopyN(io.Discard, rc, off); err != nil {
				return nil, err
			}
		}
		return io.ReadAll(io.LimitReader(rc, n))
	}
	b.Cleanup(func() { zr.Close() })
	return benchFormat{read: read, range_: rng}
}

type tarEntrySpan struct {
	off  int64
	size int64
}

func writeBenchZip(b *testing.B, path string, files map[string][]byte, method uint16) {
	b.Helper()
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	zw := zip.NewWriter(f)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	// Stable order.
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		h := &zip.FileHeader{Name: name, Method: method}
		w, err := zw.CreateHeader(h)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := w.Write(files[name]); err != nil {
			b.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
}

func writeBenchTar(b *testing.B, path string, files map[string][]byte) (map[string]tarEntrySpan, *os.File) {
	b.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	spans := map[string]tarEntrySpan{}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		data := files[name]
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(hdr); err != nil {
			b.Fatal(err)
		}
		off := int64(buf.Len())
		if _, err := tw.Write(data); err != nil {
			b.Fatal(err)
		}
		spans[name] = tarEntrySpan{off: off, size: int64(len(data))}
	}
	if err := tw.Close(); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		b.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	return spans, f
}

func benchFormats(b *testing.B) ([]benchFormat, benchFixture) {
	b.Helper()
	fx := newBenchFixture(b)
	outDir := benchTempDir(b, "formats")
	ctx := context.Background()
	var formats []benchFormat

	// Local directory.
	localFS := newLocalGameFS(fx.dir, "www")
	lr, lrng := benchGameFSAdapter(localFS)
	formats = append(formats, benchFormat{name: "LocalDir", read: lr, range_: lrng})

	// Custom pack: store, zstd auto, zstd all.
	for _, tc := range []struct{ name, compress string }{
		{"PackStore", "none"},
		{"PackZstdAuto", "auto"},
		{"PackZstdAll", "all"},
	} {
		path := filepath.Join(outDir, tc.name+".rmopk")
		res, err := PackToFile(ctx, fx.dir, path, packBuildOptions{Write: packWriteOptions{Compress: tc.compress}, Force: true})
		if err != nil {
			b.Fatal(err)
		}
		b.Logf("%s: %d files, original=%d bytes, pack=%d bytes (%.1f%%)", tc.name, res.Files, res.TotalBytes, res.StoredBytes, float64(res.StoredBytes)/float64(res.TotalBytes)*100)
		gfs := newPackGameFS(newLocalPackSource(path), newPackRuntimeCache(Config{}), "www", 0)
		r, rng := benchGameFSAdapter(gfs)
		formats = append(formats, benchFormat{name: tc.name, read: r, range_: rng})
	}

	// ZIP store and deflate.
	for _, tc := range []struct {
		name   string
		method uint16
	}{{"ZipStore", zip.Store}, {"ZipDeflate", zip.Deflate}} {
		path := filepath.Join(outDir, tc.name+".zip")
		writeBenchZip(b, path, fx.files, tc.method)
		st, _ := os.Stat(path)
		b.Logf("%s: %d files, original=%d bytes, zip=%d bytes (%.1f%%)", tc.name, len(fx.files), totalBenchBytes(fx.files), st.Size(), float64(st.Size())/float64(totalBenchBytes(fx.files))*100)
		f := benchZipAdapter(b, path)
		f.name = tc.name
		formats = append(formats, f)
	}

	// Uncompressed TAR: raw span adapter (lower bound) and production tarGameFS.
	tarPath := filepath.Join(outDir, "game.tar")
	spans, tf := writeBenchTar(b, tarPath, fx.files)
	tarGFS := newTarGameFS(newLocalPackSource(tarPath), newPackRuntimeCache(Config{}), "www", 0)
	tarDirectRead, tarDirectRange := benchGameFSAdapter(tarGFS)
	formats = append(formats, benchFormat{name: "TarDirect", read: tarDirectRead, range_: tarDirectRange})
	tarRead := func(rel string) ([]byte, error) {
		sp, ok := spans[rel]
		if !ok {
			return nil, fmt.Errorf("missing %s", rel)
		}
		buf := make([]byte, sp.size)
		_, err := tf.ReadAt(buf, sp.off)
		return buf, err
	}
	tarRange := func(rel string, off, n int64) ([]byte, error) {
		sp, ok := spans[rel]
		if !ok {
			return nil, fmt.Errorf("missing %s", rel)
		}
		if off+n > sp.size {
			n = sp.size - off
		}
		buf := make([]byte, n)
		_, err := tf.ReadAt(buf, sp.off+off)
		return buf, err
	}
	b.Cleanup(func() { tf.Close() })
	formats = append(formats, benchFormat{name: "Tar", read: tarRead, range_: tarRange})
	return formats, fx
}

func totalBenchBytes(files map[string][]byte) int64 {
	var n int64
	for _, d := range files {
		n += int64(len(d))
	}
	return n
}

func BenchmarkPackReadSmallFile(b *testing.B) {
	formats, fx := benchFormats(b)
	for _, f := range formats {
		name, read := f.name, f.read
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(fx.files[fx.smallRel])))
			for i := 0; i < b.N; i++ {
				data, err := read(fx.smallRel)
				if err != nil || len(data) != len(fx.files[fx.smallRel]) {
					b.Fatalf("read failed: len=%d err=%v", len(data), err)
				}
			}
		})
	}
}

func BenchmarkPackReadLargeMedia(b *testing.B) {
	formats, fx := benchFormats(b)
	for _, f := range formats {
		name, read := f.name, f.read
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(fx.files[fx.mediaRel])))
			for i := 0; i < b.N; i++ {
				data, err := read(fx.mediaRel)
				if err != nil || len(data) != len(fx.files[fx.mediaRel]) {
					b.Fatalf("read failed: len=%d err=%v", len(data), err)
				}
			}
		})
	}
}

func BenchmarkPackIndexColdLoad(b *testing.B) {
	const count = 20000
	pack := filepath.Join(benchTempDir(b, "index-bench"), "index-bench.rmopk")
	w, err := newPackWriter(pack, packWriteOptions{Compress: "auto"})
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("www/data/group-%02d/map-%05d-%08x.json", i%37, i, uint32(i)*2654435761)
		if err := w.Add(name, time.Unix(1700000000, 0), 2, strings.NewReader("{}")); err != nil {
			b.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		b.Fatal(err)
	}
	st, err := os.Stat(pack)
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("index test pack: %d entries, %d bytes", count, st.Size())
	ctx := context.Background()
	b.Run("StreamingChunked", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			idx, err := loadPackIndex(ctx, newLocalPackSource(pack), nil)
			if err != nil || len(idx.Entries) != count {
				b.Fatalf("streaming load failed: entries=%d err=%v", len(idx.Entries), err)
			}
		}
	})
	b.Run("FullBuffer", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			src := newLocalPackSource(pack)
			meta, err := src.ReadMeta(ctx)
			if err != nil {
				b.Fatal(err)
			}
			footerBytes, err := readPackRange(ctx, src, meta.Size-packFooterSize, packFooterSize)
			if err != nil {
				b.Fatal(err)
			}
			footer, err := parsePackFooter(footerBytes)
			if err != nil {
				b.Fatal(err)
			}
			stored, err := readPackRange(ctx, src, footer.IndexOffset, footer.IndexSize)
			if err != nil {
				b.Fatal(err)
			}
			if crc32.ChecksumIEEE(stored) != footer.IndexCRC {
				b.Fatal("crc mismatch")
			}
			raw := stored
			if footer.Flags&packFlagIndexZstd != 0 {
				dec, err := zstd.NewReader(bytes.NewReader(stored), zstd.WithDecoderConcurrency(1))
				if err != nil {
					b.Fatal(err)
				}
				raw, err = io.ReadAll(io.LimitReader(dec, footer.IndexRaw+1))
				dec.Close()
				if err != nil || int64(len(raw)) != footer.IndexRaw {
					b.Fatalf("decode failed: len=%d err=%v", len(raw), err)
				}
			}
			idx, err := parsePackIndex(raw, packHeaderSize, footer.IndexOffset)
			if err != nil || len(idx.Entries) != count {
				b.Fatalf("full-buffer load failed: entries=%d err=%v", len(idx.Entries), err)
			}
		}
	})
}

func BenchmarkPackRangeMedia(b *testing.B) {
	formats, fx := benchFormats(b)
	const chunk = 64 << 10
	offsets := []int64{
		int64(len(fx.files[fx.mediaRel])) - chunk,
		0,
		chunk * 7,
		chunk * 31,
		chunk * 13,
	}
	for _, f := range formats {
		name, rng := f.name, f.range_
		b.Run(name, func(b *testing.B) {
			b.SetBytes(chunk)
			for i := 0; i < b.N; i++ {
				off := offsets[i%len(offsets)]
				data, err := rng(fx.mediaRel, off, chunk)
				if err != nil || len(data) != chunk {
					b.Fatalf("range failed: off=%d len=%d err=%v", off, len(data), err)
				}
			}
		})
	}
}
