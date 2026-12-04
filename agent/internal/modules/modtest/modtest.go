// Package modtest holds helpers for module tests: an Env whose Guard allows
// loopback and resolves test names from a table, and a throwaway CA. It is
// only imported from test files.
package modtest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
)

// UserAgent is the User-Agent of the test Env.
const UserAgent = "NetPulse-Agent/test (+https://example.org/about/measurements)"

// Loopback are the exemptions module tests run with, the equivalent of
// NETPULSE_ALLOW_PRIVATE_CIDRS=127.0.0.0/8,::1/128.
var Loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

// Lookup returns a resolver function that answers from a table. Unknown names
// do not exist.
func Lookup(names map[string][]string) netguard.LookupFunc {
	return func(_ context.Context, network, host string) ([]netip.Addr, error) {
		ans, ok := names[host]
		if !ok {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		var out []netip.Addr
		for _, s := range ans {
			a := netip.MustParseAddr(s)
			if (network == "ip4" && !a.Is4()) || (network == "ip6" && !a.Is6()) {
				continue
			}
			out = append(out, a)
		}
		return out, nil
	}
}

// Env returns an Env whose Guard exempts loopback, lets anchors use any port
// and resolves names from the table.
func Env(names map[string][]string) *measure.Env {
	return EnvWith(netguard.Options{AllowPrivate: Loopback, AllowLoopback: true, TestAnchorAnyPort: true, Lookup: Lookup(names)})
}

// StrictEnv returns an Env with the production policy (no exemptions) and a
// table resolver.
func StrictEnv(names map[string][]string) *measure.Env {
	return EnvWith(netguard.Options{Lookup: Lookup(names)})
}

// EnvWith returns an Env around a Guard with the given options.
func EnvWith(opts netguard.Options) *measure.Env {
	return &measure.Env{
		Guard:     netguard.New(opts),
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		UserAgent: UserAgent,
		Now:       time.Now,
	}
}

// Listener is a TCP listener on a random loopback port that counts accepted
// connections and hands each one to a handler.
type Listener struct {
	net.Listener
	Accepted atomic.Int32
}

// Listen starts a listener. handle may be nil: connections are then closed
// at once. The listener is closed when the test ends.
func Listen(t testing.TB, handle func(net.Conn)) *Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	l := &Listener{Listener: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			l.Accepted.Add(1)
			if handle == nil {
				c.Close()
				continue
			}
			go handle(c)
		}
	}()
	return l
}

// Port returns the listener's port.
func (l *Listener) Port() int { return l.Addr().(*net.TCPAddr).Port }

// ClosedPort returns a loopback port nothing listens on.
func ClosedPort(t testing.TB) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// CA is a throwaway certificate authority.
type CA struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
	Pool *x509.CertPool
}

// NewCA creates a CA valid from yesterday for a year.
func NewCA(t testing.TB) *CA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ca key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "NetPulse Test CA", Organization: []string{"NetPulse Tests"}},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("ca cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ca parse: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &CA{Cert: cert, Key: key, Pool: pool}
}

// CertOptions describes a leaf certificate.
type CertOptions struct {
	CommonName string
	DNSNames   []string
	IPs        []string
	NotBefore  time.Time // default: one hour ago
	NotAfter   time.Time // default: in 90 days
	RSA        bool      // RSA-2048 instead of ECDSA P-256
}

var serial atomic.Int64

// Issue signs a leaf certificate. The returned chain contains the leaf only;
// the CA is the trust anchor.
func (ca *CA) Issue(t testing.TB, o CertOptions) tls.Certificate {
	t.Helper()
	if o.NotBefore.IsZero() {
		o.NotBefore = time.Now().Add(-time.Hour)
	}
	if o.NotAfter.IsZero() {
		o.NotAfter = time.Now().Add(90 * 24 * time.Hour)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(100 + serial.Add(1)),
		Subject:      pkix.Name{CommonName: o.CommonName},
		NotBefore:    o.NotBefore,
		NotAfter:     o.NotAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     o.DNSNames,
	}
	for _, ip := range o.IPs {
		tmpl.IPAddresses = append(tmpl.IPAddresses, net.ParseIP(ip))
	}
	var (
		priv any
		pub  any
	)
	if o.RSA {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("leaf key: %v", err)
		}
		priv, pub = k, &k.PublicKey
	} else {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("leaf key: %v", err)
		}
		priv, pub = k, &k.PublicKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, pub, ca.Key)
	if err != nil {
		t.Fatalf("leaf cert: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("leaf parse: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}
}
