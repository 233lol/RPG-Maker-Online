package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	autoBackupPrefix = "rmo-auto-"
	autoBackupLayout = "20060102-150405"
	maxRestoreBytes  = 1 << 30 // 1 GiB
)

type autoBackupFile struct {
	path string
	ts   time.Time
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
		if !strings.HasPrefix(name, autoBackupPrefix) || !strings.HasSuffix(name, ".db") {
			continue
		}
		tsText := strings.TrimSuffix(strings.TrimPrefix(name, autoBackupPrefix), ".db")
		ts, err := time.ParseInLocation(autoBackupLayout, tsText, time.Local)
		if err != nil {
			continue
		}
		out = append(out, autoBackupFile{path: filepath.Join(dir, name), ts: ts})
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
// interval has elapsed and prunes older automatic backups to BackupKeep.
func (a *App) RunScheduledBackup(at time.Time) (string, error) {
	if a.cfg.BackupHours <= 0 {
		return "", nil
	}
	dir := a.backupDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	backups, err := listAutoBackups(dir)
	if err != nil {
		return "", err
	}
	interval := time.Duration(a.cfg.BackupHours) * time.Hour
	if len(backups) > 0 && at.Sub(backups[len(backups)-1].ts) < interval {
		return "", nil
	}
	name := autoBackupPrefix + at.Format(autoBackupLayout) + ".db"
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
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	backups = append(backups, autoBackupFile{path: path, ts: at})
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
	a.store.AddAudit(nil, "", "backup_auto", "自动备份："+fileName, "")
	return path, nil
}

func (a *App) handleAdminRestore(w http.ResponseWriter, r *http.Request, admin User) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRestoreBytes+1)
	tmpDir, err := os.MkdirTemp("", "rmo-restore-*")
	if err != nil {
		writeError(w, 500, "创建恢复临时目录失败")
		return
	}
	defer os.RemoveAll(tmpDir)
	dbPath := filepath.Join(tmpDir, "rmo.db")
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		writeError(w, 500, "创建恢复文件失败")
		return
	}
	written, copyErr := io.Copy(f, io.LimitReader(r.Body, maxRestoreBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		writeError(w, 400, "读取备份文件失败")
		return
	}
	if written > maxRestoreBytes {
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
	_ = tmpStore.Checkpoint()
	closeErr = tmpStore.Close()
	if err != nil || closeErr != nil {
		writeError(w, 400, "无法读取备份文件")
		return
	}
	if userCount == 0 {
		writeError(w, 400, "备份文件中没有任何用户账号")
		return
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	if err := a.store.RestoreFromFile(dbPath); err != nil {
		writeError(w, 500, "恢复备份失败")
		return
	}
	_ = a.store.ClearAllAuthSessions()
	a.clearCaches()
	a.audit(r, nil, admin.Username, "backup_restore", "从上传备份恢复数据库")
	writeJSON(w, 200, map[string]any{"ok": true, "relogin_required": true})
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
	if s.isPostgres() {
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
	s.invalidateAuditCount()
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
	return nil
}
