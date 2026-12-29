package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestS3IntegrationGarage runs against a real S3-compatible service (Garage,
// SeaweedFS, MinIO, ...). It is enabled only when the RMO_TEST_S3_* environment
// variables are set and always works under a unique test prefix that is cleaned
// up afterwards. The historical "Garage" name is kept for existing commands.
func TestS3IntegrationGarage(t *testing.T) {
	endpoint := strings.TrimSpace(os.Getenv("RMO_TEST_S3_ENDPOINT"))
	bucket := strings.TrimSpace(os.Getenv("RMO_TEST_S3_BUCKET"))
	accessKey := strings.TrimSpace(os.Getenv("RMO_TEST_S3_ACCESS_KEY"))
	secretKey := strings.TrimSpace(os.Getenv("RMO_TEST_S3_SECRET_KEY"))
	if endpoint == "" || bucket == "" || accessKey == "" || secretKey == "" {
		t.Skip("set RMO_TEST_S3_ENDPOINT, RMO_TEST_S3_BUCKET, RMO_TEST_S3_ACCESS_KEY and RMO_TEST_S3_SECRET_KEY to run S3 integration tests")
	}
	region := config.Env("RMO_TEST_S3_REGION", "garage")
	pathStyle := config.EnvBool("RMO_TEST_S3_PATH_STYLE", true)
	basePrefix := normalizeObjectPrefix(config.Env("RMO_TEST_S3_PREFIX", "rmo-test"))
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	testPrefix := normalizeObjectPrefix(basePrefix + "/it-" + strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + hex.EncodeToString(rnd[:]))

	env := newTestEnv(t)
	env.cfg.S3Endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	env.cfg.S3Region = region
	env.cfg.S3Bucket = bucket
	env.cfg.S3Prefix = testPrefix
	env.cfg.S3AccessKey = accessKey
	env.cfg.S3SecretKey = secretKey
	env.cfg.S3PathStyle = pathStyle
	env.app.cfg = env.cfg
	svc, err := newS3Service(env.cfg)
	if err != nil {
		t.Fatalf("create S3 client: %v", err)
	}
	env.app.s3 = svc

	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		objs, err := svc.ListAllObjects(ctx, bucket, testPrefix+"/")
		if err != nil {
			t.Logf("S3 integration cleanup list failed: %v", err)
			return
		}
		keys := make([]string, 0, len(objs))
		for _, obj := range objs {
			keys = append(keys, obj.Key)
		}
		if len(keys) == 0 {
			return
		}
		if err := svc.DeleteObjects(ctx, bucket, keys); err != nil {
			t.Logf("S3 integration cleanup delete failed: %v", err)
		} else {
			t.Logf("cleaned %d object(s) under %s/", len(keys), testPrefix)
		}
	}
	t.Cleanup(cleanup)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := svc.Check(ctx); err != nil {
		t.Fatalf("S3 connectivity/bucket permission check failed: %v", err)
	}

	// Low-level operations: path-style list, range read and multipart upload.
	small := []byte("hello garage object storage")
	big := bytes.Repeat([]byte("0123456789abcdef"), (8<<20)/16+128)
	if err := svc.Upload(ctx, bucket, testPrefix+"/probe/small.txt", bytes.NewReader(small), int64(len(small))); err != nil {
		t.Fatalf("upload small: %v", err)
	}
	if err := svc.Upload(ctx, bucket, testPrefix+"/probe/big.bin", bytes.NewReader(big), int64(len(big))); err != nil {
		t.Fatalf("multipart upload big: %v", err)
	}
	meta, err := svc.HeadObject(ctx, bucket, testPrefix+"/probe/big.bin")
	if err != nil || meta.Size != int64(len(big)) || meta.ETag == "" {
		t.Fatalf("head big: meta=%+v err=%v", meta, err)
	}
	body, err := svc.GetObject(ctx, bucket, testPrefix+"/probe/big.bin", 100, 16)
	if err != nil {
		t.Fatalf("range get: %v", err)
	}
	part, _ := io.ReadAll(body)
	body.Close()
	if !bytes.Equal(part, big[100:116]) {
		t.Fatalf("range get mismatch: %q", part)
	}
	entries, err := svc.ListDelimited(ctx, bucket, testPrefix+"/probe/")
	if err != nil || len(entries) != 2 || entries[0].Name != "big.bin" || entries[1].Name != "small.txt" {
		t.Fatalf("list delimited = %+v err=%v", entries, err)
	}

	// Missing objects map to the not-found error on S3-compatible backends.
	if _, err := svc.HeadObject(ctx, bucket, testPrefix+"/probe/missing.txt"); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("head missing err=%v, want not found", err)
	}
	if _, err := svc.GetObject(ctx, bucket, testPrefix+"/probe/missing.txt", -1, -1); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("get missing err=%v, want not found", err)
	}

	// Verify ListObjectsV2 continuation pagination and batched deletes above
	// 1000 objects (important for SeaweedFS and other S3-compatible stores).
	const bulkCount = 1005
	bulkPrefix := testPrefix + "/bulk/"
	for i := 0; i < bulkCount; i++ {
		key := bulkPrefix + fmt.Sprintf("%04d.txt", i)
		if err := svc.Upload(ctx, bucket, key, strings.NewReader("x"), 1); err != nil {
			t.Fatalf("upload bulk %d: %v", i, err)
		}
	}
	bulk, err := svc.ListAllObjects(ctx, bucket, bulkPrefix)
	if err != nil || len(bulk) != bulkCount {
		t.Fatalf("bulk ListAllObjects count=%d err=%v, want %d", len(bulk), err, bulkCount)
	}

	// Seed a synthetic MZ game and verify scan + registration + reads.
	seed := map[string]string{
		"package.json":       `{"name":"it-game","version":"1.2.3"}`,
		"index.html":         `<!doctype html><html><head><title>IT</title></head><body><script src="js/rmmz_core.js"></script></body></html>`,
		"js/rmmz_core.js":    "window.RPGMAKER_NAME='MZ';",
		"data/System.json":   `{"gameTitle":"Garage 测试"}`,
		"data/Actors.json":   `[null,{"name":"Tester"}]`,
		"icon/icon.png":      "\x89PNG\r\n\x1a\nit-icon",
		"img/pictures/a.png": "\x89PNG\r\n\x1a\nit-image",
	}
	gamePrefix := testPrefix + "/scan-game"
	for rel, content := range seed {
		if err := svc.Upload(ctx, bucket, gamePrefix+"/"+rel, strings.NewReader(content), int64(len(content))); err != nil {
			t.Fatalf("seed %s: %v", rel, err)
		}
	}
	cands, err := env.app.ScanS3Games("")
	if err != nil {
		t.Fatalf("scan S3 games: %v", err)
	}
	wantURL := canonicalS3Root(bucket, gamePrefix)
	found := false
	for _, c := range cands {
		if c.Path == wantURL {
			found = true
			if c.Engine != "mz" || c.Name != "Garage 测试" || !c.HasIcon || c.IconPath != "icon/icon.png" || c.StorageKind != "s3" {
				t.Fatalf("unexpected S3 candidate: %+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("scan did not find %s: %+v", wantURL, cands)
	}
	s3Game, _, err := env.app.RegisterGame(wantURL)
	if err != nil {
		t.Fatalf("register S3 game: %v", err)
	}
	gfs, err := env.app.gameStorageFor(s3Game)
	if err != nil {
		t.Fatalf("game storage: %v", err)
	}
	data, err := gfs.ReadFile(context.Background(), "index.html", 1<<20)
	if err != nil || !strings.Contains(string(data), "rmmz_core.js") {
		t.Fatalf("read index from S3 game: %q err=%v", data, err)
	}

	// Upload the local fixture to the configured S3 backend and switch it.
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	idPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID)
	res := env.request(http.MethodPost, "localhost", idPath+"/upload-s3", nil, cookie, jsonHeaders())
	if res.StatusCode != 202 {
		t.Fatalf("start upload to Garage status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	deadline := time.Now().Add(120 * time.Second)
	var job S3UploadProgress
	for {
		j, ok := env.app.getUploadJob(env.game.ID)
		if !ok {
			t.Fatal("upload job missing")
		}
		job = j
		if j.Status == "done" || j.Status == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Garage upload timed out: %+v", j)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if job.Status != "done" {
		t.Fatalf("Garage upload job failed: %+v", job)
	}
	g, _ := env.store.GetGame(env.game.ID)
	if g.StorageKind != "s3" || g.RootPath != job.TargetURL || g.S3Prefix != testPrefix+"/"+g.Key {
		t.Fatalf("game not switched after Garage upload: %+v job=%+v", g, job)
	}
	_, rt := env.launchRuntime()
	host := g.Key + ".localhost"
	res = env.request(http.MethodGet, host, "/", nil, []*http.Cookie{rt}, nil)
	if html := readBody(t, res); res.StatusCode != 200 || !strings.Contains(html, "/_rmo/boot.js?v=") {
		t.Fatalf("serve index from real Garage status=%d body=%s", res.StatusCode, html)
	}
	res = env.request(http.MethodGet, host, "/js/plugin.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 || readBody(t, res) != "console.log('plugin');" {
		t.Fatalf("serve asset from real Garage status=%d", res.StatusCode)
	}
	if entries, err := os.ReadDir(filepath.Join(env.gameDir, "www")); err != nil || len(entries) == 0 {
		t.Fatalf("local game directory changed after Garage upload: %v", err)
	}
}
