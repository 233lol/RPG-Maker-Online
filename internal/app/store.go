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

	"rpgmaker-online/internal/savecrypto"

	_ "modernc.org/sqlite"
	"rpgmaker-online/internal/config"
)

var (
	errNotFound       = errors.New("not found")
	errConflict       = errors.New("conflict")
	errQuotaExceeded  = errors.New("quota exceeded")
	errSnapshotLimit  = errors.New("snapshot limit reached")
	errNoSaves        = errors.New("no saves")
	errSnapshotLocked = errors.New("snapshot is locked")
)

// StorageLimits bounds plugin storage per user and game.
type StorageLimits = config.StorageLimits

func defaultStorageLimits() StorageLimits {
	return StorageLimits{
		MaxValueBytes: storageMaxValueBytes,
		MaxTotalBytes: storageMaxTotalBytes,
		MaxEntries:    storageMaxEntries,
	}
}

const (
	defaultDBReadConns  = config.DefaultDBReadConns
	maxDBReadConns      = config.MaxDBReadConns
	defaultDBWriteConns = config.DefaultDBWriteConns
	maxDBWriteConns     = config.MaxDBWriteConns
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
type RetentionLimits = config.RetentionLimits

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

	saveCipherMu   sync.RWMutex
	saveCipher     *savecrypto.Cipher
	saveOldCiphers []*savecrypto.Cipher

	// Read-through caches for hot game-host lookups. All writes in this file
	// invalidate the corresponding cache after committing their DB changes.
	gameMu          sync.RWMutex
	gamesByID       map[int64]Game
	gamesByKey      map[string]Game
	gamesByRoot     map[string]Game
	detailMu        sync.RWMutex
	detailVersions  map[int64]uint64
	detailGlobalGen uint64
	runtimeMu       sync.RWMutex
	runtimeCache    map[runtimeSessionCacheKey]runtimeSessionCacheEntry
	runtimeCacheGen uint64
	runtimeFlight   flightGroup[User]
	managerMu       sync.RWMutex
	managerCache    map[string]managerSessionCacheEntry
	managerCacheGen uint64
	managerFlight   flightGroup[User]
	managerTouchMu  sync.Mutex
	managerTouches  map[string]int64
	eventMu         sync.Mutex
	eventCount      int64
	eventCountKnown bool

	// settingsMu guards the read-through cache for app_settings rows queried
	// on hot runtime asset paths. SetAppSetting and database restores
	// invalidate it.
	settingsMu    sync.RWMutex
	settingsCache map[string]string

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

type managerSessionCacheEntry struct {
	user    User
	expires int64
}

type User struct {
	ID              int64  `json:"id"`
	Username        string `json:"username"`
	PasswordHash    string `json:"-"`
	Role            string `json:"role"`
	Disabled        bool   `json:"disabled"`
	QuotaBytes      int64  `json:"quota_bytes"`
	Bio             string `json:"bio"`
	DisplayName     string `json:"display_name,omitempty"`
	TOTPEnabled     bool   `json:"totp_enabled"`
	AvatarUpdatedAt int64  `json:"avatar_updated_at,omitempty"`
	CreatedAt       int64  `json:"created_at"`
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
	lockScopeBlob   int64 = 4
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

// Blob writers take a shared advisory lock, while orphan cleanup takes it
// exclusively. That lets save writes for different users run in parallel while
// preventing cleanup from deleting a blob a concurrent writer just injected or
// is about to reference.
func (s *Store) lockBlobSharedTx(tx *sql.Tx) error {
	if !s.isPostgres() {
		return nil
	}
	_, err := tx.Exec(`SELECT pg_advisory_xact_lock_shared(?)`, advisoryLockKey(lockScopeBlob, 0))
	return err
}

func (s *Store) lockBlobExclusiveTx(tx *sql.Tx) error {
	if !s.isPostgres() {
		return nil
	}
	_, err := tx.Exec(`SELECT pg_advisory_xact_lock(?)`, advisoryLockKey(lockScopeBlob, 0))
	return err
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
	s.clearManagerSessionCache()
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

// putBlobTx stores content once per SHA-256. data may be truncated to zero
// bytes in the referring row; read paths join save_blobs by sha256.
func (s *Store) putBlobTx(tx *sql.Tx, sha string, data []byte) error {
	if err := s.lockBlobSharedTx(tx); err != nil {
		return err
	}
	stored, err := s.encodeBlobData(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO save_blobs(sha256,data,size) VALUES(?,?,?) ON CONFLICT(sha256) DO NOTHING`, sha, stored, len(data))
	return err
}

// CleanupOrphanBlobs removes content blobs no longer referenced by any save,
// revision or snapshot. It runs opportunistically after deletions and shares a
// lock with putBlobTx so concurrent writers cannot race its reference check.
func (s *Store) CleanupOrphanBlobs() error {
	return s.withTx(func(tx *sql.Tx) error {
		if err := s.lockBlobExclusiveTx(tx); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM save_blobs WHERE
			NOT EXISTS(SELECT 1 FROM save_files f WHERE f.sha256=save_blobs.sha256)
			AND NOT EXISTS(SELECT 1 FROM save_revisions r WHERE r.sha256=save_blobs.sha256)
			AND NOT EXISTS(SELECT 1 FROM save_snapshot_files sf WHERE sf.sha256=save_blobs.sha256)`)
		return err
	})
}

func (s *Store) bumpGameDetailCache(gameID int64) {
	s.detailMu.Lock()
	if s.detailVersions == nil {
		s.detailVersions = map[int64]uint64{}
	}
	s.detailVersions[gameID]++
	s.detailMu.Unlock()
}

func (s *Store) bumpAllGameDetailCaches() {
	s.detailMu.Lock()
	s.detailGlobalGen++
	s.detailVersions = nil
	s.detailMu.Unlock()
}

func (s *Store) gameDetailCacheParts(gameID int64) (uint64, uint64) {
	s.detailMu.RLock()
	gen, ver := s.detailGlobalGen, s.detailVersions[gameID]
	s.detailMu.RUnlock()
	return gen, ver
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

const userCols = `id,username,password_hash,role,disabled,quota_bytes,totp_enabled,created_at,bio,avatar_updated_at,display_name`

func (s *Store) GetUserByUsername(username string) (User, error) {
	return scanUser(s.rdb().QueryRow(`SELECT `+userCols+` FROM users WHERE LOWER(username)=LOWER(?)`, username))
}

func (s *Store) GetUser(id int64) (User, error) {
	return scanUser(s.rdb().QueryRow(`SELECT `+userCols+` FROM users WHERE id=?`, id))
}

func scanUser(row *sql.Row) (User, error) {
	var u User
	var disabled, totpEnabled int
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.QuotaBytes, &totpEnabled, &u.CreatedAt, &u.Bio, &u.AvatarUpdatedAt, &u.DisplayName)
	if errors.Is(err, sql.ErrNoRows) {
		return u, errNotFound
	}
	u.Disabled = disabled != 0
	u.TOTPEnabled = totpEnabled != 0
	return u, err
}

func (s *Store) ListUsers() ([]User, error) {
	return s.listUsersQuery(`SELECT ` + userCols + ` FROM users ORDER BY id`)
}

// ListUsersPage returns one page of users plus the total user count.
func (s *Store) ListUsersPage(limit, offset int) ([]User, int, error) {
	var total int
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM users`).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	users, err := s.listUsersQuery(`SELECT `+userCols+` FROM users ORDER BY id LIMIT ? OFFSET ?`, limit, offset)
	return users, total, err
}

func (s *Store) listUsersQuery(query string, args ...any) ([]User, error) {
	rows, err := s.rdb().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		var u User
		var disabled, totpEnabled int
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.QuotaBytes, &totpEnabled, &u.CreatedAt, &u.Bio, &u.AvatarUpdatedAt, &u.DisplayName); err != nil {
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
		s.clearManagerSessionCache()
	}
	return err
}

// UpdateUserBio stores the self-service profile biography.
func (s *Store) UpdateUserBio(id int64, bio string) error {
	_, err := s.db.Exec(`UPDATE users SET bio=? WHERE id=?`, bio, id)
	if err == nil {
		s.clearManagerSessionCache()
	}
	return err
}

// UpdateUserDisplayName stores the self-service display name.
func (s *Store) UpdateUserDisplayName(id int64, name string) error {
	_, err := s.db.Exec(`UPDATE users SET display_name=? WHERE id=?`, name, id)
	if err == nil {
		s.clearManagerSessionCache()
		s.clearRuntimeSessionCache()
	}
	return err
}

func (s *Store) UpdateUserPassword(id int64, hash string) error {
	_, err := s.db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hash, id)
	if err == nil {
		s.clearRuntimeSessionCache()
		s.clearManagerSessionCache()
	}
	return err
}

func (s *Store) UpdateUserQuota(id, quotaBytes int64) error {
	_, err := s.db.Exec(`UPDATE users SET quota_bytes=? WHERE id=?`, quotaBytes, id)
	if err == nil {
		s.clearRuntimeSessionCache()
		s.clearManagerSessionCache()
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
		s.clearManagerSessionCache()
	}
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
