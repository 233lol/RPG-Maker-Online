package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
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

func writeZipFromDir(t *testing.T, srcDir, wrapper, outPath string, deflate bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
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
		h := &zip.FileHeader{Name: name, Method: zip.Store}
		if deflate {
			h.Method = zip.Deflate
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		sf, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, sf)
		sf.Close()
		return copyErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

const test7zFixtureBase64 = "N3q8ryccAAQVZ6ehMgEAAAAAAAAiAAAAAAAAALM5FH7gAG8AXl0AMhlKzWelqAGWYcvzeiJTC6J9VE1oEB8sf+EdcXFFihcccoETO5/3OnaGghM9WbAgfpKAufcygZwoZP++HgYbsdRS+W36AvpO9pS/e1ZoKIMceG2N5YG1A/qCUrqBIgAAAIEzB64P091PfUDAkNL/fWlNjCtvyQkOG37GAz9um+bdJ1KrSNzr0vlzRHZWaV73FUwpDh7ni7gZrMWFX26wYJ3xGykU0KTNBOP7o2OcKkN3glCC5H8Z+a17gpxydT0vgxIcmC8MXzDXR5TtwpYg+qg1QV9a1K6KHwHpcpmpKs+LIaEdX81Iu18+TWDq70Rh/Ev5P/uQV0XT89EhSX/bmWpuENoeE1LmorFZDyBxzVbL3qDE46oYVHJ9bVKOb1etr8I1MI4p3zAAAAAXBmYBCYDMAAcLAQABIwMBAQVdABAAAAyB1goB96sb4gAA"

func test7zFixture(t *testing.T) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(test7zFixtureBase64)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestZipDirectLocalScanRegisterServeRefreshConvert(t *testing.T) {
	env := newTestEnv(t)
	iconBytes := []byte("\x89PNG\r\n\x1a\nzip-icon")
	iconPath := filepath.Join(env.gameDir, "www", "icon", "icon.png")
	if err := os.MkdirAll(filepath.Dir(iconPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(iconPath, iconBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	// Add a larger file so the range serving path is exercised.
	big := strings.Repeat(`{"id":1,"text":"zip payload"}`, 4000)
	if err := os.WriteFile(filepath.Join(env.gameDir, "www", "data", "Big.json"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}

	zipDir := filepath.Join(filepath.Dir(env.gameDir), "zips")
	zipPath := filepath.Join(zipDir, "FixtureGame.zip")
	writeZipFromDir(t, env.gameDir, "Wrapper", zipPath, true)

	scanRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "local", "path": zipDir}), cookie, jsonHeaders())
	if scanRes.StatusCode != 200 {
		t.Fatalf("scan zip status=%d body=%s", scanRes.StatusCode, readBody(t, scanRes))
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(scanRes.Body).Decode(&scan)
	scanRes.Body.Close()
	if len(scan.Candidates) != 1 {
		t.Fatalf("zip scan candidates = %+v", scan.Candidates)
	}
	cand := scan.Candidates[0]
	if cand.StorageKind != "zip" || cand.Engine != "mv" || cand.WebRoot != "Wrapper/www" ||
		cand.Path != mustCanonical(t, zipPath) || !cand.HasIcon || cand.IconPath != "Wrapper/www/icon/icon.png" {
		t.Fatalf("unexpected zip candidate: %+v", cand)
	}

	regRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"paths": []string{cand.Path}}), cookie, jsonHeaders())
	if regRes.StatusCode != 200 {
		t.Fatalf("register zip status=%d body=%s", regRes.StatusCode, readBody(t, regRes))
	}
	var reg struct {
		Added []Game `json:"added"`
	}
	_ = json.NewDecoder(regRes.Body).Decode(&reg)
	regRes.Body.Close()
	if len(reg.Added) != 1 {
		t.Fatalf("registered zip games = %+v", reg)
	}
	zg := reg.Added[0]
	if zg.StorageKind != "zip" || zg.RootPath != cand.Path || zg.WebPrefix != "Wrapper/www" ||
		!strings.Contains(zg.WebRoot, "!/Wrapper/www") || zg.Version != "2.3.4" {
		t.Fatalf("registered zip game = %+v", zg)
	}

	detailRes := env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(zg.ID), nil, cookie, nil)
	var detail struct {
		Game       Game `json:"game"`
		RootExists bool `json:"root_exists"`
	}
	_ = json.NewDecoder(detailRes.Body).Decode(&detail)
	detailRes.Body.Close()
	if detailRes.StatusCode != 200 || !detail.RootExists || detail.Game.StorageKind != "zip" {
		t.Fatalf("zip detail status=%d detail=%+v", detailRes.StatusCode, detail)
	}
	checkRes := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(zg.ID)+"/check-storage", nil, cookie, nil)
	var chk StorageCheck
	_ = json.NewDecoder(checkRes.Body).Decode(&chk)
	checkRes.Body.Close()
	if !chk.OK || chk.StorageKind != "zip" {
		t.Fatalf("zip check-storage = %+v", chk)
	}

	iconRes := env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(zg.ID)+"/icon", nil, cookie, nil)
	if iconRes.StatusCode != 200 || iconRes.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("zip icon status=%d ct=%q", iconRes.StatusCode, iconRes.Header.Get("Content-Type"))
	}
	if got, _ := io.ReadAll(iconRes.Body); !bytes.Equal(got, iconBytes) {
		t.Fatalf("zip icon bytes mismatch: %q", got)
	}
	iconRes.Body.Close()

	env.game = zg
	_, rt := env.launchRuntime()
	host := zg.Key + ".localhost"
	rc := []*http.Cookie{rt}
	resp := env.request(http.MethodGet, host, "/", nil, rc, nil)
	htmlBody := readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(htmlBody, "/_rmo/boot.js?v=") || !strings.Contains(htmlBody, "js/rpg_core.js") {
		t.Fatalf("zip injected index status=%d body=%s", resp.StatusCode, htmlBody)
	}
	resp = env.request(http.MethodGet, host, "/js/plugin.js", nil, rc, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("zip asset status=%d", resp.StatusCode)
	}
	resp = env.request(http.MethodGet, host, "/data/Actors.json", nil, rc, map[string]string{"Range": "bytes=0-10"})
	rangeBody := readBody(t, resp)
	if resp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(rangeBody, `[null,{"na`) {
		t.Fatalf("zip deflate range status=%d body=%q", resp.StatusCode, rangeBody)
	}
	// A deflated large file can be read both fully and by range.
	resp = env.request(http.MethodGet, host, "/data/Big.json", nil, rc, map[string]string{"Range": "bytes=10-29"})
	bigPart := readBody(t, resp)
	if resp.StatusCode != http.StatusPartialContent || bigPart != big[10:30] {
		t.Fatalf("zip big range status=%d body=%q", resp.StatusCode, bigPart)
	}
	resp = env.request(http.MethodGet, host, "/save/file9.rpgsave", nil, rc, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("zip save path status=%d, want 404", resp.StatusCode)
	}

	refreshRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(zg.ID)+"/refresh", nil, cookie, jsonHeaders())
	refreshRes.Body.Close()
	if refreshRes.StatusCode != 200 {
		t.Fatalf("refresh zip status=%d", refreshRes.StatusCode)
	}
	refreshed, _ := env.store.GetGame(zg.ID)
	if refreshed.StorageKind != "zip" || refreshed.WebPrefix != "Wrapper/www" || refreshed.Name != zg.Name {
		t.Fatalf("refreshed zip game = %+v", refreshed)
	}

	// Web conversion from direct zip to pack strips the wrapper and switches storage.
	packRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(zg.ID)+"/pack", nil, cookie, jsonHeaders())
	if packRes.StatusCode != 202 {
		t.Fatalf("zip->pack start status=%d body=%s", packRes.StatusCode, readBody(t, packRes))
	}
	packRes.Body.Close()
	var job PackJob
	deadline := time.Now().Add(15 * time.Second)
	for {
		poll := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(zg.ID)+"/pack", nil, cookie, nil)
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
			t.Fatal("zip->pack job timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.Status != "done" {
		t.Fatalf("zip->pack job = %+v", job)
	}
	converted, _ := env.store.GetGame(zg.ID)
	if converted.StorageKind != "pack" || converted.WebPrefix != "www" {
		t.Fatalf("converted zip game = %+v", converted)
	}
	env.game = converted
	_, rt2 := env.launchRuntime()
	resp = env.request(http.MethodGet, converted.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt2}, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("converted zip pack asset status=%d", resp.StatusCode)
	}
}

type panicReaderAt struct{}

func (panicReaderAt) ReadAt([]byte, int64) (int, error) {
	panic("boom")
}

type panickingPackSource struct{}

func (panickingPackSource) Identity() string { return "panic" }
func (panickingPackSource) CacheVersion(context.Context) (string, error) {
	return "1", nil
}
func (panickingPackSource) ReadMeta(context.Context) (packSourceMeta, error) {
	return packSourceMeta{Size: 64, ETag: "panic"}, nil
}
func (panickingPackSource) OpenRange(context.Context, int64, int64) (io.ReadCloser, error) {
	panic("boom")
}
func (panickingPackSource) CacheFiles() bool      { return false }
func (panickingPackSource) ReadAheadBlocks() bool { return false }

func TestSevenzipParserPanicsAreRecovered(t *testing.T) {
	if _, err := openSevenzipReader(panicReaderAt{}, 64); err == nil {
		t.Fatal("openSevenzipReader did not return an error for a panicking reader")
	}
	if _, err := openSevenzipFile(nil); err == nil {
		t.Fatal("openSevenzipFile accepted a nil file")
	}
	if _, err := load7zIndexUncached(context.Background(), panickingPackSource{}); err == nil || !errors.Is(err, errPackCorrupt) {
		t.Fatalf("load7zIndexUncached panic error = %v, want errPackCorrupt", err)
	}
}

func Test7zDirectLocalRegisterServe(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	base := t.TempDir()
	src := filepath.Join(base, "wrapped.7z")
	if err := os.WriteFile(src, test7zFixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	g, cand, err := env.app.RegisterGame(src)
	if err != nil {
		t.Fatalf("register local 7z: %v", err)
	}
	if g.StorageKind != "7z" || g.WebPrefix != "Wrapper/www" || cand.StorageKind != "7z" || cand.WebRoot != "Wrapper/www" {
		t.Fatalf("local 7z game = %+v candidate=%+v", g, cand)
	}
	gfs, err := env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	body, err := gfs.ReadFile(ctx, "Wrapper/www/js/rpg_core.js", 1<<20)
	if err != nil || string(body) != "window.RPGMAKER_NAME='MV';" {
		t.Fatalf("7z direct read = %q err=%v", body, err)
	}
	// 7z has no per-entry byte offset, but Open still supports sub-ranges.
	rc, info, err := gfs.Open(ctx, "Wrapper/www/js/rpg_core.js", 7, 10)
	if err != nil {
		t.Fatal(err)
	}
	part, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || info.Size != int64(len("window.RPGMAKER_NAME='MV';")) || string(part) != "RPGMAKER_N" {
		t.Fatalf("7z range = %q info=%+v err=%v", part, info, err)
	}
	// A non-7z file must not be accepted as a direct 7z game.
	bad := filepath.Join(base, "bad.7z")
	if err := os.WriteFile(bad, []byte(strings.Repeat("not a 7z file", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.app.RegisterGame(bad); err == nil {
		t.Fatal("invalid 7z was accepted")
	}
	// Corrupt/invalid zip is likewise rejected.
	badZip := filepath.Join(base, "bad.zip")
	if err := os.WriteFile(badZip, []byte(strings.Repeat("not a zip file", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.app.RegisterGame(badZip); err == nil {
		t.Fatal("invalid zip was accepted")
	}

	env.game = g
	_, rt := env.launchRuntime()
	resp := env.request(http.MethodGet, g.Key+".localhost", "/js/rpg_core.js", nil, []*http.Cookie{rt}, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "window.RPGMAKER_NAME='MV';" {
		t.Fatalf("7z served asset status=%d", resp.StatusCode)
	}
}

func TestZip7zDirectS3ScanUploadServe(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	zipDir := filepath.Join(filepath.Dir(env.gameDir), "zips")
	zipPath := filepath.Join(zipDir, "FixtureGame.zip")
	writeZipFromDir(t, env.gameDir, "", zipPath, false)
	zg, _, err := env.app.RegisterGame(zipPath)
	if err != nil {
		t.Fatalf("register local zip: %v", err)
	}
	if zg.StorageKind != "zip" || zg.WebPrefix != "www" {
		t.Fatalf("local zip game = %+v", zg)
	}

	fake, srv := newFakeS3(t, "test-bucket")
	attachTestS3(t, env, srv, "test-bucket", "rmo/games")
	upRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(zg.ID)+"/upload-s3", nil, cookie, jsonHeaders())
	if upRes.StatusCode != 202 {
		t.Fatalf("zip upload start status=%d body=%s", upRes.StatusCode, readBody(t, upRes))
	}
	upRes.Body.Close()
	var job S3UploadProgress
	deadline := time.Now().Add(15 * time.Second)
	for {
		poll := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(zg.ID)+"/upload-s3", nil, cookie, nil)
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
			t.Fatal("zip upload timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.Status != "done" {
		t.Fatalf("zip upload job = %+v", job)
	}
	s3Zip, _ := env.store.GetGame(zg.ID)
	key := "rmo/games/" + zg.Key + ".zip"
	wantURL := "s3://test-bucket/" + key
	if s3Zip.StorageKind != "zip" || s3Zip.RootPath != wantURL || s3Zip.WebPrefix != "www" {
		t.Fatalf("S3 zip game = %+v", s3Zip)
	}
	if _, ok := fake.get(key); !ok {
		t.Fatalf("uploaded zip object %s missing", key)
	}
	env.game = s3Zip
	_, rt := env.launchRuntime()
	resp := env.request(http.MethodGet, s3Zip.Key+".localhost", "/js/plugin.js", nil, []*http.Cookie{rt}, nil)
	if resp.StatusCode != 200 || readBody(t, resp) != "console.log('plugin');" {
		t.Fatalf("S3 zip asset status=%d", resp.StatusCode)
	}
	resp = env.request(http.MethodGet, s3Zip.Key+".localhost", "/data/Actors.json", nil, []*http.Cookie{rt}, map[string]string{"Range": "bytes=5-12"})
	if body := readBody(t, resp); resp.StatusCode != http.StatusPartialContent || !strings.Contains(`[null,{"name":"Alice"`, body) {
		t.Fatalf("S3 zip range status=%d body=%q", resp.StatusCode, body)
	}

	// S3 scan discovers .zip and .7z objects; direct s3:// registration works.
	zipBytes, _ := os.ReadFile(zipPath)
	secondKey := "rmo/games/second.zip"
	fake.put(secondKey, zipBytes)
	sevenKey := "rmo/games/game.7z"
	fake.put(sevenKey, test7zFixture(t))
	scanRes := env.request(http.MethodPost, "localhost", "/api/v1/admin/scan",
		jsonBody(t, map[string]string{"source": "s3", "prefix": "rmo/games"}), cookie, jsonHeaders())
	if scanRes.StatusCode != 200 {
		t.Fatalf("S3 archive scan status=%d body=%s", scanRes.StatusCode, readBody(t, scanRes))
	}
	var scan struct {
		Candidates []GameCandidate `json:"candidates"`
	}
	_ = json.NewDecoder(scanRes.Body).Decode(&scan)
	scanRes.Body.Close()
	foundZip, found7z := false, false
	for _, c := range scan.Candidates {
		if c.Path == wantURL && c.StorageKind == "zip" && c.Already {
			foundZip = true
		}
		if c.Path == "s3://test-bucket/"+secondKey && c.StorageKind == "zip" {
			foundZip = true
		}
		if c.Path == "s3://test-bucket/"+sevenKey && c.StorageKind == "7z" {
			found7z = true
		}
	}
	if !foundZip || !found7z {
		t.Fatalf("S3 archives not found in scan: zip=%v 7z=%v candidates=%+v", foundZip, found7z, scan.Candidates)
	}
	sevenURL := "s3://test-bucket/" + sevenKey
	g7, cand7, err := env.app.RegisterGame(sevenURL)
	if err != nil {
		t.Fatalf("direct S3 7z registration: %v", err)
	}
	if g7.StorageKind != "7z" || g7.RootPath != sevenURL || cand7.StorageKind != "7z" || g7.WebPrefix != "Wrapper/www" {
		t.Fatalf("direct S3 7z game = %+v candidate=%+v", g7, cand7)
	}
	gfs7, err := env.app.gameStorageFor(g7)
	if err != nil {
		t.Fatal(err)
	}
	data, err := gfs7.ReadFile(context.Background(), "Wrapper/www/js/rpg_core.js", 1<<20)
	if err != nil || string(data) != "window.RPGMAKER_NAME='MV';" {
		t.Fatalf("S3 7z direct read = %q err=%v", data, err)
	}
	// S3-hosted direct archives convert to a standard .rmopk (stripping the wrapper).
	outPack := filepath.Join(t.TempDir(), "s3-7z.rmopk")
	res, err := PackGameFSToFile(context.Background(), gfs7, outPack, packBuildOptions{
		Write: packWriteOptions{Compress: "auto"}, Force: true,
	})
	if err != nil {
		t.Fatalf("S3 7z conversion: %v", err)
	}
	if res.WebPrefix != "www" || res.InputFormat != "7z" || res.Source != "s3pack|test-bucket|"+sevenKey {
		t.Fatalf("S3 7z conversion result = %+v", res)
	}
	packFS := newPackGameFS(newLocalPackSource(outPack), nil, "www", 0)
	packed, err := packFS.ReadFile(context.Background(), "www/js/rpg_core.js", 1<<20)
	if err != nil || string(packed) != "window.RPGMAKER_NAME='MV';" {
		t.Fatalf("converted S3 7z pack read = %q err=%v", packed, err)
	}
	if dup, _, err := env.app.RegisterGame(sevenURL); err != nil || dup.ID != g7.ID {
		t.Fatalf("re-register S3 7z = %+v err=%v", dup, err)
	}
}
