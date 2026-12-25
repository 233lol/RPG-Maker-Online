package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunScheduledBackupIntervalAndPrune(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.BackupDir = t.TempDir()
	env.app.cfg.BackupHours = 24
	env.app.cfg.BackupKeep = 2

	base := time.Now().Truncate(time.Second)
	p1, err := env.app.RunScheduledBackup(base)
	if err != nil || p1 == "" {
		t.Fatalf("first backup = %q, %v", p1, err)
	}
	if st, err := os.Stat(p1); err != nil || st.Size() == 0 {
		t.Fatalf("first backup file missing: %v", err)
	}
	p2, err := env.app.RunScheduledBackup(base.Add(2 * time.Hour))
	if err != nil || p2 != "" {
		t.Fatalf("backup before interval = %q, %v, want skipped", p2, err)
	}
	p3, err := env.app.RunScheduledBackup(base.Add(25 * time.Hour))
	if err != nil || p3 == "" || p3 == p1 {
		t.Fatalf("second backup = %q, %v", p3, err)
	}
	p4, err := env.app.RunScheduledBackup(base.Add(50 * time.Hour))
	if err != nil || p4 == "" {
		t.Fatalf("third backup = %q, %v", p4, err)
	}
	if _, err := os.Stat(p1); !os.IsNotExist(err) {
		t.Fatalf("oldest backup should have been pruned: %v", err)
	}
	for _, p := range []string{p3, p4} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("kept backup missing %s: %v", p, err)
		}
	}
	entries, _ := filepath.Glob(filepath.Join(env.app.cfg.BackupDir, "rmo-auto-*.db"))
	if len(entries) != 2 {
		t.Fatalf("auto backup count = %d, want 2: %v", len(entries), entries)
	}
}

func TestAdminRestoreBackupUpload(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "file1.rpgsave", []byte("before-backup"), sha256bytes([]byte("before-backup")), "game", 3); err != nil {
		t.Fatal(err)
	}
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/backup", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("backup download status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	backup := []byte(readBody(t, res))
	if len(backup) == 0 {
		t.Fatal("empty backup")
	}

	// Mutate live data after the backup: change save, add a user.
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "file1.rpgsave", []byte("after-backup"), sha256bytes([]byte("after-backup")), "game", 3); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/users", jsonBody(t, map[string]string{"username": "extra", "password": "password123", "role": "user"}),
		[]*http.Cookie{env.cookie}, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 201 {
		t.Fatalf("create extra user status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Invalid upload must be rejected without touching live data.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/restore", []byte("not a sqlite database"), []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/octet-stream", "Origin": "http://localhost"})
	if res.StatusCode != 400 {
		t.Fatalf("invalid restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// In-memory jobs must be canceled/waited for and cleared by a restore.
	canceled := make(chan struct{})
	job := &s3UploadJob{}
	job.setCancel(func() { close(canceled) })
	env.app.uploadMu.Lock()
	env.app.uploadJobs[env.game.ID] = job
	env.app.uploadJobHistory = []S3UploadProgress{{GameID: env.game.ID}}
	env.app.uploadMu.Unlock()
	env.app.packMu.Lock()
	env.app.packJobs[env.game.ID] = &packJob{p: PackJob{GameID: env.game.ID}}
	env.app.packJobHistory = []PackJob{{GameID: env.game.ID}}
	env.app.packMu.Unlock()
	env.app.archiveUploadMu.Lock()
	env.app.archiveUploadJobs["archive-job"] = &archiveUploadJob{p: ArchiveUploadJob{ID: "archive-job"}}
	env.app.archiveUploadHistory = []ArchiveUploadJob{{ID: "archive-job"}}
	env.app.archiveUploadMu.Unlock()
	env.app.startBackgroundJob(func() { <-canceled })

	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/restore", backup, []*http.Cookie{env.cookie},
		map[string]string{"Content-Type": "application/octet-stream", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	env.app.uploadMu.Lock()
	uploadJobs, uploadHistory := len(env.app.uploadJobs), len(env.app.uploadJobHistory)
	env.app.uploadMu.Unlock()
	env.app.packMu.Lock()
	packJobs, packHistory := len(env.app.packJobs), len(env.app.packJobHistory)
	env.app.packMu.Unlock()
	env.app.archiveUploadMu.Lock()
	archiveJobs, archiveHistory := len(env.app.archiveUploadJobs), len(env.app.archiveUploadHistory)
	env.app.archiveUploadMu.Unlock()
	if uploadJobs != 0 || uploadHistory != 0 || packJobs != 0 || packHistory != 0 || archiveJobs != 0 || archiveHistory != 0 {
		t.Fatalf("restore did not clear runtime jobs: upload=%d/%d pack=%d/%d archive=%d/%d",
			uploadJobs, uploadHistory, packJobs, packHistory, archiveJobs, archiveHistory)
	}
	var restored struct {
		OK              bool `json:"ok"`
		ReloginRequired bool `json:"relogin_required"`
	}
	if err := json.NewDecoder(res.Body).Decode(&restored); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !restored.OK || !restored.ReloginRequired {
		t.Fatalf("unexpected restore response: %+v", restored)
	}

	// Restoring revokes all sessions from the backup, requiring a fresh login.
	res = env.request(http.MethodGet, "localhost", "/api/v1/me", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 401 {
		t.Fatalf("old session after restore = %d, want 401", res.StatusCode)
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/login", jsonBody(t, map[string]string{"username": "admin", "password": "password123"}),
		nil, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("login after restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	newCookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	if newCookie == nil {
		t.Fatal("no session cookie after restore login")
	}
	if _, err := env.store.GetUserByUsername("extra"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("extra user should not exist after restore: %v", err)
	}
	f, err := env.store.GetSaveFileByName(admin.ID, env.game.ID, "file1.rpgsave")
	if err != nil || string(f.Data) != "before-backup" {
		t.Fatalf("save content after restore = %q, %v", string(f.Data), err)
	}
}
