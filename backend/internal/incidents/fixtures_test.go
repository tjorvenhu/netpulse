package incidents

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

// fix is the scenario world as the correlator sees it, without a database:
// 10 monitored targets of 7 providers (ExampleCloud has three, Reference
// Anchor has no provider).
type fix struct {
	w  *scenario.World
	wc WorldContext
}

func newFix() *fix {
	w := scenario.NewWorld(1)
	return &fix{w: w, wc: worldContextOf(w)}
}

func worldContextOf(w *scenario.World) WorldContext {
	wc := WorldContext{Targets: map[uuid.UUID]TargetInfo{}, Providers: map[string]ProviderInfo{}}
	for _, p := range w.Providers {
		wc.Providers[p.Slug] = ProviderInfo{Slug: p.Slug, Name: p.Name, Kind: p.Kind}
	}
	for _, t := range w.Targets {
		wc.Targets[t.ID] = TargetInfo{ID: t.ID, Slug: t.Slug, Name: t.Name, Category: t.Category, ProviderSlug: t.ProviderSlug,
			ASN: t.ASN, Priority: t.Priority, Monitored: true}
		wc.MonitoredTargets++
		if p, ok := wc.Providers[t.ProviderSlug]; ok {
			p.MonitoredTargets++
			wc.Providers[t.ProviderSlug] = p
		}
	}
	return wc
}

func (f *fix) id(slug string) uuid.UUID {
	t := f.w.Target(slug)
	if t == nil {
		panic("unknown target " + slug)
	}
	return t.ID
}

func (f *fix) ids(slugs ...string) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(slugs))
	for _, s := range slugs {
		out = append(out, f.id(s))
	}
	return out
}

// slugs replaces every target UUID in s by the slug of the target.
func (f *fix) slugs(s string) string {
	for _, t := range f.w.Targets {
		s = strings.ReplaceAll(s, t.ID.String(), t.Slug)
	}
	return s
}

func (f *fix) names(ids []uuid.UUID) string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, f.slugs(id.String()))
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// describe renders a group on one line: key, rule, side, category, category
// rule, number of primary and corroborating anomalies, then the lists that
// are not empty.
func (f *fix) describe(g Group) string {
	s := fmt.Sprintf("%s|%s|%s|%s|%s|p%d|c%d", f.slugs(g.Key), g.Rule, g.Side, g.Category, g.CategoryRule, len(g.Primary), len(g.Corroborating))
	if len(g.Targets) > 0 {
		s += "|targets=" + f.names(g.Targets)
	}
	if len(g.RelatedTargets) > 0 {
		s += "|related=" + f.names(g.RelatedTargets)
	}
	if len(g.Absorbs) > 0 {
		abs := make([]string, 0, len(g.Absorbs))
		for _, k := range g.Absorbs {
			abs = append(abs, f.slugs(k))
		}
		sort.Strings(abs)
		s += "|absorbs=" + strings.Join(abs, ",")
	}
	if g.ProviderSlug != "" {
		s += "|provider=" + g.ProviderSlug
	}
	if g.ASN != 0 {
		s += "|asn=" + strconv.FormatUint(uint64(g.ASN), 10)
	}
	if g.Country != "" {
		s += "|country=" + g.Country
	}
	return s
}

func (f *fix) describeAll(groups []Group) []string {
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		out = append(out, f.describe(g))
	}
	return out
}

type mod func(a *anomaly.Anomaly)

// anom builds an open anomaly detected at 12:05 with the window 12:00 to
// 12:05. Fingerprint and ID follow from the scope and the dimension.
func anom(family, kind, scopeType, scopeID, severity string, mods ...mod) anomaly.Anomaly {
	a := anomaly.Anomaly{Kind: kind, ScopeType: scopeType, ScopeID: scopeID, Severity: severity, Status: "open",
		DetectedAt: at(5), WindowStart: at(0), WindowEnd: at(5)}
	a.Details.Family = family
	a.Details.Impact = anomaly.ImpactDegraded
	for _, m := range mods {
		m(&a)
	}
	a.Fingerprint = anomaly.Fingerprint(family, scopeType, scopeID, a.Dimension)
	a.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(a.Fingerprint+"@"+a.DetectedAt.Format(time.RFC3339)))
	return a
}

func kindForType(typ string) string {
	switch typ {
	case "dns":
		return anomaly.KindDNSFailure
	case "http":
		return anomaly.KindHTTPFailure
	case "tls":
		return anomaly.KindTLSFailure
	}
	return anomaly.KindSuccessRateDrop
}

func ofType(typ string) mod { return func(a *anomaly.Anomaly) { a.Dimension.Type = typ } }

func ipVersion(v int) mod { return func(a *anomaly.Anomaly) { a.Dimension.IPVersion = v } }

func forTarget(id uuid.UUID) mod {
	return func(a *anomaly.Anomaly) { a.Dimension.TargetID = id.String() }
}

func detected(t time.Time) mod {
	return func(a *anomaly.Anomaly) { a.DetectedAt, a.WindowStart, a.WindowEnd = t, t.Add(-5*time.Minute), t }
}

func onset(t time.Time) mod { return func(a *anomaly.Anomaly) { a.Details.OnsetAt = &t } }

func effect(x float64) mod { return func(a *anomaly.Anomaly) { a.Details.Effect = x } }

func outage() mod { return func(a *anomaly.Anomaly) { a.Details.Impact = anomaly.ImpactOutage } }

func label(s string) mod { return func(a *anomaly.Anomaly) { a.Details.ScopeLabel = s } }

func closed(t time.Time, reason string) mod {
	return func(a *anomaly.Anomaly) {
		a.Status, a.ClosedAt = "closed", &t
		a.Details.CloseReason = reason
	}
}

func independence(a *anomaly.Anomaly) *anomaly.Independence {
	if a.Details.Independence == nil {
		a.Details.Independence = &anomaly.Independence{}
	}
	return a.Details.Independence
}

// seen sets who saw the problem, in the columns and in details.independence.
func seen(nodesAffected, nodesObserving, asnsAffected, asnsObserving, countriesAffected, countriesObserving int) mod {
	return func(a *anomaly.Anomaly) {
		a.NodesAffected, a.NodesObserving, a.ASNsAffected, a.CountriesAffected = nodesAffected, nodesObserving, asnsAffected, countriesAffected
		ind := independence(a)
		ind.NodesAffected, ind.NodesObserving = nodesAffected, nodesObserving
		ind.ASNsAffected, ind.ASNsObserving = asnsAffected, asnsObserving
		ind.CountriesAffected, ind.CountriesObserving = countriesAffected, countriesObserving
	}
}

func inASNs(asns ...uint32) mod {
	return func(a *anomaly.Anomaly) { independence(a).AffectedASNs = asns }
}

func inCountries(ccs ...string) mod {
	return func(a *anomaly.Anomaly) { independence(a).AffectedCountries = ccs }
}

func weakNodes(n int) mod {
	return func(a *anomaly.Anomaly) { independence(a).WeakNodesAffected = n }
}

// failingTargets sets the targets that fail from an observer scope.
func failingTargets(networks int, ids ...uuid.UUID) mod {
	return func(a *anomaly.Anomaly) {
		ind := independence(a)
		ind.TargetsAffected, ind.TargetNetworks = len(ids), networks
		ind.AffectedTargets = uuidStrings(ids)
	}
}

func counts(failed, total uint64, from, through time.Time) mod {
	return func(a *anomaly.Anomaly) {
		a.Details.Cumulative = &anomaly.Cumulative{From: from, Through: through, Total: total, Failed: failed}
		a.Details.OnsetAt, a.Details.LastBadAt = &from, &through
	}
}

func peak(nodesAffected, nodesObserving, asnsAffected int) mod {
	return func(a *anomaly.Anomaly) {
		a.Details.Peak = &anomaly.Peak{NodesAffected: nodesAffected, NodesObserving: nodesObserving, ASNsAffected: asnsAffected}
	}
}

func errorClasses(m map[string]uint64) mod {
	return func(a *anomaly.Anomaly) { a.Details.ErrorClasses = m }
}

func byIPVersion(failed4, total4, failed6, total6 uint64) mod {
	return func(a *anomaly.Anomaly) {
		a.Details.ByIPVersion = map[string]anomaly.Counts{"4": {Total: total4, Failed: failed4}, "6": {Total: total6, Failed: failed6}}
	}
}

func explained(rule, text string) mod {
	return func(a *anomaly.Anomaly) { a.Details.Rule, a.Details.Explanation = rule, text }
}

// targetDown is an availability anomaly for one target.
func (f *fix) targetDown(slug, typ, severity string, mods ...mod) anomaly.Anomaly {
	return anom(anomaly.FamilyAvailability, kindForType(typ), anomaly.ScopeTarget, f.id(slug).String(), severity,
		append([]mod{ofType(typ)}, mods...)...)
}

func (f *fix) targetLatency(slug, typ, severity string, baseline, now float64, mods ...mod) anomaly.Anomaly {
	return anom(anomaly.FamilyLatency, anomaly.KindLatencyShift, anomaly.ScopeTarget, f.id(slug).String(), severity,
		append([]mod{ofType(typ), latencyShift(baseline, now)}, mods...)...)
}

func latencyShift(baseline, now float64) mod {
	return func(a *anomaly.Anomaly) {
		a.Details.Latency = &anomaly.Latency{P50Ms: now, BaselineP50Ms: baseline, RelChange: (now - baseline) / baseline,
			AbsChangeMs: now - baseline, Metric: "latency_p50"}
	}
}

func (f *fix) targetLoss(slug, severity string, baselinePct, lossPct float64, mods ...mod) anomaly.Anomaly {
	return anom(anomaly.FamilyLoss, anomaly.KindLoss, anomaly.ScopeTarget, f.id(slug).String(), severity,
		append([]mod{ofType("ping"), func(a *anomaly.Anomaly) {
			a.Details.Observed = &anomaly.Observed{LossPct: &lossPct}
			a.Details.Baseline = &anomaly.BaselineRef{Metric: "loss", Location: baselinePct}
		}}, mods...)...)
}

func (f *fix) divergence(slug, typ string, badVersion int, severity string, mods ...mod) anomaly.Anomaly {
	kind := anomaly.KindIPv6Divergence
	if badVersion == 4 {
		kind = anomaly.KindIPv4Divergence
	}
	return anom(anomaly.FamilyDivergence, kind, anomaly.ScopeTarget, f.id(slug).String(), severity,
		append([]mod{ofType(typ)}, mods...)...)
}

// observerASN is an availability anomaly pooled over everything the nodes of
// one network measure. forTarget limits it to one target.
func observerASN(asn uint32, severity string, mods ...mod) anomaly.Anomaly {
	return anom(anomaly.FamilyAvailability, anomaly.KindSuccessRateDrop, anomaly.ScopeASN, strconv.FormatUint(uint64(asn), 10), severity, mods...)
}

func observerCountry(cc, severity string, mods ...mod) anomaly.Anomaly {
	return anom(anomaly.FamilyAvailability, anomaly.KindSuccessRateDrop, anomaly.ScopeCountry, cc, severity, mods...)
}

func providerDown(slug, severity string, mods ...mod) anomaly.Anomaly {
	return anom(anomaly.FamilyAvailability, anomaly.KindSuccessRateDrop, anomaly.ScopeProvider, slug, severity, mods...)
}

func dropout(scopeType, scopeID string, offline, total int, mods ...mod) anomaly.Anomaly {
	return anom(anomaly.FamilyDropout, anomaly.KindNodeDropout, scopeType, scopeID, anomaly.SeverityMinor,
		append([]mod{func(a *anomaly.Anomaly) {
			a.NodesAffected, a.NodesObserving = offline, total
			a.Details.Impact = anomaly.ImpactUnknown
			a.Details.Dropout = &anomaly.Dropout{NodesOffline: offline, NodesTotal: total, WindowSec: 600}
		}}, mods...)...)
}

func platformAnom(source string, reasons ...string) anomaly.Anomaly {
	return anom(anomaly.FamilyPlatform, anomaly.KindMeasurementInfrastructure, anomaly.ScopeGlobal, "platform", anomaly.SeverityMinor,
		func(a *anomaly.Anomaly) {
			a.Details.Platform = &anomaly.Platform{Reasons: reasons, Source: source}
		})
}

func statusPage(slug, name, title, status, url string) anomaly.Anomaly {
	return anom(anomaly.FamilyExternal, anomaly.KindExternalStatus, anomaly.ScopeProvider, slug, anomaly.SeverityInformational,
		func(a *anomaly.Anomaly) {
			a.Dimension.Ref = "event-1"
			a.Details.External = &anomaly.External{ProviderSlug: slug, ProviderName: name, Title: title, Status: status, URL: url}
		})
}

// externalSignal is an outage signal of IODA for a network (asn != 0) or a
// country, as the detectors store it.
func externalSignal(cc string, asn uint32, mods ...mod) anomaly.Anomaly {
	scopeType, scopeID := anomaly.ScopeCountry, cc
	if asn != 0 {
		scopeType, scopeID = anomaly.ScopeASN, strconv.FormatUint(uint64(asn), 10)
	}
	ref := fmt.Sprintf("signal-%s-%d", cc, asn)
	return anom(anomaly.FamilyExternal, anomaly.KindExternalSignal, scopeType, scopeID, anomaly.SeverityInformational,
		append([]mod{func(a *anomaly.Anomaly) {
			a.Dimension.Ref = ref
			a.Details.Impact = anomaly.ImpactUnknown
			a.Details.ExternalSignal = &anomaly.ExternalSignal{SignalID: ref, SourceID: "ioda", SourceName: "IODA", SignalType: "outage",
				ScopeType: scopeType, Country: cc, ASN: asn, StartedAt: at(-20), License: "test license", Attribution: "Outage signals from IODA"}
		}}, mods...)...)
}

func signalEnded(t time.Time) mod {
	return func(a *anomaly.Anomaly) { a.Details.ExternalSignal.EndedAt = &t }
}

func routingEvent(kind, prefix string, origin, previous uint32, mods ...mod) anomaly.Anomaly {
	return anom(anomaly.FamilyRouting, kind, anomaly.ScopePrefix, prefix, anomaly.SeverityInformational,
		append([]mod{func(a *anomaly.Anomaly) {
			a.Dimension.Ref = kind
			a.Details.Routing = &anomaly.Routing{RoutingKind: kind, Prefix: prefix, OriginASN: origin, PreviousOriginASN: previous}
		}}, mods...)...)
}

func relatedTo(targets []uuid.UUID, asns ...uint32) mod {
	return func(a *anomaly.Anomaly) {
		a.Details.Routing.RelatedTargets = uuidStrings(targets)
		a.Details.Routing.RelatedASNs = asns
	}
}

func pathChange(scopeType, scopeID string, changed, observed int) anomaly.Anomaly {
	return anom(anomaly.FamilyPath, anomaly.KindPathChange, scopeType, scopeID, anomaly.SeverityInformational,
		func(a *anomaly.Anomaly) {
			a.Details.Path = &anomaly.Path{PairsObserved: observed, PairsChanged: changed, WindowSec: 900, BaselineDays: 7}
		})
}

// checkProse fails on empty texts and on dashes used as punctuation.
func checkProse(texts ...string) error {
	for _, s := range texts {
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("empty text")
		}
		if strings.ContainsAny(s, "–—") {
			return fmt.Errorf("dash used as punctuation in %q", s)
		}
	}
	return nil
}
