package catalog

import (
	"testing"
	"testing/fstest"
)

// TestEmbeddedCatalogIsValid is the gate for every catalog entry: it parses,
// has a source URL and an approval basis, uses only allowed ports, keeps its
// intervals within the protocol limits and has no duplicates.
func TestEmbeddedCatalogIsValid(t *testing.T) {
	cat, err := Embedded()
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, issue := range Check(cat) {
		t.Errorf("%s", issue)
	}
	if len(cat.Plans) == 0 {
		t.Fatal("no built-in plans")
	}
	t.Logf("catalog: %d providers, %d entities, %d targets, %d plans, %d documented exclusions",
		len(cat.Providers), len(cat.Entities), len(cat.Targets), len(cat.Plans), len(cat.Excluded))
	// The numbers quoted in docs/targets.md.
	byCategory, byBasis, byFile, byFamily := map[string]int{}, map[string]int{}, map[string]int{}, map[int]int{}
	for _, target := range cat.Targets {
		byCategory[target.Category]++
		byBasis[target.ApprovalBasis]++
		byFile[cat.TargetFile[target.Slug]]++
		byFamily[target.IPVersion]++
	}
	t.Logf("targets by category: %v", byCategory)
	t.Logf("targets by approval basis: %v", byBasis)
	t.Logf("targets by file: %v", byFile)
	t.Logf("targets by ip_version: %v", byFamily)
}

func TestHashIsStable(t *testing.T) {
	a := Target{Slug: "x", Host: "example.org", Ports: []int{443}, MeasurementConfig: map[string]TypeConfig{
		"http": {Params: map[string]any{"path": "/", "method": "HEAD"}},
		"tls":  {IntervalSec: 3600},
	}}
	b := Target{Slug: "x", Host: "example.org", Ports: []int{443}, MeasurementConfig: map[string]TypeConfig{
		"tls":  {IntervalSec: 3600},
		"http": {Params: map[string]any{"method": "HEAD", "path": "/"}},
	}}
	if Hash(a) != Hash(b) {
		t.Fatal("hash depends on map order")
	}
	b.Ports = []int{80}
	if Hash(a) == Hash(b) {
		t.Fatal("hash ignores a changed field")
	}
}

const validFile = `
defaults:
  category: dns_resolver
  scope: global
  anycast: true
  protocols: [dns]
  ports: [53]
  priority: 50
  max_requests_per_min: 20
  max_nodes: 20
  min_nodes: 3
  approval_basis: public_service
  tags: [resolver]
providers:
  - {slug: example-dns, name: Example DNS, kind: dns, website: "https://dns.example.org"}
entities:
  - {kind: dns_resolver, slug: example-dns, name: Example DNS, provider: example-dns}
targets:
  - slug: example-dns-v4
    name: Example DNS (IPv4)
    provider: example-dns
    entity: dns_resolver/example-dns
    host: 198.51.100.53
    ip_version: 4
    approval_note: The operator publishes this resolver for public use.
    source_url: https://dns.example.org/setup
    tags: [extra]
plans:
  - slug: dns-udp
    name: DNS over UDP
    measurement_type: dns
    params: {qname: example.com}
    interval_sec: 120
    timeout_ms: 5000
    priority: 50
    bucket: global_reference
    target_selector: {categories: [dns_resolver]}
    nodes_per_target: 5
`

func parseOne(t *testing.T, content string) (*Catalog, error) {
	t.Helper()
	return Parse(fstest.MapFS{"cat/a.yaml": {Data: []byte(content)}}, "cat")
}

func TestDefaultsAndCheck(t *testing.T) {
	cat, err := parseOne(t, validFile)
	if err != nil {
		t.Fatal(err)
	}
	if issues := Check(cat); len(issues) != 0 {
		t.Fatalf("unexpected issues: %v", issues)
	}
	tg := cat.Targets[0]
	if tg.Category != "dns_resolver" || !tg.IsAnycast() || tg.MaxNodes != 20 {
		t.Fatalf("defaults not applied: %+v", tg)
	}
	if len(tg.Tags) != 2 || tg.Tags[0] != "extra" || tg.Tags[1] != "resolver" {
		t.Fatalf("default tags must be added, got %v", tg.Tags)
	}
}

func TestCheckFindsProblems(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Catalog)
		wantMsg string
	}{
		{"port not allowed", func(c *Catalog) { c.Targets[0].Ports = []int{53, 22} }, "port 22 is not on protocol.AllowedPorts"},
		{"no source", func(c *Catalog) { c.Targets[0].SourceURL = "" }, "source_url must be an https URL"},
		{"no basis", func(c *Catalog) { c.Targets[0].ApprovalBasis = "" }, "approval_basis"},
		{"community basis is not a seed basis", func(c *Catalog) { c.Targets[0].ApprovalBasis = "community_submitted" }, "approval_basis"},
		{"interval too short", func(c *Catalog) {
			c.Targets[0].MeasurementConfig = map[string]TypeConfig{"dns": {IntervalSec: 10}}
		}, "below the protocol minimum"},
		{"unknown param", func(c *Catalog) {
			c.Targets[0].MeasurementConfig = map[string]TypeConfig{"dns": {Params: map[string]any{"shell": "x"}}}
		}, "unknown field"},
		{"budget too high", func(c *Catalog) { c.Targets[0].MaxRequestsPerMin = 100000 }, "max_requests_per_min"},
		{"min above max", func(c *Catalog) { c.Targets[0].MinNodes = 50 }, "min_nodes"},
		{"ip version mismatch", func(c *Catalog) { c.Targets[0].IPVersion = 6 }, "ip_version must be 4"},
		{"unknown provider", func(c *Catalog) { c.Targets[0].Provider = "nobody" }, "provider \"nobody\" is not defined"},
		{"throughput", func(c *Catalog) { c.Targets[0].Protocols = []string{"dns", "throughput"} }, "throughput"},
		{"duplicate host", func(c *Catalog) {
			dup := c.Targets[0]
			dup.Slug = "example-dns-copy"
			c.Targets = append(c.Targets, dup)
		}, "duplicate of target"},
		{"regional target without coordinates", func(c *Catalog) {
			no := false
			c.Targets[0].Anycast = &no
			c.Targets[0].Scope = "regional"
		}, "needs approximate coordinates"},
		{"protocol without plan", func(c *Catalog) { c.Targets[0].Protocols = []string{"dns", "ntp"} }, "no built-in plan can measure it"},
		{"plan interval", func(c *Catalog) { c.Plans[0].IntervalSec = 5 }, "below the protocol minimum"},
		{"plan bucket", func(c *Catalog) { c.Plans[0].Bucket = "diagnostic" }, "not a bucket for recurring plans"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cat, err := parseOne(t, validFile)
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(cat)
			issues := Check(cat)
			for _, issue := range issues {
				if contains(issue.Message, tc.wantMsg) {
					return
				}
			}
			t.Fatalf("want an issue containing %q, got %v", tc.wantMsg, issues)
		})
	}
}

func TestParseRejectsUnknownKeysAndDuplicates(t *testing.T) {
	if _, err := parseOne(t, "targets:\n  - {slug: a, name: A, host: a.example.org, max_request_per_min: 5}\n"); err == nil {
		t.Fatal("a misspelled key must be an error")
	}
	if _, err := parseOne(t, "targets:\n  - {slug: a, name: A, host: a.example.org}\n  - {slug: a, name: B, host: b.example.org}\n"); err == nil {
		t.Fatal("duplicate target slugs must be an error")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
