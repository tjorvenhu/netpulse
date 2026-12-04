package incidents

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

// Weights of the confidence formula.
const (
	weightPerspectives  = 0.40
	weightEffect        = 0.20
	weightDuration      = 0.15
	weightCorroboration = 0.10
	weightQuality       = 0.15

	capDropoutOnly       = 0.40
	capInformationalOnly = 0.45
	confidencePlatform   = 0.90
	confidenceDerived    = 0.75

	durationSaturation = 600 * time.Second
	// One network is narrower than a country or a target everyone uses.
	priorityObserverASN = 0.8
	// The median at least tripled.
	latencySevereRelChange = 2.0
	maxListedEntities      = 50
)

// ConfidenceTerms are the terms of the confidence formula, each 0..1.
type ConfidenceTerms struct {
	Perspectives  float64 `json:"perspectives"`
	Effect        float64 `json:"effect"`
	Duration      float64 `json:"duration"`
	Corroboration float64 `json:"corroboration"`
	Quality       float64 `json:"quality"`
	Cap           float64 `json:"cap,omitempty"`
	CapReason     string  `json:"cap_reason,omitempty"`
	Fixed         bool    `json:"fixed,omitempty"` // platform incidents have a fixed confidence
}

// SeverityTerms are the terms of the severity formula.
type SeverityTerms struct {
	Impact   float64 `json:"impact"`
	Breadth  float64 `json:"breadth"`
	Priority float64 `json:"priority"`
	Score    float64 `json:"score"`
	Cap      string  `json:"cap,omitempty"`   // latency alone is capped
	Fixed    bool    `json:"fixed,omitempty"` // platform incidents have a fixed severity
}

// Assessment is everything that is computed from a group: coverage, impact,
// confidence, severity and whether the group is independent enough to be
// confirmed.
type Assessment struct {
	StartedAt time.Time

	NodesAffected      int
	NodesObserving     int
	WeakNodesAffected  int
	ASNsAffected       int
	ASNsObserving      int
	CountriesAffected  int
	CountriesObserving int
	// TargetNetworks is the number of distinct target networks that fail
	// from the observer network or country (observer side only).
	TargetNetworks int

	AffectedCountries []string
	AffectedASNs      []uint32
	AffectedProviders []string
	AffectedTargets   []uuid.UUID
	RelatedTargets    []uuid.UUID
	MaxPriority       int

	Impact          string
	Confidence      float64
	ConfidenceTerms ConfidenceTerms
	Severity        string
	SeverityTerms   SeverityTerms

	// IndependenceMet is the independence half of the confirmation rule.
	IndependenceMet  bool
	IndependenceText string
}

func clamp01(x float64) float64 {
	if math.IsNaN(x) || x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

func ratio(a, b int) float64 {
	if b <= 0 {
		return 0
	}
	return clamp01(float64(a) / float64(b))
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

func onsetOf(a *anomaly.Anomaly) time.Time {
	if a.Details.OnsetAt != nil && !a.Details.OnsetAt.IsZero() {
		return *a.Details.OnsetAt
	}
	return a.DetectedAt
}

// Assess computes coverage, impact, confidence and severity of a group as
// documented in docs/architecture/incidents.md.
func Assess(g Group, wc WorldContext, cfg Config, now time.Time) Assessment {
	var as Assessment
	as.StartedAt = now
	asns := map[uint32]bool{}
	countries := map[string]bool{}
	var lead *anomaly.Anomaly
	maxASNs, maxCountries := 0, 0
	effect := 0.0
	allInformational, dropoutOnly := len(g.Primary) > 0, len(g.Primary) > 0
	breadth := 0.0

	for i := range g.Primary {
		a := &g.Primary[i]
		if t := onsetOf(a); t.Before(as.StartedAt) {
			as.StartedAt = t
		}
		if lead == nil || a.NodesAffected > lead.NodesAffected {
			lead = a
		}
		as.NodesObserving = max(as.NodesObserving, a.NodesObserving)
		maxASNs = max(maxASNs, a.ASNsAffected)
		maxCountries = max(maxCountries, a.CountriesAffected)
		effect = math.Max(effect, clamp01(a.Details.Effect))
		if a.Severity != anomaly.SeverityInformational {
			allInformational = false
		}
		if a.Details.Family != anomaly.FamilyDropout {
			dropoutOnly = false
		}
		if ind := a.Details.Independence; ind != nil {
			for _, x := range ind.AffectedASNs {
				asns[x] = true
			}
			for _, c := range ind.AffectedCountries {
				countries[c] = true
			}
			as.NodesObserving = max(as.NodesObserving, ind.NodesObserving)
			as.ASNsObserving = max(as.ASNsObserving, ind.ASNsObserving)
			as.CountriesObserving = max(as.CountriesObserving, ind.CountriesObserving)
			as.TargetNetworks = max(as.TargetNetworks, ind.TargetNetworks)
			if g.Side == SideObserver {
				breadth = math.Max(breadth, ratio(a.NodesAffected, max(a.NodesObserving, ind.NodesObserving)))
			} else {
				breadth = math.Max(breadth, math.Max(ratio(max(a.ASNsAffected, ind.ASNsAffected), ind.ASNsObserving),
					ratio(max(a.CountriesAffected, ind.CountriesAffected), ind.CountriesObserving)))
			}
		} else if g.Side == SideObserver {
			breadth = math.Max(breadth, ratio(a.NodesAffected, a.NodesObserving))
		}
	}
	if lead != nil {
		as.NodesAffected = lead.NodesAffected
		if lead.Details.Independence != nil {
			as.WeakNodesAffected = min(lead.Details.Independence.WeakNodesAffected, as.NodesAffected)
		}
	}

	switch g.Side {
	case SideObserver:
		if g.ASN != 0 {
			as.AffectedASNs = []uint32{g.ASN}
			as.AffectedCountries = sortedKeys(countries)
		} else {
			as.AffectedCountries = []string{g.Country}
			as.AffectedASNs = sortedASNs(asns)
		}
		as.ASNsAffected = max(len(as.AffectedASNs), 1)
		as.CountriesAffected = max(len(as.AffectedCountries), 1)
		as.RelatedTargets = append([]uuid.UUID(nil), g.RelatedTargets...)
		networks := map[string]bool{}
		for _, id := range g.RelatedTargets {
			t, ok := wc.Targets[id]
			switch {
			case ok && t.ASN != 0:
				networks[fmt.Sprintf("as%d", t.ASN)] = true
			case ok && t.ProviderSlug != "":
				networks["p:"+t.ProviderSlug] = true
			default:
				networks[id.String()] = true
			}
		}
		as.TargetNetworks = max(as.TargetNetworks, len(networks))
	default:
		as.AffectedASNs = sortedASNs(asns)
		as.AffectedCountries = sortedKeys(countries)
		as.ASNsAffected = max(len(asns), maxASNs)
		as.CountriesAffected = max(len(countries), maxCountries)
		as.AffectedTargets = append([]uuid.UUID(nil), g.Targets...)
		providers := map[string]bool{}
		if g.ProviderSlug != "" {
			providers[g.ProviderSlug] = true
		}
		for _, id := range g.Targets {
			if t, ok := wc.Targets[id]; ok {
				as.MaxPriority = max(as.MaxPriority, t.Priority)
				if t.ProviderSlug != "" {
					providers[t.ProviderSlug] = true
				}
			}
		}
		as.AffectedProviders = sortedKeys(providers)
		if len(g.Targets) == 0 {
			as.MaxPriority = 50
		}
	}
	if len(as.AffectedASNs) > maxListedEntities {
		as.AffectedASNs = as.AffectedASNs[:maxListedEntities]
	}
	if len(as.AffectedCountries) > maxListedEntities {
		as.AffectedCountries = as.AffectedCountries[:maxListedEntities]
	}

	if g.Side == SidePlatform {
		assessPlatform(&as, g)
		return as
	}

	f := countFamilies(g.Primary)
	as.Impact = anomaly.ImpactDegraded
	for i := range g.Primary {
		if g.Primary[i].Details.Family == anomaly.FamilyAvailability && g.Primary[i].Details.Impact == anomaly.ImpactOutage {
			as.Impact = anomaly.ImpactOutage
		}
	}
	if dropoutOnly {
		as.Impact = anomaly.ImpactUnknown
	}

	// Confidence.
	ct := &as.ConfidenceTerms
	if g.Side == SideObserver {
		ct.Perspectives = 0.5*math.Min(1, float64(as.NodesAffected)/5) + 0.5*math.Min(1, float64(as.TargetNetworks)/5)
	} else {
		ct.Perspectives = 0.6*math.Min(1, float64(as.ASNsAffected)/5) + 0.2*math.Min(1, float64(as.CountriesAffected)/3) +
			0.2*ratio(as.ASNsAffected, as.ASNsObserving)
	}
	ct.Effect = effect
	ct.Duration = clamp01(now.Sub(as.StartedAt).Seconds() / durationSaturation.Seconds())
	var routing, external, path bool
	for i := range g.Corroborating {
		switch g.Corroborating[i].Details.Family {
		case anomaly.FamilyRouting:
			routing = true
		case anomaly.FamilyExternal:
			external = true
		case anomaly.FamilyPath:
			path = true
		}
	}
	ct.Corroboration = math.Min(1, 0.5*b2f(routing)+0.5*b2f(external)+0.3*b2f(path))
	reliable := 1.0
	if as.NodesAffected > 0 {
		reliable = float64(as.NodesAffected-as.WeakNodesAffected) / float64(as.NodesAffected)
	}
	ct.Quality = math.Min(1, float64(as.NodesObserving)/10) * reliable
	conf := weightPerspectives*ct.Perspectives + weightEffect*ct.Effect + weightDuration*ct.Duration +
		weightCorroboration*ct.Corroboration + weightQuality*ct.Quality
	switch {
	case dropoutOnly:
		ct.Cap, ct.CapReason = capDropoutOnly, "node dropout is the only evidence"
	case allInformational:
		ct.Cap, ct.CapReason = capInformationalOnly, "all primary anomalies are informational"
	}
	if ct.Cap > 0 && conf > ct.Cap {
		conf = ct.Cap
	} else {
		ct.Cap, ct.CapReason = 0, ""
	}
	as.Confidence = round2(clamp01(conf))

	// Severity.
	st := &as.SeverityTerms
	failing := f.availability + f.divergenceV4 + f.divergenceV6
	switch {
	case as.Impact == anomaly.ImpactOutage:
		st.Impact = 1.0
	case failing > 0:
		st.Impact = 0.6
	case f.loss > 0:
		st.Impact = 0.4
	case f.latency > 0:
		st.Impact = 0.3
		st.Cap = anomaly.SeverityMinor
		for i := range g.Primary {
			if l := g.Primary[i].Details.Latency; l != nil && l.RelChange >= latencySevereRelChange {
				st.Impact = 0.45
				st.Cap = anomaly.SeverityModerate
			}
		}
	default:
		st.Impact = 0.2
	}
	st.Breadth = clamp01(breadth)
	st.Priority = 1.0
	switch {
	case g.Side == SideTarget:
		st.Priority = 0.5 + float64(as.MaxPriority)/100
	case g.Rule == RuleObserverASN:
		st.Priority = priorityObserverASN
	}
	st.Score = st.Impact * (0.4 + 0.6*st.Breadth) * st.Priority
	as.Severity = severityForScore(st.Score, cfg)
	// Slow is not down: latency alone stays minor, or moderate when the
	// median at least tripled, whatever the priority of the target.
	if st.Cap != "" && anomaly.SeverityRank(as.Severity) > anomaly.SeverityRank(st.Cap) {
		as.Severity = st.Cap
	} else {
		st.Cap = ""
	}

	// Independence for confirmation.
	if g.Side == SideObserver {
		as.IndependenceMet = as.NodesAffected >= cfg.ObserverMinNodes && as.TargetNetworks >= cfg.ObserverMinTargetNetworks
		as.IndependenceText = fmt.Sprintf("%d affected nodes (required: %d) and failing targets in %d distinct networks (required: %d)",
			as.NodesAffected, cfg.ObserverMinNodes, as.TargetNetworks, cfg.ObserverMinTargetNetworks)
	} else {
		as.IndependenceMet = as.ASNsAffected >= cfg.ConfirmMinASNs
		as.IndependenceText = fmt.Sprintf("%d independent affected networks (required: %d)", as.ASNsAffected, cfg.ConfirmMinASNs)
	}
	return as
}

func assessPlatform(as *Assessment, g Group) {
	as.Impact = anomaly.ImpactDegraded
	as.IndependenceMet = true
	as.IndependenceText = "platform incidents need the minimum duration only"
	as.AffectedASNs, as.AffectedCountries = nil, nil
	as.ASNsAffected, as.CountriesAffected = 0, 0
	conf, sev := confidenceDerived, anomaly.SeverityMinor
	for i := range g.Primary {
		p := g.Primary[i].Details.Platform
		if p == nil {
			continue
		}
		if p.Source == "platform_health" {
			conf = confidencePlatform
		}
		if len(p.Reasons) >= 2 {
			sev = anomaly.SeverityModerate
		}
		for _, r := range p.Reasons {
			if r == "ingest_stalled" {
				sev = anomaly.SeverityModerate
			}
		}
		as.NodesAffected = max(as.NodesAffected, p.NodesOffline)
		as.NodesObserving = max(as.NodesObserving, p.NodesTotal)
	}
	as.Confidence = conf
	as.ConfidenceTerms = ConfidenceTerms{Fixed: true}
	as.Severity = sev
	as.SeverityTerms = SeverityTerms{Fixed: true}
}

func severityForScore(score float64, cfg Config) string {
	switch {
	case score >= cfg.SeverityCritical:
		return anomaly.SeverityCritical
	case score >= cfg.SeverityMajor:
		return anomaly.SeverityMajor
	case score >= cfg.SeverityModerate:
		return anomaly.SeverityModerate
	case score >= cfg.SeverityMinor:
		return anomaly.SeverityMinor
	}
	return anomaly.SeverityInformational
}

// Visibility applies the visibility rules. previous is the visibility the
// incident has now, empty for a new incident.
func Visibility(category, severity string, confirmed bool, confidence float64, previous string, cfg Config) string {
	switch {
	case category == CategoryMeasurementInfrastructure:
		return "internal"
	case previous == "public":
		return "public"
	case severity == anomaly.SeverityInformational:
		return "internal"
	case !confirmed && confidence < cfg.PublicConfidenceFloor:
		return "internal"
	}
	return "public"
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		if k != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func sortedASNs(m map[uint32]bool) []uint32 {
	out := make([]uint32, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
