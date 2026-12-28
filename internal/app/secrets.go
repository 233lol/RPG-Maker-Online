package app

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// secretCipher encrypts credentials stored in the database (S3 secret keys,
// SMB passwords) at rest with AES-256-GCM. By default the random key lives next
// to the database in <data>/storage-secrets.key and is never stored in backups.
// Deployments may instead supply the key through -storage-secrets-key /
// RMO_STORAGE_SECRETS_KEY or -storage-secrets-key-file.
type secretCipher struct {
	aead        cipher.AEAD
	source      string
	fingerprint string
}

const secretValuePrefix = "enc:v1:"

// errSecretCipherMismatch marks ciphertext that cannot be opened with the
// configured key (wrong key, truncated value or corrupted ciphertext).
var errSecretCipherMismatch = errors.New("storage secrets key mismatch or corrupted ciphertext")

// parseSecretKeyBytes accepts a raw 32-byte key, 64-character hex or base64
// (standard or URL-safe, padded or unpadded).
func parseSecretKeyBytes(data []byte) ([]byte, error) {
	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) == 64 {
		if b, err := hex.DecodeString(trimmed); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(trimmed); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	if len(data) == 32 {
		return append([]byte(nil), data...), nil
	}
	return nil, errors.New("storage secrets key must be 32 raw bytes, 64 hex characters or base64 encoding of 32 bytes")
}

func newSecretCipher(key []byte, source string) (*secretCipher, error) {
	if len(key) != 32 {
		return nil, errors.New("storage secrets key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(key)
	return &secretCipher{
		aead:        aead,
		source:      source,
		fingerprint: hex.EncodeToString(sum[:8]),
	}, nil
}

func loadSecretCipher(cfg Config) (*secretCipher, error) {
	// Explicit key (flag/environment) takes precedence over any file.
	if strings.TrimSpace(cfg.StorageSecretsKey) != "" {
		key, err := parseSecretKeyBytes([]byte(cfg.StorageSecretsKey))
		if err != nil {
			return nil, fmt.Errorf("invalid -storage-secrets-key: %w", err)
		}
		return newSecretCipher(key, "config")
	}
	if strings.TrimSpace(cfg.StorageSecretsKeyFile) != "" {
		raw, err := os.ReadFile(cfg.StorageSecretsKeyFile)
		if err != nil {
			return nil, fmt.Errorf("read storage secrets key file: %w", err)
		}
		ensurePrivateKeyFile(cfg.StorageSecretsKeyFile)
		key, err := parseSecretKeyBytes(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid -storage-secrets-key-file: %w", err)
		}
		return newSecretCipher(key, "key-file")
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		// Config-only tests without a data directory still need a deterministic
		// cipher; production always has DataDir configured.
		sum := sha256.Sum256([]byte("rmo-ephemeral-storage-secrets"))
		return newSecretCipher(sum[:], "ephemeral")
	}
	keyPath := filepath.Join(dataDir, "storage-secrets.key")
	raw, err := os.ReadFile(keyPath)
	if err == nil {
		ensurePrivateKeyFile(keyPath)
		key, parseErr := parseSecretKeyBytes(raw)
		if parseErr != nil {
			return nil, fmt.Errorf("%s: %w", keyPath, parseErr)
		}
		return newSecretCipher(key, "data-file")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		return nil, err
	}
	return newSecretCipher(key, "data-file")
}

// ensurePrivateKeyFile tightens permissions on Unix-like systems when an
// existing secrets key file is group/world readable. Windows ignores POSIX
// file modes, so access must be restricted with directory ACLs there.
func ensurePrivateKeyFile(path string) {
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			log.Printf("storage secrets key file %s has insecure permissions %o; chmod 0600 failed: %v", path, perm, err)
			return
		}
		log.Printf("tightened storage secrets key file permissions: %s (%o -> 0600)", path, perm)
	}
}

func (c *secretCipher) encrypt(plain string) (string, error) {
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return "", nil
	}
	if c == nil {
		return "", errors.New("secret cipher not initialized")
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plain), nil)
	return secretValuePrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func (c *secretCipher) decrypt(stored string) (string, error) {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return "", nil
	}
	if !strings.HasPrefix(stored, secretValuePrefix) {
		// Tolerate hand-edited rows or pre-encryption values.
		return stored, nil
	}
	if c == nil {
		return "", errors.New("secret cipher not initialized")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, secretValuePrefix))
	if err != nil {
		return "", fmt.Errorf("%w: %v", errSecretCipherMismatch, err)
	}
	n := c.aead.NonceSize()
	if len(raw) < n {
		return "", fmt.Errorf("%w: encrypted secret is truncated", errSecretCipherMismatch)
	}
	nonce, ciphertext := raw[:n], raw[n:]
	plain, err := c.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errSecretCipherMismatch, err)
	}
	return string(plain), nil
}

// validateBackupStorageSecrets checks that encrypted credentials in a backup
// database can be decrypted with the currently configured key. It is called on
// the temporary restored copy before the live database is replaced so a key
// mismatch cannot silently break every online storage backend.
func (a *App) validateBackupStorageSecrets(st *Store) error {
	recs, err := st.ListStorageBackends()
	if err != nil {
		return err
	}
	for _, rec := range recs {
		var cfg StorageBackendConfig
		if err := json.Unmarshal([]byte(rec.ConfigJSON), &cfg); err != nil {
			continue
		}
		for _, value := range []string{cfg.SecretKey, cfg.Password, cfg.Token} {
			if value == "" {
				continue
			}
			if _, err := a.secretCipher.decrypt(value); err != nil {
				return fmt.Errorf("storage backend %q: %w", rec.Name, err)
			}
		}
	}
	return nil
}
