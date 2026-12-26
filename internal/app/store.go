package app

import (
	"context"
	"database/sql"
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

const (
	defaultDBReadConns  = 4
	maxDBReadConns      = 64
	defaultDBWriteConns = 4
	maxDBWriteConns     = 32
)

// StoreOptions tunes optional store behavior such as the connection pools.
type StoreOptions struct {
	// ReadConns is the size of the dedicated read-only connection pool. Values
	// <= 1 disable the pool and route reads through the write connection
	// (the historical behavior).
	ReadConns int
	// WriteConns is the size of the PostgreSQL write connection pool. SQLite
	// always keeps a single write connection. Values <= 1 serialize all
	// PostgreSQL write transactions on one connection.
	WriteConns int
}

// RetentionLimits caps storage consumed by automatic snapshots and revision
// history. Zero or negative values disable the corresponding cap.
type RetentionLimits struct {
	AutoSnapshotMaxBytes int64 // total logical size of automatic snapshots per user+game
	HistoryFileMaxBytes  int64 // total revision history size per save file
}

type Store struct {
	db     *sql.DB
	readDB *sql.DB
	dbPath string
	driver string
	dbURL  string

	retentionMu     sync.RWMutex
	retentionLimits RetentionLimits

	// txGate lets backup restore pause every write transaction while swapping
	// tables. Normal write transactions only take the read lock.
	txGate sync.RWMutex

	// Cached audit_logs row count so AddAudit only trims in batches.
	auditMu         sync.Mutex
	auditCount      int64
	auditCountKnown bool

	storageLimits StorageLimits

	// Read-through caches for hot game-host lookups. All writes in this file
	// invalidate the corresponding cache after committing their DB changes.
	gameMu       sync.RWMutex
	gamesByID    map[int64]Game
	gamesByKey   map[string]Game
	gamesByRoot  map[string]Game
	runtimeMu    sync.RWMutex
	runtimeCache map[runtimeSessionCacheKey]runtimeSessionCacheEntry

	// onBootChange is set by App so writes affecting the runtime boot payload
	// can invalidate cached payloads and ETags immediately.
	onBootChange func(userID, gameID int64)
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
	Developer     string `json:"developer"`
	Publisher     string `json:"publisher"`
	ReleaseDate   string `json:"release_date"`
	SourceURL     string `json:"source_url"`
	Enabled       bool   `json:"enabled"`
	RuntimeConfig string `json:"runtime_config,omitempty"`
	AccessMode    string `json:"access_mode"`
	StorageKind   string `json:"storage_kind,omitempty"`
	S3Bucket      string `json:"s3_bucket,omitempty"`
	S3Prefix      string `json:"s3_prefix,omitempty"`
	WebPrefix     string `json:"web_prefix,omitempty"`
	BackendID     int64  `json:"storage_backend_id,omitempty"`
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

// SetRetentionLimits sets the size caps applied to automatic snapshots and
// revision history. Intended to be called at startup (or in tests) before
// serving requests.
func (s *Store) SetRetentionLimits(l RetentionLimits) {
	if l.AutoSnapshotMaxBytes < 0 {
		l.AutoSnapshotMaxBytes = 0
	}
	if l.HistoryFileMaxBytes < 0 {
		l.HistoryFileMaxBytes = 0
	}
	s.retentionMu.Lock()
	s.retentionLimits = l
	s.retentionMu.Unlock()
}

func (s *Store) RetentionLimits() RetentionLimits {
	s.retentionMu.RLock()
	l := s.retentionLimits
	s.retentionMu.RUnlock()
	return l
}

// SetStorageLimits applies non-positive fields as defaults and is intended to
// be called once at startup before serving requests.
func (s *Store) SetStorageLimits(l StorageLimits) {
	defer s.invalidateBoot(0, 0)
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

func (s *Store) isPostgres() bool { return s.driver == "postgres" }

// DatabaseDriver reports the active storage backend ("sqlite" or "postgres").
func (s *Store) DatabaseDriver() string {
	if s.isPostgres() {
		return "postgres"
	}
	return "sqlite"
}

func (s *Store) storageValueBytesExpr() string {
	if s.isPostgres() {
		return "octet_length(value)"
	}
	return "length(CAST(value AS BLOB))"
}

func OpenStore(dataDir string) (*Store, error) {
	return OpenStoreWithURL(dataDir, "")
}

// OpenStoreWithURL opens either SQLite in dataDir (when databaseURL is empty)
// or a PostgreSQL database when databaseURL begins with postgres:// or
// postgresql:// using the default read pool configuration.
func OpenStoreWithURL(dataDir, databaseURL string) (*Store, error) {
	return OpenStoreWithOptions(dataDir, databaseURL, StoreOptions{ReadConns: defaultDBReadConns, WriteConns: defaultDBWriteConns})
}

// OpenStoreWithOptions opens the store with explicit pool tuning. SQLite keeps
// one write connection. PostgreSQL can use a write pool because write
// transactions take per-scope advisory locks (users, games, access admin) to
// preserve optimistic-concurrency, quota and snapshot semantics while writes
// for different users proceed in parallel. Pure reads use a separate pool.
func OpenStoreWithOptions(dataDir, databaseURL string, opts StoreOptions) (*Store, error) {
	if opts.ReadConns < 1 {
		opts.ReadConns = 1
	}
	if opts.ReadConns > maxDBReadConns {
		opts.ReadConns = maxDBReadConns
	}
	if opts.WriteConns < 1 {
		opts.WriteConns = 1
	}
	if opts.WriteConns > maxDBWriteConns {
		opts.WriteConns = maxDBWriteConns
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	databaseURL = strings.TrimSpace(databaseURL)
	driver := "sqlite"
	dbPath := ""
	var (
		db  *sql.DB
		err error
	)
	if databaseURL != "" {
		if !isPostgresURL(databaseURL) {
			return nil, fmt.Errorf("unsupported database URL: only postgres:// or postgresql:// URLs are supported")
		}
		driver = "postgres"
		db, err = openPostgresDB(databaseURL, opts.WriteConns)
		if err != nil {
			return nil, err
		}
	} else {
		dbPath = filepath.Join(dataDir, "rmo.db")
		db, err = sql.Open("sqlite", sqliteDSN(dbPath))
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
	}
	s := &Store{
		db:            db,
		readDB:        db,
		dbPath:        dbPath,
		driver:        driver,
		dbURL:         databaseURL,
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
	if opts.ReadConns > 1 {
		var readDB *sql.DB
		if driver == "postgres" {
			readDB, err = openPostgresReadDB(databaseURL, opts.ReadConns)
		} else {
			readDB, err = openSQLiteReadDB(dbPath, opts.ReadConns)
		}
		if err != nil {
			db.Close()
			return nil, err
		}
		if err := readDB.Ping(); err != nil {
			readDB.Close()
			db.Close()
			return nil, err
		}
		s.readDB = readDB
	}
	// Opportunistic cleanup of expired auth artifacts.
	_ = s.CleanupExpired()
	return s, nil
}

// rdb returns the connection pool used for pure read queries.
func (s *Store) rdb() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

// withTx runs fn inside a write transaction and commits it when fn returns
// nil. On PostgreSQL callers must take the advisory lock for every resource
// they read-then-write (lockUserTx, lockGameTx, lockAccessTx) at the start of
// fn so concurrent write transactions preserve the same serialization rules
// as SQLite's single connection.
func (s *Store) withTx(fn func(tx *sql.Tx) error) error {
	s.txGate.RLock()
	defer s.txGate.RUnlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// beginReadTx starts a consistent read transaction. PostgreSQL uses a
// repeatable-read snapshot so multi-query payloads (boot data, backups) stay
// internally consistent even while concurrent writes commit.
func (s *Store) beginReadTx() (*sql.Tx, error) {
	if s.isPostgres() {
		return s.rdb().BeginTx(context.Background(), &sql.TxOptions{
			Isolation: sql.LevelRepeatableRead,
			ReadOnly:  true,
		})
	}
	return s.rdb().Begin()
}

const (
	lockScopeUser   int64 = 1
	lockScopeGame   int64 = 2
	lockScopeAccess int64 = 3
)

// advisoryLockKey packs a scope and a positive resource id into one 64-bit
// PostgreSQL advisory lock key.
func advisoryLockKey(scope, id int64) int64 {
	return (scope << 48) | (id & 0xFFFFFFFFFFFF)
}

// lockTx takes a transaction-scoped PostgreSQL advisory lock. SQLite already
// serializes writers through its single write connection, so this is a no-op
// there. Locks are released automatically at commit or rollback.
func (s *Store) lockTx(tx *sql.Tx, scope, id int64) error {
	if !s.isPostgres() {
		return nil
	}
	_, err := tx.Exec(`SELECT pg_advisory_xact_lock(?)`, advisoryLockKey(scope, id))
	return err
}

func (s *Store) lockUserTx(tx *sql.Tx, userID int64) error {
	return s.lockTx(tx, lockScopeUser, userID)
}

func (s *Store) lockGameTx(tx *sql.Tx, gameID int64) error {
	return s.lockTx(tx, lockScopeGame, gameID)
}

// lockAccessTx serializes global access-control mutations such as user group
// membership and game access policy changes.
func (s *Store) lockAccessTx(tx *sql.Tx) error {
	return s.lockTx(tx, lockScopeAccess, 0)
}

// setBootInvalidator registers the callback used to drop cached boot payloads.
func (s *Store) setBootInvalidator(fn func(userID, gameID int64)) {
	s.onBootChange = fn
}

// invalidateBoot notifies the app that boot-relevant data changed. A zero
// userID or gameID acts as a wildcard; both zero clears every entry.
func (s *Store) invalidateBoot(userID, gameID int64) {
	if s.onBootChange != nil {
		s.onBootChange(userID, gameID)
	}
}

func openSQLiteReadDB(dbPath string, conns int) (*sql.DB, error) {
	dsn := "file:" + filepath.ToSlash(dbPath) + "?_pragma=busy_timeout(8000)&_pragma=query_only(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)
	return db, nil
}

// CleanupExpired removes expired manager sessions, launch tickets and runtime
// sessions. It is called on startup and periodically by the server.
func (s *Store) CleanupExpired() error {
	ts := now()
	s.pruneRuntimeSessionCache(ts)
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
	if s.isPostgres() {
		return nil
	}
	_, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// DatabaseBytes reports the database footprint in bytes.
func (s *Store) DatabaseBytes() int64 {
	if s.isPostgres() {
		var n int64
		if err := s.rdb().QueryRow(`SELECT pg_database_size(current_database())`).Scan(&n); err == nil {
			return n
		}
		return 0
	}
	var total int64
	for _, name := range []string{"rmo.db", "rmo.db-wal", "rmo.db-shm"} {
		if st, err := os.Stat(filepath.Join(filepath.Dir(s.dbPath), name)); err == nil && !st.IsDir() {
			total += st.Size()
		}
	}
	return total
}

// Ping verifies the database connection is usable (readiness checks).
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("database not initialized")
	}
	return s.rdb().PingContext(ctx)
}

// Close closes the underlying database handles.
func (s *Store) Close() error {
	var err error
	if s.readDB != nil && s.readDB != s.db {
		err = s.readDB.Close()
	}
	if cerr := s.db.Close(); err == nil {
		err = cerr
	}
	return err
}

// BackupTo writes a consistent online backup of the database to path as a
// standalone SQLite file (the destination file must not exist). For SQLite
// this uses VACUUM INTO on a short-lived dedicated connection; for PostgreSQL
// it exports all application tables into a temporary SQLite database.
func (s *Store) BackupTo(path string) error {
	if s.isPostgres() {
		return s.backupPostgresToSQLite(path)
	}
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

type sqlExecutor interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func (s *Store) migrate() error {
	if s.isPostgres() {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := s.migrateWith(tx, true); err != nil {
			return err
		}
		return tx.Commit()
	}
	return s.migrateWith(s.db, false)
}

func (s *Store) migrateWith(q sqlExecutor, pg bool) error {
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

// putBlobTx stores content once per SHA-256. data may be truncated to zero
// bytes in the referring row; read paths join save_blobs by sha256.
func putBlobTx(tx *sql.Tx, sha string, data []byte) error {
	_, err := tx.Exec(`INSERT INTO save_blobs(sha256,data,size) VALUES(?,?,?) ON CONFLICT(sha256) DO NOTHING`, sha, data, len(data))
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

func now() int64 { return time.Now().Unix() }

func (s *Store) CountUsers() (int, error) {
	var n int
	return n, s.rdb().QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
}

func (s *Store) CreateUser(username, hash, role string) (User, error) {
	u := User{Username: username, PasswordHash: hash, Role: role, CreatedAt: now()}
	if err := s.db.QueryRow(`INSERT INTO users(username,password_hash,role,created_at) VALUES(?,?,?,?) RETURNING id`,
		username, hash, role, u.CreatedAt).Scan(&u.ID); err != nil {
		return u, err
	}
	return u, nil
}

var errSetupAlreadyCompleted = errors.New("setup already completed")

// CreateFirstAdmin atomically verifies that no user exists and creates the
// initial administrator. Concurrent setup requests serialize on the access
// lock (PostgreSQL) or the single write connection (SQLite), so only one can
// succeed and every other caller receives errSetupAlreadyCompleted.
func (s *Store) CreateFirstAdmin(username, hash string) (User, error) {
	var u User
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockAccessTx(tx); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errSetupAlreadyCompleted
		}
		u = User{Username: username, PasswordHash: hash, Role: "admin", CreatedAt: now()}
		return tx.QueryRow(`INSERT INTO users(username,password_hash,role,created_at) VALUES(?,?,?,?) RETURNING id`,
			username, hash, "admin", u.CreatedAt).Scan(&u.ID)
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

const userCols = `id,username,password_hash,role,disabled,quota_bytes,totp_enabled,created_at`

func (s *Store) GetUserByUsername(username string) (User, error) {
	return scanUser(s.rdb().QueryRow(`SELECT `+userCols+` FROM users WHERE LOWER(username)=LOWER(?)`, username))
}

func (s *Store) GetUser(id int64) (User, error) {
	return scanUser(s.rdb().QueryRow(`SELECT `+userCols+` FROM users WHERE id=?`, id))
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
	rows, err := s.rdb().Query(`SELECT ` + userCols + ` FROM users ORDER BY id`)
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
	rows, err := s.rdb().Query(`SELECT user_id, COUNT(*), COALESCE(SUM(size),0) FROM save_files WHERE deleted_at IS NULL GROUP BY user_id`)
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
	err := s.withTx(func(tx *sql.Tx) error {
		if err := s.lockUserTx(tx, id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM users WHERE id=?`, id)
		return err
	})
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
