package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type s3BenchSetupResult struct {
	cfg          Config
	svc          *s3Service
	fx           benchFixture
	dirPrefix    string
	packKey      string
	packStoreKey string
	smallRel     string
	mediaRel     string
	smallFiles   []string
	batchBytes   int64
}

// s3BenchSetup uploads the same synthetic game twice to a real S3-compatible
// backend: once as a normal prefix (many objects) and once as a single .rmopk
// object. Everything lives under a unique prefix and is deleted afterwards.
func s3BenchSetup(tb testing.TB) s3BenchSetupResult {
	tb.Helper()
	endpoint := strings.TrimSpace(config.Env("RMO_TEST_S3_ENDPOINT", ""))
	bucket := strings.TrimSpace(config.Env("RMO_TEST_S3_BUCKET", ""))
	access := strings.TrimSpace(config.Env("RMO_TEST_S3_ACCESS_KEY", ""))
	secret := strings.TrimSpace(config.Env("RMO_TEST_S3_SECRET_KEY", ""))
	if endpoint == "" || bucket == "" || access == "" || secret == "" {
		tb.Skip("set RMO_TEST_S3_ENDPOINT/BUCKET/ACCESS_KEY/SECRET_KEY to run S3 pack benchmarks")
	}
	cfg := Config{
		S3Endpoint:        strings.TrimRight(endpoint, "/"),
		S3Region:          config.Env("RMO_TEST_S3_REGION", "garage"),
		S3Bucket:          bucket,
		S3AccessKey:       access,
		S3SecretKey:       secret,
		S3PathStyle:       config.EnvBool("RMO_TEST_S3_PATH_STYLE", true),
		S3CacheMB:         128,
		S3CacheEntryMB:    8,
		S3CacheTTLMinutes: 5,
		PackReadAheadKB:   config.EnvInt("RMO_TEST_PACK_READAHEAD_KB", 0),
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		tb.Fatalf("newS3Service: %v", err)
	}
	basePrefix := normalizeObjectPrefix(config.Env("RMO_TEST_S3_PREFIX", "rmo-bench"))
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	prefix := normalizeObjectPrefix(basePrefix + "/bench-" + strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + hex.EncodeToString(rnd[:]))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := svc.Check(ctx); err != nil {
		tb.Skipf("S3 connectivity check failed: %v", err)
	}
	tb.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cleanupCancel()
		objs, err := svc.ListAllObjects(cleanupCtx, bucket, prefix+"/")
		if err != nil {
			tb.Logf("S3 benchmark cleanup list failed: %v", err)
			return
		}
		keys := make([]string, 0, len(objs))
		for _, obj := range objs {
			keys = append(keys, obj.Key)
		}
		if len(keys) == 0 {
			return
		}
		if err := svc.DeleteObjects(cleanupCtx, bucket, keys); err != nil {
			tb.Logf("S3 benchmark cleanup delete failed: %v", err)
		}
	})

	fx := newBenchFixture(tb)
	smallFiles := make([]string, 0, 100)
	var batchBytes int64
	for i := 0; i < 100; i++ {
		rel := fmt.Sprintf("www/data/small/item-%03d.json", i)
		data := []byte(fmt.Sprintf(`{"index":%d,"label":"benchmark item %d","padding":"%s"}`, i, i, strings.Repeat("x", 400)))
		p := filepath.Join(fx.dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			tb.Fatal(err)
		}
		fx.files[rel] = data
		smallFiles = append(smallFiles, rel)
		batchBytes += int64(len(data))
	}
	sort.Strings(smallFiles)

	dirPrefix := prefix + "/dir"
	for rel, data := range fx.files {
		if err := svc.Upload(ctx, bucket, dirPrefix+"/"+rel, bytes.NewReader(data), int64(len(data))); err != nil {
			tb.Fatalf("upload directory object %s: %v", rel, err)
		}
	}
	packDir := benchTempDir(tb, "s3-pack")
	packPath := filepath.Join(packDir, "s3bench.rmopk")
	packRes, err := PackToFile(ctx, fx.dir, packPath, packBuildOptions{Write: packWriteOptions{Compress: "auto"}, Force: true})
	if err != nil {
		tb.Fatalf("PackToFile: %v", err)
	}
	packStorePath := filepath.Join(packDir, "s3bench-store.rmopk")
	if _, err := PackToFile(ctx, fx.dir, packStorePath, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		tb.Fatalf("PackToFile(store): %v", err)
	}
	packData, err := os.ReadFile(packPath)
	if err != nil {
		tb.Fatal(err)
	}
	packStoreData, err := os.ReadFile(packStorePath)
	if err != nil {
		tb.Fatal(err)
	}
	packKey := prefix + "/game.rmopk"
	if err := svc.Upload(ctx, bucket, packKey, bytes.NewReader(packData), int64(len(packData))); err != nil {
		tb.Fatalf("upload pack object: %v", err)
	}
	packStoreKey := prefix + "/game-store.rmopk"
	if err := svc.Upload(ctx, bucket, packStoreKey, bytes.NewReader(packStoreData), int64(len(packStoreData))); err != nil {
		tb.Fatalf("upload store pack object: %v", err)
	}
	tb.Logf("S3 bench backend=%s endpoint=%s bucket=%s prefix=%s files=%d pack_auto_bytes=%d pack_store_bytes=%d original_bytes=%d",
		config.Env("RMO_TEST_S3_PREFIX", "rmo-bench"), cfg.S3Endpoint, bucket, prefix, len(fx.files), len(packData), len(packStoreData), packRes.TotalBytes)
	return s3BenchSetupResult{
		cfg: cfg, svc: svc, fx: fx, dirPrefix: dirPrefix, packKey: packKey, packStoreKey: packStoreKey,
		smallRel: fx.smallRel, mediaRel: fx.mediaRel, smallFiles: smallFiles, batchBytes: batchBytes,
	}
}

// BenchmarkS3PackVsDirectory compares RMO's S3 directory backend and single
// object .rmopk backend against a real S3-compatible service selected by the
// RMO_TEST_S3_* environment variables. It measures the storage layer directly
// (not browser/manager HTTP overhead).
func BenchmarkS3PackVsDirectory(b *testing.B) {
	s := s3BenchSetup(b)
	ctx := context.Background()
	cfg := s.cfg
	bucket := cfg.S3Bucket

	packCache := newPackRuntimeCache(cfg)
	packStoreCache := newPackRuntimeCache(cfg)
	dirFS := newS3GameFS(s.svc, bucket, s.dirPrefix, "www")
	packFS := newPackGameFS(newS3PackSource(s.svc, bucket, s.packKey), packCache, "www", cfg.S3CacheEntryLimit())
	packStoreFS := newPackGameFS(newS3PackSource(s.svc, bucket, s.packStoreKey), packStoreCache, "www", cfg.S3CacheEntryLimit())
	smallLen := len(s.fx.files[s.smallRel])
	mediaLen := len(s.fx.files[s.mediaRel])

	resetAll := func() {
		s.svc.clearCaches()
		packCache.clear()
		packStoreCache.clear()
	}
	type backend struct {
		name string
		fs   gameFS
		warm func(rel string)
	}
	backends := []backend{
		{name: "Directory", fs: dirFS, warm: func(rel string) { _, _ = dirFS.Stat(ctx, rel) }},
		{name: "PackZstdAuto", fs: packFS, warm: func(rel string) { _, _ = packFS.Stat(ctx, rel) }},
		{name: "PackStore", fs: packStoreFS, warm: func(rel string) { _, _ = packStoreFS.Stat(ctx, rel) }},
	}
	reqs := func() int64 { return s.svc.metrics.requests.Load() }
	reportReqs := func(b *testing.B, delta int64, per int64) {
		if per < 1 {
			per = 1
		}
		b.ReportMetric(float64(delta)/float64(per), "s3_req/op")
	}
	readSmall := func(b *testing.B, gfs gameFS) {
		data, err := gfs.ReadFile(ctx, s.smallRel, 1<<20)
		if err != nil || len(data) != smallLen {
			b.Fatalf("ReadFile(small) len=%d err=%v", len(data), err)
		}
	}
	openRead := func(b *testing.B, gfs gameFS, rel string, off, length int64, want int64) {
		rc, _, err := gfs.Open(ctx, rel, off, length)
		if err != nil {
			b.Fatalf("Open(%s,%d,%d): %v", rel, off, length, err)
		}
		n, err := io.Copy(io.Discard, rc)
		closeErr := rc.Close()
		if err != nil || closeErr != nil || n != want {
			b.Fatalf("read %s: n=%d want=%d err=%v close=%v", rel, n, want, err, closeErr)
		}
	}
	readBatch := func(b *testing.B, gfs gameFS, workers int) {
		jobs := make(chan string)
		errCh := make(chan error, len(s.smallFiles))
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for rel := range jobs {
					data, err := gfs.ReadFile(ctx, rel, 1<<20)
					if err != nil {
						errCh <- fmt.Errorf("%s: %w", rel, err)
						continue
					}
					if len(data) == 0 {
						errCh <- fmt.Errorf("%s: empty", rel)
					}
				}
			}()
		}
		for _, rel := range s.smallFiles {
			jobs <- rel
		}
		close(jobs)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			b.Fatal(err)
		}
	}

	for _, be := range backends {
		be := be
		b.Run(be.name+"/SmallColdStart", func(b *testing.B) {
			b.ReportAllocs()
			r0 := reqs()
			for i := 0; i < b.N; i++ {
				resetAll()
				readSmall(b, be.fs)
			}
			reportReqs(b, reqs()-r0, int64(b.N))
		})
		b.Run(be.name+"/SmallWarmCache", func(b *testing.B) {
			resetAll()
			readSmall(b, be.fs)
			b.ResetTimer()
			b.ReportAllocs()
			r0 := reqs()
			for i := 0; i < b.N; i++ {
				readSmall(b, be.fs)
			}
			reportReqs(b, reqs()-r0, int64(b.N))
		})
		b.Run(be.name+"/SmallOpenWarmMeta", func(b *testing.B) {
			resetAll()
			be.warm(s.smallRel)
			b.ResetTimer()
			b.ReportAllocs()
			r0 := reqs()
			for i := 0; i < b.N; i++ {
				openRead(b, be.fs, s.smallRel, -1, -1, int64(smallLen))
			}
			reportReqs(b, reqs()-r0, int64(b.N))
		})
		b.Run(be.name+"/SmallBatch100Cold", func(b *testing.B) {
			b.SetBytes(s.batchBytes)
			r0 := reqs()
			for i := 0; i < b.N; i++ {
				resetAll()
				readBatch(b, be.fs, 16)
			}
			reportReqs(b, reqs()-r0, int64(b.N))
			if b.Elapsed() > 0 {
				b.ReportMetric(float64(b.N*len(s.smallFiles))/b.Elapsed().Seconds(), "files/s")
			}
		})
		b.Run(be.name+"/SmallBatch100Warm", func(b *testing.B) {
			resetAll()
			readBatch(b, be.fs, 16)
			b.ResetTimer()
			b.SetBytes(s.batchBytes)
			r0 := reqs()
			for i := 0; i < b.N; i++ {
				for _, rel := range s.smallFiles {
					data, err := be.fs.ReadFile(ctx, rel, 1<<20)
					if err != nil || len(data) == 0 {
						b.Fatalf("warm read %s: len=%d err=%v", rel, len(data), err)
					}
				}
			}
			reportReqs(b, reqs()-r0, int64(b.N))
			if b.Elapsed() > 0 {
				b.ReportMetric(float64(b.N*len(s.smallFiles))/b.Elapsed().Seconds(), "files/s")
			}
		})
		b.Run(be.name+"/Large4MiBOpen", func(b *testing.B) {
			resetAll()
			be.warm(s.mediaRel)
			b.ResetTimer()
			b.SetBytes(int64(mediaLen))
			r0 := reqs()
			for i := 0; i < b.N; i++ {
				openRead(b, be.fs, s.mediaRel, -1, -1, int64(mediaLen))
			}
			reportReqs(b, reqs()-r0, int64(b.N))
		})
		b.Run(be.name+"/LargeRange64K", func(b *testing.B) {
			resetAll()
			be.warm(s.mediaRel)
			const chunk = int64(64 << 10)
			offsets := []int64{int64(mediaLen) - chunk, 0, chunk * 7, chunk * 31, chunk * 13}
			b.ResetTimer()
			b.SetBytes(chunk)
			r0 := reqs()
			for i := 0; i < b.N; i++ {
				openRead(b, be.fs, s.mediaRel, offsets[i%len(offsets)], chunk, chunk)
			}
			reportReqs(b, reqs()-r0, int64(b.N))
		})
	}
}
