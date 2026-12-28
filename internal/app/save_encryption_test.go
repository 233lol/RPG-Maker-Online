package app

import (
	"bytes"
	"database/sql"
	"errors"
	"testing"

	"rpgmaker-online/internal/savecrypto"
)

func TestSaveBlobEncryptionRoundTrip(t *testing.T) {
	dataDir := testTempDir(t)
	st, err := OpenStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.CreateFirstAdmin("admin", "hash")
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.CreateGame(Game{Key: "g1", Name: "Game", Engine: "mv", RootPath: "/tmp/g1", WebRoot: "/tmp/g1/www"})
	if err != nil {
		t.Fatal(err)
	}

	// Legacy plaintext write before enabling encryption.
	legacy := []byte("legacy plaintext save")
	if _, err := st.PutSaveFile(u.ID, g.ID, "file1.rpgsave", legacy, sha256bytes(legacy), 0, "game", 3); err != nil {
		t.Fatal(err)
	}

	cipher, err := savecrypto.New("test-save-key")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSaveCipher(cipher)

	plain := []byte("encrypted save payload")
	if _, err := st.PutSaveFile(u.ID, g.ID, "file2.rpgsave", plain, sha256bytes(plain), 0, "game", 3); err != nil {
		t.Fatal(err)
	}

	// Stored data must be encrypted (magic prefix, minus plaintext).
	var stored []byte
	if err := st.db.QueryRow(`SELECT data FROM save_blobs WHERE sha256=?`, sha256bytes(plain)).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !savecrypto.IsEncrypted(stored) {
		t.Fatalf("stored blob is not encrypted: %q", stored[:min(len(stored), 16)])
	}
	if bytes.Contains(stored, plain) {
		t.Fatal("stored blob leaks plaintext")
	}

	// Reads transparently decrypt new blobs and legacy plaintext blobs.
	got, err := st.GetSaveFileByName(u.ID, g.ID, "file2.rpgsave")
	if err != nil || !bytes.Equal(got.Data, plain) {
		t.Fatalf("decrypted save = %q, %v", got.Data, err)
	}
	old, err := st.GetSaveFileByName(u.ID, g.ID, "file1.rpgsave")
	if err != nil || !bytes.Equal(old.Data, legacy) {
		t.Fatalf("legacy save = %q, %v", old.Data, err)
	}
	files, err := st.SnapshotFiles(u.ID, g.ID)
	if err != nil || len(files) != 2 {
		t.Fatalf("snapshot files = %d, %v", len(files), err)
	}
	dataByID, err := st.SaveFileDataByIDs(u.ID, g.ID, []int64{old.ID, got.ID})
	if err != nil || !bytes.Equal(dataByID[got.ID], plain) {
		t.Fatalf("data by ids = %v, %v", dataByID, err)
	}
	if _, err := st.CreateSnapshot(u.ID, g.ID, "snap", "", 5); err != nil {
		t.Fatal(err)
	}
	snapID := func() int64 {
		var id int64
		if err := st.rdb().QueryRow(`SELECT id FROM save_snapshots WHERE user_id=? AND game_id=?`, u.ID, g.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}()
	_, snapFiles, err := st.GetSnapshot(u.ID, g.ID, snapID)
	if err != nil || len(snapFiles) != 2 {
		t.Fatalf("snapshot files = %d, %v", len(snapFiles), err)
	}
	for _, f := range snapFiles {
		if f.Name == "file2.rpgsave" && !bytes.Equal(f.Data, plain) {
			t.Fatal("snapshot decryption mismatch")
		}
	}
	rev, err := st.GetRevision(got.ID, 1)
	if err != nil || !bytes.Equal(rev.Data, plain) {
		t.Fatalf("revision = %q, %v", rev.Data, err)
	}
	shaData, err := st.blobDataBySHA(sha256bytes(plain))
	if err != nil || !bytes.Equal(shaData, plain) {
		t.Fatalf("blob by sha = %q, %v", shaData, err)
	}

	// Existing plaintext blobs are converted by the background migration.
	if n, err := st.EncryptExistingSaveBlobs(); err != nil || n != 1 {
		t.Fatalf("EncryptExistingSaveBlobs = %d, %v", n, err)
	}
	if n, err := st.saveBlobsNeedEncryption(); err != nil || n != 0 {
		t.Fatalf("remaining plaintext blobs = %d, %v", n, err)
	}
	old, err = st.GetSaveFileByName(u.ID, g.ID, "file1.rpgsave")
	if err != nil || !bytes.Equal(old.Data, legacy) {
		t.Fatalf("legacy after migration = %q, %v", old.Data, err)
	}

	// Without a configured key encrypted blobs cannot be read.
	st.SetSaveCipher(nil)
	if _, err := st.GetSaveFileByName(u.ID, g.ID, "file2.rpgsave"); !errors.Is(err, errSaveEncryptionKeyRequired) {
		t.Fatalf("missing key error = %v", err)
	}

	// Key rotation: old key is accepted for reads, then re-encrypted with new key.
	oldCipher, _ := savecrypto.New("rotated-old-key")
	newCipher, _ := savecrypto.New("rotated-new-key")
	st.SetSaveCipher(oldCipher)
	st.SetSaveOldCiphers(nil)
	rotPlain := []byte("rotation payload")
	if _, err := st.ManagerPutSave(u.ID, g.ID, "rotate.rpgsave", rotPlain, sha256bytes(rotPlain), "game", 3); err != nil {
		t.Fatal(err)
	}
	st.SetSaveCipher(newCipher)
	st.SetSaveOldCiphers(nil)
	if _, err := st.GetSaveFileByName(u.ID, g.ID, "rotate.rpgsave"); !errors.Is(err, savecrypto.ErrWrongKeyOrCorrupt) {
		t.Fatalf("new key without old key should fail, got %v", err)
	}
	st.SetSaveOldCiphers([]*savecrypto.Cipher{oldCipher})
	rotated, err := st.GetSaveFileByName(u.ID, g.ID, "rotate.rpgsave")
	if err != nil || !bytes.Equal(rotated.Data, rotPlain) {
		t.Fatalf("old key decrypt = %q, %v", rotated.Data, err)
	}
	if n, err := st.EncryptExistingSaveBlobs(); err != nil || n < 1 {
		t.Fatalf("rotation re-encrypt = %d, %v", n, err)
	}
	st.SetSaveOldCiphers(nil)
	rotated, err = st.GetSaveFileByName(u.ID, g.ID, "rotate.rpgsave")
	if err != nil || !bytes.Equal(rotated.Data, rotPlain) {
		t.Fatalf("new key after rotation = %q, %v", rotated.Data, err)
	}

	// A wrong key is reported as decryption failure.
	wrong, _ := savecrypto.New("other-key")
	st.SetSaveCipher(wrong)
	if _, err := st.GetSaveFileByName(u.ID, g.ID, "file2.rpgsave"); !errors.Is(err, savecrypto.ErrWrongKeyOrCorrupt) {
		t.Fatalf("wrong key error = %v", err)
	}
	var _ *sql.DB = st.db
}
