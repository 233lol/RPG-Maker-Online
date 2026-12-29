package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waitPackJob(t *testing.T, env *testEnv, id int64) PackJob {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(id)+"/pack", nil, []*http.Cookie{env.cookie}, nil)
		var out struct {
			Job *PackJob `json:"job"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if out.Job != nil && out.Job.Status != "running" {
			return *out.Job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("pack job did not finish in time")
	return PackJob{}
}

func TestPackS3DirectoryGameToS3Pack(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "test-bucket")
	attachTestS3(t, env, srv, "test-bucket", "rmo/games")
	env.setupAndRegister()

	prefix := "rmo/games/s3dir"
	seed := map[string]string{
		"package.json":     `{"name":"s3dir","version":"1.1.0"}`,
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"S3 Dir Game"}`,
		"img/pic.png":      "\x89PNG\r\n\x1a\nfake",
	}
	for rel, content := range seed {
		fake.put(prefix+"/"+rel, []byte(content))
	}
	g, _, err := env.app.RegisterGame("s3://test-bucket/" + prefix)
	if err != nil {
		t.Fatal(err)
	}
	if g.StorageKind != storageKindS3() {
		t.Fatalf("registered kind = %q", g.StorageKind)
	}

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/pack", nil, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 202 {
		t.Fatalf("start pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var start struct {
		Job PackJob `json:"job"`
	}
	if err := json.NewDecoder(res.Body).Decode(&start); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !strings.HasPrefix(start.Job.OutputPath, "s3://test-bucket/") || !strings.HasSuffix(start.Job.OutputPath, ".rmopk") {
		t.Fatalf("unexpected target OutputPath: %q", start.Job.OutputPath)
	}
	job := waitPackJob(t, env, g.ID)
	if job.Status != "done" {
		t.Fatalf("pack job = %+v", job)
	}
	stored, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.StorageKind != storageKindPack() || !strings.HasPrefix(stored.RootPath, "s3://test-bucket/rmo/games/") || !strings.HasSuffix(stored.RootPath, ".rmopk") {
		t.Fatalf("stored game after convert: %+v", stored)
	}
	bucket, key, ok := parseS3Ref(stored.RootPath)
	if !ok || bucket != "test-bucket" {
		t.Fatalf("parse root = %q, %q, %v", bucket, key, ok)
	}
	data, ok := fake.get(key)
	if !ok || !strings.HasPrefix(string(data), packHeaderMagic) {
		t.Fatalf("uploaded pack object missing or invalid (ok=%v len=%d)", ok, len(data))
	}
	gfs, err := env.app.gameStorageFor(stored)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := gfs.ReadFile(context.Background(), "data/System.json", 0)
	if err != nil || !strings.Contains(string(raw), "S3 Dir Game") {
		t.Fatalf("pack content = %q, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(env.app.cfg.PackDirectory(), stored.Key+".rmopk")); !os.IsNotExist(err) {
		t.Fatalf("temporary local pack should be removed: %v", err)
	}
}

func TestPackS3ArchiveDirectWithoutLocalTemp(t *testing.T) {
	for _, kind := range []string{"tar", "zip"} {
		t.Run(kind, func(t *testing.T) {
			env := newTestEnv(t)
			fake, srv := newFakeS3(t, "test-bucket")
			attachTestS3(t, env, srv, "test-bucket", "rmo/games")
			env.setupAndRegister()
			env.app.cfg.S3ArchiveDirect = true

			key := "rmo/games/fixture." + kind
			archivePath := filepath.Join(t.TempDir(), "FixtureGame."+kind)
			if kind == "tar" {
				writeTarFromDir(t, env.gameDir, "Wrapper", archivePath)
			} else {
				writeZipFromDir(t, env.gameDir, "Wrapper", archivePath, false)
			}
			raw, err := os.ReadFile(archivePath)
			if err != nil {
				t.Fatal(err)
			}
			fake.put(key, raw)
			g, _, err := env.app.RegisterGame("s3://test-bucket/" + key)
			if err != nil {
				t.Fatalf("register S3 %s: %v", kind, err)
			}
			res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/pack", nil, []*http.Cookie{env.cookie},
				map[string]string{"Origin": "http://localhost"})
			if res.StatusCode != 202 {
				t.Fatalf("start pack status=%d body=%s", res.StatusCode, readBody(t, res))
			}
			res.Body.Close()
			job := waitPackJob(t, env, g.ID)
			if job.Status != "done" {
				t.Fatalf("pack job = %+v", job)
			}
			stored, err := env.store.GetGame(g.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.StorageKind != storageKindPack() || !strings.HasSuffix(stored.RootPath, ".rmopk") {
				t.Fatalf("stored game after convert: %+v", stored)
			}
			_, outKey, _ := parseS3Ref(stored.RootPath)
			if data, ok := fake.get(outKey); !ok || !strings.HasPrefix(string(data), packHeaderMagic) {
				t.Fatalf("uploaded pack object missing or invalid (ok=%v)", ok)
			}
			if _, ok := fake.get(key); !ok {
				t.Fatalf("source %s object should be kept", kind)
			}
			gfs, err := env.app.gameStorageFor(stored)
			if err != nil {
				t.Fatal(err)
			}
			data, err := gfs.ReadFile(context.Background(), "www/data/System.json", 0)
			if err != nil || !strings.Contains(string(data), "gameTitle") {
				t.Fatalf("read from converted pack = %q, %v", data, err)
			}
			for _, pat := range []string{".rmo-tar-*.src", ".rmo-archive-*"} {
				matches, _ := filepath.Glob(filepath.Join(env.app.cfg.PackDirectory(), pat))
				if len(matches) != 0 {
					t.Fatalf("direct S3 %s conversion left local source temps: %v", kind, matches)
				}
			}
		})
	}
}

func TestPackS3TarGameToS3Pack(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "test-bucket")
	attachTestS3(t, env, srv, "test-bucket", "rmo/games")
	env.setupAndRegister()

	tarPath := filepath.Join(t.TempDir(), "FixtureGame.tar")
	writeTarFromDir(t, env.gameDir, "Wrapper", tarPath)
	tarBytes, err := os.ReadFile(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	fake.put("rmo/games/fixture.tar", tarBytes)
	g, _, err := env.app.RegisterGame("s3://test-bucket/rmo/games/fixture.tar")
	if err != nil {
		t.Fatal(err)
	}
	if g.StorageKind != storageKindTar() {
		t.Fatalf("registered kind = %q", g.StorageKind)
	}
	getsBefore := fake.keyMethodCount("rmo/games/fixture.tar", "GET")

	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/pack", nil, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 202 {
		t.Fatalf("start pack status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	job := waitPackJob(t, env, g.ID)
	if job.Status != "done" {
		t.Fatalf("pack job = %+v", job)
	}
	// Streaming the tar sequentially downloads the object once instead of
	// issuing one range request per file.
	if got := fake.keyMethodCount("rmo/games/fixture.tar", "GET") - getsBefore; got > 1 {
		t.Fatalf("tar conversion issued %d GET requests; want one sequential download", got)
	}
	stored, err := env.store.GetGame(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.StorageKind != storageKindPack() || !strings.HasSuffix(stored.RootPath, ".rmopk") {
		t.Fatalf("stored game after convert: %+v", stored)
	}
	_, key, _ := parseS3Ref(stored.RootPath)
	if data, ok := fake.get(key); !ok || !strings.HasPrefix(string(data), packHeaderMagic) {
		t.Fatalf("uploaded pack object missing or invalid (ok=%v)", ok)
	}
	if _, ok := fake.get("rmo/games/fixture.tar"); !ok {
		t.Fatal("source tar object should be kept")
	}
	gfs, err := env.app.gameStorageFor(stored)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gfs.ReadFile(context.Background(), "www/data/System.json", 0); err != nil {
		t.Fatalf("read from converted pack: %v", err)
	}
}
