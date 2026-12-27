package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func uploadArchiveRequest(env *testEnv, filename string, data []byte) *http.Response {
	env.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		env.t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		env.t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		env.t.Fatal(err)
	}
	return env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload", buf.Bytes(), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": mw.FormDataContentType(), "Origin": "http://localhost"})
}

func waitArchiveUploadJob(t *testing.T, env *testEnv, id string) ArchiveUploadJob {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/upload/"+id, nil, []*http.Cookie{env.cookie}, nil)
		var out struct {
			Job *ArchiveUploadJob `json:"job"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if out.Job != nil && out.Job.Status != "converting" {
			return *out.Job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("archive upload job did not finish in time")
	return ArchiveUploadJob{}
}

func TestAdminUploadGameArchiveCreatesPackGame(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	archive := zipWithFiles(t, map[string]string{
		"Wrapper/index.html":       "<!doctype html><html><body><script src=\"js/rpg_core.js\"></script></body></html>",
		"Wrapper/js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"Wrapper/data/System.json": `{"gameTitle":"Uploaded Game"}`,
	})

	res := uploadArchiveRequest(env, "My Game.zip", archive)
	if res.StatusCode != 202 {
		t.Fatalf("upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var started struct {
		Job ArchiveUploadJob `json:"job"`
	}
	if err := json.NewDecoder(res.Body).Decode(&started); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if started.Job.ID == "" || started.Job.Status != "converting" || started.Job.Filename != "My Game.zip" {
		t.Fatalf("unexpected start job: %+v", started.Job)
	}
	job := waitArchiveUploadJob(t, env, started.Job.ID)
	if job.Status != "done" || job.GameID == 0 || job.GameName != "Uploaded Game" || job.TotalFiles == 0 {
		t.Fatalf("unexpected upload job: %+v", job)
	}
	g, err := env.store.GetGame(job.GameID)
	if err != nil {
		t.Fatal(err)
	}
	if g.StorageKind != storageKindPack() || g.Engine != "mv" {
		t.Fatalf("unexpected uploaded game: %+v", g)
	}
	if !strings.HasPrefix(g.RootPath, filepath.Join(env.cfg.DataDir, "packs")) {
		t.Fatalf("uploaded pack path = %q, want under pack dir", g.RootPath)
	}
	if st, err := os.Stat(g.RootPath); err != nil || st.Size() == 0 {
		t.Fatalf("uploaded pack missing: %v", err)
	}
	gfs, err := env.app.gameStorageFor(g)
	if err != nil {
		t.Fatal(err)
	}
	data, err := gfs.ReadFile(t.Context(), "data/System.json", 0)
	if err != nil || !strings.Contains(string(data), "Uploaded Game") {
		t.Fatalf("uploaded game content = %q, %v", data, err)
	}

	// Unsupported extensions are rejected synchronously.
	res = uploadArchiveRequest(env, "game.exe", []byte("not an archive"))
	if res.StatusCode != 400 {
		t.Fatalf("unsupported upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Archives without a game fail asynchronously and leave no pack behind.
	res = uploadArchiveRequest(env, "empty.zip", zipWithFiles(t, map[string]string{"readme.txt": "hello"}))
	if res.StatusCode != 202 {
		t.Fatalf("empty archive upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if err := json.NewDecoder(res.Body).Decode(&started); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	failed := waitArchiveUploadJob(t, env, started.Job.ID)
	if failed.Status != "failed" || !strings.Contains(failed.Error, "未检测到") {
		t.Fatalf("empty archive job = %+v", failed)
	}
	entries, _ := os.ReadDir(filepath.Join(env.cfg.DataDir, "packs"))
	if len(entries) != 1 {
		t.Fatalf("pack dir entries after failed uploads = %v", entries)
	}

	// Unknown job IDs return 404.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/upload/missing-job", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("unknown job status=%d", res.StatusCode)
	}
	res.Body.Close()
}

func TestCleanupExpiredArchiveUploadJobs(t *testing.T) {
	env := newTestEnv(t)
	ts := now()
	env.app.archiveUploadJobs["old"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "old", Status: "done", StartedAt: ts - 7200, FinishedAt: ts - 7000}}
	env.app.archiveUploadJobs["recent"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "recent", Status: "failed", StartedAt: ts - 300, FinishedAt: ts - 300}}
	env.app.archiveUploadJobs["legacy"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "legacy", Status: "done", StartedAt: ts - 4000}}
	env.app.archiveUploadJobs["running"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "running", Status: "converting", StartedAt: ts - 7200}}
	env.app.cleanupExpiredArchiveUploadJobs()
	for _, id := range []string{"old", "legacy"} {
		if _, ok := env.app.archiveUploadJobs[id]; ok {
			t.Fatalf("expired upload job %q should have been removed", id)
		}
	}
	for _, id := range []string{"recent", "running"} {
		if _, ok := env.app.archiveUploadJobs[id]; !ok {
			t.Fatalf("upload job %q should be kept", id)
		}
	}
	if _, ok := env.app.getArchiveUploadJob("recent"); !ok {
		t.Fatal("recent upload job should remain queryable")
	}
}

func TestArchiveUploadSizeLimitIsConfigurable(t *testing.T) {
	if got := (Config{}).archiveUploadBytes(); got != defaultMaxArchiveUploadBytes {
		t.Fatalf("default archive upload limit = %d", got)
	}
	if got := (Config{MaxArchiveUploadMB: 2}).archiveUploadBytes(); got != 2<<20 {
		t.Fatalf("configured archive upload limit = %d", got)
	}
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.MaxArchiveUploadMB = 1
	res := uploadArchiveRequest(env, "too-big.zip", make([]byte, (1<<20)+64))
	if res.StatusCode != 413 {
		t.Fatalf("oversized upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	entries, _ := os.ReadDir(env.app.archiveUploadTempRoot())
	if len(entries) != 0 {
		t.Fatalf("rejected upload left temp dirs: %v", entries)
	}
}

func TestCleanupArchiveUploadTemps(t *testing.T) {
	env := newTestEnv(t)
	root := env.app.archiveUploadTempRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	mk := func(name string, age time.Duration) string {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-age)
		if err := os.Chtimes(dir, ts, ts); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	oldDir := mk("old", 48*time.Hour)
	freshDir := mk("fresh", time.Minute)
	activeDir := mk("active", 48*time.Hour)
	env.app.archiveUploadJobs["busy"] = &archiveUploadJob{tmpDir: activeDir, p: ArchiveUploadJob{ID: "busy", Status: "converting"}}

	env.app.cleanupArchiveUploadTemps(false)
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("old temp dir should be removed: %v", err)
	}
	for _, dir := range []string{freshDir, activeDir} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("temp dir should be kept in age-based cleanup: %s %v", dir, err)
		}
	}
	env.app.cleanupArchiveUploadTemps(true)
	if _, err := os.Stat(freshDir); !os.IsNotExist(err) {
		t.Fatalf("startup cleanup should remove inactive temp dirs: %v", err)
	}
	if _, err := os.Stat(activeDir); err != nil {
		t.Fatalf("active temp dir should be kept: %v", err)
	}
}

func initArchiveUpload(env *testEnv, filename string, size int64) *http.Response {
	env.t.Helper()
	return env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/init",
		jsonBody(env.t, map[string]any{"filename": filename, "size": size}), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
}

func putArchiveChunk(env *testEnv, id string, offset int64, data []byte) *http.Response {
	env.t.Helper()
	return env.request(http.MethodPut, "localhost", "/api/v1/admin/games/upload/sessions/"+id, data, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost", "X-RMO-Offset": jsonNumber(offset)})
}

func TestResumableArchiveUploadSession(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	archive := zipWithFiles(t, map[string]string{
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"Chunked Game"}`,
	})
	size := int64(len(archive))
	res := initArchiveUpload(env, "chunked.zip", size)
	if res.StatusCode != 201 {
		t.Fatalf("init status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var initResp struct {
		Upload ArchiveUploadSession `json:"upload"`
	}
	if err := json.NewDecoder(res.Body).Decode(&initResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	session := initResp.Upload
	if session.ID == "" || session.Size != size || session.Received != 0 {
		t.Fatalf("unexpected session: %+v", session)
	}

	// Bad init requests are rejected.
	res = initArchiveUpload(env, "game.exe", size)
	if res.StatusCode != 400 {
		t.Fatalf("invalid ext init status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = initArchiveUpload(env, "chunked.zip", defaultMaxArchiveUploadBytes+1)
	if res.StatusCode != 413 {
		t.Fatalf("oversized init status=%d", res.StatusCode)
	}
	res.Body.Close()

	half := size / 2
	// Incomplete upload cannot be completed.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID+"/complete", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("incomplete complete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	res = putArchiveChunk(env, session.ID, 0, archive[:half])
	if res.StatusCode != 200 {
		t.Fatalf("chunk1 status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// Wrong offset is rejected with 409 without writing.
	res = putArchiveChunk(env, session.ID, 0, archive[half:])
	if res.StatusCode != 409 {
		t.Fatalf("wrong offset status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = putArchiveChunk(env, session.ID, half, append(append([]byte(nil), archive[half:]...), 'x'))
	if res.StatusCode != 413 {
		t.Fatalf("past-end chunk status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	// Status reports the persisted offset so clients can resume.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID, nil, []*http.Cookie{env.cookie}, nil)
	var statusResp struct {
		Upload ArchiveUploadSession `json:"upload"`
	}
	if err := json.NewDecoder(res.Body).Decode(&statusResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || statusResp.Upload.Received != half {
		t.Fatalf("session status=%d upload=%+v", res.StatusCode, statusResp.Upload)
	}
	res = putArchiveChunk(env, session.ID, half, archive[half:])
	if res.StatusCode != 200 {
		t.Fatalf("chunk2 status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID+"/complete", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 202 {
		t.Fatalf("complete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var completeResp struct {
		Job ArchiveUploadJob `json:"job"`
	}
	if err := json.NewDecoder(res.Body).Decode(&completeResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	job := waitArchiveUploadJob(t, env, completeResp.Job.ID)
	if job.Status != "done" || job.GameName != "Chunked Game" {
		t.Fatalf("chunked upload job = %+v", job)
	}
	// Completed session is consumed.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("completed session status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
}

func TestCleanupExpiredArchiveUploadSessions(t *testing.T) {
	env := newTestEnv(t)
	root := env.app.archiveUploadTempRoot()
	oldDir := filepath.Join(root, "old")
	newDir := filepath.Join(root, "new")
	for _, d := range []string{oldDir, newDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ts := now()
	env.app.archiveUploadSessions["old"] = &archiveUploadSession{tmpDir: oldDir, info: ArchiveUploadSession{ID: "old", StartedAt: ts - 90000}}
	env.app.archiveUploadSessions["new"] = &archiveUploadSession{tmpDir: newDir, info: ArchiveUploadSession{ID: "new", StartedAt: ts - 60}}
	env.app.cleanupExpiredArchiveUploadSessions()
	if _, ok := env.app.archiveUploadSessions["old"]; ok {
		t.Fatal("expired session should be removed")
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("expired session temp dir should be removed: %v", err)
	}
	if _, ok := env.app.archiveUploadSessions["new"]; !ok {
		t.Fatal("recent session should be kept")
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Fatalf("recent session temp dir should be kept: %v", err)
	}
}

func TestArchiveUploadCleanupLockOrdering(t *testing.T) {
	env := newTestEnv(t)
	sess := &archiveUploadSession{
		tmpDir: filepath.Join(t.TempDir(), "expired"),
		info:   ArchiveUploadSession{ID: "expired-lock", StartedAt: now() - 90000},
	}
	env.app.archiveUploadMu.Lock()
	env.app.archiveUploadSessions = map[string]*archiveUploadSession{sess.info.ID: sess}
	env.app.archiveUploadMu.Unlock()

	// Hold the per-session lock while cleanup runs: cleanup must not keep the
	// global archiveUploadMu while waiting for session.mu, otherwise cancel/drop
	// (which takes session.mu then archiveUploadMu) would deadlock.
	sess.mu.Lock()
	done := make(chan struct{})
	go func() {
		env.app.cleanupExpiredArchiveUploadSessions()
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	locked := make(chan struct{})
	go func() {
		env.app.archiveUploadMu.Lock()
		env.app.archiveUploadMu.Unlock()
		close(locked)
	}()
	select {
	case <-locked:
	case <-time.After(2 * time.Second):
		sess.mu.Unlock()
		t.Fatal("cleanup held archiveUploadMu while waiting for the session lock")
	}
	sess.mu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup did not finish after session lock was released")
	}
}

func TestCancelArchiveUploadSession(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	res := initArchiveUpload(env, "cancel.zip", 16)
	if res.StatusCode != 201 {
		t.Fatalf("init status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var initResp struct {
		Upload ArchiveUploadSession `json:"upload"`
	}
	if err := json.NewDecoder(res.Body).Decode(&initResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	session := initResp.Upload
	sess := env.app.getArchiveUploadSession(session.ID)
	if sess == nil {
		t.Fatal("session missing")
	}
	tmpDir := sess.tmpDir
	res = env.request(http.MethodDelete, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID, nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("cancel status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("cancelled session temp dir should be removed: %v", err)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("cancelled session status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
	res = putArchiveChunk(env, session.ID, 0, make([]byte, 4))
	if res.StatusCode != 404 {
		t.Fatalf("chunk after cancel status=%d, want 404", res.StatusCode)
	}
	res.Body.Close()
}

func TestArchiveUploadChecksumVerification(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	archive := zipWithFiles(t, map[string]string{
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"Hashed Game"}`,
	})
	sum := sha256.Sum256(archive)
	goodHash := hex.EncodeToString(sum[:])
	initWithHash := func(hash string) ArchiveUploadSession {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/init",
			jsonBody(t, map[string]any{"filename": "hashed.zip", "size": len(archive), "sha256": hash}), []*http.Cookie{env.cookie},
			map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
		if res.StatusCode != 201 {
			t.Fatalf("init status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			Upload ArchiveUploadSession `json:"upload"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return out.Upload
	}
	// Invalid checksum format is rejected.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/init",
		jsonBody(t, map[string]any{"filename": "hashed.zip", "size": len(archive), "sha256": "not-hex"}), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("invalid checksum init status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Correct checksum passes and completes.
	session := initWithHash(goodHash)
	res = putArchiveChunk(env, session.ID, 0, archive)
	if res.StatusCode != 200 {
		t.Fatalf("chunk status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID+"/complete", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 202 {
		t.Fatalf("complete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var complete struct {
		Job ArchiveUploadJob `json:"job"`
	}
	if err := json.NewDecoder(res.Body).Decode(&complete); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	job := waitArchiveUploadJob(t, env, complete.Job.ID)
	if job.Status != "done" || job.GameName != "Hashed Game" {
		t.Fatalf("hashed upload job = %+v", job)
	}

	// Mismatched checksum fails and drops the session/temp dir.
	bad := initWithHash(strings.Repeat("0", 64))
	sess := env.app.getArchiveUploadSession(bad.ID)
	if sess == nil {
		t.Fatal("bad session missing")
	}
	tmpDir := sess.tmpDir
	res = putArchiveChunk(env, bad.ID, 0, archive)
	if res.StatusCode != 200 {
		t.Fatalf("bad chunk status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/sessions/"+bad.ID+"/complete", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 400 || !strings.Contains(readBody(t, res), "校验失败") {
		t.Fatalf("mismatch complete status=%d", res.StatusCode)
	}
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("mismatched session temp dir should be removed: %v", err)
	}
	if env.app.getArchiveUploadSession(bad.ID) != nil {
		t.Fatal("mismatched session should be removed")
	}
}

func TestArchiveUploadSessionPersistsAcrossRestart(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	archive := zipWithFiles(t, map[string]string{
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"Resumed Game"}`,
	})
	sum := sha256.Sum256(archive)
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/init",
		jsonBody(t, map[string]any{"filename": "resume.zip", "size": len(archive), "sha256": hex.EncodeToString(sum[:])}), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 201 {
		t.Fatalf("init status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var initResp struct {
		Upload ArchiveUploadSession `json:"upload"`
	}
	if err := json.NewDecoder(res.Body).Decode(&initResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	session := initResp.Upload
	half := len(archive) / 2
	res = putArchiveChunk(env, session.ID, 0, archive[:half])
	if res.StatusCode != 200 {
		t.Fatalf("chunk status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Simulate a process restart: drop in-memory state, reload from the DB and
	// run the startup temp cleanup. The session and confirmed bytes survive.
	orig := env.app.getArchiveUploadSession(session.ID)
	if orig == nil {
		t.Fatal("session missing before reload")
	}
	tmpDir := orig.tmpDir
	env.app.archiveUploadMu.Lock()
	env.app.archiveUploadSessions = map[string]*archiveUploadSession{}
	env.app.archiveUploadMu.Unlock()
	env.app.loadPersistedArchiveUploadSessions()
	env.app.cleanupArchiveUploadTemps(true)
	loaded := env.app.getArchiveUploadSession(session.ID)
	if loaded == nil || loaded.info.Received != int64(half) || loaded.info.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("reloaded session = %+v", loaded)
	}
	if _, err := os.Stat(tmpDir); err != nil {
		t.Fatalf("session temp dir should survive startup cleanup: %v", err)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID, nil, []*http.Cookie{env.cookie}, nil)
	var statusResp struct {
		Upload ArchiveUploadSession `json:"upload"`
	}
	if err := json.NewDecoder(res.Body).Decode(&statusResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || statusResp.Upload.Received != int64(half) {
		t.Fatalf("status after reload = %d %+v", res.StatusCode, statusResp.Upload)
	}
	res = putArchiveChunk(env, session.ID, int64(half), archive[half:])
	if res.StatusCode != 200 {
		t.Fatalf("resumed chunk status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/sessions/"+session.ID+"/complete", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 202 {
		t.Fatalf("complete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var complete struct {
		Job ArchiveUploadJob `json:"job"`
	}
	if err := json.NewDecoder(res.Body).Decode(&complete); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	job := waitArchiveUploadJob(t, env, complete.Job.ID)
	if job.Status != "done" || job.GameName != "Resumed Game" {
		t.Fatalf("resumed upload job = %+v", job)
	}
	if _, err := env.store.GetArchiveUploadSession(session.ID); err == nil {
		t.Fatal("completed session row should be deleted from the database")
	}
}
