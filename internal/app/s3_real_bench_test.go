package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Real-game-scale S3 benchmarks. They reuse the deterministic ~560 MiB /
// 3,054-file fixture and the prebuilt .rmopk/.tar artifacts from
// game_pack_real_bench_test.go, upload the same game as a directory prefix
// (many objects), a single .tar object and single .rmopk objects (store +
// zstd auto), then compare cold start, full reads and random reads against a
// real S3-compatible service selected by RMO_TEST_S3_*.
//
// Everything lives under a unique prefix and is deleted afterwards. The tests
// are skipped when RMO_TEST_S3_ENDPOINT/BUCKET/ACCESS_KEY/SECRET_KEY are unset.

type s3RealBenchEnv struct {
	cfg          Config
	svc          *s3Service
	fx           realBenchFixture
	art          realBenchArtifacts
	prefix       string
	dirPrefix    string
	tarKey       string
	packStoreKey string
	packAutoKey  string
}

func s3RealBenchSetup(tb testing.TB, seed bool) s3RealBenchEnv {
	tb.Helper()
	endpoint := strings.TrimSpace(config.Env("RMO_TEST_S3_ENDPOINT", ""))
	bucket := strings.TrimSpace(config.Env("RMO_TEST_S3_BUCKET", ""))
	access := strings.TrimSpace(config.Env("RMO_TEST_S3_ACCESS_KEY", ""))
	secret := strings.TrimSpace(config.Env("RMO_TEST_S3_SECRET_KEY", ""))
	if endpoint == "" || bucket == "" || access == "" || secret == "" {
		tb.Skip("set RMO_TEST_S3_ENDPOINT/BUCKET/ACCESS_KEY/SECRET_KEY to run S3 real-game benchmarks")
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
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		tb.Fatalf("newS3Service: %v", err)
	}
	basePrefix := normalizeObjectPrefix(config.Env("RMO_TEST_S3_PREFIX", "rmo-real-bench"))
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	prefix := normalizeObjectPrefix(basePrefix + "/real-" + strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + hex.EncodeToString(rnd[:]))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := svc.Check(ctx); err != nil {
		tb.Skipf("S3 connectivity check failed: %v", err)
	}
	tb.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cleanupCancel()
		objs, err := svc.ListAllObjects(cleanupCtx, bucket, prefix+"/")
		if err != nil {
			tb.Logf("S3 real benchmark cleanup list failed: %v", err)
			return
		}
		keys := make([]string, 0, len(objs))
		for _, obj := range objs {
			keys = append(keys, obj.Key)
		}
		if len(keys) > 0 {
			if err := svc.DeleteObjects(cleanupCtx, bucket, keys); err != nil {
				tb.Logf("S3 real benchmark cleanup delete failed: %v", err)
			}
		}
	})

	fx := ensureRealBenchFixture(tb)
	art := ensureRealBenchArtifacts(tb, fx)
	env := s3RealBenchEnv{
		cfg: cfg, svc: svc, fx: fx, art: art, prefix: prefix,
		dirPrefix: prefix + "/dir", tarKey: prefix + "/game.tar",
		packStoreKey: prefix + "/game-store.rmopk", packAutoKey: prefix + "/game-auto.rmopk",
	}
	tb.Logf("S3 real game bench endpoint=%s bucket=%s prefix=%s files=%d original_bytes=%d small_files=%d tar_bytes=%d pack_store_bytes=%d pack_auto_bytes=%d",
		cfg.S3Endpoint, bucket, prefix, len(fx.entries), fx.totalBytes, len(fx.smallEntries),
		art.tarSize, art.packStoreSize, art.packAutoSize)

	if seed {
		seedCtx, seedCancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer seedCancel()
		start := time.Now()
		if err := uploadRealDirS3(seedCtx, svc, bucket, env.dirPrefix, fx, 8); err != nil {
			tb.Fatalf("seed directory objects: %v", err)
		}
		tb.Logf("seeded %d directory objects in %v", len(fx.entries), time.Since(start))
		stepStart := time.Now()
		if err := uploadS3File(seedCtx, svc, bucket, env.tarKey, art.tarPath, art.tarSize); err != nil {
			tb.Fatalf("seed tar object: %v", err)
		}
		tb.Logf("seeded tar object (%.1f MiB) in %v", float64(art.tarSize)/(1<<20), time.Since(stepStart))
		stepStart = time.Now()
		if err := uploadS3File(seedCtx, svc, bucket, env.packStoreKey, art.packStorePath, art.packStoreSize); err != nil {
			tb.Fatalf("seed store pack object: %v", err)
		}
		tb.Logf("seeded store pack object (%.1f MiB) in %v", float64(art.packStoreSize)/(1<<20), time.Since(stepStart))
		stepStart = time.Now()
		if err := uploadS3File(seedCtx, svc, bucket, env.packAutoKey, art.packAutoPath, art.packAutoSize); err != nil {
			tb.Fatalf("seed auto pack object: %v", err)
		}
		tb.Logf("seeded auto pack object (%.1f MiB) in %v", float64(art.packAutoSize)/(1<<20), time.Since(stepStart))
		tb.Logf("seeded S3 real game objects in %v", time.Since(start))
		// Warm the S3 backend's own page cache so the read benchmarks compare
		// RMO's storage layer (app cache resets) rather than upload-order disk
		// cache bias between the ~560 MiB copies.
		warmStart := time.Now()
		if err := warmRealDirS3(seedCtx, svc, bucket, env.dirPrefix, fx, 8); err != nil {
			tb.Fatalf("warm directory objects: %v", err)
		}
		for _, key := range []string{env.tarKey, env.packStoreKey, env.packAutoKey} {
			if err := warmS3Object(seedCtx, svc, bucket, key); err != nil {
				tb.Fatalf("warm %s: %v", key, err)
			}
		}
		tb.Logf("warmed S3 backend page cache for all backends in %v", time.Since(warmStart))
	}
	return env
}

func warmS3Object(ctx context.Context, svc *s3Service, bucket, key string) error {
	body, err := svc.GetObject(ctx, bucket, key, -1, -1)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(io.Discard, body)
	closeErr := body.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func warmRealDirS3(ctx context.Context, svc *s3Service, bucket, prefix string, fx realBenchFixture, workers int) error {
	if workers < 1 {
		workers = 1
	}
	jobs := make(chan string)
	var wg sync.WaitGroup
	errCh := make(chan error, len(fx.entries))
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for key := range jobs {
				body, err := svc.GetObject(ctx, bucket, key, -1, -1)
				if err != nil {
					errCh <- fmt.Errorf("get %s: %w", key, err)
					continue
				}
				_, copyErr := io.Copy(io.Discard, body)
				closeErr := body.Close()
				if copyErr != nil {
					errCh <- fmt.Errorf("read %s: %w", key, copyErr)
				} else if closeErr != nil {
					errCh <- fmt.Errorf("close %s: %w", key, closeErr)
				}
			}
		}()
	}
	for _, e := range fx.entries {
		jobs <- prefix + "/" + e.rel
	}
	close(jobs)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		return err
	}
	return nil
}

func uploadS3File(ctx context.Context, svc *s3Service, bucket, key, path string, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return svc.Upload(ctx, bucket, key, f, size)
}

func uploadRealDirS3(ctx context.Context, svc *s3Service, bucket, prefix string, fx realBenchFixture, workers int) error {
	if workers < 1 {
		workers = 1
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan realBenchEntry)
	var wg sync.WaitGroup
	var firstErr error
	var mu sync.Mutex
	setErr := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range jobs {
				f, err := os.Open(filepath.Join(fx.dir, filepath.FromSlash(e.rel)))
				if err != nil {
					setErr(fmt.Errorf("open %s: %w", e.rel, err))
					continue
				}
				err = svc.Upload(cctx, bucket, prefix+"/"+e.rel, f, e.size)
				_ = f.Close()
				if err != nil {
					setErr(fmt.Errorf("upload %s: %w", e.rel, err))
				}
			}
		}()
	}
send:
	for _, e := range fx.entries {
		select {
		case <-cctx.Done():
			break send
		case jobs <- e:
		}
	}
	close(jobs)
	wg.Wait()
	return firstErr
}

// BenchmarkS3RealGameUpload compares uploading the realistic game fixture to
// S3 as a directory prefix (8 concurrent workers) vs one .tar / .rmopk object.
// Run with -benchtime=1x to avoid transferring the full ~2.3 GiB dataset per
// iteration.
func BenchmarkS3RealGameUpload(b *testing.B) {
	s := s3RealBenchSetup(b, false)
	ctx := context.Background()
	bucket := s.cfg.S3Bucket
	svc := s.svc
	step := func(name string, size int64, op func() error) {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(size)
			r0 := svc.metrics.requests.Load()
			for i := 0; i < b.N; i++ {
				if err := op(); err != nil {
					b.Fatal(err)
				}
			}
			reqs := svc.metrics.requests.Load() - r0
			b.ReportMetric(float64(reqs)/float64(b.N), "s3_req/op")
		})
	}
	step("Upload/Directory8Workers", s.fx.totalBytes, func() error {
		return uploadRealDirS3(ctx, svc, bucket, s.dirPrefix, s.fx, 8)
	})
	step("Upload/TarSingleObject", s.art.tarSize, func() error {
		return uploadS3File(ctx, svc, bucket, s.tarKey, s.art.tarPath, s.art.tarSize)
	})
	step("Upload/PackStoreSingleObject", s.art.packStoreSize, func() error {
		return uploadS3File(ctx, svc, bucket, s.packStoreKey, s.art.packStorePath, s.art.packStoreSize)
	})
	step("Upload/PackZstdAutoSingleObject", s.art.packAutoSize, func() error {
		return uploadS3File(ctx, svc, bucket, s.packAutoKey, s.art.packAutoPath, s.art.packAutoSize)
	})
}

// BenchmarkS3RealGameRead compares the storage layer (no browser/manager HTTP
// overhead) for the realistic game stored as S3 directory objects, one .tar
// object, and one .rmopk object (store and zstd auto).
func BenchmarkS3RealGameRead(b *testing.B) {
	s := s3RealBenchSetup(b, true)
	ctx := context.Background()
	bucket := s.cfg.S3Bucket
	svc := s.svc
	fx := s.fx

	dirFS := newS3GameFS(svc, bucket, s.dirPrefix, "www")
	packStoreCache := newPackRuntimeCache(s.cfg)
	packStoreFS := newPackGameFS(newS3PackSource(svc, bucket, s.packStoreKey), packStoreCache, "www", s.cfg.S3CacheEntryLimit())
	packAutoCache := newPackRuntimeCache(s.cfg)
	packAutoFS := newPackGameFS(newS3PackSource(svc, bucket, s.packAutoKey), packAutoCache, "www", s.cfg.S3CacheEntryLimit())
	tarCache := newPackRuntimeCache(s.cfg)
	tarFS := newTarGameFS(newS3PackSource(svc, bucket, s.tarKey), tarCache, "www", s.cfg.S3CacheEntryLimit())

	resetAll := func() {
		svc.clearCaches()
		packStoreCache.clear()
		packAutoCache.clear()
		tarCache.clear()
	}
	type backend struct {
		name string
		fs   gameFS
	}
	backends := []backend{
		{name: "Directory", fs: dirFS},
		{name: "TarDirect", fs: tarFS},
		{name: "PackStore", fs: packStoreFS},
		{name: "PackZstdAuto", fs: packAutoFS},
	}
	reqs := func() int64 { return svc.metrics.requests.Load() }
	reportReqs := func(b *testing.B, delta int64) {
		if b.N < 1 {
			return
		}
		b.ReportMetric(float64(delta)/float64(b.N), "s3_req/op")
	}
	warm := func(b *testing.B, gfs gameFS, rel string) {
		b.Helper()
		if _, err := gfs.Stat(ctx, rel); err != nil {
			b.Fatalf("warm %s index via %s: %v", rel, gfs.Identity(), err)
		}
	}
	readAll := func(gfs gameFS, entries []realBenchEntry, workers int) error {
		if workers < 1 {
			workers = 1
		}
		jobs := make(chan realBenchEntry)
		var wg sync.WaitGroup
		errCh := make(chan error, len(entries))
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for e := range jobs {
					if err := realBenchReadRuntime(ctx, gfs, e); err != nil {
						errCh <- err
					}
				}
			}()
		}
		for _, e := range entries {
			jobs <- e
		}
		close(jobs)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			return err
		}
		return nil
	}
	// Warm helpers make the S3 server's own page cache hot for the data a
	// scenario reads, then clear only RMO's runtime caches. "Cold" below
	// refers to RMO app caches; this avoids upload-order/page-cache bias
	// between the four ~560 MiB copies on a local single-node S3 server.
	warmEntries := func(b *testing.B, gfs gameFS, entries []realBenchEntry) {
		b.Helper()
		resetAll()
		if err := readAll(gfs, entries, 8); err != nil {
			b.Fatalf("warm backend data via %s: %v", gfs.Identity(), err)
		}
		resetAll()
	}
	warmIndexScenario := func(b *testing.B, be backend) {
		b.Helper()
		resetAll()
		if be.name == "TarDirect" {
			// tar index scan reads headers across the whole object.
			if err := warmS3Object(ctx, svc, bucket, s.tarKey); err != nil {
				b.Fatalf("warm tar object: %v", err)
			}
		} else {
			if _, err := be.fs.Stat(ctx, fx.smallRel); err != nil {
				b.Fatalf("warm %s stat: %v", be.name, err)
			}
			if err := realBenchReadFile(ctx, be.fs, fx.smallRel, fx.smallSize); err != nil {
				b.Fatalf("warm %s small file: %v", be.name, err)
			}
		}
		resetAll()
	}
	warmHugeScenario := func(b *testing.B, gfs gameFS) {
		b.Helper()
		resetAll()
		if err := realBenchStreamFull(ctx, gfs, fx.hugeRel, fx.hugeSize); err != nil {
			b.Fatalf("warm huge file via %s: %v", gfs.Identity(), err)
		}
		resetAll()
	}

	b.Run("ColdStart", func(b *testing.B) {
		b.Run("StatIndex", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					warmIndexScenario(b, be)
					b.ReportAllocs()
					b.ResetTimer()
					r0 := reqs()
					for i := 0; i < b.N; i++ {
						resetAll()
						if _, err := be.fs.Stat(ctx, fx.smallRel); err != nil {
							b.Fatal(err)
						}
					}
					reportReqs(b, reqs()-r0)
				})
			}
		})
		b.Run("FirstSmallFile", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					warmIndexScenario(b, be)
					b.SetBytes(fx.smallSize)
					b.ReportAllocs()
					b.ResetTimer()
					r0 := reqs()
					for i := 0; i < b.N; i++ {
						resetAll()
						if err := realBenchReadFile(ctx, be.fs, fx.smallRel, fx.smallSize); err != nil {
							b.Fatal(err)
						}
					}
					reportReqs(b, reqs()-r0)
				})
			}
		})
	})

	b.Run("Sequential", func(b *testing.B) {
		b.Run("Huge256MiB", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					warmHugeScenario(b, be.fs)
					resetAll()
					warm(b, be.fs, fx.hugeRel)
					b.SetBytes(fx.hugeSize)
					b.ReportAllocs()
					b.ResetTimer()
					r0 := reqs()
					for i := 0; i < b.N; i++ {
						if err := realBenchStreamFull(ctx, be.fs, fx.hugeRel, fx.hugeSize); err != nil {
							b.Fatal(err)
						}
					}
					reportReqs(b, reqs()-r0)
				})
			}
		})
		b.Run("AllFilesCold", func(b *testing.B) {
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					warmEntries(b, be.fs, fx.entries)
					b.SetBytes(fx.totalBytes)
					b.ReportAllocs()
					b.ResetTimer()
					r0 := reqs()
					for i := 0; i < b.N; i++ {
						resetAll()
						if err := readAll(be.fs, fx.entries, 8); err != nil {
							b.Fatal(err)
						}
					}
					reportReqs(b, reqs()-r0)
					if b.Elapsed() > 0 {
						b.ReportMetric(float64(b.N*len(fx.entries))/b.Elapsed().Seconds(), "files/s")
					}
				})
			}
		})
	})

	b.Run("Random", func(b *testing.B) {
		b.Run("Range64KiB", func(b *testing.B) {
			const chunk = int64(64 << 10)
			offsets := realBenchOffsets(fx.hugeSize, chunk, 2048)
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					warmHugeScenario(b, be.fs)
					resetAll()
					warm(b, be.fs, fx.hugeRel)
					b.SetBytes(chunk)
					b.ReportAllocs()
					b.ResetTimer()
					r0 := reqs()
					for i := 0; i < b.N; i++ {
						off := offsets[i%len(offsets)]
						if err := realBenchRange(ctx, be.fs, fx.hugeRel, off, chunk, fx.hugeSize); err != nil {
							b.Fatal(err)
						}
					}
					reportReqs(b, reqs()-r0)
				})
			}
		})
		b.Run("SmallFiles128Cold", func(b *testing.B) {
			picks := realBenchSmallPicks(len(fx.smallEntries), 128)
			chosen := make([]realBenchEntry, len(picks))
			var chosenBytes int64
			for i, idx := range picks {
				chosen[i] = fx.smallEntries[idx]
				chosenBytes += chosen[i].size
			}
			for _, be := range backends {
				be := be
				b.Run(be.name, func(b *testing.B) {
					warmEntries(b, be.fs, chosen)
					b.SetBytes(chosenBytes)
					b.ReportAllocs()
					b.ResetTimer()
					r0 := reqs()
					for i := 0; i < b.N; i++ {
						resetAll()
						if err := readAll(be.fs, chosen, 8); err != nil {
							b.Fatal(err)
						}
					}
					reportReqs(b, reqs()-r0)
				})
			}
		})
	})
}
