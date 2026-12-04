package incidents

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

// All texts in this file are user-facing copy generated from templates and
// data. Rules: plain English, short sentences, numbers with coverage, UTC
// times, no dashes as punctuation, no cause that was not confirmed.

const maxObservations = 10

// Hypothesis is a possibility derived from a rule. It is always shown as a
// hypothesis, never as a cause.
type Hypothesis struct {
	Rule string
	Text string
}

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, pluralForm)
}

func percent(x float64) string {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return "0 %"
	}
	r := math.Round(x)
	if x > 0 && x < 10 && math.Abs(x-r) >= 0.05 {
		return fmt.Sprintf("%.1f %%", x)
	}
	return fmt.Sprintf("%.0f %%", r)
}

func share(failed, total uint64) string {
	if total == 0 {
		return "0 %"
	}
	return percent(100 * float64(failed) / float64(total))
}

func ms(x float64) string {
	if x < 10 {
		return fmt.Sprintf("%.1f ms", x)
	}
	return fmt.Sprintf("%.0f ms", x)
}

func clock(t time.Time) string { return t.UTC().Format("15:04") }

func sameDay(a, b time.Time) bool {
	return a.UTC().Format("2006-01-02") == b.UTC().Format("2006-01-02")
}

// between renders "between 14:02 and 14:09 UTC". The date is added when the
// range spans more than one day.
func between(from, to time.Time) string {
	if sameDay(from, to) {
		return fmt.Sprintf("between %s and %s UTC", clock(from), clock(to))
	}
	return fmt.Sprintf("between %s and %s UTC", from.UTC().Format("2006-01-02 15:04"), to.UTC().Format("2006-01-02 15:04"))
}

func since(from, ref time.Time) string {
	if sameDay(from, ref) {
		return fmt.Sprintf("since %s UTC", clock(from))
	}
	return fmt.Sprintf("since %s UTC", from.UTC().Format("2006-01-02 15:04"))
}

func typeNoun(t string) string {
	switch t {
	case "dns":
		return "DNS queries"
	case "http":
		return "HTTP requests"
	case "tls":
		return "TLS handshakes"
	case "tcp":
		return "TCP connections"
	case "ping":
		return "Pings"
	case "quic":
		return "QUIC handshakes"
	case "ntp":
		return "NTP queries"
	case "traceroute":
		return "Traceroutes"
	}
	return "Measurements"
}

func errorClassNoun(class string) string {
	switch class {
	case "timeout":
		return "timeouts"
	case "dns_timeout":
		return "DNS timeouts"
	case "dns_servfail":
		return "SERVFAIL answers"
	case "dns_nxdomain":
		return "NXDOMAIN answers"
	case "dns_refused":
		return "refused DNS queries"
	case "connection_refused":
		return "refused connections"
	case "connection_reset":
		return "connection resets"
	case "tls_handshake":
		return "failed TLS handshakes"
	case "tls_cert_expired":
		return "expired certificates"
	case "tls_cert_invalid":
		return "invalid certificates"
	case "http_status":
		return "HTTP error statuses"
	case "packet_loss", "no_icmp_reply":
		return "lost pings"
	case "network_unreachable", "host_unreachable", "no_route":
		return "unreachable networks"
	}
	return strings.ReplaceAll(class, "_", " ")
}

func measurementType(a *anomaly.Anomaly) string {
	if a.Dimension.Type != "" {
		return a.Dimension.Type
	}
	return a.Details.Type
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func scopeLabel(a *anomaly.Anomaly, wc WorldContext) string {
	if a.Details.ScopeLabel != "" {
		return a.Details.ScopeLabel
	}
	switch a.ScopeType {
	case anomaly.ScopeTarget:
		if id, err := uuid.Parse(a.ScopeID); err == nil {
			if t, ok := wc.Targets[id]; ok && t.Name != "" {
				return t.Name
			}
		}
		return "target " + shortID(a.ScopeID)
	case anomaly.ScopeASN:
		return "AS" + a.ScopeID
	case anomaly.ScopeProvider:
		if p, ok := wc.Providers[a.ScopeID]; ok && p.Name != "" {
			return p.Name
		}
	}
	return a.ScopeID
}

func targetName(id string, wc WorldContext) string {
	if u, err := uuid.Parse(id); err == nil {
		if t, ok := wc.Targets[u]; ok && t.Name != "" {
			return t.Name
		}
	}
	return "target " + shortID(id)
}

// GroupLabel is the name of what the incident is about.
func GroupLabel(g Group, wc WorldContext) string {
	switch {
	case g.Side == SidePlatform:
		return "Measurement platform"
	case g.Rule == RuleGlobal:
		return plural(len(g.Targets), "monitored target", "monitored targets")
	case g.Side == SideObserver:
		for i := range g.Primary {
			if g.Primary[i].Dimension.TargetID == "" && g.Primary[i].Details.ScopeLabel != "" {
				return g.Primary[i].Details.ScopeLabel
			}
		}
		for i := range g.Primary {
			if g.Primary[i].Details.ScopeLabel != "" {
				return g.Primary[i].Details.ScopeLabel
			}
		}
		if g.ASN != 0 {
			return fmt.Sprintf("AS%d", g.ASN)
		}
		return g.Country
	case g.Rule == RuleProvider:
		name := g.ProviderSlug
		if p, ok := wc.Providers[g.ProviderSlug]; ok && p.Name != "" {
			name = p.Name
		}
		if len(g.Targets) > 1 {
			return fmt.Sprintf("%s (%d targets)", name, len(g.Targets))
		}
		return name
	}
	if len(g.Targets) > 0 {
		if t, ok := wc.Targets[g.Targets[0]]; ok && t.Name != "" {
			return t.Name
		}
	}
	if len(g.Primary) > 0 {
		return scopeLabel(&g.Primary[0], wc)
	}
	return g.Key
}

func platformReason(r string) string {
	switch r {
	case "ingest_lag":
		return "ingest lag"
	case "ingest_stalled":
		return "ingest stalled"
	case "mass_offline":
		return "many nodes offline at once"
	case "volume_collapse":
		return "measurement volume collapsed"
	}
	return strings.ReplaceAll(r, "_", " ")
}

func platformReasons(g Group) []string {
	seen := map[string]bool{}
	var out []string
	for i := range g.Primary {
		if p := g.Primary[i].Details.Platform; p != nil {
			for _, r := range p.Reasons {
				if !seen[r] {
					seen[r] = true
					out = append(out, platformReason(r))
				}
			}
		}
	}
	return out
}

// Title describes what is observed. It never names a cause.
func Title(g Group, a Assessment, wc WorldContext) string {
	label := GroupLabel(g, wc)
	outage := a.Impact == anomaly.ImpactOutage
	f := countFamilies(g.Primary)
	dropoutOnly := f.dropout > 0 && f.dropout == len(g.Primary)
	switch g.Category {
	case CategoryMeasurementInfrastructure:
		if r := platformReasons(g); len(r) > 0 {
			return "Measurement platform: " + strings.Join(r, ", ")
		}
		return "Measurement platform: degraded"
	case CategoryGlobalInternetOutage:
		return "Widespread failures across " + label
	case CategoryDNSResolverOutage:
		if outage {
			return "DNS resolver " + label + ": queries failing"
		}
		return "DNS resolver " + label + ": elevated failure rate"
	case CategoryAuthoritativeDNSIssue:
		if outage {
			return "DNS " + label + ": queries failing"
		}
		return "DNS " + label + ": elevated failure rate"
	case CategoryElevatedLatency:
		if g.Side == SideObserver {
			return label + ": elevated latency from inside the network"
		}
		return label + ": elevated latency"
	case CategoryPacketLoss:
		if g.Side == SideObserver {
			return label + ": packet loss from inside the network"
		}
		return label + ": packet loss"
	case CategoryIPv6Connectivity:
		return label + ": failing over IPv6"
	case CategoryIPv4Connectivity:
		return label + ": failing over IPv4"
	case CategoryTLSInfrastructure:
		return label + ": TLS handshakes failing"
	case CategoryRoutingAnomaly:
		return label + ": problems with a concurrent routing change"
	case CategoryPotentialBGPHijack:
		return label + ": problems with a concurrent origin change on a related prefix"
	case CategoryRegionalInternetOutage:
		if dropoutOnly {
			return label + ": nodes went offline together"
		}
		return label + ": connectivity problems across several networks"
	case CategoryISPOutage:
		if g.Side == SideObserver {
			if dropoutOnly {
				return label + ": nodes went offline together"
			}
			return label + ": connectivity problems seen from inside the network"
		}
	}
	if outage {
		return label + ": not reachable from several networks"
	}
	return label + ": elevated failure rate"
}

func peakCoverage(a *anomaly.Anomaly) (affected, observing, networks int) {
	if p := a.Details.Peak; p != nil && p.NodesObserving > 0 {
		return p.NodesAffected, p.NodesObserving, p.ASNsAffected
	}
	return a.NodesAffected, a.NodesObserving, a.ASNsAffected
}

// failureCounts returns the measurement counts and the time range of an
// anomaly: cumulative since the onset when the detector provides it, else
// the last evaluation window.
func failureCounts(a *anomaly.Anomaly) (failed, total uint64, from, to time.Time) {
	from, to = a.WindowStart, a.WindowEnd
	if o := a.Details.Observed; o != nil {
		failed, total = o.Failed, o.Total
	}
	if c := a.Details.Cumulative; c != nil && c.Total > 0 {
		failed, total, from, to = c.Failed, c.Total, c.From, c.Through
	}
	if a.Details.OnsetAt != nil {
		from = *a.Details.OnsetAt
	}
	if a.Details.LastBadAt != nil {
		to = *a.Details.LastBadAt
	}
	if to.Before(from) {
		to = from
	}
	return failed, total, from, to
}

func ipPrefix(a *anomaly.Anomaly) string {
	switch a.Dimension.IPVersion {
	case 4:
		return "IPv4 "
	case 6:
		return "IPv6 "
	}
	return ""
}

func withIPPrefix(prefix, noun string) string {
	if prefix == "" {
		return noun
	}
	// "IPv6 DNS queries", "IPv6 pings".
	if strings.HasPrefix(noun, "DNS") || strings.HasPrefix(noun, "HTTP") || strings.HasPrefix(noun, "TLS") ||
		strings.HasPrefix(noun, "TCP") || strings.HasPrefix(noun, "QUIC") || strings.HasPrefix(noun, "NTP") {
		return prefix + noun
	}
	return prefix + strings.ToLower(noun[:1]) + noun[1:]
}

// ObservationFor renders one anomaly as a measured fact.
func ObservationFor(a anomaly.Anomaly, wc WorldContext) string {
	label := scopeLabel(&a, wc)
	d := &a.Details
	switch d.Family {
	case anomaly.FamilyAvailability:
		failed, total, from, to := failureCounts(&a)
		noun := withIPPrefix(ipPrefix(&a), typeNoun(measurementType(&a)))
		affected, observing, networks := peakCoverage(&a)
		switch a.ScopeType {
		case anomaly.ScopeASN, anomaly.ScopeCountry:
			if a.Dimension.TargetID != "" {
				return fmt.Sprintf("From %s, %s to %s failed for %s of %d measurements %s.",
					label, lowerFirst(noun), targetName(a.Dimension.TargetID, wc), share(failed, total), total, between(from, to))
			}
			s := fmt.Sprintf("Nodes in %s failed %s of %d measurements", label, share(failed, total), total)
			if ind := d.Independence; ind != nil && ind.TargetsAffected > 0 {
				s += fmt.Sprintf(" to %s", plural(ind.TargetsAffected, "target", "targets"))
				if ind.TargetNetworks > 0 {
					s += fmt.Sprintf(" in %s", plural(ind.TargetNetworks, "network", "networks"))
				}
			}
			s += " " + between(from, to) + "."
			if observing > 0 {
				s += fmt.Sprintf(" At the peak, %d of %s there were affected.", affected, plural(observing, "node", "nodes"))
			}
			return s
		}
		s := fmt.Sprintf("%s to %s failed for %s of %d measurements %s.", noun, label, share(failed, total), total, between(from, to))
		if observing > 0 {
			s += fmt.Sprintf(" At the peak, %d of %s in %s saw failures.", affected, plural(observing, "node", "nodes"),
				plural(networks, "network", "networks"))
		}
		return s

	case anomaly.FamilyDivergence:
		bad, good := "6", "4"
		if a.Kind == anomaly.KindIPv4Divergence || a.Dimension.IPVersion == 4 {
			bad, good = "4", "6"
		}
		noun := lowerFirst(typeNoun(measurementType(&a)))
		_, _, from, to := failureCounts(&a)
		b, okBad := d.ByIPVersion[bad]
		gd, okGood := d.ByIPVersion[good]
		if okBad && okGood && b.Total > 0 && gd.Total > 0 {
			return fmt.Sprintf("IPv%s %s to %s failed for %s of %d measurements, while IPv%s failed for %s of %d, %s.",
				bad, noun, label, share(b.Failed, b.Total), b.Total, good, share(gd.Failed, gd.Total), gd.Total, between(from, to))
		}
		failed, total, _, _ := failureCounts(&a)
		return fmt.Sprintf("IPv%s %s to %s failed for %s of %d measurements %s, while IPv%s kept working.",
			bad, noun, label, share(failed, total), total, between(from, to), good)

	case anomaly.FamilyLatency:
		affected, observing, networks := peakCoverage(&a)
		from := onsetOf(&a)
		if l := d.Latency; l != nil {
			s := fmt.Sprintf("Median latency to %s rose from %s to %s (+%s)", label, ms(l.BaselineP50Ms), ms(l.P50Ms), percent(100*l.RelChange))
			if a.ScopeType == anomaly.ScopeASN || a.ScopeType == anomaly.ScopeCountry {
				s = fmt.Sprintf("Median latency from %s rose from %s to %s (+%s)", label, ms(l.BaselineP50Ms), ms(l.P50Ms), percent(100*l.RelChange))
			}
			if observing > 0 {
				s += fmt.Sprintf(", seen from %d of %s in %s", affected, plural(observing, "node", "nodes"), plural(networks, "network", "networks"))
			}
			return s + " " + since(from, a.WindowEnd) + "."
		}
		return fmt.Sprintf("Latency to %s is above its baseline %s.", label, since(from, a.WindowEnd))

	case anomaly.FamilyLoss:
		affected, observing, networks := peakCoverage(&a)
		from := onsetOf(&a)
		s := fmt.Sprintf("Packet loss to %s is above its baseline", label)
		if d.Observed != nil && d.Observed.LossPct != nil && d.Baseline != nil {
			s = fmt.Sprintf("Packet loss to %s rose from %s to %s", label, percent(d.Baseline.Location), percent(*d.Observed.LossPct))
		}
		if observing > 0 {
			s += fmt.Sprintf(", seen from %d of %s in %s", affected, plural(observing, "node", "nodes"), plural(networks, "network", "networks"))
		}
		return s + " " + since(from, a.WindowEnd) + "."

	case anomaly.FamilyDropout:
		if dr := d.Dropout; dr != nil {
			return fmt.Sprintf("%d of %s in %s went offline within %s.", dr.NodesOffline, plural(dr.NodesTotal, "node", "nodes"),
				label, minutes(time.Duration(dr.WindowSec)*time.Second))
		}
		return fmt.Sprintf("%d of %s in %s went offline together.", a.NodesAffected, plural(a.NodesObserving, "node", "nodes"), label)

	case anomaly.FamilyRouting:
		r := d.Routing
		if r == nil {
			return "A routing event was observed on a related prefix."
		}
		s := fmt.Sprintf("A routing event was observed for prefix %s", r.Prefix)
		if sum := strings.TrimRight(strings.TrimSpace(r.Summary), "."); sum != "" {
			s += ": " + sum
		} else if r.RoutingKind != "" {
			s += ": " + strings.ReplaceAll(r.RoutingKind, "_", " ")
		}
		var parts []string
		if r.OriginASN != 0 {
			parts = append(parts, fmt.Sprintf("origin AS%d", r.OriginASN))
		}
		if r.PreviousOriginASN != 0 && r.PreviousOriginASN != r.OriginASN {
			parts = append(parts, fmt.Sprintf("previously AS%d", r.PreviousOriginASN))
		}
		if r.PeersSeen > 0 {
			parts = append(parts, "seen by "+plural(r.PeersSeen, "peer", "peers"))
		}
		if len(parts) > 0 {
			s += " (" + strings.Join(parts, ", ") + ")"
		}
		return s + "."

	case anomaly.FamilyExternal:
		e := d.External
		if e == nil {
			return fmt.Sprintf("%s reports a problem on its status page.", label)
		}
		name := e.ProviderName
		if name == "" {
			name = label
		}
		s := fmt.Sprintf("%s reports on its status page: %q", name, e.Title)
		if e.Status != "" {
			s += fmt.Sprintf(" (status: %s)", e.Status)
		}
		return s + "."

	case anomaly.FamilyPath:
		if p := d.Path; p != nil {
			where := "to " + label
			if a.ScopeType == anomaly.ScopeASN {
				where = "from " + label
			}
			return fmt.Sprintf("%d of %s %s changed to an AS path not seen in the previous %s.", p.PairsChanged,
				plural(p.PairsObserved, "measured path", "measured paths"), where, plural(p.BaselineDays, "day", "days"))
		}
		return fmt.Sprintf("Several traceroute paths to %s changed.", label)

	case anomaly.FamilyPlatform:
		p := d.Platform
		if p == nil {
			return "The measurement platform reports a problem."
		}
		var parts []string
		for _, r := range p.Reasons {
			switch r {
			case "ingest_lag", "ingest_stalled":
				parts = append(parts, fmt.Sprintf("the newest measurement is %.0f s old", p.IngestLagSec))
			case "mass_offline":
				parts = append(parts, fmt.Sprintf("%d of %s went offline at once", p.NodesOffline, plural(p.NodesTotal, "node", "nodes")))
			case "volume_collapse":
				if p.VolumeRatio != nil {
					parts = append(parts, fmt.Sprintf("measurement volume is at %s of the expected volume", percent(100**p.VolumeRatio)))
				} else {
					parts = append(parts, "measurement volume collapsed")
				}
			default:
				parts = append(parts, platformReason(r))
			}
		}
		if len(parts) == 0 {
			return "The measurement platform reports a problem."
		}
		return "Measurement platform: " + strings.Join(parts, ", ") + ". Conclusions about the Internet are paused."
	}
	return fmt.Sprintf("An anomaly of kind %s was detected for %s.", strings.ReplaceAll(a.Kind, "_", " "), label)
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	// Keep acronyms: "DNS queries" stays, "Pings" becomes "pings".
	if len(s) > 1 && s[1] >= 'A' && s[1] <= 'Z' {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func errorClassLine(list []anomaly.Anomaly) string {
	sum := map[string]uint64{}
	for i := range list {
		if list[i].Details.Family != anomaly.FamilyAvailability {
			continue
		}
		for class, n := range list[i].Details.ErrorClasses {
			if class != "" {
				sum[class] += n
			}
		}
	}
	if len(sum) == 0 {
		return ""
	}
	type kv struct {
		class string
		n     uint64
	}
	var all []kv
	for c, n := range sum {
		all = append(all, kv{c, n})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].n != all[j].n {
			return all[i].n > all[j].n
		}
		return all[i].class < all[j].class
	})
	if len(all) > 3 {
		all = all[:3]
	}
	parts := make([]string, len(all))
	for i, e := range all {
		parts[i] = fmt.Sprintf("%s (%d)", errorClassNoun(e.class), e.n)
	}
	return "Most common failure types in the last window: " + strings.Join(parts, ", ") + "."
}

// Observations lists the measured facts of a group, one per linked anomaly.
func Observations(g Group, wc WorldContext) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	// Pooled and target-level anomalies first, single-target observer
	// anomalies after them.
	ordered := append([]anomaly.Anomaly(nil), g.Primary...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Dimension.TargetID == "" && ordered[j].Dimension.TargetID != ""
	})
	for i, a := range ordered {
		if i >= maxObservations {
			add(fmt.Sprintf("%s are linked as evidence.", plural(len(ordered)-maxObservations, "further anomaly", "further anomalies")))
			break
		}
		add(ObservationFor(a, wc))
	}
	add(errorClassLine(g.Primary))
	for _, a := range g.Corroborating {
		add(ObservationFor(a, wc))
	}
	return out
}

// Hypotheses derives possibilities from rules. Every text is worded as a
// suggestion.
func Hypotheses(g Group, a Assessment, wc WorldContext, cfg Config) []Hypothesis {
	var out []Hypothesis
	add := func(rule, text string) { out = append(out, Hypothesis{Rule: rule, Text: text}) }
	label := GroupLabel(g, wc)
	f := countFamilies(g.Primary)
	if g.Side == SidePlatform {
		return nil
	}

	switch {
	case g.Rule == RuleObserverASN:
		add("limited_to_asn", fmt.Sprintf("The pattern is limited to nodes in %s, which suggests a problem in or near that network.", label))
	case g.Rule == RuleObserverCountry:
		if n := len(a.AffectedASNs); n >= 2 {
			add("limited_to_country", fmt.Sprintf("The pattern is limited to nodes in %s, across %d networks, which suggests a regional problem.", label, n))
		} else {
			add("limited_to_country", fmt.Sprintf("The pattern is limited to nodes in %s, which suggests a regional problem.", label))
		}
	case g.Rule == RuleGlobal && a.ASNsObserving > 0 && 2*a.ASNsAffected >= a.ASNsObserving:
		add("seen_from_many_networks", fmt.Sprintf("The problem is seen from %s in %s and affects %s, which suggests a widespread problem rather than a problem at a single service.",
			plural(a.ASNsAffected, "independent network", "independent networks"), plural(a.CountriesAffected, "country", "countries"), label))
	case g.Rule == RuleGlobal && a.ASNsObserving > 0:
		add("partial", fmt.Sprintf("Only %d of %d observing networks see the failures of %s, which suggests a regional problem rather than a global one.",
			a.ASNsAffected, a.ASNsObserving, label))
	case a.ASNsObserving > 0 && 2*a.ASNsAffected >= a.ASNsObserving:
		add("seen_from_many_networks", fmt.Sprintf("The problem is seen from %s in %s, which suggests a problem at %s or close to it rather than in the access networks.",
			plural(a.ASNsAffected, "independent network", "independent networks"), plural(a.CountriesAffected, "country", "countries"), label))
	case a.ASNsObserving > 0:
		add("partial", fmt.Sprintf("Only %d of %d observing networks are affected, which suggests a partial or regional problem rather than one that affects all users of %s.",
			a.ASNsAffected, a.ASNsObserving, label))
	}
	if g.Side == SideObserver && f.dropout > 0 && f.dropout == len(g.Primary) {
		add("dropout_only", "Nodes going offline is missing data, not proof of an outage. The network may be down, or the nodes may have lost contact for another reason.")
	}
	switch g.CategoryRule {
	case "only_ipv6_affected":
		add("ipv6_only", "IPv4 works while IPv6 fails, which suggests a problem on the IPv6 path or at the IPv6 address of the service.")
	case "only_ipv4_affected":
		add("ipv4_only", "IPv6 works while IPv4 fails, which suggests a problem on the IPv4 path or at the IPv4 address of the service.")
	case "latency_without_loss":
		add("latency_without_loss", "Latency is elevated without additional failures or packet loss, which suggests congestion or a longer path rather than an outage.")
	}
	if g.Rule == RuleProvider && len(g.Targets) > 0 {
		name := g.ProviderSlug
		total := 0
		if p, ok := wc.Providers[g.ProviderSlug]; ok {
			total = p.MonitoredTargets
			if p.Name != "" {
				name = p.Name
			}
		}
		if total >= len(g.Targets) {
			add("provider_wide", fmt.Sprintf("%d of %d monitored targets of %s are affected at the same time, which suggests a problem at the provider rather than at a single service.",
				len(g.Targets), total, name))
		} else {
			add("provider_wide", fmt.Sprintf("%s of %s are affected at the same time, which suggests a problem at the provider rather than at a single service.",
				plural(len(g.Targets), "monitored target", "monitored targets"), name))
		}
	}

	var timeouts, servfail, dnsTotal uint64
	for i := range g.Primary {
		p := &g.Primary[i]
		if p.Details.Family != anomaly.FamilyAvailability || (measurementType(p) != "dns" && p.Kind != anomaly.KindDNSFailure) {
			continue
		}
		for class, n := range p.Details.ErrorClasses {
			switch class {
			case "":
				continue
			case "dns_timeout", "timeout":
				timeouts += n
			case "dns_servfail":
				servfail += n
			}
			dnsTotal += n
		}
	}
	if dnsTotal > 0 {
		switch {
		case float64(timeouts) >= 0.6*float64(dnsTotal):
			add("dns_timeouts", "Most failed DNS queries are timeouts, which suggests the resolver is not reachable or not answering.")
		case float64(servfail) >= 0.6*float64(dnsTotal):
			add("dns_servfail", "Most failed DNS queries are SERVFAIL answers, which suggests the resolver is reachable but cannot resolve names.")
		}
	}

	var origin, routing bool
	for i := range g.Corroborating {
		c := &g.Corroborating[i]
		r := c.Details.Routing
		if c.Details.Family != anomaly.FamilyRouting || r == nil {
			continue
		}
		switch c.Kind {
		case anomaly.KindBGPOriginChange:
			if origin {
				continue
			}
			origin = true
			if r.PreviousOriginASN != 0 && r.PreviousOriginASN != r.OriginASN {
				add("origin_change", fmt.Sprintf("The origin of %s changed from AS%d to AS%d at about the same time. This can be a hijack or a legitimate change. It is not confirmed.",
					r.Prefix, r.PreviousOriginASN, r.OriginASN))
			} else {
				add("origin_change", fmt.Sprintf("A new origin AS%d was seen for %s at about the same time. This can be a hijack or a legitimate change. It is not confirmed.",
					r.OriginASN, r.Prefix))
			}
		case anomaly.KindRPKIInvalid:
			if origin {
				continue
			}
			origin = true
			add("origin_change", fmt.Sprintf("An announcement of %s by AS%d is RPKI invalid. This can be a hijack or a misconfiguration. It is not confirmed.",
				r.Prefix, r.OriginASN))
		default:
			if routing {
				continue
			}
			routing = true
			add("routing_change", fmt.Sprintf("A routing change on a related prefix (%s) was observed at about the same time. It may be related. This is not confirmed.", r.Prefix))
		}
	}
	return out
}

// StatusPageCause quotes a linked official status page event with its
// source. It returns nil when no such event is linked.
func StatusPageCause(g Group) *string {
	for i := range g.Corroborating {
		e := g.Corroborating[i].Details.External
		if g.Corroborating[i].Details.Family != anomaly.FamilyExternal || e == nil || e.Title == "" {
			continue
		}
		name := e.ProviderName
		if name == "" {
			name = e.ProviderSlug
		}
		s := fmt.Sprintf("%q (source: status page of %s", e.Title, name)
		if e.URL != "" {
			s += ", " + e.URL
		}
		s += ")"
		return &s
	}
	return nil
}

// Summary is the first observation plus one sentence on the state.
func Summary(observations []string, s State) string {
	var state string
	switch s.Status {
	case StatusSuspected, StatusInvestigating:
		state = "Not confirmed yet."
	case StatusConfirmed:
		state = "Confirmed."
		if s.ConfirmedAt != nil {
			state = fmt.Sprintf("Confirmed at %s UTC.", clock(*s.ConfirmedAt))
		}
	case StatusMonitoring:
		state = "No further signals. The recovery is being watched."
		if s.RecoveringSince != nil {
			state = fmt.Sprintf("No further signals since %s UTC. The recovery is being watched.", clock(*s.RecoveringSince))
		}
	case StatusResolved:
		state = "Resolved."
		if s.ResolvedAt != nil {
			state = fmt.Sprintf("Resolved at %s UTC.", clock(*s.ResolvedAt))
		}
	case StatusFalsePositive:
		state = "Closed as a false positive."
	}
	if len(observations) == 0 {
		return state
	}
	return observations[0] + " " + state
}

func correlationRuleText(g Group, cfg Config) string {
	switch g.Rule {
	case RulePlatform:
		return "Correlation rule platform: an open measurement_infrastructure anomaly."
	case RuleObserverASN:
		return fmt.Sprintf("Correlation rule observer_asn: a pooled anomaly of severity minor or higher for one network, or anomalies for at least %d distinct targets seen from it.", cfg.ObserverMinTargets)
	case RuleObserverCountry:
		return fmt.Sprintf("Correlation rule observer_country: a pooled anomaly of severity minor or higher for one country, or anomalies for at least %d distinct targets seen from it.", cfg.ObserverMinTargets)
	case RuleProvider:
		return fmt.Sprintf("Correlation rule provider: an open provider anomaly, or anomalies for at least %d targets of one provider that are at least %s of its monitored targets.",
			cfg.ProviderMinTargets, percent(100*cfg.ProviderMinShare))
	case RuleGlobal:
		return fmt.Sprintf("Correlation rule global: anomalies for at least %d targets, at least %s of all monitored targets, from at least 3 providers.",
			cfg.GlobalMinTargets, percent(100*cfg.GlobalMinShare))
	}
	return "Correlation rule target: at least one open anomaly of severity minor or higher for the target, seen from independent networks."
}

func categoryRuleText(g Group, cfg Config) string {
	var why string
	switch g.CategoryRule {
	case "platform":
		why = "the platform itself is affected"
	case "global":
		why = "the global rule formed the group"
	case "observer_asn":
		why = "the problem is seen from inside one network"
	case "observer_country":
		why = "the problem is seen from inside one country"
	case "origin_change_on_related_prefix":
		why = "an origin change or an RPKI invalid announcement on a related prefix was observed at the same time (a suspicion, not a confirmed cause)"
	case "routing_event_on_related_prefix":
		why = "a mass withdrawal or a suspected leak on a related prefix was observed at the same time (a suspicion, not a confirmed cause)"
	case "only_ipv6_affected":
		why = fmt.Sprintf("IPv6 fails while the IPv4 failure share is at most %s", percent(100*cfg.IPFamilyHealthyMaxFailed))
	case "only_ipv4_affected":
		why = fmt.Sprintf("IPv4 fails while the IPv6 failure share is at most %s", percent(100*cfg.IPFamilyHealthyMaxFailed))
	case "loss_without_failures":
		why = "packet loss rose without failing measurements"
	case "latency_without_loss":
		why = "latency rose without failing measurements or packet loss"
	case "tls_failures_only":
		why = "all failing measurements are TLS failures"
	default:
		why = "chosen from the category of the affected targets"
	}
	return fmt.Sprintf("Category %s (rule %s): %s.", g.Category, g.CategoryRule, why)
}

// Explanation lists the rules that fired with their thresholds.
func Explanation(g Group, a Assessment, s State, wc WorldContext, cfg Config) []string {
	out := []string{}
	for i := range g.Primary {
		if i >= maxObservations {
			break
		}
		p := &g.Primary[i]
		label := scopeLabel(p, wc)
		if p.Dimension.TargetID != "" {
			label += ", " + targetName(p.Dimension.TargetID, wc)
		}
		if p.Details.Explanation != "" {
			out = append(out, fmt.Sprintf("Detector %s (%s): %s", p.Kind, label, p.Details.Explanation))
		} else {
			out = append(out, fmt.Sprintf("Detector %s (%s): rule %s.", p.Kind, label, p.Details.Rule))
		}
	}
	out = append(out, correlationRuleText(g, cfg), categoryRuleText(g, cfg))
	need := fmt.Sprintf("at least %.0f s since detection and %s", cfg.ConfirmMinDuration.Seconds(), a.IndependenceText)
	if s.ConfirmedAt != nil {
		out = append(out, fmt.Sprintf("Confirmed at %s UTC. The rule needs %s.", clock(*s.ConfirmedAt), need))
	} else {
		out = append(out, fmt.Sprintf("Not confirmed. The rule needs %s.", need))
	}
	ct := a.ConfidenceTerms
	if ct.Fixed {
		out = append(out, fmt.Sprintf("Confidence %.2f: fixed value for platform incidents.", a.Confidence))
	} else {
		line := fmt.Sprintf("Confidence %.2f = %.2f*%.2f (independent perspectives) + %.2f*%.2f (effect size) + %.2f*%.2f (duration) + %.2f*%.2f (corroboration) + %.2f*%.2f (coverage and data quality).",
			a.Confidence, weightPerspectives, ct.Perspectives, weightEffect, ct.Effect, weightDuration, ct.Duration,
			weightCorroboration, ct.Corroboration, weightQuality, ct.Quality)
		if ct.Cap > 0 {
			line += fmt.Sprintf(" Capped at %.2f because %s.", ct.Cap, ct.CapReason)
		}
		out = append(out, line)
	}
	st := a.SeverityTerms
	if st.Fixed {
		out = append(out, fmt.Sprintf("Severity %s: fixed rule for platform incidents.", a.Severity))
	} else {
		line := fmt.Sprintf("Severity %s: score %.2f = %.2f (impact) * (0.4 + 0.6*%.2f breadth) * %.2f (priority). Thresholds: critical %.2f, major %.2f, moderate %.2f, minor %.2f.",
			a.Severity, st.Score, st.Impact, st.Breadth, st.Priority, cfg.SeverityCritical, cfg.SeverityMajor, cfg.SeverityModerate, cfg.SeverityMinor)
		if st.Cap != "" {
			line += fmt.Sprintf(" Capped at %s because only latency is affected.", st.Cap)
		}
		out = append(out, line)
	}
	return out
}
