package incidents

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

const telekom = "AS3320 Deutsche Telekom AG"

// textCase is one group with the texts the engine must generate for it. The
// expected strings were generated once and read for sense, they are the
// copy a user sees.
type textCase struct {
	name         string
	anoms        []anomaly.Anomaly
	title        string
	observations []string
	hypotheses   []string // "rule: text"
}

func textCases(f *fix) []textCase {
	quad9 := f.ids("quad9-dns")
	wide := []mod{seen(28, 40, 12, 12, 8, 8), peak(28, 40, 12), effect(0.7), outage()}
	some := []mod{seen(20, 40, 10, 12, 6, 8), effect(0.4)}
	few := []mod{seen(6, 40, 3, 12, 2, 8), effect(0.2)}
	run := func(failed, total uint64) mod { return counts(failed, total, at(5), at(15)) }
	var everything []anomaly.Anomaly
	for _, tg := range f.w.Targets {
		everything = append(everything, f.targetDown(tg.Slug, tg.Types[0], anomaly.SeverityMajor, append(wide, run(70, 100))...))
	}
	lag := platformAnom("derived", "ingest_lag", "volume_collapse")
	lag.Details.Platform.IngestLagSec, lag.Details.Platform.VolumeRatio = 420, ptr(0.12)
	offline := platformAnom("derived", "mass_offline")
	offline.Details.Platform.NodesOffline, offline.Details.Platform.NodesTotal = 14, 40
	originChange := routingEvent(anomaly.KindBGPOriginChange, "192.0.2.0/24", 64999, 19281, func(a *anomaly.Anomaly) { a.Details.Routing.PeersSeen = 14 })
	withdrawal := routingEvent(anomaly.KindBGPMassWithdrawal, "192.0.2.0/24", 19281, 0, relatedTo(quad9), func(a *anomaly.Anomaly) {
		a.Details.Routing.Summary = "38 of 40 peers withdrew the prefix."
	})

	return []textCase{
		{name: "DNS resolver, outage seen from every network",
			anoms: []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", anomaly.SeverityCritical, append(wide, run(476, 680),
				errorClasses(map[string]uint64{"dns_timeout": 190, "dns_servfail": 12, "": 3}))...)},
			title: "DNS resolver Quad9: queries failing",
			observations: []string{
				"DNS queries to Quad9 failed for 70 % of 680 measurements between 12:05 and 12:15 UTC. At the peak, 28 of 40 nodes in 12 networks saw failures.",
				"Most common failure types in the last window: DNS timeouts (190), SERVFAIL answers (12).",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 12 independent networks in 8 countries, which suggests a problem at Quad9 or close to it rather than in the access networks.",
				"dns_timeouts: Most failed DNS queries are timeouts, which suggests the resolver is not reachable or not answering.",
			}},
		{name: "DNS resolver, degraded from a few networks",
			anoms: []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, append(few, run(31, 420),
				errorClasses(map[string]uint64{"dns_servfail": 9, "dns_timeout": 2}))...)},
			title: "DNS resolver Quad9: elevated failure rate",
			observations: []string{
				"DNS queries to Quad9 failed for 7.4 % of 420 measurements between 12:05 and 12:15 UTC. At the peak, 6 of 40 nodes in 3 networks saw failures.",
				"Most common failure types in the last window: SERVFAIL answers (9), DNS timeouts (2).",
			},
			hypotheses: []string{
				"partial: Only 3 of 12 observing networks are affected, which suggests a partial or regional problem rather than one that affects all users of Quad9.",
				"dns_servfail: Most failed DNS queries are SERVFAIL answers, which suggests the resolver is reachable but cannot resolve names.",
			}},
		{name: "one network fails everything",
			anoms: []anomaly.Anomaly{
				observerASN(3320, anomaly.SeverityMajor, label(telekom), seen(5, 5, 1, 1, 1, 1), outage(), run(900, 1000),
					failingTargets(3, f.ids("quad9-dns", "cloudflare-dns", "examplecloud-eu")...)),
				observerASN(3320, informational, label(telekom), forTarget(quad9[0]), ofType("dns"), seen(5, 5, 1, 1, 1, 1), run(45, 50)),
				observerASN(3320, informational, label(telekom), forTarget(f.id("example-games")), ofType("ping"), ipVersion(6), seen(4, 5, 1, 1, 1, 1), run(32, 40)),
			},
			title: telekom + ": connectivity problems seen from inside the network",
			observations: []string{
				"Nodes in " + telekom + " failed 90 % of 1000 measurements to 3 targets in 3 networks between 12:05 and 12:15 UTC. At the peak, 5 of 5 nodes there were affected.",
				"From " + telekom + ", IPv6 pings to Example Games failed for 80 % of 40 measurements between 12:05 and 12:15 UTC.",
				"From " + telekom + ", DNS queries to Quad9 failed for 90 % of 50 measurements between 12:05 and 12:15 UTC.",
			},
			hypotheses: []string{
				"limited_to_asn: The pattern is limited to nodes in " + telekom + ", which suggests a problem in or near that network.",
			}},
		{name: "one country, several networks",
			anoms: []anomaly.Anomaly{observerCountry("DE", anomaly.SeverityMajor, label("Germany (DE)"), seen(9, 12, 3, 3, 1, 1),
				inASNs(3320, 3209, 24940), run(310, 900))},
			title: "Germany (DE): connectivity problems across several networks",
			observations: []string{
				"Nodes in Germany (DE) failed 34 % of 900 measurements between 12:05 and 12:15 UTC. At the peak, 9 of 12 nodes there were affected.",
			},
			hypotheses: []string{
				"limited_to_country: The pattern is limited to nodes in Germany (DE), across 3 networks, which suggests a regional problem.",
			}},
		{name: "nodes of one country went offline",
			anoms: []anomaly.Anomaly{dropout(anomaly.ScopeCountry, "DE", 8, 12, label("Germany (DE)"))},
			title: "Germany (DE): nodes went offline together",
			observations: []string{
				"8 of 12 nodes in Germany (DE) went offline within 10 minutes.",
			},
			hypotheses: []string{
				"limited_to_country: The pattern is limited to nodes in Germany (DE), which suggests a regional problem.",
				"dropout_only: Nodes going offline is missing data, not proof of an outage. The network may be down, or the nodes may have lost contact for another reason.",
			}},
		{name: "nodes of one network went offline",
			anoms: []anomaly.Anomaly{dropout(anomaly.ScopeASN, "3320", 1, 1, func(a *anomaly.Anomaly) { a.Details.Dropout = nil })},
			title: "AS3320: nodes went offline together",
			observations: []string{
				"1 of 1 node in AS3320 went offline together.",
			},
			hypotheses: []string{
				"limited_to_asn: The pattern is limited to nodes in AS3320, which suggests a problem in or near that network.",
				"dropout_only: Nodes going offline is missing data, not proof of an outage. The network may be down, or the nodes may have lost contact for another reason.",
			}},
		{name: "elevated latency",
			anoms: []anomaly.Anomaly{f.targetLatency("example-games", "ping", minor, 30, 54, append(some, onset(at(5)))...)},
			title: "Example Games: elevated latency",
			observations: []string{
				"Median latency to Example Games rose from 30 ms to 54 ms (+80 %), seen from 20 of 40 nodes in 10 networks since 12:05 UTC.",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 10 independent networks in 6 countries, which suggests a problem at Example Games or close to it rather than in the access networks.",
				"latency_without_loss: Latency is elevated without additional failures or packet loss, which suggests congestion or a longer path rather than an outage.",
			}},
		{name: "elevated latency from inside one network",
			anoms: []anomaly.Anomaly{anom(anomaly.FamilyLatency, anomaly.KindLatencyShift, anomaly.ScopeASN, "3320", minor, label(telekom),
				latencyShift(8.4, 21.5), seen(4, 5, 1, 1, 1, 1), onset(at(5)))},
			title: telekom + ": elevated latency from inside the network",
			observations: []string{
				"Median latency from " + telekom + " rose from 8.4 ms to 22 ms (+156 %), seen from 4 of 5 nodes in 1 network since 12:05 UTC.",
			},
			hypotheses: []string{
				"limited_to_asn: The pattern is limited to nodes in " + telekom + ", which suggests a problem in or near that network.",
			}},
		{name: "packet loss",
			anoms: []anomaly.Anomaly{f.targetLoss("example-games", minor, 0.5, 12, append(some, onset(at(5)))...)},
			title: "Example Games: packet loss",
			observations: []string{
				"Packet loss to Example Games rose from 0.5 % to 12 %, seen from 20 of 40 nodes in 10 networks since 12:05 UTC.",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 10 independent networks in 6 countries, which suggests a problem at Example Games or close to it rather than in the access networks.",
			}},
		{name: "only IPv6 fails",
			anoms: []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 6, anomaly.SeverityMajor, append(some, run(180, 600), byIPVersion(3, 300, 180, 300))...)},
			title: "Quad9: failing over IPv6",
			observations: []string{
				"IPv6 DNS queries to Quad9 failed for 60 % of 300 measurements, while IPv4 failed for 1 % of 300, between 12:05 and 12:15 UTC.",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 10 independent networks in 6 countries, which suggests a problem at Quad9 or close to it rather than in the access networks.",
				"ipv6_only: IPv4 works while IPv6 fails, which suggests a problem on the IPv6 path or at the IPv6 address of the service.",
			}},
		{name: "only IPv4 fails, no numbers per family",
			anoms: []anomaly.Anomaly{f.divergence("examplecdn-edge", "http", 4, anomaly.SeverityMajor, append(some, run(120, 300))...)},
			title: "ExampleCDN Edge: failing over IPv4",
			observations: []string{
				"IPv4 HTTP requests to ExampleCDN Edge failed for 40 % of 300 measurements between 12:05 and 12:15 UTC, while IPv6 kept working.",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 10 independent networks in 6 countries, which suggests a problem at ExampleCDN Edge or close to it rather than in the access networks.",
				"ipv4_only: IPv6 works while IPv4 fails, which suggests a problem on the IPv4 path or at the IPv4 address of the service.",
			}},
		{name: "TLS handshakes fail",
			anoms: []anomaly.Anomaly{f.targetDown("example-shop", "tls", anomaly.SeverityMajor, append(wide, run(398, 400),
				errorClasses(map[string]uint64{"tls_cert_expired": 198}))...)},
			title: "Example Shop: TLS handshakes failing",
			observations: []string{
				"TLS handshakes to Example Shop failed for 100 % of 400 measurements between 12:05 and 12:15 UTC. At the peak, 28 of 40 nodes in 12 networks saw failures.",
				"Most common failure types in the last window: expired certificates (198).",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 12 independent networks in 8 countries, which suggests a problem at Example Shop or close to it rather than in the access networks.",
			}},
		{name: "service not reachable",
			anoms: []anomaly.Anomaly{f.targetDown("example-shop", "http", anomaly.SeverityMajor, append(wide, run(300, 400),
				errorClasses(map[string]uint64{"timeout": 90, "connection_refused": 40, "http_status": 12, "connection_reset": 3}))...)},
			title: "Example Shop: not reachable from several networks",
			observations: []string{
				"HTTP requests to Example Shop failed for 75 % of 400 measurements between 12:05 and 12:15 UTC. At the peak, 28 of 40 nodes in 12 networks saw failures.",
				"Most common failure types in the last window: timeouts (90), refused connections (40), HTTP error statuses (12).",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 12 independent networks in 8 countries, which suggests a problem at Example Shop or close to it rather than in the access networks.",
			}},
		{name: "two targets of one provider",
			anoms: []anomaly.Anomaly{
				f.targetDown("examplecloud-eu", "http", anomaly.SeverityModerate, append(some, run(120, 400))...),
				f.targetDown("examplecloud-us", "http", anomaly.SeverityModerate, append(some, run(96, 400), detected(at(6)))...)},
			title: "ExampleCloud (2 targets): elevated failure rate",
			observations: []string{
				"HTTP requests to ExampleCloud EU failed for 30 % of 400 measurements between 12:05 and 12:15 UTC. At the peak, 20 of 40 nodes in 10 networks saw failures.",
				"HTTP requests to ExampleCloud US failed for 24 % of 400 measurements between 12:05 and 12:15 UTC. At the peak, 20 of 40 nodes in 10 networks saw failures.",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 10 independent networks in 6 countries, which suggests a problem at ExampleCloud (2 targets) or close to it rather than in the access networks.",
				"provider_wide: 2 of 3 monitored targets of ExampleCloud are affected at the same time, which suggests a problem at the provider rather than at a single service.",
			}},
		{name: "every monitored target",
			anoms: everything,
			title: "Widespread failures across 10 monitored targets",
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 12 independent networks in 8 countries and affects 10 monitored targets, which suggests a widespread problem rather than a problem at a single service.",
			}},
		{name: "origin change on a related prefix",
			anoms: []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", anomaly.SeverityMajor, append(wide, run(476, 680))...), originChange},
			title: "Quad9: problems with a concurrent origin change on a related prefix",
			observations: []string{
				"DNS queries to Quad9 failed for 70 % of 680 measurements between 12:05 and 12:15 UTC. At the peak, 28 of 40 nodes in 12 networks saw failures.",
				"A routing event was observed for prefix 192.0.2.0/24: bgp origin change (origin AS64999, previously AS19281, seen by 14 peers).",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 12 independent networks in 8 countries, which suggests a problem at Quad9 or close to it rather than in the access networks.",
				"origin_change: The origin of 192.0.2.0/24 changed from AS19281 to AS64999 at about the same time. This can be a hijack or a legitimate change. It is not confirmed.",
			}},
		{name: "mass withdrawal, path changes and a status page event",
			anoms: []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", anomaly.SeverityMajor, append(wide, run(476, 680))...), withdrawal,
				pathChange(anomaly.ScopeTarget, quad9[0].String(), 8, 20),
				statusPage("quad9", "Quad9", "Resolver issues in Europe", "investigating", "https://status.quad9.test/incidents/1")},
			title: "Quad9: problems with a concurrent routing change",
			observations: []string{
				"DNS queries to Quad9 failed for 70 % of 680 measurements between 12:05 and 12:15 UTC. At the peak, 28 of 40 nodes in 12 networks saw failures.",
				// Supporting signals follow in the order of their fingerprints: status page, paths, routing.
				"Quad9 reports on its status page: \"Resolver issues in Europe\" (status: investigating).",
				"8 of 20 measured paths to Quad9 changed to an AS path not seen in the previous 7 days.",
				"A routing event was observed for prefix 192.0.2.0/24: 38 of 40 peers withdrew the prefix (origin AS19281).",
			},
			hypotheses: []string{
				"seen_from_many_networks: The problem is seen from 12 independent networks in 8 countries, which suggests a problem at Quad9 or close to it rather than in the access networks.",
				"routing_change: A routing change on a related prefix (192.0.2.0/24) was observed at about the same time. It may be related. This is not confirmed.",
			}},
		{name: "platform: ingest lag and volume collapse",
			anoms: []anomaly.Anomaly{lag},
			title: "Measurement platform: ingest lag, measurement volume collapsed",
			observations: []string{
				"Measurement platform: the newest measurement is 420 s old, measurement volume is at 12 % of the expected volume. Conclusions about the Internet are paused.",
			}},
		{name: "platform: many nodes offline",
			anoms: []anomaly.Anomaly{offline},
			title: "Measurement platform: many nodes offline at once",
			observations: []string{
				"Measurement platform: 14 of 40 nodes went offline at once. Conclusions about the Internet are paused.",
			}},
	}
}

func TestGeneratedTexts(t *testing.T) {
	f := newFix()
	cfg := DefaultConfig()
	now := at(15)
	for _, tc := range textCases(f) {
		t.Run(tc.name, func(t *testing.T) {
			g := f.oneGroup(t, tc.anoms...)
			as := Assess(g, f.wc, cfg, now)
			if got := Title(g, as, f.wc); got != tc.title {
				t.Errorf("title\n got  %q\n want %q", got, tc.title)
			}
			obs := Observations(g, f.wc)
			if tc.observations != nil && !reflect.DeepEqual(obs, tc.observations) {
				t.Errorf("observations\n got  %s\n want %s", strings.Join(obs, "\n      "), strings.Join(tc.observations, "\n      "))
			}
			var hyps []string
			texts := append([]string{Title(g, as, f.wc)}, obs...)
			for _, h := range Hypotheses(g, as, f.wc, cfg) {
				hyps = append(hyps, h.Rule+": "+h.Text)
				texts = append(texts, h.Text)
				if !strings.Contains(h.Text, "suggests") && !strings.Contains(h.Text, "not confirmed") && !strings.Contains(h.Text, "not proof") {
					t.Errorf("hypothesis %s is not worded as a possibility: %q", h.Rule, h.Text)
				}
			}
			if !reflect.DeepEqual(hyps, tc.hypotheses) {
				t.Errorf("hypotheses\n got  %s\n want %s", strings.Join(hyps, "\n      "), strings.Join(tc.hypotheses, "\n      "))
			}
			for _, st := range []State{
				{Status: StatusSuspected, DetectedAt: at(5)},
				{Status: StatusConfirmed, DetectedAt: at(5), ConfirmedAt: ptr(at(8))},
				{Status: StatusMonitoring, DetectedAt: at(5), ConfirmedAt: ptr(at(8)), RecoveringSince: ptr(at(20))},
				{Status: StatusResolved, DetectedAt: at(5), ResolvedAt: ptr(at(30))},
				{Status: StatusFalsePositive, DetectedAt: at(5), ResolvedAt: ptr(at(9))},
			} {
				texts = append(texts, Summary(obs, st))
				texts = append(texts, Explanation(g, as, st, f.wc, cfg)...)
			}
			if err := checkProse(texts...); err != nil {
				t.Error(err)
			}
			// A title names what is observed, never a cause.
			for _, word := range []string{"caused", "because", "due to", "hijack", "attack"} {
				if strings.Contains(strings.ToLower(Title(g, as, f.wc)), word) {
					t.Errorf("title %q names a cause (%q)", Title(g, as, f.wc), word)
				}
			}
		})
	}
}

// Every category has a title, on both sides and for both impacts.
func TestTitleByCategory(t *testing.T) {
	f := newFix()
	target := Group{Rule: RuleTarget, Side: SideTarget, Targets: f.ids("example-shop")}
	observer := Group{Rule: RuleObserverASN, Side: SideObserver, ASN: 3320}
	tests := []struct {
		category string
		g        Group
		impact   string
		want     string
	}{
		{CategoryDNSResolverOutage, target, anomaly.ImpactOutage, "DNS resolver Example Shop: queries failing"},
		{CategoryDNSResolverOutage, target, anomaly.ImpactDegraded, "DNS resolver Example Shop: elevated failure rate"},
		{CategoryAuthoritativeDNSIssue, target, anomaly.ImpactOutage, "DNS Example Shop: queries failing"},
		{CategoryAuthoritativeDNSIssue, target, anomaly.ImpactDegraded, "DNS Example Shop: elevated failure rate"},
		{CategoryElevatedLatency, target, anomaly.ImpactDegraded, "Example Shop: elevated latency"},
		{CategoryElevatedLatency, observer, anomaly.ImpactDegraded, "AS3320: elevated latency from inside the network"},
		{CategoryPacketLoss, target, anomaly.ImpactDegraded, "Example Shop: packet loss"},
		{CategoryPacketLoss, observer, anomaly.ImpactDegraded, "AS3320: packet loss from inside the network"},
		{CategoryIPv6Connectivity, target, anomaly.ImpactDegraded, "Example Shop: failing over IPv6"},
		{CategoryIPv4Connectivity, target, anomaly.ImpactDegraded, "Example Shop: failing over IPv4"},
		{CategoryTLSInfrastructure, target, anomaly.ImpactOutage, "Example Shop: TLS handshakes failing"},
		{CategoryRoutingAnomaly, target, anomaly.ImpactOutage, "Example Shop: problems with a concurrent routing change"},
		{CategoryPotentialBGPHijack, target, anomaly.ImpactOutage, "Example Shop: problems with a concurrent origin change on a related prefix"},
		{CategoryRegionalInternetOutage, Group{Rule: RuleObserverCountry, Side: SideObserver, Country: "DE"}, anomaly.ImpactOutage,
			"DE: connectivity problems across several networks"},
		{CategoryISPOutage, observer, anomaly.ImpactOutage, "AS3320: connectivity problems seen from inside the network"},
		{CategoryISPOutage, target, anomaly.ImpactOutage, "Example Shop: not reachable from several networks"},
		{CategoryISPOutage, target, anomaly.ImpactDegraded, "Example Shop: elevated failure rate"},
		{CategoryServiceOutage, target, anomaly.ImpactOutage, "Example Shop: not reachable from several networks"},
		{CategoryServiceOutage, target, anomaly.ImpactDegraded, "Example Shop: elevated failure rate"},
		{CategoryCDNDegradation, target, anomaly.ImpactDegraded, "Example Shop: elevated failure rate"},
		{CategoryCloudRegionOutage, target, anomaly.ImpactOutage, "Example Shop: not reachable from several networks"},
		{CategoryDatacenterConnectivity, target, anomaly.ImpactOutage, "Example Shop: not reachable from several networks"},
		{CategoryGlobalInternetOutage, Group{Rule: RuleGlobal, Side: SideTarget, Targets: f.ids("example-shop", "quad9-dns")}, anomaly.ImpactOutage,
			"Widespread failures across 2 monitored targets"},
		{CategoryMeasurementInfrastructure, Group{Rule: RulePlatform, Side: SidePlatform}, anomaly.ImpactDegraded, "Measurement platform: degraded"},
	}
	for _, tt := range tests {
		g := tt.g
		g.Category = tt.category
		if got := Title(g, Assessment{Impact: tt.impact}, f.wc); got != tt.want {
			t.Errorf("%s (%s, %s): %q, want %q", tt.category, g.Side, tt.impact, got, tt.want)
		}
	}
}

func TestObservationsOrderAndLimit(t *testing.T) {
	f := newFix()
	var anoms []anomaly.Anomaly
	for i, tg := range f.w.Targets {
		anoms = append(anoms, observerASN(3320, informational, label(telekom), forTarget(tg.ID), ofType(tg.Types[0]),
			detected(at(1+i%4)), counts(9, 10, at(1), at(5))))
	}
	for _, typ := range []string{"dns", "http", "tcp"} {
		anoms = append(anoms, observerASN(3320, informational, label(telekom), forTarget(f.id("example-shop")), ofType(typ), ipVersion(6),
			counts(9, 10, at(1), at(5))))
	}
	pooled := observerASN(3320, anomaly.SeverityMajor, label(telekom), detected(at(9)), counts(90, 100, at(1), at(5)),
		errorClasses(map[string]uint64{"timeout": 12}))
	g := f.oneGroup(t, append(anoms, pooled, pathChange(anomaly.ScopeASN, "3320", 6, 30))...)
	obs, locs := observations(g, f.wc)
	for i := range obs {
		collectText(t, obs[i], locs[i])
	}
	if len(obs) != 13 {
		t.Fatalf("%d observations:\n%s", len(obs), strings.Join(obs, "\n"))
	}
	// The pooled anomaly comes first although it was detected last.
	if obs[0] != "Nodes in "+telekom+" failed 90 % of 100 measurements between 12:01 and 12:05 UTC." {
		t.Errorf("first observation: %q", obs[0])
	}
	for i := 1; i < 10; i++ {
		if !strings.HasPrefix(obs[i], "From "+telekom+", ") {
			t.Errorf("observation %d: %q", i, obs[i])
		}
	}
	want := []string{
		"4 further anomalies are linked as evidence.",
		"Most common failure types in the last window: timeouts (12).",
		"6 of 30 measured paths from AS3320 changed to an AS path not seen in the previous 7 days.",
	}
	if !reflect.DeepEqual(obs[10:], want) {
		t.Errorf("tail\n got  %s\n want %s", strings.Join(obs[10:], "\n      "), strings.Join(want, "\n      "))
	}
	if err := checkProse(obs...); err != nil {
		t.Error(err)
	}
}

func TestObservationFor(t *testing.T) {
	f := newFix()
	quad9 := f.id("quad9-dns")
	unknown := "0b0b0b0b-1111-4222-8333-444444444444"
	loss := 3.26
	tests := []struct {
		name string
		a    anomaly.Anomaly
		want string
	}{
		{"window counts when nothing cumulative is known", f.targetDown("quad9-dns", "dns", minor, func(a *anomaly.Anomaly) {
			a.Details.Observed = &anomaly.Observed{Total: 80, Failed: 20}
		}), "DNS queries to Quad9 failed for 25 % of 80 measurements between 12:00 and 12:05 UTC."},
		{"coverage of the window when no peak is known", f.targetDown("quad9-dns", "dns", minor, seen(1, 40, 1, 12, 1, 8), counts(4, 80, at(5), at(15))),
			"DNS queries to Quad9 failed for 5 % of 80 measurements between 12:05 and 12:15 UTC. At the peak, 1 of 40 nodes in 1 network saw failures."},
		{"a range over midnight carries the date", f.targetDown("quad9-dns", "dns", minor, counts(40, 80, at(-30), at(12*60+10))),
			"DNS queries to Quad9 failed for 50 % of 80 measurements between 2026-11-18 11:30 and 2026-11-19 00:10 UTC."},
		{"IPv4 only", f.targetDown("example-games", "ping", minor, ipVersion(4), counts(40, 80, at(5), at(15))),
			"IPv4 pings to Example Games failed for 50 % of 80 measurements between 12:05 and 12:15 UTC."},
		{"unknown type and unknown target", anom(anomaly.FamilyAvailability, anomaly.KindSuccessRateDrop, anomaly.ScopeTarget, unknown, minor, counts(40, 80, at(5), at(15))),
			"Measurements to target 0b0b0b0b failed for 50 % of 80 measurements between 12:05 and 12:15 UTC."},
		{"provider", providerDown("examplecloud", minor, counts(40, 80, at(5), at(15))),
			"Measurements to ExampleCloud failed for 50 % of 80 measurements between 12:05 and 12:15 UTC."},
		{"no measurements at all", f.targetDown("quad9-dns", "dns", minor),
			"DNS queries to Quad9 failed for 0 % of 0 measurements between 12:00 and 12:05 UTC."},
		{"latency without numbers", anom(anomaly.FamilyLatency, anomaly.KindLatencyShift, anomaly.ScopeTarget, quad9.String(), minor, onset(at(3))),
			"Latency to Quad9 is above its baseline since 12:03 UTC."},
		{"latency that began yesterday", f.targetLatency("quad9-dns", "dns", minor, 14, 21, onset(at(-13*60))),
			"Median latency to Quad9 rose from 14 ms to 21 ms (+50 %) since 2026-11-17 23:00 UTC."},
		{"loss without a baseline", anom(anomaly.FamilyLoss, anomaly.KindLoss, anomaly.ScopeTarget, quad9.String(), minor),
			"Packet loss to Quad9 is above its baseline since 12:05 UTC."},
		{"loss below ten percent keeps one decimal", f.targetLoss("example-games", minor, 0, loss),
			"Packet loss to Example Games rose from 0 % to 3.3 % since 12:05 UTC."},
		{"routing event without details", anom(anomaly.FamilyRouting, anomaly.KindBGPEvent, anomaly.ScopePrefix, "192.0.2.0/24", informational),
			"A routing event was observed on a related prefix."},
		{"routing event with its kind only", routingEvent("visibility_loss", "192.0.2.0/24", 0, 0),
			"A routing event was observed for prefix 192.0.2.0/24: visibility loss."},
		{"status page event without details", anom(anomaly.FamilyExternal, anomaly.KindExternalStatus, anomaly.ScopeProvider, "quad9", informational),
			"Quad9 reports a problem on its status page."},
		{"status page event without a status", statusPage("quad9", "", "Resolver issues", "", ""),
			"Quad9 reports on its status page: \"Resolver issues\"."},
		{"external signal for a network", externalSignal("", 3320, label("AS3320 Deutsche Telekom AG")),
			"IODA reports an outage for AS3320 Deutsche Telekom AG since 11:40 UTC."},
		{"external signal that ended", externalSignal("DE", 0, signalEnded(at(10))),
			"IODA reported an outage for DE between 11:40 and 12:10 UTC."},
		{"external traffic anomaly", externalSignal("", 13335, func(a *anomaly.Anomaly) {
			a.Details.ExternalSignal.SignalType, a.Details.ExternalSignal.SourceName = "traffic_anomaly", "Cloudflare Radar"
		}), "Cloudflare Radar reports a traffic anomaly for AS13335 since 11:40 UTC."},
		{"path changes without numbers", anom(anomaly.FamilyPath, anomaly.KindPathChange, anomaly.ScopeTarget, quad9.String(), informational),
			"Several traceroute paths to Quad9 changed."},
		{"platform without details", anom(anomaly.FamilyPlatform, anomaly.KindMeasurementInfrastructure, anomaly.ScopeGlobal, "platform", minor),
			"The measurement platform reports a problem."},
		{"platform: ingest stalled", func() anomaly.Anomaly {
			a := platformAnom("platform_health", "ingest_stalled")
			a.Details.Platform.IngestLagSec = 1260
			return a
		}(), "Measurement platform: the newest measurement is 1260 s old. Conclusions about the Internet are paused."},
		{"a family the texts do not know", anom(anomaly.FamilyCoverage, anomaly.KindCoverageDrop, anomaly.ScopeTarget, quad9.String(), minor),
			"An anomaly of kind coverage drop was detected for Quad9."},
	}
	for _, tt := range tests {
		got := ObservationFor(tt.a, f.wc)
		if got != tt.want {
			t.Errorf("%s\n got  %q\n want %q", tt.name, got, tt.want)
		}
		// A family without template has no key, the client shows English.
		if loc := ObservationTextFor(tt.a, f.wc); tt.a.Details.Family == anomaly.FamilyCoverage {
			if loc != nil {
				t.Errorf("%s: key %s for a family without template", tt.name, loc.Key)
			}
		} else {
			collectText(t, got, loc)
		}
		if err := checkProse(got); err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

func TestStatusPageCause(t *testing.T) {
	f := newFix()
	down := f.targetDown("quad9-dns", "dns", minor)
	tests := []struct {
		name string
		c    []anomaly.Anomaly
		want *string
	}{
		{"no status page event", nil, nil},
		{"routing events are not a cause", []anomaly.Anomaly{routingEvent(anomaly.KindBGPOriginChange, "192.0.2.0/24", 19281, 64999)}, nil},
		{"an event without a title is not quoted", []anomaly.Anomaly{statusPage("quad9", "Quad9", "", "investigating", "https://status.quad9.test/")}, nil},
		{"title, provider and URL", []anomaly.Anomaly{statusPage("quad9", "Quad9", "Resolver issues in Europe", "investigating", "https://status.quad9.test/incidents/1")},
			ptr(`"Resolver issues in Europe" (source: status page of Quad9, https://status.quad9.test/incidents/1)`)},
		{"without a URL and a provider name", []anomaly.Anomaly{statusPage("quad9", "", "Resolver issues", "", "")},
			ptr(`"Resolver issues" (source: status page of quad9)`)},
		{"a signal of an external observatory is not a cause", []anomaly.Anomaly{externalSignal("", 19281)}, nil},
	}
	for _, tt := range tests {
		g := f.oneGroup(t, append([]anomaly.Anomaly{down}, tt.c...)...)
		got := StatusPageCause(g)
		if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, deref(got), deref(tt.want))
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestSummary(t *testing.T) {
	obs := []string{"DNS queries to Quad9 failed for 70 % of 680 measurements between 12:05 and 12:15 UTC.", "second"}
	tests := []struct {
		st   State
		obs  []string
		want string
	}{
		{State{Status: StatusSuspected}, obs, obs[0] + " Not confirmed yet."},
		{State{Status: StatusInvestigating}, obs, obs[0] + " Not confirmed yet."},
		{State{Status: StatusConfirmed, ConfirmedAt: ptr(at(8))}, obs, obs[0] + " Confirmed at 12:08 UTC."},
		{State{Status: StatusConfirmed}, obs, obs[0] + " Confirmed."},
		{State{Status: StatusMonitoring, RecoveringSince: ptr(at(20))}, obs, obs[0] + " No further signals since 12:20 UTC. The recovery is being watched."},
		{State{Status: StatusMonitoring}, obs, obs[0] + " No further signals. The recovery is being watched."},
		{State{Status: StatusResolved, ResolvedAt: ptr(at(30))}, obs, obs[0] + " Resolved at 12:30 UTC."},
		{State{Status: StatusResolved}, obs, obs[0] + " Resolved."},
		{State{Status: StatusFalsePositive, ResolvedAt: ptr(at(9))}, obs, obs[0] + " Closed as a false positive."},
		{State{Status: StatusSuspected}, nil, "Not confirmed yet."},
	}
	for _, tt := range tests {
		if got := Summary(tt.obs, tt.st); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.st.Status, got, tt.want)
		}
	}
}

func TestExplanation(t *testing.T) {
	f := newFix()
	cfg := DefaultConfig()
	now := at(15)

	t.Run("target, not confirmed", func(t *testing.T) {
		g := f.oneGroup(t, f.targetDown("quad9-dns", "dns", anomaly.SeverityCritical, seen(28, 40, 12, 12, 8, 8), effect(0.7), outage(), onset(at(5)),
			explained("success_rate_below_baseline", "The success rate of 30 % over 5 minutes is below the lower bound of 97 %.")))
		got := Explanation(g, Assess(g, f.wc, cfg, now), State{Status: StatusSuspected, DetectedAt: at(7)}, f.wc, cfg)
		want := []string{
			"Detector dns_failure (Quad9): The success rate of 30 % over 5 minutes is below the lower bound of 97 %.",
			"Correlation rule target: at least one open anomaly of severity minor or higher for the target, seen from independent networks.",
			"Category dns_resolver_outage (rule target_category): chosen from the category of the affected targets.",
			"Not confirmed. The rule needs at least 180 s since detection and 12 independent affected networks (required: 3).",
			"Confidence 0.84 = 0.40*1.00 (independent perspectives) + 0.20*0.70 (effect size) + 0.15*1.00 (duration) + 0.10*0.00 (corroboration) + 0.15*1.00 (coverage and data quality).",
			"Severity critical: score 1.30 = 1.00 (impact) * (0.4 + 0.6*1.00 breadth) * 1.30 (priority). Thresholds: critical 0.85, major 0.60, moderate 0.35, minor 0.10.",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("explanation\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
		}
	})

	t.Run("observer network, confirmed, informational cap", func(t *testing.T) {
		var anoms []anomaly.Anomaly
		for _, slug := range []string{"quad9-dns", "cloudflare-dns", "google-dns"} {
			anoms = append(anoms, observerASN(3320, informational, label(telekom), forTarget(f.id(slug)), ofType("dns"),
				seen(5, 5, 1, 1, 1, 1), effect(0.9), onset(at(5)), explained("single_network_pattern", "")))
		}
		g := f.oneGroup(t, anoms...)
		got := Explanation(g, Assess(g, f.wc, cfg, now), State{Status: StatusConfirmed, DetectedAt: at(7), ConfirmedAt: ptr(at(10))}, f.wc, cfg)
		want := []string{
			"Correlation rule observer_asn: a pooled anomaly of severity minor or higher for one network, or anomalies for at least 3 distinct targets seen from it.",
			"Category isp_outage (rule observer_asn): the problem is seen from inside one network.",
			"Confirmed at 12:10 UTC. The rule needs at least 180 s since detection and 5 affected nodes (required: 3) and failing targets in 3 distinct networks (required: 3).",
			"Confidence 0.45 = 0.40*0.80 (independent perspectives) + 0.20*0.90 (effect size) + 0.15*1.00 (duration) + 0.10*0.00 (corroboration) + 0.15*0.50 (coverage and data quality). Capped at 0.45 because all primary anomalies are informational.",
			"Severity moderate: score 0.48 = 0.60 (impact) * (0.4 + 0.6*1.00 breadth) * 0.80 (priority). Thresholds: critical 0.85, major 0.60, moderate 0.35, minor 0.10.",
		}
		if len(got) != 8 || !reflect.DeepEqual(got[3:], want) {
			t.Errorf("explanation\n got  %s\n want (after three detector lines) %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
		}
		for i, slug := range []string{"Cloudflare DNS", "Google Public DNS", "Quad9"} {
			line := "Detector success_rate_drop (" + telekom + ", " + slug + "): rule single_network_pattern."
			found := false
			for _, l := range got[:min(3, len(got))] {
				found = found || l == line
			}
			if !found {
				t.Errorf("detector line %d missing: %q in\n%s", i, line, strings.Join(got, "\n"))
			}
		}
	})

	t.Run("latency cap and platform", func(t *testing.T) {
		g := f.oneGroup(t, f.targetLatency("quad9-dns", "dns", minor, 14, 25, seen(28, 40, 12, 12, 8, 8), effect(0.8), onset(at(5))))
		got := Explanation(g, Assess(g, f.wc, cfg, now), State{Status: StatusSuspected}, f.wc, cfg)
		wantSeverity := "Severity minor: score 0.39 = 0.30 (impact) * (0.4 + 0.6*1.00 breadth) * 1.30 (priority). Thresholds: critical 0.85, major 0.60, moderate 0.35, minor 0.10. Capped at minor because only latency is affected."
		if got[len(got)-1] != wantSeverity {
			t.Errorf("severity line %q", got[len(got)-1])
		}
		if want := "Category elevated_latency (rule latency_without_loss): latency rose without failing measurements or packet loss."; got[2] != want {
			t.Errorf("category line %q", got[2])
		}

		p := f.oneGroup(t, platformAnom("platform_health", "ingest_stalled"))
		p.Primary[0].Details.Rule, p.Primary[0].Details.Explanation = "ingest_lag", "The newest measurement is 1260 s old, the limit is 300 s."
		got = Explanation(p, Assess(p, f.wc, cfg, now), State{Status: StatusSuspected}, f.wc, cfg)
		want := []string{
			"Detector measurement_infrastructure (platform): The newest measurement is 1260 s old, the limit is 300 s.",
			"Correlation rule platform: an open measurement_infrastructure anomaly.",
			"Category measurement_infrastructure (rule platform): the platform itself is affected.",
			"Not confirmed. The rule needs at least 180 s since detection and platform incidents need the minimum duration only.",
			"Confidence 0.90: fixed value for platform incidents.",
			"Severity moderate: fixed rule for platform incidents.",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("platform\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
		}
	})

	t.Run("every correlation and category rule has a sentence", func(t *testing.T) {
		for _, rule := range []string{RulePlatform, RuleObserverASN, RuleObserverCountry, RuleTarget, RuleProvider, RuleGlobal} {
			s := correlationRuleText(Group{Rule: rule}, cfg)
			if !strings.HasPrefix(s, "Correlation rule "+rule+": ") || checkProse(s) != nil {
				t.Errorf("rule %s: %q", rule, s)
			}
		}
		if got, want := correlationRuleText(Group{Rule: RuleProvider}, cfg),
			"Correlation rule provider: an open provider anomaly, or anomalies for at least 2 targets of one provider that are at least 50 % of its monitored targets."; got != want {
			t.Errorf("provider rule %q", got)
		}
		if got, want := correlationRuleText(Group{Rule: RuleGlobal}, cfg),
			"Correlation rule global: anomalies for at least 10 targets, at least 50 % of all monitored targets, from at least 3 providers."; got != want {
			t.Errorf("global rule %q", got)
		}
		generic := "chosen from the category of the affected targets"
		for _, rule := range []string{"platform", "global", "observer_asn", "observer_country", "origin_change_on_related_prefix",
			"routing_event_on_related_prefix", "only_ipv6_affected", "only_ipv4_affected", "loss_without_failures", "latency_without_loss",
			"tls_failures_only"} {
			s := categoryRuleText(Group{Category: "x", CategoryRule: rule}, cfg)
			if strings.Contains(s, generic) || checkProse(s) != nil {
				t.Errorf("category rule %s has no sentence of its own: %q", rule, s)
			}
		}
		if got, want := categoryRuleText(Group{Category: CategoryIPv6Connectivity, CategoryRule: "only_ipv6_affected"}, cfg),
			"Category ipv6_connectivity (rule only_ipv6_affected): IPv6 fails while the IPv4 failure share is at most 10 %."; got != want {
			t.Errorf("ipv6 rule %q", got)
		}
	})
}

// A global group seen from a minority of the networks is worded as a
// regional problem, with the targets named as a number.
func TestHypothesesGlobalSeenFromFewNetworks(t *testing.T) {
	f := newFix()
	var anoms []anomaly.Anomaly
	for _, tg := range f.w.Targets {
		anoms = append(anoms, f.targetDown(tg.Slug, tg.Types[0], minor, seen(6, 40, 3, 12, 2, 8)))
	}
	g := f.oneGroup(t, anoms...)
	hyps := Hypotheses(g, Assess(g, f.wc, DefaultConfig(), at(15)), f.wc, DefaultConfig())
	want := "Only 3 of 12 observing networks see the failures of 10 monitored targets, which suggests a regional problem rather than a global one."
	if len(hyps) != 1 || hyps[0].Rule != "partial" || hyps[0].Text != want {
		t.Errorf("hypotheses %+v", hyps)
	}
	for _, h := range hyps {
		collectText(t, h.Text, h.Loc)
	}
}
