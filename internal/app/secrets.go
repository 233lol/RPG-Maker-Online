package app

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// secretCipher encrypts credentials stored in the database (S3 secret keys,
// SMB passwords) at rest with AES-256-GCM. The random key lives next to the
// database in <data>/storage-secrets.key and is never stored in backups.
type secretCipher struct {
	aead cipher.AEAD
}

const secretValuePrefix = "enc:v1:"

func loadSecretCipher(dataDir string) (*secretCipher, error) {
	var key []byte
	if strings.TrimSpace(dataDir) == "" {
		// Config-only tests without a data directory still need a deterministic
		// cipher; production always has DataDir configured.
		sum := sha256.Sum256([]byte("rmo-ephemeral-storage-secrets"))
		key = sum[:]
	} else {
		keyPath := filepath.Join(dataDir, "storage-secrets.key")
		raw, err := os.ReadFile(keyPath)
		if err == nil && len(raw) == 32 {
			key = raw
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		} else if err == nil && len(raw) != 32 {
			return nil, errors.New("storage-secrets.key must contain exactly 32 bytes")
		} else {
			key = make([]byte, 32)
			if _, err := rand.Read(key); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(dataDir, 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(keyPath, key, 0o600); err != nil {
				return nil, err
			}
		}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &secretCipher{aead: aead}, nil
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
		return "", err
	}
	n := c.aead.NonceSize()
	if len(raw) < n {
		return "", errors.New("encrypted secret is truncated")
	}
	nonce, ciphertext := raw[:n], raw[n:]
	plain, err := c.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
