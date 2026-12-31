package app

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestZipMethodForNameStoresAlreadyCompressedAssets(t *testing.T) {
	cases := map[string]uint16{
		"img/pictures/Title.PNG":      zip.Store,
		"audio/bgm/theme.ogg":         zip.Store,
		"movies/intro.mp4":            zip.Store,
		"img/faces/Hero.rpgmvp":       zip.Store,
		"audio/se/click.m4a_":         zip.Store,
		"fonts/game.woff2":            zip.Store,
		"js/rpg_core.js":              zip.Deflate,
		"data/System.json":            zip.Deflate,
		"maps/Map001.json":            zip.Deflate,
		"js/plugins/plugin.js":        zip.Deflate,
		"README.md":                   zip.Deflate,
		"img/pictures/unknown.custom": zip.Deflate,
	}
	for name, want := range cases {
		if got := zipMethodForName(name); got != want {
			t.Errorf("zipMethodForName(%q) = %d, want %d", name, got, want)
		}
	}
}

func TestAdminDownloadExistingPackDirectly(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	packPath := filepath.Join(t.TempDir(), "existing.rmopk")
	raw := bytes.Repeat([]byte("RMOPACK1-direct-stream-"), 128)
	if err := os.WriteFile(packPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec(`UPDATE games SET storage_kind='pack', root_path=? WHERE id=?`, packPath, env.game.ID); err != nil {
		t.Fatal(err)
	}
	env.store.invalidateGameCache()
	cookie := []*http.Cookie{env.cookie}
	base := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/download?format=rmopk&raw=1"
	res := env.request(http.MethodHead, "localhost", base, nil, cookie, nil)
	readBody(t, res)
	if res.StatusCode != 200 || res.Header.Get("Content-Length") != strconv.Itoa(len(raw)) ||
		!strings.Contains(res.Header.Get("Content-Disposition"), env.game.Key+".rmopk") {
		t.Fatalf("head raw pack status=%d headers=%v", res.StatusCode, res.Header)
	}
	res = env.request(http.MethodGet, "localhost", base, nil, cookie, nil)
	got, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || !bytes.Equal(got, raw) {
		t.Fatalf("raw pack status=%d body len=%d want %d", res.StatusCode, len(got), len(raw))
	}
	// Other archive kinds (zip/tar/7z) can also stream their original file.
	zipPath := filepath.Join(t.TempDir(), "existing.zip")
	zipRaw := []byte("PK\x03\x04raw-zip-archive-bytes")
	if err := os.WriteFile(zipPath, zipRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec(`UPDATE games SET storage_kind='zip', root_path=? WHERE id=?`, zipPath, env.game.ID); err != nil {
		t.Fatal(err)
	}
	env.store.invalidateGameCache()
	res = env.request(http.MethodGet, "localhost", base, nil, cookie, nil)
	got, err = io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || !bytes.Equal(got, zipRaw) ||
		!strings.Contains(res.Header.Get("Content-Disposition"), env.game.Key+".zip") {
		t.Fatalf("raw zip archive status=%d headers=%v body=%q", res.StatusCode, res.Header, got)
	}
	// Requesting raw download for a non-archive game is rejected cleanly.
	if _, err := env.store.db.Exec(`UPDATE games SET storage_kind='local' WHERE id=?`, env.game.ID); err != nil {
		t.Fatal(err)
	}
	env.store.invalidateGameCache()
	res = env.request(http.MethodGet, "localhost", base, nil, cookie, nil)
	body := readBody(t, res)
	if res.StatusCode != 400 || !strings.Contains(body, "归档") {
		t.Fatalf("raw download non-archive status=%d body=%s", res.StatusCode, body)
	}
}

func TestAdminDownloadGameZipAndPack(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	idPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID)
	before := snapshotTreeContents(t, env.gameDir)

	// Standard zip download streams runtime files and skips desktop saves.
	res := env.request(http.MethodGet, "localhost", idPath+"/download?format=zip", nil, cookie, nil)
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/zip" ||
		!strings.Contains(res.Header.Get("Content-Disposition"), env.game.Key+".zip") {
		t.Fatalf("zip download status=%d headers=%v body=%s", res.StatusCode, res.Header, body)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("parse zip download: %v", err)
	}
	names := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(rc)
		rc.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		names[f.Name] = string(data)
	}
	if !strings.Contains(names["www/js/plugin.js"], "plugin") || !strings.Contains(names["package.json"], "fixture") {
		t.Fatalf("zip entries = %v", names)
	}
	for name := range names {
		if strings.Contains(name, "save/") || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
			t.Fatalf("zip download included skipped file %q", name)
		}
	}

	// Custom pack download with explicit pack options.
	res = env.request(http.MethodGet, "localhost", idPath+"/download?format=rmopk&compress=none&chunk_kb=64&level=3&dict_level=5&max_compress_mb=256", nil, cookie, nil)
	packData, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/octet-stream" ||
		!strings.Contains(res.Header.Get("Content-Disposition"), env.game.Key+".rmopk") ||
		res.Header.Get("Content-Length") != jsonNumber(int64(len(packData))) {
		t.Fatalf("pack download status=%d headers=%v len=%d body=%s", res.StatusCode, res.Header, len(packData), packData)
	}
	if !bytes.HasPrefix(packData, []byte(packHeaderMagic)) {
		t.Fatalf("pack download does not start with pack magic: %q", packData[:min(len(packData), 16)])
	}
	tmpPack := filepath.Join(t.TempDir(), "download.rmopk")
	if err := os.WriteFile(tmpPack, packData, 0o644); err != nil {
		t.Fatal(err)
	}
	gfs := newPackGameFS(newLocalPackSource(tmpPack), env.app.packCache, "", 0)
	got, err := gfs.ReadFile(context.Background(), "www/js/plugin.js", 0)
	if err != nil || !strings.Contains(string(got), "plugin") {
		t.Fatalf("downloaded pack content = %q err=%v", got, err)
	}
	// Source directory untouched and no temporary download file left behind.
	after := snapshotTreeContents(t, env.gameDir)
	if len(before) != len(after) {
		t.Fatalf("source tree changed during download: %d -> %d", len(before), len(after))
	}
	for rel, data := range before {
		if !bytes.Equal(after[rel], data) {
			t.Fatalf("source file modified during download: %s", rel)
		}
	}
	if entries, err := os.ReadDir(env.app.cfg.PackDirectory()); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".rmo-download-") {
				t.Fatalf("temporary download file left behind: %s", e.Name())
			}
		}
	}
}

func TestAdminDownloadGameFromS3SourceAndValidation(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "download-bucket")
	attachTestS3(t, env, srv, "download-bucket", "rmo/games")
	env.setupAndRegister()
	prefix := "rmo/games/dlgame"
	seed := map[string]string{
		"package.json":     `{"name":"dlgame","version":"1.0.0"}`,
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"Download Me"}`,
	}
	for rel, content := range seed {
		fake.put(prefix+"/"+rel, []byte(content))
	}
	g, _, err := env.app.RegisterGame("s3://download-bucket/" + prefix)
	if err != nil {
		t.Fatal(err)
	}
	cookie := []*http.Cookie{env.cookie}
	base := "/api/v1/admin/games/" + jsonNumber(g.ID) + "/download"

	// S3 directory game can be streamed as zip.
	res := env.request(http.MethodGet, "localhost", base+"?format=zip", nil, cookie, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || !strings.HasPrefix(body, "PK") || !strings.Contains(body, "js/rpg_core.js") {
		t.Fatalf("s3 zip download status=%d body len=%d", res.StatusCode, len(body))
	}
	// S3 directory game can be repacked on the fly into a custom pack download.
	res = env.request(http.MethodGet, "localhost", base+"?format=rmopk&compress=auto", nil, cookie, nil)
	packBody, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.HasPrefix(packBody, []byte(packHeaderMagic)) {
		t.Fatalf("s3 pack download status=%d len=%d body=%s", res.StatusCode, len(packBody), packBody)
	}

	// HEAD for a pack download returns metadata without building a temp pack.
	res = env.request(http.MethodHead, "localhost", base+"?format=rmopk&compress=auto", nil, cookie, nil)
	readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), ".rmopk") ||
		res.Header.Get("Content-Length") != "" {
		t.Fatalf("head pack download status=%d headers=%v", res.StatusCode, res.Header)
	}
	if matches, _ := filepath.Glob(filepath.Join(env.app.cfg.PackDirectory(), ".rmo-download-*")); len(matches) != 0 {
		t.Fatalf("HEAD pack download left temporary files: %v", matches)
	}

	// Validation and missing game.
	for _, q := range []string{"?format=bogus", "?format=rmopk&compress=bogus", "?format=rmopk&chunk_kb=4", "?format=rmopk&level=99", "?format=rmopk&dict_level=99", "?format=rmopk&max_compress_mb=65537", "?format=rmopk&max_compress_mb=x"} {
		r := env.request(http.MethodGet, "localhost", base+q, nil, cookie, nil)
		readBody(t, r)
		if r.StatusCode != 400 {
			t.Fatalf("download %s status=%d, want 400", q, r.StatusCode)
		}
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/999999/download", nil, cookie, nil)
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("missing game download status=%d", res.StatusCode)
	}

	// Offline source produces a friendly 503 instead of a crash.
	missingDir := filepath.Join(t.TempDir(), "offline-game")
	if _, err := env.store.db.Exec(`UPDATE games SET root_path=? WHERE id=?`, missingDir, env.game.ID); err != nil {
		t.Fatal(err)
	}
	env.store.invalidateGameCache()
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/download?format=zip", nil, cookie, nil)
	offlineBody := readBody(t, res)
	if res.StatusCode != 503 || !strings.Contains(offlineBody, "无法访问") {
		t.Fatalf("offline download status=%d body=%s", res.StatusCode, offlineBody)
	}
}
