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

// SetSaveOldCiphers configures previous save-encryption keys used only for
// decrypting legacy blobs during key rotation.
func (s *Store) SetSaveOldCiphers(ciphers []*savecrypto.Cipher) {
	s.saveCipherMu.Lock()
	s.saveOldCiphers = ciphers
	s.saveCipherMu.Unlock()
}

func (s *Store) getSaveCiphers() (current *savecrypto.Cipher, all []*savecrypto.Cipher) {
	s.saveCipherMu.RLock()
	current = s.saveCipher
	all = make([]*savecrypto.Cipher, 0, len(s.saveOldCiphers)+1)
	if current != nil {
		all = append(all, current)
	}
	for _, c := range s.saveOldCiphers {
		if c != nil {
			all = append(all, c)
		}
	}
	s.saveCipherMu.RUnlock()
	return current, all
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
	_, ciphers := s.getSaveCiphers()
	if len(ciphers) == 0 {
		return nil, errSaveEncryptionKeyRequired
	}
	var lastErr error
	for _, c := range ciphers {
		plain, err := c.Decrypt(data)
		if err == nil {
			return plain, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errSaveEncryptionKeyRequired
}

// EncryptExistingSaveBlobs encrypts plaintext blobs and re-encrypts blobs that
// are still encrypted with an old key (configured via -save-encryption-old-keys)
// using the current key. It is idempotent and returns the number of blobs converted.
func (s *Store) EncryptExistingSaveBlobs() (int, error) {
	c, ciphers := s.getSaveCiphers()
	if c == nil {
		return 0, nil
	}
	tryOldDecrypt := func(data []byte) ([]byte, bool) {
		for _, old := range ciphers {
			if old == c {
				continue
			}
			if plain, err := old.Decrypt(data); err == nil {
				return plain, true
			}
		}
		return nil, false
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
			data []byte // plaintext to re-encrypt with the current key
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
				continue
			}
			// Already encrypted with the current key: nothing to do.
			if _, err := c.Decrypt(r.data); err == nil {
				continue
			}
			if plain, ok := tryOldDecrypt(r.data); ok {
				r.data = plain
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
			res, err := s.db.Exec(`UPDATE save_blobs SET data=? WHERE sha256=?`, enc, r.sha)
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
