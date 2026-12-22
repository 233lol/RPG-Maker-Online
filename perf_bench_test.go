package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

type benchResponseWriter struct {
	header http.Header
	status int
	bytes  int64
}

func newBenchResponseWriter() *benchResponseWriter {
	return &benchResponseWriter{header: make(http.Header)}
}

func (w *benchResponseWriter) Header() http.Header { return w.header }
func (w *benchResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *benchResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.bytes += int64(len(p))
	return len(p), nil
}

type benchmarkEnv struct {
	app     *App
	store   *Store
	user    User
	game    Game
	cookie  *http.Cookie
	rtToken string
	rtGame  *http.Cookie
}

func newBenchmarkEnv(b *testing.B, saveCount int, saveSize int) *benchmarkEnv {
	b.Helper()
	base := b.TempDir()
	dataDir := filepath.Join(base, "data")
	gameDir := filepath.Join(base, "games", "BenchGame")
	if err := os.MkdirAll(filepath.Join(gameDir, "www", "js"), 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "www", "index.html"), []byte("<!doctype html><html><head></head><body></body></html>"), 0o644); err != nil {
		b.Fatal(err)
	}
	cfg := Config{
		DataDir: dataDir, GameBaseDomain: "localhost", GameScheme: "http",
		MaxSaveBytes: 8 << 20, HistoryKeep: 3, SessionTTLDays: 1, RuntimeTTLHours: 1,
		SnapshotLimit: 20, LoginMaxFails: 10, LoginLockMinutes: 5, PasswordMinLength: 8,
		BootLazyMiB: 2, StorageMaxValueKB: 256, StorageMaxTotalKB: 4096, StorageMaxEntries: 500,
	}
	st, err := OpenStore(dataDir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })
	app, err := NewApp(cfg, st)
	if err != nil {
		b.Fatal(err)
	}
	u, err := st.CreateUser("bench", "hash", "admin")
	if err != nil {
		b.Fatal(err)
	}
	g, err := st.CreateGame(Game{
		Key: "benchgame", Name: "Bench Game", Engine: "mv", RootPath: gameDir, WebRoot: filepath.Join(gameDir, "www"), Enabled: true,
	})
	if err != nil {
		b.Fatal(err)
	}
	token := "bench-manager-session"
	if err := st.CreateSession(sha256hex(token), u.ID, time.Now().Add(time.Hour).Unix(), "127.0.0.1", "bench"); err != nil {
		b.Fatal(err)
	}
	rtToken := "bench-runtime-session"
	if err := st.CreateRuntimeSession(sha256hex(rtToken), u.ID, g.ID, time.Hour); err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("benchmark-save-data-"), saveSize/19+1)[:saveSize]
	for i := 0; i < saveCount; i++ {
		name := "file" + strconv.Itoa(i+1) + ".rpgsave"
		if _, err := st.ManagerPutSave(u.ID, g.ID, name, payload, sha256bytes(payload), "game", 3); err != nil {
			b.Fatal(err)
		}
	}
	return &benchmarkEnv{
		app: app, store: st, user: u, game: g,
		cookie:  &http.Cookie{Name: sessionCookie, Value: token},
		rtToken: rtToken,
		rtGame:  &http.Cookie{Name: runtimeCookie, Value: rtToken},
	}
}

func (e *benchmarkEnv) do(b *testing.B, method, host, target string, body []byte, cookies []*http.Cookie, headers map[string]string) *benchResponseWriter {
	b.Helper()
	var rd *bytes.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://"+host+target, rd)
	req.Host = host
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := newBenchResponseWriter()
	e.app.ServeHTTP(rec, req)
	return rec
}

func BenchmarkAPIStatus(b *testing.B) {
	env := newBenchmarkEnv(b, 1, 1024)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rec := env.do(b, http.MethodGet, "localhost", "/api/v1/status", nil, []*http.Cookie{env.cookie}, nil); rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}

func BenchmarkAPIGameList(b *testing.B) {
	env := newBenchmarkEnv(b, 8, 64*1024)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rec := env.do(b, http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{env.cookie}, nil); rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}

func BenchmarkAPIGameDetailWithSaves(b *testing.B) {
	env := newBenchmarkEnv(b, 50, 16*1024)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rec := env.do(b, http.MethodGet, "localhost", "/api/v1/games/"+strconv.FormatInt(env.game.ID, 10), nil, []*http.Cookie{env.cookie}, nil); rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}

func BenchmarkServeBootJSCacheHit(b *testing.B) {
	env := newBenchmarkEnv(b, 20, 128*1024)
	host := env.game.Key + ".localhost"
	// Warm the boot payload cache once.
	if rec := env.do(b, http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{env.rtGame}, nil); rec.status != 200 {
		b.Fatalf("warm boot status=%d", rec.status)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rec := env.do(b, http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{env.rtGame}, nil); rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}

func BenchmarkServeBootJSCold(b *testing.B) {
	env := newBenchmarkEnv(b, 20, 128*1024)
	host := env.game.Key + ".localhost"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		env.app.clearCaches()
		b.StartTimer()
		if rec := env.do(b, http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{env.rtGame}, nil); rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}

func BenchmarkBuildBootPayload(b *testing.B) {
	env := newBenchmarkEnv(b, 1, 1024)
	files := make([]SnapshotFile, 0, 30)
	for i := 0; i < 30; i++ {
		files = append(files, SnapshotFile{
			Name:    "file" + strconv.Itoa(i) + ".rpgsave",
			Version: int64(i + 1),
			Data:    bytes.Repeat([]byte("payload-"), 64*1024/8),
		})
	}
	prefs := json.RawMessage(`{"touch":true,"scale":1}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		payload, err := env.app.buildBootPayload(env.game, env.user, "http://localhost", "/play/benchgame", "rev", nil, files, nil, prefs, 1)
		if err != nil || len(payload) == 0 {
			b.Fatalf("payload=%d err=%v", len(payload), err)
		}
	}
}

func BenchmarkExportSavesZip(b *testing.B) {
	env := newBenchmarkEnv(b, 20, 64*1024)
	target := "/api/v1/games/" + strconv.FormatInt(env.game.ID, 10) + "/saves/export"
	b.ReportAllocs()
	b.SetBytes(20 * 64 * 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rec := env.do(b, http.MethodGet, "localhost", target, nil, []*http.Cookie{env.cookie}, nil); rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}

func BenchmarkSnapshotDownloadZip(b *testing.B) {
	env := newBenchmarkEnv(b, 20, 64*1024)
	snap, err := env.store.CreateSnapshot(env.user.ID, env.game.ID, "bench-snap", "", 20)
	if err != nil {
		b.Fatal(err)
	}
	target := "/api/v1/games/" + strconv.FormatInt(env.game.ID, 10) + "/snapshots/" + strconv.FormatInt(snap.ID, 10) + "/download"
	b.ReportAllocs()
	b.SetBytes(20 * 64 * 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rec := env.do(b, http.MethodGet, "localhost", target, nil, []*http.Cookie{env.cookie}, nil); rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}

func BenchmarkSnapshotDiff(b *testing.B) {
	env := newBenchmarkEnv(b, 30, 8*1024)
	s1, err := env.store.CreateSnapshot(env.user.ID, env.game.ID, "snap-a", "", 20)
	if err != nil {
		b.Fatal(err)
	}
	// Mutate half of the files so the diff has changed/added/unchanged entries.
	payload := bytes.Repeat([]byte("changed-"), 1024)
	for i := 0; i < 15; i++ {
		name := "file" + strconv.Itoa(i+1) + ".rpgsave"
		if _, err := env.store.ManagerPutSave(env.user.ID, env.game.ID, name, payload, sha256bytes(payload), "game", 3); err != nil {
			b.Fatal(err)
		}
	}
	s2, err := env.store.CreateSnapshot(env.user.ID, env.game.ID, "snap-b", "", 20)
	if err != nil {
		b.Fatal(err)
	}
	target := "/api/v1/games/" + strconv.FormatInt(env.game.ID, 10) + "/snapshots/diff?from=" + strconv.FormatInt(s1.ID, 10) + "&to=" + strconv.FormatInt(s2.ID, 10)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rec := env.do(b, http.MethodGet, "localhost", target, nil, []*http.Cookie{env.cookie}, nil); rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}

func BenchmarkImportSavesZip(b *testing.B) {
	env := newBenchmarkEnv(b, 1, 1024)
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for i := 0; i < 10; i++ {
		name := "import" + strconv.Itoa(i) + ".rpgsave"
		fw, err := zw.Create(name)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := fw.Write(bytes.Repeat([]byte("import-"), 8*1024/7)); err != nil {
			b.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		b.Fatal(err)
	}
	zipData := zipBuf.Bytes()
	buildBody := func(i int) ([]byte, string) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, _ := mw.CreateFormFile("files", "batch"+strconv.Itoa(i)+".zip")
		_, _ = part.Write(zipData)
		_ = mw.Close()
		return body.Bytes(), mw.FormDataContentType()
	}
	target := "/api/v1/games/" + strconv.FormatInt(env.game.ID, 10) + "/saves"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		body, contentType := buildBody(i)
		b.StartTimer()
		rec := env.do(b, http.MethodPost, "localhost", target, body, []*http.Cookie{env.cookie}, map[string]string{
			"Content-Type": contentType,
			"Origin":       "http://localhost",
		})
		if rec.status != 200 {
			b.Fatalf("status=%d", rec.status)
		}
	}
}
