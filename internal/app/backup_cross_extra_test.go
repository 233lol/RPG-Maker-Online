package app

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

type stubQueryer struct {
	query string
	args  []any
	fn    func(query string, args []any) (*sql.Rows, error)
}

func (s *stubQueryer) Query(query string, args ...any) (*sql.Rows, error) {
	s.query = query
	s.args = args
	return s.fn(query, args)
}

type stubExecer struct {
	query string
	args  []any
	err   error
}

func (s *stubExecer) Exec(query string, args ...any) (sql.Result, error) {
	s.query = query
	s.args = args
	return nil, s.err
}

func TestTableColumnsPostgresBranchAndErrors(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	q := &stubQueryer{fn: func(query string, args []any) (*sql.Rows, error) {
		return st.db.Query(`SELECT 'id' AS column_name UNION ALL SELECT 'name' UNION ALL SELECT 'data'`)
	}}
	cols, err := tableColumns(q, true, "users")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cols, ",") != "id,name,data" {
		t.Fatalf("postgres columns = %v", cols)
	}
	if !strings.Contains(q.query, "information_schema.columns") || len(q.args) != 1 || q.args[0] != "users" {
		t.Fatalf("unexpected postgres column query=%q args=%v", q.query, q.args)
	}

	boom := errors.New("query boom")
	_, err = tableColumns(&stubQueryer{fn: func(string, []any) (*sql.Rows, error) { return nil, boom }}, true, "users")
	if !errors.Is(err, boom) {
		t.Fatalf("postgres query error = %v", err)
	}
	// One selected column scanned into a string should fail when the row has two.
	_, err = tableColumns(&stubQueryer{fn: func(string, []any) (*sql.Rows, error) {
		return st.db.Query(`SELECT 'first','second'`)
	}}, true, "users")
	if err == nil {
		t.Fatal("postgres column scan error was not propagated")
	}
	// SQLite query and scan errors.
	_, err = tableColumns(&stubQueryer{fn: func(string, []any) (*sql.Rows, error) { return nil, boom }}, false, "users")
	if !errors.Is(err, boom) {
		t.Fatalf("sqlite query error = %v", err)
	}
	_, err = tableColumns(&stubQueryer{fn: func(string, []any) (*sql.Rows, error) {
		return st.db.Query(`SELECT 'only-one-column'`)
	}}, false, "users")
	if err == nil {
		t.Fatal("sqlite scan error was not propagated")
	}
}

func TestCopyTableRowsBranches(t *testing.T) {
	src, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	if _, err := src.db.Exec(`CREATE TABLE sample(id INTEGER PRIMARY KEY, name TEXT, extra TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := src.db.Exec(`INSERT INTO sample(id,name,extra) VALUES(1,'alice','x'),(2,'bob','y')`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.db.Exec(`CREATE TABLE sample(id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := copyTableRows(src.db, false, dst.db, false, "sample"); err != nil {
		t.Fatalf("copy shared columns: %v", err)
	}
	var count int
	if err := dst.db.QueryRow(`SELECT COUNT(*) FROM sample WHERE name IN ('alice','bob')`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("copied rows = %d err=%v", count, err)
	}

	// No shared columns is a no-op.
	if _, err := dst.db.Exec(`CREATE TABLE disjoint(a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := src.db.Exec(`CREATE TABLE disjoint(b INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if err := copyTableRows(src.db, false, dst.db, false, "disjoint"); err != nil {
		t.Fatalf("disjoint copy: %v", err)
	}

	// Missing tables have no shared columns and are treated as a no-op.
	if err := copyTableRows(src.db, false, dst.db, false, "does_not_exist"); err != nil {
		t.Fatalf("missing table copy = %v", err)
	}

	// Destination columns error via a combined stub.
	type fakeDst struct {
		*stubQueryer
		*stubExecer
	}
	failDst := &fakeDst{
		stubQueryer: &stubQueryer{fn: func(string, []any) (*sql.Rows, error) { return nil, errors.New("dst boom") }},
		stubExecer:  &stubExecer{},
	}
	if err := copyTableRows(src.db, false, failDst, false, "sample"); err == nil || !strings.Contains(err.Error(), "dst boom") {
		t.Fatalf("destination column error = %v", err)
	}
	failSrc := &stubQueryer{fn: func(string, []any) (*sql.Rows, error) { return nil, errors.New("src boom") }}
	if err := copyTableRows(failSrc, false, dst.db, false, "sample"); err == nil || !strings.Contains(err.Error(), "src boom") {
		t.Fatalf("source column error = %v", err)
	}

	// Write failure from the destination execer.
	if _, err := dst.db.Exec(`CREATE TABLE checked(a INTEGER CHECK(a > 0))`); err != nil {
		t.Fatal(err)
	}
	if _, err := src.db.Exec(`CREATE TABLE checked(a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := src.db.Exec(`INSERT INTO checked(a) VALUES(-1)`); err != nil {
		t.Fatal(err)
	}
	if err := copyTableRows(src.db, false, dst.db, false, "checked"); err == nil || !strings.Contains(err.Error(), "write checked") {
		t.Fatalf("destination write error = %v", err)
	}

	// Source read error after columns succeed: stub returns a real rows for
	// PRAGMA table_info and fails on the SELECT.
	readFail := &stubQueryer{fn: nil}
	readFail.fn = func(query string, args []any) (*sql.Rows, error) {
		if strings.HasPrefix(query, "PRAGMA") {
			return src.db.Query(query, args...)
		}
		return nil, errors.New("read boom")
	}
	if err := copyTableRows(readFail, false, dst.db, false, "sample"); err == nil || !strings.Contains(err.Error(), "read boom") {
		t.Fatalf("source read error = %v", err)
	}

	// Scan error during row iteration: return a row with the wrong column
	// count for the shared-column SELECT.
	scanFail := &stubQueryer{}
	scanFail.fn = func(query string, args []any) (*sql.Rows, error) {
		if strings.HasPrefix(query, "PRAGMA") {
			return src.db.Query(query, args...)
		}
		return src.db.Query(`SELECT 1, 2, 3`)
	}
	// Source declares 3 cols, destination has 2 -> selected cols = 2, but the
	// stub returns 3 values and Scan into 2 destinations fails.
	if err := copyTableRows(scanFail, false, dst.db, false, "sample"); err == nil || !strings.Contains(err.Error(), "scan sample") {
		t.Fatalf("source scan error = %v", err)
	}

}

func TestCopyBackupTablesIntoMigratedSQLiteReplacesMigrations(t *testing.T) {
	src, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if _, err := src.db.Exec(`INSERT INTO app_settings(key,value) VALUES('k','v')`); err != nil {
		t.Fatal(err)
	}
	tx, err := dst.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM schema_migrations`); err != nil {
		t.Fatal(err)
	}
	for _, table := range backupTables {
		if err := copyTableRows(src.db, false, tx, false, table); err != nil {
			tx.Rollback()
			t.Fatalf("copy %s: %v", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := dst.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil || count != len(schemaMigrations) {
		t.Fatalf("schema_migrations rows = %d err=%v", count, err)
	}
	var value string
	if err := dst.db.QueryRow(`SELECT value FROM app_settings WHERE key='k'`).Scan(&value); err != nil || value != "v" {
		t.Fatalf("app_settings copied = %q err=%v", value, err)
	}
}

func TestBackupCrossEarlyErrors(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	existing := t.TempDir()
	if err := st.backupPostgresToSQLite(existing); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("existing backup destination error = %v", err)
	}
	// restorePostgresFromSQLite from a real SQLite backup on the SQLite store
	// fails when it tries PostgreSQL-only information_schema queries, and must
	// roll back without damaging the store.
	src, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(t.TempDir(), "b.db")
	if err := src.BackupTo(backupPath); err != nil {
		src.Close()
		t.Fatal(err)
	}
	src.Close()
	if err := st.restorePostgresFromSQLite(backupPath); err == nil {
		t.Fatal("restorePostgresFromSQLite unexpectedly succeeded on SQLite store")
	}
	// The failed restore rolled back, leaving existing data intact.
	if _, err := st.CountUsers(); err != nil {
		t.Fatalf("store unusable after rolled-back restore: %v", err)
	}
}
