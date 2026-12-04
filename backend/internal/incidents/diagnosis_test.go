package incidents

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

func TestFirstDivergence(t *testing.T) {
	tests := []struct {
		a, b []uint32
		want int
	}{
		{nil, nil, -1},
		{[]uint32{3320, 1299, 19281}, []uint32{3320, 1299, 19281}, -1},
		{[]uint32{3320, 1299, 19281}, []uint32{3209, 1299, 19281}, 0},
		{[]uint32{3320, 1299, 19281}, []uint32{3320, 3356, 19281}, 1},
		{[]uint32{3320, 1299, 19281}, []uint32{3320, 1299, 64999}, 2},
		{[]uint32{3320, 1299}, []uint32{3320, 1299, 19281}, 2},
		{[]uint32{3320, 1299, 19281}, []uint32{3320, 1299}, 2},
		{nil, []uint32{3320}, 0},
	}
	for _, tt := range tests {
		if got := FirstDivergence(tt.a, tt.b); got != tt.want {
			t.Errorf("FirstDivergence(%v, %v) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func findingRules(fs []Finding) string {
	rules := make([]string, 0, len(fs))
	for _, f := range fs {
		rules = append(rules, f.Rule)
	}
	return strings.Join(rules, ",")
}

func TestDeriveDiagnosis(t *testing.T) {
	cfg := DefaultConfig() // three results on each side, 80 % success is healthy, 50 % failures is failing
	target, other := uuid.MustParse("0b0b0b0b-1111-4222-8333-444444444444"), uuid.MustParse("0c0c0c0c-1111-4222-8333-444444444444")
	res := func(typ string, ipv int, inside bool, total, ok uint64) DiagnosticResult {
		return DiagnosticResult{TargetID: target, Type: typ, IPVersion: ipv, Inside: inside, Total: total, OK: ok}
	}
	alt := func(inside bool, total, ok uint64) DiagnosticResult {
		return DiagnosticResult{TargetID: other, Type: "dns", IPVersion: 4, Inside: inside, Comparison: true, Total: total, OK: ok}
	}
	trace := func(before, after []uint32) TraceComparison {
		return TraceComparison{TargetID: target, Before: before, After: after}
	}
	scope := DiagnosisScope{Label: "Quad9", LabelText: "Quad9", ComparisonLabel: "other DNS resolvers"}

	tests := []struct {
		name    string
		results []DiagnosticResult
		traces  []TraceComparison
		scope   *DiagnosisScope
		cfg     func(c *Config)
		rules   string
		// Summary and hypothesis of the first finding.
		summary    string
		hypothesis string
	}{
		{name: "no results"},
		{name: "TCP works, TLS fails",
			results:    []DiagnosticResult{res("tcp", 4, false, 10, 10), res("tls", 4, false, 10, 2)},
			rules:      "tcp_ok_tls_or_http_fails",
			summary:    "Diagnostics: TCP connections to Quad9 succeed (10 of 10 succeeded) while TLS or HTTP requests fail (8 of 10 failed).",
			hypothesis: "TCP connections to Quad9 succeed while TLS or HTTP requests fail, which points at the TLS or application layer rather than at basic reachability."},
		{name: "TCP works, HTTP fails, TLS works: TLS and HTTP count together",
			results: []DiagnosticResult{res("tcp", 4, false, 10, 10), res("tls", 4, false, 5, 5), res("http", 4, false, 15, 2)},
			rules:   "tcp_ok_tls_or_http_fails",
			summary: "Diagnostics: TCP connections to Quad9 succeed (10 of 10 succeeded) while TLS or HTTP requests fail (13 of 20 failed)."},
		{name: "at the thresholds",
			results: []DiagnosticResult{res("tcp", 4, false, 100, 80), res("tls", 4, false, 100, 50)},
			rules:   "tcp_ok_tls_or_http_fails"},
		{name: "just below the thresholds",
			results: []DiagnosticResult{res("tcp", 4, false, 100, 79), res("tls", 4, false, 100, 51)}},
		{name: "TCP fails too",
			results: []DiagnosticResult{res("tcp", 4, false, 10, 3), res("tls", 4, false, 10, 2)}},
		{name: "two results are not enough",
			results: []DiagnosticResult{res("tcp", 4, false, 2, 2), res("tls", 4, false, 2, 0)}},
		{name: "two results are enough when the setting says so", cfg: func(c *Config) { c.DiagnosticsMinResults = 2 },
			results: []DiagnosticResult{res("tcp", 4, false, 2, 2), res("tls", 4, false, 2, 0)},
			rules:   "tcp_ok_tls_or_http_fails"},
		{name: "IPv4 works, IPv6 fails",
			results:    []DiagnosticResult{res("dns", 4, false, 10, 10), res("dns", 6, false, 10, 1)},
			rules:      "ipv4_ok_ipv6_fails",
			summary:    "Diagnostics: Quad9 works over IPv4 (10 of 10 succeeded) and fails over IPv6 (9 of 10 failed).",
			hypothesis: "Diagnostic measurements work over IPv4 and fail over IPv6, which points at the IPv6 path or the IPv6 address of the service."},
		{name: "IPv6 works, IPv4 fails",
			results:    []DiagnosticResult{res("dns", 4, false, 10, 4), res("dns", 6, false, 10, 9)},
			rules:      "ipv6_ok_ipv4_fails",
			summary:    "Diagnostics: Quad9 works over IPv6 (9 of 10 succeeded) and fails over IPv4 (6 of 10 failed).",
			hypothesis: "Diagnostic measurements work over IPv6 and fail over IPv4, which points at the IPv4 path or the IPv4 address of the service."},
		{name: "alternatives work from the affected area",
			results:    []DiagnosticResult{res("dns", 4, true, 6, 0), alt(true, 6, 6), alt(false, 9, 0)},
			rules:      "alternatives_ok",
			summary:    "Diagnostics: other DNS resolvers answered normally from the affected area (6 of 6 succeeded).",
			hypothesis: "Other DNS resolvers work from the affected area, which points at Quad9 rather than at the access networks."},
		{name: "alternatives fail from the affected area too",
			results:    []DiagnosticResult{res("dns", 4, true, 6, 0), alt(true, 6, 2), alt(false, 9, 9)},
			rules:      "alternatives_fail",
			summary:    "Diagnostics: other DNS resolvers also fail from the affected area (4 of 6 failed).",
			hypothesis: "Other DNS resolvers also fail from the affected area, which points at the affected networks rather than at Quad9."},
		{name: "alternatives measured only outside say nothing",
			results: []DiagnosticResult{res("dns", 4, true, 6, 0), alt(false, 9, 9)}},
		{name: "fails inside, works outside",
			results:    []DiagnosticResult{res("dns", 4, true, 8, 1), res("dns", 4, false, 12, 12)},
			rules:      "inside_fails_outside_ok",
			summary:    "Diagnostics: Quad9 fails from inside the affected area (7 of 8 failed) and works from outside (12 of 12 succeeded).",
			hypothesis: "Diagnostic measurements fail inside the affected area and work outside, which suggests the problem is limited to that area."},
		{name: "fails inside and outside",
			results: []DiagnosticResult{res("dns", 4, true, 8, 1), res("dns", 4, false, 12, 2)}},
		{name: "several findings at once, in a fixed order",
			results: []DiagnosticResult{res("tcp", 4, true, 10, 9), res("tls", 6, true, 10, 0), res("tcp", 4, false, 10, 10), res("tls", 4, false, 10, 10),
				res("tcp", 6, false, 4, 4), res("tls", 6, false, 10, 0), alt(true, 5, 5)},
			traces: []TraceComparison{trace([]uint32{3320, 1299, 19281}, []uint32{3320, 3356, 19281})},
			rules:  "tcp_ok_tls_or_http_fails,ipv4_ok_ipv6_fails,alternatives_ok,path_changed"},
		{name: "results of type traceroute are not measurements",
			results: []DiagnosticResult{res("traceroute", 4, true, 50, 0), res("traceroute", 4, false, 50, 50)}},

		{name: "the path changed for two of three nodes",
			traces: []TraceComparison{
				trace([]uint32{3320, 1299, 19281}, []uint32{3320, 64999, 19281}),
				trace([]uint32{3209, 1299, 19281}, []uint32{3209, 64999, 19281}),
				trace([]uint32{7922, 3356, 19281}, []uint32{7922, 3356, 19281}),
				trace(nil, []uint32{2516, 64999, 19281}), // no path before the incident: not compared
				trace([]uint32{1221, 1299, 19281}, nil),
			},
			rules:      "path_changed",
			summary:    "Diagnostic traceroutes from 2 of 3 nodes show an AS path that differs from the last path before the incident. The path changed at AS hop 2 (AS64999 instead of AS1299).",
			hypothesis: "The route to Quad9 changed at AS hop 2. The change may be related. This is not confirmed."},
		{name: "the hop most paths changed at is named, the earlier one on a tie",
			traces: []TraceComparison{
				trace([]uint32{3320, 1299, 19281}, []uint32{3320, 1299, 64999}),
				trace([]uint32{3209, 1299, 19281}, []uint32{3209, 64999, 19281}),
				trace([]uint32{7922, 3356, 19281}, []uint32{7922, 3356, 64999}),
				trace([]uint32{2516, 3356, 19281}, []uint32{2516, 64998, 19281}),
			},
			rules:   "path_changed",
			summary: "Diagnostic traceroutes from 4 of 4 nodes show an AS path that differs from the last path before the incident. The path changed at AS hop 2 (AS64999 instead of AS1299)."},
		{name: "a longer path",
			traces:  []TraceComparison{trace([]uint32{3320, 19281}, []uint32{3320, 19281, 64999})},
			rules:   "path_changed",
			summary: "Diagnostic traceroutes from 1 of 1 node show an AS path that differs from the last path before the incident. The path changed at AS hop 3 (AS64999 is new)."},
		{name: "a shorter path",
			traces:  []TraceComparison{trace([]uint32{3320, 1299, 19281}, []uint32{3320, 1299})},
			rules:   "path_changed",
			summary: "Diagnostic traceroutes from 1 of 1 node show an AS path that differs from the last path before the incident. The path changed at AS hop 3."},
		{name: "unchanged paths", traces: []TraceComparison{trace([]uint32{3320, 1299, 19281}, []uint32{3320, 1299, 19281})}},

		{name: "labels are optional", scope: &DiagnosisScope{},
			results:    []DiagnosticResult{res("dns", 4, true, 6, 0), alt(true, 6, 6)},
			rules:      "alternatives_ok",
			summary:    "Diagnostics: comparable targets answered normally from the affected area (6 of 6 succeeded).",
			hypothesis: "Comparable targets work from the affected area, which points at the target rather than at the access networks."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := cfg
			if tt.cfg != nil {
				tt.cfg(&c)
			}
			sc := scope
			if tt.scope != nil {
				sc = *tt.scope
			}
			got := DeriveDiagnosis(tt.results, tt.traces, sc, c)
			if rules := findingRules(got); rules != tt.rules {
				t.Fatalf("findings %q, want %q", rules, tt.rules)
			}
			for _, f := range got {
				if err := checkProse(f.Summary, f.Hypothesis); err != nil {
					t.Errorf("%s: %v", f.Rule, err)
				}
				if !strings.Contains(f.Hypothesis, "points at") && !strings.Contains(f.Hypothesis, "suggests") && !strings.Contains(f.Hypothesis, "not confirmed") {
					t.Errorf("%s: the hypothesis is not worded as a possibility: %q", f.Rule, f.Hypothesis)
				}
				if f.HypothesisText != nil || sc.LabelText != nil {
					collectText(t, f.Hypothesis, f.HypothesisText)
				}
				if len(f.Data) == 0 {
					t.Errorf("%s: no numbers in the data", f.Rule)
				}
			}
			if tt.summary != "" && got[0].Summary != tt.summary {
				t.Errorf("summary\n got  %q\n want %q", got[0].Summary, tt.summary)
			}
			if tt.hypothesis != "" && got[0].Hypothesis != tt.hypothesis {
				t.Errorf("hypothesis\n got  %q\n want %q", got[0].Hypothesis, tt.hypothesis)
			}
		})
	}
}

func TestBuildDiagnosticsRequest(t *testing.T) {
	f := newFix()
	cfg := DefaultConfig()
	now := at(6)
	id := uuid.MustParse("019a9d00-0000-7000-8000-000000000001")
	build := func(g Group, wc WorldContext, busy map[uuid.UUID]bool, c Config) DiagnosticsRequest {
		return BuildDiagnosticsRequest(id, "NP-2026-000001", g, Assess(g, wc, c, now), wc, busy, c, now)
	}

	t.Run("one target", func(t *testing.T) {
		g := f.oneGroup(t, f.targetDown("quad9-dns", "dns", minor, seen(9, 40, 3, 12, 2, 8), inASNs(3320, 3209, 2856), inCountries("DE", "GB")))
		req := build(g, f.wc, map[uuid.UUID]bool{f.id("quad9-dns"): true}, cfg)
		want := DiagnosticsRequest{IncidentID: id, PublicID: "NP-2026-000001", Category: CategoryDNSResolverOutage,
			TargetIDs: f.ids("quad9-dns"), ComparisonTargetIDs: f.ids("cloudflare-dns", "google-dns"),
			AffectedCountries: []string{"DE", "GB"}, AffectedASNs: []uint32{2856, 3209, 3320},
			Types: []string{"dns", "ping", "traceroute"}, IPVersions: []int{4, 6}, InsideAndOutside: true, MaxJobs: 24,
			Reason: "incident NP-2026-000001 (dns_resolver_outage), correlation rule target", RequestedAt: now}
		if !reflect.DeepEqual(req, want) {
			t.Errorf("request\n got  %+v\n want %+v", req, want)
		}
	})

	t.Run("comparison targets", func(t *testing.T) {
		g := f.oneGroup(t, f.targetDown("quad9-dns", "dns", minor))
		// A target that fails itself cannot be the healthy comparison.
		if req := build(g, f.wc, map[uuid.UUID]bool{f.id("cloudflare-dns"): true}, cfg); f.names(req.ComparisonTargetIDs) != "google-dns" {
			t.Errorf("busy target: %s", f.names(req.ComparisonTargetIDs))
		}
		unmonitored := worldContextOf(f.w)
		tg := unmonitored.Targets[f.id("google-dns")]
		tg.Monitored = false
		unmonitored.Targets[tg.ID] = tg
		if req := build(g, unmonitored, nil, cfg); f.names(req.ComparisonTargetIDs) != "cloudflare-dns" {
			t.Errorf("unmonitored target: %s", f.names(req.ComparisonTargetIDs))
		}
		one, none := cfg, cfg
		one.DiagnosticsMaxComparisonTargets, none.DiagnosticsMaxComparisonTargets = 1, 0
		if req := build(g, f.wc, nil, one); f.names(req.ComparisonTargetIDs) != "cloudflare-dns" {
			t.Errorf("cap of one: %s", f.names(req.ComparisonTargetIDs))
		}
		if req := build(g, f.wc, nil, none); len(req.ComparisonTargetIDs) != 0 {
			t.Errorf("cap of zero: %s", f.names(req.ComparisonTargetIDs))
		}
		// The higher priority wins the single place.
		preferred := worldContextOf(f.w)
		tg = preferred.Targets[f.id("google-dns")]
		tg.Priority = 90
		preferred.Targets[tg.ID] = tg
		if req := build(g, preferred, nil, one); f.names(req.ComparisonTargetIDs) != "google-dns" {
			t.Errorf("priority: %s", f.names(req.ComparisonTargetIDs))
		}
		// Other targets of the same provider are no independent comparison,
		// and there is no other cloud provider in this world.
		cloud := f.oneGroup(t, f.targetDown("examplecloud-eu", "http", minor), f.targetDown("examplecloud-us", "http", minor))
		if req := build(cloud, f.wc, nil, cfg); len(req.ComparisonTargetIDs) != 0 || f.names(req.TargetIDs) != "examplecloud-eu,examplecloud-us" {
			t.Errorf("provider group: targets %s, comparison %s", f.names(req.TargetIDs), f.names(req.ComparisonTargetIDs))
		}
	})

	t.Run("caps on targets", func(t *testing.T) {
		var anoms []anomaly.Anomaly
		for _, tg := range f.w.Targets {
			anoms = append(anoms, f.targetDown(tg.Slug, tg.Types[0], minor))
		}
		g := f.oneGroup(t, anoms...)
		req := build(g, f.wc, nil, cfg)
		if len(req.TargetIDs) != 5 || req.TargetIDs[0] != f.id("quad9-dns") {
			t.Fatalf("targets %s, want five with the highest priority first", f.names(req.TargetIDs))
		}
		for i := 2; i < len(req.TargetIDs); i++ {
			if req.TargetIDs[i-1].String() >= req.TargetIDs[i].String() {
				t.Errorf("targets of equal priority are not ordered: %v", req.TargetIDs)
			}
		}
		if req.MaxJobs != 24 || req.Category != CategoryGlobalInternetOutage || !strings.HasSuffix(req.Reason, "correlation rule global") {
			t.Errorf("request %+v", req)
		}
		c := cfg
		c.DiagnosticsMaxTargets, c.DiagnosticsMaxJobs = 2, 7
		if req := build(g, f.wc, nil, c); len(req.TargetIDs) != 2 || req.MaxJobs != 7 {
			t.Errorf("settings: %d targets, %d jobs", len(req.TargetIDs), req.MaxJobs)
		}
		c.DiagnosticsMaxTargets = 0
		if req := build(g, f.wc, nil, c); len(req.TargetIDs) != 0 || len(req.ComparisonTargetIDs) != 0 {
			t.Errorf("no targets allowed: %+v", req)
		}
	})

	t.Run("observer side asks for the failing targets", func(t *testing.T) {
		g := f.oneGroup(t, observerASN(3320, minor, seen(5, 5, 1, 1, 1, 1), inCountries("DE"),
			failingTargets(2, f.ids("quad9-dns", "example-shop")...)))
		req := build(g, f.wc, nil, cfg)
		if len(req.TargetIDs) != 2 || req.TargetIDs[0] != f.id("quad9-dns") || f.names(req.ComparisonTargetIDs) != "cloudflare-dns,google-dns" {
			t.Errorf("targets %s, comparison %s", f.names(req.TargetIDs), f.names(req.ComparisonTargetIDs))
		}
		if !reflect.DeepEqual(req.AffectedASNs, []uint32{3320}) || !reflect.DeepEqual(req.AffectedCountries, []string{"DE"}) {
			t.Errorf("area: %v %v", req.AffectedASNs, req.AffectedCountries)
		}
	})

	t.Run("a group without targets", func(t *testing.T) {
		req := build(f.oneGroup(t, providerDown("examplecloud", minor)), f.wc, nil, cfg)
		if len(req.TargetIDs) != 0 || len(req.ComparisonTargetIDs) != 0 {
			t.Errorf("request %+v", req)
		}
	})

	t.Run("the area is capped", func(t *testing.T) {
		var asns []uint32
		var ccs []string
		for i := 0; i < 30; i++ {
			asns = append(asns, uint32(65000+i))
			ccs = append(ccs, fmt.Sprintf("%c%c", 'A'+i/26, 'A'+i%26))
		}
		req := build(f.oneGroup(t, f.targetDown("quad9-dns", "dns", minor, seen(40, 60, 30, 30, 30, 30), inASNs(asns...), inCountries(ccs...))), f.wc, nil, cfg)
		if len(req.AffectedASNs) != 20 || len(req.AffectedCountries) != 20 || req.AffectedASNs[0] != 65000 || req.AffectedCountries[0] != "AA" {
			t.Errorf("area: %d networks, %d countries", len(req.AffectedASNs), len(req.AffectedCountries))
		}
	})

	t.Run("measurement types", func(t *testing.T) {
		tests := []struct {
			name  string
			anoms []anomaly.Anomaly
			want  string
		}{
			{"DNS failures", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor)}, "dns,ping,traceroute"},
			{"HTTP failures", []anomaly.Anomaly{f.targetDown("example-shop", "http", minor)}, "tcp,tls,http,traceroute"},
			{"TLS failures", []anomaly.Anomaly{f.targetDown("example-shop", "tls", minor)}, "tcp,tls,http,traceroute"},
			{"TCP failures", []anomaly.Anomaly{f.targetDown("example-shop", "tcp", minor)}, "tcp,tls,http,traceroute"},
			{"ping failures", []anomaly.Anomaly{f.targetDown("example-games", "ping", minor)}, "ping,traceroute"},
			{"latency", []anomaly.Anomaly{f.targetLatency("example-shop", "http", minor, 25, 60)}, "ping,traceroute"},
			{"packet loss", []anomaly.Anomaly{f.targetLoss("example-games", minor, 0.5, 12)}, "ping,traceroute"},
			{"IPv6 divergence of DNS", []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 6, minor)}, "dns,ping,traceroute"},
			{"DNS and HTTP in one group", []anomaly.Anomaly{observerASN(3320, minor, forTarget(f.id("quad9-dns")), ofType("dns")),
				observerASN(3320, minor, forTarget(f.id("example-shop")), ofType("http")),
				observerASN(3320, minor, forTarget(f.id("example-games")), ofType("ping"))}, "dns,tcp,tls,http,ping,traceroute"},
			{"pooled failures without a type", []anomaly.Anomaly{observerASN(3320, minor)}, "ping,traceroute"},
			{"node dropout", []anomaly.Anomaly{dropout(anomaly.ScopeASN, "3320", 4, 5)}, "ping,traceroute"},
		}
		for _, tt := range tests {
			if got := strings.Join(diagnosticTypes(f.oneGroup(t, tt.anoms...)), ","); got != tt.want {
				t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
			}
		}
	})
}
