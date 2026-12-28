package app

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseSecretKeyBytesFormats(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	cases := map[string][]byte{
		"raw":     key,
		"hex":     []byte(hex.EncodeToString(key)),
		"hex nl":  []byte(hex.EncodeToString(key) + "\n"),
		"base64":  []byte(base64.StdEncoding.EncodeToString(key)),
		"raw url": []byte(base64.RawURLEncoding.EncodeToString(key)),
	}
	for name, raw := range cases {
		got, err := parseSecretKeyBytes(raw)
		if err != nil || !bytes.Equal(got, key) {
			t.Fatalf("%s: got %x err=%v", name, got, err)
		}
	}
	for _, bad := range [][]byte{nil, []byte("short"), bytes.Repeat([]byte{1}, 31)} {
		if _, err := parseSecretKeyBytes(bad); err == nil {
			t.Fatalf("parseSecretKeyBytes(%q) should fail", bad)
		}
	}
}

func TestLoadSecretCipherSourcesAndPrecedence(t *testing.T) {
	dataDir := t.TempDir()
	c, err := loadSecretCipher(Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	if c.source != "data-file" || len(c.fingerprint) != 16 {
		t.Fatalf("unexpected default cipher: source=%q fingerprint=%q", c.source, c.fingerprint)
	}
	info, err := os.Stat(filepath.Join(dataDir, "storage-secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v, want 0600", info.Mode().Perm())
	}
	enc, err := c.encrypt("secret-value")
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := c.decrypt(enc); err != nil || plain != "secret-value" {
		t.Fatalf("decrypt = %q,%v", plain, err)
	}

	// A different key cannot decrypt the value and reports a mismatch sentinel.
	other := bytes.Repeat([]byte{9}, 32)
	c2, err := newSecretCipher(other, "config")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.decrypt(enc); !errors.Is(err, errSecretCipherMismatch) {
		t.Fatalf("wrong-key decrypt error = %v, want mismatch", err)
	}

	// -storage-secrets-key wins over both the key file flag and the default file.
	keyFile := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(other)), 0o600); err != nil {
		t.Fatal(err)
	}
	envKey := bytes.Repeat([]byte{7}, 32)
	explicit, err := loadSecretCipher(Config{
		DataDir: dataDir, StorageSecretsKey: hex.EncodeToString(envKey), StorageSecretsKeyFile: keyFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	if explicit.source != "config" {
		t.Fatalf("source = %q, want config", explicit.source)
	}
	enc2, _ := explicit.encrypt("v2")
	if plain, err := explicit.decrypt(enc2); err != nil || plain != "v2" {
		t.Fatalf("explicit decrypt = %q,%v", plain, err)
	}
	if _, err := c.decrypt(enc2); !errors.Is(err, errSecretCipherMismatch) {
		t.Fatalf("default key should not decrypt explicit-key value: %v", err)
	}

	fromFile, err := loadSecretCipher(Config{DataDir: dataDir, StorageSecretsKeyFile: keyFile})
	if err != nil {
		t.Fatal(err)
	}
	if fromFile.source != "key-file" || fromFile.fingerprint != c2.fingerprint {
		t.Fatalf("key-file cipher = %+v, want fingerprint %s", fromFile, c2.fingerprint)
	}
	if _, err := loadSecretCipher(Config{DataDir: dataDir, StorageSecretsKeyFile: filepath.Join(dataDir, "missing.key")}); err == nil {
		t.Fatal("missing explicit key file should fail")
	}
	if _, err := loadSecretCipher(Config{DataDir: dataDir, StorageSecretsKey: "not-a-key"}); err == nil {
		t.Fatal("invalid explicit key should fail")
	}
}

func TestLoadSecretCipherTightensLooseKeyFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ignores POSIX file modes")
	}
	dataDir := t.TempDir()
	keyPath := filepath.Join(dataDir, "storage-secrets.key")
	if err := os.WriteFile(keyPath, bytes.Repeat([]byte{1}, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSecretCipher(Config{DataDir: dataDir}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key file mode after load = %o, want 0600", perm)
	}
}

func TestRestoreRejectsBackupWithDifferentStorageSecretsKey(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	origCipher := env.app.secretCipher
	encoded, err := origCipher.encrypt("s3-backup-secret")
	if err != nil {
		t.Fatal(err)
	}
	cfgJSON, err := json.Marshal(StorageBackendConfig{
		Endpoint: "http://127.0.0.1:9000", Region: "garage", Bucket: "b", AccessKey: "ak", SecretKey: encoded,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := env.store.CreateStorageBackend("Backup S3", storageBackendKindS3, true, string(cfgJSON))
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.reloadBackends(); err != nil {
		t.Fatal(err)
	}

	env.app.cfg.BackupDir = t.TempDir()
	env.app.cfg.BackupHours = 24
	env.app.cfg.BackupKeep = 2
	backupPath, err := env.app.RunScheduledBackup(time.Now())
	if err != nil || backupPath == "" {
		t.Fatalf("backup: %q %v", backupPath, err)
	}
	backupBytes, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	restore := func() *http.Response {
		return env.request(http.MethodPost, "localhost", "/api/v1/admin/restore", backupBytes, []*http.Cookie{env.cookie},
			map[string]string{"Content-Type": "application/octet-stream", "Origin": "http://localhost"})
	}

	// Switch to a different key: restore must be rejected before touching live data.
	wrongCipher, err := newSecretCipher(bytes.Repeat([]byte{0x77}, 32), "config")
	if err != nil {
		t.Fatal(err)
	}
	env.app.secretCipher = wrongCipher
	res := restore()
	body := readBody(t, res)
	if res.StatusCode != 409 {
		t.Fatalf("restore with wrong key status=%d body=%s", res.StatusCode, body)
	}
	if !strings.Contains(body, "存储密钥不匹配") {
		t.Fatalf("wrong-key restore body = %s", body)
	}
	// Live data must still be intact and the admin session still valid.
	if _, err := env.store.GetUserByUsername("admin"); err != nil {
		t.Fatalf("admin user missing after rejected restore: %v", err)
	}

	// The storage backend list endpoint exposes the active key fingerprint and
	// the rejected restore did not revoke the admin session.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/storage-backends", nil, []*http.Cookie{env.cookie}, nil)
	var listResp struct {
		Source      string `json:"storage_secrets_key_source"`
		Fingerprint string `json:"storage_secrets_key_fingerprint"`
	}
	if err := json.NewDecoder(res.Body).Decode(&listResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || listResp.Fingerprint != wrongCipher.fingerprint || listResp.Source != "config" {
		t.Fatalf("list after rejected restore status=%d resp=%+v", res.StatusCode, listResp)
	}

	// With the original key the restore succeeds and refreshes in-memory backends
	// (delete the live record first so the reload is observable).
	env.app.secretCipher = origCipher
	if err := env.store.DeleteStorageBackend(rec.ID); err != nil {
		t.Fatal(err)
	}
	res = restore()
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("restore with original key status=%d body=%s", res.StatusCode, body)
	}
	if _, ok := env.app.backendRuntimeByID(rec.ID); !ok {
		t.Fatalf("storage backend #%d was not reloaded after restore", rec.ID)
	}
}

func TestSecretCipherPreservesWhitespace(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	c, err := newSecretCipher(key, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{" leading", "trailing ", " both "} {
		enc, err := c.encrypt(value)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.decrypt(enc)
		if err != nil {
			t.Fatal(err)
		}
		if got != value {
			t.Fatalf("decrypt(encrypt(%q)) = %q", value, got)
		}
	}
}
