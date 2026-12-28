package app

import (
	"errors"

	"rpgmaker-online/internal/savecrypto"
)

var errSaveEncryptionKeyRequired = errors.New("save data is encrypted; configure -save-encryption-key / RMO_SAVE_ENCRYPTION_KEY with the original key")

// SetSaveCipher enables encryption of save blobs at rest. It must be called
// before serving save writes; plaintext legacy blobs remain readable.
func (s *Store) SetSaveCipher(c *savecrypto.Cipher) {
	s.saveCipherMu.Lock()
	s.saveCipher = c
	s.saveCipherMu.Unlock()
}

func (s *Store) getSaveCipher() *savecrypto.Cipher {
	s.saveCipherMu.RLock()
	c := s.saveCipher
	s.saveCipherMu.RUnlock()
	return c
}

// encodeBlobData encrypts a plaintext save payload when a save cipher is configured.
func (s *Store) encodeBlobData(data []byte) ([]byte, error) {
	c := s.getSaveCipher()
	if c == nil {
		return data, nil
	}
	return c.Encrypt(data)
}

// decodeBlobData transparently decrypts encrypted save blobs and returns
// legacy plaintext blobs unchanged.
func (s *Store) decodeBlobData(data []byte) ([]byte, error) {
	if !savecrypto.IsEncrypted(data) {
		return data, nil
	}
	c := s.getSaveCipher()
	if c == nil {
		return nil, errSaveEncryptionKeyRequired
	}
	return c.Decrypt(data)
}

// EncryptExistingSaveBlobs encrypts blobs that are still stored in plaintext
// (for example after enabling a key or restoring an unencrypted backup). It is
// idempotent and returns the number of blobs converted.
func (s *Store) EncryptExistingSaveBlobs() (int, error) {
	c := s.getSaveCipher()
	if c == nil {
		return 0, nil
	}
	const batchSize = 100
	last := ""
	converted := 0
	for {
		rows, err := s.db.Query(`SELECT sha256,data FROM save_blobs WHERE sha256>? ORDER BY sha256 LIMIT ?`, last, batchSize)
		if err != nil {
			return converted, err
		}
		type blobRow struct {
			sha  string
			data []byte
		}
		batch := make([]blobRow, 0, batchSize)
		scanned := 0
		for rows.Next() {
			var r blobRow
			if err := rows.Scan(&r.sha, &r.data); err != nil {
				rows.Close()
				return converted, err
			}
			scanned++
			last = r.sha
			if !savecrypto.IsEncrypted(r.data) {
				batch = append(batch, r)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return converted, err
		}
		if err := rows.Close(); err != nil {
			return converted, err
		}
		for _, r := range batch {
			enc, err := c.Encrypt(r.data)
			if err != nil {
				return converted, err
			}
			res, err := s.db.Exec(`UPDATE save_blobs SET data=? WHERE sha256=? AND length(data)=?`, enc, r.sha, len(r.data))
			if err != nil {
				return converted, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				converted++
			}
		}
		if scanned < batchSize {
			break
		}
	}
	return converted, nil
}

// saveBlobsNeedEncryption reports whether any blob still lacks the encrypted
// envelope. Used by tests and diagnostics.
func (s *Store) saveBlobsNeedEncryption() (int, error) {
	rows, err := s.db.Query(`SELECT data FROM save_blobs`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return 0, err
		}
		if !savecrypto.IsEncrypted(data) {
			n++
		}
	}
	return n, rows.Err()
}
