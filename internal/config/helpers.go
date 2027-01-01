package config

import (
	"net/url"
	"strings"
	"time"
)

// Defaults and limits shared by configuration flags, runtime packages and
// tests. Keeping them in one place lets the app alias the historical names.
const (
	DefaultSMBPoolSize = 6
	MaxSMBPoolSize     = 64

	S3FileCacheDefaultMB      = 256
	S3FileCacheDefaultEntryMB = 16
	S3FileCacheDefaultTTLMin  = 15
	S3UploadDefaultWorkers    = 8
	S3UploadMaxWorkers        = 32

	DefaultDBReadConns  = 4
	MaxDBReadConns      = 64
	DefaultDBWriteConns = 4
	MaxDBWriteConns     = 32

	DefaultPackPrefetchWorkers = 0 // 0 = auto
	DefaultPackPrefetchMaxFile = 8 << 20
	DefaultPackReadAheadKB     = 256
	MaxPackCompressMB          = 65536

	BootLazyBytesThreshold = 2 << 20

	StorageMaxValueBytes = 256 << 10
	StorageMaxEntries    = 500
	StorageMaxTotalBytes = 4 << 20

	DefaultMaxArchiveUploadBytes int64 = 4 << 30
)

// Unexported aliases used by the configuration implementation.
const (
	defaultSMBPoolSize           = DefaultSMBPoolSize
	maxSMBPoolSize               = MaxSMBPoolSize
	s3FileCacheDefaultMB         = S3FileCacheDefaultMB
	s3FileCacheDefaultEntryMB    = S3FileCacheDefaultEntryMB
	s3FileCacheDefaultTTLMin     = S3FileCacheDefaultTTLMin
	s3UploadDefaultWorkers       = S3UploadDefaultWorkers
	s3UploadMaxWorkers           = S3UploadMaxWorkers
	defaultDBReadConns           = DefaultDBReadConns
	maxDBReadConns               = MaxDBReadConns
	defaultDBWriteConns          = DefaultDBWriteConns
	maxDBWriteConns              = MaxDBWriteConns
	defaultPackPrefetchWorkers   = DefaultPackPrefetchWorkers
	defaultPackPrefetchMaxFile   = DefaultPackPrefetchMaxFile
	defaultPackReadAheadKB       = DefaultPackReadAheadKB
	maxPackCompressMB            = MaxPackCompressMB
	bootLazyBytesThreshold       = BootLazyBytesThreshold
	storageMaxValueBytes         = StorageMaxValueBytes
	storageMaxEntries            = StorageMaxEntries
	storageMaxTotalBytes         = StorageMaxTotalBytes
	defaultMaxArchiveUploadBytes = DefaultMaxArchiveUploadBytes
)

// StorageLimits bounds plugin storage per user and game.
type StorageLimits struct {
	MaxValueBytes int
	MaxTotalBytes int
	MaxEntries    int
}

// RetentionLimits caps storage consumed by automatic snapshots and revision
// history. Zero or negative values disable the corresponding cap.
type RetentionLimits struct {
	AutoSnapshotMaxBytes int64 // total logical size of automatic snapshots per user+game
	HistoryFileMaxBytes  int64 // total revision history size per save file
}

// ValidHTTPURL reports whether raw is an absolute http(s) URL with a host.
func ValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}

// NormalizeObjectPrefix normalizes an S3 object key prefix (no leading or
// trailing slash, forward slashes, no traversal segments).
func NormalizeObjectPrefix(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ""
	}
	segs := strings.Split(p, "/")
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		out = append(out, seg)
	}
	return strings.Join(out, "/")
}

// MinFreeDiskBytes returns the configured disk reserve in bytes.
func (c Config) minFreeDiskBytes() int64 {
	mb := c.MinFreeDiskMB
	if mb <= 0 {
		return 0
	}
	if mb > 1<<30 {
		mb = 1 << 30
	}
	return int64(mb) << 20
}

// MinFreeDiskBytes returns the configured disk reserve in bytes.
func (c Config) MinFreeDiskBytes() int64 { return c.minFreeDiskBytes() }

func (c Config) archiveUploadBytes() int64 {
	if c.MaxArchiveUploadMB < 1 {
		return defaultMaxArchiveUploadBytes
	}
	return int64(c.MaxArchiveUploadMB) << 20
}

// ArchiveUploadBytes returns the configured archive upload cap in bytes.
func (c Config) ArchiveUploadBytes() int64 { return c.archiveUploadBytes() }

// Exported wrappers over the unexported configuration helpers.
func LoadConfig() Config                           { return loadConfig() }
func LoadConfigArgs(args []string) (Config, error) { return loadConfigArgs(args) }
func LoadEnvConfig() Config                        { return loadEnvConfig() }
func NormalizeConfig(cfg Config, roots, trustedProxiesRaw string) Config {
	return normalizeConfig(cfg, roots, trustedProxiesRaw)
}
func NormalizeGameRouting(s string) string      { return normalizeGameRouting(s) }
func NormalizeGamePathPrefix(p string) string   { return normalizeGamePathPrefix(p) }
func EnvBool(key string, fallback bool) bool    { return envBool(key, fallback) }
func EnvInt(key string, fallback int) int       { return envInt(key, fallback) }
func EnvNonNegInt(key string, fallback int) int { return envNonNegInt(key, fallback) }

func (c Config) S3Configured() bool                   { return c.s3Configured() }
func (c Config) BackupS3Configured() bool             { return c.backupS3Configured() }
func (c Config) SMBStreamIdleTimeout() time.Duration  { return c.smbStreamIdleTimeout() }
func (c Config) EffectiveSMBPoolSize() int            { return c.smbPoolSize() }
func (c Config) S3CacheBytes() int64                  { return c.s3CacheBytes() }
func (c Config) S3CacheEntryBytes() int64             { return c.s3CacheEntryBytes() }
func (c Config) S3CacheEntryLimit() int64             { return c.s3CacheEntryLimit() }
func (c Config) S3CacheTTL() time.Duration            { return c.s3CacheTTL() }
func (c Config) EffectiveS3UploadWorkers() int        { return c.s3UploadWorkers() }
func (c Config) APITimeout() time.Duration            { return c.apiTimeout() }
func (c Config) LongOperationTimeout() time.Duration  { return c.longOperationTimeout() }
func (c Config) EffectivePackPrefetchWorkers() int    { return c.packPrefetchWorkers() }
func (c Config) PackPrefetchMaxFile() int64           { return c.packPrefetchMaxFile() }
func (c Config) PackReadAheadBlockSize() int64        { return c.packReadAheadBlockSize() }
func (c Config) PackMaxCompressBytes() int64          { return c.packMaxCompressBytes() }
func (c Config) GameStreamIdleTimeout() time.Duration { return c.gameStreamIdleTimeout() }
func (c Config) ArchiveUploadTimeout() time.Duration  { return c.archiveUploadTimeout() }
func (c Config) MaintenanceInterval() time.Duration   { return c.maintenanceInterval() }
func (c Config) SnapshotCheckInterval() time.Duration { return c.snapshotCheckInterval() }
func (c Config) BackupCheckInterval() time.Duration   { return c.backupCheckInterval() }
func (c Config) AutoSnapshotMaxBytes() int64          { return c.autoSnapshotMaxBytes() }
func (c Config) HistoryFileMaxBytes() int64           { return c.historyFileMaxBytes() }
func (c Config) RetentionLimits() RetentionLimits     { return c.retentionLimits() }
func (c Config) BootLazyBytes() int64                 { return c.bootLazyBytes() }
func (c Config) GameRoutingMode() string              { return c.gameRoutingMode() }
func (c Config) HostRoutingEnabled() bool             { return c.hostRoutingEnabled() }
func (c Config) PathRoutingEnabled() bool             { return c.pathRoutingEnabled() }
func (c Config) EffectiveGamePathPrefix() string      { return c.gamePathPrefix() }
func (c Config) SessionTTL() time.Duration            { return c.sessionTTL() }
func (c Config) PackDirectory() string                { return c.packDir() }
func (c Config) StorageLimits() StorageLimits         { return c.storageLimits() }
func (c Config) RuntimeTTL() time.Duration            { return c.runtimeTTL() }
func (c Config) ManagerFallback(port string) string   { return c.managerFallback(port) }

func validHTTPURL(raw string) bool { return ValidHTTPURL(raw) }

func normalizeObjectPrefix(p string) string { return NormalizeObjectPrefix(p) }

func Env(key, fallback string) string { return env(key, fallback) }
