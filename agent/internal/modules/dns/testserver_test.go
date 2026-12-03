package dns

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mdns "github.com/miekg/dns"
	quicgo "github.com/quic-go/quic-go"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
)

const testServerName = "dns.test.example"

// testPKI is a throwaway root with server certificates for the local
// servers.
type testPKI struct {
	pool    *x509.CertPool
	valid   tls.Certificate // 127.0.0.1, ::1, dns.test.example
	expired tls.Certificate
}

func newTestPKI(t *testing.T) *testPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "NetPulse test root"},
		NotBefore:             time.Now().Add(-48 * time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leaf := func(serial int64, notBefore, notAfter time.Time) tls.Certificate {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: testServerName},
			NotBefore:    notBefore,
			NotAfter:     notAfter,
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			DNSNames:     []string{testServerName},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return &testPKI{
		pool:    pool,
		valid:   leaf(2, time.Now().Add(-time.Hour), time.Now().Add(time.Hour)),
		expired: leaf(3, time.Now().Add(-48*time.Hour), time.Now().Add(-24*time.Hour)),
	}
}

// zone is the fake DNS data all local servers answer from.
type zone struct {
	queries atomic.Int64
	// lastDO, lastRD, lastNSID record what the most recent query asked for.
	lastDO, lastRD, lastNSID atomic.Bool
	lastName                 atomic.Value // string
}

func mustRR(t testing.TB, s string) mdns.RR {
	rr, err := mdns.NewRR(s)
	if err != nil {
		t.Fatalf("bad test record %q: %v", s, err)
	}
	return rr
}

// answer builds the response for q, or nil for "stay silent". network is
// "udp" for datagram transports.
func (z *zone) answer(t testing.TB, q *mdns.Msg, network string) *mdns.Msg {
	z.queries.Add(1)
	if len(q.Question) != 1 {
		return nil
	}
	question := q.Question[0]
	name := strings.ToLower(question.Name)
	z.lastName.Store(name)
	z.lastRD.Store(q.RecursionDesired)

	m := new(mdns.Msg)
	m.SetReply(q)
	m.RecursionAvailable = true

	do, wantNSID := false, false
	if opt := q.IsEdns0(); opt != nil {
		do = opt.Do()
		for _, o := range opt.Option {
			if o.Option() == mdns.EDNS0NSID {
				wantNSID = true
			}
		}
		ropt := &mdns.OPT{Hdr: mdns.RR_Header{Name: ".", Rrtype: mdns.TypeOPT}}
		ropt.SetUDPSize(1232)
		if do {
			ropt.SetDo()
		}
		if wantNSID {
			ropt.Option = append(ropt.Option, &mdns.EDNS0_NSID{Code: mdns.EDNS0NSID, Nsid: "6672613031"}) // "fra01"
		}
		if name == "bogus.example.org." {
			ropt.Option = append(ropt.Option, &mdns.EDNS0_EDE{InfoCode: mdns.ExtendedErrorCodeDNSBogus})
		}
		m.Extra = append(m.Extra, ropt)
	}
	z.lastDO.Store(do)
	z.lastNSID.Store(wantNSID)

	add := func(records ...string) {
		for _, r := range records {
			m.Answer = append(m.Answer, mustRR(t, r))
		}
	}
	rrsig := "RRSIG A 13 3 300 20300101000000 20200101000000 12345 example.org. c2lnbmF0dXJl"

	switch {
	case name == "slow.example.org.":
		return nil
	case name == "nx.example.org." || strings.HasSuffix(name, ".nx.example.org."):
		m.Rcode = mdns.RcodeNameError
		m.Ns = append(m.Ns, mustRR(t, "example.org. 60 IN SOA ns1.example.org. hostmaster.example.org. 1 7200 3600 1209600 60"))
	case name == "fail.example.org." || name == "bogus.example.org.":
		m.Rcode = mdns.RcodeServerFailure
	case name == "refused.example.org.":
		m.Rcode = mdns.RcodeRefused
	case name == "notimp.example.org.":
		m.Rcode = mdns.RcodeNotImplemented
	case name == "wrongid.example.org.":
		add(name + " 30 IN A 192.0.2.99")
	case name == "big.example.org.":
		if network == "udp" {
			m.Truncated = true
			return m
		}
		for i := 0; i < 20; i++ {
			add(name + ` 300 IN TXT "` + strings.Repeat(string(rune('a'+i)), 200) + `"`)
		}
	case name == "tcptrunc.example.org.":
		m.Truncated = true
	case name == "signed.example.org.":
		add(name+" 300 IN A 192.0.2.20", name+" 300 IN "+rrsig)
		if do {
			m.AuthenticatedData = true
		}
	case name == "authsigned.example.org.":
		m.Authoritative = true
		add(name + " 300 IN A 192.0.2.21")
		if do {
			add(name + " 300 IN " + rrsig)
		}
	case name == "ok.example.org." || strings.HasSuffix(name, ".rand.example.org."):
		switch question.Qtype {
		case mdns.TypeA:
			add(name+" 300 IN A 192.0.2.11", name+" 60 IN A 192.0.2.10")
		case mdns.TypeAAAA:
			add(name + " 120 IN AAAA 2001:DB8::1")
		case mdns.TypeMX:
			add(name+" 300 IN MX 20 MX2.Example.org.", name+" 300 IN MX 10 mx1.example.org.")
		case mdns.TypeNS:
			add(name+" 300 IN NS ns2.example.org.", name+" 300 IN NS NS1.example.org.")
		case mdns.TypeTXT:
			add(name+` 300 IN TXT "v=spf1 " "-all"`, name+` 300 IN TXT "`+strings.Repeat("x", 250)+`"`)
		case mdns.TypeSOA:
			add(name + " 300 IN SOA NS1.example.org. hostmaster.example.org. 2026120301 7200 3600 1209600 300")
		case mdns.TypeCAA:
			add(name + ` 300 IN CAA 0 issue "letsencrypt.org"`)
		case mdns.TypeHTTPS:
			add(name + ` 300 IN HTTPS 1 . alpn="h3,h2" ipv4hint=192.0.2.10`)
		case mdns.TypeSVCB:
			add(name + ` 300 IN SVCB 1 svc.example.org. port=8443`)
		case mdns.TypeDS:
			add(name + " 300 IN DS 12345 13 2 AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899")
		case mdns.TypeDNSKEY:
			add(name + " 300 IN DNSKEY 257 3 13 mdsswUyr3DPW132mOi8V9xESWE8jTo0dxCjjnopKl+GqJxpVXckHAeF+KkxLbxILfDLUT0rAK9iUzy1L53eKGQ==")
		case mdns.TypeCNAME:
			add(name + " 300 IN CNAME Target.example.org.")
		case mdns.TypePTR:
			add(name + " 300 IN PTR host.example.org.")
		}
	case name == "alias.example.org.":
		add(name+" 300 IN CNAME ok.example.org.", "ok.example.org. 30 IN A 192.0.2.10")
	case name == "8.8.8.8.in-addr.arpa.":
		add(name + " 300 IN PTR dns.google.")
	case name == ".":
		add(". 518400 IN NS a.root-servers.net.")
	default:
		// NODATA
	}
	return m
}

type dnsServers struct {
	zone *zone
	pki  *testPKI
	udp  int
	tcp  int // same port number as udp
	dot  int
	doh  int
	doq  int
}

// startServers runs UDP, TCP, DoT, DoH and DoQ servers on 127.0.0.1 with
// random ports. UDP and TCP share a port so that the TCP fallback after a
// truncated answer reaches the same server.
func startServers(t *testing.T) *dnsServers {
	t.Helper()
	s := &dnsServers{zone: &zone{}, pki: newTestPKI(t)}
	handler := mdns.HandlerFunc(func(w mdns.ResponseWriter, q *mdns.Msg) {
		network := w.RemoteAddr().Network()
		if q.Question[0].Name == "wrongid.example.org." && network == "udp" {
			// A forged answer first: same question, wrong ID.
			forged := new(mdns.Msg)
			forged.SetReply(q)
			forged.Id = q.Id + 1
			forged.Answer = append(forged.Answer, mustRR(t, "wrongid.example.org. 30 IN A 192.0.2.66"))
			_ = w.WriteMsg(forged)
		}
		if m := s.zone.answer(t, q, network); m != nil {
			_ = w.WriteMsg(m)
		}
	})

	// UDP and TCP on the same port.
	var pc net.PacketConn
	var ln net.Listener
	pc, ln = listenUDPAndTCP(t)
	s.udp = pc.LocalAddr().(*net.UDPAddr).Port
	s.tcp = s.udp
	startMiekg(t, &mdns.Server{PacketConn: pc, Handler: handler})
	startMiekg(t, &mdns.Server{Listener: ln, Handler: handler})

	// DNS over TLS.
	tlsLn, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{s.pki.valid}, NextProtos: []string{"dot"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.dot = tlsLn.Addr().(*net.TCPAddr).Port
	startMiekg(t, &mdns.Server{Listener: tlsLn, Handler: handler})

	// DNS over HTTPS.
	s.doh = startDoH(t, s.zone, s.pki.valid)
	// DNS over QUIC.
	s.doq = startDoQ(t, s.zone, s.pki.valid)
	return s
}

// listenUDPAndTCP binds a UDP and a TCP socket to the same loopback port.
// Windows reserves port ranges per protocol, so a port that is free for one
// may be refused for the other; the search alternates which one picks.
func listenUDPAndTCP(t *testing.T) (net.PacketConn, net.Listener) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 200; attempt++ {
		if attempt%2 == 0 {
			pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ln, err := net.Listen("tcp4", pc.LocalAddr().String())
			if err == nil {
				return pc, ln
			}
			lastErr = err
			pc.Close()
			continue
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		pc, err := net.ListenPacket("udp4", ln.Addr().String())
		if err == nil {
			return pc, ln
		}
		lastErr = err
		ln.Close()
	}
	t.Fatalf("no port free for both UDP and TCP: %v", lastErr)
	return nil, nil
}

func itoa(n int) string { return strconv.Itoa(n) }

func startMiekg(t *testing.T, srv *mdns.Server) {
	t.Helper()
	started := make(chan struct{})
	srv.NotifyStartedFunc = func() { close(started) }
	go func() { _ = srv.ActivateAndServe() }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("DNS test server did not start")
	}
	t.Cleanup(func() { _ = srv.Shutdown() })
}

func startDoH(t *testing.T, z *zone, cert tls.Certificate) int {
	t.Helper()
	mux := http.NewServeMux()
	serve := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != dohMIME {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 65535))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		q := new(mdns.Msg)
		if err := q.Unpack(body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		m := z.answer(t, q, "tcp")
		if m == nil {
			<-r.Context().Done()
			return
		}
		wire, err := m.Pack()
		if err != nil {
			http.Error(w, "pack", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", dohMIME)
		w.Header().Set("X-Proto", r.Proto)
		_, _ = w.Write(wire)
	}
	mux.HandleFunc("/dns-query", serve)
	mux.HandleFunc("/custom/resolve", serve)
	mux.HandleFunc("/html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html></html>"))
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://redirect.invalid/dns-query", http.StatusTemporaryRedirect)
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port
}

func startDoQ(t *testing.T, z *zone, cert tls.Certificate) int {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr := &quicgo.Transport{Conn: pc}
	ln, err := tr.Listen(&tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"doq"}}, &quicgo.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		_ = tr.Close()
		_ = pc.Close()
	})
	go func() {
		for {
			conn, err := ln.Accept(ctx)
			if err != nil {
				return
			}
			go func() {
				for {
					stream, err := conn.AcceptStream(ctx)
					if err != nil {
						return
					}
					go func() {
						defer stream.Close()
						var prefix [2]byte
						if _, err := io.ReadFull(stream, prefix[:]); err != nil {
							return
						}
						body := make([]byte, binary.BigEndian.Uint16(prefix[:]))
						if _, err := io.ReadFull(stream, body); err != nil {
							return
						}
						q := new(mdns.Msg)
						if err := q.Unpack(body); err != nil || q.Id != 0 {
							return
						}
						m := z.answer(t, q, "tcp")
						if m == nil {
							<-ctx.Done()
							return
						}
						wire, err := m.Pack()
						if err != nil {
							return
						}
						out := make([]byte, 2+len(wire))
						binary.BigEndian.PutUint16(out, uint16(len(wire)))
						copy(out[2:], wire)
						_, _ = stream.Write(out)
					}()
				}
			}()
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

// loopbackEnv returns an Env whose Guard exempts loopback.
func loopbackEnv() *measure.Env {
	return &measure.Env{
		Guard: netguard.New(netguard.Options{AllowPrivate: []netip.Prefix{
			netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
		}}),
		HasIPv4:   true,
		HasIPv6:   true,
		UserAgent: "NetPulse-Agent/test",
		Now:       time.Now,
	}
}

// strictEnv returns an Env with the unmodified address policy.
func strictEnv() *measure.Env {
	return &measure.Env{Guard: netguard.New(netguard.Options{}), HasIPv4: true, HasIPv6: true, Now: time.Now}
}
