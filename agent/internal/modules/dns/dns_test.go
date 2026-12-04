package dns

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	mdns "github.com/miekg/dns"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/protocol"
)

func params(t testing.TB, p protocol.DNSParams) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func localTarget(port int) protocol.Target {
	return protocol.Target{ID: "t1", Host: "127.0.0.1", Port: port, Category: "dns_resolver", Anchor: true}
}

func run(t *testing.T, m *Module, env *measure.Env, target protocol.Target, p protocol.DNSParams, timeout time.Duration) protocol.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res := m.Run(ctx, env, measure.Request{Target: target, Params: params(t, p), Timeout: timeout})
	if res.DNS == nil {
		t.Fatal("result without DNS detail")
	}
	if len(res.ErrorDetail) > 200 {
		t.Fatalf("error detail has %d characters", len(res.ErrorDetail))
	}
	if res.Success != (res.ErrorClass == protocol.ErrNone) {
		t.Fatalf("success=%v with error class %q", res.Success, res.ErrorClass)
	}
	if res.DurationMs < 0 {
		t.Fatalf("duration %v", res.DurationMs)
	}
	return res
}

func (s *dnsServers) port(transport string) int {
	switch transport {
	case transportTCP:
		return s.tcp
	case transportDoT:
		return s.dot
	case transportDoH:
		return s.doh
	case transportDoQ:
		return s.doq
	}
	return s.udp
}

var allTransports = []string{transportUDP, transportTCP, transportDoT, transportDoH, transportDoQ}

func TestQueryAllTransports(t *testing.T) {
	s := startServers(t)
	m := &Module{rootCAs: s.pki.Pool}
	env := loopbackEnv()
	for _, transport := range allTransports {
		t.Run(transport, func(t *testing.T) {
			res := run(t, m, env, localTarget(s.port(transport)), protocol.DNSParams{
				Transport: transport, QName: "OK.example.org", QType: "A",
			}, 5*time.Second)
			if !res.Success {
				t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
			}
			d := res.DNS
			if d.Transport != transport || d.QName != "ok.example.org." || d.QType != "A" || d.RCode != "NOERROR" {
				t.Errorf("detail %+v", d)
			}
			if !slices.Equal(d.Answers, []string{"192.0.2.10", "192.0.2.11"}) || d.AnswerCount != 2 {
				t.Errorf("answers %v count %d", d.Answers, d.AnswerCount)
			}
			if d.MinTTL != 60 {
				t.Errorf("min ttl %d", d.MinTTL)
			}
			if d.ResponseSz < 12 || d.ResolveMs < 0 {
				t.Errorf("size %d resolve %v", d.ResponseSz, d.ResolveMs)
			}
			if d.Truncated || d.TCPFallback || d.ExpectedMatch != nil || d.DNSSECOK != nil || d.NSID != "" {
				t.Errorf("unexpected flags %+v", d)
			}
			if res.IPVersion != 4 || res.ResolvedIP != "127.0.0.1" {
				t.Errorf("ip version %d resolved %q", res.IPVersion, res.ResolvedIP)
			}
			if res.BytesSent <= 0 || res.BytesReceived <= 0 {
				t.Errorf("bytes sent %d received %d", res.BytesSent, res.BytesReceived)
			}
			wantServer := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(s.port(transport))).String()
			if d.Server != wantServer {
				t.Errorf("server %q, want %q", d.Server, wantServer)
			}
			if !s.zone.lastRD.Load() {
				t.Error("RD not set by default")
			}
		})
	}
}

func TestRCodes(t *testing.T) {
	s := startServers(t)
	m := &Module{rootCAs: s.pki.Pool}
	env := loopbackEnv()
	cases := []struct {
		name      string
		qname     string
		expect    string
		wantRCode string
		wantClass protocol.ErrorClass
		wantMatch *bool
	}{
		{"noerror", "ok.example.org", "", "NOERROR", protocol.ErrNone, nil},
		{"nodata is a success", "nodata.example.org", "", "NOERROR", protocol.ErrNone, nil},
		{"nxdomain", "nx.example.org", "", "NXDOMAIN", protocol.ErrDNSNXDomain, nil},
		{"nxdomain expected", "nx.example.org", "nxdomain", "NXDOMAIN", protocol.ErrNone, ptr(true)},
		{"noerror where nxdomain expected", "ok.example.org", "NXDOMAIN", "NOERROR", protocol.ErrDNSOther, ptr(false)},
		{"servfail", "fail.example.org", "", "SERVFAIL", protocol.ErrDNSServFail, nil},
		{"servfail with dnssec ede", "bogus.example.org", "", "SERVFAIL", protocol.ErrDNSSECBogus, nil},
		{"refused", "refused.example.org", "", "REFUSED", protocol.ErrDNSRefused, nil},
		{"notimp", "notimp.example.org", "", "NOTIMP", protocol.ErrDNSOther, nil},
	}
	for _, transport := range allTransports {
		for _, tc := range cases {
			t.Run(transport+"/"+tc.name, func(t *testing.T) {
				res := run(t, m, env, localTarget(s.port(transport)), protocol.DNSParams{
					Transport: transport, QName: tc.qname, ExpectRCode: tc.expect,
				}, 5*time.Second)
				if res.ErrorClass != tc.wantClass {
					t.Fatalf("class %q (%s), want %q", res.ErrorClass, res.ErrorDetail, tc.wantClass)
				}
				if res.DNS.RCode != tc.wantRCode {
					t.Errorf("rcode %q, want %q", res.DNS.RCode, tc.wantRCode)
				}
				switch {
				case tc.wantMatch == nil && res.DNS.ExpectedMatch != nil:
					t.Errorf("expected_match set without expectation")
				case tc.wantMatch != nil && (res.DNS.ExpectedMatch == nil || *res.DNS.ExpectedMatch != *tc.wantMatch):
					t.Errorf("expected_match %v, want %v", res.DNS.ExpectedMatch, *tc.wantMatch)
				}
			})
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestTimeout(t *testing.T) {
	s := startServers(t)
	m := &Module{rootCAs: s.pki.Pool}
	env := loopbackEnv()
	for _, transport := range allTransports {
		t.Run(transport, func(t *testing.T) {
			start := time.Now()
			res := run(t, m, env, localTarget(s.port(transport)), protocol.DNSParams{
				Transport: transport, QName: "slow.example.org",
			}, 700*time.Millisecond)
			if res.ErrorClass != protocol.ErrDNSTimeout {
				t.Fatalf("class %q (%s), want dns_timeout", res.ErrorClass, res.ErrorDetail)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Errorf("deadline not honored: %v", elapsed)
			}
			if res.BytesSent == 0 {
				t.Error("no bytes accounted for a query that was sent")
			}
		})
	}
}

func TestCancelledContext(t *testing.T) {
	s := startServers(t)
	m := &Module{rootCAs: s.pki.Pool}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	start := time.Now()
	res := m.Run(ctx, loopbackEnv(), measure.Request{
		Target: localTarget(s.udp), Params: params(t, protocol.DNSParams{QName: "slow.example.org"}), Timeout: 30 * time.Second,
	})
	if res.Success || time.Since(start) > 3*time.Second {
		t.Fatalf("cancel not honored: success=%v after %v", res.Success, time.Since(start))
	}
}

func TestTruncationAndTCPFallback(t *testing.T) {
	s := startServers(t)
	m := &Module{rootCAs: s.pki.Pool}
	env := loopbackEnv()

	res := run(t, m, env, localTarget(s.udp), protocol.DNSParams{QName: "big.example.org", QType: "TXT"}, 5*time.Second)
	if !res.Success {
		t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
	}
	d := res.DNS
	if !d.Truncated || !d.TCPFallback {
		t.Errorf("truncated=%v tcp_fallback=%v, want both", d.Truncated, d.TCPFallback)
	}
	if d.AnswerCount != 20 || len(d.Answers) != maxAnswers {
		t.Errorf("answer count %d, listed %d", d.AnswerCount, len(d.Answers))
	}
	if !slices.IsSorted(d.Answers) {
		t.Error("answers not sorted")
	}
	for _, a := range d.Answers {
		if len(a) > maxAnswerLen || !strings.HasSuffix(a, "...") {
			t.Errorf("long TXT not truncated: %d characters", len(a))
		}
	}
	if d.ResponseSz < 4000 {
		t.Errorf("response size %d is not the TCP answer", d.ResponseSz)
	}

	// The same name over TCP directly: no truncation, no fallback.
	res = run(t, m, env, localTarget(s.tcp), protocol.DNSParams{Transport: "tcp", QName: "big.example.org", QType: "TXT"}, 5*time.Second)
	if !res.Success || res.DNS.Truncated || res.DNS.TCPFallback {
		t.Errorf("tcp: success=%v truncated=%v fallback=%v", res.Success, res.DNS.Truncated, res.DNS.TCPFallback)
	}

	// TC on a stream transport is reported, there is nothing to fall back to.
	res = run(t, m, env, localTarget(s.tcp), protocol.DNSParams{Transport: "tcp", QName: "tcptrunc.example.org"}, 5*time.Second)
	if !res.Success || !res.DNS.Truncated || res.DNS.TCPFallback {
		t.Errorf("tcp truncated: success=%v truncated=%v fallback=%v", res.Success, res.DNS.Truncated, res.DNS.TCPFallback)
	}
}

func TestTruncationFallbackFails(t *testing.T) {
	// UDP server only: the TCP retry finds a closed port.
	z := &zone{}
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	startMiekg(t, &mdns.Server{PacketConn: pc, Handler: mdns.HandlerFunc(func(w mdns.ResponseWriter, q *mdns.Msg) {
		if m := z.answer(t, q, "udp"); m != nil {
			_ = w.WriteMsg(m)
		}
	})})
	port := pc.LocalAddr().(*net.UDPAddr).Port
	if ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", itoa(port))); err == nil {
		ln.Close() // make sure nothing else listens there
	}
	res := run(t, &Module{}, loopbackEnv(), localTarget(port), protocol.DNSParams{QName: "big.example.org", QType: "TXT"}, 5*time.Second)
	if res.ErrorClass != protocol.ErrConnRefused {
		t.Fatalf("class %q (%s), want connection_refused", res.ErrorClass, res.ErrorDetail)
	}
	if !res.DNS.Truncated || !res.DNS.TCPFallback {
		t.Errorf("truncated=%v fallback=%v, want both reported", res.DNS.Truncated, res.DNS.TCPFallback)
	}
}

func TestForgedResponseIgnored(t *testing.T) {
	s := startServers(t)
	res := run(t, &Module{}, loopbackEnv(), localTarget(s.udp), protocol.DNSParams{QName: "wrongid.example.org"}, 5*time.Second)
	if !res.Success {
		t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
	}
	if !slices.Equal(res.DNS.Answers, []string{"192.0.2.99"}) {
		t.Errorf("answers %v: the forged response was used", res.DNS.Answers)
	}
}

func TestNSID(t *testing.T) {
	s := startServers(t)
	m := &Module{rootCAs: s.pki.Pool}
	env := loopbackEnv()
	for _, transport := range allTransports {
		t.Run(transport, func(t *testing.T) {
			res := run(t, m, env, localTarget(s.port(transport)), protocol.DNSParams{Transport: transport, QName: "ok.example.org", NSID: true}, 5*time.Second)
			if !res.Success || res.DNS.NSID != "fra01" {
				t.Fatalf("nsid %q (%s %s)", res.DNS.NSID, res.ErrorClass, res.ErrorDetail)
			}
			if !s.zone.lastNSID.Load() {
				t.Error("query carried no NSID option")
			}
			res = run(t, m, env, localTarget(s.port(transport)), protocol.DNSParams{Transport: transport, QName: "ok.example.org"}, 5*time.Second)
			if res.DNS.NSID != "" || s.zone.lastNSID.Load() {
				t.Error("NSID requested or reported without the parameter")
			}
		})
	}
}

func TestDNSSEC(t *testing.T) {
	s := startServers(t)
	env := loopbackEnv()
	cases := []struct {
		name      string
		p         protocol.DNSParams
		wantDO    bool
		wantAD    bool
		wantOK    *bool
		wantCount int
	}{
		{"validating resolver sets AD", protocol.DNSParams{QName: "signed.example.org", DNSSEC: true}, true, true, ptr(true), 1},
		{"resolver without AD", protocol.DNSParams{QName: "ok.example.org", DNSSEC: true}, true, false, ptr(false), 2},
		{"no DO without the parameter", protocol.DNSParams{QName: "signed.example.org"}, false, false, nil, 1},
		{"authoritative returns RRSIG", protocol.DNSParams{QName: "authsigned.example.org", DNSSEC: true, Recursive: ptr(false)}, true, false, ptr(true), 1},
		{"authoritative without RRSIG", protocol.DNSParams{QName: "ok.example.org", DNSSEC: true, Recursive: ptr(false)}, true, false, ptr(false), 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := run(t, &Module{}, env, localTarget(s.udp), tc.p, 5*time.Second)
			if !res.Success {
				t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
			}
			if s.zone.lastDO.Load() != tc.wantDO {
				t.Errorf("DO bit sent = %v, want %v", s.zone.lastDO.Load(), tc.wantDO)
			}
			if res.DNS.AD != tc.wantAD {
				t.Errorf("AD %v, want %v", res.DNS.AD, tc.wantAD)
			}
			switch {
			case tc.wantOK == nil && res.DNS.DNSSECOK != nil:
				t.Error("dnssec_ok set without the parameter")
			case tc.wantOK != nil && (res.DNS.DNSSECOK == nil || *res.DNS.DNSSECOK != *tc.wantOK):
				t.Errorf("dnssec_ok %v, want %v", res.DNS.DNSSECOK, *tc.wantOK)
			}
			if res.DNS.AnswerCount != tc.wantCount {
				t.Errorf("answer count %d, want %d (RRSIGs are not counted)", res.DNS.AnswerCount, tc.wantCount)
			}
			if tc.p.Recursive != nil && s.zone.lastRD.Load() {
				t.Error("RD set although recursive=false")
			}
		})
	}
}

func TestExpectations(t *testing.T) {
	s := startServers(t)
	env := loopbackEnv()
	cases := []struct {
		name      string
		p         protocol.DNSParams
		wantMatch bool
	}{
		{"exact set", protocol.DNSParams{QName: "ok.example.org", ExpectAnswers: []string{"192.0.2.10", "192.0.2.11"}}, true},
		{"answers are a subset of a pool", protocol.DNSParams{QName: "ok.example.org", ExpectAnswers: []string{"192.0.2.10", "192.0.2.11", "192.0.2.12"}}, true},
		{"different answer", protocol.DNSParams{QName: "ok.example.org", ExpectAnswers: []string{"192.0.2.10"}}, false},
		{"rcode and answers", protocol.DNSParams{QName: "ok.example.org", ExpectRCode: "NOERROR", ExpectAnswers: []string{"192.0.2.10", "192.0.2.11"}}, true},
		{"no answer at all", protocol.DNSParams{QName: "nodata.example.org", ExpectAnswers: []string{"192.0.2.10"}}, false},
		{"aaaa normalized", protocol.DNSParams{QName: "ok.example.org", QType: "AAAA", ExpectAnswers: []string{"2001:0db8:0000::1"}}, true},
		{"mx normalized", protocol.DNSParams{QName: "ok.example.org", QType: "MX", ExpectAnswers: []string{"10 MX1.example.org", "20 mx2.example.org."}}, true},
		{"cname chain is not an answer of the type", protocol.DNSParams{QName: "alias.example.org", ExpectAnswers: []string{"192.0.2.10"}}, true},
		{"txt", protocol.DNSParams{QName: "ok.example.org", QType: "CAA", ExpectAnswers: []string{`0 issue "letsencrypt.org"`}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := run(t, &Module{}, env, localTarget(s.udp), tc.p, 5*time.Second)
			// A mismatch is never a failure by itself.
			if !res.Success {
				t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
			}
			if res.DNS.ExpectedMatch == nil || *res.DNS.ExpectedMatch != tc.wantMatch {
				t.Errorf("expected_match %v, want %v (answers %v)", res.DNS.ExpectedMatch, tc.wantMatch, res.DNS.Answers)
			}
		})
	}
}

func TestRecordTypes(t *testing.T) {
	s := startServers(t)
	env := loopbackEnv()
	cases := []struct {
		qname, qtype string
		want         []string
	}{
		{"ok.example.org", "AAAA", []string{"2001:db8::1"}},
		{"ok.example.org", "CNAME", []string{"target.example.org."}},
		{"ok.example.org", "MX", []string{"10 mx1.example.org.", "20 mx2.example.org."}},
		{"ok.example.org", "NS", []string{"ns1.example.org.", "ns2.example.org."}},
		{"ok.example.org", "TXT", []string{"v=spf1 -all", strings.Repeat("x", maxAnswerLen-3) + "..."}},
		{"ok.example.org", "SOA", []string{"ns1.example.org. hostmaster.example.org. 2026120301 7200 3600 1209600 300"}},
		{"ok.example.org", "CAA", []string{`0 issue "letsencrypt.org"`}},
		{"ok.example.org", "HTTPS", []string{`1 . alpn="h3,h2" ipv4hint="192.0.2.10"`}},
		{"ok.example.org", "SVCB", []string{`1 svc.example.org. port="8443"`}},
		{"ok.example.org", "DS", []string{"12345 13 2 aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899"}},
		{"ok.example.org", "PTR", []string{"host.example.org."}},
		{"8.8.8.8.in-addr.arpa", "PTR", []string{"dns.google."}},
		{"alias.example.org", "A", []string{"192.0.2.10", "cname:ok.example.org."}},
		{".", "NS", []string{"a.root-servers.net."}},
	}
	for _, tc := range cases {
		t.Run(tc.qtype+" "+tc.qname, func(t *testing.T) {
			res := run(t, &Module{}, env, localTarget(s.udp), protocol.DNSParams{QName: tc.qname, QType: tc.qtype}, 5*time.Second)
			if !res.Success {
				t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
			}
			if !slices.Equal(res.DNS.Answers, tc.want) {
				t.Errorf("answers %q, want %q", res.DNS.Answers, tc.want)
			}
		})
	}
	t.Run("DNSKEY", func(t *testing.T) {
		res := run(t, &Module{}, env, localTarget(s.udp), protocol.DNSParams{QName: "ok.example.org", QType: "dnskey"}, 5*time.Second)
		if !res.Success || len(res.DNS.Answers) != 1 || !strings.HasPrefix(res.DNS.Answers[0], "257 3 13 keytag=") {
			t.Errorf("answers %q (%s)", res.DNS.Answers, res.ErrorDetail)
		}
	})
}

func TestRandomPrefix(t *testing.T) {
	s := startServers(t)
	env := loopbackEnv()
	env.DNSReferenceZones = []string{"rand.example.org", "nx.example.org"}
	seen := map[string]bool{}
	for range 3 {
		res := run(t, &Module{}, env, localTarget(s.udp), protocol.DNSParams{QName: "rand.example.org", RandomPrefix: true}, 5*time.Second)
		if !res.Success {
			t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
		}
		name := res.DNS.QName
		label, rest, _ := strings.Cut(name, ".")
		if rest != "rand.example.org." || len(label) != randomLabelLen {
			t.Fatalf("qname %q", name)
		}
		if got := s.zone.lastName.Load().(string); got != name {
			t.Errorf("server saw %q, result says %q", got, name)
		}
		seen[label] = true
	}
	if len(seen) != 3 {
		t.Errorf("random labels repeat: %v", seen)
	}
	res := run(t, &Module{}, env, localTarget(s.udp), protocol.DNSParams{QName: "nx.example.org", RandomPrefix: true, ExpectRCode: "NXDOMAIN"}, 5*time.Second)
	if !res.Success || res.DNS.RCode != "NXDOMAIN" {
		t.Errorf("random name below a missing zone: %s %s", res.ErrorClass, res.DNS.RCode)
	}
}

// TestRandomPrefixOutsideReferenceZones: a random label makes the resolver
// ask the zone's name servers every time. The plan cannot widen that to
// other zones, an anchor as target does not either: only the zones the
// operator configured count.
func TestRandomPrefixOutsideReferenceZones(t *testing.T) {
	s := startServers(t)
	cases := []struct {
		name  string
		zones []string
		qname string
	}{
		{"no zones configured", nil, "rand.example.org"},
		{"another zone", []string{"ref.example.net"}, "rand.example.org"},
		{"look-alike", []string{"and.example.org"}, "rand.example.org"},
		{"parent of the zone", []string{"rand.example.org"}, "example.org"},
		{"root", []string{"rand.example.org"}, "."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := loopbackEnv()
			env.DNSReferenceZones = tc.zones
			before := s.zone.queries.Load()
			target := localTarget(s.udp) // an anchor
			res := run(t, &Module{}, env, target, protocol.DNSParams{QName: tc.qname, RandomPrefix: true}, 2*time.Second)
			if res.ErrorClass != protocol.ErrBlockedByPolicy || s.zone.queries.Load() != before {
				t.Fatalf("class %q (%s), queries sent %d", res.ErrorClass, res.ErrorDetail, s.zone.queries.Load()-before)
			}
		})
	}
	// The same query without the random label is fine.
	if res := run(t, &Module{}, loopbackEnv(), localTarget(s.udp), protocol.DNSParams{QName: "rand.example.org"}, 2*time.Second); !res.Success {
		t.Fatalf("plain query: %s %s", res.ErrorClass, res.ErrorDetail)
	}
}

func TestEncryptedTransportVerification(t *testing.T) {
	s := startServers(t)
	env := loopbackEnv()
	trusted := &Module{rootCAs: s.pki.Pool}
	for _, transport := range []string{transportDoT, transportDoH, transportDoQ} {
		t.Run(transport, func(t *testing.T) {
			target := localTarget(s.port(transport))
			// IP target, certificate has the IP as SAN.
			if res := run(t, trusted, env, target, protocol.DNSParams{Transport: transport, QName: "ok.example.org"}, 5*time.Second); !res.Success {
				t.Errorf("ip san: %s %s", res.ErrorClass, res.ErrorDetail)
			}
			// IP target with the name to verify.
			if res := run(t, trusted, env, target, protocol.DNSParams{Transport: transport, QName: "ok.example.org", TLSServerName: testServerName}, 5*time.Second); !res.Success {
				t.Errorf("server name: %s %s", res.ErrorClass, res.ErrorDetail)
			}
			before := s.zone.queries.Load()
			res := run(t, trusted, env, target, protocol.DNSParams{Transport: transport, QName: "ok.example.org", TLSServerName: "other.example.net"}, 5*time.Second)
			if res.ErrorClass != protocol.ErrTLSHostname {
				t.Errorf("wrong name: class %q (%s), want tls_hostname_mismatch", res.ErrorClass, res.ErrorDetail)
			}
			// Unknown root: the system store does not know the test CA.
			res = run(t, &Module{}, env, target, protocol.DNSParams{Transport: transport, QName: "ok.example.org"}, 5*time.Second)
			if res.ErrorClass != protocol.ErrTLSCertInvalid {
				t.Errorf("unknown root: class %q (%s), want tls_cert_invalid", res.ErrorClass, res.ErrorDetail)
			}
			if after := s.zone.queries.Load(); after != before {
				t.Errorf("%d queries reached the server over an unverified channel", after-before)
			}
		})
	}
}

func TestExpiredCertificate(t *testing.T) {
	pki := newTestPKI(t)
	z := &zone{}
	port := startDoH(t, z, pki.Expired)
	res := run(t, &Module{rootCAs: pki.Pool}, loopbackEnv(), localTarget(port), protocol.DNSParams{Transport: "doh", QName: "ok.example.org"}, 5*time.Second)
	if res.ErrorClass != protocol.ErrTLSCertExpired {
		t.Fatalf("class %q (%s), want tls_cert_expired", res.ErrorClass, res.ErrorDetail)
	}
	if z.queries.Load() != 0 {
		t.Error("query sent despite the expired certificate")
	}
}

func TestDoH(t *testing.T) {
	s := startServers(t)
	m := &Module{rootCAs: s.pki.Pool}
	env := loopbackEnv()
	target := localTarget(s.doh)

	res := run(t, m, env, target, protocol.DNSParams{Transport: "doh", QName: "ok.example.org", DoHPath: "/custom/resolve"}, 5*time.Second)
	if !res.Success {
		t.Errorf("custom path: %s %s", res.ErrorClass, res.ErrorDetail)
	}
	res = run(t, m, env, target, protocol.DNSParams{Transport: "doh", QName: "ok.example.org", DoHPath: "/missing"}, 5*time.Second)
	if res.ErrorClass != protocol.ErrHTTPStatus || !strings.Contains(res.ErrorDetail, "404") {
		t.Errorf("missing path: class %q (%s), want http_status", res.ErrorClass, res.ErrorDetail)
	}
	res = run(t, m, env, target, protocol.DNSParams{Transport: "doh", QName: "ok.example.org", DoHPath: "/html"}, 5*time.Second)
	if res.ErrorClass != protocol.ErrHTTPProtocol {
		t.Errorf("html answer: class %q (%s), want http_protocol", res.ErrorClass, res.ErrorDetail)
	}
	// A redirect is not followed: the status is the result.
	res = run(t, m, env, target, protocol.DNSParams{Transport: "doh", QName: "ok.example.org", DoHPath: "/redirect"}, 5*time.Second)
	if res.ErrorClass != protocol.ErrHTTPStatus || !strings.Contains(res.ErrorDetail, "307") {
		t.Errorf("redirect: class %q (%s), want http_status 307", res.ErrorClass, res.ErrorDetail)
	}
	// With a server name the URL host is the name, the connection still
	// goes to the target address.
	res = run(t, m, env, target, protocol.DNSParams{Transport: "doh", QName: "ok.example.org", TLSServerName: testServerName}, 5*time.Second)
	if !res.Success || !strings.HasPrefix(res.DNS.Server, testServerName+":") {
		t.Errorf("server name: success=%v server=%q (%s)", res.Success, res.DNS.Server, res.ErrorDetail)
	}
}

func TestConnectionRefused(t *testing.T) {
	// A port nothing listens on.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	for _, transport := range []string{transportTCP, transportDoT, transportDoH} {
		t.Run(transport, func(t *testing.T) {
			res := run(t, &Module{}, loopbackEnv(), localTarget(port), protocol.DNSParams{Transport: transport, QName: "ok.example.org"}, 5*time.Second)
			if res.ErrorClass != protocol.ErrConnRefused {
				t.Fatalf("class %q (%s), want connection_refused", res.ErrorClass, res.ErrorDetail)
			}
		})
	}
	for _, transport := range []string{transportUDP, transportDoQ} {
		t.Run(transport, func(t *testing.T) {
			// ICMP port unreachable normally arrives at once; where the OS
			// does not deliver it, the run ends as a timeout.
			res := run(t, &Module{}, loopbackEnv(), localTarget(port), protocol.DNSParams{Transport: transport, QName: "ok.example.org"}, time.Second)
			if res.ErrorClass != protocol.ErrConnRefused && res.ErrorClass != protocol.ErrDNSTimeout {
				t.Fatalf("class %q (%s), want connection_refused or dns_timeout", res.ErrorClass, res.ErrorDetail)
			}
		})
	}
}

func TestBlockedDestinations(t *testing.T) {
	s := startServers(t)
	m := &Module{rootCAs: s.pki.Pool}
	cases := []struct {
		name   string
		env    *measure.Env
		target protocol.Target
	}{
		{"loopback without exemption", strictEnv(), protocol.Target{Host: "127.0.0.1", Port: s.udp, Anchor: true}},
		{"rfc1918", strictEnv(), protocol.Target{Host: "10.0.0.53", Port: 53}},
		{"rfc1918 192.168", strictEnv(), protocol.Target{Host: "192.168.1.1", Port: 53}},
		{"cgnat", strictEnv(), protocol.Target{Host: "100.64.0.1", Port: 53}},
		{"link local metadata", strictEnv(), protocol.Target{Host: "169.254.169.254", Port: 53}},
		{"ula", strictEnv(), protocol.Target{Host: "fd00::53", Port: 53}},
		{"ipv4 mapped loopback", strictEnv(), protocol.Target{Host: "::ffff:127.0.0.1", Port: s.udp, Anchor: true}},
		{"private name", strictEnv(), protocol.Target{Host: "resolver.internal", Port: 53}},
		{"localhost", loopbackEnv(), protocol.Target{Host: "localhost", Port: s.udp, Anchor: true}},
	}
	for _, tc := range cases {
		for _, transport := range allTransports {
			t.Run(tc.name+"/"+transport, func(t *testing.T) {
				target := tc.target
				if !target.Anchor {
					target.Port = defaultPorts[transport]
				} else {
					target.Port = s.port(transport)
				}
				before := s.zone.queries.Load()
				res := run(t, m, tc.env, target, protocol.DNSParams{Transport: transport, QName: "ok.example.org"}, 2*time.Second)
				if res.ErrorClass != protocol.ErrBlockedByPolicy {
					t.Fatalf("class %q (%s), want blocked_by_policy", res.ErrorClass, res.ErrorDetail)
				}
				if res.BytesSent != 0 || res.BytesReceived != 0 {
					t.Errorf("bytes sent %d received %d for a blocked destination", res.BytesSent, res.BytesReceived)
				}
				if after := s.zone.queries.Load(); after != before {
					t.Error("a query reached the server")
				}
			})
		}
	}

	t.Run("dynamic blocklist wins over the exemption", func(t *testing.T) {
		env := loopbackEnv()
		env.Guard.SetBlocklist([]string{"127.0.0.1"})
		before := s.zone.queries.Load()
		res := run(t, m, env, localTarget(s.udp), protocol.DNSParams{QName: "ok.example.org"}, 2*time.Second)
		if res.ErrorClass != protocol.ErrBlockedByPolicy || s.zone.queries.Load() != before {
			t.Fatalf("class %q, queries sent %d", res.ErrorClass, s.zone.queries.Load()-before)
		}
	})

	// The resolver is allowed, the name it is asked for is not: it would
	// query the name servers of whoever opted out. Neither the exact name nor
	// a name below a blocked suffix is sent, with or without random prefix.
	t.Run("blocked query name", func(t *testing.T) {
		env := loopbackEnv()
		env.Guard.SetBlocklist([]string{"exact.example.org", ".optout.example.org"})
		for _, p := range []protocol.DNSParams{
			{QName: "exact.example.org."},
			{QName: "optout.example.org"},
			{QName: "www.OptOut.example.org"},
			{QName: "optout.example.org", RandomPrefix: true},
		} {
			before := s.zone.queries.Load()
			res := run(t, m, env, localTarget(s.udp), p, 2*time.Second)
			if res.ErrorClass != protocol.ErrBlockedByPolicy || s.zone.queries.Load() != before {
				t.Errorf("%+v: class %q (%s), queries sent %d", p, res.ErrorClass, res.ErrorDetail, s.zone.queries.Load()-before)
			}
		}
		if res := run(t, m, env, localTarget(s.udp), protocol.DNSParams{QName: "ok.example.org"}, 2*time.Second); !res.Success {
			t.Errorf("unblocked name: %s %s", res.ErrorClass, res.ErrorDetail)
		}
	})

	t.Run("port outside the list at run time", func(t *testing.T) {
		before := s.zone.queries.Load()
		res := run(t, m, loopbackEnv(), protocol.Target{Host: "127.0.0.1", Port: s.udp}, protocol.DNSParams{QName: "ok.example.org"}, 2*time.Second)
		if res.ErrorClass != protocol.ErrInvalidParams || s.zone.queries.Load() != before {
			t.Fatalf("class %q (%s), queries sent %d", res.ErrorClass, res.ErrorDetail, s.zone.queries.Load()-before)
		}
	})
}

func TestAddressFamily(t *testing.T) {
	s := startServers(t)
	env := loopbackEnv()

	res := run(t, &Module{}, env, protocol.Target{Host: "127.0.0.1", Port: s.udp, Anchor: true, IPVersion: 6}, protocol.DNSParams{QName: "ok.example.org"}, 2*time.Second)
	if res.ErrorClass != protocol.ErrNoAddress {
		t.Errorf("v4 literal pinned to v6: class %q (%s), want no_address", res.ErrorClass, res.ErrorDetail)
	}

	v4only := loopbackEnv()
	v4only.HasIPv6 = false
	res = run(t, &Module{}, v4only, protocol.Target{Host: "::1", Port: s.udp, Anchor: true, IPVersion: 6}, protocol.DNSParams{QName: "ok.example.org"}, 2*time.Second)
	if res.ErrorClass != protocol.ErrLocalNetwork {
		t.Errorf("v6 on a v4-only node: class %q (%s), want local_network", res.ErrorClass, res.ErrorDetail)
	}
	res = run(t, &Module{}, v4only, protocol.Target{Host: "::1", Port: s.udp, Anchor: true}, protocol.DNSParams{QName: "ok.example.org"}, 2*time.Second)
	if res.ErrorClass != protocol.ErrNoAddress {
		t.Errorf("v6 literal on a v4-only node: class %q (%s), want no_address", res.ErrorClass, res.ErrorDetail)
	}
}

func TestIPv6Loopback(t *testing.T) {
	pc, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	z := &zone{}
	startMiekg(t, &mdns.Server{PacketConn: pc, Handler: mdns.HandlerFunc(func(w mdns.ResponseWriter, q *mdns.Msg) {
		if m := z.answer(t, q, "udp"); m != nil {
			_ = w.WriteMsg(m)
		}
	})})
	port := pc.LocalAddr().(*net.UDPAddr).Port
	res := run(t, &Module{}, loopbackEnv(), protocol.Target{Host: "::1", Port: port, Anchor: true}, protocol.DNSParams{QName: "ok.example.org", QType: "AAAA"}, 5*time.Second)
	if !res.Success || res.IPVersion != 6 || res.ResolvedIP != "::1" {
		t.Fatalf("success=%v version=%d ip=%q (%s %s)", res.Success, res.IPVersion, res.ResolvedIP, res.ErrorClass, res.ErrorDetail)
	}
	if want := "[::1]:" + itoa(port); res.DNS.Server != want {
		t.Errorf("server %q, want %q", res.DNS.Server, want)
	}
}

func TestValidate(t *testing.T) {
	m := &Module{}
	public := protocol.Target{Host: "9.9.9.9", Port: 53}
	valid := []struct {
		name   string
		target protocol.Target
		params string
	}{
		{"minimal", public, `{"qname":"example.org"}`},
		{"default port", protocol.Target{Host: "dns.quad9.net"}, `{"qname":"example.org"}`},
		{"dot default port", protocol.Target{Host: "9.9.9.9"}, `{"qname":"example.org","transport":"dot","tls_server_name":"dns.quad9.net"}`},
		{"doh on 443", protocol.Target{Host: "9.9.9.9", Port: 443}, `{"qname":"example.org","transport":"doh","doh_path":"/dns-query"}`},
		{"doq", protocol.Target{Host: "dns.adguard-dns.com", Port: 853}, `{"qname":"example.org","transport":"doq"}`},
		{"every option", public, `{"qname":"example.org.","qtype":"https","dnssec":true,"recursive":false,"nsid":true,"random_prefix":true,"expect_rcode":"NXDOMAIN","expect_answers":["192.0.2.1"]}`},
		{"root", public, `{"qname":".","qtype":"NS"}`},
		{"underscore label", public, `{"qname":"_dmarc.example.org","qtype":"TXT"}`},
		{"public reverse", public, `{"qname":"8.8.8.8.in-addr.arpa","qtype":"PTR"}`},
		{"public reverse v6", public, `{"qname":"8.8.8.8.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.6.8.4.0.6.8.4.1.0.0.2.ip6.arpa","qtype":"PTR"}`},
		{"reverse zone apex", public, `{"qname":"in-addr.arpa","qtype":"SOA"}`},
		{"anchor on any port", protocol.Target{Host: "198.51.100.1", Port: 5353, Anchor: true}, `{"qname":"example.org"}`},
		{"ipv6 literal", protocol.Target{Host: "2620:fe::fe", Port: 53, IPVersion: 6}, `{"qname":"example.org"}`},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			if err := m.Validate(tc.target, json.RawMessage(tc.params)); err != nil {
				t.Fatalf("rejected: %v", err)
			}
			if c := m.Cost(tc.target, json.RawMessage(tc.params)); c.Bytes <= 0 || c.Packets <= 0 {
				t.Errorf("cost %+v", c)
			}
		})
	}

	long := strings.Repeat("a", 64)
	invalid := []struct {
		name   string
		target protocol.Target
		params string
	}{
		{"no params", public, ``},
		{"no qname", public, `{}`},
		{"unknown field", public, `{"qname":"example.org","server":"1.2.3.4"}`},
		{"trailing data", public, `{"qname":"example.org"}{"qname":"a.org"}`},
		{"wrong type", public, `{"qname":"example.org","dnssec":"yes"}`},
		{"not json", public, `qname=example.org`},
		{"unknown transport", public, `{"qname":"example.org","transport":"dnscrypt"}`},
		{"qtype ANY", public, `{"qname":"example.org","qtype":"ANY"}`},
		{"qtype AXFR", public, `{"qname":"example.org","qtype":"AXFR"}`},
		{"qtype IXFR", public, `{"qname":"example.org","qtype":"IXFR"}`},
		{"qtype NSEC", public, `{"qname":"example.org","qtype":"NSEC"}`},
		{"qtype numeric", public, `{"qname":"example.org","qtype":"TYPE255"}`},
		{"label too long", public, `{"qname":"` + long + `.example.org"}`},
		{"name too long", public, `{"qname":"` + strings.Repeat("abcdefgh.", 30) + `org"}`},
		{"name too long with random prefix", public, `{"qname":"` + strings.Repeat("abcdefgh.", 27) + `org","random_prefix":true}`},
		{"empty label", public, `{"qname":"a..example.org"}`},
		{"space in name", public, `{"qname":"a b.example.org"}`},
		{"non-ascii name", public, `{"qname":"bücher.example"}`},
		{"wildcard", public, `{"qname":"*.example.org"}`},
		{"dot local", public, `{"qname":"printer.local"}`},
		{"dot internal", public, `{"qname":"db.corp.internal"}`},
		{"dot lan", public, `{"qname":"nas.lan"}`},
		{"home.arpa", public, `{"qname":"router.home.arpa"}`},
		{"bare private tld", public, `{"qname":"internal"}`},
		{"localhost", public, `{"qname":"localhost"}`},
		{"onion", public, `{"qname":"abc.onion"}`},
		{"reverse 10/8", public, `{"qname":"1.0.0.10.in-addr.arpa","qtype":"PTR"}`},
		{"reverse 10/8 zone", public, `{"qname":"10.in-addr.arpa","qtype":"NS"}`},
		{"reverse 192.168", public, `{"qname":"1.1.168.192.in-addr.arpa","qtype":"PTR"}`},
		{"reverse 172.16 zone", public, `{"qname":"16.172.in-addr.arpa","qtype":"SOA"}`},
		{"reverse loopback", public, `{"qname":"1.0.0.127.in-addr.arpa","qtype":"PTR"}`},
		{"reverse cgnat", public, `{"qname":"1.0.64.100.in-addr.arpa","qtype":"PTR"}`},
		{"reverse link local", public, `{"qname":"254.169.254.169.in-addr.arpa","qtype":"PTR"}`},
		{"reverse garbage", public, `{"qname":"a.b.in-addr.arpa","qtype":"PTR"}`},
		{"reverse too many labels", public, `{"qname":"1.2.3.4.5.in-addr.arpa","qtype":"PTR"}`},
		{"reverse ula", public, `{"qname":"1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.d.f.ip6.arpa","qtype":"PTR"}`},
		{"reverse ula zone", public, `{"qname":"d.f.ip6.arpa","qtype":"NS"}`},
		{"reverse v6 link local", public, `{"qname":"0.8.e.f.ip6.arpa","qtype":"NS"}`},
		{"reverse v6 loopback", public, `{"qname":"1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.ip6.arpa","qtype":"PTR"}`},
		{"port not allowed", protocol.Target{Host: "9.9.9.9", Port: 5353}, `{"qname":"example.org"}`},
		{"port 0 is default but 22 is not", protocol.Target{Host: "9.9.9.9", Port: 22}, `{"qname":"example.org"}`},
		{"port out of range", protocol.Target{Host: "9.9.9.9", Port: 70000, Anchor: true}, `{"qname":"example.org"}`},
		{"negative port", protocol.Target{Host: "9.9.9.9", Port: -1, Anchor: true}, `{"qname":"example.org"}`},
		{"empty host", protocol.Target{Port: 53}, `{"qname":"example.org"}`},
		{"host with path", protocol.Target{Host: "9.9.9.9/dns", Port: 53}, `{"qname":"example.org"}`},
		{"scoped address", protocol.Target{Host: "fe80::1%eth0", Port: 53}, `{"qname":"example.org"}`},
		{"ip version 5", protocol.Target{Host: "9.9.9.9", Port: 53, IPVersion: 5}, `{"qname":"example.org"}`},
		{"doh path relative", protocol.Target{Host: "9.9.9.9", Port: 443}, `{"qname":"example.org","transport":"doh","doh_path":"dns-query"}`},
		{"doh path with query", protocol.Target{Host: "9.9.9.9", Port: 443}, `{"qname":"example.org","transport":"doh","doh_path":"/dns-query?dns=x"}`},
		{"doh path with host", protocol.Target{Host: "9.9.9.9", Port: 443}, `{"qname":"example.org","transport":"doh","doh_path":"//evil.example/dns-query"}`},
		{"doh path traversal", protocol.Target{Host: "9.9.9.9", Port: 443}, `{"qname":"example.org","transport":"doh","doh_path":"/a/../b"}`},
		{"doh path too long", protocol.Target{Host: "9.9.9.9", Port: 443}, `{"qname":"example.org","transport":"doh","doh_path":"/` + strings.Repeat("a", 200) + `"}`},
		{"server name is an ip", protocol.Target{Host: "9.9.9.9", Port: 853}, `{"qname":"example.org","transport":"dot","tls_server_name":"9.9.9.9"}`},
		{"server name with space", protocol.Target{Host: "9.9.9.9", Port: 853}, `{"qname":"example.org","transport":"dot","tls_server_name":"dns quad9.net"}`},
		{"unknown expect rcode", public, `{"qname":"example.org","expect_rcode":"MAYBE"}`},
		{"too many expected answers", public, `{"qname":"example.org","expect_answers":["1","2","3","4","5","6","7","8","9","10","11","12","13","14","15","16","17"]}`},
		{"empty expected answer", public, `{"qname":"example.org","expect_answers":[""]}`},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if err := m.Validate(tc.target, json.RawMessage(tc.params)); err == nil {
				t.Fatal("accepted")
			}
			// Run must refuse the same input without touching the network.
			res := m.Run(context.Background(), strictEnv(), measure.Request{Target: tc.target, Params: json.RawMessage(tc.params), Timeout: time.Second})
			if res.ErrorClass != protocol.ErrInvalidParams || res.Success || res.DNS == nil {
				t.Errorf("run: class %q success=%v", res.ErrorClass, res.Success)
			}
			if res.BytesSent != 0 {
				t.Errorf("run sent %d bytes", res.BytesSent)
			}
		})
	}
}

func TestModuleRegistered(t *testing.T) {
	m, ok := measure.Lookup(protocol.TypeDNS)
	if !ok || m.Type() != protocol.TypeDNS {
		t.Fatal("dns module is not registered")
	}
	if ok, reason := m.Available(context.Background(), loopbackEnv()); !ok || reason != "" {
		t.Errorf("available=%v reason=%q", ok, reason)
	}
}

func TestRunWithoutGuard(t *testing.T) {
	res := (&Module{}).Run(context.Background(), &measure.Env{}, measure.Request{
		Target: protocol.Target{Host: "9.9.9.9", Port: 53}, Params: json.RawMessage(`{"qname":"example.org"}`),
	})
	if res.ErrorClass != protocol.ErrInternal || res.Success {
		t.Fatalf("class %q", res.ErrorClass)
	}
	res = (&Module{}).Run(context.Background(), nil, measure.Request{
		Target: protocol.Target{Host: "9.9.9.9", Port: 53}, Params: json.RawMessage(`{"qname":"example.org"}`),
	})
	if res.ErrorClass != protocol.ErrInternal || res.Success {
		t.Fatalf("nil env: class %q", res.ErrorClass)
	}
}

func TestBlockedByGuardNotByValidate(t *testing.T) {
	// Validate knows no operator exemptions, so it accepts private literals;
	// the Guard refuses them at run time.
	target := protocol.Target{Host: "10.0.0.53", Port: 53}
	raw := json.RawMessage(`{"qname":"example.org"}`)
	if err := (&Module{}).Validate(target, raw); err != nil {
		t.Fatalf("validate: %v", err)
	}
	res := (&Module{}).Run(context.Background(), strictEnv(), measure.Request{Target: target, Params: raw, Timeout: time.Second})
	if res.ErrorClass != protocol.ErrBlockedByPolicy {
		t.Fatalf("class %q, want blocked_by_policy", res.ErrorClass)
	}
}
