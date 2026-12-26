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

func TestLegacyDatabaseUpgradesThroughVersionedMigrations(t *testing.T) {
	dir := testTempDir(t)
	dbPath := filepath.Join(dir, "rmo.db")

	legacy, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	legacySchema := []string{
		`CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user',
			disabled INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE save_files (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			game_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			data BLOB NOT NULL,
			size INTEGER NOT NULL,
			sha256 TEXT NOT NULL,
			version INTEGER NOT NULL DEFAULT 0,
			deleted_at INTEGER,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			UNIQUE(user_id, game_id, name)
		)`,
		`INSERT INTO users(username, password_hash, role, disabled, created_at) VALUES('legacy', 'hash', 'admin', 0, 1)`,
		`INSERT INTO save_files(user_id, game_id, name, data, size, sha256, version, created_at, updated_at)
			VALUES(1, 1, 'legacy.rpgsave', X'68656C6C6F', 5, 'legacy-sha', 0, 1, 1)`,
	}
	for _, stmt := range legacySchema {
		if _, err := legacy.Exec(stmt); err != nil {
			t.Fatalf("legacy schema: %v", err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	defer st.Close()

	var versions int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version IN (1, 2)`).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 2 {
		t.Fatalf("migrated legacy schema versions = %d, want 2", versions)
	}

	// Old tables get missing columns added by the baseline migration.
	userCols := map[string]bool{}
	rows, err := st.db.Query(`PRAGMA table_info(users)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		userCols[name] = true
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"totp_secret", "totp_enabled", "quota_bytes"} {
		if !userCols[col] {
			t.Errorf("legacy users table missing migrated column %s", col)
		}
	}

	// Legacy inline save blobs are moved into save_blobs and cleared in place.
	var blobSize int64
	var blobData []byte
	if err := st.db.QueryRow(`SELECT size, data FROM save_blobs WHERE sha256='legacy-sha'`).Scan(&blobSize, &blobData); err != nil {
		t.Fatalf("legacy blob missing from save_blobs: %v", err)
	}
	if blobSize != 5 || string(blobData) != "hello" {
		t.Fatalf("legacy blob = size %d data %q", blobSize, blobData)
	}
	var inlineLen int
	if err := st.db.QueryRow(`SELECT length(data) FROM save_files WHERE name='legacy.rpgsave'`).Scan(&inlineLen); err != nil {
		t.Fatal(err)
	}
	if inlineLen != 0 {
		t.Fatalf("legacy inline save data length = %d, want 0", inlineLen)
	}

	var idxCount int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_audit_logs_created'`).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 1 {
		t.Fatalf("legacy upgrade did not apply index migration: count=%d", idxCount)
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
