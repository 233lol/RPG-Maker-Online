package main

import (
	"net/http"

	"rpgmaker-online/internal/clientip"
)

// clientIP returns the address used for throttling, audit logs and session IPs.
func (a *App) clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	return clientip.ClientIP(r.RemoteAddr, r.Header.Values("X-Forwarded-For"), a.cfg.TrustedProxies)
}
