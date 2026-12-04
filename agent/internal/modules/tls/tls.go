// Package tls implements the TLS handshake measurement. The handshake always
// completes without certificate verification and the chain is then verified
// by hand, so a server with an expired or mismatching certificate still
// yields a complete result that says exactly what is wrong.
package tls

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	stdtls "crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

func init() { measure.Register(Module{}) }

// DefaultPort is used when the target carries no port.
const DefaultPort = 443

// Module is the TLS handshake module.
type Module struct {
	// Roots replaces the system trust store. It is nil in the registered
	// module and only set by tests that run against a local CA.
	Roots *x509.CertPool
}

// Type implements measure.Module.
func (Module) Type() protocol.MeasurementType { return protocol.TypeTLS }

var versions = map[string]uint16{
	"":       stdtls.VersionTLS12,
	"TLS1.0": stdtls.VersionTLS10,
	"TLS1.1": stdtls.VersionTLS11,
	"TLS1.2": stdtls.VersionTLS12,
	"TLS1.3": stdtls.VersionTLS13,
}

// VersionName returns the protocol's name of a TLS version, e.g. "TLS1.3".
func VersionName(v uint16) string {
	switch v {
	case stdtls.VersionTLS10:
		return "TLS1.0"
	case stdtls.VersionTLS11:
		return "TLS1.1"
	case stdtls.VersionTLS12:
		return "TLS1.2"
	case stdtls.VersionTLS13:
		return "TLS1.3"
	}
	return fmt.Sprintf("0x%04x", v)
}

func port(t protocol.Target) int {
	if t.Port == 0 {
		return DefaultPort
	}
	return t.Port
}

func decode(target protocol.Target, raw json.RawMessage) (protocol.TLSParams, error) {
	var p protocol.TLSParams
	if err := measure.DecodeParams(raw, &p); err != nil {
		return p, err
	}
	if err := measure.CheckTarget(target); err != nil {
		return p, err
	}
	if !netguard.PortPlausible(protocol.TypeTLS, port(target), target.Anchor) {
		return p, fmt.Errorf("target: port %d is not on the tls port list", port(target))
	}
	if p.ServerName != "" {
		if _, err := netip.ParseAddr(p.ServerName); err != nil && !netguard.ValidHostname(p.ServerName) {
			return p, errors.New("params: server_name is not a hostname")
		}
	}
	if len(p.ALPN) > 8 {
		return p, errors.New("params: more than 8 alpn protocols")
	}
	for _, a := range p.ALPN {
		if len(a) == 0 || len(a) > 32 {
			return p, errors.New("params: alpn protocol length")
		}
		for i := 0; i < len(a); i++ {
			if a[i] <= 0x20 || a[i] >= 0x7f {
				return p, errors.New("params: alpn protocol is not printable ASCII")
			}
		}
	}
	if _, ok := versions[p.MinVersion]; !ok {
		return p, fmt.Errorf("params: min_version %q", p.MinVersion)
	}
	return p, nil
}

// Validate implements measure.Module.
func (Module) Validate(target protocol.Target, params json.RawMessage) error {
	_, err := decode(target, params)
	return err
}

// Cost implements measure.Module.
func (Module) Cost(protocol.Target, json.RawMessage) measure.Cost {
	return measure.Cost{Bytes: 8 << 10, Packets: 16}
}

// Available implements measure.Module.
func (Module) Available(context.Context, *measure.Env) (bool, string) { return true, "" }

// Run implements measure.Module.
func (m Module) Run(ctx context.Context, env *measure.Env, req measure.Request) protocol.Result {
	start := time.Now()
	detail := &protocol.TLSResult{Port: port(req.Target)}
	finish := func(r protocol.Result) protocol.Result {
		r.TLS = detail
		r.DurationMs = measure.Ms(time.Since(start))
		return r
	}
	p, err := decode(req.Target, req.Params)
	if err != nil {
		return finish(measure.Fail(protocol.ErrInvalidParams, measure.ErrorDetail(err)))
	}
	name := strings.TrimSuffix(strings.Trim(req.Target.Host, "[]"), ".")
	if p.ServerName != "" {
		name = strings.TrimSuffix(p.ServerName, ".")
	}
	detail.ServerName = name
	if err := env.Guard.CheckPort(protocol.TypeTLS, detail.Port, req.Target.Anchor); err != nil {
		return finish(measure.Fail(protocol.ErrBlockedByPolicy, measure.ErrorDetail(err)))
	}
	dst, failed := measure.ResolveTarget(ctx, env, req.Target)
	if failed != nil {
		return finish(*failed)
	}
	withAddr := func(r protocol.Result) protocol.Result {
		r.IPVersion = dst.IPVersion
		r.ResolvedIP = dst.Addr.String()
		return finish(r)
	}

	dialer := env.Guard.DialerFor(protocol.TypeTLS, req.Target.Anchor, 0)
	t0 := time.Now()
	raw, err := dialer.DialContext(ctx, dst.Network("tcp"), netip.AddrPortFrom(dst.Addr, uint16(detail.Port)).String())
	if err != nil {
		return withAddr(measure.Fail(measure.ClassifyDialError(ctx, env, dst.Addr, err), measure.ErrorDetail(err)))
	}
	detail.ConnectMs = measure.Ms(time.Since(t0))
	conn := measure.NewCountingConn(raw)
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	alpn := p.ALPN
	if len(alpn) == 0 {
		alpn = []string{"h2", "http/1.1"}
	}
	cfg := &stdtls.Config{
		NextProtos: alpn,
		MinVersion: versions[p.MinVersion],
		// Verification is done by verify below, after the handshake, so
		// that a bad certificate is measured instead of aborting the
		// handshake. Nothing is ever sent over this connection.
		InsecureSkipVerify: true,
	}
	if _, perr := netip.ParseAddr(name); perr != nil {
		cfg.ServerName = name // SNI carries names only, never IP literals
	}
	tc := stdtls.Client(conn, cfg)
	t1 := time.Now()
	err = tc.HandshakeContext(ctx)
	overheadSent, overheadRecv := measure.TCPOverheadBytes(dst.IPVersion)
	bytes := func(r protocol.Result) protocol.Result {
		r.BytesSent = conn.Sent() + overheadSent
		r.BytesReceived = conn.Received() + overheadRecv
		return withAddr(r)
	}
	if err != nil {
		class := measure.ClassifyNetError(err)
		if class == protocol.ErrNone {
			class = protocol.ErrTLSHandshake
		}
		return bytes(measure.Fail(class, measure.ErrorDetail(err)))
	}
	detail.HandshakeMs = measure.Ms(time.Since(t1))
	state := tc.ConnectionState()
	_ = tc.Close()

	now := time.Now()
	if env.Now != nil {
		now = env.Now()
	}
	class, problem := m.inspect(detail, state, name, now)
	if class != protocol.ErrNone {
		return bytes(measure.Fail(class, problem))
	}
	return bytes(protocol.Result{Success: true})
}

// inspect fills the certificate part of the result and verifies the chain
// and the hostname. It returns the error class of the first problem found,
// in the order expiry, chain, hostname.
func (m Module) inspect(d *protocol.TLSResult, state stdtls.ConnectionState, name string, now time.Time) (protocol.ErrorClass, string) {
	d.Version = VersionName(state.Version)
	d.CipherSuite = stdtls.CipherSuiteName(state.CipherSuite)
	d.ALPN = state.NegotiatedProtocol
	d.OCSPStapled = len(state.OCSPResponse) > 0
	d.ChainLength = len(state.PeerCertificates)
	if len(state.PeerCertificates) == 0 {
		return protocol.ErrTLSCertInvalid, "server sent no certificate"
	}
	leaf := state.PeerCertificates[0]
	d.NotBefore = leaf.NotBefore.UTC()
	d.NotAfter = leaf.NotAfter.UTC()
	d.DaysRemaining = int(leaf.NotAfter.Sub(now).Hours() / 24)
	d.Issuer = measure.Truncate(displayName(leaf.Issuer.CommonName, leaf.Issuer.Organization))
	d.Subject = measure.Truncate(displayName(leaf.Subject.CommonName, leaf.Subject.Organization))
	d.SANCount = len(leaf.DNSNames) + len(leaf.IPAddresses)
	sum := sha256.Sum256(leaf.Raw)
	d.LeafFingerprint = hex.EncodeToString(sum[:])
	d.KeyType = keyType(leaf)

	intermediates := x509.NewCertPool()
	for _, c := range state.PeerCertificates[1:] {
		intermediates.AddCert(c)
	}
	_, chainErr := leaf.Verify(x509.VerifyOptions{
		Roots:         m.Roots,
		Intermediates: intermediates,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	d.ChainValid = chainErr == nil
	hostErr := leaf.VerifyHostname(name)
	d.HostnameValid = hostErr == nil

	switch {
	case now.After(leaf.NotAfter):
		return protocol.ErrTLSCertExpired, "certificate expired on " + leaf.NotAfter.UTC().Format(time.DateOnly)
	case chainErr != nil:
		var inv x509.CertificateInvalidError
		if errors.As(chainErr, &inv) && inv.Reason == x509.Expired && !now.Before(leaf.NotBefore) {
			return protocol.ErrTLSCertExpired, "a certificate in the chain is expired"
		}
		return protocol.ErrTLSCertInvalid, measure.ErrorDetail(chainErr)
	case hostErr != nil:
		return protocol.ErrTLSHostname, "certificate is not valid for the server name"
	}
	return protocol.ErrNone, ""
}

func displayName(cn string, org []string) string {
	if cn != "" {
		return cn
	}
	return strings.Join(org, ", ")
}

func keyType(c *x509.Certificate) string {
	switch k := c.PublicKey.(type) {
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA-%d", k.N.BitLen())
	case *ecdsa.PublicKey:
		return "ECDSA-" + strings.ReplaceAll(k.Curve.Params().Name, "-", "")
	case ed25519.PublicKey:
		return "Ed25519"
	}
	return c.PublicKeyAlgorithm.String()
}
