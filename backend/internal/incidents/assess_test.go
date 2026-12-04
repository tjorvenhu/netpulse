package incidents

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// oneGroup correlates the anomalies with the default settings and expects
// exactly one group.
func (f *fix) oneGroup(t *testing.T, anoms ...anomaly.Anomaly) Group {
	t.Helper()
	groups := Correlate(anoms, f.wc, nil, DefaultConfig())
	if len(groups) != 1 {
		t.Fatalf("want one group, got %v", f.describeAll(groups))
	}
	return groups[0]
}

func TestAssessConfidenceTerms(t *testing.T) {
	f := newFix()
	quad9 := f.ids("quad9-dns")
	now := at(15)
	wide := []mod{seen(28, 40, 12, 12, 8, 8), effect(0.7), outage(), onset(at(5))}
	narrow := []mod{seen(4, 20, 2, 10, 1, 5), effect(0.3), weakNodes(1), onset(now.Add(-150 * time.Second))}
	routing := routingEvent(anomaly.KindBGPEvent, "192.0.2.0/24", 64999, 0, relatedTo(quad9))
	routing2 := routingEvent(anomaly.KindBGPEvent, "198.51.100.0/24", 64999, 0, relatedTo(quad9))
	external := statusPage("quad9", "Quad9", "Resolver issues", "investigating", "")
	path := pathChange(anomaly.ScopeTarget, quad9[0].String(), 8, 20)

	tests := []struct {
		name  string
		anoms []anomaly.Anomaly
		want  ConfidenceTerms
		conf  float64
	}{
		// P = 0.6*min(1, 12/5) + 0.2*min(1, 8/3) + 0.2*12/12, D = 600 s / 600 s, Q = min(1, 40/10) * 28/28.
		{"seen from every network", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", anomaly.SeverityCritical, wide...)},
			ConfidenceTerms{Perspectives: 1, Effect: 0.7, Duration: 1, Quality: 1}, 0.84},
		// P = 0.6*2/5 + 0.2*1/3 + 0.2*2/10, D = 150/600, Q = min(1, 20/10) * 3/4.
		{"seen from two networks, one weak node", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...)},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Quality: 0.75}, 0.35},
		{"routing event", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...), routing},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Corroboration: 0.5, Quality: 0.75}, 0.40},
		{"two routing events count once", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...), routing, routing2},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Corroboration: 0.5, Quality: 0.75}, 0.40},
		{"status page event", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...), external},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Corroboration: 0.5, Quality: 0.75}, 0.40},
		// A signal of an external observatory for the network of the target
		// counts like a status page event, once for both.
		{"external observatory signal", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...), externalSignal("", 19281)},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Corroboration: 0.5, Quality: 0.75}, 0.40},
		{"status page event and signal count once", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...), external, externalSignal("", 19281)},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Corroboration: 0.5, Quality: 0.75}, 0.40},
		{"path change burst", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...), path},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Corroboration: 0.3, Quality: 0.75}, 0.38},
		{"routing event and path change burst", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...), routing, path},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Corroboration: 0.8, Quality: 0.75}, 0.43},
		{"routing, status page and path change", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...), routing, external, path},
			ConfidenceTerms{Perspectives: 0.6*0.4 + 0.2/3 + 0.2*0.2, Effect: 0.3, Duration: 0.25, Corroboration: 1, Quality: 0.75}, 0.45},
		// The largest effect and the widest coverage of the group count.
		{"two anomalies of one target", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, narrow...),
			f.targetLatency("quad9-dns", "dns", minor, 14, 30, seen(20, 40, 8, 12, 4, 8), effect(0.9), onset(at(10)))},
			ConfidenceTerms{Perspectives: 0.6 + 0.2 + 0.2*8/12, Effect: 0.9, Duration: 0.5, Quality: 1}, 0.78},
		// Observer side: P = 0.5*min(1, 4/5) + 0.5*min(1, 2/5), Q = min(1, 6/10).
		{"observer network", []anomaly.Anomaly{observerASN(3320, minor, seen(4, 6, 1, 1, 1, 1), effect(0.5), onset(at(5)),
			failingTargets(2, f.ids("quad9-dns", "cloudflare-dns")...))},
			ConfidenceTerms{Perspectives: 0.6, Effect: 0.5, Duration: 1, Quality: 0.6}, 0.58},
		// Raw value 0.4*0.5 + 0.2*1 + 0.15*1 + 0.15*1 = 0.70.
		{"node dropout is capped", []anomaly.Anomaly{dropout(anomaly.ScopeCountry, "DE", 8, 12, effect(1), onset(at(5)))},
			ConfidenceTerms{Perspectives: 0.5, Effect: 1, Duration: 1, Quality: 1, Cap: 0.40, CapReason: "node dropout is the only evidence"}, 0.40},
		// Raw value 0.4*0.1 + 0.2*0.2 = 0.08: nothing to cap.
		{"node dropout below the cap", []anomaly.Anomaly{dropout(anomaly.ScopeCountry, "DE", 1, 0, effect(0.2), onset(now))},
			ConfidenceTerms{Perspectives: 0.1, Effect: 0.2, Quality: 0}, 0.08},
		// Raw value 0.4*(0.5 + 0.5*3/5) + 0.2*0.9 + 0.15*1 + 0.15*0.5 = 0.725.
		{"informational anomalies are capped", []anomaly.Anomaly{
			observerASN(3320, informational, forTarget(f.id("quad9-dns")), seen(5, 5, 1, 1, 1, 1), effect(0.9), onset(at(5))),
			observerASN(3320, informational, forTarget(f.id("cloudflare-dns")), seen(5, 5, 1, 1, 1, 1), effect(0.9), onset(at(5))),
			observerASN(3320, informational, forTarget(f.id("google-dns")), seen(5, 5, 1, 1, 1, 1), effect(0.9), onset(at(5)))},
			ConfidenceTerms{Perspectives: 0.8, Effect: 0.9, Duration: 1, Quality: 0.5, Cap: 0.45, CapReason: "all primary anomalies are informational"}, 0.45},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			as := Assess(f.oneGroup(t, tt.anoms...), f.wc, DefaultConfig(), now)
			got := as.ConfidenceTerms
			if !near(got.Perspectives, tt.want.Perspectives) || !near(got.Effect, tt.want.Effect) || !near(got.Duration, tt.want.Duration) ||
				!near(got.Corroboration, tt.want.Corroboration) || !near(got.Quality, tt.want.Quality) ||
				got.Cap != tt.want.Cap || got.CapReason != tt.want.CapReason || got.Fixed {
				t.Errorf("terms %+v, want %+v", got, tt.want)
			}
			if as.Confidence != tt.conf {
				t.Errorf("confidence %v, want %v", as.Confidence, tt.conf)
			}
			raw := weightPerspectives*got.Perspectives + weightEffect*got.Effect + weightDuration*got.Duration +
				weightCorroboration*got.Corroboration + weightQuality*got.Quality
			if got.Cap == 0 && as.Confidence != round2(raw) {
				t.Errorf("confidence %v is not the weighted sum %v", as.Confidence, raw)
			}
		})
	}
}

func TestAssessPlatform(t *testing.T) {
	f := newFix()
	withNodes := platformAnom("derived", "mass_offline")
	withNodes.Details.Platform.NodesOffline, withNodes.Details.Platform.NodesTotal = 14, 40
	tests := []struct {
		name     string
		a        anomaly.Anomaly
		conf     float64
		severity string
	}{
		{"reported by the platform", platformAnom("platform_health", "ingest_lag"), 0.90, anomaly.SeverityMinor},
		{"derived from data", platformAnom("derived", "volume_collapse"), 0.75, anomaly.SeverityMinor},
		{"ingest stalled", platformAnom("derived", "ingest_stalled"), 0.75, anomaly.SeverityModerate},
		{"two reasons", platformAnom("platform_health", "ingest_lag", "volume_collapse"), 0.90, anomaly.SeverityModerate},
		{"many nodes offline", withNodes, 0.75, anomaly.SeverityMinor},
		{"without details", anom(anomaly.FamilyPlatform, anomaly.KindMeasurementInfrastructure, anomaly.ScopeGlobal, "platform", minor), 0.75, anomaly.SeverityMinor},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			as := Assess(f.oneGroup(t, tt.a), f.wc, DefaultConfig(), at(10))
			if as.Confidence != tt.conf || as.Severity != tt.severity || as.Impact != anomaly.ImpactDegraded {
				t.Errorf("confidence %v severity %s impact %s, want %v %s degraded", as.Confidence, as.Severity, as.Impact, tt.conf, tt.severity)
			}
			if !as.ConfidenceTerms.Fixed || !as.SeverityTerms.Fixed || !as.IndependenceMet {
				t.Errorf("fixed %v %v, independence %v", as.ConfidenceTerms.Fixed, as.SeverityTerms.Fixed, as.IndependenceMet)
			}
			if len(as.AffectedASNs)+len(as.AffectedCountries)+len(as.AffectedTargets)+len(as.AffectedProviders) != 0 {
				t.Errorf("a platform incident blames nobody: %+v", as)
			}
		})
	}
	as := Assess(f.oneGroup(t, withNodes), f.wc, DefaultConfig(), at(10))
	if as.NodesAffected != 14 || as.NodesObserving != 40 {
		t.Errorf("nodes %d of %d, want 14 of 40", as.NodesAffected, as.NodesObserving)
	}
}

func TestSeverityForScore(t *testing.T) {
	cfg := DefaultConfig()
	for _, tt := range []struct {
		score float64
		want  string
	}{
		{1.5, "critical"}, {0.85, "critical"}, {0.8499, "major"}, {0.60, "major"}, {0.5999, "moderate"}, {0.35, "moderate"},
		{0.3499, "minor"}, {0.10, "minor"}, {0.0999, "informational"}, {0, "informational"},
	} {
		if got := severityForScore(tt.score, cfg); got != tt.want {
			t.Errorf("score %v gives %s, want %s", tt.score, got, tt.want)
		}
	}
	cfg.SeverityCritical, cfg.SeverityMajor, cfg.SeverityModerate, cfg.SeverityMinor = 0.9, 0.7, 0.5, 0.3
	if got := severityForScore(0.85, cfg); got != "major" {
		t.Errorf("thresholds are settings: score 0.85 gives %s", got)
	}
}

func TestAssessSeverity(t *testing.T) {
	f := newFix()
	important := f.wc
	important.Targets = map[uuid.UUID]TargetInfo{}
	for id, tg := range f.wc.Targets {
		if tg.Slug == "example-games" {
			tg.Priority = 100
		}
		if tg.Slug == "reference-anchor" {
			tg.Priority = 20
		}
		if tg.Slug == "example-shop" {
			tg.Priority = 0
		}
		important.Targets[id] = tg
	}
	// Breadth 1, 0.5, 0.25 and 0.
	all, half, quarter, none := seen(28, 40, 12, 12, 8, 8), seen(14, 40, 6, 12, 2, 8), seen(6, 40, 3, 12, 1, 8), seen(2, 40, 2, 0, 1, 0)
	tripled := func(a *anomaly.Anomaly) { a.Details.Latency.RelChange = 2.0 }
	almostTripled := func(a *anomaly.Anomaly) { a.Details.Latency.RelChange = 1.99 }

	tests := []struct {
		name     string
		anoms    []anomaly.Anomaly
		want     SeverityTerms
		severity string
	}{
		// Cloudflare DNS has priority 50: F = 0.5 + 50/100.
		{"outage, every network", []anomaly.Anomaly{f.targetDown("cloudflare-dns", "dns", minor, all, outage())},
			SeverityTerms{Impact: 1, Breadth: 1, Priority: 1, Score: 1}, "critical"},
		{"outage, half of the networks", []anomaly.Anomaly{f.targetDown("cloudflare-dns", "dns", minor, half, outage())},
			SeverityTerms{Impact: 1, Breadth: 0.5, Priority: 1, Score: 0.7}, "major"},
		{"outage, a quarter of the networks", []anomaly.Anomaly{f.targetDown("cloudflare-dns", "dns", minor, quarter, outage())},
			SeverityTerms{Impact: 1, Breadth: 0.25, Priority: 1, Score: 0.55}, "moderate"},
		{"degraded, every network", []anomaly.Anomaly{f.targetDown("cloudflare-dns", "dns", minor, all)},
			SeverityTerms{Impact: 0.6, Breadth: 1, Priority: 1, Score: 0.6}, "major"},
		{"degraded, half of the networks", []anomaly.Anomaly{f.targetDown("cloudflare-dns", "dns", minor, half)},
			SeverityTerms{Impact: 0.6, Breadth: 0.5, Priority: 1, Score: 0.42}, "moderate"},
		{"degraded, coverage unknown", []anomaly.Anomaly{f.targetDown("cloudflare-dns", "dns", minor, none)},
			SeverityTerms{Impact: 0.6, Breadth: 0, Priority: 1, Score: 0.24}, "minor"},
		{"IP family divergence", []anomaly.Anomaly{f.divergence("cloudflare-dns", "dns", 6, minor, all)},
			SeverityTerms{Impact: 0.6, Breadth: 1, Priority: 1, Score: 0.6}, "major"},
		{"a latency anomaly that says outage is not an outage", []anomaly.Anomaly{f.targetDown("cloudflare-dns", "dns", minor, all),
			f.targetLatency("cloudflare-dns", "dns", minor, 10, 20, all, outage())},
			SeverityTerms{Impact: 0.6, Breadth: 1, Priority: 1, Score: 0.6}, "major"},
		{"packet loss, every network", []anomaly.Anomaly{f.targetLoss("cloudflare-dns", minor, 0.5, 12, all)},
			SeverityTerms{Impact: 0.4, Breadth: 1, Priority: 1, Score: 0.4}, "moderate"},
		{"packet loss, a quarter of the networks", []anomaly.Anomaly{f.targetLoss("cloudflare-dns", minor, 0.5, 12, quarter)},
			SeverityTerms{Impact: 0.4, Breadth: 0.25, Priority: 1, Score: 0.22}, "minor"},
		{"packet loss and latency", []anomaly.Anomaly{f.targetLoss("cloudflare-dns", minor, 0.5, 12, all), f.targetLatency("cloudflare-dns", "dns", minor, 10, 40, all)},
			SeverityTerms{Impact: 0.4, Breadth: 1, Priority: 1, Score: 0.4}, "moderate"},

		// Quad9 has priority 80: F = 1.3. The score says moderate, latency alone stays minor.
		{"latency alone is capped at minor", []anomaly.Anomaly{f.targetLatency("quad9-dns", "dns", minor, 14, 25, all)},
			SeverityTerms{Impact: 0.3, Breadth: 1, Priority: 1.3, Score: 0.39, Cap: "minor"}, "minor"},
		{"latency below the cap", []anomaly.Anomaly{f.targetLatency("cloudflare-dns", "dns", minor, 10, 18, half)},
			SeverityTerms{Impact: 0.3, Breadth: 0.5, Priority: 1, Score: 0.21}, "minor"},
		{"latency almost tripled", []anomaly.Anomaly{f.targetLatency("quad9-dns", "dns", minor, 14, 41, all, almostTripled)},
			SeverityTerms{Impact: 0.3, Breadth: 1, Priority: 1.3, Score: 0.39, Cap: "minor"}, "minor"},
		{"latency tripled may be moderate", []anomaly.Anomaly{f.targetLatency("quad9-dns", "dns", minor, 14, 42, all, tripled)},
			SeverityTerms{Impact: 0.45, Breadth: 1, Priority: 1.3, Score: 0.585}, "moderate"},
		// Example Games with priority 100: F = 1.5, the score says major.
		{"latency tripled is capped at moderate", []anomaly.Anomaly{f.targetLatency("example-games", "ping", minor, 30, 90, all, tripled)},
			SeverityTerms{Impact: 0.45, Breadth: 1, Priority: 1.5, Score: 0.675, Cap: "moderate"}, "moderate"},
		{"latency with failures is not capped", []anomaly.Anomaly{f.targetLatency("example-games", "ping", minor, 30, 90, all, tripled),
			f.targetDown("example-games", "ping", minor, all, outage())},
			SeverityTerms{Impact: 1, Breadth: 1, Priority: 1.5, Score: 1.5}, "critical"},

		{"priority 20", []anomaly.Anomaly{f.targetDown("reference-anchor", "ping", minor, all, outage())},
			SeverityTerms{Impact: 1, Breadth: 1, Priority: 0.7, Score: 0.7}, "major"},
		{"priority 0", []anomaly.Anomaly{f.targetDown("example-shop", "http", minor, all, outage())},
			SeverityTerms{Impact: 1, Breadth: 1, Priority: 0.5, Score: 0.5}, "moderate"},
		{"the highest priority of a provider group counts", []anomaly.Anomaly{providerDown("examplegames", minor, all, outage()),
			f.targetDown("example-games", "ping", minor, all)},
			SeverityTerms{Impact: 1, Breadth: 1, Priority: 1.5, Score: 1.5}, "critical"},
		{"provider anomaly without targets", []anomaly.Anomaly{providerDown("examplecloud", minor, all, outage())},
			SeverityTerms{Impact: 1, Breadth: 1, Priority: 1, Score: 1}, "critical"},

		// One network weighs 0.8, a country 1.0, whatever the targets are.
		{"observer network, every node", []anomaly.Anomaly{observerASN(3320, minor, seen(5, 5, 1, 1, 1, 1), outage())},
			SeverityTerms{Impact: 1, Breadth: 1, Priority: 0.8, Score: 0.8}, "major"},
		{"observer network, two of five nodes, degraded", []anomaly.Anomaly{observerASN(3320, minor, seen(2, 5, 1, 1, 1, 1))},
			SeverityTerms{Impact: 0.6, Breadth: 0.4, Priority: 0.8, Score: 0.6 * 0.64 * 0.8}, "minor"},
		{"observer country, every node", []anomaly.Anomaly{observerCountry("DE", minor, seen(12, 12, 3, 3, 1, 1), outage())},
			SeverityTerms{Impact: 1, Breadth: 1, Priority: 1, Score: 1}, "critical"},
		{"observer country, node dropout", []anomaly.Anomaly{dropout(anomaly.ScopeCountry, "DE", 8, 12)},
			SeverityTerms{Impact: 0.2, Breadth: 8.0 / 12, Priority: 1, Score: 0.2 * (0.4 + 0.6*8.0/12)}, "minor"},
		{"observer network, latency", []anomaly.Anomaly{anom(anomaly.FamilyLatency, anomaly.KindLatencyShift, anomaly.ScopeASN, "3320", minor,
			latencyShift(20, 30), seen(5, 5, 1, 1, 1, 1))},
			SeverityTerms{Impact: 0.3, Breadth: 1, Priority: 0.8, Score: 0.24}, "minor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groups := Correlate(tt.anoms, important, nil, DefaultConfig())
			if len(groups) != 1 {
				t.Fatalf("groups: %v", f.describeAll(groups))
			}
			as := Assess(groups[0], important, DefaultConfig(), at(10))
			got := as.SeverityTerms
			if !near(got.Impact, tt.want.Impact) || !near(got.Breadth, tt.want.Breadth) || !near(got.Priority, tt.want.Priority) ||
				!near(got.Score, tt.want.Score) || got.Cap != tt.want.Cap || got.Fixed {
				t.Errorf("terms %+v, want %+v", got, tt.want)
			}
			if !near(got.Score, got.Impact*(0.4+0.6*got.Breadth)*got.Priority) {
				t.Errorf("score %v is not I*(0.4+0.6*B)*F", got.Score)
			}
			if as.Severity != tt.severity {
				t.Errorf("severity %s, want %s", as.Severity, tt.severity)
			}
		})
	}
}

func TestAssessImpact(t *testing.T) {
	f := newFix()
	tests := []struct {
		name  string
		anoms []anomaly.Anomaly
		want  string
	}{
		{"availability reports an outage", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor, outage())}, anomaly.ImpactOutage},
		{"one of two reports an outage", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor), f.targetDown("quad9-dns", "tcp", minor, outage())}, anomaly.ImpactOutage},
		{"availability degraded", []anomaly.Anomaly{f.targetDown("quad9-dns", "dns", minor)}, anomaly.ImpactDegraded},
		{"latency", []anomaly.Anomaly{f.targetLatency("quad9-dns", "dns", minor, 14, 30)}, anomaly.ImpactDegraded},
		{"divergence that says outage", []anomaly.Anomaly{f.divergence("quad9-dns", "dns", 6, minor, outage())}, anomaly.ImpactDegraded},
		{"only node dropout", []anomaly.Anomaly{dropout(anomaly.ScopeASN, "3320", 4, 5)}, anomaly.ImpactUnknown},
		{"node dropout and failures", []anomaly.Anomaly{dropout(anomaly.ScopeASN, "3320", 4, 5), observerASN(3320, minor)}, anomaly.ImpactDegraded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if as := Assess(f.oneGroup(t, tt.anoms...), f.wc, DefaultConfig(), at(10)); as.Impact != tt.want {
				t.Errorf("impact %s, want %s", as.Impact, tt.want)
			}
		})
	}
}

func TestAssessCoverageAndEntities(t *testing.T) {
	f := newFix()
	cfg := DefaultConfig()

	t.Run("target side", func(t *testing.T) {
		g := f.oneGroup(t,
			f.targetDown("examplecloud-eu", "http", minor, seen(9, 40, 3, 12, 2, 8), inASNs(3320, 3209, 2856), inCountries("DE", "GB"), onset(at(3))),
			f.targetDown("examplecloud-us", "http", minor, seen(12, 38, 4, 11, 3, 8), inASNs(7922, 14061, 3320, 2516), inCountries("US", "DE", "JP"), weakNodes(2), detected(at(4))))
		as := Assess(g, f.wc, cfg, at(10))
		if !as.StartedAt.Equal(at(3)) {
			t.Errorf("started at %s, want the earliest onset 12:03", clock(as.StartedAt))
		}
		// The anomaly with the most affected nodes leads, lists are the union.
		if as.NodesAffected != 12 || as.WeakNodesAffected != 2 || as.NodesObserving != 40 || as.ASNsObserving != 12 || as.CountriesObserving != 8 {
			t.Errorf("nodes %d (weak %d) of %d, observing networks %d, countries %d", as.NodesAffected, as.WeakNodesAffected, as.NodesObserving, as.ASNsObserving, as.CountriesObserving)
		}
		if !reflect.DeepEqual(as.AffectedASNs, []uint32{2516, 2856, 3209, 3320, 7922, 14061}) || as.ASNsAffected != 6 {
			t.Errorf("networks %v (%d)", as.AffectedASNs, as.ASNsAffected)
		}
		if !reflect.DeepEqual(as.AffectedCountries, []string{"DE", "GB", "JP", "US"}) || as.CountriesAffected != 4 {
			t.Errorf("countries %v (%d)", as.AffectedCountries, as.CountriesAffected)
		}
		if f.names(as.AffectedTargets) != "examplecloud-eu,examplecloud-us" || !reflect.DeepEqual(as.AffectedProviders, []string{"examplecloud"}) ||
			len(as.RelatedTargets) != 0 || as.MaxPriority != 50 {
			t.Errorf("targets %s, providers %v, related %d, priority %d", f.names(as.AffectedTargets), as.AffectedProviders, len(as.RelatedTargets), as.MaxPriority)
		}
		if !as.IndependenceMet || as.IndependenceText != "6 independent affected networks (required: 3)" {
			t.Errorf("independence %v %q", as.IndependenceMet, as.IndependenceText)
		}
	})

	t.Run("counts without lists", func(t *testing.T) {
		as := Assess(f.oneGroup(t, f.targetDown("quad9-dns", "dns", minor, seen(4, 40, 2, 12, 1, 8))), f.wc, cfg, at(10))
		if as.ASNsAffected != 2 || as.CountriesAffected != 1 || len(as.AffectedASNs) != 0 {
			t.Errorf("networks %d %v, countries %d", as.ASNsAffected, as.AffectedASNs, as.CountriesAffected)
		}
		if as.IndependenceMet || as.IndependenceText != "2 independent affected networks (required: 3)" {
			t.Errorf("independence %v %q", as.IndependenceMet, as.IndependenceText)
		}
		if !as.StartedAt.Equal(at(5)) {
			t.Errorf("started at %s, want the detection time when no onset is known", clock(as.StartedAt))
		}
	})

	t.Run("lists are capped, counts are not", func(t *testing.T) {
		var many []uint32
		for i := uint32(0); i < 60; i++ {
			many = append(many, 65000+i)
		}
		as := Assess(f.oneGroup(t, f.targetDown("quad9-dns", "dns", minor, seen(70, 80, 60, 60, 8, 8), inASNs(many...))), f.wc, cfg, at(10))
		if len(as.AffectedASNs) != 50 || as.ASNsAffected != 60 || as.AffectedASNs[0] != 65000 {
			t.Errorf("listed %d, counted %d", len(as.AffectedASNs), as.ASNsAffected)
		}
	})

	t.Run("observer network", func(t *testing.T) {
		g := f.oneGroup(t, observerASN(3320, minor, seen(4, 5, 1, 1, 1, 1), inASNs(3320), inCountries("DE"),
			failingTargets(0, f.ids("quad9-dns", "cloudflare-dns", "examplecloud-eu")...)))
		as := Assess(g, f.wc, cfg, at(10))
		if !reflect.DeepEqual(as.AffectedASNs, []uint32{3320}) || !reflect.DeepEqual(as.AffectedCountries, []string{"DE"}) ||
			as.ASNsAffected != 1 || as.CountriesAffected != 1 {
			t.Errorf("networks %v, countries %v", as.AffectedASNs, as.AffectedCountries)
		}
		// The targets are related, not affected: the target is not blamed.
		if len(as.AffectedTargets) != 0 || len(as.AffectedProviders) != 0 || f.names(as.RelatedTargets) != "cloudflare-dns,examplecloud-eu,quad9-dns" {
			t.Errorf("affected %d, providers %v, related %s", len(as.AffectedTargets), as.AffectedProviders, f.names(as.RelatedTargets))
		}
		if as.TargetNetworks != 3 || !as.IndependenceMet ||
			as.IndependenceText != "4 affected nodes (required: 3) and failing targets in 3 distinct networks (required: 3)" {
			t.Errorf("target networks %d, independence %v %q", as.TargetNetworks, as.IndependenceMet, as.IndependenceText)
		}
	})

	t.Run("observer network, too few nodes or target networks", func(t *testing.T) {
		twoNodes := Assess(f.oneGroup(t, observerASN(3320, minor, seen(2, 5, 1, 1, 1, 1),
			failingTargets(0, f.ids("quad9-dns", "cloudflare-dns", "examplecloud-eu")...))), f.wc, cfg, at(10))
		twoNetworks := Assess(f.oneGroup(t, observerASN(3320, minor, seen(5, 5, 1, 1, 1, 1),
			failingTargets(0, f.ids("quad9-dns", "cloudflare-dns")...))), f.wc, cfg, at(10))
		reported := Assess(f.oneGroup(t, observerASN(3320, minor, seen(5, 5, 1, 1, 1, 1), failingTargets(4))), f.wc, cfg, at(10))
		if twoNodes.IndependenceMet || twoNetworks.IndependenceMet || twoNetworks.TargetNetworks != 2 {
			t.Errorf("independence met with two nodes (%v) or two target networks (%v, %d)", twoNodes.IndependenceMet, twoNetworks.IndependenceMet, twoNetworks.TargetNetworks)
		}
		if !reported.IndependenceMet || reported.TargetNetworks != 4 {
			t.Errorf("the number of target networks the detector reports must count: %d", reported.TargetNetworks)
		}
	})

	t.Run("observer country", func(t *testing.T) {
		g := f.oneGroup(t, observerCountry("DE", minor, seen(9, 12, 3, 3, 1, 1), inASNs(3320, 3209, 24940), inCountries("DE")))
		as := Assess(g, f.wc, cfg, at(10))
		if !reflect.DeepEqual(as.AffectedCountries, []string{"DE"}) || !reflect.DeepEqual(as.AffectedASNs, []uint32{3209, 3320, 24940}) ||
			as.ASNsAffected != 3 || as.CountriesAffected != 1 {
			t.Errorf("countries %v, networks %v (%d)", as.AffectedCountries, as.AffectedASNs, as.ASNsAffected)
		}
	})

	t.Run("settings", func(t *testing.T) {
		strict := cfg
		strict.ConfirmMinASNs, strict.ObserverMinNodes, strict.ObserverMinTargetNetworks = 7, 5, 4
		target := Assess(f.oneGroup(t, f.targetDown("quad9-dns", "dns", minor, seen(9, 40, 6, 12, 2, 8))), f.wc, strict, at(10))
		observer := Assess(f.oneGroup(t, observerASN(3320, minor, seen(4, 5, 1, 1, 1, 1),
			failingTargets(0, f.ids("quad9-dns", "cloudflare-dns", "examplecloud-eu")...))), f.wc, strict, at(10))
		if target.IndependenceMet || target.IndependenceText != "6 independent affected networks (required: 7)" {
			t.Errorf("target: %v %q", target.IndependenceMet, target.IndependenceText)
		}
		if observer.IndependenceMet || observer.IndependenceText != "4 affected nodes (required: 5) and failing targets in 3 distinct networks (required: 4)" {
			t.Errorf("observer: %v %q", observer.IndependenceMet, observer.IndependenceText)
		}
	})
}

func TestVisibility(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name       string
		category   string
		severity   string
		confirmed  bool
		confidence float64
		previous   string
		want       string
	}{
		{"new, below the floor", CategoryServiceOutage, "minor", false, 0.49, "", "internal"},
		{"new, at the floor", CategoryServiceOutage, "minor", false, 0.50, "", "public"},
		{"confirmed below the floor", CategoryServiceOutage, "minor", true, 0.20, "internal", "public"},
		{"informational stays internal", CategoryServiceOutage, "informational", true, 0.90, "internal", "internal"},
		{"public once, public for good", CategoryServiceOutage, "informational", false, 0.10, "public", "public"},
		{"platform incidents are internal", CategoryMeasurementInfrastructure, "moderate", true, 0.90, "", "internal"},
		{"platform incidents are internal even if the row says public", CategoryMeasurementInfrastructure, "moderate", true, 0.90, "public", "internal"},
	}
	for _, tt := range tests {
		if got := Visibility(tt.category, tt.severity, tt.confirmed, tt.confidence, tt.previous, cfg); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
	cfg.PublicConfidenceFloor = 0.3
	if got := Visibility(CategoryServiceOutage, "minor", false, 0.35, "", cfg); got != "public" {
		t.Errorf("the floor is a setting: %s", got)
	}
}
