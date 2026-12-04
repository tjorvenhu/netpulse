package ops

import (
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/netpolicy"
	"github.com/tjorvenhu/netpulse/backend/internal/registry/params"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz tests of what an operator sends to the admin API: blocklist values,
// target hosts and measurement params. The admin API has no CSV or file
// import; every input is a JSON body. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzers on a schedule.

// FuzzBlockValue checks that the stored form of a blocklist value is stable,
// matches what it names, and is loaded the same way by the matcher of the
// scheduler (netpolicy), which reads the stored rows.
func FuzzBlockValue(f *testing.F) {
	for _, e := range [][2]string{{"cidr", "192.0.2.0/24"}, {"cidr", "2001:db8::/32"}, {"cidr", "::ffff:192.0.2.1"}, {"cidr", "10.1.2.3/8"},
		{"cidr", "10.0.0.0/7"}, {"cidr", "::ffff:192.0.2.0/120"}, {"cidr", "fe80::1%eth0"}, {"hostname", "Example.ORG."}, {"hostname", "1.2.3.4"},
		{"hostname", "a.local"}, {"domain_suffix", "*.Blocked-Operator.org."}, {"domain_suffix", "org"}, {"domain_suffix", "*..x.example"},
		{"asn", "AS13335"}, {"asn", "as0"}, {"asn", "4294967296"}, {"asn", "+15169"}, {"other", "x"}} {
		f.Add(e[0], e[1], "web.example.org", int64(15169))
	}
	f.Fuzz(func(t *testing.T, kind, value, host string, asn int64) {
		v, msg := normalizeBlockValue(kind, value)
		if msg != "" {
			if v != "" {
				t.Fatalf("refused %s %q with a value %q", kind, value, v)
			}
			return
		}
		if again, msg := normalizeBlockValue(kind, v); msg != "" || again != v {
			t.Fatalf("normalizeBlockValue(%s, %q) = %q, again %q (%s)", kind, value, v, again, msg)
		}
		stored, err := netpolicy.NormalizeEntry(kind, v)
		if err != nil || stored != v {
			t.Fatalf("stored %s %q is read by the scheduler as %q (%v)", kind, v, stored, err)
		}
		e := blockEntry{Kind: kind, Value: v}
		var probe string
		var probeASN *int64
		switch kind {
		case "cidr":
			p := netip.MustParsePrefix(v)
			if min := map[bool]int{true: minBlockPrefixV4, false: minBlockPrefixV6}[p.Addr().Is4()]; p.Bits() < min || p.Addr().Is4In6() || p != p.Masked() {
				t.Fatalf("cidr %q stored as %q", value, v)
			}
			probe = p.Addr().String()
		case "hostname":
			probe = v
		case "domain_suffix":
			if !strings.Contains(v, ".") {
				t.Fatalf("suffix %q is a top-level domain", v)
			}
			probe = "a." + v
		case "asn":
			n, _ := strconv.ParseInt(v, 10, 64)
			probe, probeASN = "web.example.org", &n
		}
		if !e.matches(probe, probeASN) {
			t.Fatalf("entry %s %q does not match %q", kind, v, probe)
		}
		// The admin view (blockEntry) and the scheduler agree on a target
		// host in canonical form.
		h := netpolicy.CanonicalHost(host)
		if a, err := netip.ParseAddr(h); err == nil && a.Zone() != "" {
			return
		}
		var ap *int64
		var nasn int64
		if asn > 0 {
			ap, nasn = &asn, asn
		}
		list, _ := netpolicy.NewBlocklist([]netpolicy.Entry{{Kind: kind, Value: v}})
		if _, hit := list.Match(h, nasn); hit != e.matches(h, ap) {
			t.Fatalf("entry %s %q, host %q AS%d: admin %v, scheduler %v", kind, v, h, asn, e.matches(h, ap), hit)
		}
	})
}

// FuzzNormalizeHost checks the host of a target as the admin API stores it.
func FuzzNormalizeHost(f *testing.F) {
	for _, h := range []string{"Example.ORG.", "1.1.1.1", "::ffff:8.8.8.8", "10.0.0.1", "fe80::1%eth0", "2a00:1450::1", "a.local", "https://x.org/",
		"x.org:443", "user@x.org", "a..b", "-a.org", "a.1", "kafeK.org", "", " dns.google "} {
		f.Add(h, false)
		f.Add(h, true)
	}
	f.Fuzz(func(t *testing.T, host string, anchor bool) {
		out, addr, problem := normalizeHost(host, anchor)
		if problem != "" {
			return
		}
		if again, addr2, p := normalizeHost(out, anchor); p != "" || again != out || addr2 != addr {
			t.Fatalf("normalizeHost(%q) = %q, again %q (%s)", host, out, again, p)
		}
		if addr.IsValid() {
			if addr.Zone() != "" || addr.Is4In6() || addr.String() != out || !addr.IsGlobalUnicast() || addr.IsLoopback() || addr.IsLinkLocalUnicast() ||
				addr.IsPrivate() && !anchor {
				t.Fatalf("address %q stored as %q", host, out)
			}
			return
		}
		if out != strings.ToLower(out) || strings.HasSuffix(out, ".") || strings.ContainsAny(out, "/:@ %[]") || !strings.Contains(out, ".") {
			t.Fatalf("host %q stored as %q", host, out)
		}
		// The registry reads the stored name in the same form, and its
		// syntax check accepts it.
		if netpolicy.CanonicalHost(out) != out || !params.ValidHostname(out, false) || netpolicy.CheckHostname(out) != netpolicy.Allowed {
			t.Fatalf("host %q stored as %q, registry: canonical %q, valid %v, policy %q", host, out, netpolicy.CanonicalHost(out),
				params.ValidHostname(out, false), netpolicy.CheckHostname(out))
		}
	})
}

// FuzzParamProblems checks the measurement params a target or plan carries.
// Params the admin API accepts in full (not as a per-target override) pass
// the registry's check of the protocol limits, which the scheduler applies.
func FuzzParamProblems(f *testing.F) {
	for _, s := range []struct{ typ, raw string }{
		{"ping", `{"count":5,"interval_ms":200}`}, {"ping", `{"count":-1}`}, {"dns", `{"qname":"example.com","qtype":"A"}`},
		{"dns", `{"qname":"Example.COM.","qtype":"aaaa","transport":"doh","doh_path":"/dns-query"}`}, {"dns", `{"qname":"_dmarc.example.com","qtype":"TXT"}`},
		{"dns", `{"qname":".","qtype":"NS"}`}, {"http", `{"path":"/health","expect_status":[200,204]}`}, {"http", `{"path":"health"}`},
		{"tls", `{"server_name":"Example.org","alpn":["h2"]}`}, {"traceroute", `{"method":"udp","max_ttl":30}`}, {"ntp", `{"samples":4}`},
		{"quic", `{"server_name":"example.org","h3_path":"/"}`}, {"throughput", `{"direction":"download"}`}, {"tcp", `{}`}, {"tcp", `{"x":1}`},
		{"tcp", `null`}, {"tcp", `""`}, {"dns", `[]`}, {"x", `{}`},
	} {
		f.Add(s.typ, []byte(s.raw), false)
		f.Add(s.typ, []byte(s.raw), true)
	}
	f.Fuzz(func(t *testing.T, typ string, raw []byte, partial bool) {
		// Params reach the check as a json.RawMessage of the request body,
		// so they are always one valid JSON value.
		if !json.Valid(raw) {
			return
		}
		problems := paramProblems(typ, raw, partial)
		if len(problems) > 0 || partial {
			return
		}
		if isEmptyObject(raw) {
			raw = []byte("{}")
		}
		raw = withoutKnownDifferences(typ, raw)
		anchor := protocol.MeasurementType(typ) == protocol.TypeThroughput
		if err := params.Validate(protocol.MeasurementType(typ), raw, anchor); err != nil {
			t.Fatalf("%s params %s accepted by the admin API, refused by the registry: %v", typ, raw, err)
		}
	})
}

// withoutKnownDifferences takes out of accepted params what the admin API
// and the registry are known to judge differently, so that the fuzzer looks
// for other differences: the case of qtype and expect_rcode, the syntax of
// names and paths (hostnameProblem and pathProblem against
// params.ValidHostname and validURLPath), free ALPN IDs, random_prefix
// outside a reference zone, and more than 16 expected status codes.
func withoutKnownDifferences(typ string, raw []byte) []byte {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return raw
	}
	drop := map[string][]string{
		"dns":  {"qname", "tls_server_name", "doh_path", "random_prefix"},
		"http": {"path"},
		"tls":  {"server_name", "alpn"},
		"quic": {"server_name", "h3_path"},
	}[typ]
	for k := range m {
		for _, d := range drop {
			if strings.EqualFold(k, d) {
				delete(m, k)
			}
		}
		if typ == "dns" && (strings.EqualFold(k, "qtype") || strings.EqualFold(k, "expect_rcode")) {
			if s, ok := m[k].(string); ok {
				m[k] = strings.ToUpper(s)
			}
		}
		if typ == "http" && strings.EqualFold(k, "expect_status") {
			if l, ok := m[k].([]any); ok && len(l) > 16 {
				m[k] = l[:16]
			}
		}
	}
	if typ == "dns" {
		m["qname"] = "example.com"
	}
	out, _ := json.Marshal(m)
	return out
}
