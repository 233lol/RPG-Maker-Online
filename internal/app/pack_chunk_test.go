package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chunkTestGame(t *testing.T, bigSize int) (string, map[string][]byte) {
	t.Helper()
	dir := t.TempDir()
	files := map[string][]byte{
		"package.json":         []byte(`{"name":"chunked-game","version":"1.0.0"}`),
		"www/index.html":       []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`),
		"www/js/rpg_core.js":   []byte("window.RPGMAKER_NAME='MV';"),
		"www/data/System.json": []byte(`{"gameTitle":"Chunked Test"}`),
	}
	// Add enough small text files for dictionary training.
	for i := 0; i < 16; i++ {
		rel := fmt.Sprintf("www/data/Small%03d.json", i)
		files[rel] = []byte(fmt.Sprintf(`{"id":%d,"name":"Small map %d","note":"%s"}`, i, i,
			strings.Repeat("repeated event data ", 300+i)))
	}
	// A compressible payload larger than one 256 KiB chunk.
	var b strings.Builder
	for b.Len() < bigSize {
		fmt.Fprintf(&b, `{"id":%d,"name":"BigMap","events":[{"code":101,"text":"large map payload %d"}]}`+"\n", b.Len(), b.Len()%97)
	}
	big := []byte(b.String())
	files["www/data/BigMap.json"] = big
	files["www/data/BigMapDup.json"] = big
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, files
}

func TestPackChunkedZstdRangeReads(t *testing.T) {
	dir, files := chunkTestGame(t, 700<<10)
	big := files["www/data/BigMap.json"]
	out := filepath.Join(t.TempDir(), "chunked.rmopk")
	res, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	})
	if err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	if res.Files != len(files) {
		t.Fatalf("files = %d, want %d", res.Files, len(files))
	}
	if res.StoredBytes >= res.TotalBytes {
		t.Fatalf("expected compression benefit: stored=%d total=%d", res.StoredBytes, res.TotalBytes)
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(out), nil)
	if err != nil {
		t.Fatal(err)
	}
	bigEntry, ok := idx.Lookup("www/data/BigMap.json")
	if !ok {
		t.Fatal("BigMap entry missing")
	}
	if bigEntry.Method != packMethodZstd {
		t.Fatalf("BigMap method = %d, want chunked zstd", bigEntry.Method)
	}
	dupEntry, ok := idx.Lookup("www/data/BigMapDup.json")
	if !ok || dupEntry.Method != packMethodZstd ||
		dupEntry.Offset != bigEntry.Offset || dupEntry.CompSize != bigEntry.CompSize {
		t.Fatalf("duplicate chunked entry = %+v (big=%+v)", dupEntry, bigEntry)
	}

	cfg := Config{S3CacheMB: 8, S3CacheEntryMB: 2, S3CacheTTLMinutes: 5}
	cache := newPackRuntimeCache(cfg)
	gfs := newPackGameFS(newLocalPackSource(out), cache, "", cfg.S3CacheEntryLimit())
	ctx := context.Background()
	got, err := gfs.ReadFile(ctx, "www/data/BigMap.json", 4<<20)
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("ReadFile BigMap len=%d err=%v", len(got), err)
	}
	got, err = gfs.ReadFile(ctx, "www/data/BigMapDup.json", 4<<20)
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("ReadFile BigMapDup len=%d err=%v", len(got), err)
	}

	chunkSize := int64(256 << 10)
	ranges := [][2]int64{
		{0, 1},
		{chunkSize - 10, 100},
		{chunkSize, 64},
		{chunkSize*2 + 321, 9000},
		{chunkSize*2 + 100, chunkSize + 50},
		{int64(len(big)) - 73, 73},
		{int64(len(big)) - 1, 1},
		{0, -1},
	}
	for _, rng := range ranges {
		off, length := rng[0], rng[1]
		if length < 0 || off+length > int64(len(big)) {
			length = int64(len(big)) - off
		}
		rc, info, err := gfs.Open(ctx, "www/data/BigMap.json", off, length)
		if err != nil {
			t.Fatalf("Open(%d,%d): %v", off, length, err)
		}
		data, readErr := io.ReadAll(rc)
		rc.Close()
		if readErr != nil {
			t.Fatalf("read range (%d,%d): %v", off, length, readErr)
		}
		if info.Size != int64(len(big)) {
			t.Fatalf("Open info size = %d, want %d", info.Size, len(big))
		}
		if !bytes.Equal(data, big[off:off+length]) {
			t.Fatalf("range (%d,%d) mismatch: got %d bytes", off, length, len(data))
		}
	}

	// Cached S3 block decoding path also handles chunked entries.
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	span := raw[bigEntry.Offset : bigEntry.Offset+bigEntry.CompSize]
	decoded, err := entryDataFromBlock(idx, bigEntry, span, bigEntry.Offset)
	if err != nil || !bytes.Equal(decoded, big) {
		t.Fatalf("entryDataFromBlock chunked: len=%d err=%v", len(decoded), err)
	}
	poolCache := newPackRuntimeCache(cfg)
	decoded, err = entryDataFromBlockWithCache(poolCache, idx, bigEntry, span, bigEntry.Offset)
	if err != nil || !bytes.Equal(decoded, big) {
		t.Fatalf("entryDataFromBlockWithCache chunked: len=%d err=%v", len(decoded), err)
	}
	poolCache.decoderMu.Lock()
	decoderPools := len(poolCache.decoders)
	poolCache.decoderMu.Unlock()
	if decoderPools != 1 {
		t.Fatalf("block decode did not use cached decoder pool: pools=%d", decoderPools)
	}

	vr, err := VerifyPackFile(ctx, out, false, nil)
	if err != nil {
		t.Fatalf("VerifyPackFile: %v", err)
	}
	if vr.CompressedEntries < 2 {
		t.Fatalf("verify result = %+v", vr)
	}

	// Corruption inside the chunk header/table is rejected.
	corrupt := append([]byte(nil), raw...)
	corrupt[bigEntry.Offset] ^= 0xff
	corruptPath := filepath.Join(t.TempDir(), "chunk-corrupt.rmopk")
	if err := os.WriteFile(corruptPath, corrupt, 0o644); err != nil {
		t.Fatal(err)
	}
	badFS := newPackGameFS(newLocalPackSource(corruptPath), nil, "", 0)
	if _, err := badFS.ReadFile(ctx, "www/data/BigMap.json", 4<<20); err == nil {
		t.Fatal("corrupted chunked entry was accepted")
	}
	if _, err := VerifyPackFile(ctx, corruptPath, false, nil); err == nil {
		t.Fatal("VerifyPackFile accepted corrupted chunked entry")
	}
}

func TestPackChunkedZstdStreamingPath(t *testing.T) {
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
	write("package.json", []byte(`{"name":"streamed","version":"1.0.0"}`))
	write("www/index.html", []byte(`<html><body><script src="js/rpg_core.js"></script></body></html>`))
	write("www/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	var b bytes.Buffer
	line := []byte(`{"id":1,"name":"Streaming","text":"chunked zstd streamed entry payload"}` + "\n")
	for b.Len() < 5<<20 {
		b.Write(line)
	}
	big := append([]byte(nil), b.Bytes()...)
	write("www/data/Stream.json", big)
	write("www/data/StreamDup.json", big)
	out := filepath.Join(t.TempDir(), "streamed.rmopk")
	// Force Stream.json through Writer.Add's streaming path (> maxFile) so its
	// >4 MiB content uses the streaming chunked writer branch.
	if _, err := PackToFile(context.Background(), dir, out, packBuildOptions{
		Write:           packWriteOptions{Compress: "auto"},
		Force:           true,
		PrefetchMaxFile: 1 << 20,
	}); err != nil {
		t.Fatalf("PackToFile: %v", err)
	}
	idx, err := loadPackIndex(context.Background(), newLocalPackSource(out), nil)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := idx.Lookup("www/data/Stream.json")
	if !ok || e.Method != packMethodZstd {
		t.Fatalf("stream entry = %+v ok=%v", e, ok)
	}
	dup, ok := idx.Lookup("www/data/StreamDup.json")
	if !ok || dup.Method != packMethodZstd || dup.Offset != e.Offset || dup.CompSize != e.CompSize {
		t.Fatalf("stream dup entry = %+v ok=%v (orig=%+v)", dup, ok, e)
	}
	gfs := newPackGameFS(newLocalPackSource(out), nil, "", 0)
	got, err := gfs.ReadFile(context.Background(), "www/data/Stream.json", 8<<20)
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("ReadFile streamed len=%d err=%v", len(got), err)
	}
	off := int64(3<<20 + 12345)
	rc, _, err := gfs.Open(context.Background(), "www/data/Stream.json", off, 4096)
	if err != nil {
		t.Fatal(err)
	}
	part, readErr := io.ReadAll(rc)
	rc.Close()
	if readErr != nil || !bytes.Equal(part, big[off:off+4096]) {
		t.Fatalf("streamed range mismatch len=%d err=%v", len(part), readErr)
	}
	if _, err := VerifyPackFile(context.Background(), out, false, nil); err != nil {
		t.Fatalf("verify streamed pack: %v", err)
	}
}
