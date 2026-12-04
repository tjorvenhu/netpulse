package dns

import (
	"os"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// TestInternet queries public resolvers with the unmodified address policy
// and the system trust store. Only with NETPULSE_TEST_INTERNET=1.
func TestInternet(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_INTERNET") != "1" {
		t.Skip("set NETPULSE_TEST_INTERNET=1 to run")
	}
	env := strictEnv()
	env.UserAgent = "NetPulse-Agent/test"
	m := &Module{}

	resolvers := []struct{ addr, name string }{
		{"1.1.1.1", "one.one.one.one"},
		{"8.8.8.8", "dns.google"},
		{"9.9.9.9", "dns.quad9.net"},
	}
	for _, r := range resolvers {
		for _, transport := range []string{transportUDP, transportTCP, transportDoT, transportDoH} {
			t.Run(r.addr+"/"+transport, func(t *testing.T) {
				res := run(t, m, env, protocol.Target{Host: r.addr, Category: "dns_resolver"}, protocol.DNSParams{
					Transport: transport, QName: "example.com", QType: "A", TLSServerName: r.name, DNSSEC: true, NSID: true,
				}, 10*time.Second)
				d := res.DNS
				ad := d.DNSSECOK != nil && *d.DNSSECOK
				t.Logf("success=%v class=%q detail=%q server=%s rcode=%s answers=%v min_ttl=%d size=%d ad=%v nsid=%q resolve=%.1f ms sent=%dB received=%dB",
					res.Success, res.ErrorClass, res.ErrorDetail, d.Server, d.RCode, d.Answers, d.MinTTL, d.ResponseSz, ad, d.NSID,
					d.ResolveMs, res.BytesSent, res.BytesReceived)
				if !res.Success || d.RCode != "NOERROR" || d.AnswerCount == 0 || len(d.Answers) == 0 {
					t.Errorf("no answer: %s %s", res.ErrorClass, res.ErrorDetail)
				}
				if res.ResolvedIP != r.addr || res.IPVersion != 4 {
					t.Errorf("resolved %q, ip version %d", res.ResolvedIP, res.IPVersion)
				}
				// example.com is signed and all three resolvers validate.
				if !ad {
					t.Errorf("AD not set for a signed zone on a validating resolver")
				}
			})
		}
	}

	t.Run("nxdomain", func(t *testing.T) {
		// RFC 2606 reserves .invalid: it never exists.
		p := protocol.DNSParams{QName: "netpulse-test.invalid"}
		res := run(t, m, env, protocol.Target{Host: "1.1.1.1"}, p, 10*time.Second)
		if res.Success || res.ErrorClass != protocol.ErrDNSNXDomain || res.DNS.RCode != "NXDOMAIN" {
			t.Errorf("class %q rcode %q", res.ErrorClass, res.DNS.RCode)
		}
		p.ExpectRCode = "NXDOMAIN"
		res = run(t, m, env, protocol.Target{Host: "1.1.1.1"}, p, 10*time.Second)
		if !res.Success || res.DNS.ExpectedMatch == nil || !*res.DNS.ExpectedMatch {
			t.Errorf("expected NXDOMAIN: success=%v class %q", res.Success, res.ErrorClass)
		}
	})

	t.Run("record types", func(t *testing.T) {
		for _, q := range []struct{ name, typ string }{
			{"example.com", "AAAA"}, {"example.com", "NS"}, {"example.com", "SOA"}, {"example.com", "TXT"},
			{"example.com", "DNSKEY"}, {"example.com", "DS"}, {"cloudflare.com", "HTTPS"}, {"google.com", "MX"},
			{"google.com", "CAA"}, {"www.wikipedia.org", "CNAME"}, {"1.1.1.1.in-addr.arpa", "PTR"},
		} {
			res := run(t, m, env, protocol.Target{Host: "1.1.1.1"}, protocol.DNSParams{QName: q.name, QType: q.typ}, 10*time.Second)
			t.Logf("%s %s: success=%v class=%q rcode=%s count=%d answers=%v", q.name, q.typ, res.Success, res.ErrorClass, res.DNS.RCode, res.DNS.AnswerCount, res.DNS.Answers)
			if !res.Success {
				t.Errorf("%s %s: %s %s", q.name, q.typ, res.ErrorClass, res.ErrorDetail)
			}
		}
	})

	// DNS over QUIC. Not every resolver above offers it, so their outcome is
	// logged only. AdGuard DNS documents it.
	t.Run("doq", func(t *testing.T) {
		for _, r := range append(resolvers, struct{ addr, name string }{"94.140.14.14", "dns.adguard-dns.com"}) {
			res := run(t, m, env, protocol.Target{Host: r.addr}, protocol.DNSParams{
				Transport: transportDoQ, QName: "example.com", TLSServerName: r.name,
			}, 6*time.Second)
			t.Logf("%s: success=%v class=%q detail=%q rcode=%s answers=%v resolve=%.1f ms", r.addr, res.Success, res.ErrorClass, res.ErrorDetail,
				res.DNS.RCode, res.DNS.Answers, res.DNS.ResolveMs)
			if r.addr == "94.140.14.14" && !res.Success {
				t.Errorf("%s: %s %s", r.addr, res.ErrorClass, res.ErrorDetail)
			}
		}
	})
}
