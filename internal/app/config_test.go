package app

import (
	"os"
	"path/filepath"
	"regexp"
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
