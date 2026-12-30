package app

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTarFromDir(t *testing.T, srcDir, wrapper, outPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	err = filepath.WalkDir(srcDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if wrapper != "" {
			name = wrapper + "/" + name
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = name
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		sf, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tw, sf)
		sf.Close()
		return copyErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTarDirectLocalScanRegisterServeRefreshConvert(t *testing.T) {
	env := newTestEnv(t)
	iconBytes := []byte("\x89PNG\r\n\x1a\ntar-icon")
	iconPath := filepath.Join(env.gameDir, "www", "icon", "icon.png")
	if err := os.MkdirAll(filepath.Dir(iconPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(iconPath, iconBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}

	tarDir := filepath.Join(filepath.Dir(env.gameDir), "tars")
	tarPath := filepath.Join(tarDir, "FixtureGame.tar")
	writeTarFromDir(t, env.gameDir, "Wrapper", tarPath)

	scanRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "local", "path": tarDir}), cookie, jsonHeaders())
	if scanRes.StatusCode != 200 {
		t.Fatalf("scan tar status=%d body=%s", scanRes.StatusCode, readBody(t, scanRes))
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(scanRes.Body).Decode(&scan)
	scanRes.Body.Close()
	if len(scan.Candidates) != 1 {
		t.Fatalf("tar scan candidates = %+v", scan.Candidates)
	}
	cand := scan.Candidates[0]
	if cand.StorageKind != "tar" || cand.Engine != "mv" || cand.WebRoot != "Wrapper/www" ||
		cand.Path != mustCanonical(t, tarPath) || !cand.HasIcon || cand.IconPath != "Wrapper/www/icon/icon.png" {
		t.Fatalf("unexpected tar candidate: %+v", cand)
	}

	regRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"paths": []string{cand.Path}}), cookie, jsonHeaders())
	if regRes.StatusCode != 200 {
		t.Fatalf("register tar status=%d body=%s", regRes.StatusCode, readBody(t, regRes))
	}
	var reg struct {
		Added []Game `json:"added"`
	}
	_ = json.NewDecoder(regRes.Body).Decode(&reg)
	regRes.Body.Close()
	if len(reg.Added) != 1 {
		t.Fatalf("registered tar games = %+v", reg)
	}
	tg := reg.Added[0]
	if tg.StorageKind != "tar" || tg.RootPath != cand.Path || tg.WebPrefix != "Wrapper/www" ||
		!strings.Contains(tg.WebRoot, "!/Wrapper/www") || tg.Version != "2.3.4" {
		t.Fatalf("registered tar game = %+v", tg)
	}

	detailRes := env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(tg.ID), nil, cookie, nil)
	var detail struct {
		Game       Game `json:"game"`
		RootExists bool `json:"root_exists"`
	}
	_ = json.NewDecoder(detailRes.Body).Decode(&detail)
	detailRes.Body.Close()
	if detailRes.StatusCode != 200 || !detail.RootExists || detail.Game.StorageKind != "tar" {
		t.Fatalf("tar detail status=%d detail=%+v", detailRes.StatusCode, detail)
	}
	checkRes := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(tg.ID)+"/check-storage", nil, cookie, nil)
	var chk StorageCheck
	_ = json.NewDecoder(checkRes.Body).Decode(&chk)
	checkRes.Body.Close()
	if !chk.OK || chk.StorageKind != "tar" {
		t.Fatalf("tar check-storage = %+v", chk)
	}

	// Icon comes from the wrapper path inside the tar.
	iconRes := env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(tg.ID)+"/icon", nil, cookie, nil)
	if iconRes.StatusCode != 200 || iconRes.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("tar icon status=%d ct=%q", iconRes.StatusCode, iconRes.Header.Get("Content-Type"))
	}
	if got, _ := io.ReadAll(iconRes.Body); !bytes.Equal(got, iconBytes) {
		t.Fatalf("tar icon bytes mismatch: %q", got)
	}
	iconRes.Body.Close()

	// Launch and serve files/ranges from the tar wrapper path.
	env.game = tg
	_, rt := env.launchRuntime()
	host := tg.Key + ".localhost"
	rc := []*http.Cookie{rt}
	resp := env.request(http.MethodGet, host, "/", nil, rc, nil)
	htmlBody := readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(htmlBody, "/_rmo/boot.js?v=") || !strings.Contains(htmlBody, "js/rpg_core.js") {
		t.Fatalf("tar injected index status=%d body=%s", resp.StatusCode, htmlBody)
	}
	resp = env.request(http.MethodGet, host, "/js/plugin.js", nil, rc, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("tar asset status=%d", resp.StatusCode)
	}
	resp = env.request(http.MethodGet, host, "/data/Actors.json", nil, rc, map[string]string{"Range": "bytes=0-10"})
	rangeBody := readBody(t, resp)
	if resp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(rangeBody, `[null,{"na`) {
		t.Fatalf("tar range status=%d body=%q", resp.StatusCode, rangeBody)
	}
	resp = env.request(http.MethodGet, host, "/save/file9.rpgsave", nil, rc, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("tar save path status=%d, want 404", resp.StatusCode)
	}

	// Refresh re-reads metadata from the tar.
	refreshRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(tg.ID)+"/refresh", nil, cookie, jsonHeaders())
	if refreshRes.StatusCode != 200 {
		t.Fatalf("refresh tar status=%d body=%s", refreshRes.StatusCode, readBody(t, refreshRes))
	}
	refreshRes.Body.Close()
	refreshed, _ := env.store.GetGame(tg.ID)
	if refreshed.StorageKind != "tar" || refreshed.WebPrefix != "Wrapper/www" || refreshed.Name != tg.Name {
		t.Fatalf("refreshed tar game = %+v", refreshed)
	}

	// Web conversion from direct tar to pack strips the wrapper and switches storage.
	packRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(tg.ID)+"/pack", nil, cookie, jsonHeaders())
	if packRes.StatusCode != 202 {
		t.Fatalf("tar->pack start status=%d body=%s", packRes.StatusCode, readBody(t, packRes))
	}
	packRes.Body.Close()
	var job PackJob
	deadline := time.Now().Add(15 * time.Second)
	for {
		poll := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(tg.ID)+"/pack", nil, cookie, nil)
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
			t.Fatal("tar->pack job timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.Status != "done" {
		t.Fatalf("tar->pack job = %+v", job)
	}
	converted, _ := env.store.GetGame(tg.ID)
	if converted.StorageKind != "pack" || converted.WebPrefix != "www" {
		t.Fatalf("converted tar game = %+v", converted)
	}
	env.game = converted
	_, rt2 := env.launchRuntime()
	resp = env.request(http.MethodGet, converted.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt2}, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("converted pack asset status=%d", resp.StatusCode)
	}
}

func TestTarDirectS3UploadScanRegisterServe(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	tarDir := filepath.Join(filepath.Dir(env.gameDir), "tars")
	tarPath := filepath.Join(tarDir, "FixtureGame.tar")
	writeTarFromDir(t, env.gameDir, "", tarPath)
	tarBytes, err := os.ReadFile(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	tg, _, err := env.app.RegisterGame(tarPath)
	if err != nil {
		t.Fatalf("register local tar: %v", err)
	}
	if tg.StorageKind != "tar" || tg.WebPrefix != "www" {
		t.Fatalf("local tar game = %+v", tg)
	}

	fake, srv := newFakeS3(t, "test-bucket")
	attachTestS3(t, env, srv, "test-bucket", "rmo/games")
	upRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(tg.ID)+"/upload-s3", nil, cookie, jsonHeaders())
	if upRes.StatusCode != 202 {
		t.Fatalf("tar upload start status=%d body=%s", upRes.StatusCode, readBody(t, upRes))
	}
	upRes.Body.Close()
	var job S3UploadProgress
	deadline := time.Now().Add(15 * time.Second)
	for {
		poll := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(tg.ID)+"/upload-s3", nil, cookie, nil)
		var wrap struct {
			Job *S3UploadProgress `json:"job"`
		}
		_ = json.NewDecoder(poll.Body).Decode(&wrap)
		poll.Body.Close()
		if wrap.Job != nil && wrap.Job.Status != "running" && wrap.Job.Status != "verifying" {
			job = *wrap.Job
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("tar upload timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.Status != "done" {
		t.Fatalf("tar upload job = %+v", job)
	}
	s3Tar, _ := env.store.GetGame(tg.ID)
	key := "rmo/games/" + tg.Key + ".tar"
	wantURL := "s3://test-bucket/" + key
	if s3Tar.StorageKind != "tar" || s3Tar.RootPath != wantURL || s3Tar.WebPrefix != "www" {
		t.Fatalf("S3 tar game = %+v", s3Tar)
	}
	if _, ok := fake.get(key); !ok {
		t.Fatalf("uploaded tar object %s missing", key)
	}
	env.game = s3Tar
	_, rt := env.launchRuntime()
	resp := env.request(http.MethodGet, s3Tar.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt}, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("S3 tar asset status=%d", resp.StatusCode)
	}
	resp = env.request(http.MethodGet, s3Tar.Key+".localhost", "/data/Actors.json", nil, []*http.Cookie{rt}, map[string]string{"Range": "bytes=5-12"})
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusPartialContent || !strings.Contains(`[null,{"name":"Alice"`, body) {
		t.Fatalf("S3 tar range status=%d body=%q", resp.StatusCode, body)
	}

	// S3 scan discovers .tar objects; direct s3://...tar registration works too.
	secondKey := "rmo/games/second.tar"
	fake.put(secondKey, tarBytes)
	scanRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "s3", "prefix": "rmo/games"}), cookie, jsonHeaders())
	if scanRes.StatusCode != 200 {
		t.Fatalf("S3 tar scan status=%d body=%s", scanRes.StatusCode, readBody(t, scanRes))
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(scanRes.Body).Decode(&scan)
	scanRes.Body.Close()
	foundTar := false
	for _, c := range scan.Candidates {
		if c.Path == wantURL && c.StorageKind == "tar" && c.Already {
			foundTar = true
		}
	}
	if !foundTar {
		t.Fatalf("S3 tar not found in scan: %+v", scan.Candidates)
	}
	secondURL := "s3://test-bucket/" + secondKey
	g2, cand2, err := env.app.RegisterGame(secondURL)
	if err != nil {
		t.Fatalf("direct S3 tar registration: %v", err)
	}
	if g2.StorageKind != "tar" || g2.RootPath != secondURL || cand2.StorageKind != "tar" {
		t.Fatalf("direct S3 tar game = %+v candidate=%+v", g2, cand2)
	}
	if dup, _, err := env.app.RegisterGame(secondURL); err != nil || dup.ID != g2.ID {
		t.Fatalf("re-register S3 tar = %+v err=%v", dup, err)
	}
}

func TestTarIndexCorruptAndRangeRead(t *testing.T) {
	base := t.TempDir()
	srcDir := filepath.Join(base, "Game")
	if err := os.MkdirAll(filepath.Join(srcDir, "www", "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "www", "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "www", "js", "rpg_core.js"), []byte("window.RPGMAKER_NAME='MV';"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "www", "中文.txt"), []byte(strings.Repeat("中文数据", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	tarPath := filepath.Join(base, "game.tar")
	writeTarFromDir(t, srcDir, "", tarPath)
	src := newLocalPackSource(tarPath)
	ctx := context.Background()
	gfs := newTarGameFS(src, newPackRuntimeCache(Config{}), "www", 0)
	data, err := gfs.ReadFile(ctx, "www/中文.txt", 1<<20)
	if err != nil || string(data) != strings.Repeat("中文数据", 100) {
		t.Fatalf("tar unicode read len=%d err=%v", len(data), err)
	}
	rc, _, err := gfs.Open(ctx, "www/中文.txt", 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	part, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(part) != string([]byte(strings.Repeat("中文数据", 100))[3:13]) {
		t.Fatalf("tar range = %q err=%v", part, err)
	}
	// A non-tar file must not be accepted as a direct tar game.
	bad := filepath.Join(base, "bad.tar")
	if err := os.WriteFile(bad, []byte(strings.Repeat("not a tar file", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTarIndex(ctx, newLocalPackSource(bad), nil); err == nil {
		t.Fatal("invalid tar was accepted")
	}
	// A tar with no regular files must not produce an empty valid index.
	var dirOnly bytes.Buffer
	dtw := tar.NewWriter(&dirOnly)
	if err := dtw.WriteHeader(&tar.Header{Name: "www/", Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
		t.Fatal(err)
	}
	if err := dtw.Close(); err != nil {
		t.Fatal(err)
	}
	emptyTar := filepath.Join(base, "dirs-only.tar")
	if err := os.WriteFile(emptyTar, dirOnly.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if idx, err := loadTarIndex(ctx, newLocalPackSource(emptyTar), nil); err == nil {
		t.Fatalf("empty tar index was accepted: %+v", idx)
	}
	if _, err := gfs.ReadFile(ctx, "www/missing.txt", 100); !errors.Is(err, errGameFileNotFound) {
		t.Fatalf("missing tar entry err=%v", err)
	}
}
