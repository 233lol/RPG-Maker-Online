package backupcrypto

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEncryptedBackupRoundTripAndTamperDetection(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "plain.db")
	plain := bytes.Repeat([]byte("SQLite format 3\x00 backup payload 0123456789"), 52000) // > 2 chunks
	if err := os.WriteFile(src, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	enc := filepath.Join(dir, "backup.db.enc")
	n, err := EncryptBackupFile(src, enc, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len(plain)) {
		t.Fatalf("encrypted bytes = %d, want %d", n, len(plain))
	}
	isEnc, err := IsEncryptedBackupFile(enc)
	if err != nil || !isEnc {
		t.Fatalf("IsEncryptedBackupFile = %v,%v", isEnc, err)
	}
	raw, err := os.ReadFile(enc)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(raw, []byte("SQLite format 3")) || !bytes.HasPrefix(raw, []byte(Magic)) {
		t.Fatal("encrypted backup should start with the encrypted magic, not SQLite")
	}
	if plainEnc, _ := IsEncryptedBackupFile(src); plainEnc {
		t.Fatal("plain SQLite file detected as encrypted")
	}

	out := filepath.Join(dir, "decrypted.db")
	if _, err := DecryptBackupFile(enc, out, "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted bytes differ (got %d, want %d)", len(got), len(plain))
	}

	// Wrong key fails and leaves no output file.
	wrongOut := filepath.Join(dir, "wrong.db")
	if _, err := DecryptBackupFile(enc, wrongOut, "wrong key"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong key error = %v", err)
	}
	if _, err := os.Stat(wrongOut); !os.IsNotExist(err) {
		t.Fatalf("failed decrypt should remove output: %v", err)
	}

	// Payload tampering, header tampering, truncation and trailing bytes fail.
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)/2] ^= 0xff
	tamperedPath := filepath.Join(dir, "tampered.enc")
	_ = os.WriteFile(tamperedPath, tampered, 0o600)
	if _, err := DecryptBackupFile(tamperedPath, filepath.Join(dir, "t1.db"), "correct horse battery staple"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("tampered payload error = %v", err)
	}
	badHeader := append([]byte(nil), raw...)
	badHeader[12] = 9
	badHeaderPath := filepath.Join(dir, "badheader.enc")
	_ = os.WriteFile(badHeaderPath, badHeader, 0o600)
	if _, err := DecryptBackupFile(badHeaderPath, filepath.Join(dir, "t2.db"), "correct horse battery staple"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("bad header error = %v", err)
	}
	truncPath := filepath.Join(dir, "trunc.enc")
	_ = os.WriteFile(truncPath, raw[:len(raw)-5], 0o600)
	if _, err := DecryptBackupFile(truncPath, filepath.Join(dir, "t3.db"), "correct horse battery staple"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("truncated error = %v", err)
	}
	trailingPath := filepath.Join(dir, "trailing.enc")
	_ = os.WriteFile(trailingPath, append(append([]byte(nil), raw...), 1), 0o600)
	if _, err := DecryptBackupFile(trailingPath, filepath.Join(dir, "t4.db"), "correct horse battery staple"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("trailing data error = %v", err)
	}
}
