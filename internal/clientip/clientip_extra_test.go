package clientip

import (
	"testing"
)

func TestParseAddrTokenEdgeCases(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", false},
		{"   ", "", false},
		{"not-an-ip", "", false},
		{"[::1]:8080", "::1", true},
		{"[2001:db8::5]", "2001:db8::5", true},
		{"192.0.2.1:443", "192.0.2.1", true},
		{"::ffff:192.0.2.4", "192.0.2.4", true},
		{"fe80::1%eth0", "fe80::1", true},
		{"::1", "::1", true},
	}
	for _, tc := range cases {
		addr, ok := ParseAddrToken(tc.in)
		if ok != tc.ok {
			t.Errorf("ParseAddrToken(%q) ok=%v want %v", tc.in, ok, tc.ok)
			continue
		}
		if ok && addr.String() != tc.want {
			t.Errorf("ParseAddrToken(%q) = %q, want %q", tc.in, addr, tc.want)
		}
	}
}

func TestClientIPMalformedRemoteAndForwardedVariants(t *testing.T) {
	trusted := mustTrusted(t, "10.0.0.0/8, ::1/128")
	if got := ClientIP("not-an-ip", []string{"203.0.113.9"}, trusted); got != "not-an-ip" {
		t.Fatalf("malformed remote = %q", got)
	}
	if got := ClientIP("", nil, trusted); got != "" {
		t.Fatalf("empty remote = %q", got)
	}
	if got := ClientIP("2001:db8::1", []string{"203.0.113.9"}, trusted); got != "2001:db8::1" {
		t.Fatalf("untrusted ipv6 remote = %q", got)
	}
	// Empty comma-separated entries and whitespace are skipped.
	if got := ClientIP("10.0.0.2:80", []string{" , 203.0.113.9 , ", ",,,"}, trusted); got != "203.0.113.9" {
		t.Fatalf("padded forwarded header = %q", got)
	}
	if got := ClientIP("10.0.0.2:80", []string{" , "}, trusted); got != "10.0.0.2" {
		t.Fatalf("blank forwarded header = %q", got)
	}
	// IPv4-mapped trusted proxy formatted as IPv6.
	if got := ClientIP("[::ffff:10.0.0.9]:80", []string{"198.51.100.3"}, trusted); got != "198.51.100.3" {
		t.Fatalf("mapped trusted proxy = %q", got)
	}
	// Zone identifiers on forwarded addresses are stripped.
	if got := ClientIP("10.0.0.2:80", []string{"fe80::1%eth0"}, trusted); got != "fe80::1" {
		t.Fatalf("zoned forwarded hop = %q", got)
	}
}
