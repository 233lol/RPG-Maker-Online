package app

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func parseREADMEConfigFlags(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "configuration.md"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile("(?m)^\\| `-([a-z0-9-]+)` \\| `(RMO_[A-Z0-9_]+)` \\|")
	out := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
		out[m[1]] = m[2]
	}
	return out
}

func TestConfigFlagsDocumentedInREADME(t *testing.T) {
	cf := newConfigFlags("rmo-test")
	var cfg Config
	var roots, trusted string
	registerConfigFlags(cf, &cfg, &roots, &trusted)

	documented := parseREADMEConfigFlags(t)
	registered := map[string]string{}
	for _, info := range cf.infos {
		if prev, ok := registered[info.Name]; ok {
			t.Fatalf("duplicate config flag %q (%s and %s)", info.Name, prev, info.Env)
		}
		registered[info.Name] = info.Env
		if len(info.Env) < 4 || info.Env[:4] != "RMO_" {
			t.Errorf("flag -%s env %q must start with RMO_", info.Name, info.Env)
		}
	}
	for name, envKey := range registered {
		docEnv, ok := documented[name]
		if !ok {
			t.Errorf("config flag -%s is missing from the docs/configuration.md table", name)
			continue
		}
		if docEnv != envKey {
			t.Errorf("docs env for -%s = %s, want %s", name, docEnv, envKey)
		}
	}
	for name := range documented {
		if _, ok := registered[name]; !ok {
			t.Errorf("docs/configuration.md documents -%s but no flag is registered", name)
		}
	}
}

func TestConfigFlagDefaultsAndOverrides(t *testing.T) {
	t.Setenv("RMO_DB_WRITE_CONNS", "2")
	t.Setenv("RMO_LIBRARY_ROOTS", "/srv/a;/srv/b")
	cf := newConfigFlags("rmo-test")
	var cfg Config
	var roots, trusted string
	registerConfigFlags(cf, &cfg, &roots, &trusted)
	if err := cf.fs.Parse([]string{"-addr", "0.0.0.0:9000", "-max-save-mb", "4", "-game-routing", "bogus", "-snapshot-limit", "0", "-auto-snapshot-max-mb", "16", "-history-file-max-mb", "4"}); err != nil {
		t.Fatal(err)
	}
	got := normalizeConfig(cfg, roots, trusted)
	if got.Addr != "0.0.0.0:9000" {
		t.Errorf("Addr = %q", got.Addr)
	}
	if got.MaxSaveBytes != 4<<20 {
		t.Errorf("MaxSaveBytes = %d, want %d", got.MaxSaveBytes, 4<<20)
	}
	if got.DBWriteConns != 2 {
		t.Errorf("DBWriteConns env default = %d, want 2", got.DBWriteConns)
	}
	if got.DBReadConns != defaultDBReadConns {
		t.Errorf("DBReadConns default = %d, want %d", got.DBReadConns, defaultDBReadConns)
	}
	if got.GameRouting != "host" {
		t.Errorf("GameRouting fallback = %q, want host", got.GameRouting)
	}
	if got.SnapshotLimit != 1 {
		t.Errorf("SnapshotLimit clamp = %d, want 1", got.SnapshotLimit)
	}
	if len(got.LibraryRoots) != 2 || got.LibraryRoots[0] != "/srv/a" || got.LibraryRoots[1] != "/srv/b" {
		t.Errorf("LibraryRoots = %v", got.LibraryRoots)
	}
	if !filepath.IsAbs(got.DataDir) {
		t.Errorf("DataDir should be absolute, got %q", got.DataDir)
	}
	if got.BackupDir != filepath.Join(got.DataDir, "backups") || got.PackDir != filepath.Join(got.DataDir, "packs") {
		t.Errorf("derived dirs = %q, %q", got.BackupDir, got.PackDir)
	}
	if got.PasswordMinLength != 8 || got.BackupHours != 24 || got.AutoSnapshotHours != 24 {
		t.Errorf("unexpected defaults: passwordMin=%d backupHours=%d autoSnap=%d", got.PasswordMinLength, got.BackupHours, got.AutoSnapshotHours)
	}
	if got.AutoSnapshotMaxMB != 16 || got.HistoryFileMaxMB != 4 {
		t.Errorf("retention MB = auto %d history %d", got.AutoSnapshotMaxMB, got.HistoryFileMaxMB)
	}
	limits := got.retentionLimits()
	if limits.AutoSnapshotMaxBytes != 16<<20 || limits.HistoryFileMaxBytes != 4<<20 {
		t.Errorf("retention bytes = %+v", limits)
	}
}

func TestConfigNormalizationClampsInvalidValues(t *testing.T) {
	cfg, err := loadConfigArgs([]string{
		"-session-days", "0",
		"-runtime-hours", "-2",
		"-max-save-mb", "0",
		"-history-keep", "0",
		"-game-scheme", "ftp",
		"-public-url", "not-a-url",
		"-metadata-proxy", "ftp://proxy.example:21",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionTTLDays != 1 || cfg.RuntimeTTLHours != 1 {
		t.Fatalf("TTL clamps = session %d runtime %d", cfg.SessionTTLDays, cfg.RuntimeTTLHours)
	}
	if cfg.MaxSaveBytes != 1<<20 || cfg.HistoryKeep != 1 {
		t.Fatalf("save clamps = max %d history %d", cfg.MaxSaveBytes, cfg.HistoryKeep)
	}
	if cfg.GameScheme != "http" || cfg.PublicURL != "" || cfg.MetadataProxy != "" {
		t.Fatalf("url clamps = scheme %q public %q proxy %q", cfg.GameScheme, cfg.PublicURL, cfg.MetadataProxy)
	}

	cfg, err = loadConfigArgs([]string{
		"-game-scheme", "HTTPS",
		"-public-url", "https://rmo.example.com/",
		"-metadata-proxy", "socks5h://127.0.0.1:1080",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GameScheme != "https" || cfg.PublicURL != "https://rmo.example.com" || cfg.MetadataProxy != "socks5h://127.0.0.1:1080" {
		t.Fatalf("valid urls = scheme %q public %q proxy %q", cfg.GameScheme, cfg.PublicURL, cfg.MetadataProxy)
	}

	if _, err := loadConfigArgs([]string{"-unknown-flag"}); err == nil {
		t.Fatal("invalid flag should return an error")
	}
}

func TestConfigTOMLFileLoadsValuesAndLists(t *testing.T) {
	t.Setenv("RMO_CONFIG", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "rmo.toml")
	content := `
addr = "0.0.0.0:9100"
data = "./data-from-toml"
game_routing = "both"
game-path-prefix = "/games"
no-cheat = true
cookie-secure = true
max-save-mb = 12
snapshot-limit = 9
login-max-fails = 0
cache-ttl-minutes = 0
library-roots = ['C:\Games', '/mnt/nas/games']
trusted_proxies = ["127.0.0.1", "10.0.0.0/8"]
s3-bucket = "bucket"
s3-upload-workers = 3
s3-path-style = false
log-level = "warn"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfigArgs([]string{"-config", path})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConfigFile != path {
		t.Errorf("ConfigFile = %q, want %q", cfg.ConfigFile, path)
	}
	if cfg.Addr != "0.0.0.0:9100" {
		t.Errorf("Addr = %q", cfg.Addr)
	}
	wantData, _ := filepath.Abs("./data-from-toml")
	if cfg.DataDir != wantData {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, wantData)
	}
	if cfg.GameRouting != "both" || cfg.GamePathPrefix != "/games" {
		t.Errorf("routing = %q / %q", cfg.GameRouting, cfg.GamePathPrefix)
	}
	if !cfg.DisableCheat || !cfg.CookieSecure {
		t.Errorf("bools = no-cheat %v cookie-secure %v", cfg.DisableCheat, cfg.CookieSecure)
	}
	if cfg.MaxSaveBytes != 12<<20 || cfg.SnapshotLimit != 9 || cfg.LoginMaxFails != 0 || cfg.CacheTTLMinutes != 0 {
		t.Errorf("ints = max-save %d snapshot %d login-fails %d cache-ttl %d", cfg.MaxSaveBytes, cfg.SnapshotLimit, cfg.LoginMaxFails, cfg.CacheTTLMinutes)
	}
	if len(cfg.LibraryRoots) != 2 || cfg.LibraryRoots[0] != `C:\Games` || cfg.LibraryRoots[1] != "/mnt/nas/games" {
		t.Errorf("LibraryRoots = %v", cfg.LibraryRoots)
	}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0].String() != "127.0.0.1/32" || cfg.TrustedProxies[1].String() != "10.0.0.0/8" {
		t.Errorf("TrustedProxies = %v", cfg.TrustedProxies)
	}
	if cfg.S3Bucket != "bucket" || cfg.S3UploadWorkers != 3 || cfg.S3PathStyle {
		t.Errorf("s3 = bucket %q workers %d path-style %v", cfg.S3Bucket, cfg.S3UploadWorkers, cfg.S3PathStyle)
	}
	if cfg.LogLevel != "warn" {
		t.Errorf("LogLevel = %q", cfg.LogLevel)
	}
}

func TestConfigTOMLPrecedenceAndEnvConfigPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rmo.toml")
	content := `
addr = "0.0.0.0:7000"
data = "` + filepath.ToSlash(filepath.Join(dir, "toml-data")) + `"
log-level = "warn"
cookie-secure = false
max-save-mb = 9
library-roots = ["/toml/a"]
s3-region = "toml-region"
trusted-proxies = ["10.0.0.0/8"]
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	envData := filepath.Join(dir, "env-data")
	t.Setenv("RMO_CONFIG", path)
	t.Setenv("RMO_DATA_DIR", envData)
	t.Setenv("RMO_LOG_LEVEL", "debug")
	t.Setenv("RMO_MAX_SAVE_MB", "17")
	t.Setenv("RMO_LIBRARY_ROOTS", "/env/a;/env/b")

	if got := probeConfigPath(nil); got != path {
		t.Errorf("probeConfigPath env = %q, want %q", got, path)
	}
	cliPath := filepath.Join(dir, "cli.toml")
	if got := probeConfigPath([]string{"-addr", "x", "-config", cliPath}); got != cliPath {
		t.Errorf("probeConfigPath flag = %q, want %q", got, cliPath)
	}

	cfg, err := loadConfigArgs([]string{
		"-addr", "127.0.0.1:7100",
		"-max-save-mb", "5",
		"-trusted-proxies", "192.168.0.0/16",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:7100" {
		t.Errorf("flag should override config file, Addr = %q", cfg.Addr)
	}
	if want, _ := filepath.Abs(envData); cfg.DataDir != want {
		t.Errorf("env should override config file, DataDir = %q want %q", cfg.DataDir, want)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("env LogLevel = %q, want debug", cfg.LogLevel)
	}
	if cfg.MaxSaveBytes != 5<<20 {
		t.Errorf("flag MaxSaveBytes = %d, want %d", cfg.MaxSaveBytes, 5<<20)
	}
	if len(cfg.LibraryRoots) != 2 || cfg.LibraryRoots[0] != "/env/a" || cfg.LibraryRoots[1] != "/env/b" {
		t.Errorf("env LibraryRoots = %v", cfg.LibraryRoots)
	}
	if cfg.CookieSecure {
		t.Errorf("TOML cookie-secure should apply when env/flag absent")
	}
	if cfg.S3Region != "toml-region" {
		t.Errorf("TOML S3Region = %q, want toml-region", cfg.S3Region)
	}
	if len(cfg.TrustedProxies) != 1 || cfg.TrustedProxies[0].String() != "192.168.0.0/16" {
		t.Errorf("flag TrustedProxies = %v", cfg.TrustedProxies)
	}
}

func TestConfigTOMLStringListStringForm(t *testing.T) {
	t.Setenv("RMO_CONFIG", "")
	t.Setenv("RMO_LIBRARY_ROOTS", "")
	t.Setenv("RMO_TRUSTED_PROXIES", "")
	path := filepath.Join(t.TempDir(), "rmo.toml")
	content := `
library-roots = "/a;/b"
trusted-proxies = "10.0.0.0/8, 192.168.1.0/24"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := buildConfig(nil, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.LibraryRoots) != 2 || cfg.LibraryRoots[0] != "/a" || cfg.LibraryRoots[1] != "/b" {
		t.Errorf("LibraryRoots = %v", cfg.LibraryRoots)
	}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0].String() != "10.0.0.0/8" || cfg.TrustedProxies[1].String() != "192.168.1.0/24" {
		t.Errorf("TrustedProxies = %v", cfg.TrustedProxies)
	}
}

func TestConfigExampleTOMLFileLoads(t *testing.T) {
	t.Setenv("RMO_CONFIG", "")
	path := filepath.Join("..", "..", "rmo.example.toml")
	cfg, err := buildConfig(nil, path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:8080" || len(cfg.LibraryRoots) != 1 || cfg.LibraryRoots[0] != `C:\Games` {
		t.Errorf("example config = addr %q roots %v", cfg.Addr, cfg.LibraryRoots)
	}
}

func TestNodeConfigExampleTOMLFileLoads(t *testing.T) {
	path := filepath.Join("..", "..", "node.example.toml")
	cfg, err := loadNodeAgentConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NodeID != "node-1" || cfg.Token == "" || cfg.Listen == "" {
		t.Errorf("example node config = %+v", cfg)
	}
	if cfg.CacheMaxMB != 2048 || cfg.CacheTTLHours != 24 {
		t.Errorf("example node cache = max %d ttl %d", cfg.CacheMaxMB, cfg.CacheTTLHours)
	}
	if len(cfg.Roots) != 1 || cfg.Roots["games"] == "" {
		t.Errorf("example node roots = %v", cfg.Roots)
	}
}

func TestConfigTOMLErrors(t *testing.T) {
	t.Setenv("RMO_CONFIG", "")
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"unknown key", "addr = \"127.0.0.1:8080\"\nnot-a-flag = 1\n", "unknown config key"},
		{"nested table", "[server]\naddr = \"127.0.0.1:8080\"\n", "tables are not supported"},
		{"string type", "addr = 123\n", "must be a string"},
		{"bool type", "no-cheat = \"yes\"\n", "must be a boolean"},
		{"int type", "max-save-mb = \"32\"\n", "must be an integer"},
		{"float type", "max-save-mb = 1.5\n", "must be an integer"},
		{"list element type", "library-roots = [1]\n", "must be a string"},
		{"list type", "trusted-proxies = 5\n", "must be a string or an array of strings"},
		{"config key inside file", "config = \"other.toml\"\n", "cannot be set inside a config file"},
		{"duplicate normalized keys", "max_save_mb = 1\nmax-save-mb = 2\n", "duplicate config key"},
		{"invalid toml", "addr =\n", "expected value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rmo.toml")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := buildConfig(nil, path)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.want)
			}
			if !strings.Contains(err.Error(), "config file") {
				t.Errorf("error should mention config file: %q", err.Error())
			}
		})
	}

	if _, err := buildConfig(nil, filepath.Join(t.TempDir(), "missing.toml")); err == nil || !strings.Contains(err.Error(), "config file") {
		t.Errorf("missing config file error = %v", err)
	}
}

func TestConfigNormalizationClampsAndParsesProxies(t *testing.T) {
	cfg := Config{
		DataDir:                      t.TempDir(),
		SnapshotLimit:                0,
		LoginLockMinutes:             0,
		PasswordMinLength:            -1,
		RegisterMaxPerHour:           -1,
		BackupKeep:                   0,
		DBReadConns:                  1000,
		DBWriteConns:                 1000,
		GamePathPrefix:               "/bad path",
		GameRouting:                  "PATH",
		S3Region:                     "",
		S3UploadWorkers:              999,
		StorageMaxValueKB:            500,
		StorageMaxTotalKB:            100,
		S3CacheMB:                    0,
		GameStreamIdleTimeoutMinutes: -5,
	}
	got := normalizeConfig(cfg, " /srv/one ;; /srv/two ", "10.0.0.0/8, bogus")
	if got.SnapshotLimit != 1 || got.LoginLockMinutes != 1 || got.PasswordMinLength != 0 || got.RegisterMaxPerHour != 0 || got.BackupKeep != 1 {
		t.Errorf("clamps not applied: %+v", got)
	}
	if got.DBReadConns != maxDBReadConns || got.DBWriteConns != maxDBWriteConns {
		t.Errorf("pool clamps = read %d write %d", got.DBReadConns, got.DBWriteConns)
	}
	if got.GamePathPrefix != "/play" || got.GameRouting != "path" {
		t.Errorf("routing normalization = %q / %q", got.GamePathPrefix, got.GameRouting)
	}
	if got.S3Region != "garage" || got.S3UploadWorkers != s3UploadMaxWorkers {
		t.Errorf("s3 defaults = region %q workers %d", got.S3Region, got.S3UploadWorkers)
	}
	if got.StorageMaxTotalKB != got.StorageMaxValueKB {
		t.Errorf("StorageMaxTotalKB = %d, want >= %d", got.StorageMaxTotalKB, got.StorageMaxValueKB)
	}
	if len(got.TrustedProxies) != 1 || got.TrustedProxies[0].String() != "10.0.0.0/8" {
		t.Errorf("TrustedProxies = %v", got.TrustedProxies)
	}
	if len(got.LibraryRoots) != 2 {
		t.Errorf("LibraryRoots = %v", got.LibraryRoots)
	}
}
