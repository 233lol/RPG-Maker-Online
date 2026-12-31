package app

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"rpgmaker-online/internal/backupcrypto"
)

const (
	autoBackupPrefix = "rmo-auto-"
	autoBackupLayout = "20060102-150405"
	maxRestoreBytes  = 1 << 30 // 1 GiB
)

type autoBackupFile struct {
	path      string
	ts        time.Time
	encrypted bool
}

func parseAutoBackupName(name string) (ts time.Time, encrypted bool, ok bool) {
	if !strings.HasPrefix(name, autoBackupPrefix) {
		return ts, false, false
	}
	rest := strings.TrimPrefix(name, autoBackupPrefix)
	switch {
	case strings.HasSuffix(rest, ".db.enc"):
		rest = strings.TrimSuffix(rest, ".db.enc")
		encrypted = true
	case strings.HasSuffix(rest, ".db"):
		rest = strings.TrimSuffix(rest, ".db")
	default:
		return ts, false, false
	}
	ts, err := time.ParseInLocation(autoBackupLayout, rest, time.Local)
	if err != nil {
		return ts, false, false
	}
	return ts, encrypted, true
}

// backupRuntimeState records the most recent scheduled backup attempt for the
// admin overview. It is process-local; existing backup files on disk are
// scanned as a fallback after restarts.
type backupRuntimeState struct {
	LastAttemptAt        int64
	LastSuccessAt        int64
	LastSuccessFile      string
	LastSuccessBytes     int64
	LastSuccessEncrypted bool
	LastError            string
	OffsiteLastAt        int64
	OffsiteLastKey       string
	OffsiteLastError     string
}

// BackupStatus is the backup health summary returned by the admin overview.
type BackupStatus struct {
	Enabled             bool   `json:"enabled"`
	IntervalHours       int    `json:"interval_hours"`
	LastBackupAt        int64  `json:"last_backup_at,omitempty"`
	LastBackupFile      string `json:"last_backup_file,omitempty"`
	LastBackupBytes     int64  `json:"last_backup_bytes,omitempty"`
	LastBackupEncrypted bool   `json:"last_backup_encrypted"`
	LastBackupError     string `json:"last_backup_error,omitempty"`
	EncryptionEnabled   bool   `json:"encryption_enabled"`
	OffsiteEnabled      bool   `json:"offsite_enabled"`
	OffsiteBucket       string `json:"offsite_bucket,omitempty"`
	OffsitePrefix       string `json:"offsite_prefix,omitempty"`
	OffsiteLastAt       int64  `json:"offsite_last_at,omitempty"`
	OffsiteLastKey      string `json:"offsite_last_key,omitempty"`
	OffsiteLastError    string `json:"offsite_last_error,omitempty"`
	Stale               bool   `json:"stale"`
	LastVerifyAt        int64  `json:"last_verified_at,omitempty"`
	LastVerifyOK        bool   `json:"last_verify_ok"`
	LastVerifyFile      string `json:"last_verify_file,omitempty"`
	LastVerifyError     string `json:"last_verify_error,omitempty"`
	LastVerifyUsers     int    `json:"last_verify_users,omitempty"`
	LastVerifyGames     int    `json:"last_verify_games,omitempty"`
}

func (a *App) backupDir() string {
	if a.cfg.BackupDir != "" {
		return a.cfg.BackupDir
	}
	return filepath.Join(a.cfg.DataDir, "backups")
}

func listAutoBackups(dir string) ([]autoBackupFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := []autoBackupFile{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ts, encrypted, ok := parseAutoBackupName(name)
		if !ok {
			continue
		}
		out = append(out, autoBackupFile{path: filepath.Join(dir, name), ts: ts, encrypted: encrypted})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ts.Before(out[j].ts) })
	return out, nil
}

// verifySQLiteBackup opens path read-only and checks that it is an intact
// SQLite database before it is published as a usable backup.
func verifySQLiteBackup(path string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return fmt.Errorf("integrity check: %s", integrity)
	}
	return nil
}

// RunScheduledBackup creates an automatic database backup when the configured
// interval has elapsed, prunes older local backups, optionally encrypts the new
// backup, uploads offsite when configured and records its status.
func (a *App) RunScheduledBackup(at time.Time) (string, error) {
	if a.cfg.BackupHours <= 0 {
		return "", nil
	}
	path, err := a.runScheduledBackup(at)
	if err != nil {
		a.recordBackupFailure(err)
	}
	return path, err
}

func (a *App) runScheduledBackup(at time.Time) (string, error) {
	dir := a.backupDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := a.ensureDiskSpaceAt(dir, a.databaseBytes()); err != nil {
		return "", fmt.Errorf("insufficient disk space for backup: %w", err)
	}
	backups, err := listAutoBackups(dir)
	if err != nil {
		return "", err
	}
	interval := time.Duration(a.cfg.BackupHours) * time.Hour
	if len(backups) > 0 && at.Sub(backups[len(backups)-1].ts) < interval {
		return "", nil
	}
	encrypted := strings.TrimSpace(a.cfg.BackupEncryptionKey) != ""
	ext := ".db"
	if encrypted {
		ext = ".db.enc"
	}
	name := autoBackupPrefix + at.Format(autoBackupLayout) + ext
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err == nil {
		// Same-second backup already exists; nothing to do.
		return path, nil
	}
	tmpPath := path + ".tmp"
	_ = os.Remove(tmpPath)
	if err := a.store.BackupTo(tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := verifySQLiteBackup(tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("backup validation failed: %w", err)
	}
	if encrypted {
		encPath := tmpPath + ".enc"
		_ = os.Remove(encPath)
		if _, err := backupcrypto.EncryptBackupFile(tmpPath, encPath, a.cfg.BackupEncryptionKey); err != nil {
			_ = os.Remove(tmpPath)
			_ = os.Remove(encPath)
			return "", fmt.Errorf("encrypt backup: %w", err)
		}
		_ = os.Remove(tmpPath)
		if err := os.Rename(encPath, path); err != nil {
			_ = os.Remove(encPath)
			return "", err
		}
	} else if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	backups = append(backups, autoBackupFile{path: path, ts: at, encrypted: encrypted})
	keep := a.cfg.BackupKeep
	if keep < 1 {
		keep = 1
	}
	for len(backups) > keep {
		old := backups[0]
		backups = backups[1:]
		_ = os.Remove(old.path)
		_ = os.Remove(old.path + "-wal")
		_ = os.Remove(old.path + "-shm")
	}
	fileName := filepath.Base(path)
	offsiteKey := ""
	var offsiteErr error
	if a.cfg.BackupS3Configured() && a.backupS3 != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		offsiteKey, offsiteErr = a.uploadBackupOffsite(ctx, path, fileName)
		cancel()
	}
	a.recordBackupResult(at, path, encrypted, offsiteKey, offsiteErr)
	if offsiteErr == nil {
		// Run a restore drill against the freshly published backup.
		a.verifyScheduledBackupAsync(path)
	}
	detail := "自动备份：" + fileName
	if encrypted {
		detail += "（已加密）"
	}
	if offsiteKey != "" {
		detail += "（已上传 S3：" + offsiteKey + "）"
	}
	if offsiteErr != nil {
		detail += "（S3 上传失败）"
	}
	a.store.AddAudit(nil, "", "backup_auto", detail, "")
	if offsiteErr != nil {
		return path, fmt.Errorf("backup offsite upload failed: %w", offsiteErr)
	}
	return path, nil
}

func (a *App) recordBackupFailure(err error) {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	ts := now()
	a.backupState.LastAttemptAt = ts
	a.backupState.LastError = err.Error()
}

func (a *App) recordBackupResult(at time.Time, path string, encrypted bool, offsiteKey string, offsiteErr error) {
	size := int64(0)
	if info, err := os.Stat(path); err == nil {
		size = info.Size()
	}
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	st := &a.backupState
	st.LastAttemptAt = now()
	st.LastSuccessAt = at.Unix()
	st.LastSuccessFile = filepath.Base(path)
	st.LastSuccessBytes = size
	st.LastSuccessEncrypted = encrypted
	st.LastError = ""
	if a.cfg.BackupS3Configured() {
		st.OffsiteLastAt = at.Unix()
		st.OffsiteLastKey = offsiteKey
		st.OffsiteLastError = ""
		if offsiteErr != nil {
			st.OffsiteLastError = offsiteErr.Error()
		}
	}
}

func (a *App) backupStatusView() BackupStatus {
	a.backupMu.Lock()
	st := a.backupState
	a.backupMu.Unlock()
	out := BackupStatus{
		Enabled:             a.cfg.BackupHours > 0,
		IntervalHours:       a.cfg.BackupHours,
		LastBackupAt:        st.LastSuccessAt,
		LastBackupFile:      st.LastSuccessFile,
		LastBackupBytes:     st.LastSuccessBytes,
		LastBackupEncrypted: st.LastSuccessEncrypted,
		LastBackupError:     st.LastError,
		EncryptionEnabled:   strings.TrimSpace(a.cfg.BackupEncryptionKey) != "",
		OffsiteEnabled:      a.cfg.BackupS3Configured(),
		OffsiteBucket:       a.cfg.BackupS3Bucket,
		OffsitePrefix:       normalizeObjectPrefix(a.cfg.BackupS3Prefix),
		OffsiteLastAt:       st.OffsiteLastAt,
		OffsiteLastKey:      st.OffsiteLastKey,
		OffsiteLastError:    st.OffsiteLastError,
	}
	if out.LastBackupAt == 0 {
		if backups, err := listAutoBackups(a.backupDir()); err == nil && len(backups) > 0 {
			last := backups[len(backups)-1]
			out.LastBackupAt = last.ts.Unix()
			out.LastBackupFile = filepath.Base(last.path)
			out.LastBackupEncrypted = last.encrypted
			if info, err := os.Stat(last.path); err == nil {
				out.LastBackupBytes = info.Size()
			}
		}
	}
	if out.Enabled {
		interval := time.Duration(a.cfg.BackupHours) * time.Hour
		out.Stale = out.LastBackupAt == 0 || time.Since(time.Unix(out.LastBackupAt, 0)) > 2*interval
	}
	if v, ok := a.lastBackupVerifyResult(); ok {
		out.LastVerifyAt = v.CheckedAt
		out.LastVerifyOK = v.OK
		out.LastVerifyFile = v.File
		out.LastVerifyError = v.Error
		out.LastVerifyUsers = v.Users
		out.LastVerifyGames = v.Games
	}
	return out
}

func (a *App) uploadBackupOffsite(ctx context.Context, path, fileName string) (string, error) {
	bucket := a.cfg.BackupS3Bucket
	prefix := normalizeObjectPrefix(a.cfg.BackupS3Prefix)
	key := fileName
	if prefix != "" {
		key = prefix + "/" + fileName
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if err := a.backupS3.Upload(ctx, bucket, key, f, st.Size()); err != nil {
		return "", err
	}
	if err := a.pruneOffsiteBackups(ctx); err != nil {
		log.Printf("prune offsite backups: %v", err)
	}
	return key, nil
}

func (a *App) pruneOffsiteBackups(ctx context.Context) error {
	prefix := normalizeObjectPrefix(a.cfg.BackupS3Prefix)
	listPrefix := ""
	if prefix != "" {
		listPrefix = prefix + "/"
	}
	objs, err := a.backupS3.ListAllObjects(ctx, a.cfg.BackupS3Bucket, listPrefix)
	if err != nil {
		return err
	}
	type offsiteItem struct {
		key string
		ts  time.Time
	}
	items := make([]offsiteItem, 0, len(objs))
	for _, obj := range objs {
		name := obj.Key
		if prefix != "" {
			if !strings.HasPrefix(name, prefix+"/") {
				continue
			}
			name = strings.TrimPrefix(name, prefix+"/")
		}
		// Only direct children of the configured prefix may be pruned.
		if name == "" || strings.Contains(name, "/") {
			continue
		}
		ts, _, ok := parseAutoBackupName(name)
		if !ok {
			continue
		}
		items = append(items, offsiteItem{key: obj.Key, ts: ts})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ts.Equal(items[j].ts) {
			return items[i].key < items[j].key
		}
		return items[i].ts.Before(items[j].ts)
	})
	keep := a.cfg.BackupKeep
	if keep < 1 {
		keep = 1
	}
	if len(items) <= keep {
		return nil
	}
	oldKeys := make([]string, 0, len(items)-keep)
	for _, item := range items[:len(items)-keep] {
		oldKeys = append(oldKeys, item.key)
	}
	return a.backupS3.DeleteObjects(ctx, a.cfg.BackupS3Bucket, oldKeys)
}

func (a *App) handleAdminRestore(w http.ResponseWriter, r *http.Request, admin User) {
	tmpDir, err := os.MkdirTemp("", "rmo-restore-*")
	if err != nil {
		writeError(w, 500, "创建恢复临时目录失败")
		return
	}
	defer os.RemoveAll(tmpDir)
	need := requestContentLengthNeed(r)
	if err := a.ensureDiskSpaceAt(tmpDir, need); err != nil {
		writeError(w, 507, "服务器磁盘空间不足，请清理空间后重试")
		return
	}
	if !a.checkDiskSpace(w, a.cfg.DataDir, need) {
		return
	}
	var limit int64 = maxRestoreBytes
	if lim := a.diskLimitedUploadBytes(a.cfg.DataDir, limit); lim < limit {
		limit = lim
	}
	if lim := a.diskLimitedUploadBytes(tmpDir, limit); lim < limit {
		limit = lim
	}
	if limit <= 0 {
		writeError(w, 507, "服务器磁盘空间不足，请清理空间后重试")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+1)
	dbPath := filepath.Join(tmpDir, "rmo.db")
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		writeError(w, 500, "创建恢复文件失败")
		return
	}
	written, copyErr := io.Copy(f, io.LimitReader(r.Body, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		writeError(w, 400, "读取备份文件失败")
		return
	}
	if written > limit {
		writeError(w, 413, "备份文件过大")
		return
	}
	if closeErr != nil {
		writeError(w, 500, "写入恢复文件失败")
		return
	}
	if written == 0 {
		writeError(w, 400, "备份文件为空")
		return
	}
	encrypted, encErr := backupcrypto.IsEncryptedBackupFile(dbPath)
	if encErr != nil {
		writeError(w, 400, "读取备份文件失败")
		return
	}
	if encrypted {
		if strings.TrimSpace(a.cfg.BackupEncryptionKey) == "" {
			writeError(w, 400, "备份文件已加密，但服务器未配置备份密钥")
			return
		}
		decPath := dbPath + ".dec"
		_ = os.Remove(decPath)
		if _, err := backupcrypto.DecryptBackupFile(dbPath, decPath, a.cfg.BackupEncryptionKey); err != nil {
			_ = os.Remove(decPath)
			writeError(w, 400, "备份文件解密失败（密钥不正确或文件已损坏）")
			return
		}
		_ = os.Remove(dbPath)
		if err := os.Rename(decPath, dbPath); err != nil {
			_ = os.Remove(decPath)
			writeError(w, 500, "写入恢复文件失败")
			return
		}
	}

	// Validate the upload as a SQLite database and migrate a working copy to
	// the current schema before touching the live database.
	tmpStore, err := OpenStore(tmpDir)
	if err != nil {
		writeError(w, 400, "备份文件不是有效的 SQLite 数据库")
		return
	}
	var integrity string
	if err := tmpStore.db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		tmpStore.Close()
		writeError(w, 400, "备份文件完整性校验失败")
		return
	}
	userCount, err := tmpStore.CountUsers()
	if err != nil {
		_ = tmpStore.Close()
		writeError(w, 400, "无法读取备份文件")
		return
	}
	if userCount == 0 {
		_ = tmpStore.Close()
		writeError(w, 400, "备份文件中没有任何用户账号")
		return
	}
	if err := a.validateBackupStorageSecrets(tmpStore); err != nil {
		_ = tmpStore.Close()
		writeError(w, 409, "备份文件中的存储后端凭据与当前存储密钥不匹配，请配置原存储密钥后再恢复")
		return
	}
	_ = tmpStore.Checkpoint()
	closeErr = tmpStore.Close()
	if closeErr != nil {
		writeError(w, 400, "无法读取备份文件")
		return
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	// Freeze maintenance/reporting jobs and prevent new uploads/packs from
	// starting while the database is replaced. Active jobs are canceled and we
	// wait for their goroutines before touching the live database.
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	a.cancelActiveJobsForRestore()
	if !a.waitBackgroundJobsForRestore(30 * time.Second) {
		writeError(w, 500, "后台任务未能及时停止，请稍后重试")
		return
	}
	if err := a.store.RestoreFromFile(dbPath); err != nil {
		writeError(w, 500, "恢复备份失败")
		return
	}
	a.restoreEpoch.Add(1)
	_ = a.store.ClearAllAuthSessions()
	a.clearCaches()
	a.encryptStoredSavesAsync()
	if a.primaryCache != nil {
		a.primaryCache.clear(true)
	}
	a.clearRuntimeJobsAfterRestore()
	if err := a.reloadBackends(); err != nil {
		log.Printf("reload storage backends after restore: %v", err)
	}
	detail := "从上传备份恢复数据库"
	if encrypted {
		detail = "从上传的加密备份恢复数据库"
	}
	a.audit(r, nil, admin.Username, "backup_restore", detail)
	writeJSON(w, 200, map[string]any{"ok": true, "relogin_required": true})
}

func (a *App) cancelActiveJobsForRestore() {
	a.uploadMu.Lock()
	uploadJobs := make([]*s3UploadJob, 0, len(a.uploadJobs))
	for _, job := range a.uploadJobs {
		uploadJobs = append(uploadJobs, job)
	}
	a.uploadMu.Unlock()
	for _, job := range uploadJobs {
		job.cancelJob()
	}

	a.packMu.Lock()
	packJobs := make([]*packJob, 0, len(a.packJobs))
	for _, job := range a.packJobs {
		packJobs = append(packJobs, job)
	}
	a.packMu.Unlock()
	for _, job := range packJobs {
		job.cancelJob()
	}

	a.archiveUploadMu.Lock()
	archiveJobs := make([]*archiveUploadJob, 0, len(a.archiveUploadJobs))
	for _, job := range a.archiveUploadJobs {
		archiveJobs = append(archiveJobs, job)
	}
	a.archiveUploadMu.Unlock()
	for _, job := range archiveJobs {
		job.cancelJob()
	}
	a.cancelAllGameScanJobs()
	a.cancelAllGameHealthJobs()
}

func (a *App) waitBackgroundJobsForRestore(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		a.jobWG.Wait()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func (a *App) clearRuntimeJobsAfterRestore() {
	a.uploadMu.Lock()
	a.uploadJobs = map[int64]*s3UploadJob{}
	a.uploadJobHistory = nil
	a.uploadMu.Unlock()

	a.packMu.Lock()
	a.packJobs = map[int64]*packJob{}
	a.packJobHistory = nil
	a.packMu.Unlock()

	a.archiveUploadMu.Lock()
	for _, session := range a.archiveUploadSessions {
		if session.tmpDir != "" {
			_ = os.RemoveAll(session.tmpDir)
		}
	}
	a.archiveUploadSessions = map[string]*archiveUploadSession{}
	a.archiveUploadJobs = map[string]*archiveUploadJob{}
	a.archiveUploadHistory = nil
	a.archiveUploadMu.Unlock()

	a.cancelAllGameScanJobs()
	a.healthJobsMu.Lock()
	a.healthJobs = map[string]*gameHealthJob{}
	a.healthJobsMu.Unlock()
	a.metaJobsMu.Lock()
	a.metaJobs = map[string]*metadataRefreshJob{}
	a.metaJobsMu.Unlock()
}

func schemaColumns(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, schema, table string) ([]string, error) {
	rows, err := q.QueryContext(ctx, fmt.Sprintf(`PRAGMA %s.table_info("%s")`, schema, table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := []string{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols = append(cols, name)
	}
	return cols, rows.Err()
}

// RestoreFromFile copies all application tables from a validated backup file
// into the live database. It pauses every write transaction through txGate for
// the whole swap so concurrent requests either complete before or wait after
// it, even when PostgreSQL uses a multi-connection write pool.
func (s *Store) RestoreFromFile(path string) error {
	s.txGate.Lock()
	defer s.txGate.Unlock()
	defer s.invalidateAllAppSettings()
	if s.isPostgres() {
		// withTx callers are already excluded by txGate, but direct SQL writes
		// (EXEC/QueryRow outside withTx) do not take txGate. Reserve all but one
		// connection of the write pool so queued direct writes wait until the
		// restore transaction has finished, while restore itself still has its
		// own connection to run on.
		held, err := s.reserveWritePoolConnections(context.Background())
		if err != nil {
			return err
		}
		defer func() {
			for _, conn := range held {
				_ = conn.Close()
			}
		}()
		return s.restorePostgresFromSQLite(path)
	}
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `PRAGMA foreign_keys=ON`)
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS restored`, path); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `DETACH DATABASE restored`)

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range backupTables {
		mainCols, err := schemaColumns(ctx, tx, "main", table)
		if err != nil {
			return err
		}
		restoredCols, err := schemaColumns(ctx, tx, "restored", table)
		if err != nil {
			return err
		}
		if len(restoredCols) == 0 {
			// A backup migrated to the current schema should have all tables;
			// skip copying if the table is truly absent.
			continue
		}
		available := map[string]bool{}
		for _, c := range restoredCols {
			available[c] = true
		}
		cols := make([]string, 0, len(mainCols))
		for _, c := range mainCols {
			if available[c] {
				cols = append(cols, c)
			}
		}
		if len(cols) == 0 {
			continue
		}
		quoted := make([]string, len(cols))
		for i, c := range cols {
			quoted[i] = `"` + strings.ReplaceAll(c, `"`, `""`) + `"`
		}
		colList := strings.Join(quoted, ",")
		if _, err := tx.ExecContext(ctx, `DELETE FROM main."`+table+`"`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO main."`+table+`" (`+colList+`) SELECT `+colList+` FROM restored."`+table+`"`); err != nil {
			return err
		}
	}
	if cols, err := schemaColumns(ctx, tx, "restored", "sqlite_sequence"); err == nil && len(cols) >= 2 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM main.sqlite_sequence`); err == nil {
			_, _ = tx.ExecContext(ctx, `INSERT INTO main.sqlite_sequence(name,seq) SELECT name,seq FROM restored.sqlite_sequence`)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateGameCache()
	s.clearRuntimeSessionCache()
	s.clearManagerSessionCache()
	s.invalidateAuditCount()
	s.invalidateEventCount()
	return nil
}

// ClearAllAuthSessions revokes all manager/runtime sessions and pending login
// challenges, e.g. after restoring a database backup.
func (s *Store) ClearAllAuthSessions() error {
	err := s.withTx(func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM sessions`,
			`DELETE FROM runtime_sessions`,
			`DELETE FROM launch_tickets`,
			`DELETE FROM login_challenges`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.clearRuntimeSessionCache()
	s.clearManagerSessionCache()
	return nil
}
