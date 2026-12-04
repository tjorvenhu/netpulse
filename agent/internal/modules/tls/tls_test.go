package tls

import (
	"context"
	"crypto/sha256"
	stdtls "crypto/tls"
	"encoding/hex"
	"encoding/json"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/protocol"
)

const host = "tls.example.org"

var names = map[string][]string{
	host:                  {"127.0.0.1"},
	"other.example.org":   {"127.0.0.1"},
	"private.example.org": {"10.0.0.1"},
}

// serve starts a TLS server with the given config and returns its port.
func serve(t *testing.T, cfg *stdtls.Config) int {
	t.Helper()
	ln := modtest.Listen(t, func(c net.Conn) {
		defer c.Close()
		tc := stdtls.Server(c, cfg)
		_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
		if tc.Handshake() == nil {
			// Wait for the client to close.
			buf := make([]byte, 1)
			_, _ = tc.Read(buf)
		}
	})
	return ln.Port()
}

// positive checks a measured duration. The Windows clock ticks too coarsely
// to resolve a loopback connect, so 0 is accepted there.
func positive(ms float64) bool {
	if runtime.GOOS == "windows" {
		return ms >= 0
	}
	return ms > 0
}

func run(t *testing.T, m Module, target protocol.Target, params string, timeout time.Duration) protocol.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return m.Run(ctx, modtest.Env(names), measure.Request{Target: target, Params: json.RawMessage(params), Timeout: timeout})
}

func TestRegistered(t *testing.T) {
	m, ok := measure.Lookup(protocol.TypeTLS)
	if !ok || m.Type() != protocol.TypeTLS {
		t.Fatal("tls module is not registered")
	}
	if mod, isModule := m.(Module); !isModule || mod.Roots != nil {
		t.Fatal("the registered module must verify against the system roots")
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name   string
		target protocol.Target
		params string
		ok     bool
	}{
		{"defaults", protocol.Target{Host: "example.org"}, ``, true},
		{"443", protocol.Target{Host: "example.org", Port: 443}, `{}`, true},
		{"dot", protocol.Target{Host: "1.1.1.1", Port: 853}, `{"server_name":"one.one.one.one"}`, true},
		{"alpn and version", protocol.Target{Host: "example.org", Port: 8443}, `{"alpn":["h2"],"min_version":"TLS1.3"}`, true},
		{"ip server name", protocol.Target{Host: "example.org"}, `{"server_name":"1.1.1.1"}`, true},
		{"anchor port", protocol.Target{Host: "example.org", Port: 4433, Anchor: true}, ``, true},
		{"port 80", protocol.Target{Host: "example.org", Port: 80}, ``, false},
		{"port 993", protocol.Target{Host: "example.org", Port: 993}, ``, false},
		{"bad min version", protocol.Target{Host: "example.org"}, `{"min_version":"SSLv3"}`, false},
		{"bad server name", protocol.Target{Host: "example.org"}, `{"server_name":"exa mple.org"}`, false},
		{"server name with path", protocol.Target{Host: "example.org"}, `{"server_name":"example.org/x"}`, false},
		{"empty alpn entry", protocol.Target{Host: "example.org"}, `{"alpn":[""]}`, false},
		{"alpn with control byte", protocol.Target{Host: "example.org"}, `{"alpn":["h2\n"]}`, false},
		{"too many alpn", protocol.Target{Host: "example.org"}, `{"alpn":["a","b","c","d","e","f","g","h","i"]}`, false},
		{"unknown field", protocol.Target{Host: "example.org"}, `{"client_cert":"x"}`, false},
		{"no host", protocol.Target{}, ``, false},
	}
	for _, tc := range cases {
		err := Module{}.Validate(tc.target, json.RawMessage(tc.params))
		if (err == nil) != tc.ok {
			t.Errorf("%s: Validate = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestHandshakeValid(t *testing.T) {
	ca := modtest.NewCA(t)
	cert := ca.Issue(t, modtest.CertOptions{CommonName: host, DNSNames: []string{host, "www." + host}})
	port := serve(t, &stdtls.Config{Certificates: []stdtls.Certificate{cert}, NextProtos: []string{"h2", "http/1.1"}})

	res := run(t, Module{Roots: ca.Pool}, protocol.Target{Host: host, Port: port, Anchor: true}, ``, 5*time.Second)
	if !res.Success || res.ErrorClass != protocol.ErrNone {
		t.Fatalf("result: %+v detail: %+v", res, res.TLS)
	}
	d := res.TLS
	sum := sha256.Sum256(cert.Leaf.Raw)
	checks := map[string]bool{
		"port":         d.Port == port,
		"server name":  d.ServerName == host,
		"version":      d.Version == "TLS1.3",
		"cipher":       strings.HasPrefix(d.CipherSuite, "TLS_"),
		"alpn":         d.ALPN == "h2",
		"chain valid":  d.ChainValid,
		"hostname":     d.HostnameValid,
		"not before":   d.NotBefore.Equal(cert.Leaf.NotBefore),
		"not after":    d.NotAfter.Equal(cert.Leaf.NotAfter),
		"days":         d.DaysRemaining == 89 || d.DaysRemaining == 90,
		"issuer":       d.Issuer == "NetPulse Test CA",
		"subject":      d.Subject == host,
		"san count":    d.SANCount == 2,
		"chain length": d.ChainLength == 1,
		"fingerprint":  d.LeafFingerprint == hex.EncodeToString(sum[:]),
		"no ocsp":      !d.OCSPStapled,
		"key type":     d.KeyType == "ECDSA-P256",
		"handshake ms": positive(d.HandshakeMs),
		"connect ms":   positive(d.ConnectMs),
		"ip":           res.IPVersion == 4 && res.ResolvedIP == "127.0.0.1",
		"bytes":        res.BytesSent > 200 && res.BytesReceived > 500,
		"duration":     res.DurationMs >= d.HandshakeMs,
	}
	for name, ok := range checks {
		if !ok {
			t.Errorf("%s is wrong: %+v (result %+v)", name, d, res)
		}
	}
}

func TestHandshakeVariants(t *testing.T) {
	ca := modtest.NewCA(t)
	otherCA := modtest.NewCA(t)
	good := ca.Issue(t, modtest.CertOptions{CommonName: host, DNSNames: []string{host}})
	rsaCert := ca.Issue(t, modtest.CertOptions{CommonName: host, DNSNames: []string{host}, RSA: true})
	ipCert := ca.Issue(t, modtest.CertOptions{CommonName: "by address", IPs: []string{"127.0.0.1"}})
	expired := ca.Issue(t, modtest.CertOptions{CommonName: host, DNSNames: []string{host},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(-24 * time.Hour)})
	future := ca.Issue(t, modtest.CertOptions{CommonName: host, DNSNames: []string{host},
		NotBefore: time.Now().Add(24 * time.Hour), NotAfter: time.Now().Add(48 * time.Hour)})
	stapled := good
	stapled.OCSPStaple = []byte("not a real OCSP response, presence is what is measured")

	type want struct {
		success       bool
		class         protocol.ErrorClass
		chain, name   bool
		version       string
		alpn          string
		keyType       string
		ocsp          bool
		serverName    string
		daysNegative  bool
		handshakeDone bool
	}
	cases := []struct {
		name   string
		srv    *stdtls.Config
		roots  *modtest.CA
		target protocol.Target
		params string
		want   want
	}{
		{
			name: "expired certificate still yields a full result",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{expired}}, roots: ca,
			target: protocol.Target{Host: host},
			want: want{class: protocol.ErrTLSCertExpired, chain: false, name: true, version: "TLS1.3", keyType: "ECDSA-P256",
				serverName: host, daysNegative: true, handshakeDone: true},
		},
		{
			name: "not yet valid",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{future}}, roots: ca,
			target: protocol.Target{Host: host},
			want:   want{class: protocol.ErrTLSCertInvalid, chain: false, name: true, version: "TLS1.3", keyType: "ECDSA-P256", serverName: host, handshakeDone: true},
		},
		{
			name: "unknown authority",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{good}}, roots: otherCA,
			target: protocol.Target{Host: host},
			want:   want{class: protocol.ErrTLSCertInvalid, chain: false, name: true, version: "TLS1.3", keyType: "ECDSA-P256", serverName: host, handshakeDone: true},
		},
		{
			name: "hostname mismatch",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{good}}, roots: ca,
			target: protocol.Target{Host: "other.example.org"},
			want:   want{class: protocol.ErrTLSHostname, chain: true, name: false, version: "TLS1.3", keyType: "ECDSA-P256", serverName: "other.example.org", handshakeDone: true},
		},
		{
			name: "server name parameter overrides the target host",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{good}}, roots: ca,
			target: protocol.Target{Host: "other.example.org"}, params: `{"server_name":"tls.example.org"}`,
			want: want{success: true, chain: true, name: true, version: "TLS1.3", keyType: "ECDSA-P256", serverName: host, handshakeDone: true},
		},
		{
			name: "ip literal target verified against an ip san",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{ipCert}}, roots: ca,
			target: protocol.Target{Host: "127.0.0.1"},
			want:   want{success: true, chain: true, name: true, version: "TLS1.3", keyType: "ECDSA-P256", serverName: "127.0.0.1", handshakeDone: true},
		},
		{
			name: "ip literal target without ip san",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{good}}, roots: ca,
			target: protocol.Target{Host: "127.0.0.1"},
			want:   want{class: protocol.ErrTLSHostname, chain: true, name: false, version: "TLS1.3", keyType: "ECDSA-P256", serverName: "127.0.0.1", handshakeDone: true},
		},
		{
			name: "rsa key, tls 1.2 only server, http/1.1",
			srv: &stdtls.Config{Certificates: []stdtls.Certificate{rsaCert}, MaxVersion: stdtls.VersionTLS12,
				NextProtos: []string{"http/1.1"}}, roots: ca,
			target: protocol.Target{Host: host},
			want:   want{success: true, chain: true, name: true, version: "TLS1.2", alpn: "http/1.1", keyType: "RSA-2048", serverName: host, handshakeDone: true},
		},
		{
			name: "requested alpn",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{good}, NextProtos: []string{"dot", "h2"}}, roots: ca,
			target: protocol.Target{Host: host}, params: `{"alpn":["dot"]}`,
			want: want{success: true, chain: true, name: true, version: "TLS1.3", alpn: "dot", keyType: "ECDSA-P256", serverName: host, handshakeDone: true},
		},
		{
			name: "ocsp staple present",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{stapled}}, roots: ca,
			target: protocol.Target{Host: host},
			want:   want{success: true, chain: true, name: true, version: "TLS1.3", keyType: "ECDSA-P256", ocsp: true, serverName: host, handshakeDone: true},
		},
		{
			name: "min version above what the server offers",
			srv:  &stdtls.Config{Certificates: []stdtls.Certificate{good}, MaxVersion: stdtls.VersionTLS12}, roots: ca,
			target: protocol.Target{Host: host}, params: `{"min_version":"TLS1.3"}`,
			want: want{class: protocol.ErrTLSHandshake, serverName: host},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.target.Port = serve(t, tc.srv)
			tc.target.Anchor = true
			res := run(t, Module{Roots: tc.roots.Pool}, tc.target, tc.params, 5*time.Second)
			d := res.TLS
			if res.Success != tc.want.success || res.ErrorClass != tc.want.class {
				t.Fatalf("success=%v class=%q (%s), want success=%v class=%q", res.Success, res.ErrorClass, res.ErrorDetail, tc.want.success, tc.want.class)
			}
			if d == nil {
				t.Fatal("typed detail missing")
			}
			if d.ChainValid != tc.want.chain || d.HostnameValid != tc.want.name {
				t.Errorf("chain_valid=%v hostname_valid=%v, want %v %v", d.ChainValid, d.HostnameValid, tc.want.chain, tc.want.name)
			}
			if d.Version != tc.want.version || d.ALPN != tc.want.alpn || d.KeyType != tc.want.keyType || d.OCSPStapled != tc.want.ocsp {
				t.Errorf("version=%q alpn=%q key=%q ocsp=%v, want %q %q %q %v", d.Version, d.ALPN, d.KeyType, d.OCSPStapled,
					tc.want.version, tc.want.alpn, tc.want.keyType, tc.want.ocsp)
			}
			if d.ServerName != tc.want.serverName {
				t.Errorf("server_name=%q, want %q", d.ServerName, tc.want.serverName)
			}
			if tc.want.daysNegative && d.DaysRemaining >= 0 {
				t.Errorf("days_remaining=%d for an expired certificate", d.DaysRemaining)
			}
			if tc.want.handshakeDone {
				if !positive(d.HandshakeMs) || d.CipherSuite == "" || d.LeafFingerprint == "" || d.NotAfter.IsZero() || d.ChainLength != 1 {
					t.Errorf("incomplete result after a completed handshake: %+v", d)
				}
			} else if d.HandshakeMs != 0 || !positive(d.ConnectMs) {
				t.Errorf("failed handshake: handshake_ms=%v connect_ms=%v", d.HandshakeMs, d.ConnectMs)
			}
			if res.ResolvedIP != "127.0.0.1" || res.BytesSent <= 0 {
				t.Errorf("ip=%q bytes_sent=%d", res.ResolvedIP, res.BytesSent)
			}
		})
	}
}

func TestHandshakeFailures(t *testing.T) {
	ca := modtest.NewCA(t)
	m := Module{Roots: ca.Pool}

	t.Run("peer is not a TLS server", func(t *testing.T) {
		ln := modtest.Listen(t, func(c net.Conn) {
			defer c.Close()
			// Read the ClientHello before answering and wait for the client
			// to leave: closing with unread data would reset the connection
			// instead of delivering the answer.
			buf := make([]byte, 8192)
			_, _ = c.Read(buf)
			_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
			_, _ = c.Read(buf)
		})
		res := run(t, m, protocol.Target{Host: host, Port: ln.Port(), Anchor: true}, ``, 5*time.Second)
		if res.Success || res.ErrorClass != protocol.ErrTLSHandshake {
			t.Fatalf("class=%q (%s), want tls_handshake", res.ErrorClass, res.ErrorDetail)
		}
	})

	t.Run("peer closes during the handshake", func(t *testing.T) {
		ln := modtest.Listen(t, func(c net.Conn) {
			buf := make([]byte, 16)
			_, _ = c.Read(buf)
			c.Close()
		})
		res := run(t, m, protocol.Target{Host: host, Port: ln.Port(), Anchor: true}, ``, 5*time.Second)
		if res.Success || res.ErrorClass != protocol.ErrConnReset {
			t.Fatalf("class=%q (%s), want connection_reset", res.ErrorClass, res.ErrorDetail)
		}
	})

	t.Run("peer never answers", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		ln := modtest.Listen(t, func(c net.Conn) {
			<-release
			c.Close()
		})
		started := time.Now()
		res := run(t, m, protocol.Target{Host: host, Port: ln.Port(), Anchor: true}, ``, 400*time.Millisecond)
		if res.Success || res.ErrorClass != protocol.ErrTimeout {
			t.Fatalf("class=%q (%s), want timeout", res.ErrorClass, res.ErrorDetail)
		}
		if elapsed := time.Since(started); elapsed > 3*time.Second {
			t.Errorf("run took %v with a 400 ms budget", elapsed)
		}
		if !positive(res.TLS.ConnectMs) || res.TLS.HandshakeMs != 0 {
			t.Errorf("detail = %+v", res.TLS)
		}
	})

	t.Run("connection refused", func(t *testing.T) {
		res := run(t, m, protocol.Target{Host: host, Port: modtest.ClosedPort(t), Anchor: true}, ``, 10*time.Second)
		if res.Success || res.ErrorClass != protocol.ErrConnRefused {
			t.Fatalf("class=%q (%s), want connection_refused", res.ErrorClass, res.ErrorDetail)
		}
	})

	t.Run("policy", func(t *testing.T) {
		ln := modtest.Listen(t, nil)
		for name, tc := range map[string]struct {
			target protocol.Target
			want   protocol.ErrorClass
		}{
			"private answer":        {protocol.Target{Host: "private.example.org", Port: 443}, protocol.ErrBlockedByPolicy},
			"metadata literal":      {protocol.Target{Host: "169.254.169.254", Port: 443}, protocol.ErrBlockedByPolicy},
			"port outside the list": {protocol.Target{Host: host, Port: ln.Port()}, protocol.ErrInvalidParams},
			"nxdomain":              {protocol.Target{Host: "missing.example.org", Port: 443}, protocol.ErrDNSNXDomain},
		} {
			res := run(t, m, tc.target, ``, 3*time.Second)
			if res.Success || res.ErrorClass != tc.want || res.TLS == nil {
				t.Errorf("%s: class=%q (%s), want %q", name, res.ErrorClass, res.ErrorDetail, tc.want)
			}
		}
		if n := ln.Accepted.Load(); n != 0 {
			t.Errorf("%d connections reached the listener", n)
		}
	})
}

func TestVersionName(t *testing.T) {
	for v, want := range map[uint16]string{
		stdtls.VersionTLS10: "TLS1.0", stdtls.VersionTLS11: "TLS1.1",
		stdtls.VersionTLS12: "TLS1.2", stdtls.VersionTLS13: "TLS1.3", 0x0300: "0x0300",
	} {
		if got := VersionName(v); got != want {
			t.Errorf("VersionName(%#x) = %q, want %q", v, got, want)
		}
	}
}
