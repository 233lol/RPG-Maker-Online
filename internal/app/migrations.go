package app

import (
	"database/sql"
	"fmt"
	"strings"
)

// schemaMigrations are forward-only schema changes applied in order. Version 1
// is the idempotent baseline (CREATE TABLE IF NOT EXISTS plus ensureColumn for
// columns added before the version table existed), so databases created by
// older releases upgrade seamlessly and record version 1 on first start.
type schemaMigration struct {
	Version int
	Name    string
	Apply   func(s *Store, q sqlExecutor, pg bool) error
}

var schemaMigrations = []schemaMigration{
	{Version: 1, Name: "baseline schema", Apply: (*Store).migrateBaseline},
	{Version: 2, Name: "audit log created_at index", Apply: applyAuditLogIndexMigration},
	{Version: 3, Name: "game localization tags and source pages", Apply: applyGameLocalizationMigration},
	{Version: 4, Name: "game content versions", Apply: applyGameContentVersionsMigration},
	{Version: 5, Name: "game health", Apply: applyGameHealthMigration},
	{Version: 6, Name: "game soft delete", Apply: applyGameSoftDeleteMigration},
	{Version: 7, Name: "game content backups", Apply: applyGameContentBackupsMigration},
	{Version: 8, Name: "content version notes and backup metadata", Apply: applyGameContentMetadataMigration},
}

func applyGameContentMetadataMigration(s *Store, q sqlExecutor, pg bool) error {
	cols := []struct {
		table string
		name  string
		ddl   string
	}{
		{"game_content_versions", "note", "TEXT NOT NULL DEFAULT ''"},
		{"game_content_versions", "locked", "INTEGER NOT NULL DEFAULT 0"},
		{"game_content_backups", "source_version", "TEXT NOT NULL DEFAULT ''"},
		{"game_content_backups", "source_fingerprint", "TEXT NOT NULL DEFAULT ''"},
		{"game_content_backups", "note", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, c := range cols {
		if err := s.ensureColumn(q, pg, c.table, c.name, c.ddl); err != nil {
			return err
		}
	}
	return nil
}

func applyGameContentBackupsMigration(_ *Store, q sqlExecutor, pg bool) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS game_content_backups (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			storage_kind TEXT NOT NULL DEFAULT '',
			root_path TEXT NOT NULL DEFAULT '',
			web_root TEXT NOT NULL DEFAULT '',
			web_prefix TEXT NOT NULL DEFAULT '',
			backend_id INTEGER NOT NULL DEFAULT 0,
			backup_file TEXT NOT NULL DEFAULT '',
			size INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_game_content_backups_game ON game_content_backups(game_id, id)`,
	}
	if pg {
		for i := range stmts {
			stmts[i] = postgresDDL(stmts[i])
		}
	}
	for _, stmt := range stmts {
		if _, err := q.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func applyGameSoftDeleteMigration(s *Store, q sqlExecutor, pg bool) error {
	if err := s.ensureColumn(q, pg, "games", "deleted_at", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if _, err := q.Exec(`CREATE INDEX IF NOT EXISTS idx_games_deleted_at ON games(deleted_at)`); err != nil {
		return err
	}
	return nil
}

func applyGameHealthMigration(_ *Store, q sqlExecutor, pg bool) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS game_health (
			game_id INTEGER PRIMARY KEY REFERENCES games(id) ON DELETE CASCADE,
			status TEXT NOT NULL DEFAULT '',
			message TEXT NOT NULL DEFAULT '',
			checked_at INTEGER NOT NULL DEFAULT 0
		)`,
	}
	if pg {
		for i := range stmts {
			stmts[i] = postgresDDL(stmts[i])
		}
	}
	for _, stmt := range stmts {
		if _, err := q.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func applyGameContentVersionsMigration(_ *Store, q sqlExecutor, pg bool) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS game_content_versions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			fingerprint TEXT NOT NULL,
			engine TEXT NOT NULL DEFAULT '',
			version TEXT NOT NULL DEFAULT '',
			file_count INTEGER NOT NULL DEFAULT 0,
			total_bytes INTEGER NOT NULL DEFAULT 0,
			files_json TEXT NOT NULL DEFAULT '[]',
			reason TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_game_content_versions_game ON game_content_versions(game_id, id)`,
	}
	if pg {
		for i := range stmts {
			stmts[i] = postgresDDL(stmts[i])
		}
	}
	for _, stmt := range stmts {
		if _, err := q.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

const schemaMigrationsDDL = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	applied_at INTEGER NOT NULL
)`

func latestSchemaVersion() int {
	if len(schemaMigrations) == 0 {
		return 0
	}
	return schemaMigrations[len(schemaMigrations)-1].Version
}

type sqlExecutor interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// migrate applies pending schema migrations inside a transaction. Existing
// databases without schema_migrations run the idempotent baseline first; a
// database newer than this binary is rejected instead of being modified.
func (s *Store) migrate() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.migrateWith(tx, s.isPostgres()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateWith(q sqlExecutor, pg bool) error {
	ddl := schemaMigrationsDDL
	if pg {
		ddl = postgresDDL(ddl)
	}
	if _, err := q.Exec(ddl); err != nil {
		return fmt.Errorf("migrate schema_migrations: %w", err)
	}
	rows, err := q.Query(`SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return fmt.Errorf("migrate read schema_migrations: %w", err)
	}
	applied := map[int]bool{}
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return fmt.Errorf("migrate read schema_migrations: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("migrate read schema_migrations: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("migrate read schema_migrations: %w", err)
	}
	known := make(map[int]bool, len(schemaMigrations))
	for _, m := range schemaMigrations {
		known[m.Version] = true
	}
	for version := range applied {
		if !known[version] {
			return fmt.Errorf("database schema version %d is newer than this binary supports (max %d)", version, latestSchemaVersion())
		}
	}
	for _, m := range schemaMigrations {
		if applied[m.Version] {
			continue
		}
		if err := m.Apply(s, q, pg); err != nil {
			return fmt.Errorf("migration %d (%s): %w", m.Version, m.Name, err)
		}
		if _, err := q.Exec(`INSERT INTO schema_migrations(version,name,applied_at) VALUES(?,?,?)`, m.Version, m.Name, now()); err != nil {
			return fmt.Errorf("record migration %d (%s): %w", m.Version, m.Name, err)
		}
	}
	return nil
}

func applyAuditLogIndexMigration(_ *Store, q sqlExecutor, pg bool) error {
	stmt := `CREATE INDEX IF NOT EXISTS idx_audit_logs_created ON audit_logs(created_at)`
	if pg {
		stmt = postgresDDL(stmt)
	}
	if _, err := q.Exec(stmt); err != nil {
		return err
	}
	return nil
}

func applyGameLocalizationMigration(_ *Store, q sqlExecutor, pg bool) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS game_tags (
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			tag_key TEXT NOT NULL,
			lang TEXT NOT NULL,
			name TEXT NOT NULL,
			position INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (game_id, tag_key, lang)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_game_tags_key ON game_tags(tag_key)`,
		`CREATE TABLE IF NOT EXISTS game_source_pages (
			game_id INTEGER PRIMARY KEY REFERENCES games(id) ON DELETE CASCADE,
			source TEXT NOT NULL DEFAULT '',
			source_key TEXT NOT NULL DEFAULT '',
			source_url TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL DEFAULT '{}',
			fetched_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		)`,
	}
	if pg {
		for i := range stmts {
			stmts[i] = postgresDDL(stmts[i])
		}
	}
	for _, stmt := range stmts {
		if _, err := q.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) migrateBaseline(q sqlExecutor, pg bool) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user',
			disabled INTEGER NOT NULL DEFAULT 0,
			totp_secret TEXT NOT NULL DEFAULT '',
			totp_enabled INTEGER NOT NULL DEFAULT 0,
			totp_recovery TEXT NOT NULL DEFAULT '',
			totp_last_counter INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS login_challenges (
			token_hash TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			expires_at INTEGER NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token_hash TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			expires_at INTEGER NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS app_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS storage_backends (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			kind TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			config TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS games (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			key TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			engine TEXT NOT NULL,
			root_path TEXT NOT NULL UNIQUE,
			web_root TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			version TEXT NOT NULL DEFAULT '',
			icon_path TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '',
			developer TEXT NOT NULL DEFAULT '',
			publisher TEXT NOT NULL DEFAULT '',
			release_date TEXT NOT NULL DEFAULT '',
			source_url TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			meta_json TEXT NOT NULL DEFAULT '{}',
			runtime_config TEXT NOT NULL DEFAULT '',
			access_mode TEXT NOT NULL DEFAULT 'public',
			storage_kind TEXT NOT NULL DEFAULT 'local',
			s3_bucket TEXT NOT NULL DEFAULT '',
			s3_prefix TEXT NOT NULL DEFAULT '',
			web_prefix TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS game_sources (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			label TEXT NOT NULL DEFAULT '',
			source_key TEXT NOT NULL,
			storage_kind TEXT NOT NULL DEFAULT 'local',
			storage_backend_id INTEGER NOT NULL DEFAULT 0,
			root_path TEXT NOT NULL DEFAULT '',
			web_root TEXT NOT NULL DEFAULT '',
			s3_bucket TEXT NOT NULL DEFAULT '',
			s3_prefix TEXT NOT NULL DEFAULT '',
			web_prefix TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			UNIQUE(game_id, source_key)
		)`,
		`CREATE TABLE IF NOT EXISTS user_games (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			favorite INTEGER NOT NULL DEFAULT 0,
			last_played_at INTEGER,
			play_count INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (user_id, game_id)
		)`,
		`CREATE TABLE IF NOT EXISTS game_access (
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			created_at INTEGER NOT NULL,
			PRIMARY KEY (game_id, user_id)
		)`,
		`CREATE TABLE IF NOT EXISTS user_groups (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			note TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS user_group_members (
			group_id INTEGER NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			created_at INTEGER NOT NULL,
			PRIMARY KEY (group_id, user_id)
		)`,
		`CREATE TABLE IF NOT EXISTS game_group_access (
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			group_id INTEGER NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
			created_at INTEGER NOT NULL,
			PRIMARY KEY (game_id, group_id)
		)`,
		`CREATE TABLE IF NOT EXISTS launch_tickets (
			ticket_hash TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			expires_at INTEGER NOT NULL,
			used_at INTEGER
		)`,
		`CREATE TABLE IF NOT EXISTS runtime_sessions (
			token_hash TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			expires_at INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS save_files (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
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
		`CREATE TABLE IF NOT EXISTS save_revisions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			save_file_id INTEGER NOT NULL REFERENCES save_files(id) ON DELETE CASCADE,
			version INTEGER NOT NULL,
			data BLOB NOT NULL,
			size INTEGER NOT NULL,
			sha256 TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			UNIQUE(save_file_id, version)
		)`,
		`CREATE TABLE IF NOT EXISTS game_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			level TEXT NOT NULL,
			message TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS save_snapshots (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			file_count INTEGER NOT NULL,
			total_size INTEGER NOT NULL,
			auto INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS save_snapshot_files (
			snapshot_id INTEGER NOT NULL REFERENCES save_snapshots(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			data BLOB NOT NULL,
			size INTEGER NOT NULL,
			sha256 TEXT NOT NULL,
			version INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (snapshot_id, name)
		)`,
		`CREATE TABLE IF NOT EXISTS save_blobs (
			sha256 TEXT PRIMARY KEY,
			data BLOB NOT NULL,
			size INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS audit_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			username TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			ip TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS playtime_daily (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			day TEXT NOT NULL,
			seconds INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (user_id, game_id, day)
		)`,
		`CREATE TABLE IF NOT EXISTS game_covers (
			game_id INTEGER PRIMARY KEY REFERENCES games(id) ON DELETE CASCADE,
			data BLOB NOT NULL,
			content_type TEXT NOT NULL,
			size INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS runtime_prefs (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			prefs TEXT NOT NULL DEFAULT '{}',
			version INTEGER NOT NULL DEFAULT 1,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (user_id, game_id)
		)`,
		`CREATE TABLE IF NOT EXISTS global_runtime_prefs (
			user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			prefs TEXT NOT NULL DEFAULT '{}',
			version INTEGER NOT NULL DEFAULT 1,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS game_storage (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			storage_key TEXT NOT NULL,
			value TEXT NOT NULL,
			version INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (user_id, game_id, storage_key)
		)`,
		`CREATE TABLE IF NOT EXISTS game_reviews (
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			rating INTEGER NOT NULL,
			comment TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (game_id, user_id)
		)`,
		`CREATE TABLE IF NOT EXISTS announcements (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			body TEXT NOT NULL,
			level TEXT NOT NULL DEFAULT 'info',
			active INTEGER NOT NULL DEFAULT 1,
			created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS upload_sessions (
			id TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			base_version INTEGER NOT NULL,
			total_size INTEGER NOT NULL,
			received INTEGER NOT NULL DEFAULT 0,
			reason TEXT NOT NULL DEFAULT 'game',
			encoding TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS archive_upload_sessions (
			id TEXT PRIMARY KEY,
			filename TEXT NOT NULL,
			size INTEGER NOT NULL,
			received INTEGER NOT NULL DEFAULT 0,
			sha256 TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_archive_upload_sessions_created ON archive_upload_sessions(created_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_storage_backends_name_lower ON storage_backends(LOWER(name))`,
		`CREATE INDEX IF NOT EXISTS idx_reviews_game ON game_reviews(game_id, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_announcements_active ON announcements(active, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_saves_user_game ON save_files(user_id, game_id)`,
		`CREATE INDEX IF NOT EXISTS idx_revisions_file ON save_revisions(save_file_id, version DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_revisions_created ON save_revisions(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_events_game ON game_events(game_id, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_snapshots_user_game ON save_snapshots(user_id, game_id, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_save_files_sha ON save_files(sha256)`,
		`CREATE INDEX IF NOT EXISTS idx_revisions_sha ON save_revisions(sha256)`,
		`CREATE INDEX IF NOT EXISTS idx_snapshot_files_sha ON save_snapshot_files(sha256)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id, expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_runtime_sessions_user ON runtime_sessions(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_runtime_sessions_expires ON runtime_sessions(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_launch_tickets_expires ON launch_tickets(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_login_challenges_user ON login_challenges(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_login_challenges_expires ON login_challenges(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_saves_user_game_active ON save_files(user_id, game_id, deleted_at, size)`,
		`CREATE INDEX IF NOT EXISTS idx_events_game_level ON game_events(game_id, level, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_playtime_user_day ON playtime_daily(user_id, day)`,
		`CREATE INDEX IF NOT EXISTS idx_playtime_day ON playtime_daily(day)`,
		`CREATE INDEX IF NOT EXISTS idx_game_access_user ON game_access(user_id, game_id)`,
		`CREATE INDEX IF NOT EXISTS idx_user_group_members_user ON user_group_members(user_id, group_id)`,
		`CREATE INDEX IF NOT EXISTS idx_game_group_access_group ON game_group_access(group_id, game_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_username_lower ON users(LOWER(username))`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_user_groups_name_lower ON user_groups(LOWER(name))`,
	}
	if pg {
		for i := range stmts {
			stmts[i] = postgresDDL(stmts[i])
		}
	}
	for _, stmt := range stmts {
		if _, err := q.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	if err := s.ensureColumn(q, pg, "users", "quota_bytes", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate users.quota_bytes: %w", err)
	}
	for _, col := range []struct{ name, ddl string }{
		{"totp_secret", "TEXT NOT NULL DEFAULT ''"},
		{"totp_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"totp_recovery", "TEXT NOT NULL DEFAULT ''"},
		{"totp_last_counter", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := s.ensureColumn(q, pg, "users", col.name, col.ddl); err != nil {
			return fmt.Errorf("migrate users.%s: %w", col.name, err)
		}
	}
	for _, col := range []struct{ name, ddl string }{
		{"last_seen_at", "INTEGER NOT NULL DEFAULT 0"},
		{"ip", "TEXT NOT NULL DEFAULT ''"},
		{"user_agent", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn(q, pg, "sessions", col.name, col.ddl); err != nil {
			return fmt.Errorf("migrate sessions.%s: %w", col.name, err)
		}
	}
	if err := s.ensureColumn(q, pg, "runtime_sessions", "last_heartbeat_at", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate runtime_sessions.last_heartbeat_at: %w", err)
	}
	if err := s.ensureColumn(q, pg, "user_games", "playtime_seconds", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate user_games.playtime_seconds: %w", err)
	}
	if err := s.ensureColumn(q, pg, "save_snapshots", "auto", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate save_snapshots.auto: %w", err)
	}
	if err := s.ensureColumn(q, pg, "save_snapshots", "locked", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate save_snapshots.locked: %w", err)
	}
	if err := s.ensureColumn(q, pg, "upload_sessions", "encoding", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.ensureColumn(q, pg, "games", "runtime_config", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("migrate games.runtime_config: %w", err)
	}
	if err := s.ensureColumn(q, pg, "games", "access_mode", "TEXT NOT NULL DEFAULT 'public'"); err != nil {
		return fmt.Errorf("migrate games.access_mode: %w", err)
	}
	for _, col := range []struct{ name, ddl string }{
		{"storage_kind", "TEXT NOT NULL DEFAULT 'local'"},
		{"s3_bucket", "TEXT NOT NULL DEFAULT ''"},
		{"s3_prefix", "TEXT NOT NULL DEFAULT ''"},
		{"web_prefix", "TEXT NOT NULL DEFAULT ''"},
		{"storage_backend_id", "INTEGER NOT NULL DEFAULT 0"},
		{"developer", "TEXT NOT NULL DEFAULT ''"},
		{"publisher", "TEXT NOT NULL DEFAULT ''"},
		{"release_date", "TEXT NOT NULL DEFAULT ''"},
		{"source_url", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn(q, pg, "games", col.name, col.ddl); err != nil {
			return fmt.Errorf("migrate games.%s: %w", col.name, err)
		}
	}
	// Move legacy inline save blobs into save_blobs so identical content is
	// stored only once and all read paths can fall back transparently.
	legacy := []struct{ table string }{
		{"save_files"}, {"save_revisions"}, {"save_snapshot_files"},
	}
	for _, l := range legacy {
		if _, err := q.Exec(`INSERT INTO save_blobs(sha256,data,size) SELECT sha256,data,size FROM ` + l.table + ` WHERE length(data)>0 ON CONFLICT(sha256) DO NOTHING`); err != nil {
			return fmt.Errorf("migrate blobs from %s: %w", l.table, err)
		}
		if _, err := q.Exec(`UPDATE `+l.table+` SET data=? WHERE length(data)>0 AND EXISTS(SELECT 1 FROM save_blobs b WHERE b.sha256=`+l.table+`.sha256)`, emptyBlob); err != nil {
			return fmt.Errorf("clear legacy blobs in %s: %w", l.table, err)
		}
	}
	return nil
}

// ensureColumn adds a column to an existing table when it is missing. This is
// the lightweight migration path used by older databases created before the
// column existed (CREATE TABLE IF NOT EXISTS does not alter existing tables).
func (s *Store) ensureColumn(q sqlExecutor, pg bool, table, column, ddl string) error {
	if pg {
		_, err := q.Exec(`ALTER TABLE ` + table + ` ADD COLUMN IF NOT EXISTS ` + column + ` ` + postgresDDL(ddl))
		return err
	}
	rows, err := q.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if strings.EqualFold(name, column) {
			found = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = q.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + ddl)
	return err
}
