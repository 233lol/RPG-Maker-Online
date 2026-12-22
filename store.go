package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// emptyBlob is stored in legacy inline data columns; actual content lives once
// per SHA-256 in save_blobs and is joined transparently on read.
var emptyBlob = []byte{}

var (
	errNotFound       = errors.New("not found")
	errConflict       = errors.New("conflict")
	errQuotaExceeded  = errors.New("quota exceeded")
	errSnapshotLimit  = errors.New("snapshot limit reached")
	errNoSaves        = errors.New("no saves")
	errSnapshotLocked = errors.New("snapshot is locked")
)

// StorageLimits bounds plugin storage per user and game.
type StorageLimits struct {
	MaxValueBytes int
	MaxTotalBytes int
	MaxEntries    int
}

func defaultStorageLimits() StorageLimits {
	return StorageLimits{
		MaxValueBytes: storageMaxValueBytes,
		MaxTotalBytes: storageMaxTotalBytes,
		MaxEntries:    storageMaxEntries,
	}
}

type Store struct {
	db     *sql.DB
	dbPath string

	storageLimits StorageLimits

	// Read-through caches for hot game-host lookups. All writes in this file
	// invalidate the corresponding cache after committing their DB changes.
	gameMu       sync.RWMutex
	gamesByID    map[int64]Game
	gamesByKey   map[string]Game
	gamesByRoot  map[string]Game
	runtimeMu    sync.RWMutex
	runtimeCache map[runtimeSessionCacheKey]runtimeSessionCacheEntry
}

type runtimeSessionCacheKey struct {
	tokenHash string
	gameID    int64
}

type runtimeSessionCacheEntry struct {
	user    User
	expires int64
}

type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"`
	Disabled     bool   `json:"disabled"`
	QuotaBytes   int64  `json:"quota_bytes"`
	TOTPEnabled  bool   `json:"totp_enabled"`
	CreatedAt    int64  `json:"created_at"`
}

type Game struct {
	ID            int64  `json:"id"`
	Key           string `json:"key"`
	Name          string `json:"name"`
	Engine        string `json:"engine"`
	RootPath      string `json:"root_path,omitempty"`
	WebRoot       string `json:"web_root,omitempty"`
	Title         string `json:"title"`
	Version       string `json:"version"`
	IconPath      string `json:"-"`
	Description   string `json:"description"`
	Tags          string `json:"tags"`
	Enabled       bool   `json:"enabled"`
	RuntimeConfig string `json:"runtime_config,omitempty"`
	AccessMode    string `json:"access_mode"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

type SaveFile struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"-"`
	GameID    int64  `json:"-"`
	Name      string `json:"name"`
	Data      []byte `json:"-"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Version   int64  `json:"version"`
	Deleted   bool   `json:"deleted"`
	DeletedAt *int64 `json:"deleted_at,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type Revision struct {
	ID        int64  `json:"id"`
	Version   int64  `json:"version"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Reason    string `json:"reason"`
	CreatedAt int64  `json:"created_at"`
	Data      []byte `json:"-"`
}

// SetStorageLimits applies non-positive fields as defaults and is intended to
// be called once at startup before serving requests.
func (s *Store) SetStorageLimits(l StorageLimits) {
	d := defaultStorageLimits()
	if l.MaxValueBytes <= 0 {
		l.MaxValueBytes = d.MaxValueBytes
	}
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = d.MaxTotalBytes
	}
	if l.MaxEntries <= 0 {
		l.MaxEntries = d.MaxEntries
	}
	if l.MaxTotalBytes < l.MaxValueBytes {
		l.MaxTotalBytes = l.MaxValueBytes
	}
	s.storageLimits = l
}

func (s *Store) StorageLimits() StorageLimits {
	l := s.storageLimits
	if l.MaxValueBytes <= 0 || l.MaxTotalBytes <= 0 || l.MaxEntries <= 0 {
		return defaultStorageLimits()
	}
	return l
}

func sqliteDSN(dbPath string) string {
	return "file:" + filepath.ToSlash(dbPath) + "?_pragma=busy_timeout(8000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)"
}

func OpenStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "rmo.db")
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{
		db:            db,
		dbPath:        dbPath,
		storageLimits: defaultStorageLimits(),
		gamesByID:     map[int64]Game{},
		gamesByKey:    map[string]Game{},
		gamesByRoot:   map[string]Game{},
		runtimeCache:  map[runtimeSessionCacheKey]runtimeSessionCacheEntry{},
	}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	// Opportunistic cleanup of expired auth artifacts.
	_ = s.CleanupExpired()
	return s, nil
}

// CleanupExpired removes expired manager sessions, launch tickets and runtime
// sessions. It is called on startup and periodically by the server.
func (s *Store) CleanupExpired() error {
	ts := now()
	s.clearRuntimeSessionCache()
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, ts); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM launch_tickets WHERE expires_at < ?`, ts-3600); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM runtime_sessions WHERE expires_at < ?`, ts); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM login_challenges WHERE expires_at < ?`, ts); err != nil {
		return err
	}
	return nil
}

func (s *Store) Checkpoint() error {
	_, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

func (s *Store) Close() error { return s.db.Close() }

// BackupTo writes a consistent online backup of the SQLite database to path
// using VACUUM INTO (the destination file must not exist). It runs on a
// short-lived dedicated connection so a large backup does not block the main
// request connection; WAL still provides a consistent snapshot.
func (s *Store) BackupTo(path string) error {
	if s.dbPath == "" {
		_, err := s.db.Exec(`VACUUM INTO ?`, path)
		return err
	}
	backupDB, err := sql.Open("sqlite", sqliteDSN(s.dbPath))
	if err != nil {
		return err
	}
	backupDB.SetMaxOpenConns(1)
	defer backupDB.Close()
	_, err = backupDB.Exec(`VACUUM INTO ?`, path)
	return err
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE COLLATE NOCASE,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user',
			disabled INTEGER NOT NULL DEFAULT 0,
			totp_secret TEXT NOT NULL DEFAULT '',
			totp_enabled INTEGER NOT NULL DEFAULT 0,
			totp_recovery TEXT NOT NULL DEFAULT '',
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
			enabled INTEGER NOT NULL DEFAULT 1,
			meta_json TEXT NOT NULL DEFAULT '{}',
			runtime_config TEXT NOT NULL DEFAULT '',
			access_mode TEXT NOT NULL DEFAULT 'public',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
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
			name TEXT NOT NULL UNIQUE COLLATE NOCASE,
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
		`CREATE INDEX IF NOT EXISTS idx_reviews_game ON game_reviews(game_id, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_announcements_active ON announcements(active, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_saves_user_game ON save_files(user_id, game_id)`,
		`CREATE INDEX IF NOT EXISTS idx_revisions_file ON save_revisions(save_file_id, version DESC)`,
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
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	if err := s.ensureColumn("users", "quota_bytes", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate users.quota_bytes: %w", err)
	}
	for _, col := range []struct{ name, ddl string }{
		{"totp_secret", "TEXT NOT NULL DEFAULT ''"},
		{"totp_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"totp_recovery", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("users", col.name, col.ddl); err != nil {
			return fmt.Errorf("migrate users.%s: %w", col.name, err)
		}
	}
	for _, col := range []struct{ name, ddl string }{
		{"last_seen_at", "INTEGER NOT NULL DEFAULT 0"},
		{"ip", "TEXT NOT NULL DEFAULT ''"},
		{"user_agent", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn("sessions", col.name, col.ddl); err != nil {
			return fmt.Errorf("migrate sessions.%s: %w", col.name, err)
		}
	}
	if err := s.ensureColumn("runtime_sessions", "last_heartbeat_at", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate runtime_sessions.last_heartbeat_at: %w", err)
	}
	if err := s.ensureColumn("user_games", "playtime_seconds", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate user_games.playtime_seconds: %w", err)
	}
	if err := s.ensureColumn("save_snapshots", "auto", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate save_snapshots.auto: %w", err)
	}
	if err := s.ensureColumn("save_snapshots", "locked", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate save_snapshots.locked: %w", err)
	}
	if err := s.ensureColumn("upload_sessions", "encoding", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.ensureColumn("games", "runtime_config", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("migrate games.runtime_config: %w", err)
	}
	if err := s.ensureColumn("games", "access_mode", "TEXT NOT NULL DEFAULT 'public'"); err != nil {
		return fmt.Errorf("migrate games.access_mode: %w", err)
	}
	// Move legacy inline save blobs into save_blobs so identical content is
	// stored only once and all read paths can fall back transparently.
	legacy := []struct{ table string }{
		{"save_files"}, {"save_revisions"}, {"save_snapshot_files"},
	}
	for _, l := range legacy {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO save_blobs(sha256,data,size) SELECT sha256,data,size FROM ` + l.table + ` WHERE length(data)>0`); err != nil {
			return fmt.Errorf("migrate blobs from %s: %w", l.table, err)
		}
		if _, err := s.db.Exec(`UPDATE ` + l.table + ` SET data=x'' WHERE length(data)>0 AND EXISTS(SELECT 1 FROM save_blobs b WHERE b.sha256=` + l.table + `.sha256)`); err != nil {
			return fmt.Errorf("clear legacy blobs in %s: %w", l.table, err)
		}
	}
	return nil
}

// putBlobTx stores content once per SHA-256. data may be truncated to zero
// bytes in the referring row; read paths join save_blobs by sha256.
func putBlobTx(tx *sql.Tx, sha string, data []byte) error {
	_, err := tx.Exec(`INSERT OR IGNORE INTO save_blobs(sha256,data,size) VALUES(?,?,?)`, sha, data, len(data))
	return err
}

// CleanupOrphanBlobs removes content blobs no longer referenced by any save,
// revision or snapshot. It runs opportunistically after deletions.
func (s *Store) CleanupOrphanBlobs() error {
	_, err := s.db.Exec(`DELETE FROM save_blobs WHERE
		NOT EXISTS(SELECT 1 FROM save_files f WHERE f.sha256=save_blobs.sha256)
		AND NOT EXISTS(SELECT 1 FROM save_revisions r WHERE r.sha256=save_blobs.sha256)
		AND NOT EXISTS(SELECT 1 FROM save_snapshot_files sf WHERE sf.sha256=save_blobs.sha256)`)
	return err
}

// ensureColumn adds a column to an existing table when it is missing. This is
// the lightweight migration path used by older databases created before the
// column existed (CREATE TABLE IF NOT EXISTS does not alter existing tables).
func (s *Store) ensureColumn(table, column, ddl string) error {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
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
	_, err = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + ddl)
	return err
}

func now() int64 { return time.Now().Unix() }

// ---------- users ----------

func (s *Store) CountUsers() (int, error) {
	var n int
	return n, s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
}

func (s *Store) CreateUser(username, hash, role string) (User, error) {
	u := User{Username: username, PasswordHash: hash, Role: role, CreatedAt: now()}
	res, err := s.db.Exec(`INSERT INTO users(username,password_hash,role,created_at) VALUES(?,?,?,?)`, username, hash, role, u.CreatedAt)
	if err != nil {
		return u, err
	}
	u.ID, _ = res.LastInsertId()
	return u, nil
}

const userCols = `id,username,password_hash,role,disabled,quota_bytes,totp_enabled,created_at`

func (s *Store) GetUserByUsername(username string) (User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE username=?`, username))
}

func (s *Store) GetUser(id int64) (User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE id=?`, id))
}

func scanUser(row *sql.Row) (User, error) {
	var u User
	var disabled, totpEnabled int
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.QuotaBytes, &totpEnabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return u, errNotFound
	}
	u.Disabled = disabled != 0
	u.TOTPEnabled = totpEnabled != 0
	return u, err
}

func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userCols + ` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		var u User
		var disabled, totpEnabled int
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.QuotaBytes, &totpEnabled, &u.CreatedAt); err != nil {
			return nil, err
		}
		u.Disabled = disabled != 0
		u.TOTPEnabled = totpEnabled != 0
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *Store) UpdateUser(id int64, role string, disabled bool, hash string) error {
	var err error
	if hash != "" {
		_, err = s.db.Exec(`UPDATE users SET role=?, disabled=?, password_hash=? WHERE id=?`, role, boolInt(disabled), hash, id)
	} else {
		_, err = s.db.Exec(`UPDATE users SET role=?, disabled=? WHERE id=?`, role, boolInt(disabled), id)
	}
	if err == nil {
		s.clearRuntimeSessionCache()
	}
	return err
}

func (s *Store) UpdateUserPassword(id int64, hash string) error {
	_, err := s.db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hash, id)
	if err == nil {
		s.clearRuntimeSessionCache()
	}
	return err
}

func (s *Store) UpdateUserQuota(id, quotaBytes int64) error {
	_, err := s.db.Exec(`UPDATE users SET quota_bytes=? WHERE id=?`, quotaBytes, id)
	if err == nil {
		s.clearRuntimeSessionCache()
	}
	return err
}

// UserUsage returns active save counts and bytes per user.
func (s *Store) UserUsage() (map[int64][2]int64, error) {
	rows, err := s.db.Query(`SELECT user_id, COUNT(*), COALESCE(SUM(size),0) FROM save_files WHERE deleted_at IS NULL GROUP BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][2]int64{}
	for rows.Next() {
		var uid, cnt, total int64
		if err := rows.Scan(&uid, &cnt, &total); err != nil {
			return nil, err
		}
		out[uid] = [2]int64{cnt, total}
	}
	return out, rows.Err()
}

func (s *Store) DeleteUser(id int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id=?`, id)
	if err == nil {
		s.clearRuntimeSessionCache()
	}
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------- sessions ----------

func (s *Store) CreateSession(tokenHash string, userID int64, expiresAt int64, ip, userAgent string) error {
	ts := now()
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash,user_id,expires_at,created_at,last_seen_at,ip,user_agent) VALUES(?,?,?,?,?,?,?)`,
		tokenHash, userID, expiresAt, ts, ts, ip, userAgent)
	return err
}

// ManagerSession is a manager login session exposed to its owner. ID is a
// one-way derived public identifier; the stored token hash is never returned.
type ManagerSession struct {
	ID         string `json:"id"`
	CreatedAt  int64  `json:"created_at"`
	ExpiresAt  int64  `json:"expires_at"`
	LastSeenAt int64  `json:"last_seen_at"`
	IP         string `json:"ip"`
	UserAgent  string `json:"user_agent"`
	Current    bool   `json:"current"`
}

func sessionPublicID(tokenHash string) string {
	return sha256hex("rmo-session:" + tokenHash)[:16]
}

func (s *Store) ListSessions(userID int64, currentTokenHash string) ([]ManagerSession, error) {
	rows, err := s.db.Query(`SELECT token_hash,created_at,expires_at,last_seen_at,ip,user_agent
		FROM sessions WHERE user_id=? AND expires_at>? ORDER BY created_at DESC, token_hash`, userID, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ManagerSession{}
	for rows.Next() {
		var hash string
		var m ManagerSession
		if err := rows.Scan(&hash, &m.CreatedAt, &m.ExpiresAt, &m.LastSeenAt, &m.IP, &m.UserAgent); err != nil {
			return nil, err
		}
		m.ID = sessionPublicID(hash)
		m.Current = currentTokenHash != "" && hash == currentTokenHash
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteSessionByPublicID revokes one of userID's sessions identified by the
// opaque public ID returned from ListSessions. It reports whether it existed.
func (s *Store) DeleteSessionByPublicID(userID int64, id string) (bool, error) {
	rows, err := s.db.Query(`SELECT token_hash FROM sessions WHERE user_id=?`, userID)
	if err != nil {
		return false, err
	}
	target := ""
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			rows.Close()
			return false, err
		}
		if sessionPublicID(hash) == id {
			target = hash
		}
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	if target == "" {
		return false, nil
	}
	res, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=? AND user_id=?`, target, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) GetSessionUser(tokenHash string) (User, error) {
	var u User
	var disabled, totpEnabled int
	err := s.db.QueryRow(`SELECT u.id,u.username,u.password_hash,u.role,u.disabled,u.quota_bytes,u.totp_enabled,u.created_at
		FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=? AND s.expires_at>?`, tokenHash, now()).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.QuotaBytes, &totpEnabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return u, errNotFound
	}
	u.Disabled = disabled != 0
	u.TOTPEnabled = totpEnabled != 0
	return u, err
}

func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, tokenHash)
	return err
}

// DeleteOtherSessions revokes every manager session for the user except keepTokenHash.
func (s *Store) DeleteOtherSessions(userID int64, keepTokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, userID, keepTokenHash)
	return err
}

// DeleteSessionsByUser revokes every manager session of a user.
func (s *Store) DeleteSessionsByUser(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
	return err
}

// TouchSession refreshes a session's last-seen timestamp at most once a minute.
func (s *Store) TouchSession(tokenHash string) {
	ts := now()
	_, _ = s.db.Exec(`UPDATE sessions SET last_seen_at=? WHERE token_hash=? AND last_seen_at < ?`, ts, tokenHash, ts-60)
}

// ---------- launch tickets & runtime sessions ----------

func (s *Store) CreateLaunchTicket(ticketHash string, userID, gameID int64, ttl time.Duration) error {
	_, err := s.db.Exec(`INSERT INTO launch_tickets(ticket_hash,user_id,game_id,expires_at) VALUES(?,?,?,?)`, ticketHash, userID, gameID, now()+int64(ttl.Seconds()))
	return err
}

// ConsumeLaunchTicket atomically validates and consumes a single-use ticket.
func (s *Store) ConsumeLaunchTicket(ticketHash string, gameID int64) (int64, int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	var userID, tGameID, expires int64
	var used sql.NullInt64
	err = tx.QueryRow(`SELECT user_id, game_id, expires_at, used_at FROM launch_tickets WHERE ticket_hash=?`, ticketHash).Scan(&userID, &tGameID, &expires, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, errNotFound
	}
	if err != nil {
		return 0, 0, err
	}
	ts := now()
	if used.Valid || expires < ts || tGameID != gameID {
		return 0, 0, errors.New("ticket expired or invalid")
	}
	if _, err := tx.Exec(`UPDATE launch_tickets SET used_at=? WHERE ticket_hash=?`, ts, ticketHash); err != nil {
		return 0, 0, err
	}
	var disabled int
	if err := tx.QueryRow(`SELECT disabled FROM users WHERE id=?`, userID).Scan(&disabled); err != nil {
		return 0, 0, errNotFound
	}
	if disabled != 0 {
		return 0, 0, errors.New("user disabled")
	}
	return userID, tGameID, tx.Commit()
}

func (s *Store) CreateRuntimeSession(tokenHash string, userID, gameID int64, ttl time.Duration) error {
	ts := now()
	_, err := s.db.Exec(`INSERT INTO runtime_sessions(token_hash,user_id,game_id,expires_at,created_at,last_seen_at) VALUES(?,?,?,?,?,?)`,
		tokenHash, userID, gameID, ts+int64(ttl.Seconds()), ts, ts)
	if err == nil {
		s.removeCachedRuntimeSession(tokenHash, gameID)
		_, _ = s.db.Exec(`INSERT INTO user_games(user_id,game_id,last_played_at,play_count) VALUES(?,?,?,1)
			ON CONFLICT(user_id,game_id) DO UPDATE SET last_played_at=excluded.last_played_at, play_count=play_count+1`, userID, gameID, ts)
	}
	return err
}

func (s *Store) clearRuntimeSessionCache() {
	s.runtimeMu.Lock()
	if s.runtimeCache == nil {
		s.runtimeCache = map[runtimeSessionCacheKey]runtimeSessionCacheEntry{}
	} else {
		for k := range s.runtimeCache {
			delete(s.runtimeCache, k)
		}
	}
	s.runtimeMu.Unlock()
}

func (s *Store) removeCachedRuntimeSession(tokenHash string, gameID int64) {
	s.runtimeMu.Lock()
	delete(s.runtimeCache, runtimeSessionCacheKey{tokenHash: tokenHash, gameID: gameID})
	s.runtimeMu.Unlock()
}

func (s *Store) GetRuntimeSession(tokenHash string, gameID int64, ttl time.Duration, touch bool) (User, error) {
	key := runtimeSessionCacheKey{tokenHash: tokenHash, gameID: gameID}
	if !touch {
		s.runtimeMu.RLock()
		entry, ok := s.runtimeCache[key]
		s.runtimeMu.RUnlock()
		if ok && entry.expires >= now() && !entry.user.Disabled {
			return entry.user, nil
		}
	}

	// Serialize cache misses so a burst of static asset requests for the same
	// runtime session only performs one database lookup.
	s.runtimeMu.Lock()
	if !touch {
		if entry, ok := s.runtimeCache[key]; ok && entry.expires >= now() && !entry.user.Disabled {
			s.runtimeMu.Unlock()
			return entry.user, nil
		}
	}
	var u User
	var disabled, totpEnabled int
	var expires int64
	err := s.db.QueryRow(`SELECT u.id,u.username,u.password_hash,u.role,u.disabled,u.quota_bytes,u.totp_enabled,u.created_at,rs.expires_at
		FROM runtime_sessions rs
		JOIN users u ON u.id=rs.user_id
		JOIN games g ON g.id=rs.game_id
		WHERE rs.token_hash=? AND rs.game_id=?
		  AND (g.access_mode<>'restricted' OR u.role='admin'
		       OR EXISTS(SELECT 1 FROM game_access ga WHERE ga.game_id=g.id AND ga.user_id=u.id)
		       OR EXISTS(SELECT 1 FROM game_group_access gga
		                 JOIN user_group_members ugm ON ugm.group_id=gga.group_id
		                 WHERE gga.game_id=g.id AND ugm.user_id=u.id))`, tokenHash, gameID).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.QuotaBytes, &totpEnabled, &u.CreatedAt, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		delete(s.runtimeCache, key)
		s.runtimeMu.Unlock()
		return u, errNotFound
	}
	if err != nil {
		s.runtimeMu.Unlock()
		return u, err
	}
	if expires < now() {
		delete(s.runtimeCache, key)
		s.runtimeMu.Unlock()
		_, _ = s.db.Exec(`DELETE FROM runtime_sessions WHERE token_hash=?`, tokenHash)
		return u, errNotFound
	}
	u.Disabled = disabled != 0
	u.TOTPEnabled = totpEnabled != 0
	if u.Disabled {
		delete(s.runtimeCache, key)
		s.runtimeMu.Unlock()
		return u, errNotFound
	}
	if touch {
		ts := now()
		expires = ts + int64(ttl.Seconds())
		_, _ = s.db.Exec(`UPDATE runtime_sessions SET expires_at=?, last_seen_at=? WHERE token_hash=?`, expires, ts, tokenHash)
	}
	if s.runtimeCache == nil {
		s.runtimeCache = map[runtimeSessionCacheKey]runtimeSessionCacheEntry{}
	}
	s.runtimeCache[key] = runtimeSessionCacheEntry{user: u, expires: expires}
	s.runtimeMu.Unlock()
	return u, nil
}

func (s *Store) DeleteRuntimeSessionsByUser(userID int64) {
	_, _ = s.db.Exec(`DELETE FROM runtime_sessions WHERE user_id=?`, userID)
	s.clearRuntimeSessionCache()
}

// ---------- games ----------

const gameCols = `id,key,name,engine,root_path,web_root,title,version,icon_path,description,tags,enabled,runtime_config,access_mode,created_at,updated_at`

func scanGame(sc interface{ Scan(...any) error }) (Game, error) {
	var g Game
	var enabled int
	err := sc.Scan(&g.ID, &g.Key, &g.Name, &g.Engine, &g.RootPath, &g.WebRoot, &g.Title, &g.Version, &g.IconPath, &g.Description, &g.Tags, &enabled, &g.RuntimeConfig, &g.AccessMode, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return g, errNotFound
	}
	g.Enabled = enabled != 0
	if g.AccessMode == "" {
		g.AccessMode = gameAccessPublic
	}
	return g, err
}

// GameListEntry is the aggregated row returned by ListGameCards for the
// manager library/admin lists. It replaces several per-feature queries with a
// single SQL statement (user state, save totals, cover and rating stats).
type GameListEntry struct {
	Game
	Favorite        bool
	LastPlayedAt    *int64
	PlayCount       int
	PlaytimeSeconds int64
	SaveCount       int64
	SaveBytes       int64
	HasCover        bool
	RatingAvg       float64
	RatingCount     int
}

// ListGameCards returns games ordered by name with all per-user list fields in
// one round-trip. Admin callers receive disabled games and every restricted
// game; regular users only see enabled games they can access, matching
// gameAccess and the historical listGames visibility rules.
func (s *Store) ListGameCards(userID int64, admin bool) ([]GameListEntry, error) {
	includeAdmin := 0
	if admin {
		includeAdmin = 1
	}
	rows, err := s.db.Query(`
		WITH save_counts AS (
			SELECT game_id, COUNT(*) AS cnt, COALESCE(SUM(size),0) AS bytes
			FROM save_files
			WHERE user_id=? AND deleted_at IS NULL
			GROUP BY game_id
		), ratings AS (
			SELECT game_id, AVG(rating) AS avg, COUNT(*) AS cnt
			FROM game_reviews
			GROUP BY game_id
		)
		SELECT g.id,g.key,g.name,g.engine,g.root_path,g.web_root,g.title,g.version,g.icon_path,
		       g.description,g.tags,g.enabled,g.runtime_config,g.access_mode,g.created_at,g.updated_at,
		       COALESCE(ug.favorite,0), ug.last_played_at, COALESCE(ug.play_count,0), COALESCE(ug.playtime_seconds,0),
		       COALESCE(sc.cnt,0), COALESCE(sc.bytes,0),
		       CASE WHEN c.game_id IS NULL THEN 0 ELSE 1 END,
		       COALESCE(r.avg,0), COALESCE(r.cnt,0)
		FROM games g
		LEFT JOIN user_games ug ON ug.user_id=? AND ug.game_id=g.id
		LEFT JOIN save_counts sc ON sc.game_id=g.id
		LEFT JOIN ratings r ON r.game_id=g.id
		LEFT JOIN game_covers c ON c.game_id=g.id
		WHERE (?=1 OR g.enabled=1)
		  AND (?=1 OR g.access_mode<>'restricted'
		       OR EXISTS(SELECT 1 FROM game_access ga WHERE ga.game_id=g.id AND ga.user_id=?)
		       OR EXISTS(SELECT 1 FROM game_group_access gga
		                 JOIN user_group_members ugm ON ugm.group_id=gga.group_id
		                 WHERE gga.game_id=g.id AND ugm.user_id=?))
		ORDER BY g.name COLLATE NOCASE`,
		userID, userID, includeAdmin, includeAdmin, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GameListEntry{}
	for rows.Next() {
		var e GameListEntry
		var enabled, favorite, hasCover int
		var lastPlayed sql.NullInt64
		if err := rows.Scan(
			&e.ID, &e.Key, &e.Name, &e.Engine, &e.RootPath, &e.WebRoot, &e.Title, &e.Version, &e.IconPath,
			&e.Description, &e.Tags, &enabled, &e.RuntimeConfig, &e.AccessMode, &e.CreatedAt, &e.UpdatedAt,
			&favorite, &lastPlayed, &e.PlayCount, &e.PlaytimeSeconds,
			&e.SaveCount, &e.SaveBytes, &hasCover, &e.RatingAvg, &e.RatingCount,
		); err != nil {
			return nil, err
		}
		e.Enabled = enabled != 0
		if e.AccessMode == "" {
			e.AccessMode = gameAccessPublic
		}
		e.Favorite = favorite != 0
		if lastPlayed.Valid {
			v := lastPlayed.Int64
			e.LastPlayedAt = &v
		}
		e.HasCover = hasCover != 0
		e.RatingAvg = roundRating(e.RatingAvg)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ListGames(includeDisabled bool) ([]Game, error) {
	q := `SELECT ` + gameCols + ` FROM games`
	if !includeDisabled {
		q += ` WHERE enabled=1`
	}
	q += ` ORDER BY name COLLATE NOCASE`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	games := []Game{}
	for rows.Next() {
		g, err := scanGame(rows)
		if err != nil {
			return nil, err
		}
		games = append(games, g)
	}
	return games, rows.Err()
}

func (s *Store) invalidateGameCache() {
	s.gameMu.Lock()
	for k := range s.gamesByID {
		delete(s.gamesByID, k)
	}
	for k := range s.gamesByKey {
		delete(s.gamesByKey, k)
	}
	for k := range s.gamesByRoot {
		delete(s.gamesByRoot, k)
	}
	s.gameMu.Unlock()
}

func (s *Store) GetGame(id int64) (Game, error) {
	s.gameMu.RLock()
	g, ok := s.gamesByID[id]
	s.gameMu.RUnlock()
	if ok {
		return g, nil
	}
	s.gameMu.Lock()
	defer s.gameMu.Unlock()
	if g, ok = s.gamesByID[id]; ok {
		return g, nil
	}
	g, err := scanGame(s.db.QueryRow(`SELECT `+gameCols+` FROM games WHERE id=?`, id))
	if err == nil {
		s.cacheGameLocked(g)
	}
	return g, err
}

func (s *Store) GetGameByKey(key string) (Game, error) {
	s.gameMu.RLock()
	g, ok := s.gamesByKey[key]
	s.gameMu.RUnlock()
	if ok {
		return g, nil
	}
	s.gameMu.Lock()
	defer s.gameMu.Unlock()
	if g, ok = s.gamesByKey[key]; ok {
		return g, nil
	}
	g, err := scanGame(s.db.QueryRow(`SELECT `+gameCols+` FROM games WHERE key=?`, key))
	if err == nil {
		s.cacheGameLocked(g)
	}
	return g, err
}

func (s *Store) GetGameByRoot(root string) (Game, error) {
	s.gameMu.RLock()
	g, ok := s.gamesByRoot[root]
	s.gameMu.RUnlock()
	if ok {
		return g, nil
	}
	s.gameMu.Lock()
	defer s.gameMu.Unlock()
	if g, ok = s.gamesByRoot[root]; ok {
		return g, nil
	}
	g, err := scanGame(s.db.QueryRow(`SELECT `+gameCols+` FROM games WHERE root_path=?`, root))
	if err == nil {
		s.cacheGameLocked(g)
	}
	return g, err
}

func (s *Store) cacheGameLocked(g Game) {
	if s.gamesByID == nil {
		s.gamesByID = map[int64]Game{}
	}
	if s.gamesByKey == nil {
		s.gamesByKey = map[string]Game{}
	}
	if s.gamesByRoot == nil {
		s.gamesByRoot = map[string]Game{}
	}
	s.gamesByID[g.ID] = g
	s.gamesByKey[g.Key] = g
	s.gamesByRoot[g.RootPath] = g
}

func (s *Store) CreateGame(g Game) (Game, error) {
	ts := now()
	res, err := s.db.Exec(`INSERT INTO games(key,name,engine,root_path,web_root,title,version,icon_path,description,tags,enabled,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, g.Key, g.Name, g.Engine, g.RootPath, g.WebRoot, g.Title, g.Version, g.IconPath, g.Description, g.Tags, boolInt(g.Enabled), ts, ts)
	if err != nil {
		return g, err
	}
	g.ID, _ = res.LastInsertId()
	g.AccessMode = gameAccessPublic
	g.CreatedAt, g.UpdatedAt = ts, ts
	s.invalidateGameCache()
	return g, nil
}

func (s *Store) UpdateGameMeta(id int64, name, title, version, iconPath, description, tags string, enabled bool) error {
	_, err := s.db.Exec(`UPDATE games SET name=?, title=?, version=?, icon_path=?, description=?, tags=?, enabled=?, updated_at=? WHERE id=?`,
		name, title, version, iconPath, description, tags, boolInt(enabled), now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

func (s *Store) UpdateGameFields(id int64, name, description, tags string, enabled bool) error {
	_, err := s.db.Exec(`UPDATE games SET name=?, description=?, tags=?, enabled=?, updated_at=? WHERE id=?`, name, description, tags, boolInt(enabled), now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// UpdateGameRuntimeConfig stores the per-game runtime compatibility switches.
func (s *Store) UpdateGameRuntimeConfig(id int64, cfg string) error {
	_, err := s.db.Exec(`UPDATE games SET runtime_config=?, updated_at=? WHERE id=?`, cfg, now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

// UpdateGameWebRootMeta updates fields not covered by UpdateGameMeta (web root
// and icon-derived metadata) and invalidates cached game rows.
func (s *Store) UpdateGameWebRootMeta(id int64, webRoot, metaJSON string) error {
	_, err := s.db.Exec(`UPDATE games SET web_root=?, meta_json=?, updated_at=? WHERE id=?`, webRoot, metaJSON, now(), id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

func (s *Store) DeleteGame(id int64) error {
	_, err := s.db.Exec(`DELETE FROM games WHERE id=?`, id)
	if err == nil {
		s.invalidateGameCache()
	}
	return err
}

const (
	gameAccessPublic     = "public"
	gameAccessRestricted = "restricted"
)

func normalizeGameAccessMode(mode string) string {
	if mode == gameAccessRestricted {
		return gameAccessRestricted
	}
	return gameAccessPublic
}

// CanUserAccessGame reports whether the user may see and play the game.
// Public games are open to all enabled users; restricted games are visible to
// administrators and to users explicitly listed in game_access.
func (s *Store) CanUserAccessGame(userID, gameID int64) (bool, error) {
	var allowed int
	err := s.db.QueryRow(`SELECT CASE
		WHEN u.disabled<>0 THEN 0
		WHEN g.access_mode<>'restricted' THEN 1
		WHEN u.role='admin' THEN 1
		WHEN EXISTS(SELECT 1 FROM game_access ga WHERE ga.game_id=g.id AND ga.user_id=u.id) THEN 1
		WHEN EXISTS(SELECT 1 FROM game_group_access gga
		            JOIN user_group_members ugm ON ugm.group_id=gga.group_id
		            WHERE gga.game_id=g.id AND ugm.user_id=u.id) THEN 1
		ELSE 0 END
		FROM users u JOIN games g ON g.id=? WHERE u.id=?`, gameID, userID).Scan(&allowed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return allowed != 0, nil
}

// AllowedGameIDs returns the set of restricted games explicitly granted to a
// user. Public games are not included; callers combine both checks.
func (s *Store) AllowedGameIDs(userID int64) (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT game_id FROM game_access WHERE user_id=?
		UNION
		SELECT gga.game_id FROM game_group_access gga
		JOIN user_group_members ugm ON ugm.group_id=gga.group_id
		WHERE ugm.user_id=?`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var gid int64
		if err := rows.Scan(&gid); err != nil {
			return nil, err
		}
		out[gid] = true
	}
	return out, rows.Err()
}

func (s *Store) GetGameAccess(gameID int64) (string, []int64, []int64, error) {
	var mode string
	err := s.db.QueryRow(`SELECT access_mode FROM games WHERE id=?`, gameID).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil, errNotFound
	}
	if err != nil {
		return "", nil, nil, err
	}
	mode = normalizeGameAccessMode(mode)
	rows, err := s.db.Query(`SELECT user_id FROM game_access WHERE game_id=? ORDER BY user_id`, gameID)
	if err != nil {
		return "", nil, nil, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return "", nil, nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return "", nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return "", nil, nil, err
	}
	groupRows, err := s.db.Query(`SELECT group_id FROM game_group_access WHERE game_id=? ORDER BY group_id`, gameID)
	if err != nil {
		return "", nil, nil, err
	}
	defer groupRows.Close()
	groupIDs := []int64{}
	for groupRows.Next() {
		var id int64
		if err := groupRows.Scan(&id); err != nil {
			return "", nil, nil, err
		}
		groupIDs = append(groupIDs, id)
	}
	return mode, ids, groupIDs, groupRows.Err()
}

// SetGameAccess replaces a game's access policy. Changing the policy invalidates
// active runtime sessions and pending launch tickets for that game so a revoked
// player cannot keep playing through an old cookie or ticket.
func (s *Store) SetGameAccess(gameID int64, mode string, userIDs, groupIDs []int64) error {
	mode = normalizeGameAccessMode(mode)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE games SET access_mode=?, updated_at=? WHERE id=?`, mode, now(), gameID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	if _, err := tx.Exec(`DELETE FROM game_access WHERE game_id=?`, gameID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM game_group_access WHERE game_id=?`, gameID); err != nil {
		return err
	}
	if mode == gameAccessRestricted {
		seenUsers := map[int64]bool{}
		for _, uid := range userIDs {
			if uid <= 0 || seenUsers[uid] {
				continue
			}
			seenUsers[uid] = true
			if _, err := tx.Exec(`INSERT INTO game_access(game_id,user_id,created_at) VALUES(?,?,?)`, gameID, uid, now()); err != nil {
				return err
			}
		}
		seenGroups := map[int64]bool{}
		for _, gid := range groupIDs {
			if gid <= 0 || seenGroups[gid] {
				continue
			}
			seenGroups[gid] = true
			if _, err := tx.Exec(`INSERT INTO game_group_access(game_id,group_id,created_at) VALUES(?,?,?)`, gameID, gid, now()); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM runtime_sessions WHERE game_id=?`, gameID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM launch_tickets WHERE game_id=?`, gameID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateGameCache()
	s.clearRuntimeSessionCache()
	return nil
}

type UserGameState struct {
	Favorite        bool
	LastPlayedAt    *int64
	PlayCount       int
	PlaytimeSeconds int64
}

func (s *Store) GetUserGameState(userID, gameID int64) (UserGameState, error) {
	var st UserGameState
	var fav int
	var lp sql.NullInt64
	err := s.db.QueryRow(`SELECT favorite,last_played_at,play_count,playtime_seconds FROM user_games WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&fav, &lp, &st.PlayCount, &st.PlaytimeSeconds)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.Favorite = fav != 0
	if lp.Valid {
		v := lp.Int64
		st.LastPlayedAt = &v
	}
	return st, nil
}

func (s *Store) MapUserGameStates(userID int64) (map[int64]UserGameState, error) {
	rows, err := s.db.Query(`SELECT game_id,favorite,last_played_at,play_count,playtime_seconds FROM user_games WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]UserGameState{}
	for rows.Next() {
		var gid int64
		var fav int
		var lp sql.NullInt64
		var cnt int
		var pts int64
		if err := rows.Scan(&gid, &fav, &lp, &cnt, &pts); err != nil {
			return nil, err
		}
		st := UserGameState{Favorite: fav != 0, PlayCount: cnt, PlaytimeSeconds: pts}
		if lp.Valid {
			v := lp.Int64
			st.LastPlayedAt = &v
		}
		out[gid] = st
	}
	return out, rows.Err()
}

func (s *Store) ToggleFavorite(userID, gameID int64) (bool, error) {
	_, err := s.db.Exec(`INSERT INTO user_games(user_id,game_id,favorite) VALUES(?,?,1)
		ON CONFLICT(user_id,game_id) DO UPDATE SET favorite=1-favorite`, userID, gameID)
	if err != nil {
		return false, err
	}
	var fav int
	err = s.db.QueryRow(`SELECT favorite FROM user_games WHERE user_id=? AND game_id=?`, userID, gameID).Scan(&fav)
	return fav != 0, err
}

// ---------- save files ----------

type SaveMeta struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Version   int64  `json:"version"`
	Deleted   bool   `json:"deleted"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

func scanSaveMeta(sc interface{ Scan(...any) error }) (SaveMeta, error) {
	var m SaveMeta
	var deleted sql.NullInt64
	err := sc.Scan(&m.ID, &m.Name, &m.Size, &m.SHA256, &m.Version, &deleted, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return m, errNotFound
	}
	if deleted.Valid {
		m.Deleted = true
	}
	return m, err
}

func (s *Store) ListSaveMetas(userID, gameID int64) ([]SaveMeta, error) {
	rows, err := s.db.Query(`SELECT id,name,size,sha256,version,deleted_at,created_at,updated_at FROM save_files WHERE user_id=? AND game_id=? ORDER BY name`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SaveMeta{}
	for rows.Next() {
		m, err := scanSaveMeta(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SaveCounts returns per-game active save counts and total bytes for a user.
func (s *Store) SaveCounts(userID int64) (map[int64][2]int64, error) {
	rows, err := s.db.Query(`SELECT game_id, COUNT(*), COALESCE(SUM(size),0) FROM save_files WHERE user_id=? AND deleted_at IS NULL GROUP BY game_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][2]int64{}
	for rows.Next() {
		var gid, cnt, total int64
		if err := rows.Scan(&gid, &cnt, &total); err != nil {
			return nil, err
		}
		out[gid] = [2]int64{cnt, total}
	}
	return out, rows.Err()
}

type SnapshotFile struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
	Data    []byte `json:"-"`
}

type SnapshotTombstone struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
}

// SnapshotTombstones returns deleted save names and their tombstone versions so
// clients can safely recreate a previously deleted file without a false conflict.
func (s *Store) SnapshotTombstones(userID, gameID int64) ([]SnapshotTombstone, error) {
	rows, err := s.db.Query(`SELECT name,version FROM save_files WHERE user_id=? AND game_id=? AND deleted_at IS NOT NULL ORDER BY name`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SnapshotTombstone{}
	for rows.Next() {
		var t SnapshotTombstone
		if err := rows.Scan(&t.Name, &t.Version); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SnapshotFiles returns all active save files (with data) for runtime boot.
func (s *Store) SnapshotFiles(userID, gameID int64) ([]SnapshotFile, error) {
	rows, err := s.db.Query(`SELECT f.name,f.version,COALESCE(b.data,f.data) FROM save_files f
		LEFT JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.user_id=? AND f.game_id=? AND f.deleted_at IS NULL ORDER BY f.name`, userID, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SnapshotFile{}
	for rows.Next() {
		var f SnapshotFile
		if err := rows.Scan(&f.Name, &f.Version, &f.Data); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// LoadBootData reads the runtime boot snapshot (all save metadata/tombstones,
// active save data and plugin storage) inside one read transaction so the
// resulting payload is internally consistent.
func (s *Store) LoadBootData(userID, gameID int64) ([]SaveMeta, []SnapshotFile, []StorageEntry, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, nil, err
	}
	defer tx.Rollback()

	metas := []SaveMeta{}
	rows, err := tx.Query(`SELECT id,name,size,sha256,version,deleted_at,created_at,updated_at FROM save_files
		WHERE user_id=? AND game_id=? ORDER BY name`, userID, gameID)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		m, err := scanSaveMeta(rows)
		if err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		metas = append(metas, m)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	files := []SnapshotFile{}
	rows, err = tx.Query(`SELECT f.name,f.version,COALESCE(b.data,f.data) FROM save_files f
		LEFT JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.user_id=? AND f.game_id=? AND f.deleted_at IS NULL ORDER BY f.name`, userID, gameID)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		var f SnapshotFile
		if err := rows.Scan(&f.Name, &f.Version, &f.Data); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		files = append(files, f)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	storage := []StorageEntry{}
	rows, err = tx.Query(`SELECT storage_key,value,version FROM game_storage
		WHERE user_id=? AND game_id=? ORDER BY storage_key`, userID, gameID)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		var e StorageEntry
		if err := rows.Scan(&e.Key, &e.Value, &e.Version); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		storage = append(storage, e)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, nil, err
	}
	return metas, files, storage, nil
}

func (s *Store) GetSaveFileByName(userID, gameID int64, name string) (SaveFile, error) {
	var f SaveFile
	var deleted sql.NullInt64
	err := s.db.QueryRow(`SELECT f.id,f.user_id,f.game_id,f.name,COALESCE(b.data,f.data),f.size,f.sha256,f.version,f.deleted_at,f.created_at,f.updated_at
		FROM save_files f LEFT JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.user_id=? AND f.game_id=? AND f.name=?`, userID, gameID, name).
		Scan(&f.ID, &f.UserID, &f.GameID, &f.Name, &f.Data, &f.Size, &f.SHA256, &f.Version, &deleted, &f.CreatedAt, &f.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return f, errNotFound
	}
	if err != nil {
		return f, err
	}
	if deleted.Valid {
		f.Deleted = true
		f.DeletedAt = &deleted.Int64
	}
	return f, nil
}

// SaveFileDataByIDs loads the active blob data for the requested save rows in
// one query per chunk, avoiding an N+1 lookup when enriching save metadata.
func (s *Store) SaveFileDataByIDs(userID, gameID int64, ids []int64) (map[int64][]byte, error) {
	out := map[int64][]byte{}
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		if len(chunk) == 0 {
			continue
		}
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+2)
		args = append(args, userID, gameID)
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		rows, err := s.db.Query(`SELECT f.id,COALESCE(b.data,f.data) FROM save_files f
			LEFT JOIN save_blobs b ON b.sha256=f.sha256
			WHERE f.user_id=? AND f.game_id=? AND f.id IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var data []byte
			if err := rows.Scan(&id, &data); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = data
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) GetSaveFileByID(id, userID, gameID int64) (SaveFile, error) {
	var f SaveFile
	var deleted sql.NullInt64
	err := s.db.QueryRow(`SELECT f.id,f.user_id,f.game_id,f.name,COALESCE(b.data,f.data),f.size,f.sha256,f.version,f.deleted_at,f.created_at,f.updated_at
		FROM save_files f LEFT JOIN save_blobs b ON b.sha256=f.sha256
		WHERE f.id=? AND f.user_id=? AND f.game_id=?`, id, userID, gameID).
		Scan(&f.ID, &f.UserID, &f.GameID, &f.Name, &f.Data, &f.Size, &f.SHA256, &f.Version, &deleted, &f.CreatedAt, &f.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return f, errNotFound
	}
	if deleted.Valid {
		f.Deleted = true
		f.DeletedAt = &deleted.Int64
	}
	return f, err
}

// checkQuota verifies that replacing/adding a save file keeps the user's active
// saves within quota_bytes. excludeFileID removes the file being overwritten
// from the current active total. quota_bytes <= 0 means unlimited.
func checkQuota(tx *sql.Tx, userID, excludeFileID, addBytes int64) error {
	var quota int64
	if err := tx.QueryRow(`SELECT quota_bytes FROM users WHERE id=?`, userID).Scan(&quota); err != nil {
		return err
	}
	if quota <= 0 {
		return nil
	}
	q := `SELECT COALESCE(SUM(size),0) FROM save_files WHERE user_id=? AND deleted_at IS NULL`
	args := []any{userID}
	if excludeFileID > 0 {
		q += ` AND id<>?`
		args = append(args, excludeFileID)
	}
	var used int64
	if err := tx.QueryRow(q, args...).Scan(&used); err != nil {
		return err
	}
	if used+addBytes > quota {
		return errQuotaExceeded
	}
	return nil
}

// PutSaveFile writes a save file transactionally with optimistic concurrency.
// baseVersion == 0 means "must not currently exist (or must be a fresh tombstone/never created)".
func (s *Store) PutSaveFile(userID, gameID int64, name string, data []byte, sha string, baseVersion int64, reason string, keep int) (SaveMeta, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return SaveMeta{}, err
	}
	defer tx.Rollback()
	ts := now()
	var id, version int64
	var deleted sql.NullInt64
	err = tx.QueryRow(`SELECT id,version,deleted_at FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).Scan(&id, &version, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		if baseVersion != 0 {
			return SaveMeta{}, errConflict
		}
		if err := checkQuota(tx, userID, 0, int64(len(data))); err != nil {
			return SaveMeta{}, err
		}
		if err := putBlobTx(tx, sha, data); err != nil {
			return SaveMeta{}, err
		}
		newVersion := int64(1)
		res, err := tx.Exec(`INSERT INTO save_files(user_id,game_id,name,data,size,sha256,version,deleted_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,NULL,?,?)`,
			userID, gameID, name, emptyBlob, len(data), sha, newVersion, ts, ts)
		if err != nil {
			return SaveMeta{}, err
		}
		id, _ = res.LastInsertId()
		version = newVersion
		if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,data,size,sha256,reason,created_at) VALUES(?,?,?,?,?,?,?)`,
			id, version, emptyBlob, len(data), sha, reason, ts); err != nil {
			return SaveMeta{}, err
		}
	} else if err != nil {
		return SaveMeta{}, err
	} else {
		if version != baseVersion {
			return SaveMeta{}, errConflict
		}
		if err := checkQuota(tx, userID, id, int64(len(data))); err != nil {
			return SaveMeta{}, err
		}
		if err := putBlobTx(tx, sha, data); err != nil {
			return SaveMeta{}, err
		}
		newVersion := version + 1
		if _, err := tx.Exec(`UPDATE save_files SET data=?, size=?, sha256=?, version=?, deleted_at=NULL, updated_at=? WHERE id=?`,
			emptyBlob, len(data), sha, newVersion, ts, id); err != nil {
			return SaveMeta{}, err
		}
		if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,data,size,sha256,reason,created_at) VALUES(?,?,?,?,?,?,?)`,
			id, newVersion, emptyBlob, len(data), sha, reason, ts); err != nil {
			return SaveMeta{}, err
		}
		version = newVersion
	}
	if err := trimRevisions(tx, id, keep); err != nil {
		return SaveMeta{}, err
	}
	if err := tx.Commit(); err != nil {
		return SaveMeta{}, err
	}
	return SaveMeta{ID: id, Name: name, Size: int64(len(data)), SHA256: sha, Version: version, CreatedAt: ts, UpdatedAt: ts}, nil
}

func trimRevisions(tx *sql.Tx, fileID int64, keep int) error {
	if keep < 1 {
		keep = 1
	}
	_, err := tx.Exec(`DELETE FROM save_revisions WHERE save_file_id=? AND id NOT IN (
		SELECT id FROM save_revisions WHERE save_file_id=? ORDER BY version DESC LIMIT ?)`, fileID, fileID, keep)
	return err
}

// PruneOldRevisions deletes revision history entries older than maxAge while
// always keeping the newest revision of every save file. maxAge <= 0 is a no-op.
func (s *Store) PruneOldRevisions(maxAge time.Duration, ts int64) (int64, error) {
	if maxAge <= 0 {
		return 0, nil
	}
	cutoff := ts - int64(maxAge.Seconds())
	res, err := s.db.Exec(`DELETE FROM save_revisions WHERE created_at < ? AND EXISTS (
		SELECT 1 FROM save_revisions newer
		WHERE newer.save_file_id = save_revisions.save_file_id AND newer.version > save_revisions.version)`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteSaveFile soft-deletes a save file by bumping its version (tombstone).
func (s *Store) DeleteSaveFile(userID, gameID int64, name string, baseVersion int64) (SaveMeta, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return SaveMeta{}, err
	}
	defer tx.Rollback()
	ts := now()
	var id, version, size, createdAt int64
	var sha string
	var deleted sql.NullInt64
	err = tx.QueryRow(`SELECT id,version,size,sha256,deleted_at,created_at FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).Scan(&id, &version, &size, &sha, &deleted, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		if baseVersion == 0 {
			return SaveMeta{Name: name, Deleted: true, Version: 0, UpdatedAt: ts}, nil
		}
		return SaveMeta{}, errConflict
	}
	if err != nil {
		return SaveMeta{}, err
	}
	if version != baseVersion {
		return SaveMeta{}, errConflict
	}
	if deleted.Valid {
		return SaveMeta{ID: id, Name: name, Size: size, SHA256: sha, Version: version, Deleted: true, CreatedAt: createdAt, UpdatedAt: deleted.Int64}, nil
	}
	newVersion := version + 1
	if _, err := tx.Exec(`UPDATE save_files SET version=?, deleted_at=?, updated_at=? WHERE id=?`, newVersion, ts, ts, id); err != nil {
		return SaveMeta{}, err
	}
	if err := tx.Commit(); err != nil {
		return SaveMeta{}, err
	}
	return SaveMeta{ID: id, Name: name, Size: size, SHA256: sha, Version: newVersion, Deleted: true, CreatedAt: createdAt, UpdatedAt: ts}, nil
}

// CurrentSaveVersion returns current version and deletion state (0,true if absent).
func (s *Store) CurrentSaveVersion(userID, gameID int64, name string) (int64, bool, error) {
	var v int64
	var deleted sql.NullInt64
	err := s.db.QueryRow(`SELECT version,deleted_at FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).Scan(&v, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, true, nil
	}
	if err != nil {
		return 0, true, err
	}
	return v, deleted.Valid, nil
}

// ListRevisions lists all content revisions of a save file, newest first.
func (s *Store) ListRevisions(fileID int64) ([]Revision, error) {
	rows, err := s.db.Query(`SELECT id,version,size,sha256,reason,created_at FROM save_revisions WHERE save_file_id=? ORDER BY version DESC`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.ID, &r.Version, &r.Size, &r.SHA256, &r.Reason, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRevision(fileID, version int64) (Revision, error) {
	var r Revision
	err := s.db.QueryRow(`SELECT r.id,r.version,r.size,r.sha256,r.reason,r.created_at,COALESCE(b.data,r.data)
		FROM save_revisions r LEFT JOIN save_blobs b ON b.sha256=r.sha256
		WHERE r.save_file_id=? AND r.version=?`, fileID, version).
		Scan(&r.ID, &r.Version, &r.Size, &r.SHA256, &r.Reason, &r.CreatedAt, &r.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNotFound
	}
	return r, err
}

// ManagerPutSave overwrites/restores a save file from the manager UI. It ignores
// optimistic concurrency because the caller is the manager acting on current state.
func (s *Store) ManagerPutSave(userID, gameID int64, name string, data []byte, sha, reason string, keep int) (SaveMeta, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return SaveMeta{}, err
	}
	defer tx.Rollback()
	ts := now()
	var id, version int64
	err = tx.QueryRow(`SELECT id,version FROM save_files WHERE user_id=? AND game_id=? AND name=?`, userID, gameID, name).Scan(&id, &version)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkQuota(tx, userID, 0, int64(len(data))); err != nil {
			return SaveMeta{}, err
		}
		if err := putBlobTx(tx, sha, data); err != nil {
			return SaveMeta{}, err
		}
		version = 1
		res, err := tx.Exec(`INSERT INTO save_files(user_id,game_id,name,data,size,sha256,version,deleted_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,NULL,?,?)`,
			userID, gameID, name, emptyBlob, len(data), sha, version, ts, ts)
		if err != nil {
			return SaveMeta{}, err
		}
		id, _ = res.LastInsertId()
	} else if err != nil {
		return SaveMeta{}, err
	} else {
		if err := checkQuota(tx, userID, id, int64(len(data))); err != nil {
			return SaveMeta{}, err
		}
		if err := putBlobTx(tx, sha, data); err != nil {
			return SaveMeta{}, err
		}
		version++
		if _, err := tx.Exec(`UPDATE save_files SET data=?, size=?, sha256=?, version=?, deleted_at=NULL, updated_at=? WHERE id=?`, emptyBlob, len(data), sha, version, ts, id); err != nil {
			return SaveMeta{}, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO save_revisions(save_file_id,version,data,size,sha256,reason,created_at) VALUES(?,?,?,?,?,?,?)`, id, version, emptyBlob, len(data), sha, reason, ts); err != nil {
		return SaveMeta{}, err
	}
	if err := trimRevisions(tx, id, keep); err != nil {
		return SaveMeta{}, err
	}
	if err := tx.Commit(); err != nil {
		return SaveMeta{}, err
	}
	return SaveMeta{ID: id, Name: name, Size: int64(len(data)), SHA256: sha, Version: version, CreatedAt: ts, UpdatedAt: ts}, nil
}

func (s *Store) DeleteAllSaves(userID, gameID int64) error {
	_, err := s.db.Exec(`DELETE FROM save_files WHERE user_id=? AND game_id=?`, userID, gameID)
	return err
}

// ---------- events ----------

func (s *Store) AddEvent(gameID int64, userID *int64, level, message string) {
	if len(message) > 2000 {
		message = message[:2000]
	}
	_, _ = s.db.Exec(`INSERT INTO game_events(game_id,user_id,level,message,created_at) VALUES(?,?,?,?,?)`, gameID, userID, level, message, now())
	_, _ = s.db.Exec(`DELETE FROM game_events WHERE id NOT IN (SELECT id FROM game_events ORDER BY id DESC LIMIT 2000)`)
}

func (s *Store) ListEvents(gameID int64, limit int) ([]map[string]any, error) {
	return s.ListEventsFiltered(gameID, 0, "", limit)
}

// ListEventsFiltered returns runtime diagnostics for a game newest first, with
// optional level filtering and before_id pagination.
func (s *Store) ListEventsFiltered(gameID, beforeID int64, level string, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	q := `SELECT id,level,message,created_at FROM game_events WHERE game_id=?`
	args := []any{gameID}
	if level != "" && level != "all" {
		q += ` AND level=?`
		args = append(args, level)
	}
	if beforeID > 0 {
		q += ` AND id<?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, created int64
		var level, message string
		if err := rows.Scan(&id, &level, &message, &created); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "level": level, "message": message, "created_at": created})
	}
	return out, rows.Err()
}

// PruneOldEvents deletes runtime diagnostics created before cutoff (Unix seconds).
func (s *Store) PruneOldEvents(cutoff int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM game_events WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneOldPlaytime deletes daily playtime rows whose day (YYYY-MM-DD) is before cutoffDay.
func (s *Store) PruneOldPlaytime(cutoffDay string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM playtime_daily WHERE day < ?`, cutoffDay)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneOldAuditLogs deletes audit entries created before cutoff (Unix seconds).
func (s *Store) PruneOldAuditLogs(cutoff int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM audit_logs WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ClearEvents removes all runtime diagnostics recorded for a game.
func (s *Store) ClearEvents(gameID int64) error {
	_, err := s.db.Exec(`DELETE FROM game_events WHERE game_id=?`, gameID)
	return err
}

// metaJSON is a tiny helper for any future game metadata storage.
func metaJSON(v any) string {
	b, _ := json.Marshal(v)
	return strings.TrimSpace(string(b))
}
