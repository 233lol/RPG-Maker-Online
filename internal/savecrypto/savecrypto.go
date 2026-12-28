// Package savecrypto encrypts cloud save blobs at rest with AES-256-GCM.
// The encryption key is derived from a passphrase with Argon2id so the
// database can be encrypted without storing the passphrase alongside it.
package savecrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
)

// Encrypted blob format: "RMOSAVE1" magic (8 bytes) || 12-byte random nonce ||
// AES-256-GCM ciphertext (which includes the 16-byte authentication tag).
const (
	magic      = "RMOSAVE1"
	nonceSize  = 12
	keySize    = 32
	saltDomain = "rmo-save-blob-encryption-v1"
	keyTime    = 1
	keyMemory  = 64 * 1024
	keyThreads = 2
)

var (
	// ErrWrongKeyOrCorrupt is returned when a blob cannot be authenticated
	// with the configured key.
	ErrWrongKeyOrCorrupt = errors.New("save blob cannot be decrypted (wrong save encryption key or corrupted data)")
	// ErrEmptyPassphrase is returned when New receives an empty passphrase.
	ErrEmptyPassphrase = errors.New("save encryption passphrase is empty")
)

// Cipher encrypts and decrypts save blob payloads.
type Cipher struct {
	aead cipher.AEAD
}

// New derives an encryption key from passphrase and builds an AES-256-GCM cipher.
func New(passphrase string) (*Cipher, error) {
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}
	key := argon2.IDKey([]byte(passphrase), []byte(saltDomain), keyTime, keyMemory, keyThreads, keySize)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("save cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("save cipher: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// IsEncrypted reports whether data carries the save blob encryption envelope.
func IsEncrypted(data []byte) bool {
	return len(data) >= len(magic)+nonceSize && string(data[:len(magic)]) == magic
}

// Encrypt seals plain data into the encrypted blob envelope.
func (c *Cipher) Encrypt(plain []byte) ([]byte, error) {
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(magic)+nonceSize+len(plain)+c.aead.Overhead())
	out = append(out, magic...)
	out = append(out, nonce...)
	out = c.aead.Seal(out, nonce, plain, []byte(magic))
	return out, nil
}

// Decrypt opens an encrypted blob. Plaintext legacy blobs are returned as-is.
func (c *Cipher) Decrypt(data []byte) ([]byte, error) {
	if !IsEncrypted(data) {
		return data, nil
	}
	nonce := data[len(magic) : len(magic)+nonceSize]
	ciphertext := data[len(magic)+nonceSize:]
	plain, err := c.aead.Open(nil, nonce, ciphertext, []byte(magic))
	if err != nil {
		return nil, ErrWrongKeyOrCorrupt
	}
	return plain, nil
}
