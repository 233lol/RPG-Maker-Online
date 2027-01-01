package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

func newTestS3FS(t *testing.T) (*fakeS3, *s3GameFS) {
	t.Helper()
	fake, srv := newFakeS3(t, "cache-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "cache-bucket", S3Prefix: "rmo/cache",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return fake, newS3GameFS(svc, "cache-bucket", "rmo/cache", "")
}

func TestS3MetadataAndNegativeCache(t *testing.T) {
	fake, fs := newTestS3FS(t)
	ctx := context.Background()
	key := "rmo/cache/js/app.js"
	fake.put(key, []byte("console.log('cached');"))

	for i := 0; i < 2; i++ {
		info, err := fs.Stat(ctx, "js/app.js")
		if err != nil || info.Size != int64(len("console.log('cached');")) {
			t.Fatalf("stat #%d: info=%+v err=%v", i, info, err)
		}
	}
	if got := fake.keyRequestCount(key); got != 1 {
		t.Fatalf("repeated stat hit S3: requests=%d, want 1", got)
	}

	data, err := fs.ReadFile(ctx, "js/app.js", 1<<20)
	if err != nil || string(data) != "console.log('cached');" {
		t.Fatalf("read file: %q err=%v", data, err)
	}
	data, err = fs.ReadFile(ctx, "js/app.js", 1<<20)
	if err != nil || string(data) != "console.log('cached');" {
		t.Fatalf("cached read file: %q err=%v", data, err)
	}
	if got := fake.keyRequestCount(key); got != 2 {
		t.Fatalf("cached file read hit S3: requests=%d, want 2 (HEAD+GET)", got)
	}

	missingKey := "rmo/cache/js/missing.js"
	for i := 0; i < 3; i++ {
		if _, err := fs.Stat(ctx, "js/missing.js"); !errors.Is(err, errGameFileNotFound) {
			t.Fatalf("missing stat #%d err=%v", i, err)
		}
	}
	if got := fake.keyRequestCount(missingKey); got != 1 {
		t.Fatalf("negative cache missed: requests=%d, want 1", got)
	}

	// Explicit cache clearing drops both metadata and negative entries.
	fs.svc.clearCaches()
	if _, err := fs.Stat(ctx, "js/app.js"); err != nil {
		t.Fatalf("stat after clear: %v", err)
	}
	if got := fake.keyRequestCount(key); got != 3 {
		t.Fatalf("stat after clear did not refetch: requests=%d, want 3", got)
	}
	if _, err := fs.Stat(ctx, "js/missing.js"); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("missing stat after clear err=%v", err)
	}
	if got := fake.keyRequestCount(missingKey); got != 2 {
		t.Fatalf("negative entry survived clear: requests=%d, want 2", got)
	}
}

func TestAdminS3Stats(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	fetch := func() (int, S3Stats) {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/s3/stats", nil, []*http.Cookie{env.cookie}, nil)
		defer res.Body.Close()
		var st S3Stats
		if res.StatusCode == 200 {
			if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
				t.Fatal(err)
			}
		}
		return res.StatusCode, st
	}

	status, st := fetch()
	if status != 200 || st.Configured {
		t.Fatalf("unconfigured s3 stats status=%d stats=%+v", status, st)
	}

	fake, srv := newFakeS3(t, "stats-bucket")
	attachTestS3(t, env, srv, "stats-bucket", "rmo")
	content := []byte("console.log('stats');")
	fake.put("rmo/stats/js/app.js", content)
	fs := newS3GameFS(env.app.s3, "stats-bucket", "rmo/stats", "")
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		data, err := fs.ReadFile(ctx, "js/app.js", 1<<20)
		if err != nil || !bytes.Equal(data, content) {
			t.Fatalf("read #%d: %q err=%v", i, data, err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := fs.Stat(ctx, "js/missing.js"); !errors.Is(err, errGameFileNotFound) {
			t.Fatalf("missing stat #%d err=%v", i, err)
		}
	}

	status, st = fetch()
	if status != 200 || !st.Configured {
		t.Fatalf("configured s3 stats status=%d stats=%+v", status, st)
	}
	if st.Requests != 3 || st.Errors != 1 || st.BytesIn < int64(len(content)) {
		t.Fatalf("unexpected traffic stats: %+v (want requests=3 errors=1 bytes_in>=%d)", st, len(content))
	}
	if st.FileCache.Hits < 1 || st.FileCache.Misses < 1 {
		t.Fatalf("file cache stats = %+v", st.FileCache)
	}
	if st.MissingCache.Hits < 1 || st.MissingCache.Misses < 1 {
		t.Fatalf("missing cache stats = %+v", st.MissingCache)
	}
	if st.MetaCache.Misses < 1 {
		t.Fatalf("meta cache stats = %+v", st.MetaCache)
	}
	if st.CacheLimitBytes != int64(s3FileCacheDefaultMB)<<20 || st.CacheEntryLimitBytes != int64(s3FileCacheDefaultEntryMB)<<20 {
		t.Fatalf("cache limits = %d / %d", st.CacheLimitBytes, st.CacheEntryLimitBytes)
	}

	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/s3/stats", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated s3 stats status=%d, want 401", res.StatusCode)
	}
}

func TestS3CacheConfigHelpers(t *testing.T) {
	var cfg Config
	if got := cfg.S3CacheBytes(); got != int64(s3FileCacheDefaultMB)<<20 {
		t.Fatalf("default cache bytes = %d", got)
	}
	if got := cfg.S3CacheEntryLimit(); got != int64(s3FileCacheDefaultEntryMB)<<20 {
		t.Fatalf("default entry limit = %d", got)
	}
	if got := cfg.S3CacheTTL(); got != time.Duration(s3FileCacheDefaultTTLMin)*time.Minute {
		t.Fatalf("default ttl = %v", got)
	}
	cfg.S3CacheMB = 32
	cfg.S3CacheEntryMB = 64
	cfg.S3CacheTTLMinutes = 15
	if got := cfg.S3CacheBytes(); got != 32<<20 {
		t.Fatalf("configured cache bytes = %d", got)
	}
	if got := cfg.S3CacheEntryLimit(); got != 32<<20 {
		t.Fatalf("entry limit should clamp to total cache: %d", got)
	}
	if got := cfg.S3CacheTTL(); got != 15*time.Minute {
		t.Fatalf("configured ttl = %v", got)
	}
}

func TestS3ReadFileHonorsConfiguredEntryLimit(t *testing.T) {
	fake, srv := newFakeS3(t, "limit-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "limit-bucket", S3Prefix: "rmo/limit",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 4, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fs := newS3GameFS(svc, "limit-bucket", "rmo/limit", "")
	ctx := context.Background()
	key := "rmo/limit/big.bin"
	content := bytes.Repeat([]byte("0123456789abcdef"), 100000) // 1.6 MB > 1 MiB entry limit
	fake.put(key, content)
	if got := fs.CachedFileLimit(); got != 1<<20 {
		t.Fatalf("CachedFileLimit = %d, want 1 MiB", got)
	}
	data, err := fs.ReadFile(ctx, "big.bin", 4<<20)
	if err != nil || !bytes.Equal(data, content) {
		t.Fatalf("first read len=%d err=%v", len(data), err)
	}
	base := fake.keyRequestCount(key)
	data, err = fs.ReadFile(ctx, "big.bin", 4<<20)
	if err != nil || !bytes.Equal(data, content) {
		t.Fatalf("second read len=%d err=%v", len(data), err)
	}
	if delta := fake.keyRequestCount(key) - base; delta != 1 {
		t.Fatalf("2 MiB object over 1 MiB limit: second read made %d S3 requests, want 1 GET", delta)
	}
}

func TestS3InvalidatePrefixIsScoped(t *testing.T) {
	fake, srv := newFakeS3(t, "inv-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "inv-bucket", S3Prefix: "rmo",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fsA := newS3GameFS(svc, "inv-bucket", "rmo/a", "")
	fsB := newS3GameFS(svc, "inv-bucket", "rmo/b", "")
	ctx := context.Background()
	keyA, keyB := "rmo/a/file.bin", "rmo/b/file.bin"
	fake.put(keyA, []byte("game-a"))
	fake.put(keyB, []byte("game-b"))
	if data, err := fsA.ReadFile(ctx, "file.bin", 1024); err != nil || string(data) != "game-a" {
		t.Fatalf("read a: %q err=%v", data, err)
	}
	if data, err := fsB.ReadFile(ctx, "file.bin", 1024); err != nil || string(data) != "game-b" {
		t.Fatalf("read b: %q err=%v", data, err)
	}
	beforeA, beforeB := fake.keyRequestCount(keyA), fake.keyRequestCount(keyB)

	svc.invalidatePrefix("inv-bucket", "rmo/a")
	if data, err := fsB.ReadFile(ctx, "file.bin", 1024); err != nil || string(data) != "game-b" {
		t.Fatalf("cached read b: %q err=%v", data, err)
	}
	if got := fake.keyRequestCount(keyB); got != beforeB {
		t.Fatalf("invalidating rmo/a touched rmo/b cache: before=%d after=%d", beforeB, got)
	}
	if data, err := fsA.ReadFile(ctx, "file.bin", 1024); err != nil || string(data) != "game-a" {
		t.Fatalf("refetch a: %q err=%v", data, err)
	}
	if got := fake.keyRequestCount(keyA); got != beforeA+1 {
		t.Fatalf("invalidated game refetch requests=%d, want %d (directory LIST + GET)", got, beforeA+1)
	}
}

func seedS3Candidate(fake *fakeS3, prefix, title string, withIcon bool) {
	fake.put(prefix+"/package.json", []byte(`{"name":"s3game","version":"1.0.0"}`))
	fake.put(prefix+"/index.html", []byte(`<!doctype html><html><head></head><body><script src="js/rpg_core.js"></script></body></html>`))
	fake.put(prefix+"/js/rpg_core.js", []byte("window.RPGMAKER_NAME='MV';"))
	fake.put(prefix+"/data/System.json", []byte(fmt.Sprintf(`{"gameTitle":%q}`, title)))
	if withIcon {
		fake.put(prefix+"/icon/icon.png", []byte("\x89PNG\r\n\x1a\n"))
	}
}

func TestS3ScanParallelAndKeepsServingCache(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "scan-bucket")
	attachTestS3(t, env, srv, "scan-bucket", "games")
	seedS3Candidate(fake, "games/game1", "Game One", false)
	seedS3Candidate(fake, "games/game2", "Game Two", true)
	imgKey := "games/game1/img/a.png"
	fake.put(imgKey, []byte("cached-image"))
	gfs := newS3GameFS(env.app.s3, "scan-bucket", "games/game1", "")
	ctx := context.Background()
	if data, err := gfs.ReadFile(ctx, "img/a.png", 1<<20); err != nil || string(data) != "cached-image" {
		t.Fatalf("warm image cache: %q err=%v", data, err)
	}
	beforeImg := fake.keyRequestCount(imgKey)

	cands, err := env.app.ScanS3Games("")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 || cands[0].Name != "Game One" || cands[1].Name != "Game Two" ||
		cands[0].HasIcon || !cands[1].HasIcon {
		t.Fatalf("scan candidates = %+v", cands)
	}
	// The scan must not evict hot file caches for running games.
	if data, err := gfs.ReadFile(ctx, "img/a.png", 1<<20); err != nil || string(data) != "cached-image" {
		t.Fatalf("cached image after scan: %q err=%v", data, err)
	}
	if got := fake.keyRequestCount(imgKey); got != beforeImg {
		t.Fatalf("scan evicted serving cache: before=%d after=%d", beforeImg, got)
	}

	// Newly added files must still be discovered because scans clear negative lookups.
	fake.put("games/game1/icon/icon.png", []byte("\x89PNG\r\n\x1a\n"))
	cands, err = env.app.ScanS3Games("")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 || !cands[0].HasIcon || cands[0].IconPath != "icon/icon.png" {
		t.Fatalf("rescan candidates = %+v", cands)
	}
}

func TestS3OpenUsesCachedMetadata(t *testing.T) {
	fake, fs := newTestS3FS(t)
	ctx := context.Background()
	key := "rmo/cache/big.bin"
	content := bytes.Repeat([]byte("0123456789abcdef"), 8192)
	fake.put(key, content)

	if _, err := fs.Stat(ctx, "big.bin"); err != nil {
		t.Fatal(err)
	}
	base := fake.keyRequestCount(key)
	body, info, err := fs.Open(ctx, "big.bin", -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, readErr := io.ReadAll(body)
	body.Close()
	if readErr != nil || !bytes.Equal(got, content) || info.Size != int64(len(content)) {
		t.Fatalf("open content len=%d info=%+v err=%v", len(got), info, readErr)
	}
	if delta := fake.keyRequestCount(key) - base; delta != 1 {
		t.Fatalf("Open after Stat made %d S3 requests, want 1 (GET only)", delta)
	}
}

func TestS3ConcurrentStatAndReadCoalescing(t *testing.T) {
	fake, fs := newTestS3FS(t)
	ctx := context.Background()
	key := "rmo/cache/img/slow.png"
	content := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	fake.put(key, content)

	const n = 16
	errs := make(chan error, n)
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			info, err := fs.Stat(ctx, "img/slow.png")
			if err != nil {
				errs <- err
				return
			}
			if info.Size != int64(len(content)) {
				errs <- errors.New("unexpected size")
			}
		}()
	}
	close(barrier)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := fake.keyRequestCount(key); got != 1 {
		t.Fatalf("concurrent Stat requests=%d, want 1", got)
	}

	fs.svc.clearCaches()
	baseRequests := fake.keyRequestCount(key)
	errs = make(chan error, n)
	barrier = make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			data, err := fs.ReadFile(ctx, "img/slow.png", 1<<20)
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(data, content) {
				errs <- errors.New("content mismatch")
			}
		}()
	}
	close(barrier)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := fake.keyRequestCount(key) - baseRequests; got != 1 {
		t.Fatalf("concurrent ReadFile requests=%d, want 1 GET after parent directory listing", got)
	}
}

func TestS3RuntimeReadSeedsMetadataFromParentListing(t *testing.T) {
	fake, fs := newTestS3FS(t)
	ctx := context.Background()
	keyA, keyB := "rmo/cache/img/a.png", "rmo/cache/img/b.png"
	fake.put(keyA, []byte("image-a"))
	fake.put(keyB, []byte("image-b"))
	want := map[string]string{"img/a.png": "image-a", "img/b.png": "image-b"}
	for i, rel := range []string{"img/a.png", "img/b.png"} {
		data, info, err := fs.ReadFileForServing(ctx, rel, 1<<20)
		if err != nil || info.Size != int64(len(want[rel])) || string(data) != want[rel] {
			t.Fatalf("read #%d rel=%s info=%+v data=%q err=%v", i, rel, info, data, err)
		}
	}
	for _, key := range []string{keyA, keyB} {
		if heads := fake.keyMethodCount(key, http.MethodHead); heads != 0 {
			t.Fatalf("%s issued %d HEAD requests, want 0", key, heads)
		}
		if gets := fake.keyMethodCount(key, http.MethodGet); gets != 1 {
			t.Fatalf("%s issued %d GET requests, want 1", key, gets)
		}
	}
}

func TestS3ParallelRangePrefetchForLargeObjects(t *testing.T) {
	fake, srv := newFakeS3(t, "parallel-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "parallel-bucket", S3Prefix: "rmo/par",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 32, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fs := newS3GameFS(svc, "parallel-bucket", "rmo/par", "")
	ctx := context.Background()
	key := "rmo/par/video/big.bin"
	// 10 MiB > 8 MiB parallel threshold: 4 MiB + 4 MiB + 2 MiB chunks.
	content := make([]byte, 10<<20)
	for i := range content {
		content[i] = byte(i*31 + i>>8)
	}
	fake.put(key, content)
	readAll := func(off, length int64) []byte {
		t.Helper()
		rc, info, err := fs.Open(ctx, "video/big.bin", off, length)
		if err != nil {
			t.Fatalf("open off=%d len=%d: %v", off, length, err)
		}
		data, err := io.ReadAll(rc)
		closeErr := rc.Close()
		if err != nil || closeErr != nil || info.Size != int64(len(content)) {
			t.Fatalf("read off=%d len=%d info=%+v err=%v close=%v", off, length, info, err, closeErr)
		}
		return data
	}
	if got := readAll(-1, -1); !bytes.Equal(got, content) {
		t.Fatalf("parallel full read mismatch len=%d", len(got))
	}
	wantGets := (len(content) + s3ParallelRangeChunkSize - 1) / s3ParallelRangeChunkSize
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != wantGets {
		t.Fatalf("cold full read issued %d GETs, want %d parallel range chunks", gets, wantGets)
	}
	// The parallel fetch populated complete 1 MiB blocks, so a second full or
	// partial range read is served entirely from cache.
	if got := readAll(-1, -1); !bytes.Equal(got, content) {
		t.Fatalf("cached full read mismatch")
	}
	part := readAll(1<<20, 2<<20)
	if !bytes.Equal(part, content[1<<20:3<<20]) {
		t.Fatalf("cached partial read mismatch len=%d", len(part))
	}
	if after := fake.keyMethodCount(key, http.MethodGet); after != wantGets {
		t.Fatalf("cached block reads hit S3: before=%d after=%d", wantGets, after)
	}
}

func TestS3OpenServingStreamsAndTeesSmallFiles(t *testing.T) {
	fake, srv := newFakeS3(t, "serve-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "serve-bucket", S3Prefix: "rmo/serve",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 16, S3CacheEntryMB: 8, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fs := newS3GameFS(svc, "serve-bucket", "rmo/serve", "")
	ctx := context.Background()
	key := "rmo/serve/audio/track.ogg"
	content := make([]byte, 2<<20)
	for i := range content {
		content[i] = byte(i*29 + i>>7)
	}
	fake.put(key, content)

	// Opening should be lazy: metadata is resolved without downloading bytes.
	rc, info, err := fs.OpenServing(ctx, "audio/track.ogg")
	if err != nil || info.Size != int64(len(content)) {
		t.Fatalf("OpenServing info=%+v err=%v", info, err)
	}
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 0 {
		t.Fatalf("OpenServing issued %d GETs before first Read, want 0", gets)
	}
	buf := make([]byte, 64<<10)
	n, err := io.ReadFull(rc, buf)
	if err != nil || n != len(buf) || !bytes.Equal(buf, content[:n]) {
		t.Fatalf("first read n=%d err=%v", n, err)
	}
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 1 {
		t.Fatalf("first read issued %d GETs, want 1", gets)
	}
	_ = rc.Close()
	if _, hit := svc.files.Get(fs.fileCacheKey("audio/track.ogg")); hit {
		t.Fatal("aborted partial stream should not be cached as a full file")
	}

	// A complete read tees the body into the shared cache.
	rc, _, err = fs.OpenServing(ctx, "audio/track.ogg")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	closeErr := rc.Close()
	if err != nil || closeErr != nil || !bytes.Equal(got, content) {
		t.Fatalf("full stream read len=%d err=%v close=%v", len(got), err, closeErr)
	}
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 2 {
		t.Fatalf("full stream issued %d total GETs, want 2", gets)
	}
	entry, hit := svc.files.Get(fs.fileCacheKey("audio/track.ogg"))
	if !hit || !bytes.Equal(entry.data, content) || entry.info.Size != int64(len(content)) {
		t.Fatalf("teed full file missing from cache hit=%v len=%d", hit, len(entry.data))
	}

	// Subsequent opens are served from memory with seek/range support.
	rc, _, err = fs.OpenServing(ctx, "audio/track.ogg")
	if err != nil {
		t.Fatal(err)
	}
	if pos, err := rc.Seek(1<<20, io.SeekStart); err != nil || pos != 1<<20 {
		t.Fatalf("seek pos=%d err=%v", pos, err)
	}
	part := make([]byte, 128<<10)
	if _, err := io.ReadFull(rc, part); err != nil || !bytes.Equal(part, content[1<<20:1<<20+len(part)]) {
		t.Fatalf("cached seek read mismatch err=%v", err)
	}
	_ = rc.Close()
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 2 {
		t.Fatalf("cached seek read hit S3: gets=%d want 2", gets)
	}
}

func TestS3MixedRangeCacheAndPrefetch(t *testing.T) {
	fake, srv := newFakeS3(t, "mixed-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "mixed-bucket", S3Prefix: "rmo/mix",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 32, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fs := newS3GameFS(svc, "mixed-bucket", "rmo/mix", "")
	ctx := context.Background()
	key := "rmo/mix/audio/mixed.bin"
	content := make([]byte, 10<<20)
	for i := range content {
		content[i] = byte(i*17 + i>>9)
	}
	fake.put(key, content)
	meta, err := fs.readMeta(ctx, "audio/mixed.bin")
	if err != nil {
		t.Fatal(err)
	}
	// Seed block 2 so a range covering blocks 1..3 is a mixed cache hit.
	block2Start := int64(2 * s3RangeBlockSize)
	svc.files.Put(s3BlockCacheKey("mixed-bucket", key, meta, block2Start),
		s3CachedFile{data: append([]byte(nil), content[block2Start:block2Start+s3RangeBlockSize]...)}, s3RangeBlockSize)
	readRange := func(start, length int64) []byte {
		t.Helper()
		rc, _, err := fs.Open(ctx, "audio/mixed.bin", start, length)
		if err != nil {
			t.Fatalf("open start=%d len=%d: %v", start, length, err)
		}
		data, err := io.ReadAll(rc)
		closeErr := rc.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("read start=%d len=%d: err=%v close=%v", start, length, err, closeErr)
		}
		return data
	}
	got := readRange(1<<20, 3<<20)
	if !bytes.Equal(got, content[1<<20:4<<20]) {
		t.Fatalf("mixed range data mismatch len=%d", len(got))
	}
	// Only the two missing blocks are fetched; the cached middle block is reused.
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 2 {
		t.Fatalf("mixed range issued %d GETs, want 2 missing blocks", gets)
	}
	// The fetched missing blocks are now cached too, so a repeat is fully local.
	got = readRange(1<<20, 3<<20)
	if !bytes.Equal(got, content[1<<20:4<<20]) {
		t.Fatalf("repeat mixed range data mismatch")
	}
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 2 {
		t.Fatalf("repeat mixed range hit S3: gets=%d want 2", gets)
	}
	// A cold non-aligned large range also prefetches aligned chunks and caches
	// complete blocks along its path.
	got = readRange(5<<20, 4<<20)
	if !bytes.Equal(got, content[5<<20:9<<20]) {
		t.Fatalf("cold non-aligned range data mismatch")
	}
	if gets := fake.keyMethodCount(key, http.MethodGet); gets != 4 {
		t.Fatalf("cold non-aligned range gets=%d, want 2 more (4 total)", gets)
	}
}

func TestS3LargeObjectRangeBlocksAreCached(t *testing.T) {
	fake, srv := newFakeS3(t, "block-bucket")
	cfg := Config{
		S3Endpoint: srv.URL, S3Region: "garage", S3Bucket: "block-bucket", S3Prefix: "rmo/block",
		S3AccessKey: "test-access", S3SecretKey: "test-secret", S3PathStyle: true,
		S3CacheMB: 16, S3CacheEntryMB: 1, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fs := newS3GameFS(svc, "block-bucket", "rmo/block", "")
	ctx := context.Background()
	key := "rmo/block/audio/theme.ogg"
	content := bytes.Repeat([]byte("0123456789abcdef"), 160000) // 2.5 MiB
	fake.put(key, content)
	readAll := func(off, length int64) []byte {
		t.Helper()
		rc, info, err := fs.Open(ctx, "audio/theme.ogg", off, length)
		if err != nil {
			t.Fatalf("open off=%d len=%d: %v", off, length, err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil || info.Size != int64(len(content)) {
			t.Fatalf("read off=%d len=%d info=%+v err=%v", off, length, info, err)
		}
		return data
	}
	if got := readAll(-1, -1); !bytes.Equal(got, content) {
		t.Fatalf("full read mismatch len=%d", len(got))
	}
	gets := fake.keyMethodCount(key, http.MethodGet)
	if gets != 1 {
		t.Fatalf("2.5 MiB cold full read issued %d GETs, want 1 streaming GET", gets)
	}
	if got := readAll(-1, -1); !bytes.Equal(got, content) {
		t.Fatalf("second full read mismatch")
	}
	if got := readAll(s3RangeBlockSize/2, s3RangeBlockSize); !bytes.Equal(got, content[s3RangeBlockSize/2:s3RangeBlockSize/2+s3RangeBlockSize]) {
		t.Fatalf("range read mismatch")
	}
	if after := fake.keyMethodCount(key, http.MethodGet); after != gets {
		t.Fatalf("cached block reads hit S3: before=%d after=%d", gets, after)
	}
}

func TestS3ListPopulatesMetadataCache(t *testing.T) {
	fake, fs := newTestS3FS(t)
	ctx := context.Background()
	key := "rmo/cache/js/app.js"
	content := []byte("console.log('listed');")
	fake.put(key, content)

	entries, err := fs.List(ctx, "js")
	if err != nil || len(entries) != 1 {
		t.Fatalf("List = %+v err=%v", entries, err)
	}
	if entries[0].Name != "app.js" || entries[0].Size != int64(len(content)) || entries[0].ETag == "" || entries[0].ModTime.IsZero() {
		t.Fatalf("listed entry missing metadata: %+v", entries[0])
	}
	// Stat and Open should reuse the listing metadata instead of issuing HEAD.
	info, err := fs.Stat(ctx, "js/app.js")
	if err != nil || info.Size != int64(len(content)) || info.ETag != entries[0].ETag {
		t.Fatalf("Stat after List = %+v err=%v", info, err)
	}
	rc, openInfo, err := fs.Open(ctx, "js/app.js", 0, -1)
	if err != nil || openInfo.Size != int64(len(content)) {
		t.Fatalf("Open after List = %+v err=%v", openInfo, err)
	}
	data, readErr := io.ReadAll(rc)
	_ = rc.Close()
	if readErr != nil || !bytes.Equal(data, content) {
		t.Fatalf("Open data = %q err=%v", data, readErr)
	}
	if got := fake.keyMethodCount(key, http.MethodHead); got != 0 {
		t.Fatalf("list+stat+open issued %d HEAD requests, want 0", got)
	}
	if got := fake.keyMethodCount(key, http.MethodGet); got != 1 {
		t.Fatalf("list+open issued %d GET requests, want 1", got)
	}
}

func TestAdminS3StatsIncludesManagedBackends(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	backend, fake := setupS3PrimaryBackendForTest(t, env)
	fake.put("rmo/Stats/js/app.js", []byte("console.log('managed');"))
	target, err := env.app.resolveS3Target(backend.ID)
	if err != nil {
		t.Fatal(err)
	}
	fs := newS3GameFS(target.svc, "cache-bucket", "rmo/Stats", "")
	ctx := context.Background()
	if _, err := fs.ReadFile(ctx, "js/app.js", 1<<20); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/s3/stats", nil, []*http.Cookie{env.cookie}, nil)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("stats status=%d", res.StatusCode)
	}
	var st S3Stats
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if len(st.Backends) != 1 {
		t.Fatalf("managed backends stats = %+v", st.Backends)
	}
	b := st.Backends[0]
	if b.BackendID != backend.ID || b.Kind != storageBackendKindS3 || b.Name != "S3 主存储" || b.S3 == nil || b.Remote != nil {
		t.Fatalf("backend stats entry = %+v", b)
	}
	if b.S3.Requests < 1 || b.S3.FileCache.Misses < 1 || b.S3.FileCache.Entries != 1 {
		t.Fatalf("managed S3 stats = %+v", b.S3)
	}
}
