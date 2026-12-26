package otp

import (
	"strings"
	"testing"
	"time"
)

func TestTOTPVectors(t *testing.T) {
	// RFC 6238 SHA-1 test secret (base32 of "12345678901234567890").
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	code, err := CodeAt(secret, time.Unix(59, 0))
	if err != nil {
		t.Fatal(err)
	}
	if code != "287082" {
		t.Fatalf("TOTP code at t=59 = %s, want 287082", code)
	}
	if !VerifyAt(secret, "287082", time.Unix(59, 0)) {
		t.Fatal("valid TOTP code rejected")
	}
	if !VerifyAt(secret, "287082", time.Unix(59+30, 0)) {
		t.Fatal("one-step clock skew should be accepted")
	}
	if VerifyAt(secret, "287082", time.Unix(59+120, 0)) {
		t.Fatal("far-out-of-window TOTP code accepted")
	}
	if VerifyAt(secret, "000000", time.Unix(59, 0)) {
		t.Fatal("wrong TOTP code accepted")
	}
	if matched, ok := VerifyCounter(secret, "287082", time.Unix(59, 0)); !ok || matched != 1 {
		t.Fatalf("verifyTOTPCounter = %d, %v; want 1, true", matched, ok)
	}
	if _, ok := VerifyCounter("not-base32!!", "123456", time.Unix(59, 0)); ok {
		t.Fatal("malformed secret accepted")
	}
	codes, hashes, err := GenerateRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 8 || len(strings.Split(hashes, ",")) != 8 {
		t.Fatalf("recovery codes=%d hashes=%q", len(codes), hashes)
	}
	remaining, ok := ConsumeRecoveryCode(hashes, strings.ToLower(codes[0]))
	if !ok {
		t.Fatal("valid recovery code rejected")
	}
	if _, ok := ConsumeRecoveryCode(remaining, codes[0]); ok {
		t.Fatal("recovery code reused")
	}
	if len(strings.Split(remaining, ",")) != 7 {
		t.Fatalf("remaining recovery hashes=%q", remaining)
	}
	if _, ok := ConsumeRecoveryCode(hashes, "AAAA-AAAA"); ok {
		t.Fatal("unknown recovery code accepted")
	}
}

func TestEnrollmentURLAndSecret(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil || len(secret) < 32 {
		t.Fatalf("GenerateSecret() = %q, %v", secret, err)
	}
	u := BuildOTPAuthURL("RPG Maker Online", "alice", secret)
	for _, want := range []string{"otpauth://totp/", "secret=" + secret, "issuer=RPG+Maker+Online", "period=30"} {
		if !strings.Contains(u, want) {
			t.Errorf("otpauth URL %q missing %q", u, want)
		}
	}
	if IsDigits("123456") != true || IsDigits("12345a") || IsDigits("") {
		t.Error("IsDigits edge cases failed")
	}
	if got := NormalizeRecoveryCode(" abcd-efgh "); got != "ABCDEFGH" {
		t.Fatalf("NormalizeRecoveryCode = %q", got)
	}
	codes, hashes, err := GenerateRecoveryCodes()
	if err != nil || len(codes) != 8 || len(strings.Split(hashes, ",")) != 8 {
		t.Fatalf("GenerateRecoveryCodes = %d codes, %q, %v", len(codes), hashes, err)
	}
	if remaining, ok := ConsumeRecoveryCode(hashes, codes[0]); !ok || remaining == hashes {
		t.Fatal("ConsumeRecoveryCode did not consume a valid code")
	}
	if _, ok := ConsumeRecoveryCode(hashes, "too-short"); ok {
		t.Fatal("short recovery code accepted")
	}
}
