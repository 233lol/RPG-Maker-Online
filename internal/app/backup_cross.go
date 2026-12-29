package app

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"strings"
)

// backupTables lists all application tables in dependency order (parents before
// children) so logical backup/restore can copy them with foreign keys enabled.
var backupTables = []string{
	"schema_migrations",
	"app_settings",
	"storage_backends",
	"users",
	"user_avatars",
	"access_tokens",
	"login_challenges",
	"sessions",
	"games",
	"game_collections",
	"game_collection_items",
	"game_images",
	"game_sources",
	"game_tags",
	"game_source_pages",
	"user_games",
	"user_achievements",
	"game_access",
	"user_groups",
	"user_group_members",
	"game_group_access",
	"launch_tickets",
	"runtime_sessions",
	"save_files",
	"save_revisions",
	"game_events",
	"save_snapshots",
	"save_snapshot_files",
	"save_blobs",
	"audit_logs",
	"playtime_daily",
	"game_covers",
	"runtime_prefs",
	"global_runtime_prefs",
	"game_storage",
	"game_storage_history",
	"game_reviews",
	"announcements",
	"upload_sessions",
	"archive_upload_sessions",
	"game_content_versions",
	"game_health",
	"game_content_backups",
}

var sequenceIDTables = []string{
	"storage_backends",
	"users",
	"user_avatars",
	"access_tokens",
	"games",
	"game_collections",
	"game_collection_items",
	"game_images",
	"game_sources",
	"game_content_versions",
	"game_content_backups",
	"user_groups",
	"game_collections",
	"game_storage_history",
	"save_files",
	"save_revisions",
	"game_events",
	"save_snapshots",
	"audit_logs",
	"announcements",
}

type sqlQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

type sqlQueryExecer interface {
	sqlQueryer
	sqlExecer
}

func quoteSQLIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func tableColumns(q sqlQueryer, postgres bool, table string) ([]string, error) {
	if postgres {
		rows, err := q.Query(`SELECT column_name FROM information_schema.columns
			WHERE table_schema=current_schema() AND table_name=? ORDER BY ordinal_position`, table)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		cols := []string{}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			cols = append(cols, name)
		}
		return cols, rows.Err()
	}
	rows, err := q.Query(`PRAGMA table_info(` + quoteSQLIdent(table) + `)`)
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

// copyTableRows copies the intersection of source and destination columns.
func copyTableRows(src sqlQueryer, srcPG bool, dst sqlQueryExecer, dstPG bool, table string) error {
	srcCols, err := tableColumns(src, srcPG, table)
	if err != nil {
		return fmt.Errorf("columns %s: %w", table, err)
	}
	dstCols, err := tableColumns(dst, dstPG, table)
	if err != nil {
		return fmt.Errorf("columns %s: %w", table, err)
	}
	dstSet := map[string]bool{}
	for _, c := range dstCols {
		dstSet[strings.ToLower(c)] = true
	}
	cols := make([]string, 0, len(srcCols))
	for _, c := range srcCols {
		if dstSet[strings.ToLower(c)] {
			cols = append(cols, c)
		}
	}
	if len(cols) == 0 {
		return nil
	}
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = quoteSQLIdent(c)
	}
	colList := strings.Join(quoted, ",")
	rows, err := src.Query(`SELECT ` + colList + ` FROM ` + quoteSQLIdent(table))
	if err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	defer rows.Close()
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",")
	insertSQL := `INSERT INTO ` + quoteSQLIdent(table) + ` (` + colList + `) VALUES(` + placeholders + `)`
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("scan %s: %w", table, err)
		}
		if _, err := dst.Exec(insertSQL, vals...); err != nil {
			return fmt.Errorf("write %s: %w", table, err)
		}
	}
	return rows.Err()
}

// backupPostgresToSQLite exports every application table from PostgreSQL into a
// standalone SQLite database file, preserving the same backup format used for
// SQLite deployments.
func (s *Store) backupPostgresToSQLite(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("backup destination already exists: %s", path)
	}
	readTx, err := s.beginReadTx()
	if err != nil {
		return err
	}
	defer readTx.Rollback()

	tmpDir, err := os.MkdirTemp("", "rmo-pg-backup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	dst, err := OpenStore(tmpDir)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			dst.Close()
		}
	}()

	writeTx, err := dst.db.Begin()
	if err != nil {
		return err
	}
	// OpenStore already migrated the fresh SQLite destination and recorded the
	// current schema version. Clear it so the source rows can be copied without
	// a primary-key conflict and the backup keeps the source metadata.
	if _, err := writeTx.Exec(`DELETE FROM schema_migrations`); err != nil {
		writeTx.Rollback()
		return err
	}
	for _, table := range backupTables {
		if err := copyTableRows(readTx, true, writeTx, false, table); err != nil {
			writeTx.Rollback()
			return err
		}
	}
	if err := writeTx.Commit(); err != nil {
		return err
	}
	if err := dst.Checkpoint(); err != nil {
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	closed = true

	src, err := os.Open(dst.dbPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dstFile, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dstFile, src); err != nil {
		dstFile.Close()
		os.Remove(path)
		return err
	}
	return dstFile.Close()
}

// reserveWritePoolConnections checks out all but one connection of the write
// pool. While the returned connections stay open, any other code that tries to
// use the write pool blocks; restorePostgresFromSQLite can still acquire the
// single remaining connection for its transaction.
func (s *Store) reserveWritePoolConnections(ctx context.Context) ([]*sql.Conn, error) {
	maxConns := s.db.Stats().MaxOpenConnections
	if maxConns <= 1 {
		return nil, nil
	}
	held := make([]*sql.Conn, 0, maxConns-1)
	for len(held) < maxConns-1 {
		conn, err := s.db.Conn(ctx)
		if err != nil {
			for _, c := range held {
				_ = c.Close()
			}
			return nil, err
		}
		held = append(held, conn)
	}
	return held, nil
}

// restorePostgresFromSQLite replaces all application rows in PostgreSQL with
// the contents of a validated SQLite backup file.
func (s *Store) restorePostgresFromSQLite(path string) error {
	src, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return err
	}
	defer src.Close()
	src.SetMaxOpenConns(1)

	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i := len(backupTables) - 1; i >= 0; i-- {
		if _, err := tx.Exec(`DELETE FROM ` + quoteSQLIdent(backupTables[i])); err != nil {
			return err
		}
	}
	for _, table := range backupTables {
		if err := copyTableRows(src, false, tx, true, table); err != nil {
			return err
		}
	}
	for _, table := range sequenceIDTables {
		var seq any
		if err := tx.QueryRow(`SELECT setval(pg_get_serial_sequence('` + table + `', 'id'),
			COALESCE((SELECT MAX(id) FROM ` + quoteSQLIdent(table) + `), 0) + 1, false)`).Scan(&seq); err != nil {
			return err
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
