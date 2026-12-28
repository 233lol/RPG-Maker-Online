package app

import (
	"os"

	"rpgmaker-online/internal/backupcrypto"
)

func encryptBackupCLI(src, dst, passphrase string) (int64, error) {
	return backupcrypto.EncryptBackupFile(src, dst, passphrase)
}

func decryptBackupCLI(src, dst, passphrase string) (int64, error) {
	return backupcrypto.DecryptBackupFile(src, dst, passphrase)
}

func isEncryptedBackupPathCLI(path string) (bool, error) {
	return backupcrypto.IsEncryptedBackupFile(path)
}

func copyFileSimpleCLI(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := out.ReadFrom(in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
