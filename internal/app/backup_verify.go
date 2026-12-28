package app

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"rpgmaker-online/internal/backupcrypto"
)

const settingBackupLastVerify = "backup_last_verify"

// BackupVerifyResult is the outcome of validating a backup file as if it were
// about to be restored (integrity check + migrations + sample row counts).
type BackupVerifyResult struct {
	OK        bool   `json:"ok"`
	File      string `json:"file"`
	CheckedAt int64  `json:"checked_at"`
	Size      int64  `json:"size"`
	Encrypted bool   `json:"encrypted"`
	Users     int    `json:"users"`
	Games     int    `json:"games"`
	SaveFiles int    `json:"save_files"`
	Error     string `json:"error,omitempty"`
}

func copyFileForVerify(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// VerifyBackupFile performs a restore drill on path in an isolated temp
// directory without touching the live database.
func (a *App) VerifyBackupFile(path string) BackupVerifyResult {
	ts := now()
	res := BackupVerifyResult{File: filepath.Base(path), CheckedAt: ts}
	fail := func(err error) BackupVerifyResult {
		res.OK = false
		res.Error = err.Error()
		return res
	}
	st, err := os.Stat(path)
	if err != nil {
		return fail(err)
	}
	res.Size = st.Size()
	if st.Size() == 0 {
		return fail(fmt.Errorf("backup file is empty"))
	}
	encrypted, err := backupcrypto.IsEncryptedBackupFile(path)
	if err != nil {
		return fail(err)
	}
	res.Encrypted = encrypted
	tmpDir, err := os.MkdirTemp("", "rmo-verify-*")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(tmpDir)
	dbPath := filepath.Join(tmpDir, "rmo.db")
	if encrypted {
		key := a.cfg.BackupEncryptionKey
		if key == "" {
			return fail(fmt.Errorf("backup is encrypted but no backup encryption key is configured"))
		}
		if _, err := backupcrypto.DecryptBackupFile(path, dbPath, key); err != nil {
			return fail(fmt.Errorf("decrypt backup: %w", err))
		}
	} else if err := copyFileForVerify(path, dbPath); err != nil {
		return fail(err)
	}
	tmpStore, err := OpenStore(tmpDir)
	if err != nil {
		return fail(fmt.Errorf("open backup database: %w", err))
	}
	defer tmpStore.Close()
	var integrity string
	if err := tmpStore.db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		return fail(fmt.Errorf("integrity check failed: %v %s", err, integrity))
	}
	users, err := tmpStore.CountUsers()
	if err != nil {
		return fail(err)
	}
	if users == 0 {
		return fail(fmt.Errorf("backup contains no user accounts"))
	}
	res.Users = users
	if err := tmpStore.rdb().QueryRow(`SELECT COUNT(*) FROM games WHERE deleted_at=0`).Scan(&res.Games); err != nil {
		return fail(fmt.Errorf("read games: %w", err))
	}
	if err := tmpStore.rdb().QueryRow(`SELECT COUNT(*) FROM save_files WHERE deleted_at IS NULL`).Scan(&res.SaveFiles); err != nil {
		return fail(fmt.Errorf("read save_files: %w", err))
	}
	res.OK = true
	return res
}

func (a *App) saveBackupVerifyResult(res BackupVerifyResult) {
	if data, err := json.Marshal(res); err == nil {
		_ = a.store.SetAppSetting(settingBackupLastVerify, string(data))
	}
}

func (a *App) lastBackupVerifyResult() (BackupVerifyResult, bool) {
	raw, err := a.store.GetAppSetting(settingBackupLastVerify)
	if err != nil || raw == "" {
		return BackupVerifyResult{}, false
	}
	var res BackupVerifyResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return BackupVerifyResult{}, false
	}
	return res, true
}

// verifyLatestBackup validates the newest automatic backup and persists the
// result for the admin overview.
func (a *App) verifyLatestBackup() (BackupVerifyResult, bool, error) {
	backups, err := listAutoBackups(a.backupDir())
	if err != nil {
		return BackupVerifyResult{}, false, err
	}
	if len(backups) == 0 {
		return BackupVerifyResult{}, false, nil
	}
	res := a.VerifyBackupFile(backups[len(backups)-1].path)
	a.saveBackupVerifyResult(res)
	return res, true, nil
}

func (a *App) verifyScheduledBackupAsync(path string) {
	if res := a.VerifyBackupFile(path); res.OK {
		log.Printf("backup verification passed: %s (%d users, %d games)", res.File, res.Users, res.Games)
		a.saveBackupVerifyResult(res)
	} else {
		log.Printf("backup verification failed: %s: %s", res.File, res.Error)
		a.saveBackupVerifyResult(res)
	}
}

func (a *App) handleAdminBackupVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	res, found, err := a.verifyLatestBackup()
	if err != nil {
		writeError(w, 500, "校验备份失败")
		return
	}
	if !found {
		writeError(w, 404, "没有可校验的备份")
		return
	}
	admin, _ := a.currentManagerUser(r)
	detail := "校验备份：" + res.File
	if !res.OK {
		detail = "校验备份失败：" + res.File + "（" + res.Error + "）"
	}
	a.audit(r, &admin, "", "backup_verify", detail)
	writeJSON(w, 200, res)
}
