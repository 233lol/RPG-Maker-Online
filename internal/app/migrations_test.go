package app

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSchemaMigrationsAppliedAndIdempotent(t *testing.T) {
	dir := testTempDir(t)
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	rows, err := st.db.Query(`SELECT version, name, applied_at FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		version   int
		name      string
		appliedAt int64
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.version, &r.name, &r.appliedAt); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(schemaMigrations) {
		t.Fatalf("schema_migrations rows = %+v, want %d rows", got, len(schemaMigrations))
	}
	for i, m := range schemaMigrations {
		if got[i].version != m.Version || got[i].name != m.Name || got[i].appliedAt <= 0 {
			t.Fatalf("schema_migrations[%d] = %+v, want version=%d name=%q", i, got[i], m.Version, m.Name)
		}
	}
	if latest := latestSchemaVersion(); got[len(got)-1].version != latest {
		t.Fatalf("last applied version = %d, want latest %d", got[len(got)-1].version, latest)
	}
	var idxCount int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_audit_logs_created'`).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 1 {
		t.Fatalf("idx_audit_logs_created count = %d, want 1", idxCount)
	}

	// Re-running migrations must be a no-op and must not duplicate version rows.
	if err := st.migrate(); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var count int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != len(schemaMigrations) {
		t.Fatalf("schema_migrations count after re-run = %d, want %d", count, len(schemaMigrations))
	}
}

func TestNewerSchemaVersionIsRejected(t *testing.T) {
	dir := testTempDir(t)
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.db.Exec(`INSERT INTO schema_migrations(version, name, applied_at) VALUES(?,?,?)`, latestSchemaVersion()+1, "future", now()); err != nil {
		t.Fatal(err)
	}
	err = st.migrate()
	if err == nil || !strings.Contains(err.Error(), "newer than this binary supports") {
		t.Fatalf("migrate with future schema = %v, want unsupported-version error", err)
	}
}

func TestOpenStoreRejectsNewerSchemaVersion(t *testing.T) {
	dir := testTempDir(t)
	dbPath := filepath.Join(dir, "rmo.db")
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL DEFAULT '', applied_at INTEGER NOT NULL);
		INSERT INTO schema_migrations(version, name, applied_at) VALUES(?, 'future', 1)`, latestSchemaVersion()+1)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := OpenStore(dir); err == nil || !strings.Contains(err.Error(), "newer than this binary supports") {
		t.Fatalf("OpenStore with future schema = %v, want unsupported-version error", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rmo.db")); err != nil {
		t.Fatalf("newer schema database should be left on disk: %v", err)
	}
}
