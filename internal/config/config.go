package config

import (
	"fmt"
	"log"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"rpgmaker-online/internal/clientip"
)

// Config holds all runtime configuration. Values come from flags, env vars or
// an optional TOML config file.
type Config struct {
	ConfigFile                   string
	Addr                         string
	NodeAddr                     string
	NodeTLSCert                  string
	NodeTLSKey                   string
	DataDir                      string
	GameBaseDomain               string
	GameRouting                  string
	GamePathPrefix               string
	GameScheme                   string
	GamePort                     string
	PublicURL                    string
	MetadataProxy                string
	PprofAddr                    string
	MetricsAddr                  string
	LogFormat                    string
	LogLevel                     string
	LibraryRoots                 []string
	CheatDir                     string
	DisableCheat                 bool
	CookieSecure                 bool
	MaxSaveBytes                 int64
	MaxArchiveUploadMB           int
	HistoryKeep                  int
	SessionTTLDays               int
	RuntimeTTLHours              int
	AllowOpenRegistr             bool
	SnapshotLimit                int
	LoginMaxFails                int
	LoginLockMinutes             int
	TrustedProxies               []netip.Prefix
	PasswordMinLength            int
	RegisterMaxPerHour           int
	RegisterInviteCode           string
	HealthCheckHours             int
	HealthWebhookURL             string
	AutoSnapshotHours            int
	AutoSnapshotKeep             int
	AutoSnapshotMaxMB            int
	HistoryFileMaxMB             int
	HistoryMaxAgeDays            int
	EventRetentionDays           int
	PlaytimeRetentionDays        int
	AuditRetentionDays           int
	TrashRetentionDays           int
	BackupDir                    string
	BackupEncryptionKey          string
	SaveEncryptionKey            string
	SaveEncryptionOldKeys        string
	StorageSecretsKey            string
	StorageSecretsKeyFile        string
	MinFreeDiskMB                int
	BackupS3Bucket               string
	BackupS3Prefix               string
	PackDir                      string
	MaintenanceMinutes           int
	SnapshotCheckMinutes         int
	BackupCheckMinutes           int
	BackupHours                  int
	BackupKeep                   int
	BootLazyMiB                  int
	CacheTTLMinutes              int
	StorageMaxValueKB            int
	StorageMaxTotalKB            int
	StorageMaxEntries            int
	S3Endpoint                   string
	S3Region                     string
	S3Bucket                     string
	S3Prefix                     string
	S3AccessKey                  string
	S3SecretKey                  string
	S3PathStyle                  bool
	S3UploadWorkers              int
	S3CacheMB                    int
	S3CacheEntryMB               int
	S3CacheTTLMinutes            int
	DatabaseURL                  string
	DBReadConns                  int
	DBWriteConns                 int
	APITimeoutMinutes            int
	LongOperationTimeoutMinutes  int
	ArchiveUploadTimeoutMinutes  int
	GameStreamIdleTimeoutMinutes int
	SMBPoolSize                  int
	SMBStreamIdleTimeoutMinutes  int
	SMBPackLocalTemp             bool
	S3ArchiveDirect              bool
	PackPrefetchWorkers          int
	PackPrefetchMaxMB            int
	PackReadAheadKB              int
	PackMaxCompressMB            int
	PackNoSync                   bool
}

func (c Config) s3Configured() bool {
	return c.S3Bucket != "" && c.S3AccessKey != "" && c.S3SecretKey != ""
}

func (c Config) backupS3Configured() bool {
	return c.BackupS3Bucket != ""
}

const defaultSMBStreamIdleTimeoutMinutes = 10

func (c Config) smbStreamIdleTimeout() time.Duration {
	if c.SMBStreamIdleTimeoutMinutes <= 0 {
		return 0
	}
	return time.Duration(c.SMBStreamIdleTimeoutMinutes) * time.Minute
}

// smbPoolSize returns the bounded number of concurrent SMB2 connections each
// SMB backend may open (idle + in-flight).
func (c Config) smbPoolSize() int {
	n := c.SMBPoolSize
	if n < 1 {
		n = defaultSMBPoolSize
	}
	if n > maxSMBPoolSize {
		n = maxSMBPoolSize
	}
	return n
}

func (c Config) s3CacheBytes() int64 {
	mb := c.S3CacheMB
	if mb < 1 {
		mb = s3FileCacheDefaultMB
	}
	return int64(mb) << 20
}

func (c Config) s3CacheEntryBytes() int64 {
	mb := c.S3CacheEntryMB
	if mb < 1 {
		mb = s3FileCacheDefaultEntryMB
	}
	return int64(mb) << 20
}

// s3CacheEntryLimit caps a single cached object by both the per-entry and total
// content cache limits.
func (c Config) s3CacheEntryLimit() int64 {
	entry := c.s3CacheEntryBytes()
	if total := c.s3CacheBytes(); total < entry {
		return total
	}
	return entry
}

func (c Config) s3CacheTTL() time.Duration {
	minutes := c.S3CacheTTLMinutes
	if minutes < 1 {
		minutes = s3FileCacheDefaultTTLMin
	}
	return time.Duration(minutes) * time.Minute
}

func (c Config) s3UploadWorkers() int {
	n := c.S3UploadWorkers
	if n < 1 {
		return s3UploadDefaultWorkers
	}
	if n > s3UploadMaxWorkers {
		return s3UploadMaxWorkers
	}
	return n
}

const (
	defaultAPITimeoutMinutes           = 5
	defaultLongOperationTimeoutMinutes = 30
	defaultArchiveUploadTimeoutMinutes = 60
)

func (c Config) apiTimeout() time.Duration {
	m := c.APITimeoutMinutes
	if m <= 0 {
		m = defaultAPITimeoutMinutes
	}
	return time.Duration(m) * time.Minute
}

func (c Config) longOperationTimeout() time.Duration {
	m := c.LongOperationTimeoutMinutes
	if m <= 0 {
		m = defaultLongOperationTimeoutMinutes
	}
	return time.Duration(m) * time.Minute
}

func (c Config) packPrefetchWorkers() int {
	w := c.PackPrefetchWorkers
	if w <= 0 {
		return 0 // auto based on GOMAXPROCS and file sizes
	}
	if w > 32 {
		w = 32
	}
	return w
}

func (c Config) packPrefetchMaxFile() int64 {
	mb := c.PackPrefetchMaxMB
	if mb < 1 {
		return defaultPackPrefetchMaxFile
	}
	if mb > 256 {
		mb = 256
	}
	return int64(mb) << 20
}

func (c Config) packReadAheadBlockSize() int64 {
	kb := c.PackReadAheadKB
	if kb <= 0 {
		kb = defaultPackReadAheadKB
	}
	if kb < 16 {
		kb = 16
	}
	if kb > 4096 {
		kb = 4096
	}
	return int64(kb) << 10
}

func (c Config) packMaxCompressBytes() int64 {
	mb := c.PackMaxCompressMB
	if mb <= 0 {
		return 0
	}
	if mb > maxPackCompressMB {
		mb = maxPackCompressMB
	}
	return int64(mb) << 20
}

func (c Config) gameStreamIdleTimeout() time.Duration {
	if c.GameStreamIdleTimeoutMinutes <= 0 {
		return 0
	}
	return time.Duration(c.GameStreamIdleTimeoutMinutes) * time.Minute
}

func (c Config) archiveUploadTimeout() time.Duration {
	m := c.ArchiveUploadTimeoutMinutes
	if m <= 0 {
		m = defaultArchiveUploadTimeoutMinutes
	}
	return time.Duration(m) * time.Minute
}

func (c Config) maintenanceInterval() time.Duration {
	if c.MaintenanceMinutes <= 0 {
		return 0
	}
	return time.Duration(c.MaintenanceMinutes) * time.Minute
}

func (c Config) snapshotCheckInterval() time.Duration {
	if c.SnapshotCheckMinutes <= 0 {
		return 0
	}
	return time.Duration(c.SnapshotCheckMinutes) * time.Minute
}

func (c Config) backupCheckInterval() time.Duration {
	if c.BackupCheckMinutes <= 0 {
		return 0
	}
	return time.Duration(c.BackupCheckMinutes) * time.Minute
}

func (c Config) autoSnapshotMaxBytes() int64 {
	if c.AutoSnapshotMaxMB <= 0 {
		return 0
	}
	return int64(c.AutoSnapshotMaxMB) << 20
}

func (c Config) historyFileMaxBytes() int64 {
	if c.HistoryFileMaxMB <= 0 {
		return 0
	}
	return int64(c.HistoryFileMaxMB) << 20
}

func (c Config) retentionLimits() RetentionLimits {
	return RetentionLimits{
		AutoSnapshotMaxBytes: c.autoSnapshotMaxBytes(),
		HistoryFileMaxBytes:  c.historyFileMaxBytes(),
	}
}

func (c Config) bootLazyBytes() int64 {
	if c.BootLazyMiB > 0 {
		return int64(c.BootLazyMiB) << 20
	}
	return bootLazyBytesThreshold
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func envNonNegInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

// normalizeConfig clamps flag values and resolves derived paths/settings.
func normalizeConfig(cfg Config, roots, trustedProxiesRaw string) Config {
	cfg.MetadataProxy = strings.TrimSpace(cfg.MetadataProxy)
	cfg.MetricsAddr = strings.TrimSpace(cfg.MetricsAddr)
	cfg.NodeAddr = strings.TrimSpace(cfg.NodeAddr)
	cfg.NodeTLSCert = strings.TrimSpace(cfg.NodeTLSCert)
	cfg.NodeTLSKey = strings.TrimSpace(cfg.NodeTLSKey)
	cfg.LogFormat = normalizeLogFormat(cfg.LogFormat)
	cfg.LogLevel = normalizeLogLevel(cfg.LogLevel)
	if cfg.MaxSaveBytes < 1 {
		cfg.MaxSaveBytes = 1
	}
	if cfg.HistoryKeep < 1 {
		cfg.HistoryKeep = 1
	}
	if cfg.SessionTTLDays < 1 {
		cfg.SessionTTLDays = 1
	}
	if cfg.RuntimeTTLHours < 1 {
		cfg.RuntimeTTLHours = 1
	}
	if cfg.SnapshotLimit < 1 {
		cfg.SnapshotLimit = 1
	}
	if cfg.AutoSnapshotHours < 0 {
		cfg.AutoSnapshotHours = 0
	}
	if cfg.AutoSnapshotKeep < 1 {
		cfg.AutoSnapshotKeep = 1
	}
	if cfg.AutoSnapshotMaxMB < 0 {
		cfg.AutoSnapshotMaxMB = 0
	}
	if cfg.HistoryFileMaxMB < 0 {
		cfg.HistoryFileMaxMB = 0
	}
	if cfg.HistoryMaxAgeDays < 0 {
		cfg.HistoryMaxAgeDays = 0
	}
	if cfg.EventRetentionDays < 0 {
		cfg.EventRetentionDays = 0
	}
	if cfg.PlaytimeRetentionDays < 0 {
		cfg.PlaytimeRetentionDays = 0
	}
	if cfg.AuditRetentionDays < 0 {
		cfg.AuditRetentionDays = 0
	}
	if cfg.LoginMaxFails < 0 {
		cfg.LoginMaxFails = 0
	}
	if cfg.LoginLockMinutes < 1 {
		cfg.LoginLockMinutes = 1
	}
	if cfg.MinFreeDiskMB < 0 {
		cfg.MinFreeDiskMB = 0
	}
	if cfg.MinFreeDiskMB > 1<<30 {
		cfg.MinFreeDiskMB = 1 << 30
	}
	if cfg.PasswordMinLength < 0 {
		cfg.PasswordMinLength = 0
	}
	if cfg.PasswordMinLength > 256 {
		cfg.PasswordMinLength = 256
	}
	if cfg.RegisterMaxPerHour < 0 {
		cfg.RegisterMaxPerHour = 0
	}
	if cfg.BackupHours < 0 {
		cfg.BackupHours = 0
	}
	if cfg.BackupKeep < 1 {
		cfg.BackupKeep = 1
	}
	if cfg.CacheTTLMinutes < 0 {
		cfg.CacheTTLMinutes = 0
	}
	if cfg.StorageMaxValueKB < 1 {
		cfg.StorageMaxValueKB = 256
	}
	if cfg.StorageMaxTotalKB < 1 {
		cfg.StorageMaxTotalKB = 4096
	}
	if cfg.StorageMaxEntries < 1 {
		cfg.StorageMaxEntries = 500
	}
	if cfg.StorageMaxTotalKB < cfg.StorageMaxValueKB {
		cfg.StorageMaxTotalKB = cfg.StorageMaxValueKB
	}
	cfg.MaxSaveBytes *= 1024 * 1024
	for _, r := range strings.Split(roots, ";") {
		r = strings.TrimSpace(r)
		if r != "" {
			cfg.LibraryRoots = append(cfg.LibraryRoots, r)
		}
	}
	if abs, err := filepath.Abs(cfg.DataDir); err == nil {
		cfg.DataDir = abs
	}
	if cfg.BackupDir == "" {
		cfg.BackupDir = filepath.Join(cfg.DataDir, "backups")
	} else if abs, err := filepath.Abs(cfg.BackupDir); err == nil {
		cfg.BackupDir = abs
	}
	if cfg.PackDir == "" {
		cfg.PackDir = filepath.Join(cfg.DataDir, "packs")
	} else if abs, err := filepath.Abs(cfg.PackDir); err == nil {
		cfg.PackDir = abs
	}
	if cfg.CheatDir != "" {
		if abs, err := filepath.Abs(cfg.CheatDir); err == nil {
			cfg.CheatDir = abs
		}
	}
	cfg.GameBaseDomain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(cfg.GameBaseDomain), "."))
	var invalidProxies []string
	cfg.TrustedProxies, invalidProxies = clientip.ParseTrustedProxies(trustedProxiesRaw)
	if len(invalidProxies) > 0 {
		log.Printf("ignoring invalid -trusted-proxies entries: %s", strings.Join(invalidProxies, ", "))
	}
	cfg.GameRouting = normalizeGameRouting(cfg.GameRouting)
	cfg.GamePathPrefix = normalizeGamePathPrefix(cfg.GamePathPrefix)
	cfg.GameScheme = strings.ToLower(strings.TrimSpace(cfg.GameScheme))
	if cfg.GameScheme != "http" && cfg.GameScheme != "https" {
		if cfg.GameScheme != "" {
			log.Printf("invalid -game-scheme %q, using http", cfg.GameScheme)
		}
		cfg.GameScheme = "http"
	}
	cfg.PublicURL = strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/")
	if cfg.PublicURL != "" && !validHTTPURL(cfg.PublicURL) {
		log.Printf("invalid -public-url %q, ignoring", cfg.PublicURL)
		cfg.PublicURL = ""
	}
	if cfg.MetadataProxy != "" {
		if u, err := url.Parse(cfg.MetadataProxy); err != nil || u.Host == "" ||
			(strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https" &&
				strings.ToLower(u.Scheme) != "socks5" && strings.ToLower(u.Scheme) != "socks5h") {
			log.Printf("invalid -metadata-proxy %q, ignoring", cfg.MetadataProxy)
			cfg.MetadataProxy = ""
		}
	}
	cfg.S3Endpoint = strings.TrimRight(strings.TrimSpace(cfg.S3Endpoint), "/")
	cfg.S3Region = strings.TrimSpace(cfg.S3Region)
	cfg.S3Bucket = strings.TrimSpace(cfg.S3Bucket)
	cfg.S3Prefix = normalizeObjectPrefix(cfg.S3Prefix)
	cfg.S3AccessKey = strings.TrimSpace(cfg.S3AccessKey)
	cfg.S3SecretKey = strings.TrimSpace(cfg.S3SecretKey)
	cfg.StorageSecretsKey = strings.TrimSpace(cfg.StorageSecretsKey)
	cfg.StorageSecretsKeyFile = strings.TrimSpace(cfg.StorageSecretsKeyFile)
	if cfg.S3Region == "" {
		cfg.S3Region = "garage"
	}
	if cfg.S3UploadWorkers < 1 {
		cfg.S3UploadWorkers = s3UploadDefaultWorkers
	} else if cfg.S3UploadWorkers > s3UploadMaxWorkers {
		cfg.S3UploadWorkers = s3UploadMaxWorkers
	}
	if cfg.S3CacheMB < 1 {
		cfg.S3CacheMB = s3FileCacheDefaultMB
	}
	if cfg.S3CacheEntryMB < 1 {
		cfg.S3CacheEntryMB = s3FileCacheDefaultEntryMB
	}
	if cfg.S3CacheTTLMinutes < 1 {
		cfg.S3CacheTTLMinutes = s3FileCacheDefaultTTLMin
	}
	cfg.BackupEncryptionKey = strings.TrimSpace(cfg.BackupEncryptionKey)
	cfg.SaveEncryptionKey = strings.TrimSpace(cfg.SaveEncryptionKey)
	cfg.SaveEncryptionOldKeys = strings.TrimSpace(cfg.SaveEncryptionOldKeys)
	cfg.BackupS3Bucket = strings.TrimSpace(cfg.BackupS3Bucket)
	cfg.BackupS3Prefix = normalizeObjectPrefix(cfg.BackupS3Prefix)
	cfg.DatabaseURL = strings.TrimSpace(cfg.DatabaseURL)
	if cfg.DBReadConns < 1 {
		cfg.DBReadConns = 1
	}
	if cfg.DBReadConns > maxDBReadConns {
		cfg.DBReadConns = maxDBReadConns
	}
	if cfg.DBWriteConns < 1 {
		cfg.DBWriteConns = 1
	}
	if cfg.DBWriteConns > maxDBWriteConns {
		cfg.DBWriteConns = maxDBWriteConns
	}
	cfg.SMBPoolSize = cfg.smbPoolSize()
	if cfg.SMBStreamIdleTimeoutMinutes < 0 {
		cfg.SMBStreamIdleTimeoutMinutes = 0
	}
	return cfg
}

func normalizeGameRouting(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "path":
		return "path"
	case "both":
		return "both"
	default:
		return "host"
	}
}

// normalizeGamePathPrefix cleans the URL prefix used by path-based game
// routing. Invalid prefixes fall back to the default "/play".
func normalizeGamePathPrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/play"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(path.Clean(p), "/")
	if p == "" || p == "/" {
		return "/play"
	}
	for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, "_") {
			return "/play"
		}
		for _, r := range seg {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
				return "/play"
			}
		}
	}
	lower := strings.ToLower(p)
	for _, reserved := range []string{"/api", "/launch", "/assets", "/icons", "/runtime"} {
		if lower == reserved || strings.HasPrefix(lower, reserved+"/") {
			return "/play"
		}
	}
	return p
}

func (c Config) gameRoutingMode() string { return normalizeGameRouting(c.GameRouting) }
func (c Config) hostRoutingEnabled() bool {
	m := c.gameRoutingMode()
	return m == "host" || m == "both"
}
func (c Config) pathRoutingEnabled() bool {
	m := c.gameRoutingMode()
	return m == "path" || m == "both"
}
func (c Config) gamePathPrefix() string { return normalizeGamePathPrefix(c.GamePathPrefix) }

func (c Config) sessionTTL() time.Duration { return time.Duration(c.SessionTTLDays) * 24 * time.Hour }
func (c Config) packDir() string {
	if c.PackDir != "" {
		return c.PackDir
	}
	return filepath.Join(c.DataDir, "packs")
}
func (c Config) storageLimits() StorageLimits {
	valueKB := c.StorageMaxValueKB
	if valueKB <= 0 {
		valueKB = storageMaxValueBytes >> 10
	}
	totalKB := c.StorageMaxTotalKB
	if totalKB <= 0 {
		totalKB = storageMaxTotalBytes >> 10
	}
	entries := c.StorageMaxEntries
	if entries <= 0 {
		entries = storageMaxEntries
	}
	return StorageLimits{MaxValueBytes: valueKB << 10, MaxTotalBytes: totalKB << 10, MaxEntries: entries}
}
func (c Config) runtimeTTL() time.Duration { return time.Duration(c.RuntimeTTLHours) * time.Hour }
func (c Config) managerFallback(port string) string {
	if c.PublicURL != "" {
		return strings.TrimRight(c.PublicURL, "/")
	}
	host := c.GameBaseDomain
	if host == "" {
		host = "localhost"
	}
	if port != "" && port != "80" && port != "443" {
		return fmt.Sprintf("%s://%s:%s", c.GameScheme, host, port)
	}
	return fmt.Sprintf("%s://%s", c.GameScheme, host)
}
