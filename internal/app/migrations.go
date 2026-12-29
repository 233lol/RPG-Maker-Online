package app

import (
	"database/sql"
	"fmt"
)

// schemaMigrations are forward-only schema changes applied in order. Version 1
// is the complete initial schema; there are no pre-versioned databases to
// upgrade from.
type schemaMigration struct {
	Version int
	Name    string
	Apply   func(s *Store, q sqlExecutor, pg bool) error
}

var schemaMigrations = []schemaMigration{
	{Version: 1, Name: "initial schema", Apply: (*Store).migrateBaseline},
	{Version: 2, Name: "personal access tokens", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`CREATE TABLE IF NOT EXISTS access_tokens (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				name TEXT NOT NULL,
				token_hash TEXT NOT NULL UNIQUE,
				token_prefix TEXT NOT NULL DEFAULT '',
				scopes TEXT NOT NULL DEFAULT 'read',
				expires_at INTEGER NOT NULL DEFAULT 0,
				last_used_at INTEGER NOT NULL DEFAULT 0,
				created_at INTEGER NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_access_tokens_user ON access_tokens(user_id, id DESC)`,
		})
	}},
	{Version: 3, Name: "game status and achievements", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`ALTER TABLE user_games ADD COLUMN status TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE user_games ADD COLUMN status_updated_at INTEGER NOT NULL DEFAULT 0`,
			`CREATE TABLE IF NOT EXISTS user_achievements (
				user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				achievement_id TEXT NOT NULL,
				unlocked_at INTEGER NOT NULL,
				PRIMARY KEY (user_id, achievement_id)
			)`,
		})
	}},
	{Version: 4, Name: "user profile bio", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`ALTER TABLE users ADD COLUMN bio TEXT NOT NULL DEFAULT ''`,
		})
	}},
	{Version: 5, Name: "game gallery images", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`CREATE TABLE IF NOT EXISTS game_images (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
				data BLOB NOT NULL,
				content_type TEXT NOT NULL,
				size INTEGER NOT NULL,
				caption TEXT NOT NULL DEFAULT '',
				created_at INTEGER NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_game_images_game ON game_images(game_id, id)`,
		})
	}},
	{Version: 6, Name: "game-scoped query indexes", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`CREATE INDEX IF NOT EXISTS idx_playtime_game_day ON playtime_daily(game_id, day)`,
			`CREATE INDEX IF NOT EXISTS idx_user_games_game ON user_games(game_id)`,
			`CREATE INDEX IF NOT EXISTS idx_saves_game_active ON save_files(game_id, deleted_at, size)`,
			`CREATE INDEX IF NOT EXISTS idx_snapshots_game ON save_snapshots(game_id)`,
			`CREATE INDEX IF NOT EXISTS idx_game_storage_game ON game_storage(game_id)`,
			`CREATE INDEX IF NOT EXISTS idx_events_created ON game_events(created_at)`,
		})
	}},
	{Version: 7, Name: "user avatars", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`ALTER TABLE users ADD COLUMN avatar_updated_at INTEGER NOT NULL DEFAULT 0`,
			`CREATE TABLE IF NOT EXISTS user_avatars (
				user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
				data BLOB NOT NULL,
				content_type TEXT NOT NULL,
				size INTEGER NOT NULL,
				updated_at INTEGER NOT NULL
			)`,
		})
	}},
	{Version: 8, Name: "game collections", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`CREATE TABLE IF NOT EXISTS game_collections (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				name TEXT NOT NULL,
				description TEXT NOT NULL DEFAULT '',
				is_public INTEGER NOT NULL DEFAULT 0,
				created_at INTEGER NOT NULL,
				updated_at INTEGER NOT NULL
			)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_game_collections_user_name ON game_collections(user_id, LOWER(name))`,
			`CREATE INDEX IF NOT EXISTS idx_game_collections_user ON game_collections(user_id, updated_at DESC)`,
			`CREATE TABLE IF NOT EXISTS game_collection_items (
				collection_id INTEGER NOT NULL REFERENCES game_collections(id) ON DELETE CASCADE,
				game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
				added_at INTEGER NOT NULL,
				PRIMARY KEY (collection_id, game_id)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_game_collection_items_game ON game_collection_items(game_id)`,
		})
	}},
	{Version: 9, Name: "user display names", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`ALTER TABLE users ADD COLUMN display_name TEXT NOT NULL DEFAULT ''`,
		})
	}},
	{Version: 10, Name: "plugin storage history", Apply: func(s *Store, q sqlExecutor, pg bool) error {
		return execMigrationStmts(q, pg, []string{
			`CREATE TABLE IF NOT EXISTS game_storage_history (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
				storage_key TEXT NOT NULL,
				version INTEGER NOT NULL,
				value TEXT NOT NULL DEFAULT '',
				size_bytes INTEGER NOT NULL DEFAULT 0,
				deleted INTEGER NOT NULL DEFAULT 0,
				created_at INTEGER NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_game_storage_history_ug ON game_storage_history(user_id, game_id, id DESC)`,
		})
	}},
}

// execMigrationStmts runs schema statements in order, translating DDL for
// PostgreSQL when needed.
func execMigrationStmts(q sqlExecutor, pg bool, stmts []string) error {
	for _, stmt := range stmts {
		if pg {
			stmt = postgresDDL(stmt)
		}
		if _, err := q.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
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

// migrate applies pending schema migrations inside a transaction. A database
// newer than this binary is rejected instead of being modified.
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

func (s *Store) migrateBaseline(q sqlExecutor, pg bool) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user',
			disabled INTEGER NOT NULL DEFAULT 0,
			quota_bytes INTEGER NOT NULL DEFAULT 0,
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
			created_at INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL DEFAULT 0,
			ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT ''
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
			storage_backend_id INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			deleted_at INTEGER NOT NULL DEFAULT 0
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
		`CREATE TABLE IF NOT EXISTS game_tags (
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			tag_key TEXT NOT NULL,
			lang TEXT NOT NULL,
			name TEXT NOT NULL,
			position INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (game_id, tag_key, lang)
		)`,
		`CREATE TABLE IF NOT EXISTS game_source_pages (
			game_id INTEGER PRIMARY KEY REFERENCES games(id) ON DELETE CASCADE,
			source TEXT NOT NULL DEFAULT '',
			source_key TEXT NOT NULL DEFAULT '',
			source_url TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL DEFAULT '{}',
			fetched_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS game_health (
			game_id INTEGER PRIMARY KEY REFERENCES games(id) ON DELETE CASCADE,
			status TEXT NOT NULL DEFAULT '',
			message TEXT NOT NULL DEFAULT '',
			checked_at INTEGER NOT NULL DEFAULT 0
		)`,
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
			note TEXT NOT NULL DEFAULT '',
			locked INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0
		)`,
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
			source_version TEXT NOT NULL DEFAULT '',
			source_fingerprint TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS user_games (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			favorite INTEGER NOT NULL DEFAULT 0,
			last_played_at INTEGER,
			play_count INTEGER NOT NULL DEFAULT 0,
			playtime_seconds INTEGER NOT NULL DEFAULT 0,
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
			last_seen_at INTEGER NOT NULL,
			last_heartbeat_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS save_files (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			game_id INTEGER NOT NULL REFERENCES games(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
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
			locked INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS save_snapshot_files (
			snapshot_id INTEGER NOT NULL REFERENCES save_snapshots(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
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
		`CREATE INDEX IF NOT EXISTS idx_audit_logs_created ON audit_logs(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_games_deleted_at ON games(deleted_at)`,
		`CREATE INDEX IF NOT EXISTS idx_game_tags_key ON game_tags(tag_key)`,
		`CREATE INDEX IF NOT EXISTS idx_game_content_versions_game ON game_content_versions(game_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_game_content_backups_game ON game_content_backups(game_id, id)`,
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
	return nil
}
