package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// configFlagInfo records one CLI flag and its matching environment variable
// for documentation/coverage tests.
type configFlagInfo struct {
	Name string
	Env  string
}

// configFlags wraps a FlagSet and keeps the flag/env mapping in one place so
// flag definitions, environment defaults and the README table stay in sync.
// Optional TOML values supply defaults between environment variables and
// built-in defaults.
type configFlags struct {
	fs       *flag.FlagSet
	infos    []configFlagInfo
	toml     map[string]any
	tomlUsed map[string]bool
	tomlErrs []error
}

func newConfigFlags(name string) *configFlags {
	return &configFlags{fs: flag.NewFlagSet(name, flag.ContinueOnError)}
}

func (cf *configFlags) record(name, envKey string) {
	cf.infos = append(cf.infos, configFlagInfo{Name: name, Env: envKey})
}

func (cf *configFlags) tomlValue(name string) (any, bool) {
	if cf.toml == nil {
		return nil, false
	}
	v, ok := cf.toml[name]
	if !ok {
		return nil, false
	}
	if cf.tomlUsed == nil {
		cf.tomlUsed = map[string]bool{}
	}
	cf.tomlUsed[name] = true
	return v, true
}

func tomlTypeName(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case int64:
		return "integer"
	case float64:
		return "float"
	case []any:
		return "array"
	case map[string]any:
		return "table"
	case time.Time:
		return "datetime"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func (cf *configFlags) tomlTypeError(name, want string, v any) {
	cf.tomlErrs = append(cf.tomlErrs, fmt.Errorf("key %q must be %s (got %s)", name, want, tomlTypeName(v)))
}

func (cf *configFlags) tomlStringValue(name, def string) string {
	v, ok := cf.tomlValue(name)
	if !ok {
		return def
	}
	s, ok := v.(string)
	if !ok {
		cf.tomlTypeError(name, "a string", v)
		return def
	}
	return s
}

func (cf *configFlags) tomlStringListValue(name, def, sep string) string {
	v, ok := cf.tomlValue(name)
	if !ok {
		return def
	}
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for i, item := range x {
			s, ok := item.(string)
			if !ok {
				cf.tomlErrs = append(cf.tomlErrs, fmt.Errorf("key %q element %d must be a string (got %s)", name, i, tomlTypeName(item)))
				return def
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, sep)
	default:
		cf.tomlTypeError(name, "a string or an array of strings", v)
		return def
	}
}

func (cf *configFlags) tomlBoolValue(name string, def bool) bool {
	v, ok := cf.tomlValue(name)
	if !ok {
		return def
	}
	b, ok := v.(bool)
	if !ok {
		cf.tomlTypeError(name, "a boolean", v)
		return def
	}
	return b
}

func (cf *configFlags) tomlIntValue(name string, def int) int {
	v, ok := cf.tomlValue(name)
	if !ok {
		return def
	}
	n, ok := v.(int64)
	if !ok {
		cf.tomlTypeError(name, "an integer", v)
		return def
	}
	if int64(int(n)) != n {
		cf.tomlErrs = append(cf.tomlErrs, fmt.Errorf("key %q is out of range for an integer", name))
		return def
	}
	return int(n)
}

func (cf *configFlags) tomlErr() error {
	if len(cf.tomlErrs) > 0 {
		return errors.Join(cf.tomlErrs...)
	}
	if len(cf.toml) == 0 {
		return nil
	}
	var unknown []string
	for key := range cf.toml {
		if !cf.tomlUsed[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return fmt.Errorf("unknown config key(s): %s (keys must match command-line flag names without '-', e.g. addr, game-routing)", strings.Join(unknown, ", "))
}

func (cf *configFlags) StringVar(dst *string, name, envKey, def, usage string) {
	def = cf.tomlStringValue(name, def)
	cf.fs.StringVar(dst, name, env(envKey, def), usage)
	cf.record(name, envKey)
}

func (cf *configFlags) StringListVar(dst *string, name, envKey, def, sep, usage string) {
	def = cf.tomlStringListValue(name, def, sep)
	cf.fs.StringVar(dst, name, env(envKey, def), usage)
	cf.record(name, envKey)
}

func (cf *configFlags) BoolVar(dst *bool, name, envKey string, def bool, usage string) {
	def = cf.tomlBoolValue(name, def)
	cf.fs.BoolVar(dst, name, envBool(envKey, def), usage)
	cf.record(name, envKey)
}

func (cf *configFlags) IntVar(dst *int, name, envKey string, def int, usage string) {
	def = cf.tomlIntValue(name, def)
	cf.fs.IntVar(dst, name, envInt(envKey, def), usage)
	cf.record(name, envKey)
}

func (cf *configFlags) NonNegIntVar(dst *int, name, envKey string, def int, usage string) {
	def = cf.tomlIntValue(name, def)
	cf.fs.IntVar(dst, name, envNonNegInt(envKey, def), usage)
	cf.record(name, envKey)
}

func (cf *configFlags) Int64Var(dst *int64, name, envKey string, def int, usage string) {
	def = cf.tomlIntValue(name, def)
	cf.fs.Int64Var(dst, name, int64(envInt(envKey, def)), usage)
	cf.record(name, envKey)
}

// parseTOMLConfigFile decodes a flat TOML config file keyed by flag name.
func parseTOMLConfigFile(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseTOMLConfig(data)
}

func parseTOMLConfig(data []byte) (map[string]any, error) {
	var raw map[string]any
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(raw))
	for key, value := range raw {
		name := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "_", "-"))
		if name == "" {
			return nil, fmt.Errorf("invalid empty config key")
		}
		if name == "config" {
			return nil, fmt.Errorf("key %q cannot be set inside a config file; use -config or RMO_CONFIG", key)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("duplicate config key %q (keys differ only by case or '_' vs '-')", key)
		}
		if _, nested := value.(map[string]any); nested {
			return nil, fmt.Errorf("key %q: TOML tables are not supported; use flat keys matching flag names", key)
		}
		out[name] = value
	}
	return out, nil
}

// registerConfigFlags defines every CLI flag (with environment variable
// defaults) on cf. roots and trustedProxiesRaw point to caller-owned strings so
// parsed values survive after registration.
func registerConfigFlags(cf *configFlags, cfg *Config, roots, trustedProxiesRaw *string) {
	cf.StringVar(&cfg.ConfigFile, "config", "RMO_CONFIG", "", "path to an optional TOML configuration file (flags and RMO_* environment variables override its values)")
	cf.StringVar(&cfg.Addr, "addr", "RMO_ADDR", "127.0.0.1:8080", "listen address")
	cf.StringVar(&cfg.NodeAddr, "node-addr", "RMO_NODE_ADDR", "", "optional listen address for reverse storage-node WebSocket connections (empty disables reverse mode)")
	cf.StringVar(&cfg.NodeTLSCert, "node-tls-cert", "RMO_NODE_TLS_CERT", "", "TLS certificate file for the reverse storage-node listener (ws/wss; both cert and key enable TLS)")
	cf.StringVar(&cfg.NodeTLSKey, "node-tls-key", "RMO_NODE_TLS_KEY", "", "TLS private key file for the reverse storage-node listener")
	cf.StringVar(&cfg.DataDir, "data", "RMO_DATA_DIR", "./data", "data directory")
	cf.StringVar(&cfg.GameBaseDomain, "game-domain", "RMO_GAME_BASE_DOMAIN", "localhost", "base domain for per-game subdomains")
	cf.StringVar(&cfg.GameRouting, "game-routing", "RMO_GAME_ROUTING", "host", "game URL routing: host (per-game subdomains), path (prefix paths), or both")
	cf.StringVar(&cfg.GamePathPrefix, "game-path-prefix", "RMO_GAME_PATH_PREFIX", "/play", "URL prefix for path-based game routing")
	cf.StringVar(&cfg.GameScheme, "game-scheme", "RMO_GAME_SCHEME", "http", "scheme used for game origins")
	cf.StringVar(&cfg.GamePort, "game-port", "RMO_GAME_PORT", "", "port used for game origins (defaults to manager port)")
	cf.StringVar(&cfg.PublicURL, "public-url", "RMO_PUBLIC_URL", "", "public manager URL, e.g. https://rmo.example.com")
	cf.StringVar(&cfg.MetadataProxy, "metadata-proxy", "RMO_METADATA_PROXY", "", "optional HTTP(S)/SOCKS proxy URL for fetching bgm.tv / DLsite metadata, e.g. http://127.0.0.1:7890")
	cf.StringVar(&cfg.PprofAddr, "pprof-addr", "RMO_PPROF_ADDR", "", "optional separate listen address for net/http/pprof, e.g. 127.0.0.1:6060 (empty disables)")
	cf.StringVar(&cfg.MetricsAddr, "metrics-addr", "RMO_METRICS_ADDR", "", "optional separate listen address for Prometheus /metrics, /healthz and /readyz, e.g. 127.0.0.1:6061 (empty disables)")
	cf.StringVar(&cfg.LogFormat, "log-format", "RMO_LOG_FORMAT", "text", "log output format: text or json")
	cf.StringVar(&cfg.LogLevel, "log-level", "RMO_LOG_LEVEL", "info", "minimum log level: debug, info, warn or error")
	cf.StringListVar(roots, "library-roots", "RMO_LIBRARY_ROOTS", "", ";", "semicolon separated directories that can be scanned")
	cf.StringVar(&cfg.CheatDir, "cheat-dir", "RMO_CHEAT_DIR", "", "override the bundled cheat UI with a directory containing init/import.js (served at /cheat/)")
	cf.BoolVar(&cfg.DisableCheat, "no-cheat", "RMO_NO_CHEAT", false, "disable the bundled cheat UI (game-local cheat folders still work)")
	cf.BoolVar(&cfg.CookieSecure, "cookie-secure", "RMO_COOKIE_SECURE", false, "set Secure on cookies (use with HTTPS)")
	cf.IntVar(&cfg.MaxArchiveUploadMB, "max-archive-upload-mb", "RMO_MAX_ARCHIVE_UPLOAD_MB", 4096, "maximum size in MiB of a game archive uploaded from the admin web UI")
	cf.Int64Var(&cfg.MaxSaveBytes, "max-save-mb", "RMO_MAX_SAVE_MB", 32, "maximum bytes per save file, in MiB")
	cf.IntVar(&cfg.HistoryKeep, "history-keep", "RMO_HISTORY_KEEP", 10, "save revisions kept per file")
	cf.IntVar(&cfg.SessionTTLDays, "session-days", "RMO_SESSION_DAYS", 30, "manager session lifetime in days")
	cf.IntVar(&cfg.RuntimeTTLHours, "runtime-hours", "RMO_RUNTIME_HOURS", 24, "game runtime session lifetime in hours")
	cf.BoolVar(&cfg.AllowOpenRegistr, "open-registration", "RMO_ALLOW_REGISTRATION", false, "allow self-registration")
	cf.IntVar(&cfg.SnapshotLimit, "snapshot-limit", "RMO_SNAPSHOT_LIMIT", 20, "maximum save snapshots kept per user and game")
	cf.NonNegIntVar(&cfg.LoginMaxFails, "login-max-fails", "RMO_LOGIN_MAX_FAILS", 10, "failed login attempts per IP before temporary lock (0 disables)")
	cf.IntVar(&cfg.LoginLockMinutes, "login-lock-minutes", "RMO_LOGIN_LOCK_MINUTES", 5, "login lock duration in minutes")
	cf.StringListVar(trustedProxiesRaw, "trusted-proxies", "RMO_TRUSTED_PROXIES", "", ",", "comma-separated trusted reverse proxy IPs/CIDRs for X-Forwarded-For")
	cf.NonNegIntVar(&cfg.PasswordMinLength, "password-min-length", "RMO_PASSWORD_MIN_LENGTH", 8, "minimum password length in characters (0 disables the minimum)")
	cf.NonNegIntVar(&cfg.RegisterMaxPerHour, "register-max-per-hour", "RMO_REGISTER_MAX_PER_HOUR", 5, "maximum self-registrations per client IP per hour (0 disables the limit)")
	cf.StringVar(&cfg.RegisterInviteCode, "register-invite-code", "RMO_REGISTER_INVITE_CODE", "", "optional invite code required for self-registration")
	cf.NonNegIntVar(&cfg.HealthCheckHours, "health-check-hours", "RMO_HEALTH_CHECK_HOURS", 0, "automatic game health check interval in hours (0 disables)")
	cf.StringVar(&cfg.HealthWebhookURL, "health-webhook-url", "RMO_HEALTH_WEBHOOK_URL", "", "optional webhook URL notified when a health check finds unhealthy games")
	cf.NonNegIntVar(&cfg.AutoSnapshotHours, "auto-snapshot-hours", "RMO_AUTO_SNAPSHOT_HOURS", 24, "automatic snapshot interval in hours (0 disables)")
	cf.IntVar(&cfg.AutoSnapshotKeep, "auto-snapshot-keep", "RMO_AUTO_SNAPSHOT_KEEP", 5, "automatic snapshots kept per user and game")
	cf.NonNegIntVar(&cfg.AutoSnapshotMaxMB, "auto-snapshot-max-mb", "RMO_AUTO_SNAPSHOT_MAX_MB", 0, "maximum total size in MiB of automatic snapshots per user and game; 0 disables the size cap")
	cf.NonNegIntVar(&cfg.HistoryFileMaxMB, "history-file-max-mb", "RMO_HISTORY_FILE_MAX_MB", 0, "maximum total size in MiB of revision history per save file; 0 disables the size cap")
	cf.NonNegIntVar(&cfg.HistoryMaxAgeDays, "history-max-age-days", "RMO_HISTORY_MAX_AGE_DAYS", 0, "delete save revisions older than this many days (0 keeps all)")
	cf.NonNegIntVar(&cfg.EventRetentionDays, "event-retention-days", "RMO_EVENT_RETENTION_DAYS", 30, "delete runtime diagnostics older than this many days (0 keeps all)")
	cf.NonNegIntVar(&cfg.PlaytimeRetentionDays, "playtime-retention-days", "RMO_PLAYETIME_RETENTION_DAYS", 400, "delete daily playtime rows older than this many days (0 keeps all)")
	cf.NonNegIntVar(&cfg.AuditRetentionDays, "audit-retention-days", "RMO_AUDIT_RETENTION_DAYS", 0, "delete audit log entries older than this many days (0 keeps only the latest 5000 rows)")
	cf.NonNegIntVar(&cfg.TrashRetentionDays, "trash-retention-days", "RMO_TRASH_RETENTION_DAYS", 0, "permanently delete games from the recycle bin after this many days (0 keeps them forever)")
	cf.StringVar(&cfg.BackupDir, "backup-dir", "RMO_BACKUP_DIR", "", "directory for automatic backups (default <data>/backups)")
	cf.StringVar(&cfg.BackupEncryptionKey, "backup-encryption-key", "RMO_BACKUP_ENCRYPTION_KEY", "", "passphrase used to encrypt automatic and downloaded database backups (AES-256-GCM + Argon2id; empty disables encryption)")
	cf.StringVar(&cfg.SaveEncryptionKey, "save-encryption-key", "RMO_SAVE_ENCRYPTION_KEY", "", "passphrase used to encrypt cloud save blobs at rest (AES-256-GCM; empty stores plaintext)")
	cf.StringVar(&cfg.SaveEncryptionOldKeys, "save-encryption-old-keys", "RMO_SAVE_ENCRYPTION_OLD_KEYS", "", "comma/newline separated previous save encryption passphrases accepted for reading old blobs; startup re-encrypts them with the current key")
	cf.StringVar(&cfg.StorageSecretsKey, "storage-secrets-key", "RMO_STORAGE_SECRETS_KEY", "", "32-byte key (base64 or hex) encrypting storage backend credentials; overrides <data>/storage-secrets.key")
	cf.StringVar(&cfg.StorageSecretsKeyFile, "storage-secrets-key-file", "RMO_STORAGE_SECRETS_KEY_FILE", "", "path to a file containing the storage backend secrets key (raw 32 bytes, base64 or hex)")
	cf.NonNegIntVar(&cfg.MinFreeDiskMB, "min-free-disk-mb", "RMO_MIN_FREE_DISK_MB", 256, "reject new uploads/saves and warn when free space in the data directory drops below this many MiB (0 disables the protection)")
	cf.StringVar(&cfg.BackupS3Bucket, "backup-s3-bucket", "RMO_BACKUP_S3_BUCKET", "", "optional S3 bucket for offsite backup copies (reuses -s3-endpoint/-s3-region/credentials; empty disables offsite upload)")
	cf.StringVar(&cfg.BackupS3Prefix, "backup-s3-prefix", "RMO_BACKUP_S3_PREFIX", "", "optional object key prefix for offsite backups")
	cf.StringVar(&cfg.PackDir, "pack-dir", "RMO_PACK_DIR", "", "directory for converted .rmopk game packs (default <data>/packs)")
	cf.NonNegIntVar(&cfg.MaintenanceMinutes, "maintenance-minutes", "RMO_MAINTENANCE_MINUTES", 30, "interval in minutes for background cleanup and retention pruning; 0 disables periodic cleanup")
	cf.NonNegIntVar(&cfg.SnapshotCheckMinutes, "snapshot-check-minutes", "RMO_SNAPSHOT_CHECK_MINUTES", 30, "how often to check for due automatic save snapshots, in minutes; actual interval is -auto-snapshot-hours; 0 disables periodic checks")
	cf.NonNegIntVar(&cfg.BackupCheckMinutes, "backup-check-minutes", "RMO_BACKUP_CHECK_MINUTES", 30, "how often to check for due scheduled backups, in minutes; actual interval is -backup-hours; 0 disables periodic checks")
	cf.NonNegIntVar(&cfg.BackupHours, "backup-hours", "RMO_BACKUP_HOURS", 24, "automatic database backup interval in hours (0 disables)")
	cf.IntVar(&cfg.BackupKeep, "backup-keep", "RMO_BACKUP_KEEP", 7, "number of automatic database backups to keep")
	cf.IntVar(&cfg.BootLazyMiB, "boot-lazy-mb", "RMO_BOOT_LAZY_MB", 2, "total save size threshold (MiB) for lazy boot save loading")
	cf.NonNegIntVar(&cfg.CacheTTLMinutes, "cache-ttl-minutes", "RMO_CACHE_TTL_MINUTES", 30, "TTL in minutes for boot payload and save summary caches (0 disables expiry)")
	cf.IntVar(&cfg.StorageMaxValueKB, "storage-max-value-kb", "RMO_STORAGE_MAX_VALUE_KB", 256, "maximum size per plugin storage entry in KiB")
	cf.IntVar(&cfg.StorageMaxTotalKB, "storage-max-total-kb", "RMO_STORAGE_MAX_TOTAL_KB", 4096, "maximum total plugin storage size per user and game in KiB")
	cf.IntVar(&cfg.StorageMaxEntries, "storage-max-entries", "RMO_STORAGE_MAX_ENTRIES", 500, "maximum number of plugin storage entries per user and game")
	cf.StringVar(&cfg.S3Endpoint, "s3-endpoint", "RMO_S3_ENDPOINT", "", "S3-compatible endpoint, e.g. http://192.168.1.5:3900 (empty disables S3)")
	cf.StringVar(&cfg.S3Region, "s3-region", "RMO_S3_REGION", "garage", "S3 region (match the server's configured region; Garage and unconfigured SeaweedFS accept any)")
	cf.StringVar(&cfg.S3Bucket, "s3-bucket", "RMO_S3_BUCKET", "", "S3 bucket for game files")
	cf.StringVar(&cfg.S3Prefix, "s3-prefix", "RMO_S3_PREFIX", "", "optional key prefix that scopes S3 scanning and uploads")
	cf.StringVar(&cfg.S3AccessKey, "s3-access-key", "RMO_S3_ACCESS_KEY", "", "S3 access key id")
	cf.StringVar(&cfg.S3SecretKey, "s3-secret-key", "RMO_S3_SECRET_KEY", "", "S3 secret access key")
	cf.BoolVar(&cfg.S3PathStyle, "s3-path-style", "RMO_S3_PATH_STYLE", true, "use path-style S3 addressing (supported by Garage/SeaweedFS/MinIO)")
	cf.IntVar(&cfg.S3UploadWorkers, "s3-upload-workers", "RMO_S3_UPLOAD_WORKERS", s3UploadDefaultWorkers, "concurrent upload workers when uploading a local game to S3")
	cf.IntVar(&cfg.S3CacheMB, "s3-cache-mb", "RMO_S3_CACHE_MB", s3FileCacheDefaultMB, "total S3 game file content cache size in MiB")
	cf.IntVar(&cfg.S3CacheEntryMB, "s3-cache-entry-mb", "RMO_S3_CACHE_ENTRY_MB", s3FileCacheDefaultEntryMB, "maximum cached S3 object size in MiB")
	cf.IntVar(&cfg.S3CacheTTLMinutes, "s3-cache-ttl-minutes", "RMO_S3_CACHE_TTL_MINUTES", s3FileCacheDefaultTTLMin, "S3 file content cache TTL in minutes")
	cf.StringVar(&cfg.DatabaseURL, "database-url", "RMO_DATABASE_URL", "", "database URL: empty uses SQLite in <data>/rmo.db; postgres://... uses PostgreSQL")
	cf.IntVar(&cfg.DBReadConns, "db-read-conns", "RMO_DB_READ_CONNS", defaultDBReadConns, "size of the dedicated read connection pool (1 disables the pool and uses the write connection)")
	cf.IntVar(&cfg.DBWriteConns, "db-write-conns", "RMO_DB_WRITE_CONNS", defaultDBWriteConns, "size of the PostgreSQL write connection pool (1 serializes all writes on one connection; SQLite always uses 1)")
	cf.IntVar(&cfg.APITimeoutMinutes, "api-timeout-minutes", "RMO_API_TIMEOUT_MINUTES", defaultAPITimeoutMinutes, "read/write timeout in minutes for regular manager and runtime API requests")
	cf.IntVar(&cfg.LongOperationTimeoutMinutes, "long-op-timeout-minutes", "RMO_LONG_OP_TIMEOUT_MINUTES", defaultLongOperationTimeoutMinutes, "timeout in minutes for long operations such as backup restore/download and pack conversion")
	cf.IntVar(&cfg.ArchiveUploadTimeoutMinutes, "archive-upload-timeout-minutes", "RMO_ARCHIVE_UPLOAD_TIMEOUT_MINUTES", defaultArchiveUploadTimeoutMinutes, "request body read timeout in minutes for uploading game archives")
	cf.NonNegIntVar(&cfg.GameStreamIdleTimeoutMinutes, "game-stream-idle-timeout-minutes", "RMO_GAME_STREAM_IDLE_TIMEOUT_MINUTES", 0, "idle write timeout in minutes for large streamed game file downloads; 0 disables the limit")
	cf.IntVar(&cfg.SMBPoolSize, "smb-pool-size", "RMO_SMB_POOL_SIZE", defaultSMBPoolSize, "maximum concurrent SMB2 connections per SMB storage backend (1-64)")
	cf.NonNegIntVar(&cfg.SMBStreamIdleTimeoutMinutes, "smb-stream-idle-timeout-minutes", "RMO_SMB_STREAM_IDLE_TIMEOUT_MINUTES", defaultSMBStreamIdleTimeoutMinutes, "idle read timeout in minutes for streaming SMB game files; 0 disables the timeout")
	cf.BoolVar(&cfg.SMBPackLocalTemp, "smb-pack-local-temp", "RMO_SMB_PACK_LOCAL_TEMP", false, "build pack conversions for SMB targets in a local temp file then upload (fallback for SMB servers that do not support reliable random-access writes)")
	cf.BoolVar(&cfg.S3ArchiveDirect, "s3-archive-direct", "RMO_S3_ARCHIVE_DIRECT", false, "convert S3 tar/zip/7z archives directly through range reads without downloading a local temp archive")
	cf.IntVar(&cfg.PackPrefetchWorkers, "pack-prefetch-workers", "RMO_PACK_PREFETCH_WORKERS", defaultPackPrefetchWorkers, "concurrent prefetch workers when packing (0=auto based on CPU/file sizes, 1-32 explicit)")
	cf.IntVar(&cfg.PackPrefetchMaxMB, "pack-prefetch-max-mb", "RMO_PACK_PREFETCH_MAX_MB", defaultPackPrefetchMaxFile>>20, "maximum file size in MiB prefetched in parallel when packing S3 directory games; larger files stream sequentially")
	cf.IntVar(&cfg.PackReadAheadKB, "pack-readahead-kb", "RMO_PACK_READAHEAD_KB", defaultPackReadAheadKB, "S3 pack small-file read-ahead block size in KiB (16-4096)")
	cf.NonNegIntVar(&cfg.PackMaxCompressMB, "pack-max-compress-mb", "RMO_PACK_MAX_COMPRESS_MB", 0, "maximum file size in MiB eligible for compression when packing (0 uses built-in limits: auto 16, all 64)")
	cf.BoolVar(&cfg.PackNoSync, "pack-no-sync", "RMO_PACK_NO_SYNC", false, "skip the final fsync for locally built temporary .rmopk packs and remote-node stream/cached pack sinks (direct SMB/local pack writer outputs still sync)")
}

func loadConfig() Config {
	cfg, err := loadConfigArgs(os.Args[1:])
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	return cfg
}

// loadConfigArgs resolves configuration with precedence:
// command-line flags > RMO_* environment variables > TOML config file > defaults.
func loadConfigArgs(args []string) (Config, error) {
	return buildConfig(args, probeConfigPath(args))
}

// probeConfigPath parses args with built-in/env defaults to find the -config
// flag (or RMO_CONFIG) before loading the TOML file that supplies defaults.
func probeConfigPath(args []string) string {
	cfg := Config{}
	cf := newConfigFlags("rmo")
	cf.fs.SetOutput(io.Discard)
	var roots, trustedProxiesRaw string
	registerConfigFlags(cf, &cfg, &roots, &trustedProxiesRaw)
	_ = cf.fs.Parse(args)
	return strings.TrimSpace(cfg.ConfigFile)
}

func buildConfig(args []string, configPath string) (Config, error) {
	configPath = strings.TrimSpace(configPath)
	var tomlValues map[string]any
	if configPath != "" {
		values, err := parseTOMLConfigFile(configPath)
		if err != nil {
			return Config{}, fmt.Errorf("config file %s: %w", configPath, err)
		}
		tomlValues = values
	}
	cfg := Config{}
	cf := newConfigFlags("rmo")
	cf.toml = tomlValues
	var roots, trustedProxiesRaw string
	registerConfigFlags(cf, &cfg, &roots, &trustedProxiesRaw)
	if err := cf.fs.Parse(args); err != nil {
		return Config{}, err
	}
	if err := cf.tomlErr(); err != nil {
		if configPath != "" {
			return Config{}, fmt.Errorf("config file %s: %w", configPath, err)
		}
		return Config{}, err
	}
	return normalizeConfig(cfg, roots, trustedProxiesRaw), nil
}

// loadEnvConfig loads configuration from RMO_* environment variables and an
// optional RMO_CONFIG TOML file (no CLI flags), used by offline CLI commands
// that may need S3 access.
func loadEnvConfig() Config {
	cfg, err := buildConfig(nil, os.Getenv("RMO_CONFIG"))
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	return cfg
}
