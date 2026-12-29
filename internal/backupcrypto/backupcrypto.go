// Package backupcrypto implements the encrypted RMOBACKUP1 backup container
// (Argon2id key derivation + chunked AES-256-GCM).
package backupcrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"golang.org/x/crypto/argon2"
)

// Encrypted backup container format (RMOBACKUP1):
//
//	[0..12)   magic "RMOBACKUP1\x00\x00"
//	[12]      format version (1)
//	[13..29)  Argon2id salt (16 bytes)
//	[29..37)  nonce base (8 random bytes)
//	then repeated frames: [uint32 big-endian ciphertext length][AES-256-GCM ciphertext]
//
// The 12-byte nonce for each frame is nonceBase(8) || frameCounter(uint32).
// Every frame authenticates the fixed header as AAD, so reordering, truncation
// or modifying the header fails authentication. Encryption always ends with an
// authenticated empty frame, making truncation at a frame boundary detectable.
const (
	Magic                     = "RMOBACKUP1\x00\x00"
	encryptedBackupVersion    = 1
	encryptedBackupSaltSize   = 16
	encryptedBackupNonceBase  = 8
	encryptedBackupHeaderSize = 12 + 1 + 16 + 8
	encryptedBackupChunkSize  = 1 << 20
)

var (
	ErrDecrypt      = errors.New("invalid encrypted backup or wrong key")
	backupKeyParams = struct {
		time    uint32
		memory  uint32
		threads uint8
	}{time: 1, memory: 64 * 1024, threads: 2}
)

func deriveBackupKey(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, backupKeyParams.time, backupKeyParams.memory, backupKeyParams.threads, 32)
}

func newBackupAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func backupFrameNonce(base []byte, counter uint32) []byte {
	nonce := make([]byte, 12)
	copy(nonce, base)
	binary.BigEndian.PutUint32(nonce[8:], counter)
	return nonce
}

// IsEncryptedBackupFile reports whether path starts with the encrypted backup
// magic bytes. Plain SQLite backups and arbitrary files return false.
func IsEncryptedBackupFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, len(Magic))
	n, err := io.ReadFull(f, buf)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, err
	}
	return string(buf[:n]) == Magic, nil
}

// EncryptBackupFile encrypts the SQLite backup at src into a new file at dst.
func EncryptBackupFile(src, dst, passphrase string) (int64, error) {
	if passphrase == "" {
		return 0, errors.New("empty backup encryption passphrase")
	}
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	ok := false
	defer func() {
		out.Close()
		if !ok {
			_ = os.Remove(dst)
		}
	}()

	header := make([]byte, encryptedBackupHeaderSize)
	copy(header, Magic)
	header[12] = encryptedBackupVersion
	salt := header[13 : 13+encryptedBackupSaltSize]
	base := header[13+encryptedBackupSaltSize : encryptedBackupHeaderSize]
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return 0, err
	}
	if _, err := io.ReadFull(rand.Reader, base); err != nil {
		return 0, err
	}
	aead, err := newBackupAEAD(deriveBackupKey(passphrase, salt))
	if err != nil {
		return 0, err
	}
	if _, err := out.Write(header); err != nil {
		return 0, err
	}
	aad := append([]byte(nil), header...)
	written := int64(0)
	buf := make([]byte, encryptedBackupChunkSize)
	var counter uint32
	writeFrame := func(plain []byte) error {
		nonce := backupFrameNonce(base, counter)
		counter++
		sealed := aead.Seal(nil, nonce, plain, aad)
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(sealed)))
		if _, err := out.Write(lenBuf[:]); err != nil {
			return err
		}
		n, err := out.Write(sealed)
		if err == nil && n != len(sealed) {
			err = io.ErrShortWrite
		}
		return err
	}
	for {
		n, readErr := io.ReadFull(in, buf)
		if n > 0 {
			if err := writeFrame(buf[:n]); err != nil {
				return 0, err
			}
			written += int64(n)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				break
			}
			return 0, readErr
		}
	}
	if err := writeFrame(nil); err != nil {
		return 0, err
	}
	if err := out.Sync(); err != nil {
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	ok = true
	return written, nil
}

// DecryptBackupFile decrypts an encrypted backup from src into a new file at
// dst. Returns an error wrapping ErrDecrypt when the key is wrong or the
// ciphertext/header/final frame is damaged.
func DecryptBackupFile(src, dst, passphrase string) (int64, error) {
	if passphrase == "" {
		return 0, ErrDecrypt
	}
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	ok := false
	defer func() {
		out.Close()
		if !ok {
			_ = os.Remove(dst)
		}
	}()

	header := make([]byte, encryptedBackupHeaderSize)
	if _, err := io.ReadFull(in, header); err != nil {
		return 0, ErrDecrypt
	}
	if string(header[:12]) != Magic || header[12] != encryptedBackupVersion {
		return 0, ErrDecrypt
	}
	salt := header[13 : 13+encryptedBackupSaltSize]
	base := header[13+encryptedBackupSaltSize : encryptedBackupHeaderSize]
	aead, err := newBackupAEAD(deriveBackupKey(passphrase, salt))
	if err != nil {
		return 0, ErrDecrypt
	}
	aad := append([]byte(nil), header...)
	written, err := decryptBackupFrames(in, out, aead, base, aad)
	if err != nil {
		return 0, err
	}
	if err := out.Sync(); err != nil {
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	ok = true
	return written, nil
}

// decryptBackupFrames verifies and decrypts a sequence of RMOBACKUP1 frames
// from in into out. The caller has already validated the header and derived
// the AEAD key. The stream must end with an authenticated empty frame and no
// trailing bytes.
func decryptBackupFrames(in io.Reader, out io.Writer, aead cipher.AEAD, base, aad []byte) (int64, error) {
	written := int64(0)
	var counter uint32
	var lenBuf [4]byte
	for {
		if _, err := io.ReadFull(in, lenBuf[:]); err != nil {
			// A valid stream always ends with an authenticated empty frame.
			return 0, ErrDecrypt
		}
		n := binary.BigEndian.Uint32(lenBuf[:])
		if n < 16 || n > encryptedBackupChunkSize+32 {
			return 0, ErrDecrypt
		}
		frame := make([]byte, n)
		if _, err := io.ReadFull(in, frame); err != nil {
			return 0, ErrDecrypt
		}
		nonce := backupFrameNonce(base, counter)
		counter++
		plain, err := aead.Open(nil, nonce, frame, aad)
		if err != nil {
			return 0, ErrDecrypt
		}
		if len(plain) == 0 {
			// Final empty frame must be the last bytes in the file.
			var extra [1]byte
			if n, err := in.Read(extra[:]); n != 0 || (err != nil && !errors.Is(err, io.EOF)) {
				return 0, ErrDecrypt
			}
			break
		}
		if _, err := out.Write(plain); err != nil {
			return 0, err
		}
		written += int64(len(plain))
	}
	return written, nil
}
