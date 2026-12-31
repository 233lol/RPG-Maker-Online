package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

type countingOpenRC struct {
	io.ReadCloser
	reads *atomic.Int64
}

func (c *countingOpenRC) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.reads.Add(int64(n))
	return n, err
}

type countingSeekFile struct {
	f     *os.File
	reads atomic.Int64
}

func (c *countingSeekFile) Read(p []byte) (int, error) {
	n, err := c.f.Read(p)
	c.reads.Add(int64(n))
	return n, err
}
func (c *countingSeekFile) Seek(offset int64, whence int) (int64, error) {
	return c.f.Seek(offset, whence)
}
func (c *countingSeekFile) ReadAt(p []byte, off int64) (int, error) { return c.f.ReadAt(p, off) }
func (c *countingSeekFile) Close() error                            { return c.f.Close() }

func writeTestTar(t *testing.T, path, compression string, entries []struct {
	name string
	data []byte
}) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	var w io.Writer = f
	var closers []io.Closer
	switch compression {
	case "":
	case "gz":
		gz := gzip.NewWriter(f)
		w = gz
		closers = append(closers, gz)
	default:
		t.Fatalf("unsupported compression %q", compression)
	}
	tw := tar.NewWriter(w)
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
	for i := len(closers) - 1; i >= 0; i-- {
		if err := closers[i].Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPackTarCompressedScanDecodesOnceAndReplaysOffsets(t *testing.T) {
	dir := t.TempDir()
	tarPath := filepath.Join(dir, "once.tar.gz")
	entries := []struct {
		name string
		data []byte
	}{
		{"Wrapper/www/index.html", []byte(`<script src="js/rpg_core.js"></script>`)},
		{"Wrapper/www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';")},
		{"Wrapper/www/data/a.txt", []byte(strings.Repeat("compressible tar text\n", 2000))},
		{"Wrapper/www/data/b.txt", []byte(strings.Repeat("second compressible file\n", 1500))},
	}
	writeTestTar(t, tarPath, "gz", entries)
	out := filepath.Join(dir, "once.rmopk")
	w, err := newPackWriter(out, packWriteOptions{Compress: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	var opens atomic.Int32
	open := func() (io.ReadCloser, error) {
		opens.Add(1)
		return openGzipStream(tarPath)
	}
	prefix, err := packTarStream(context.Background(), w, "", open, packBuildOptions{PrefetchWorkers: 2, PrefetchMaxFile: 1 << 20})
	if err != nil {
		w.Abort()
		t.Fatalf("packTarStream: %v", err)
	}
	if prefix != "Wrapper" {
		w.Abort()
		t.Fatalf("prefix = %q", prefix)
	}
	if got := opens.Load(); got != 1 {
		w.Abort()
		t.Fatalf("compressed tar opened %d times, want 1", got)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPackFile(context.Background(), out, false, nil); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestPackTarRawScanSkipsPayloadWithSeek(t *testing.T) {
	dir := t.TempDir()
	tarPath := filepath.Join(dir, "raw.tar")
	hidden := bytes.Repeat([]byte("not read during scan"), 100000)
	entries := []struct {
		name string
		data []byte
	}{
		{".hidden/blob.bin", hidden},
		{"www/index.html", []byte(`<script src="js/rpg_core.js"></script>`)},
		{"www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';")},
	}
	writeTestTar(t, tarPath, "", entries)
	f, err := os.Open(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	counted := &countingSeekFile{f: f}
	scan, err := scanPackTar(context.Background(), func() (io.ReadCloser, error) { return counted, nil }, packTarScanOptions{spoolDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer scan.Close()
	if scan.replay == nil {
		t.Fatal("seekable raw tar did not produce an offset replay source")
	}
	if got := counted.reads.Load(); got >= int64(len(hidden))/2 {
		t.Fatalf("raw tar scan read %d bytes, expected seek to skip %d-byte payload", got, len(hidden))
	}
}

func TestPackTarGzipTrainsDictionaryInScan(t *testing.T) {
	dir := t.TempDir()
	tarPath := filepath.Join(dir, "dict.tar.gz")
	entries := []struct {
		name string
		data []byte
	}{
		{"Wrapper/www/index.html", []byte(`<script src="js/rpg_core.js"></script>`)},
		{"Wrapper/www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';")},
	}
	rng := rand.New(rand.NewSource(123))
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	for i := 0; i < 1000; i++ {
		var b strings.Builder
		fmt.Fprintf(&b, `{"id":%d,"name":"Map %d","tilesetId":%d,"events":[`, i, i, i%8)
		for j := 0; j < 60; j++ {
			fmt.Fprintf(&b, `{"id":%d,"name":"EV%03d","note":"event on map %d","pages":[{"conditions":{"switch1Valid":false},"list":[{"code":101,"indent":0,"parameters":["Text %d"]},{"code":0,"indent":0,"parameters":[]}]}]},`,
				j, j, i, j)
		}
		b.WriteString(`],"data":[`)
		for j := 0; j < 64; j++ {
			fmt.Fprintf(&b, "%d,", rng.Intn(1000))
		}
		b.WriteString(`],"padding":"`)
		for j := 0; j < 256; j++ {
			b.WriteByte(alphabet[rng.Intn(len(alphabet))])
		}
		b.WriteString(`"}`)
		entries = append(entries, struct {
			name string
			data []byte
		}{name: fmt.Sprintf("Wrapper/www/data/Map%03d.json", i), data: []byte(b.String())})
	}
	writeTestTar(t, tarPath, "gz", entries)
	out := filepath.Join(dir, "dict.rmopk")
	res, err := PackToFile(context.Background(), tarPath, out, packBuildOptions{Write: packWriteOptions{Compress: "auto"}, Force: true})
	if err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	if res.Files != len(entries) {
		t.Fatalf("files = %d, want %d", res.Files, len(entries))
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	hdr, err := parsePackHeader(raw[:packHeaderSize])
	if err != nil {
		t.Fatal(err)
	}
	if hdr.DictSize == 0 {
		t.Fatal("expected dictionary trained during tar scan")
	}
	if _, err := VerifyPackFile(context.Background(), out, false, nil); err != nil {
		t.Fatalf("verify: %v", err)
	}
}
