package savecrypto

import (
	"bytes"
	"errors"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	c, err := New("secret-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("save payload \x00\x01\x02")
	enc, err := c.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(enc) {
		t.Fatal("encrypted data missing magic")
	}
	if bytes.Equal(enc, plain) || bytes.Contains(enc, plain) {
		t.Fatal("ciphertext contains plaintext")
	}
	dec, err := c.Decrypt(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(dec, plain) {
		t.Fatalf("round trip mismatch: %q", dec)
	}
	// Random nonce means repeated encryptions differ.
	enc2, err := c.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(enc, enc2) {
		t.Fatal("repeated encryption produced identical ciphertext")
	}
	// Legacy plaintext blobs pass through unchanged.
	legacy := []byte("legacy plaintext")
	dec, err = c.Decrypt(legacy)
	if err != nil || !bytes.Equal(dec, legacy) {
		t.Fatalf("legacy decode = %q, %v", dec, err)
	}
}

func TestDecryptWrongKeyOrTamper(t *testing.T) {
	c1, _ := New("key-one")
	c2, _ := New("key-two")
	enc, err := c1.Encrypt([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Decrypt(enc); !errors.Is(err, ErrWrongKeyOrCorrupt) {
		t.Fatalf("wrong key error = %v", err)
	}
	tampered := append([]byte(nil), enc...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := c1.Decrypt(tampered); !errors.Is(err, ErrWrongKeyOrCorrupt) {
		t.Fatalf("tampered error = %v", err)
	}
	if _, err := New(""); !errors.Is(err, ErrEmptyPassphrase) {
		t.Fatalf("empty passphrase error = %v", err)
	}
}
