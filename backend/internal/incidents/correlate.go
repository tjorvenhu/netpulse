package incidents

import (
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

// Incident categories (CHECK constraint of incidents.category).
const (
	CategoryGlobalInternetOutage      = "global_internet_outage"
	CategoryRegionalInternetOutage    = "regional_internet_outage"
	CategoryISPOutage                 = "isp_outage"
	CategoryCloudRegionOutage         = "cloud_region_outage"
	CategoryDatacenterConnectivity    = "datacenter_connectivity"
	CategoryDNSResolverOutage         = "dns_resolver_outage"
	CategoryAuthoritativeDNSIssue     = "authoritative_dns_issue"
	CategoryCDNDegradation            = "cdn_degradation"
	CategoryRoutingAnomaly            = "routing_anomaly"
	CategoryIPv6Connectivity          = "ipv6_connectivity"
	CategoryIPv4Connectivity          = "ipv4_connectivity"
	CategoryTLSInfrastructure         = "tls_infrastructure"
	CategoryServiceOutage             = "service_outage"
	CategoryElevatedLatency           = "elevated_latency"
	CategoryPacketLoss                = "packet_loss"
	CategoryPotentialBGPHijack        = "potential_bgp_hijack"
	CategoryMeasurementInfrastructure = "measurement_infrastructure"
)

// Sides of a group.
const (
	SideTarget   = "target"
	SideObserver = "observer"
	SidePlatform = "platform"
)

// Correlation rules.
const (
	RulePlatform        = "platform"
	RuleObserverASN     = "observer_asn"
	RuleObserverCountry = "observer_country"
	RuleTarget          = "target"
	RuleProvider        = "provider"
	RuleGlobal          = "global"
)

// Correlation keys without a parameter.
const (
	KeyPlatform = "platform"
	KeyGlobal   = "global"
)

// TargetInfo is what the correlator knows about a target.
type TargetInfo struct {
	ID           uuid.UUID
	Slug         string
	Name         string
	Category     string
	ProviderSlug string
	ASN          uint32
	Priority     int
	Monitored    bool // enabled and approved
}

// ProviderInfo is what the correlator knows about a provider.
type ProviderInfo struct {
	Slug             string
	Name             string
	Kind             string
	MonitoredTargets int
}

// WorldContext is the reference data of one pass.
type WorldContext struct {
	Targets          map[uuid.UUID]TargetInfo
	Providers        map[string]ProviderInfo
	MonitoredTargets int
}

// OpenKey is the correlation key of an incident that is currently open.
// Open provider, observer and global incidents keep collecting matching
// anomalies even when the rule threshold is no longer met.
type OpenKey struct {
	Key string
}

// Group is a set of anomalies that belong to one incident.
type Group struct {
	Key          string
	Rule         string
	Side         string
	Category     string
	CategoryRule string
	// Absorbs lists the keys of groups that were folded into this one. Open
	// incidents with these keys are merged into the incident of the group.
	Absorbs       []string
	Primary       []anomaly.Anomaly
	Corroborating []anomaly.Anomaly
	// Targets are the affected targets (target side only).
	Targets []uuid.UUID
	// RelatedTargets are the targets that fail from the observer network or
	// country. They are not blamed.
	RelatedTargets []uuid.UUID
	ProviderSlug   string
	ASN            uint32
	Country        string
}

func isPrimaryFamily(f string) bool {
	switch f {
	case anomaly.FamilyAvailability, anomaly.FamilyLatency, anomaly.FamilyLoss, anomaly.FamilyDivergence:
		return true
	}
	return false
}

func atLeastMinor(a *anomaly.Anomaly) bool {
	return anomaly.SeverityRank(a.Severity) >= anomaly.SeverityRank(anomaly.SeverityMinor)
}

func targetKey(id uuid.UUID) string  { return "target:" + id.String() }
func providerKey(slug string) string { return "provider:" + slug }
func asnKey(asn uint32) string       { return "asn:" + strconv.FormatUint(uint64(asn), 10) }
func countryKey(cc string) string    { return "country:" + cc }
func isTargetSideKey(key string) bool {
	return strings.HasPrefix(key, "target:") || strings.HasPrefix(key, "provider:")
}

// Correlate groups open anomalies into incident candidates. It applies the
// rules of docs/architecture/incidents.md in order and picks the correlation
// key and the category of every group. Anomalies that are not open are
// ignored. The result is ordered: platform first, then by key.
func Correlate(anomalies []anomaly.Anomaly, wc WorldContext, open []OpenKey, cfg Config) []Group {
	sticky := map[string]bool{}
	for _, k := range open {
		sticky[k.Key] = true
	}

	var platform, corroborating []anomaly.Anomaly
	observerASN := map[uint32][]anomaly.Anomaly{}
	observerCountry := map[string][]anomaly.Anomaly{}
	targetAnoms := map[uuid.UUID][]anomaly.Anomaly{}
	providerAnoms := map[string][]anomaly.Anomaly{}

	for _, a := range anomalies {
		if a.Status != "" && a.Status != "open" {
			continue
		}
		fam := a.Details.Family
		switch {
		case fam == anomaly.FamilyPlatform || a.Kind == anomaly.KindMeasurementInfrastructure:
			platform = append(platform, a)
		case a.IsCorroborating():
			corroborating = append(corroborating, a)
		case a.ScopeType == anomaly.ScopeASN && (isPrimaryFamily(fam) || fam == anomaly.FamilyDropout):
			if n, err := strconv.ParseUint(a.ScopeID, 10, 32); err == nil {
				observerASN[uint32(n)] = append(observerASN[uint32(n)], a)
			}
		case a.ScopeType == anomaly.ScopeCountry && (isPrimaryFamily(fam) || fam == anomaly.FamilyDropout):
			observerCountry[a.ScopeID] = append(observerCountry[a.ScopeID], a)
		case a.ScopeType == anomaly.ScopeTarget && isPrimaryFamily(fam) && atLeastMinor(&a):
			if id, err := uuid.Parse(a.ScopeID); err == nil {
				targetAnoms[id] = append(targetAnoms[id], a)
			}
		case a.ScopeType == anomaly.ScopeProvider && isPrimaryFamily(fam) && atLeastMinor(&a):
			providerAnoms[a.ScopeID] = append(providerAnoms[a.ScopeID], a)
		}
	}

	var groups []Group

	if len(platform) > 0 {
		groups = append(groups, Group{Key: KeyPlatform, Rule: RulePlatform, Side: SidePlatform, Primary: platform})
	}

	for asn, list := range observerASN {
		if !observerQualifies(list, sticky[asnKey(asn)], cfg) {
			continue
		}
		groups = append(groups, Group{Key: asnKey(asn), Rule: RuleObserverASN, Side: SideObserver, ASN: asn,
			Primary: list, RelatedTargets: relatedTargets(list)})
	}
	for cc, list := range observerCountry {
		if !observerQualifies(list, sticky[countryKey(cc)], cfg) {
			continue
		}
		groups = append(groups, Group{Key: countryKey(cc), Rule: RuleObserverCountry, Side: SideObserver, Country: cc,
			Primary: list, RelatedTargets: relatedTargets(list)})
	}

	// Target groups, then folded into provider groups and the global group.
	targetGroups := map[uuid.UUID]*Group{}
	for id, list := range targetAnoms {
		targetGroups[id] = &Group{Key: targetKey(id), Rule: RuleTarget, Side: SideTarget, Primary: list, Targets: []uuid.UUID{id}}
	}
	byProvider := map[string][]uuid.UUID{}
	for id := range targetGroups {
		if slug := wc.Targets[id].ProviderSlug; slug != "" {
			byProvider[slug] = append(byProvider[slug], id)
		}
	}
	providerGroups := map[string]*Group{}
	providerSlugs := map[string]bool{}
	for slug := range providerAnoms {
		providerSlugs[slug] = true
	}
	for slug := range byProvider {
		providerSlugs[slug] = true
	}
	for slug := range providerSlugs {
		ids := byProvider[slug]
		byThreshold := len(ids) >= cfg.ProviderMinTargets && cfg.ProviderMinTargets > 0 &&
			float64(len(ids)) >= cfg.ProviderMinShare*float64(wc.Providers[slug].MonitoredTargets)
		if len(providerAnoms[slug]) == 0 && !byThreshold && !(sticky[providerKey(slug)] && len(ids) > 0) {
			continue
		}
		g := &Group{Key: providerKey(slug), Rule: RuleProvider, Side: SideTarget, ProviderSlug: slug,
			Primary: append([]anomaly.Anomaly(nil), providerAnoms[slug]...)}
		sortUUIDs(ids)
		for _, id := range ids {
			tg := targetGroups[id]
			g.Primary = append(g.Primary, tg.Primary...)
			g.Targets = append(g.Targets, id)
			g.Absorbs = append(g.Absorbs, tg.Key)
			delete(targetGroups, id)
		}
		providerGroups[slug] = g
	}

	affectedTargets := map[uuid.UUID]bool{}
	affectedProviders := map[string]bool{}
	for id := range targetGroups {
		affectedTargets[id] = true
		affectedProviders[wc.Targets[id].ProviderSlug] = true
	}
	for slug, g := range providerGroups {
		affectedProviders[slug] = true
		for _, id := range g.Targets {
			affectedTargets[id] = true
		}
	}
	globalByThreshold := cfg.GlobalMinTargets > 0 && len(affectedTargets) >= cfg.GlobalMinTargets &&
		float64(len(affectedTargets)) >= cfg.GlobalMinShare*float64(wc.MonitoredTargets) && len(affectedProviders) >= 3
	if globalByThreshold || (sticky[KeyGlobal] && len(targetGroups)+len(providerGroups) > 0) {
		g := Group{Key: KeyGlobal, Rule: RuleGlobal, Side: SideTarget}
		var folded []*Group
		for _, tg := range targetGroups {
			folded = append(folded, tg)
		}
		for _, pg := range providerGroups {
			folded = append(folded, pg)
		}
		sort.Slice(folded, func(i, j int) bool { return folded[i].Key < folded[j].Key })
		for _, f := range folded {
			g.Primary = append(g.Primary, f.Primary...)
			g.Targets = append(g.Targets, f.Targets...)
			g.Absorbs = append(g.Absorbs, f.Key)
			g.Absorbs = append(g.Absorbs, f.Absorbs...)
		}
		sortUUIDs(g.Targets)
		groups = append(groups, g)
	} else {
		for _, tg := range targetGroups {
			groups = append(groups, *tg)
		}
		for _, pg := range providerGroups {
			groups = append(groups, *pg)
		}
	}

	for i := range groups {
		g := &groups[i]
		for _, c := range corroborating {
			if corroborates(&c, g, wc) {
				g.Corroborating = append(g.Corroborating, c)
			}
		}
		sortAnomalies(g.Primary)
		sortAnomalies(g.Corroborating)
		sort.Strings(g.Absorbs)
		g.Category, g.CategoryRule = categoryFor(g, wc, cfg)
	}
	sort.Slice(groups, func(i, j int) bool {
		if (groups[i].Side == SidePlatform) != (groups[j].Side == SidePlatform) {
			return groups[i].Side == SidePlatform
		}
		return groups[i].Key < groups[j].Key
	})
	return groups
}

func sortUUIDs(ids []uuid.UUID) {
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
}

func sortAnomalies(list []anomaly.Anomaly) {
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].DetectedAt.Equal(list[j].DetectedAt) {
			return list[i].DetectedAt.Before(list[j].DetectedAt)
		}
		return list[i].Fingerprint < list[j].Fingerprint
	})
}

// observerQualifies implements the observer rules: a pooled anomaly of
// severity minor or higher, or anomalies for enough distinct targets, or an
// incident for that network or country that is already open.
func observerQualifies(list []anomaly.Anomaly, sticky bool, cfg Config) bool {
	if sticky {
		return true
	}
	targets := map[string]bool{}
	for i := range list {
		a := &list[i]
		if a.Dimension.TargetID == "" {
			if atLeastMinor(a) {
				return true
			}
			continue
		}
		targets[a.Dimension.TargetID] = true
	}
	return cfg.ObserverMinTargets > 0 && len(targets) >= cfg.ObserverMinTargets
}

func relatedTargets(list []anomaly.Anomaly) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	add := func(s string) {
		if id, err := uuid.Parse(s); err == nil {
			seen[id] = true
		}
	}
	for i := range list {
		if list[i].Dimension.TargetID != "" {
			add(list[i].Dimension.TargetID)
		}
		if ind := list[i].Details.Independence; ind != nil {
			for _, s := range ind.AffectedTargets {
				add(s)
			}
		}
	}
	out := make([]uuid.UUID, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sortUUIDs(out)
	return out
}

func corroborates(c *anomaly.Anomaly, g *Group, wc WorldContext) bool {
	if g.Side == SidePlatform {
		return false
	}
	switch c.Details.Family {
	case anomaly.FamilyExternal:
		if c.Details.ExternalSignal != nil {
			return signalCorroborates(c, g, wc)
		}
		slug := c.ScopeID
		if c.Details.External != nil && c.Details.External.ProviderSlug != "" {
			slug = c.Details.External.ProviderSlug
		}
		if slug == "" || g.Side != SideTarget {
			return false
		}
		if g.ProviderSlug == slug {
			return true
		}
		for _, id := range g.Targets {
			if wc.Targets[id].ProviderSlug == slug {
				return true
			}
		}
	case anomaly.FamilyRouting:
		r := c.Details.Routing
		if r == nil {
			return false
		}
		if g.Side == SideObserver {
			if g.ASN == 0 {
				return false
			}
			for _, asn := range r.RelatedASNs {
				if asn == g.ASN {
					return true
				}
			}
			return false
		}
		related := map[string]bool{}
		for _, s := range r.RelatedTargets {
			related[s] = true
		}
		for _, id := range g.Targets {
			if related[id.String()] {
				return true
			}
			if asn := wc.Targets[id].ASN; asn != 0 && (asn == r.OriginASN || asn == r.PreviousOriginASN) {
				return true
			}
		}
	case anomaly.FamilyPath:
		switch c.ScopeType {
		case anomaly.ScopeTarget:
			for _, id := range g.Targets {
				if id.String() == c.ScopeID {
					return true
				}
			}
		case anomaly.ScopeASN:
			return g.Side == SideObserver && g.ASN != 0 && strconv.FormatUint(uint64(g.ASN), 10) == c.ScopeID
		}
	}
	return false
}

// signalCorroborates decides whether an outage signal of an external
// observatory supports a group: same network or same country, and the
// signal did not end before the group began.
//
//   - observer ASN group: the signal names that network.
//   - observer country group: the signal names that country, or a network
//     whose nodes are among the affected ones.
//   - target side: the signal names the network of an affected target, or a
//     network whose nodes are among the affected ones. A country alone is
//     not enough there: a target seen failing from many countries is not
//     explained by an outage in one of them.
func signalCorroborates(c *anomaly.Anomaly, g *Group, wc WorldContext) bool {
	s := c.Details.ExternalSignal
	if end := s.EndedAt; end != nil && len(g.Primary) > 0 {
		start := onsetOf(&g.Primary[0])
		for i := range g.Primary {
			if t := onsetOf(&g.Primary[i]); t.Before(start) {
				start = t
			}
		}
		if end.Before(start) {
			return false
		}
	}
	affectedASN := func() bool {
		if s.ASN == 0 {
			return false
		}
		for i := range g.Primary {
			if ind := g.Primary[i].Details.Independence; ind != nil {
				for _, asn := range ind.AffectedASNs {
					if asn == s.ASN {
						return true
					}
				}
			}
		}
		return false
	}
	switch {
	case g.Side == SideObserver && g.ASN != 0:
		return s.ASN != 0 && s.ASN == g.ASN
	case g.Side == SideObserver:
		if s.ASN == 0 {
			return s.Country != "" && s.Country == g.Country
		}
		return affectedASN()
	case g.Side == SideTarget:
		if s.ASN == 0 {
			return false
		}
		for _, id := range g.Targets {
			if wc.Targets[id].ASN == s.ASN {
				return true
			}
		}
		return affectedASN()
	}
	return false
}

// familyCounts says which families the primary anomalies of a group have.
type familyCounts struct {
	availability, latency, loss, dropout int
	divergenceV6, divergenceV4           int
	tls                                  int
}

func countFamilies(list []anomaly.Anomaly) familyCounts {
	var f familyCounts
	for i := range list {
		a := &list[i]
		switch a.Details.Family {
		case anomaly.FamilyAvailability:
			f.availability++
			if a.Kind == anomaly.KindTLSFailure {
				f.tls++
			}
		case anomaly.FamilyLatency:
			f.latency++
		case anomaly.FamilyLoss:
			f.loss++
		case anomaly.FamilyDropout:
			f.dropout++
		case anomaly.FamilyDivergence:
			if a.Kind == anomaly.KindIPv4Divergence || a.Dimension.IPVersion == 4 {
				f.divergenceV4++
			} else {
				f.divergenceV6++
			}
		}
	}
	return f
}

// ipFamilyFailedShare sums details.by_ip_version over the primary anomalies.
// known is false when no anomaly carries numbers for that IP version.
func ipFamilyFailedShare(list []anomaly.Anomaly, version string) (share float64, known bool) {
	var total, failed uint64
	for i := range list {
		if c, ok := list[i].Details.ByIPVersion[version]; ok {
			total += c.Total
			failed += c.Failed
		}
	}
	if total == 0 {
		return 0, false
	}
	return float64(failed) / float64(total), true
}

func hasKind(list []anomaly.Anomaly, kinds ...string) bool {
	for i := range list {
		for _, k := range kinds {
			if list[i].Kind == k {
				return true
			}
		}
	}
	return false
}

func categoryFor(g *Group, wc WorldContext, cfg Config) (category, rule string) {
	f := countFamilies(g.Primary)
	switch {
	case g.Side == SidePlatform:
		return CategoryMeasurementInfrastructure, "platform"
	case g.Rule == RuleGlobal:
		return CategoryGlobalInternetOutage, "global"
	case g.Side == SideObserver:
		category, rule = CategoryISPOutage, "observer_asn"
		if g.Rule == RuleObserverCountry {
			category, rule = CategoryRegionalInternetOutage, "observer_country"
		}
		others := f.availability + f.dropout + f.divergenceV4 + f.divergenceV6
		if others == 0 && f.loss == 0 && f.latency > 0 {
			category = CategoryElevatedLatency
		} else if others == 0 && f.latency == 0 && f.loss > 0 {
			category = CategoryPacketLoss
		}
		return category, rule
	}

	if hasKind(g.Corroborating, anomaly.KindBGPOriginChange, anomaly.KindRPKIInvalid) {
		return CategoryPotentialBGPHijack, "origin_change_on_related_prefix"
	}
	if hasKind(g.Corroborating, anomaly.KindBGPMassWithdrawal, anomaly.KindBGPLeakSuspected) {
		return CategoryRoutingAnomaly, "routing_event_on_related_prefix"
	}
	if f.divergenceV6 > 0 && f.divergenceV4 == 0 {
		if share, known := ipFamilyFailedShare(g.Primary, "4"); !known || share <= cfg.IPFamilyHealthyMaxFailed {
			return CategoryIPv6Connectivity, "only_ipv6_affected"
		}
	}
	if f.divergenceV4 > 0 && f.divergenceV6 == 0 {
		if share, known := ipFamilyFailedShare(g.Primary, "6"); !known || share <= cfg.IPFamilyHealthyMaxFailed {
			return CategoryIPv4Connectivity, "only_ipv4_affected"
		}
	}
	failing := f.availability + f.divergenceV4 + f.divergenceV6
	if failing == 0 && f.loss > 0 {
		return CategoryPacketLoss, "loss_without_failures"
	}
	if failing == 0 && f.latency > 0 {
		return CategoryElevatedLatency, "latency_without_loss"
	}
	if f.availability > 0 && f.tls == f.availability {
		return CategoryTLSInfrastructure, "tls_failures_only"
	}
	return categoryByTarget(g, wc), "target_category"
}

func categoryByTarget(g *Group, wc WorldContext) string {
	votes := map[string]int{}
	for _, id := range g.Targets {
		if t, ok := wc.Targets[id]; ok {
			votes[categoryOfTargetCategory(t.Category)]++
		}
	}
	if len(votes) == 0 {
		// A provider anomaly without target anomalies: the kind of the
		// provider is the best hint there is.
		switch wc.Providers[g.ProviderSlug].Kind {
		case "dns":
			return CategoryDNSResolverOutage
		case "cdn":
			return CategoryCDNDegradation
		case "cloud":
			return CategoryCloudRegionOutage
		case "isp":
			return CategoryISPOutage
		}
		return CategoryServiceOutage
	}
	best, bestN := "", -1
	for c, n := range votes {
		if n > bestN || (n == bestN && c < best) {
			best, bestN = c, n
		}
	}
	return best
}

func categoryOfTargetCategory(tc string) string {
	switch tc {
	case "dns_resolver":
		return CategoryDNSResolverOutage
	case "dns_root", "dns_tld", "dns_authoritative":
		return CategoryAuthoritativeDNSIssue
	case "cdn":
		return CategoryCDNDegradation
	case "cloud":
		return CategoryCloudRegionOutage
	case "ixp":
		return CategoryDatacenterConnectivity
	case "isp":
		return CategoryISPOutage
	}
	return CategoryServiceOutage
}
