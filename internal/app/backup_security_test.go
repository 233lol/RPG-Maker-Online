package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rpgmaker-online/internal/backupcrypto"
)

func TestScheduledEncryptedBackupStatusAndRestore(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	env.app.cfg.BackupDir = t.TempDir()
	env.app.cfg.BackupHours = 24
	env.app.cfg.BackupKeep = 2
	env.app.cfg.BackupEncryptionKey = "backup-secret-key"

	base := time.Now().Truncate(time.Second)
	backupPath, err := env.app.RunScheduledBackup(base)
	if err != nil {
		t.Fatalf("scheduled encrypted backup: %v", err)
	}
	if !strings.HasSuffix(backupPath, ".db.enc") {
		t.Fatalf("backup path = %q, want .db.enc", backupPath)
	}
	if isEnc, err := backupcrypto.IsEncryptedBackupFile(backupPath); err != nil || !isEnc {
		t.Fatalf("backup not encrypted: %v %v", isEnc, err)
	}
	backups, err := listAutoBackups(env.app.cfg.BackupDir)
	if err != nil || len(backups) != 1 || !backups[0].encrypted {
		t.Fatalf("listAutoBackups = %+v err=%v", backups, err)
	}

	// Overview reports the backup status.
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("overview status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var overview AdminOverview
	if err := json.NewDecoder(res.Body).Decode(&overview); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if overview.Backup == nil || !overview.Backup.EncryptionEnabled || !overview.Backup.LastBackupEncrypted ||
		overview.Backup.LastBackupAt == 0 || overview.Backup.LastBackupFile == "" || overview.Backup.Stale {
		t.Fatalf("unexpected backup status: %+v", overview.Backup)
	}

	// Download endpoint also returns an encrypted backup when a key is configured.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/backup", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("backup download status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if cd := res.Header.Get("Content-Disposition"); !strings.Contains(cd, ".db.enc") {
		t.Fatalf("Content-Disposition = %q, want .db.enc", cd)
	}
	encryptedDownload := []byte(readBody(t, res))
	if !bytes.HasPrefix(encryptedDownload, []byte(backupcrypto.Magic)) {
		t.Fatal("downloaded backup is not encrypted")
	}

	// Mutate live data, then restore from the encrypted scheduled backup.
	if _, err := env.store.ManagerPutSave(admin.ID, env.game.ID, "file1.rpgsave", []byte("after-backup"), sha256bytes([]byte("after-backup")), "game", 3); err != nil {
		t.Fatal(err)
	}
	backupBytes, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	restoreWith := func(data []byte, cookie *http.Cookie) *http.Response {
		return env.request(http.MethodPost, "localhost", "/api/v1/admin/restore", data, []*http.Cookie{cookie},
			map[string]string{"Content-Type": "application/octet-stream", "Origin": "http://localhost"})
	}
	restore := func(data []byte) *http.Response { return restoreWith(data, env.cookie) }

	// Missing or wrong key rejects the encrypted backup without touching data.
	env.app.cfg.BackupEncryptionKey = ""
	res = restore(backupBytes)
	if res.StatusCode != 400 {
		t.Fatalf("encrypted restore without key status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	env.app.cfg.BackupEncryptionKey = "wrong-key"
	res = restore(backupBytes)
	if res.StatusCode != 400 {
		t.Fatalf("encrypted restore with wrong key status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.store.GetSaveFileByName(admin.ID, env.game.ID, "file1.rpgsave"); err != nil {
		t.Fatalf("failed restore should leave live saves intact: %v", err)
	}

	env.app.cfg.BackupEncryptionKey = "backup-secret-key"
	res = restore(backupBytes)
	if res.StatusCode != 200 {
		t.Fatalf("encrypted restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.store.GetSaveFileByName(admin.ID, env.game.ID, "file1.rpgsave"); !errors.Is(err, errNotFound) {
		t.Fatalf("save should be reverted by restore, err=%v", err)
	}

	// Plaintext backups remain restorable when a key is configured (backward compatible).
	plainDir := t.TempDir()
	plainPath := filepath.Join(plainDir, "plain.db")
	if err := env.store.BackupTo(plainPath); err != nil {
		t.Fatal(err)
	}
	plainBytes, err := os.ReadFile(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	freshCookie := loginAs(t, env, "admin", "password123")
	res = restoreWith(plainBytes, freshCookie)
	if res.StatusCode != 200 {
		t.Fatalf("plaintext restore with key configured status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

func TestScheduledBackupOffsiteS3UploadAndPrune(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	fake, srv := newFakeS3(t, "backup-bucket")
	// Reuse the fake server's only bucket as both game and backup bucket in tests.
	attachTestS3(t, env, srv, "backup-bucket", "rmo/games")
	env.app.cfg.BackupDir = t.TempDir()
	env.app.cfg.BackupHours = 24
	env.app.cfg.BackupKeep = 2
	env.app.cfg.BackupS3Bucket = "backup-bucket"
	env.app.cfg.BackupS3Prefix = "rmo/backups"
	env.app.backupS3 = env.app.s3

	base := time.Now().Truncate(time.Second)
	p1, err := env.app.RunScheduledBackup(base)
	if err != nil {
		t.Fatalf("first offsite backup: %v", err)
	}
	key1 := "rmo/backups/" + filepath.Base(p1)
	if _, ok := fake.get(key1); !ok {
		t.Fatalf("offsite backup %s missing", key1)
	}
	status := env.app.backupStatusView()
	if !status.OffsiteEnabled || status.OffsiteLastKey != key1 || status.OffsiteLastError != "" {
		t.Fatalf("offsite status = %+v", status)
	}

	// Two more backups prune both local and offsite oldest copies.
	p2, err := env.app.RunScheduledBackup(base.Add(25 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	p3, err := env.app.RunScheduledBackup(base.Add(50 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{p2, p3} {
		if _, ok := fake.get("rmo/backups/" + filepath.Base(p)); !ok {
			t.Fatalf("offsite backup %s missing", p)
		}
	}
	if _, ok := fake.get(key1); ok {
		t.Fatalf("oldest offsite backup %s should have been pruned", key1)
	}
	if _, err := os.Stat(p1); !os.IsNotExist(err) {
		t.Fatalf("oldest local backup should have been pruned: %v", err)
	}

	// Offsite failure keeps the local backup and surfaces the error/status.
	fake.mu.Lock()
	fake.failAll = true
	fake.mu.Unlock()
	p4, err := env.app.RunScheduledBackup(base.Add(75 * time.Hour))
	if err == nil || p4 == "" {
		t.Fatalf("offsite failure should return path and error, got path=%q err=%v", p4, err)
	}
	if _, statErr := os.Stat(p4); statErr != nil {
		t.Fatalf("local backup missing after offsite failure: %v", statErr)
	}
	status = env.app.backupStatusView()
	if status.OffsiteLastError == "" || status.LastBackupError == "" {
		t.Fatalf("backup status should report errors: %+v", status)
	}
}

func TestNewAppRejectsIncompleteBackupS3Config(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.cfg
	cfg.BackupS3Bucket = "backup-bucket"
	cfg.S3Endpoint = ""
	if _, err := NewApp(cfg, env.store); err == nil {
		t.Fatal("NewApp should reject backup S3 config without S3 endpoint/credentials")
	}
	if _, err := newS3Service(Config{S3Region: "garage", S3AccessKey: "a", S3SecretKey: "b", S3PathStyle: true}); err != nil {
		// Constructor itself does not dial; this guards accidental eager checks.
		t.Fatalf("newS3Service should be lazy: %v", err)
	}
}

func TestOffsiteBackupPruneMatchesExactPrefixDepth(t *testing.T) {
	// Prune loop accepts only direct auto-backup names; verify the key filter
	// logic used by pruneOffsiteBackups through representative keys.
	prefix := "backups"
	accept := func(key string) bool {
		name := key
		if prefix != "" {
			if !strings.HasPrefix(name, prefix+"/") {
				return false
			}
			name = strings.TrimPrefix(name, prefix+"/")
		}
		if name == "" || strings.Contains(name, "/") {
			return false
		}
		_, _, ok := parseAutoBackupName(name)
		return ok
	}
	if !accept("backups/rmo-auto-20250101-000000.db") {
		t.Fatal("direct backup key rejected")
	}
	for _, key := range []string{
		"other/rmo-auto-20250101-000000.db",
		"backups/nested/rmo-auto-20250101-000000.db",
		"backups/rmo-auto-20250101-000000.db.bak",
		"rmo-auto-20250101-000000.db",
	} {
		if accept(key) {
			t.Fatalf("unrelated key %q accepted", key)
		}
	}
}
