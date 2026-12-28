package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rpgmaker-online/internal/backupcrypto"
)

func TestBackupVerificationAndRestoreDrill(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	backupDir := testTempDir(t)
	env.app.cfg.BackupHours = 24
	env.app.cfg.BackupDir = backupDir

	// No backup yet: manual verification returns 404.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/backup/verify", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 404 {
		t.Fatalf("verify without backup status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Scheduled backup runs a restore drill and persists the verification result.
	path, err := env.app.RunScheduledBackup(time.Now())
	if err != nil || path == "" {
		t.Fatalf("RunScheduledBackup = %q, %v", path, err)
	}
	view := env.app.backupStatusView()
	if view.LastVerifyAt == 0 || !view.LastVerifyOK || view.LastVerifyFile == "" {
		t.Fatalf("backup status after scheduled verify = %+v", view)
	}
	if view.LastVerifyUsers != 1 || view.LastVerifyGames != 1 {
		t.Fatalf("verify counts = users %d games %d", view.LastVerifyUsers, view.LastVerifyGames)
	}

	// Manual verify endpoint returns the drill result and records audit.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/backup/verify", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("verify endpoint status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var vr BackupVerifyResult
	if err := json.NewDecoder(res.Body).Decode(&vr); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !vr.OK || vr.Users != 1 || vr.Games != 1 || vr.SaveFiles != 0 {
		t.Fatalf("verify result = %+v", vr)
	}
	logs, _ := env.store.ListAudit(20, 0)
	foundAudit := false
	for _, l := range logs {
		if l.Action == "backup_verify" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("backup_verify audit missing: %+v", logs)
	}

	// Corrupted backup fails verification with an error instead of crashing.
	badDir := testTempDir(t)
	badPath := filepath.Join(badDir, "rmo-auto-20260101-000000.db")
	if err := os.WriteFile(badPath, []byte("this is not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := env.app.VerifyBackupFile(badPath)
	if bad.OK || bad.Error == "" {
		t.Fatalf("corrupt backup verify = %+v", bad)
	}

	// Encrypted backups verify only with the matching backup key.
	encPath := filepath.Join(testTempDir(t), "enc.db.enc")
	if _, err := backupcrypto.EncryptBackupFile(path, encPath, "backup-pass"); err != nil {
		t.Fatal(err)
	}
	env.app.cfg.BackupEncryptionKey = ""
	if r := env.app.VerifyBackupFile(encPath); r.OK || r.Error == "" {
		t.Fatalf("encrypted without key = %+v", r)
	}
	env.app.cfg.BackupEncryptionKey = "wrong-pass"
	if r := env.app.VerifyBackupFile(encPath); r.OK || r.Error == "" {
		t.Fatalf("encrypted wrong key = %+v", r)
	}
	env.app.cfg.BackupEncryptionKey = "backup-pass"
	if r := env.app.VerifyBackupFile(encPath); !r.OK || !r.Encrypted || r.Users != 1 {
		t.Fatalf("encrypted verify = %+v", r)
	}
}
