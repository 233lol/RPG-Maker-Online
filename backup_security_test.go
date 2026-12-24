package main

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
)

func TestEncryptedBackupRoundTripAndTamperDetection(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "plain.db")
	plain := bytes.Repeat([]byte("SQLite format 3\x00 backup payload 0123456789"), 52000) // > 2 chunks
	if err := os.WriteFile(src, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	enc := filepath.Join(dir, "backup.db.enc")
	n, err := EncryptBackupFile(src, enc, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len(plain)) {
		t.Fatalf("encrypted bytes = %d, want %d", n, len(plain))
	}
	isEnc, err := IsEncryptedBackupFile(enc)
	if err != nil || !isEnc {
		t.Fatalf("IsEncryptedBackupFile = %v,%v", isEnc, err)
	}
	raw, err := os.ReadFile(enc)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(raw, []byte("SQLite format 3")) || !bytes.HasPrefix(raw, []byte(encryptedBackupMagic)) {
		t.Fatal("encrypted backup should start with the encrypted magic, not SQLite")
	}
	if plainEnc, _ := IsEncryptedBackupFile(src); plainEnc {
		t.Fatal("plain SQLite file detected as encrypted")
	}

	out := filepath.Join(dir, "decrypted.db")
	if _, err := DecryptBackupFile(enc, out, "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted bytes differ (got %d, want %d)", len(got), len(plain))
	}

	// Wrong key fails and leaves no output file.
	wrongOut := filepath.Join(dir, "wrong.db")
	if _, err := DecryptBackupFile(enc, wrongOut, "wrong key"); !errors.Is(err, errBackupDecrypt) {
		t.Fatalf("wrong key error = %v", err)
	}
	if _, err := os.Stat(wrongOut); !os.IsNotExist(err) {
		t.Fatalf("failed decrypt should remove output: %v", err)
	}

	// Payload tampering, header tampering, truncation and trailing bytes fail.
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)/2] ^= 0xff
	tamperedPath := filepath.Join(dir, "tampered.enc")
	_ = os.WriteFile(tamperedPath, tampered, 0o600)
	if _, err := DecryptBackupFile(tamperedPath, filepath.Join(dir, "t1.db"), "correct horse battery staple"); !errors.Is(err, errBackupDecrypt) {
		t.Fatalf("tampered payload error = %v", err)
	}
	badHeader := append([]byte(nil), raw...)
	badHeader[12] = 9
	badHeaderPath := filepath.Join(dir, "badheader.enc")
	_ = os.WriteFile(badHeaderPath, badHeader, 0o600)
	if _, err := DecryptBackupFile(badHeaderPath, filepath.Join(dir, "t2.db"), "correct horse battery staple"); !errors.Is(err, errBackupDecrypt) {
		t.Fatalf("bad header error = %v", err)
	}
	truncPath := filepath.Join(dir, "trunc.enc")
	_ = os.WriteFile(truncPath, raw[:len(raw)-5], 0o600)
	if _, err := DecryptBackupFile(truncPath, filepath.Join(dir, "t3.db"), "correct horse battery staple"); !errors.Is(err, errBackupDecrypt) {
		t.Fatalf("truncated error = %v", err)
	}
	trailingPath := filepath.Join(dir, "trailing.enc")
	_ = os.WriteFile(trailingPath, append(append([]byte(nil), raw...), 1), 0o600)
	if _, err := DecryptBackupFile(trailingPath, filepath.Join(dir, "t4.db"), "correct horse battery staple"); !errors.Is(err, errBackupDecrypt) {
		t.Fatalf("trailing data error = %v", err)
	}
}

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
	if isEnc, err := IsEncryptedBackupFile(backupPath); err != nil || !isEnc {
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
	if !bytes.HasPrefix(encryptedDownload, []byte(encryptedBackupMagic)) {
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
