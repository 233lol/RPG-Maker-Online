// Package otp implements RFC 6238 TOTP codes and single-use recovery code
// helpers used by the two-factor authentication flow.
package otp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	Period = 30
	Digits = 6
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// GenerateSecret returns a random 160-bit TOTP secret in unpadded base32.
func GenerateSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

func decodeSecret(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.TrimSpace(secret))
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return nil, errors.New("empty secret")
	}
	if m := len(s) % 8; m != 0 {
		s += strings.Repeat("=", 8-m)
	}
	return base32.StdEncoding.DecodeString(s)
}

func codeForCounter(key []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	val := (uint32(sum[off]&0x7f) << 24) | (uint32(sum[off+1]) << 16) | (uint32(sum[off+2]) << 8) | uint32(sum[off+3])
	return fmt.Sprintf("%06d", val%1_000_000)
}

// CodeAt returns the 6-digit TOTP code for secret at time t.
func CodeAt(secret string, t time.Time) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	return codeForCounter(key, uint64(t.Unix()/Period)), nil
}

// VerifyCounter checks the current time step and one step in either direction
// (to tolerate small clock skew) and returns the matched step.
func VerifyCounter(secret, code string, t time.Time) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(code) != Digits || !IsDigits(code) {
		return 0, false
	}
	key, err := decodeSecret(secret)
	if err != nil {
		return 0, false
	}
	counter := t.Unix() / Period
	matched := int64(-1)
	for _, delta := range []int64{-1, 0, 1} {
		if counter+delta < 0 {
			continue
		}
		want := codeForCounter(key, uint64(counter+delta))
		if subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
			matched = counter + delta
		}
	}
	return matched, matched >= 0
}

// VerifyAt reports whether code is valid for secret at time t.
func VerifyAt(secret, code string, t time.Time) bool {
	_, ok := VerifyCounter(secret, code, t)
	return ok
}

// IsDigits reports whether s is a non-empty string of ASCII digits.
func IsDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// BuildOTPAuthURL returns the otpauth:// enrollment URL for an authenticator app.
func BuildOTPAuthURL(issuer, account, secret string) string {
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + q.Encode()
}

// NormalizeRecoveryCode canonicalizes a recovery code before hashing.
func NormalizeRecoveryCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

// GenerateRecoveryCodes returns 8 human-readable recovery codes and their comma
// separated SHA-256 hashes for storage.
func GenerateRecoveryCodes() ([]string, string, error) {
	codes := make([]string, 8)
	hashes := make([]string, 0, len(codes))
	for i := range codes {
		b := make([]byte, 5)
		if _, err := rand.Read(b); err != nil {
			return nil, "", err
		}
		raw := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
		code := raw[:4] + "-" + raw[4:]
		codes[i] = code
		hashes = append(hashes, sha256Hex(NormalizeRecoveryCode(code)))
	}
	return codes, strings.Join(hashes, ","), nil
}

// ConsumeRecoveryCode removes the matching recovery code hash from stored and
// reports whether one was consumed.
func ConsumeRecoveryCode(stored, code string) (string, bool) {
	norm := NormalizeRecoveryCode(code)
	if len(norm) < 6 {
		return stored, false
	}
	hash := sha256Hex(norm)
	parts := strings.Split(stored, ",")
	kept := make([]string, 0, len(parts))
	found := false
	for _, p := range parts {
		if p == "" {
			continue
		}
		if p == hash && !found {
			found = true
			continue
		}
		kept = append(kept, p)
	}
	if !found {
		return stored, false
	}
	return strings.Join(kept, ","), true
}
