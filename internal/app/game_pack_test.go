package app

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func writePackForTest(t *testing.T, dir, out, compress string) packBuildResult {
	t.Helper()
	res, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: compress},
		Force: true,
	})
	if err != nil {
		t.Fatalf("PackToFile(%s): %v", dir, err)
	}
	return res
}

func TestPackFormatRoundTripRangesAndValidation(t *testing.T) {
	base := t.TempDir()
	pack := filepath.Join(base, "roundtrip.rmopk")
	w, err := newPackWriter(pack, packWriteOptions{Compress: "all"})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("RPG Maker pack data 0123456789\n", 2000)
	files := map[string]string{
		"package.json":                `{"name":"demo","version":"1.2.3"}`,
		"www/index.html":              "<html><body>demo</body></html>",
		"www/js/rpg_core.js":          "window.RPGMAKER_NAME='MV';",
		"www/data/Actors.json":        strings.Repeat("[1,2,3,4,5,6,7,8,9,0]", 500),
		"www/data/MapInfos.json":      `[null,{"id":1,"name":"Start"}]`,
		"www/img/pics/中文 图片.png":      string(bytes.Repeat([]byte{0x89, 0x50, 0x4e, 0x47, 0, 1, 2, 3}, 100)),
		"www/audio/bgm.ogg":           text,
		"www/js/plugins/sub/extra.js": "console.log('x');",
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	// Deterministic writing order; index is sorted on write anyway.
	for _, name := range names {
		data := []byte(files[name])
		if err := w.Add(name, time.Unix(1700000000, 0), int64(len(data)), bytes.NewReader(data)); err != nil {
			t.Fatalf("Add %s: %v", name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	// Verify footer/index metadata and compression presence through writer API.
	ctx := context.Background()
	src := newLocalPackSource(pack)
	cache := newPackRuntimeCache(Config{})
	gfs := newPackGameFS(src, cache, "www", 0)
	for name, body := range files {
		rel := name
		got, err := gfs.ReadFile(ctx, rel, 1<<20)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", rel, err)
		}
		if string(got) != body {
			t.Fatalf("ReadFile(%s) mismatch (len %d vs %d)", rel, len(got), len(body))
		}
		info, err := gfs.Stat(ctx, rel)
		if err != nil || info.Size != int64(len(body)) || info.ETag == "" {
			t.Fatalf("Stat(%s) = %+v err=%v", rel, info, err)
		}
		// Full and middle ranges, including zstd entries (offset skipping).
		for _, rng := range [][2]int64{{0, 1}, {1, 7}, {int64(len(body)) / 3, 11}, {int64(len(body)) - 1, 1}} {
			if rng[1] <= 0 || rng[0] >= int64(len(body)) {
				continue
			}
			length := rng[1]
			if rng[0]+length > int64(len(body)) {
				length = int64(len(body)) - rng[0]
			}
			rc, _, err := gfs.Open(ctx, rel, rng[0], length)
			if err != nil {
				t.Fatalf("Open(%s,%d,%d): %v", rel, rng[0], length, err)
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				t.Fatalf("read range %s: %v", rel, err)
			}
			if string(data) != body[rng[0]:rng[0]+length] {
				t.Fatalf("range %s[%d:%d] mismatch: %q vs %q", rel, rng[0], length, data, body[rng[0]:rng[0]+length])
			}
		}
	}
	if _, err := gfs.ReadFile(ctx, "missing.txt", 100); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("missing entry error = %v", err)
	}
	gotCase, err := gfs.ReadFile(ctx, "WWW/Data/actors.JSON", 1<<20)
	if err != nil || string(gotCase) != files["www/data/Actors.json"] {
		t.Fatalf("case-insensitive ReadFile = %q err=%v", gotCase, err)
	}
	rootList, err := gfs.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	foundPkg := false
	foundWWW := false
	for _, e := range rootList {
		if e.Name == "package.json" && !e.IsDir {
			foundPkg = true
		}
		if e.Name == "www" && e.IsDir {
			foundWWW = true
		}
	}
	if !foundPkg || !foundWWW {
		t.Fatalf("root list = %+v", rootList)
	}
	pics, err := gfs.List(ctx, "www/img/pics")
	if err != nil || len(pics) != 1 || pics[0].Name != "中文 图片.png" || pics[0].IsDir {
		t.Fatalf("pics list = %+v err=%v", pics, err)
	}
	if _, err := gfs.List(ctx, "www/nope"); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("missing list error = %v", err)
	}

	// Invalid names in the index are rejected by the parser.
	bad := encodePackIndex([]packEntry{{Name: "../evil", Method: packMethodStore, Offset: packHeaderSize, CompSize: 1, Size: 1}})
	if _, err := parsePackIndex(bad, packHeaderSize, 100); err == nil {
		t.Fatal("parsePackIndex accepted traversal entry")
	}
	// Corrupted index CRC is rejected.
	raw, err := os.ReadFile(pack)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-packFooterSize-1] ^= 0xff
	badPack := filepath.Join(base, "corrupt.rmopk")
	if err := os.WriteFile(badPack, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPackIndex(ctx, newLocalPackSource(badPack), nil); err == nil {
		t.Fatal("corrupt index was accepted")
	}
	// Replacing a pack at the same path invalidates the local cache.
	newPack := filepath.Join(base, "replace.rmopk")
	w2, err := newPackWriter(newPack, packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	_ = w2.Add("index.html", time.Unix(1, 0), 5, strings.NewReader("first"))
	if err := w2.Close(); err != nil {
		t.Fatal(err)
	}
	src2 := newLocalPackSource(newPack)
	gfs2 := newPackGameFS(src2, cache, "", 0)
	if b, err := gfs2.ReadFile(ctx, "index.html", 100); err != nil || string(b) != "first" {
		t.Fatalf("first read = %q err=%v", b, err)
	}
	w3, err := newPackWriter(newPack, packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	_ = w3.Add("index.html", time.Unix(2, 0), 6, strings.NewReader("second"))
	_ = w3.Add("extra.txt", time.Unix(2, 0), 1, strings.NewReader("x"))
	if err := w3.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := gfs2.ReadFile(ctx, "index.html", 100); err != nil || string(b) != "second" {
		t.Fatalf("replaced read = %q err=%v", b, err)
	}
}

func TestPackAdaptiveCompression(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	randBytes := func(n int) []byte {
		b := make([]byte, n)
		_, _ = rand.New(rand.NewSource(42)).Read(b)
		return b
	}
	textData := bytes.Repeat([]byte(`{"id":1,"name":"Hero","note":"repeatable map data"}`+"\n"), 400)
	unknownTextData := bytes.Repeat([]byte("plain extensionless game text block\n"), 500)
	mediaLikeText := bytes.Repeat([]byte("would-compress-but-is-media\n"), 500)

	write("package.json", []byte(`{"name":"adaptive","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", textData)
	// Unknown extension but clearly compressible text.
	write("www/data/unknowntext", unknownTextData)
	// Text extension but incompressible content: must fall back to store.
	write("www/data/random.json", randBytes(300<<10))
	// The sample is compressible, but the whole file is not worth compressing.
	mixed := append(bytes.Repeat([]byte("A"), 64<<10), randBytes(2<<20)...)
	write("www/data/mixed.json", mixed)
	// Precompressed media and RPG Maker encrypted assets are stored even when
	// their content would compress.
	write("www/img/pic.png", mediaLikeText)
	write("www/audio/bgm.ogg", mediaLikeText)
	write("www/data/encrypted.bin", append([]byte("RPGMV"), randBytes(8<<10)...))

	out := filepath.Join(t.TempDir(), "adaptive.rmopk")
	res, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	})
	if err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	if res.Files != 9 {
		t.Fatalf("packed files = %d, want 9", res.Files)
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(out), nil)
	if err != nil {
		t.Fatal(err)
	}
	wantMethod := map[string]byte{
		"package.json":           packMethodStore,
		"www/index.html":         packMethodStore,
		"www/js/rpg_core.js":     packMethodZstd,
		"www/data/unknowntext":   packMethodZstd,
		"www/data/random.json":   packMethodStore,
		"www/data/mixed.json":    packMethodStore,
		"www/img/pic.png":        packMethodStore,
		"www/audio/bgm.ogg":      packMethodStore,
		"www/data/encrypted.bin": packMethodStore,
	}
	if len(idx.Entries) != len(wantMethod) {
		t.Fatalf("index entries = %d, want %d", len(idx.Entries), len(wantMethod))
	}
	for name, want := range wantMethod {
		e, ok := idx.Lookup(name)
		if !ok {
			t.Fatalf("missing entry %s", name)
		}
		if e.Method != want {
			t.Errorf("%s method = %d, want %d (size=%d comp=%d)", name, e.Method, want, e.Size, e.CompSize)
		}
	}
	gfs := newPackGameFS(newLocalPackSource(out), nil, "", 0)
	for _, rel := range []string{"www/data/unknowntext", "www/data/random.json", "www/data/mixed.json", "www/img/pic.png", "www/audio/bgm.ogg", "www/data/encrypted.bin"} {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := gfs.ReadFile(context.Background(), rel, 0)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", rel, err)
		}
		if !bytes.Equal(got, raw) {
			t.Fatalf("ReadFile(%s) mismatch: got %d bytes, want %d", rel, len(got), len(raw))
		}
	}
}

func TestPackDedupAndSortedOrder(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	randBytes := func(n int, seed int64) []byte {
		b := make([]byte, n)
		_, _ = rand.New(rand.NewSource(seed)).Read(b)
		return b
	}
	write("package.json", []byte(`{"name":"dedup","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", bytes.Repeat([]byte("window.RPGMAKER_NAME='MV';\n"), 200))
	write("www/data/a.txt", bytes.Repeat([]byte("aaa unique\n"), 80))
	write("www/data/a/b.txt", bytes.Repeat([]byte("bbb unique\n"), 80))

	storeDup := randBytes(64<<10, 7)
	write("www/img/a.png", storeDup)
	write("www/img/copy/a.png", storeDup)
	textDup := bytes.Repeat([]byte(`{"mapId":1,"eventId":2,"note":"duplicate map data"}`+"\n"), 300)
	write("www/data/one.json", textDup)
	write("www/data/two.json", textDup)
	write("www/data/unique.json", bytes.Repeat([]byte(`{"mapId":3,"different":true}`+"\n"), 300))

	out := filepath.Join(t.TempDir(), "dedup.rmopk")
	res, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	})
	if err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(out), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Directory conversion writes entries in normalized path order, even when
	// WalkDir's traversal order differs (directory "a" before file "a.txt").
	aTxt, ok := idx.Lookup("www/data/a.txt")
	if !ok {
		t.Fatal("missing www/data/a.txt")
	}
	aInA, ok := idx.Lookup("www/data/a/b.txt")
	if !ok {
		t.Fatal("missing www/data/a/b.txt")
	}
	if aTxt.Offset >= aInA.Offset {
		t.Fatalf("entries not sorted by path: a.txt offset=%d a/b.txt offset=%d", aTxt.Offset, aInA.Offset)
	}
	pngA, _ := idx.Lookup("www/img/a.png")
	pngB, _ := idx.Lookup("www/img/copy/a.png")
	if pngA == nil || pngB == nil || pngA.Method != packMethodStore || pngB.Method != packMethodStore {
		t.Fatalf("store duplicates = %+v / %+v", pngA, pngB)
	}
	if pngA.Offset != pngB.Offset || pngA.CompSize != pngB.CompSize || pngA.CRC32 != pngB.CRC32 {
		t.Fatalf("store duplicate targets differ: %+v vs %+v", *pngA, *pngB)
	}
	jsonA, _ := idx.Lookup("www/data/one.json")
	jsonB, _ := idx.Lookup("www/data/two.json")
	if jsonA == nil || jsonB == nil || jsonA.Method != packMethodZstd || jsonB.Method != packMethodZstd {
		t.Fatalf("compressed duplicates = %+v / %+v", jsonA, jsonB)
	}
	if jsonA.Offset != jsonB.Offset || jsonA.CompSize != jsonB.CompSize {
		t.Fatalf("compressed duplicate targets differ: %+v vs %+v", *jsonA, *jsonB)
	}
	if ja, _ := idx.Lookup("www/data/unique.json"); ja == nil || ja.Offset == jsonA.Offset {
		t.Fatalf("unique file aliased duplicate: %+v", ja)
	}
	// Stored byte counts must not double count shared ranges.
	var uniqueStored int64
	seen := map[[2]int64]bool{}
	for _, e := range idx.Entries {
		key := [2]int64{e.Offset, e.CompSize}
		if !seen[key] {
			seen[key] = true
			uniqueStored += e.CompSize
		}
	}
	if res.StoredBytes != uniqueStored {
		t.Fatalf("StoredBytes=%d want unique stored bytes %d", res.StoredBytes, uniqueStored)
	}
	gfs := newPackGameFS(newLocalPackSource(out), nil, "", 0)
	for rel, want := range map[string][]byte{
		"www/img/copy/a.png": storeDup,
		"www/data/two.json":  textDup,
	} {
		got, err := gfs.ReadFile(context.Background(), rel, 0)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("dedup ReadFile(%s): len=%d err=%v", rel, len(got), err)
		}
	}
	rc, _, err := gfs.Open(context.Background(), "www/data/two.json", 3, 20)
	if err != nil {
		t.Fatal(err)
	}
	part, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || !bytes.Equal(part, textDup[3:23]) {
		t.Fatalf("dedup range read = %q err=%v", part, err)
	}

	// ZIP archive entries are also reordered by path before writing.
	zipPath := filepath.Join(t.TempDir(), "order.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	addZip := func(name string, body []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(body)
	}
	addZip("www/z.txt", bytes.Repeat([]byte("z first in archive\n"), 60))
	addZip("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	addZip("www/index.html", []byte("<html></html>"))
	addZip("www/a.txt", bytes.Repeat([]byte("a second in archive\n"), 60))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}
	zipOut := filepath.Join(t.TempDir(), "order.rmopk")
	if _, err := PackToFile(context.Background(), zipPath, zipOut, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	}); err != nil {
		t.Fatalf("zip PackToFile: %v", err)
	}
	zipIdx, err := loadPackIndex(context.Background(), newLocalPackSource(zipOut), nil)
	if err != nil {
		t.Fatal(err)
	}
	zipA, _ := zipIdx.Lookup("www/a.txt")
	zipZ, _ := zipIdx.Lookup("www/z.txt")
	if zipA == nil || zipZ == nil || zipA.Offset >= zipZ.Offset {
		t.Fatalf("zip entries not path-sorted: a=%+v z=%+v", zipA, zipZ)
	}
}

func TestPackS3SmallFileReadAhead(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", []byte(`{"name":"readahead","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	expected := make(map[string][]byte)
	const smallCount = 40
	for i := 0; i < smallCount; i++ {
		rel := fmt.Sprintf("www/data/small/item-%03d.json", i)
		body := []byte(fmt.Sprintf(`{"index":%d,"label":"item %d","padding":"%s"}`,
			i, i, strings.Repeat("x", 400+i)))
		write(rel, body)
		expected[rel] = body
	}
	out := filepath.Join(t.TempDir(), "readahead.rmopk")
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	}); err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	packBytes, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	fake, srv := newFakeS3(t, "bucket")
	const key = "game.rmopk"
	fake.put(key, packBytes)
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "bucket",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 8, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cache := newPackRuntimeCache(cfg)
	gfs := newPackGameFS(newS3PackSource(svc, "bucket", key), cache, "", cfg.S3CacheEntryLimit())
	ctx := context.Background()
	// Warm the index so request deltas measure only file/block reads.
	if _, err := gfs.Stat(ctx, "package.json"); err != nil {
		t.Fatal(err)
	}
	if head := fake.keyMethodCount(key, http.MethodHead); head != 0 {
		t.Fatalf("index load issued %d HEAD requests, want 0 (header carries index metadata)", head)
	}
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 1 {
		t.Fatalf("index load GET requests = %d, want 1 (prefix covers header and index)", gets)
	}
	before := fake.keyRequestCount(key)
	firstRel := "www/data/small/item-000.json"
	got, err := gfs.ReadFile(ctx, firstRel, cfg.S3CacheEntryLimit())
	if err != nil || !bytes.Equal(got, expected[firstRel]) {
		t.Fatalf("first small read: len=%d err=%v", len(got), err)
	}
	afterFirst := fake.keyRequestCount(key)
	if delta := afterFirst - before; delta != 1 {
		t.Fatalf("first small read issued %d S3 requests, want 1 read-ahead block GET", delta)
	}
	for rel, want := range expected {
		got, err := gfs.ReadFile(ctx, rel, cfg.S3CacheEntryLimit())
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("small read %s: len=%d err=%v", rel, len(got), err)
		}
	}
	if got := fake.keyRequestCount(key); got != afterFirst {
		t.Fatalf("neighboring small files hit S3 again: requests=%d after first=%d", got, afterFirst)
	}
	// Re-reads are served from the decoded file cache too.
	if got, err := gfs.ReadFile(ctx, firstRel, cfg.S3CacheEntryLimit()); err != nil || !bytes.Equal(got, expected[firstRel]) {
		t.Fatalf("repeat small read: len=%d err=%v", len(got), err)
	}
	if got := fake.keyRequestCount(key); got != afterFirst {
		t.Fatalf("repeat small read hit S3: requests=%d after first=%d", got, afterFirst)
	}
}

type readAheadCountingSource struct {
	*localPackSource
	mu      sync.Mutex
	lengths []int64
}

func (c *readAheadCountingSource) CacheFiles() bool      { return true }
func (c *readAheadCountingSource) ReadAheadBlocks() bool { return true }

func (c *readAheadCountingSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	c.mu.Lock()
	c.lengths = append(c.lengths, length)
	c.mu.Unlock()
	return c.localPackSource.OpenRange(ctx, off, length)
}

func (c *readAheadCountingSource) takeLengths() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]int64(nil), c.lengths...)
	c.lengths = nil
	return out
}

func TestPackReadAheadRequiresNeighbors(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", []byte(`{"name":"isolated","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	big := make([]byte, 600<<10)
	_, _ = rand.New(rand.NewSource(9)).Read(big)
	write("www/y_big.bin", big)
	solo := bytes.Repeat([]byte(`{"solo":"isolated map data"}`+"\n"), 100)
	write("www/z_solo.json", solo)

	out := filepath.Join(t.TempDir(), "isolated.rmopk")
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	}); err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	cfg := Config{S3CacheMB: 4, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5}
	cache := newPackRuntimeCache(cfg)
	src := &readAheadCountingSource{localPackSource: newLocalPackSource(out)}
	gfs := newPackGameFS(src, cache, "", cfg.S3CacheEntryLimit())
	ctx := context.Background()
	if _, err := gfs.Stat(ctx, "package.json"); err != nil {
		t.Fatal(err)
	}
	_ = src.takeLengths()
	got, err := gfs.ReadFile(ctx, "www/z_solo.json", cfg.S3CacheEntryLimit())
	if err != nil || !bytes.Equal(got, solo) {
		t.Fatalf("isolated small read: len=%d err=%v", len(got), err)
	}
	lengths := src.takeLengths()
	idx, err := loadPackIndex(ctx, src, cache)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("www/z_solo.json")
	if !ok {
		t.Fatal("missing isolated entry")
	}
	if len(lengths) != 1 || lengths[0] != e.CompSize {
		t.Fatalf("isolated small file read ranges = %v, want single exact entry range %d", lengths, e.CompSize)
	}
}

func TestPackGameDictionary(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", []byte(`{"name":"dictgame","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	rng := rand.New(rand.NewSource(123))
	expected := make(map[string][]byte)
	const mapCount = 1000
	for i := 0; i < mapCount; i++ {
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
		const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
		for j := 0; j < 256; j++ {
			b.WriteByte(alphabet[rng.Intn(len(alphabet))])
		}
		b.WriteString(`"}`)
		body := []byte(b.String())
		rel := fmt.Sprintf("www/data/Map%03d.json", i)
		write(rel, body)
		expected[rel] = body
	}
	dupRel := "www/data/Dup.json"
	write(dupRel, expected["www/data/Map000.json"])
	expected[dupRel] = expected["www/data/Map000.json"]
	out := filepath.Join(t.TempDir(), "dict.rmopk")
	res, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	})
	if err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	if res.Files != mapCount+4 {
		t.Fatalf("files = %d, want %d", res.Files, mapCount+4)
	}
	packBytes, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(packBytes) < packHeaderSize || string(packBytes[:len(packHeaderMagic)]) != packHeaderMagic {
		t.Fatalf("pack header magic missing")
	}
	header, err := parsePackHeader(packBytes[:packHeaderSize])
	if err != nil {
		t.Fatalf("parsePackHeader: %v", err)
	}
	if header.DictSize == 0 {
		t.Fatal("expected a trained dictionary in the pack header")
	}
	dict := packBytes[packHeaderSize : packHeaderSize+int(header.DictSize)]
	if crc32.ChecksumIEEE(dict) != header.DictCRC {
		t.Fatal("dictionary CRC mismatch")
	}
	if _, err := zstd.InspectDictionary(dict); err != nil {
		t.Fatalf("dict is not a valid zstd dictionary: %v", err)
	}
	badDictPack := append([]byte(nil), packBytes...)
	badDictPack[packHeaderSize] ^= 0xff
	badDictPath := filepath.Join(t.TempDir(), "baddict.rmopk")
	if err := os.WriteFile(badDictPath, badDictPack, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPackIndex(context.Background(), newLocalPackSource(badDictPath), nil); err == nil {
		t.Fatal("corrupted dictionary was accepted")
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(out), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Dict) != int(header.DictSize) || !bytes.Equal(idx.Dict, dict) {
		t.Fatalf("loaded dictionary len=%d want %d", len(idx.Dict), header.DictSize)
	}
	if idx.DictKey != string(dict) {
		t.Fatal("loaded dictionary cache key does not match dictionary content")
	}
	mapEntry, ok := idx.Lookup("www/data/Map000.json")
	if !ok || mapEntry.Method != packMethodZstd {
		t.Fatalf("Map000 entry = %+v", mapEntry)
	}
	dupEntry, ok := idx.Lookup(dupRel)
	if !ok || dupEntry.Method != packMethodZstd || dupEntry.Offset != mapEntry.Offset || dupEntry.CompSize != mapEntry.CompSize {
		t.Fatalf("dictionary duplicate entry = %+v (want shared offset %d)", dupEntry, mapEntry.Offset)
	}
	// Exercise streaming decode, range decode, and the S3 block read-ahead
	// decode path with the dictionary.
	gfs := newPackGameFS(newLocalPackSource(out), nil, "", 0)
	got, err := gfs.ReadFile(context.Background(), "www/data/Map000.json", 0)
	if err != nil || !bytes.Equal(got, expected["www/data/Map000.json"]) {
		t.Fatalf("ReadFile Map000: len=%d err=%v", len(got), err)
	}
	rc, _, err := gfs.Open(context.Background(), "www/data/Map000.json", 10, 200)
	if err != nil {
		t.Fatal(err)
	}
	part, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || !bytes.Equal(part, expected["www/data/Map000.json"][10:210]) {
		t.Fatalf("Open range Map000: len=%d err=%v", len(part), err)
	}
	cfg := Config{S3CacheMB: 4, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5}
	src := &readAheadCountingSource{localPackSource: newLocalPackSource(out)}
	cachedFS := newPackGameFS(src, newPackRuntimeCache(cfg), "", cfg.S3CacheEntryLimit())
	for rel, want := range expected {
		got, err := cachedFS.ReadFile(context.Background(), rel, cfg.S3CacheEntryLimit())
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("cached dict ReadFile %s: len=%d err=%v", rel, len(got), err)
		}
	}

	// Without dictionary training the same game still packs and reads.
	noDictOut := filepath.Join(t.TempDir(), "nodict.rmopk")
	if _, err := PackToFile(context.Background(), dir, noDictOut, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true, DisableDictionary: true,
	}); err != nil {
		t.Fatalf("PackToFile without dict: %v", err)
	}
	noDictBytes, err := os.ReadFile(noDictOut)
	if err != nil {
		t.Fatal(err)
	}
	if len(packBytes) >= len(noDictBytes) {
		t.Fatalf("trained dictionary did not reduce pack size: with=%d without=%d", len(packBytes), len(noDictBytes))
	}
	noDictHeader, err := parsePackHeader(noDictBytes[:packHeaderSize])
	if err != nil {
		t.Fatal(err)
	}
	if noDictHeader.DictSize != 0 {
		t.Fatalf("disabled dictionary DictSize = %d", noDictHeader.DictSize)
	}
	noDictFS := newPackGameFS(newLocalPackSource(noDictOut), nil, "", 0)
	if got, err := noDictFS.ReadFile(context.Background(), "www/data/Map000.json", 0); err != nil || !bytes.Equal(got, expected["www/data/Map000.json"]) {
		t.Fatalf("no-dict ReadFile: len=%d err=%v", len(got), err)
	}
}

func TestPackDirectoryConversionScanRegisterServeRefresh(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	localID := env.game.ID
	cookie := []*http.Cookie{env.cookie}

	// Converter rejects a directory without a game.
	emptyDir := t.TempDir()
	if _, err := PackToFile(context.Background(), emptyDir, filepath.Join(t.TempDir(), "none.rmopk"), packBuildOptions{}); !errors.Is(err, errPackNoGame) {
		t.Fatalf("empty dir conversion error = %v", err)
	}
	// Simple tar and tar.gz archives are accepted; wrapper directories are stripped.
	buildTar := func(gz bool) string {
		var buf bytes.Buffer
		var gzr *gzip.Writer
		target := &buf
		if gz {
			gzr = gzip.NewWriter(&buf)
			target = nil
			_ = target
		}
		var tw *tar.Writer
		if gz {
			tw = tar.NewWriter(gzr)
		} else {
			tw = tar.NewWriter(&buf)
		}
		add := func(name, body string) {
			_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))})
			_, _ = tw.Write([]byte(body))
		}
		add("WrapperGame/www/index.html", "<html></html>")
		add("WrapperGame/www/js/rpg_core.js", "window.RPGMAKER_NAME='MV';")
		add("WrapperGame/www/data/System.json", `{"gameTitle":"Tar Game"}`)
		add("WrapperGame/save/file1.rpgsave", "desktop save")
		_ = tw.Close()
		if gzr != nil {
			_ = gzr.Close()
		}
		ext := ".tar"
		if gz {
			ext = ".tar.gz"
		}
		path := filepath.Join(t.TempDir(), "wrapped"+ext)
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, src := range []string{buildTar(false), buildTar(true)} {
		out := filepath.Join(t.TempDir(), "tarout.rmopk")
		res, err := PackToFile(context.Background(), src, out, packBuildOptions{Write: packWriteOptions{Compress: "auto"}})
		if err != nil {
			t.Fatalf("tar conversion %s: %v", src, err)
		}
		if res.WebPrefix != "www" || res.Engine != "mv" || res.ArchivePrefix != "WrapperGame" || res.Name != "Tar Game" {
			t.Fatalf("tar conversion result = %+v", res)
		}
		idx, err := loadPackIndex(context.Background(), newLocalPackSource(out), nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := idx.Lookup("www/index.html"); !ok {
			t.Fatalf("tar pack missing stripped index: %+v", idx.Entries)
		}
		if _, ok := idx.Lookup("save/file1.rpgsave"); ok {
			t.Fatal("tar pack should skip desktop save folder")
		}
	}

	// Build a zip with a wrapper, a Chinese filename, and junk that must be skipped.
	zipPath := filepath.Join(t.TempDir(), "wrapped.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	addZip := func(name, body string) {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	addZip("ZipWrapper/www/index.html", "<html></html>")
	addZip("ZipWrapper/www/js/rpg_core.js", "window.RPGMAKER_NAME='MV';")
	addZip("ZipWrapper/www/data/System.json", `{"gameTitle":"Zip Game"}`)
	addZip("ZipWrapper/www/img/中文.png", "png")
	addZip("ZipWrapper/save/file1.rpgsave", "save")
	addZip("__MACOSX/._index.html", "junk")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}
	zipOut := filepath.Join(t.TempDir(), "zipout.rmopk")
	zipRes, err := PackToFile(context.Background(), zipPath, zipOut, packBuildOptions{Write: packWriteOptions{Compress: "auto"}})
	if err != nil {
		t.Fatalf("zip conversion: %v", err)
	}
	if zipRes.WebPrefix != "www" || zipRes.ArchivePrefix != "ZipWrapper" || zipRes.Name != "Zip Game" {
		t.Fatalf("zip conversion result = %+v", zipRes)
	}

	// Convert the real fixture directory to a pack and register it from a scan.
	packDir := filepath.Join(filepath.Dir(env.gameDir), "packs")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatal(err)
	}
	packPath := filepath.Join(packDir, "FixtureGame.rmopk")
	res := writePackForTest(t, env.gameDir, packPath, "auto")
	if res.Engine != "mv" || res.WebPrefix != "www" || res.Files == 0 || res.ArchivePrefix != "" {
		t.Fatalf("fixture pack result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(packDir, "nope.rmopk")); err == nil {
		t.Fatal("unexpected output")
	}

	scanRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "local", "path": packDir}), cookie, jsonHeaders())
	if scanRes.StatusCode != 200 {
		t.Fatalf("scan status=%d body=%s", scanRes.StatusCode, readBody(t, scanRes))
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(scanRes.Body).Decode(&scan)
	scanRes.Body.Close()
	if len(scan.Candidates) != 1 {
		t.Fatalf("scan candidates = %+v", scan.Candidates)
	}
	cand := scan.Candidates[0]
	if cand.StorageKind != "pack" || cand.Engine != "mv" || cand.Path != mustCanonical(t, packPath) || cand.WebRoot != "www" {
		t.Fatalf("unexpected pack candidate: %+v", cand)
	}

	regRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"paths": []string{cand.Path}}), cookie, jsonHeaders())
	if regRes.StatusCode != 200 {
		t.Fatalf("register status=%d body=%s", regRes.StatusCode, readBody(t, regRes))
	}
	var reg struct {
		Added []Game `json:"added"`
	}
	_ = json.NewDecoder(regRes.Body).Decode(&reg)
	regRes.Body.Close()
	if len(reg.Added) != 1 {
		t.Fatalf("registered games = %+v", reg)
	}
	pg := reg.Added[0]
	if pg.StorageKind != "pack" || pg.RootPath != cand.Path || pg.WebPrefix != "www" || !strings.Contains(pg.WebRoot, "!/www") {
		t.Fatalf("registered pack game = %+v", pg)
	}
	if pg.ID == localID {
		t.Fatal("pack registration unexpectedly reused local game")
	}

	// Detail/status endpoints check pack availability.
	detailRes := env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(pg.ID), nil, cookie, nil)
	var detail struct {
		Game       Game `json:"game"`
		RootExists bool `json:"root_exists"`
	}
	_ = json.NewDecoder(detailRes.Body).Decode(&detail)
	detailRes.Body.Close()
	if detailRes.StatusCode != 200 || !detail.RootExists || detail.Game.StorageKind != "pack" {
		t.Fatalf("pack detail status=%d detail=%+v", detailRes.StatusCode, detail)
	}
	checkRes := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(pg.ID)+"/check-storage", nil, cookie, nil)
	var chk StorageCheck
	_ = json.NewDecoder(checkRes.Body).Decode(&chk)
	checkRes.Body.Close()
	if !chk.OK || chk.StorageKind != "pack" {
		t.Fatalf("pack check-storage = %+v", chk)
	}

	// Launch and serve files over the runtime host.
	env.game = pg
	_, rt := env.launchRuntime()
	host := pg.Key + ".localhost"
	rc := []*http.Cookie{rt}
	resp := env.request(http.MethodGet, host, "/", nil, rc, nil)
	htmlBody := readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(htmlBody, "/_rmo/boot.js?v=") || !strings.Contains(htmlBody, "js/rpg_core.js") {
		t.Fatalf("pack injected index status=%d body=%s", resp.StatusCode, htmlBody)
	}
	resp = env.request(http.MethodGet, host, "/js/plugin.js", nil, rc, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("pack asset status=%d", resp.StatusCode)
	}
	resp = env.request(http.MethodGet, host, "/data/Actors.json", nil, rc, map[string]string{"Range": "bytes=0-10"})
	rangeBody := readBody(t, resp)
	if resp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(rangeBody, `[null,{"na`) {
		t.Fatalf("pack range status=%d body=%q", resp.StatusCode, rangeBody)
	}
	// Desktop save inside the original directory was skipped from the pack.
	resp = env.request(http.MethodGet, host, "/save/file9.rpgsave", nil, rc, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("save path status=%d, want 404", resp.StatusCode)
	}

	// Refresh re-reads metadata from the pack.
	refreshRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(pg.ID)+"/refresh", nil, cookie, jsonHeaders())
	if refreshRes.StatusCode != 200 {
		t.Fatalf("refresh pack status=%d body=%s", refreshRes.StatusCode, readBody(t, refreshRes))
	}
	refreshRes.Body.Close()
	refreshed, _ := env.store.GetGame(pg.ID)
	if refreshed.Name != pg.Name || refreshed.StorageKind != "pack" || refreshed.WebPrefix != "www" {
		t.Fatalf("refreshed pack game = %+v", refreshed)
	}

	// Web conversion of an existing local game directory.
	packRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(localID)+"/pack", nil, cookie, jsonHeaders())
	if packRes.StatusCode != 202 {
		t.Fatalf("start pack job status=%d body=%s", packRes.StatusCode, readBody(t, packRes))
	}
	packRes.Body.Close()
	var job PackJob
	deadline := time.Now().Add(15 * time.Second)
	for {
		poll := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(localID)+"/pack", nil, cookie, nil)
		var wrap struct {
			Job *PackJob `json:"job"`
		}
		_ = json.NewDecoder(poll.Body).Decode(&wrap)
		poll.Body.Close()
		if wrap.Job != nil && wrap.Job.Status != "running" {
			job = *wrap.Job
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pack job timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.Status != "done" {
		t.Fatalf("pack job = %+v", job)
	}
	converted, err := env.store.GetGame(localID)
	if err != nil {
		t.Fatal(err)
	}
	wantOut := filepath.Join(env.cfg.DataDir, "packs", converted.Key+".rmopk")
	if converted.StorageKind != "pack" || converted.RootPath != wantOut || converted.WebPrefix != "www" {
		t.Fatalf("converted game = %+v (want out %s)", converted, wantOut)
	}
	if st, err := os.Stat(wantOut); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("converted pack missing: %v", err)
	}
	// The converted game can still be served from its pack immediately.
	env.game = converted
	_, rt2 := env.launchRuntime()
	host2 := converted.Key + ".localhost"
	resp = env.request(http.MethodGet, host2, "/js/plugin.js", nil, []*http.Cookie{rt2}, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("converted game asset status=%d", resp.StatusCode)
	}
	// Importing local saves is rejected after conversion.
	impRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(localID)+"/import-local-saves", nil, cookie, jsonHeaders())
	if impRes.StatusCode != 400 {
		t.Fatalf("import local saves after pack status=%d", impRes.StatusCode)
	}
	impRes.Body.Close()

	// Upload the local pack as a single S3 object and serve from S3 Range reads.
	fake, srv := newFakeS3(t, "test-bucket")
	attachTestS3(t, env, srv, "test-bucket", "rmo/games")
	upRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(localID)+"/upload-s3", nil, cookie, jsonHeaders())
	if upRes.StatusCode != 202 {
		t.Fatalf("start pack S3 upload status=%d body=%s", upRes.StatusCode, readBody(t, upRes))
	}
	upRes.Body.Close()
	var upJob S3UploadProgress
	deadline = time.Now().Add(15 * time.Second)
	for {
		poll := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(localID)+"/upload-s3", nil, cookie, nil)
		var wrap struct {
			Job *S3UploadProgress `json:"job"`
		}
		_ = json.NewDecoder(poll.Body).Decode(&wrap)
		poll.Body.Close()
		if wrap.Job != nil && wrap.Job.Status != "running" && wrap.Job.Status != "verifying" {
			upJob = *wrap.Job
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pack S3 upload timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if upJob.Status != "done" {
		t.Fatalf("pack S3 upload job = %+v", upJob)
	}
	s3PackGame, _ := env.store.GetGame(localID)
	key := "rmo/games/" + converted.Key + ".rmopk"
	wantURL := "s3://test-bucket/" + key
	if s3PackGame.StorageKind != "pack" || s3PackGame.RootPath != wantURL {
		t.Fatalf("S3 pack game = %+v", s3PackGame)
	}
	if _, ok := fake.get(key); !ok {
		t.Fatalf("uploaded pack object %s missing; keys=%v", key, fake.keys())
	}
	env.game = s3PackGame
	_, rt3 := env.launchRuntime()
	host3 := s3PackGame.Key + ".localhost"
	resp = env.request(http.MethodGet, host3, "/js/plugin.js", nil, []*http.Cookie{rt3}, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("S3 pack asset status=%d", resp.StatusCode)
	}
	refsBefore := fake.keyRequestCount(key)
	resp = env.request(http.MethodGet, host3, "/js/plugin.js", nil, []*http.Cookie{rt3}, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("S3 pack asset repeat status=%d", resp.StatusCode)
	}
	if got := fake.keyRequestCount(key); got != refsBefore {
		t.Fatalf("cached S3 pack small file hit S3 again: before=%d after=%d", refsBefore, got)
	}
	resp = env.request(http.MethodGet, host3, "/data/Actors.json", nil, []*http.Cookie{rt3}, map[string]string{"Range": "bytes=5-12"})
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusPartialContent || !strings.Contains(`[null,{"name":"Alice"`, body) {
		t.Fatalf("S3 pack range status=%d body=%q", resp.StatusCode, body)
	}
	// S3 pack scan discovers the single .rmopk object.
	scanRes = env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "s3", "prefix": "rmo/games"}), cookie, jsonHeaders())
	if scanRes.StatusCode != 200 {
		t.Fatalf("S3 pack scan status=%d body=%s", scanRes.StatusCode, readBody(t, scanRes))
	}
	var s3Scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(scanRes.Body).Decode(&s3Scan)
	scanRes.Body.Close()
	foundPack := false
	for _, c := range s3Scan.Candidates {
		if c.Path == wantURL && c.StorageKind == "pack" && c.Already {
			foundPack = true
		}
	}
	if !foundPack {
		t.Fatalf("S3 pack not found in scan: %+v", s3Scan.Candidates)
	}
	// Direct registration of an s3://...rmopk object.
	packBytes, err := os.ReadFile(wantOut)
	if err != nil {
		t.Fatal(err)
	}
	secondKey := "rmo/games/second.rmopk"
	fake.put(secondKey, packBytes)
	secondURL := "s3://test-bucket/" + secondKey
	g2, cand2, err := env.app.RegisterGame(secondURL)
	if err != nil {
		t.Fatalf("direct S3 pack registration: %v", err)
	}
	if g2.StorageKind != "pack" || g2.RootPath != secondURL || g2.WebPrefix != "www" || cand2.StorageKind != "pack" {
		t.Fatalf("direct S3 pack game = %+v candidate=%+v", g2, cand2)
	}
	if dup, _, err := env.app.RegisterGame(secondURL); err != nil || dup.ID != g2.ID {
		t.Fatalf("re-register S3 pack = %+v err=%v", dup, err)
	}
}

type countingPackSource struct {
	packSource
	mu     sync.Mutex
	ranges []int64
}

func (c *countingPackSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	c.mu.Lock()
	c.ranges = append(c.ranges, length)
	c.mu.Unlock()
	return c.packSource.OpenRange(ctx, off, length)
}

func (c *countingPackSource) maxRange() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var max int64
	for _, n := range c.ranges {
		if n > max {
			max = n
		}
	}
	return max
}

func TestPackIndexStreamingChunks(t *testing.T) {
	pack := filepath.Join(t.TempDir(), "many.rmopk")
	w, err := newPackWriter(pack, packWriteOptions{Compress: "none"})
	if err != nil {
		t.Fatal(err)
	}
	const count = 20000
	content := []byte("{}")
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("www/data/entries/item-%05d-with-a-reasonably-long-entry-name-for-index-chunking.json", i)
		if err := w.Add(name, time.Unix(1700000000, 0), int64(len(content)), bytes.NewReader(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(pack)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() <= int64(packIndexChunkSize) {
		t.Fatalf("test pack unexpectedly small: %d", st.Size())
	}
	src := &countingPackSource{packSource: newLocalPackSource(pack)}
	ctx := context.Background()
	idx, err := loadPackIndex(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != count {
		t.Fatalf("entries = %d, want %d", len(idx.Entries), count)
	}
	if idx.RawBytes <= int64(packIndexChunkSize) {
		t.Fatalf("raw index bytes = %d, expected > chunk size", idx.RawBytes)
	}
	if max := src.maxRange(); max > int64(packIndexChunkSize) {
		t.Fatalf("index read range %d exceeds chunk size %d", max, packIndexChunkSize)
	}
	// Header + footer + at least two index chunks.
	if len(src.ranges) < 4 {
		t.Fatalf("expected chunked range reads, got lengths %v", src.ranges)
	}
	if _, ok := idx.Lookup(fmt.Sprintf("www/data/entries/item-%05d-with-a-reasonably-long-entry-name-for-index-chunking.json", count-1)); !ok {
		t.Fatal("last streamed entry missing")
	}
	entries, err := packIndexList(idx, "www/data/entries")
	if err != nil || len(entries) != count {
		t.Fatalf("list streamed index = %d entries, err=%v", len(entries), err)
	}
}

func TestPack7zConversion(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString("N3q8ryccAAQVZ6ehMgEAAAAAAAAiAAAAAAAAALM5FH7gAG8AXl0AMhlKzWelqAGWYcvzeiJTC6J9VE1oEB8sf+EdcXFFihcccoETO5/3OnaGghM9WbAgfpKAufcygZwoZP++HgYbsdRS+W36AvpO9pS/e1ZoKIMceG2N5YG1A/qCUrqBIgAAAIEzB64P091PfUDAkNL/fWlNjCtvyQkOG37GAz9um+bdJ1KrSNzr0vlzRHZWaV73FUwpDh7ni7gZrMWFX26wYJ3xGykU0KTNBOP7o2OcKkN3glCC5H8Z+a17gpxydT0vgxIcmC8MXzDXR5TtwpYg+qg1QV9a1K6KHwHpcpmpKs+LIaEdX81Iu18+TWDq70Rh/Ev5P/uQV0XT89EhSX/bmWpuENoeE1LmorFZDyBxzVbL3qDE46oYVHJ9bVKOb1etr8I1MI4p3zAAAAAXBmYBCYDMAAcLAQABIwMBAQVdABAAAAyB1goB96sb4gAA")
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "wrapped.7z")
	if err := os.WriteFile(src, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.rmopk")
	res, err := PackToFile(context.Background(), src, out, packBuildOptions{Write: packWriteOptions{Compress: "auto"}})
	if err != nil {
		t.Fatalf("7z conversion: %v", err)
	}
	if res.InputFormat != "7z" || res.WebPrefix != "www" || res.ArchivePrefix != "Wrapper" || res.Engine != "mv" || res.Name != "7z Game" {
		t.Fatalf("7z conversion result = %+v", res)
	}
	gfs := newPackGameFS(newLocalPackSource(out), nil, "www", 0)
	body, err := gfs.ReadFile(context.Background(), "www/js/rpg_core.js", 1<<20)
	if err != nil || string(body) != "window.RPGMAKER_NAME='MV';" {
		t.Fatalf("7z packed entry = %q err=%v", body, err)
	}
}

func mustCanonical(t *testing.T, p string) string {
	t.Helper()
	c, err := canonicalPath(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
