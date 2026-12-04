package main

import (
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// TestSecurityHeadersOnEveryRoute: routes outside the public and admin API
// (agent API, install script, health, metrics, unknown paths) carry the same
// security headers. HSTS stays on the API responses as before.
func TestSecurityHeadersOnEveryRoute(t *testing.T) {
	s := startServer(t, nil)
	want := map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'",
	}
	for _, path := range []string{"/healthz", "/readyz", "/metrics", "/install.sh", "/install.ps1", protocol.PathPlan, "/api/v1/status", "/api/admin/v1/me", "/no-such-path"} {
		status, header, _ := get(t, s.base+path)
		for k, v := range want {
			if got := header.Get(k); got != v {
				t.Errorf("%s (%d): %s = %q, want %q", path, status, k, got, v)
			}
		}
	}
}
