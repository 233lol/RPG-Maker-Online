package backupcrypto

import (
	"bytes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"testing"
)

func encodeBackupFramesForFuzz(t testing.TB, aead cipher.AEAD, base, aad []byte, plaintexts ...[]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	counter := uint32(0)
	writeFrame := func(plain []byte) {
		nonce := backupFrameNonce(base, counter)
		counter++
		sealed := aead.Seal(nil, nonce, plain, aad)
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(sealed)))
		out.Write(lenBuf[:])
		out.Write(sealed)
	}
	for _, plain := range plaintexts {
		writeFrame(plain)
	}
	writeFrame(nil)
	return out.Bytes()
}

func FuzzDecryptBackupFrames(f *testing.F) {
	key := bytes.Repeat([]byte{0x42}, 32)
	aead, err := newBackupAEAD(key)
	if err != nil {
		f.Fatal(err)
	}
	base := []byte("12345678")
	aad := []byte("RMOBACKUP1\x00\x00\x01")
	valid := encodeBackupFramesForFuzz(f, aead, base, aad, []byte("hello"), []byte("world"))
	f.Add(valid)
	f.Add(encodeBackupFramesForFuzz(f, aead, base, aad))
	f.Add(valid[:len(valid)-1])
	f.Add(valid[:len(valid)-16])
	f.Add(append(append([]byte{}, valid...), 0))
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0, 16})
	f.Add(bytes.Repeat([]byte{0xff}, 64))
	f.Fuzz(func(t *testing.T, data []byte) {
		var out bytes.Buffer
		n, err := decryptBackupFrames(bytes.NewReader(data), &out, aead, base, aad)
		if err != nil {
			if !errors.Is(err, ErrDecrypt) {
				t.Fatalf("unexpected error kind: %v", err)
			}
			return
		}
		if n != int64(out.Len()) {
			t.Fatalf("written = %d, buffer = %d", n, out.Len())
		}
	})
}
