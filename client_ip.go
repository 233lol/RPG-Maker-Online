package main

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// parseTrustedProxies parses a comma/semicolon/whitespace separated list of IP
// addresses and CIDR prefixes. Single IPs are treated as host prefixes (/32 or
// /128). Invalid entries are returned separately so startup can warn about
// configuration mistakes without silently trusting the wrong network.
func parseTrustedProxies(raw string) ([]netip.Prefix, []string) {
	var prefixes []netip.Prefix
	var invalid []string
	for _, token := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(token); err == nil {
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(token); err == nil {
			addr = addr.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		invalid = append(invalid, token)
	}
	return prefixes, invalid
}

func isTrustedProxy(addr netip.Addr, trusted []netip.Prefix) bool {
	addr = addr.Unmap()
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func parseAddrToken(value string) (netip.Addr, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	value = strings.Trim(value, "[]")
	addr, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap().WithZone(""), true
}

// clientIP returns the address used for throttling, audit logs and session IPs.
// When the direct peer is a configured trusted proxy, X-Forwarded-For is walked
// from right to left and the first untrusted hop is returned. Untrusted peers
// can never spoof their address through request headers.
func (a *App) clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	remote, ok := parseAddrToken(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}
	if !isTrustedProxy(remote, a.cfg.TrustedProxies) {
		return remote.String()
	}

	var hops []string
	for _, header := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(header, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				hops = append(hops, part)
			}
		}
	}
	if len(hops) == 0 {
		return remote.String()
	}
	// Rightmost hop is the one appended by the trusted proxy closest to us.
	for i := len(hops) - 1; i >= 0; i-- {
		addr, ok := parseAddrToken(hops[i])
		if !ok {
			// A trusted proxy emitted a malformed chain; fail closed to the
			// peer address rather than trusting attacker-controlled values.
			return remote.String()
		}
		if !isTrustedProxy(addr, a.cfg.TrustedProxies) {
			return addr.String()
		}
	}
	// Every hop is itself a trusted proxy; use the left-most entry.
	if addr, ok := parseAddrToken(hops[0]); ok {
		return addr.String()
	}
	return remote.String()
}
