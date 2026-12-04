package netpolicy

import (
	"encoding/json"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

type vector struct {
	Addr   string `json:"addr"`
	Reason string `json:"reason"`
}

// The vector table is the shared reference of both rule sets. Its expected
// values were checked against agent/internal/netguard.CheckAddr; see
// docs/targets.md, "Address policy".
func TestCheckAddrVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []vector
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) < 50 {
		t.Fatalf("vector table too small: %d", len(vectors))
	}
	for _, v := range vectors {
		addr, err := netip.ParseAddr(v.Addr)
		if err != nil {
			t.Errorf("%s: %v", v.Addr, err)
			continue
		}
		if got := CheckAddr(addr); string(got) != v.Reason {
			t.Errorf("CheckAddr(%s) = %q, want %q", v.Addr, got, v.Reason)
		}
	}
	if got := CheckAddr(netip.Addr{}); got != ReasonInvalid {
		t.Errorf("zero address: %q", got)
	}
}

var (
	reRule     = regexp.MustCompile(`newRule\("([0-9a-fA-F:./]+/\d+)",\s*(Reason\w+)\)`)
	reMetadata = regexp.MustCompile(`netip\.MustParseAddr\("([^"]+)"\):\s*\{\}`)
	reConst    = regexp.MustCompile(`(Reason\w+)\s+Reason = "([^"]+)"`)
	reSpecial  = regexp.MustCompile(`(\w+)\s*=\s*netip\.MustParsePrefix\("([^"]+)"\)`)
	reNet      = regexp.MustCompile(`netip\.MustParsePrefix\("([^"]+)"\),`)
)

// TestRulesMatchAgentSource reads the agent's policy source and compares its
// rule tables with the copy in this package. It fails when one side changes
// without the other.
func TestRulesMatchAgentSource(t *testing.T) {
	src, err := os.ReadFile("../../../../agent/internal/netguard/policy.go")
	if err != nil {
		t.Skipf("agent source not available: %v", err)
	}
	text := string(src)

	consts := map[string]string{}
	for _, m := range reConst.FindAllStringSubmatch(text, -1) {
		consts[m[1]] = m[2]
	}
	section := func(start, end string) string {
		i := strings.Index(text, start)
		if i < 0 {
			t.Fatalf("agent source has no %q", start)
		}
		j := strings.Index(text[i:], end)
		if j < 0 {
			t.Fatalf("agent source: %q is not closed", start)
		}
		return text[i : i+j]
	}
	agentRules := func(name string) []string {
		var out []string
		for _, m := range reRule.FindAllStringSubmatch(section("var "+name+" = []rule{", "\n}"), -1) {
			reason, ok := consts[m[2]]
			if !ok {
				t.Fatalf("agent source uses unknown reason %s", m[2])
			}
			out = append(out, netip.MustParsePrefix(m[1]).String()+" "+reason)
		}
		sort.Strings(out)
		return out
	}
	mine := func(rules []rule) []string {
		var out []string
		for _, rl := range rules {
			out = append(out, rl.prefix.String()+" "+string(rl.reason))
		}
		sort.Strings(out)
		return out
	}
	for name, rules := range map[string][]rule{"v4Rules": v4Rules, "v6Rules": v6Rules} {
		a, m := agentRules(name), mine(rules)
		if len(a) < 3 {
			t.Fatalf("%s: only %d rules parsed from the agent source", name, len(a))
		}
		if strings.Join(a, "\n") != strings.Join(m, "\n") {
			t.Errorf("%s differs.\nagent:\n%s\ncontroller:\n%s", name, strings.Join(a, "\n"), strings.Join(m, "\n"))
		}
	}

	var agentMeta, myMeta []string
	for _, m := range reMetadata.FindAllStringSubmatch(section("var metadataAddrs = ", "\n}"), -1) {
		agentMeta = append(agentMeta, netip.MustParseAddr(m[1]).String())
	}
	for a := range metadataAddrs {
		myMeta = append(myMeta, a.String())
	}
	sort.Strings(agentMeta)
	sort.Strings(myMeta)
	if len(agentMeta) == 0 || strings.Join(agentMeta, ",") != strings.Join(myMeta, ",") {
		t.Errorf("metadata addresses differ: agent %v, controller %v", agentMeta, myMeta)
	}

	var agentNets, myNets []string
	for _, m := range reNet.FindAllStringSubmatch(section("var metadataNets = ", "\n}"), -1) {
		agentNets = append(agentNets, netip.MustParsePrefix(m[1]).String())
	}
	for _, p := range metadataNets {
		myNets = append(myNets, p.String())
	}
	sort.Strings(agentNets)
	sort.Strings(myNets)
	if len(agentNets) == 0 || strings.Join(agentNets, ",") != strings.Join(myNets, ",") {
		t.Errorf("metadata networks differ: agent %v, controller %v", agentNets, myNets)
	}

	special := map[string]netip.Prefix{
		"nat64WellKnown": nat64WellKnown, "nat64Local": nat64Local, "sixToFour": sixToFour,
		"teredo": teredo, "globalUnicast6": globalUnicast6,
	}
	found := 0
	for _, m := range reSpecial.FindAllStringSubmatch(text, -1) {
		want, ok := special[m[1]]
		if !ok {
			t.Errorf("agent source has a special prefix %s that the controller copy does not know", m[1])
			continue
		}
		found++
		if netip.MustParsePrefix(m[2]) != want {
			t.Errorf("%s: agent %s, controller %s", m[1], m[2], want)
		}
	}
	if found != len(special) {
		t.Errorf("found %d of %d special prefixes in the agent source", found, len(special))
	}

	// Every reason the agent can return for an address exists here with the
	// same text.
	mineConsts := map[string]bool{}
	for _, c := range []Reason{ReasonInvalid, ReasonUnspec, ReasonLoopback, ReasonPrivate, ReasonLinkLocal, ReasonCGNAT, ReasonMulticast,
		ReasonBroadcast, ReasonReserved, ReasonDoc, ReasonMetadata, ReasonULA, ReasonEmbedded, ReasonBenchmark, ReasonBlocklist, ReasonHostname} {
		mineConsts[string(c)] = true
	}
	for name, value := range consts {
		if name == "ReasonPort" {
			continue // ports are checked against protocol.AllowedPorts on the controller
		}
		if !mineConsts[value] {
			t.Errorf("agent reason %s = %q is missing in the controller copy", name, value)
		}
	}
}

func TestCheckHostname(t *testing.T) {
	cases := map[string]Reason{
		"dns.google":            Allowed,
		"one.one.one.one.":      Allowed,
		"Example.COM":           Allowed,
		"www.example.com":       Allowed,
		"localhost":             ReasonHostname,
		"db":                    ReasonHostname,
		"":                      ReasonHostname,
		"router.local":          ReasonHostname,
		"printer.lan.":          ReasonHostname,
		"metadata.internal":     ReasonHostname,
		"foo.home.arpa":         ReasonHostname,
		"1.0.0.10.in-addr.arpa": ReasonHostname,
		"abc.onion":             ReasonHostname,
		"host.test":             ReasonHostname,
		"host.example":          ReasonHostname,
		"notlocal.com":          Allowed,
		"mylan.net":             Allowed,
	}
	for host, want := range cases {
		if got := CheckHostname(host); got != want {
			t.Errorf("CheckHostname(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestNormalizeEntry(t *testing.T) {
	cases := []struct {
		kind, in, want string
		bad            bool
	}{
		{KindCIDR, "198.51.100.77/24", "198.51.100.0/24", false},
		{KindCIDR, "198.51.100.77", "198.51.100.77/32", false},
		{KindCIDR, "2001:DB8::1", "2001:db8::1/128", false},
		{KindCIDR, "2001:db8:1::/48", "2001:db8:1::/48", false},
		{KindCIDR, "::ffff:198.51.100.1", "198.51.100.1/32", false},
		{KindCIDR, "example.com", "", true},
		{KindHostname, " DNS.Example.COM. ", "dns.example.com", false},
		{KindHostname, "198.51.100.1", "", true},
		{KindHostname, "http://example.com", "", true},
		{KindDomainSuffix, "*.Example.com", "example.com", false},
		{KindDomainSuffix, ".example.com", "example.com", false},
		{KindDomainSuffix, "com", "", true},
		{KindASN, "AS64500", "64500", false},
		{KindASN, "as64500", "64500", false},
		{KindASN, "64500", "64500", false},
		{KindASN, "0", "", true},
		{KindASN, "4294967296", "", true},
		{KindASN, "sixty", "", true},
		{"regex", ".*", "", true},
	}
	for _, c := range cases {
		got, err := NormalizeEntry(c.kind, c.in)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("NormalizeEntry(%s, %q) = %q, %v; want %q, bad=%v", c.kind, c.in, got, err, c.want, c.bad)
		}
	}
}

func TestBlocklistMatch(t *testing.T) {
	bl, bad := NewBlocklist([]Entry{
		{ID: "1", Kind: KindCIDR, Value: "198.51.100.0/24"},
		{ID: "2", Kind: KindCIDR, Value: "2001:db8:1::/48"},
		{ID: "3", Kind: KindHostname, Value: "DNS.example.org"},
		{ID: "4", Kind: KindDomainSuffix, Value: "example.net"},
		{ID: "5", Kind: KindASN, Value: "AS64500"},
		{ID: "6", Kind: KindCIDR, Value: "not a prefix"},
	})
	if len(bad) != 1 || bad[0].ID != "6" {
		t.Fatalf("bad entries: %+v", bad)
	}
	cases := []struct {
		host  string
		asn   int64
		addrs []string
		want  string // entry ID, "" for no match
	}{
		{"198.51.100.9", 0, nil, "1"},
		{"198.51.101.9", 0, nil, ""},
		{"::ffff:198.51.100.9", 0, nil, "1"},
		{"2001:db8:1:2::3", 0, nil, "2"},
		{"2001:db8:2::3", 0, nil, ""},
		{"dns.example.org", 0, nil, "3"},
		{"DNS.Example.Org.", 0, nil, "3"},
		{"a.dns.example.org", 0, nil, ""},
		{"example.net", 0, nil, "4"},
		{"deep.sub.example.net", 0, nil, "4"},
		{"notexample.net", 0, nil, ""},
		{"host.example.com", 64500, nil, "5"},
		{"host.example.com", 64501, nil, ""},
		{"host.example.com", 0, []string{"203.0.113.1", "198.51.100.200"}, "1"},
		{"host.example.com", 0, []string{"203.0.113.1"}, ""},
	}
	for _, c := range cases {
		var addrs []netip.Addr
		for _, a := range c.addrs {
			addrs = append(addrs, netip.MustParseAddr(a))
		}
		e, ok := bl.Match(c.host, c.asn, addrs...)
		if got := e.ID; got != c.want || ok != (c.want != "") {
			t.Errorf("Match(%q, %d, %v) = %q, want %q", c.host, c.asn, c.addrs, got, c.want)
		}
	}
	var empty *Blocklist
	if _, ok := empty.Match("example.com", 1); ok || !empty.Empty() {
		t.Error("nil blocklist must match nothing")
	}
}
