package clientip

import (
	"net/netip"
	"testing"
)

func mustTrusted(t *testing.T, raw string) []netip.Prefix {
	t.Helper()
	prefixes, invalid := ParseTrustedProxies(raw)
	if len(invalid) > 0 {
		t.Fatalf("unexpected invalid entries %v for %q", invalid, raw)
	}
	return prefixes
}

func TestParseTrustedProxies(t *testing.T) {
	prefixes, invalid := ParseTrustedProxies("127.0.0.1, 10.0.0.0/8;172.16.5.4/16 ::1 192.168.1.0/24, bogus")
	if len(invalid) != 1 || invalid[0] != "bogus" {
		t.Fatalf("invalid = %v, want [bogus]", invalid)
	}
	want := []string{"127.0.0.1/32", "10.0.0.0/8", "172.16.0.0/16", "::1/128", "192.168.1.0/24"}
	if len(prefixes) != len(want) {
		t.Fatalf("prefixes = %v, want %v", prefixes, want)
	}
	for i := range want {
		if prefixes[i].String() != want[i] {
			t.Fatalf("prefix[%d] = %s, want %s", i, prefixes[i], want[i])
		}
	}
}

func TestClientIPUsesForwardedForOnlyFromTrustedProxies(t *testing.T) {
	trusted := mustTrusted(t, "10.0.0.0/8, 192.168.0.0/16, ::1/128")
	cases := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"untrusted peer ignores header", "198.51.100.7:4444", []string{"203.0.113.9"}, "198.51.100.7"},
		{"trusted proxy single client", "10.0.0.2:8080", []string{"203.0.113.9"}, "203.0.113.9"},
		{"spoofed left entry is ignored", "10.0.0.2:8080", []string{"1.2.3.4, 203.0.113.9"}, "203.0.113.9"},
		{"multi hop trusted chain", "10.0.0.2:8080", []string{"198.51.100.1, 203.0.113.9, 10.0.0.5"}, "203.0.113.9"},
		{"multiple headers", "10.0.0.2:8080", []string{"198.51.100.1", "203.0.113.9, 10.1.2.3"}, "203.0.113.9"},
		{"malformed rightmost fails closed", "10.0.0.2:8080", []string{"203.0.113.9, not-an-ip"}, "10.0.0.2"},
		{"missing header uses peer", "10.0.0.2:8080", nil, "10.0.0.2"},
		{"all hops trusted uses leftmost", "10.0.0.2:8080", []string{"192.168.1.7, 10.0.0.5"}, "192.168.1.7"},
		{"ipv4 mapped ipv6 remote", "[::ffff:10.0.0.2]:8080", []string{"198.51.100.8"}, "198.51.100.8"},
		{"ipv6 client", "[::1]:9000", []string{"2001:db8::5"}, "2001:db8::5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClientIP(tc.remote, tc.xff, trusted); got != tc.want {
				t.Fatalf("ClientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}
