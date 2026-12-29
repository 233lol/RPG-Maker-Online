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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type s3IOFixture struct {
	cfg        Config
	svc        *s3Service
	fx         benchFixture
	prefix     string
	hugeRel    string
	hugeSize   int64
	totalBytes int64
	packStore  []byte
	packAuto   []byte
	dirPrefix  string
	packKey    string
	storeKey   string
}

func s3IOSetup(tb testing.TB) s3IOFixture {
	tb.Helper()
	endpoint := strings.TrimSpace(config.Env("RMO_TEST_S3_ENDPOINT", ""))
	bucket := strings.TrimSpace(config.Env("RMO_TEST_S3_BUCKET", ""))
	access := strings.TrimSpace(config.Env("RMO_TEST_S3_ACCESS_KEY", ""))
	secret := strings.TrimSpace(config.Env("RMO_TEST_S3_SECRET_KEY", ""))
	if endpoint == "" || bucket == "" || access == "" || secret == "" {
		tb.Skip("set RMO_TEST_S3_ENDPOINT/BUCKET/ACCESS_KEY/SECRET_KEY to run S3 I/O benchmarks")
	}
	cfg := Config{
		S3Endpoint: strings.TrimRight(endpoint, "/"), S3Region: config.Env("RMO_TEST_S3_REGION", "garage"),
		S3Bucket: bucket, S3AccessKey: access, S3SecretKey: secret,
		S3PathStyle: config.EnvBool("RMO_TEST_S3_PATH_STYLE", true),
		S3CacheMB:   128, S3CacheEntryMB: 8, S3CacheTTLMinutes: 5,
	}
	svc, err := newS3Service(cfg)
	if err != nil {
		tb.Fatalf("newS3Service: %v", err)
	}
	basePrefix := normalizeObjectPrefix(config.Env("RMO_TEST_S3_PREFIX", "rmo-io-bench"))
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	prefix := normalizeObjectPrefix(basePrefix + "/io-" + strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + hex.EncodeToString(rnd[:]))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := svc.Check(ctx); err != nil {
		tb.Skipf("S3 connectivity check failed: %v", err)
	}
	tb.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cleanupCancel()
		objs, err := svc.ListAllObjects(cleanupCtx, bucket, prefix+"/")
		if err != nil {
			tb.Logf("S3 IO cleanup list failed: %v", err)
			return
		}
		keys := make([]string, 0, len(objs))
		for _, obj := range objs {
			keys = append(keys, obj.Key)
		}
		if len(keys) > 0 {
			if err := svc.DeleteObjects(cleanupCtx, bucket, keys); err != nil {
				tb.Logf("S3 IO cleanup delete failed: %v", err)
			}
		}
	})

	fx := newBenchFixture(tb)
	hugeRel := "www/audio/bgm/huge.ogg"
	hugeData := benchDeterministicBytes(32<<20, 12345)
	p := filepath.Join(fx.dir, filepath.FromSlash(hugeRel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(p, hugeData, 0o644); err != nil {
		tb.Fatal(err)
	}
	fx.files[hugeRel] = hugeData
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
	}
	var total int64
	for _, data := range fx.files {
		total += int64(len(data))
	}

	ioDir := benchTempDir(tb, "s3-io")
	packStorePath := filepath.Join(ioDir, "io-store.rmopk")
	if _, err := PackToFile(ctx, fx.dir, packStorePath, packBuildOptions{Write: packWriteOptions{Compress: "none"}, Force: true}); err != nil {
		tb.Fatalf("PackToFile store: %v", err)
	}
	packAutoPath := filepath.Join(ioDir, "io-auto.rmopk")
	if _, err := PackToFile(ctx, fx.dir, packAutoPath, packBuildOptions{Write: packWriteOptions{Compress: "auto"}, Force: true}); err != nil {
		tb.Fatalf("PackToFile auto: %v", err)
	}
	packStore, err := os.ReadFile(packStorePath)
	if err != nil {
		tb.Fatal(err)
	}
	packAuto, err := os.ReadFile(packAutoPath)
	if err != nil {
		tb.Fatal(err)
	}

	dirPrefix := prefix + "/read-dir"
	packKey := prefix + "/read-auto.rmopk"
	storeKey := prefix + "/read-store.rmopk"
	// Seed the read-throughput objects once (setup time is not measured).
	if err := uploadS3Files(ctx, svc, cfg.S3Bucket, dirPrefix, fx.files, 8); err != nil {
		tb.Fatalf("seed directory objects: %v", err)
	}
	if err := svc.Upload(ctx, cfg.S3Bucket, packKey, bytes.NewReader(packAuto), int64(len(packAuto))); err != nil {
		tb.Fatalf("seed auto pack: %v", err)
	}
	if err := svc.Upload(ctx, cfg.S3Bucket, storeKey, bytes.NewReader(packStore), int64(len(packStore))); err != nil {
		tb.Fatalf("seed store pack: %v", err)
	}
	tb.Logf("S3 IO bench endpoint=%s bucket=%s prefix=%s files=%d original_bytes=%d pack_auto=%d pack_store=%d",
		cfg.S3Endpoint, cfg.S3Bucket, prefix, len(fx.files), total, len(packAuto), len(packStore))
	return s3IOFixture{
		cfg: cfg, svc: svc, fx: fx, prefix: prefix, hugeRel: hugeRel, hugeSize: int64(len(hugeData)),
		totalBytes: total, packStore: packStore, packAuto: packAuto,
		dirPrefix: dirPrefix, packKey: packKey, storeKey: storeKey,
	}
}

func uploadS3Files(ctx context.Context, svc *s3Service, bucket, prefix string, files map[string][]byte, workers int) error {
	if workers < 1 {
		workers = 1
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan string)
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
			for rel := range jobs {
				data := files[rel]
				if err := svc.Upload(cctx, bucket, prefix+"/"+rel, bytes.NewReader(data), int64(len(data))); err != nil {
					setErr(fmt.Errorf("upload %s: %w", rel, err))
					return
				}
			}
		}()
	}
send:
	for rel := range files {
		select {
		case <-cctx.Done():
			break send
		case jobs <- rel:
		}
	}
	close(jobs)
	wg.Wait()
	return firstErr
}

// BenchmarkS3PackIO measures S3 write/read I/O throughput for the same game
// stored as a directory prefix (many objects) vs a single .rmopk object.
func BenchmarkS3PackIO(b *testing.B) {
	s := s3IOSetup(b)
	ctx := context.Background()
	bucket := s.cfg.S3Bucket
	svc := s.svc

	b.Run("Upload/Directory8Workers", func(b *testing.B) {
		b.SetBytes(s.totalBytes)
		r0 := svc.metrics.requests.Load()
		for i := 0; i < b.N; i++ {
			prefix := s.prefix + "/up-dir"
			if err := uploadS3Files(ctx, svc, bucket, prefix, s.fx.files, 8); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(svc.metrics.requests.Load()-r0)/float64(b.N), "s3_req/op")
	})
	b.Run("Upload/PackStoreSingleObject", func(b *testing.B) {
		b.SetBytes(int64(len(s.packStore)))
		r0 := svc.metrics.requests.Load()
		for i := 0; i < b.N; i++ {
			if err := svc.Upload(ctx, bucket, s.prefix+"/up-pack-store.rmopk", bytes.NewReader(s.packStore), int64(len(s.packStore))); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(svc.metrics.requests.Load()-r0)/float64(b.N), "s3_req/op")
	})
	b.Run("Upload/PackZstdAutoSingleObject", func(b *testing.B) {
		b.SetBytes(int64(len(s.packAuto)))
		r0 := svc.metrics.requests.Load()
		for i := 0; i < b.N; i++ {
			if err := svc.Upload(ctx, bucket, s.prefix+"/up-pack-auto.rmopk", bytes.NewReader(s.packAuto), int64(len(s.packAuto))); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(svc.metrics.requests.Load()-r0)/float64(b.N), "s3_req/op")
	})

	dirFS := newS3GameFS(svc, bucket, s.dirPrefix, "www")
	packCache := newPackRuntimeCache(s.cfg)
	packFS := newPackGameFS(newS3PackSource(svc, bucket, s.packKey), packCache, "www", s.cfg.S3CacheEntryLimit())
	storeCache := newPackRuntimeCache(s.cfg)
	storeFS := newPackGameFS(newS3PackSource(svc, bucket, s.storeKey), storeCache, "www", s.cfg.S3CacheEntryLimit())
	resetAll := func() {
		svc.clearCaches()
		packCache.clear()
		storeCache.clear()
	}
	openCopy := func(b *testing.B, gfs gameFS, rel string, want int64) {
		rc, _, err := gfs.Open(ctx, rel, -1, -1)
		if err != nil {
			b.Fatalf("Open(%s): %v", rel, err)
		}
		n, err := io.Copy(io.Discard, rc)
		closeErr := rc.Close()
		if err != nil || closeErr != nil || n != want {
			b.Fatalf("read %s: n=%d want=%d err=%v close=%v", rel, n, want, err, closeErr)
		}
	}
	type readBackend struct {
		name string
		fs   gameFS
		warm func(rel string)
	}
	readBackends := []readBackend{
		{name: "Directory", fs: dirFS, warm: func(rel string) { _, _ = dirFS.Stat(ctx, rel) }},
		{name: "PackZstdAuto", fs: packFS, warm: func(rel string) { _, _ = packFS.Stat(ctx, rel) }},
		{name: "PackStore", fs: storeFS, warm: func(rel string) { _, _ = storeFS.Stat(ctx, rel) }},
	}
	for _, be := range readBackends {
		be := be
		b.Run("Read/"+be.name+"/Huge32MiBFull", func(b *testing.B) {
			resetAll()
			be.warm(s.hugeRel)
			b.ResetTimer()
			b.SetBytes(s.hugeSize)
			r0 := svc.metrics.requests.Load()
			for i := 0; i < b.N; i++ {
				openCopy(b, be.fs, s.hugeRel, s.hugeSize)
			}
			b.ReportMetric(float64(svc.metrics.requests.Load()-r0)/float64(b.N), "s3_req/op")
		})
		b.Run("Read/"+be.name+"/AllFilesCold", func(b *testing.B) {
			b.SetBytes(s.totalBytes)
			r0 := svc.metrics.requests.Load()
			for i := 0; i < b.N; i++ {
				resetAll()
				jobs := make(chan string)
				errCh := make(chan error, len(s.fx.files))
				var wg sync.WaitGroup
				for w := 0; w < 8; w++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for rel := range jobs {
							data, err := be.fs.ReadFile(ctx, rel, 64<<20)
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
				for rel := range s.fx.files {
					jobs <- rel
				}
				close(jobs)
				wg.Wait()
				close(errCh)
				for err := range errCh {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(svc.metrics.requests.Load()-r0)/float64(b.N), "s3_req/op")
		})
	}
}
