package incidents

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// All texts in this file are user-facing copy generated from templates and
// data. Rules: plain English, short sentences, numbers with coverage, UTC
// times, no dashes as punctuation, no cause that was not confirmed.
//
// Every sentence is also produced as a key with params (package loctext), so
// that a client can phrase it in its own language. The English templates of
// those keys live in packages/i18n (namespace "texts") and must say exactly
// what the English sentence here says. A sentence that has no key form (an
// unknown code, a status page title folded into a summary) gets nil, and the
// client shows the English sentence.

const maxObservations = 10

type ltext = loctext.LocalizedText

// Hypothesis is a possibility derived from a rule. It is always shown as a
// hypothesis, never as a cause.
type Hypothesis struct {
	Rule string
	Text string
	// Loc is Text as a key with params, nil when there is none.
	Loc *ltext
}

// phrase is a name or noun phrase inside a generated sentence: the English
// words and what a client needs to say it. loc is a string for a name or a
// code, a *ltext for words.
type phrase struct {
	en  string
	loc any
}

func named(s string) phrase { return phrase{en: s, loc: s} }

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

// pct is the number percent writes, as a parameter.
func pct(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	r := math.Round(x)
	if x > 0 && x < 10 && math.Abs(x-r) >= 0.05 {
		return loctext.Round(x, 1)
	}
	return r
}

func share(failed, total uint64) string {
	if total == 0 {
		return "0 %"
	}
	return percent(100 * float64(failed) / float64(total))
}

func shareValue(failed, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return pct(100 * float64(failed) / float64(total))
}

func ms(x float64) string {
	if x < 10 {
		return fmt.Sprintf("%.1f ms", x)
	}
	return fmt.Sprintf("%.0f ms", x)
}

// msValue is the number ms writes, as a parameter.
func msValue(x float64) float64 {
	if x < 10 {
		return loctext.Round(x, 1)
	}
	return loctext.Round(x, 0)
}

func clock(t time.Time) string { return t.UTC().Format("15:04") }

func sameDay(a, b time.Time) bool {
	return a.UTC().Format("2006-01-02") == b.UTC().Format("2006-01-02")
}

// between renders "between 14:02 and 14:09 UTC". The date is added when the
// range spans more than one day. The params of a text carry both times; the
// client applies the same rule.
func between(from, to time.Time) string {
	if sameDay(from, to) {
		return fmt.Sprintf("between %s and %s UTC", clock(from), clock(to))
	}
	return fmt.Sprintf("between %s and %s UTC", from.UTC().Format("2006-01-02 15:04"), to.UTC().Format("2006-01-02 15:04"))
}

// since renders "since 14:02 UTC", with the date when ref is on another day.
// Texts carry from as "since" and ref as "as_of".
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

// measurementsText is the noun of typeNoun, with the IP version in front when
// ip is 4 or 6. Clients write it in lower case and capitalise it at the start
// of a sentence.
func measurementsText(measurementType string, ip int) *ltext {
	return loctext.New("incident.measurements", loctext.P{"type": measurementType, "ip": ip})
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

// knownErrorClass reports whether errorClassNoun has a word for class, and so
// the client dictionary as well.
func knownErrorClass(class string) bool {
	return errorClassNoun(class) != strings.ReplaceAll(class, "_", " ")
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

const platformLabel = "Measurement platform"

func platformPhrase() phrase {
	return phrase{en: platformLabel, loc: loctext.New("incident.label.platform", nil)}
}

func targetIDPhrase(id string) phrase {
	return phrase{en: "target " + shortID(id), loc: loctext.New("incident.label.target_id", loctext.P{"id": shortID(id)})}
}

// labelPhrase is a scope label set by the detector: a name, except for the
// platform.
func labelPhrase(s string) phrase {
	if s == platformLabel {
		return platformPhrase()
	}
	return named(s)
}

func scopeLabel(a *anomaly.Anomaly, wc WorldContext) string { return scopePhrase(a, wc).en }

func scopePhrase(a *anomaly.Anomaly, wc WorldContext) phrase {
	if a.Details.ScopeLabel != "" {
		return labelPhrase(a.Details.ScopeLabel)
	}
	switch a.ScopeType {
	case anomaly.ScopeTarget:
		if id, err := uuid.Parse(a.ScopeID); err == nil {
			if t, ok := wc.Targets[id]; ok && t.Name != "" {
				return named(t.Name)
			}
		}
		return targetIDPhrase(a.ScopeID)
	case anomaly.ScopeASN:
		return named("AS" + a.ScopeID)
	case anomaly.ScopeProvider:
		if p, ok := wc.Providers[a.ScopeID]; ok && p.Name != "" {
			return named(p.Name)
		}
	}
	return named(a.ScopeID)
}

func targetName(id string, wc WorldContext) string { return targetPhrase(id, wc).en }

func targetPhrase(id string, wc WorldContext) phrase {
	if u, err := uuid.Parse(id); err == nil {
		if t, ok := wc.Targets[u]; ok && t.Name != "" {
			return named(t.Name)
		}
	}
	return targetIDPhrase(id)
}

// GroupLabel is the name of what the incident is about.
func GroupLabel(g Group, wc WorldContext) string { return groupPhrase(g, wc).en }

func groupPhrase(g Group, wc WorldContext) phrase {
	switch {
	case g.Side == SidePlatform:
		return platformPhrase()
	case g.Rule == RuleGlobal:
		return phrase{en: plural(len(g.Targets), "monitored target", "monitored targets"),
			loc: loctext.New("incident.label.monitored_targets", loctext.P{"count": len(g.Targets)})}
	case g.Side == SideObserver:
		for i := range g.Primary {
			if g.Primary[i].Dimension.TargetID == "" && g.Primary[i].Details.ScopeLabel != "" {
				return labelPhrase(g.Primary[i].Details.ScopeLabel)
			}
		}
		for i := range g.Primary {
			if g.Primary[i].Details.ScopeLabel != "" {
				return labelPhrase(g.Primary[i].Details.ScopeLabel)
			}
		}
		if g.ASN != 0 {
			return named(fmt.Sprintf("AS%d", g.ASN))
		}
		return named(g.Country)
	case g.Rule == RuleProvider:
		name := g.ProviderSlug
		if p, ok := wc.Providers[g.ProviderSlug]; ok && p.Name != "" {
			name = p.Name
		}
		if len(g.Targets) > 1 {
			return phrase{en: fmt.Sprintf("%s (%d targets)", name, len(g.Targets)),
				loc: loctext.New("incident.label.provider_targets", loctext.P{"name": name, "count": len(g.Targets)})}
		}
		return named(name)
	}
	if len(g.Targets) > 0 {
		if t, ok := wc.Targets[g.Targets[0]]; ok && t.Name != "" {
			return named(t.Name)
		}
	}
	if len(g.Primary) > 0 {
		return scopePhrase(&g.Primary[0], wc)
	}
	return named(g.Key)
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

// platformReasonText is the nested text of platformReason, nil for a reason
// without a word.
func platformReasonText(r string) *ltext {
	switch r {
	case "ingest_lag", "ingest_stalled", "mass_offline", "volume_collapse":
		return loctext.New("incident.platform_reason", loctext.P{"reason": r})
	}
	return nil
}

func platformReasons(g Group) ([]string, []*ltext) {
	seen := map[string]bool{}
	var out []string
	var locs []*ltext
	for i := range g.Primary {
		if p := g.Primary[i].Details.Platform; p != nil {
			for _, r := range p.Reasons {
				if !seen[r] {
					seen[r] = true
					out = append(out, platformReason(r))
					locs = append(locs, platformReasonText(r))
				}
			}
		}
	}
	return out, locs
}

// all returns list when no entry is nil.
func all(list []*ltext) ([]*ltext, bool) {
	for _, t := range list {
		if t == nil {
			return nil, false
		}
	}
	return list, true
}

// Title describes what is observed. It never names a cause.
func Title(g Group, a Assessment, wc WorldContext) string {
	s, _ := title(g, a, wc)
	return s
}

// TitleText is Title as a key with params, nil when there is none.
func TitleText(g Group, a Assessment, wc WorldContext) *ltext {
	_, t := title(g, a, wc)
	return t
}

func title(g Group, a Assessment, wc WorldContext) (string, *ltext) {
	label := groupPhrase(g, wc)
	about := func(key string) *ltext { return loctext.New(key, loctext.P{"label": label.loc}) }
	outage := a.Impact == anomaly.ImpactOutage
	f := countFamilies(g.Primary)
	dropoutOnly := f.dropout > 0 && f.dropout == len(g.Primary)
	switch g.Category {
	case CategoryMeasurementInfrastructure:
		if r, locs := platformReasons(g); len(r) > 0 {
			var t *ltext
			if list, ok := all(locs); ok {
				t = loctext.New("incident.title.platform", loctext.P{"reasons": list})
			}
			return "Measurement platform: " + strings.Join(r, ", "), t
		}
		return "Measurement platform: degraded", loctext.New("incident.title.platform_degraded", nil)
	case CategoryGlobalInternetOutage:
		return "Widespread failures across " + label.en, about("incident.title.widespread")
	case CategoryDNSResolverOutage:
		if outage {
			return "DNS resolver " + label.en + ": queries failing", about("incident.title.resolver_failing")
		}
		return "DNS resolver " + label.en + ": elevated failure rate", about("incident.title.resolver_elevated")
	case CategoryAuthoritativeDNSIssue:
		if outage {
			return "DNS " + label.en + ": queries failing", about("incident.title.dns_failing")
		}
		return "DNS " + label.en + ": elevated failure rate", about("incident.title.dns_elevated")
	case CategoryElevatedLatency:
		if g.Side == SideObserver {
			return label.en + ": elevated latency from inside the network", about("incident.title.latency_inside")
		}
		return label.en + ": elevated latency", about("incident.title.latency")
	case CategoryPacketLoss:
		if g.Side == SideObserver {
			return label.en + ": packet loss from inside the network", about("incident.title.loss_inside")
		}
		return label.en + ": packet loss", about("incident.title.loss")
	case CategoryIPv6Connectivity:
		return label.en + ": failing over IPv6", about("incident.title.ipv6")
	case CategoryIPv4Connectivity:
		return label.en + ": failing over IPv4", about("incident.title.ipv4")
	case CategoryTLSInfrastructure:
		return label.en + ": TLS handshakes failing", about("incident.title.tls")
	case CategoryRoutingAnomaly:
		return label.en + ": problems with a concurrent routing change", about("incident.title.routing_change")
	case CategoryPotentialBGPHijack:
		return label.en + ": problems with a concurrent origin change on a related prefix", about("incident.title.origin_change")
	case CategoryRegionalInternetOutage:
		if dropoutOnly {
			return label.en + ": nodes went offline together", about("incident.title.nodes_offline")
		}
		return label.en + ": connectivity problems across several networks", about("incident.title.regional")
	case CategoryISPOutage:
		if g.Side == SideObserver {
			if dropoutOnly {
				return label.en + ": nodes went offline together", about("incident.title.nodes_offline")
			}
			return label.en + ": connectivity problems seen from inside the network", about("incident.title.isp_inside")
		}
	}
	if outage {
		return label.en + ": not reachable from several networks", about("incident.title.unreachable")
	}
	return label.en + ": elevated failure rate", about("incident.title.elevated")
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

func ipVersionOf(a *anomaly.Anomaly) int {
	switch a.Dimension.IPVersion {
	case 4, 6:
		return int(a.Dimension.IPVersion)
	}
	return 0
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
	s, _ := observationFor(a, wc)
	return s
}

// ObservationTextFor is ObservationFor as a key with params, nil when there
// is none.
func ObservationTextFor(a anomaly.Anomaly, wc WorldContext) *ltext {
	_, t := observationFor(a, wc)
	return t
}

// peakParams are the params of the optional sentence on the peak coverage.
// observing 0 leaves it out, as the English sentence does.
func peakParams(p loctext.P, affected, observing, networks int) loctext.P {
	p["affected"], p["observing"], p["networks"] = affected, observing, networks
	return p
}

func observationFor(a anomaly.Anomaly, wc WorldContext) (string, *ltext) {
	lp := scopePhrase(&a, wc)
	label := lp.en
	d := &a.Details
	switch d.Family {
	case anomaly.FamilyAvailability:
		failed, total, from, to := failureCounts(&a)
		noun := withIPPrefix(ipPrefix(&a), typeNoun(measurementType(&a)))
		what := measurementsText(measurementType(&a), ipVersionOf(&a))
		affected, observing, networks := peakCoverage(&a)
		window := loctext.P{"share": shareValue(failed, total), "total": total, "from": loctext.Time(from), "to": loctext.Time(to)}
		switch a.ScopeType {
		case anomaly.ScopeASN, anomaly.ScopeCountry:
			if a.Dimension.TargetID != "" {
				target := targetPhrase(a.Dimension.TargetID, wc)
				window["label"], window["what"], window["target"] = lp.loc, what, target.loc
				return fmt.Sprintf("From %s, %s to %s failed for %s of %d measurements %s.",
					label, lowerFirst(noun), target.en, share(failed, total), total, between(from, to)), loctext.New("incident.observation.availability_from", window)
			}
			s := fmt.Sprintf("Nodes in %s failed %s of %d measurements", label, share(failed, total), total)
			targets, targetNetworks := 0, 0
			if ind := d.Independence; ind != nil && ind.TargetsAffected > 0 {
				targets = ind.TargetsAffected
				s += fmt.Sprintf(" to %s", plural(ind.TargetsAffected, "target", "targets"))
				if ind.TargetNetworks > 0 {
					targetNetworks = ind.TargetNetworks
					s += fmt.Sprintf(" in %s", plural(ind.TargetNetworks, "network", "networks"))
				}
			}
			s += " " + between(from, to) + "."
			if observing > 0 {
				s += fmt.Sprintf(" At the peak, %d of %s there were affected.", affected, plural(observing, "node", "nodes"))
			}
			window["label"], window["targets"], window["target_networks"] = lp.loc, targets, targetNetworks
			return s, loctext.New("incident.observation.availability_nodes", peakParams(window, affected, observing, networks))
		}
		s := fmt.Sprintf("%s to %s failed for %s of %d measurements %s.", noun, label, share(failed, total), total, between(from, to))
		if observing > 0 {
			s += fmt.Sprintf(" At the peak, %d of %s in %s saw failures.", affected, plural(observing, "node", "nodes"),
				plural(networks, "network", "networks"))
		}
		window["label"], window["what"] = lp.loc, what
		return s, loctext.New("incident.observation.availability", peakParams(window, affected, observing, networks))

	case anomaly.FamilyDivergence:
		bad, good := "6", "4"
		if a.Kind == anomaly.KindIPv4Divergence || a.Dimension.IPVersion == 4 {
			bad, good = "4", "6"
		}
		noun := lowerFirst(typeNoun(measurementType(&a)))
		p := loctext.P{"bad": bad, "good": good, "what": measurementsText(measurementType(&a), 0), "label": lp.loc}
		_, _, from, to := failureCounts(&a)
		p["from"], p["to"] = loctext.Time(from), loctext.Time(to)
		b, okBad := d.ByIPVersion[bad]
		gd, okGood := d.ByIPVersion[good]
		if okBad && okGood && b.Total > 0 && gd.Total > 0 {
			p["bad_share"], p["bad_total"] = shareValue(b.Failed, b.Total), b.Total
			p["good_share"], p["good_total"] = shareValue(gd.Failed, gd.Total), gd.Total
			return fmt.Sprintf("IPv%s %s to %s failed for %s of %d measurements, while IPv%s failed for %s of %d, %s.",
				bad, noun, label, share(b.Failed, b.Total), b.Total, good, share(gd.Failed, gd.Total), gd.Total, between(from, to)), loctext.New("incident.observation.divergence_both", p)
		}
		failed, total, _, _ := failureCounts(&a)
		p["share"], p["total"] = shareValue(failed, total), total
		return fmt.Sprintf("IPv%s %s to %s failed for %s of %d measurements %s, while IPv%s kept working.",
			bad, noun, label, share(failed, total), total, between(from, to), good), loctext.New("incident.observation.divergence", p)

	case anomaly.FamilyLatency:
		affected, observing, networks := peakCoverage(&a)
		from := onsetOf(&a)
		p := peakParams(loctext.P{"label": lp.loc, "since": loctext.Time(from), "as_of": loctext.Time(a.WindowEnd)}, affected, observing, networks)
		if l := d.Latency; l != nil {
			key := "incident.observation.latency_to"
			s := fmt.Sprintf("Median latency to %s rose from %s to %s (+%s)", label, ms(l.BaselineP50Ms), ms(l.P50Ms), percent(100*l.RelChange))
			if a.ScopeType == anomaly.ScopeASN || a.ScopeType == anomaly.ScopeCountry {
				key = "incident.observation.latency_from"
				s = fmt.Sprintf("Median latency from %s rose from %s to %s (+%s)", label, ms(l.BaselineP50Ms), ms(l.P50Ms), percent(100*l.RelChange))
			}
			if observing > 0 {
				s += fmt.Sprintf(", seen from %d of %s in %s", affected, plural(observing, "node", "nodes"), plural(networks, "network", "networks"))
			}
			p["before_ms"], p["after_ms"], p["change"] = msValue(l.BaselineP50Ms), msValue(l.P50Ms), pct(100*l.RelChange)
			return s + " " + since(from, a.WindowEnd) + ".", loctext.New(key, p)
		}
		return fmt.Sprintf("Latency to %s is above its baseline %s.", label, since(from, a.WindowEnd)),
			loctext.New("incident.observation.latency_above", loctext.P{"label": lp.loc, "since": p["since"], "as_of": p["as_of"]})

	case anomaly.FamilyLoss:
		affected, observing, networks := peakCoverage(&a)
		from := onsetOf(&a)
		p := peakParams(loctext.P{"label": lp.loc, "since": loctext.Time(from), "as_of": loctext.Time(a.WindowEnd)}, affected, observing, networks)
		key := "incident.observation.loss_above"
		s := fmt.Sprintf("Packet loss to %s is above its baseline", label)
		if d.Observed != nil && d.Observed.LossPct != nil && d.Baseline != nil {
			key = "incident.observation.loss_rose"
			p["before"], p["after"] = pct(d.Baseline.Location), pct(*d.Observed.LossPct)
			s = fmt.Sprintf("Packet loss to %s rose from %s to %s", label, percent(d.Baseline.Location), percent(*d.Observed.LossPct))
		}
		if observing > 0 {
			s += fmt.Sprintf(", seen from %d of %s in %s", affected, plural(observing, "node", "nodes"), plural(networks, "network", "networks"))
		}
		return s + " " + since(from, a.WindowEnd) + ".", loctext.New(key, p)

	case anomaly.FamilyDropout:
		if dr := d.Dropout; dr != nil {
			window := time.Duration(dr.WindowSec) * time.Second
			return fmt.Sprintf("%d of %s in %s went offline within %s.", dr.NodesOffline, plural(dr.NodesTotal, "node", "nodes"),
					label, minutes(window)),
				loctext.New("incident.observation.dropout_within", loctext.P{"offline": dr.NodesOffline, "total": dr.NodesTotal, "label": lp.loc, "window": loctext.Minutes(window)})
		}
		return fmt.Sprintf("%d of %s in %s went offline together.", a.NodesAffected, plural(a.NodesObserving, "node", "nodes"), label),
			loctext.New("incident.observation.dropout", loctext.P{"offline": a.NodesAffected, "total": a.NodesObserving, "label": lp.loc})

	case anomaly.FamilyRouting:
		return routingObservation(d.Routing)

	case anomaly.FamilyExternal:
		if sig := d.ExternalSignal; sig != nil {
			return signalObservation(sig, lp, a.WindowEnd)
		}
		e := d.External
		if e == nil {
			return fmt.Sprintf("%s reports a problem on its status page.", label), loctext.New("incident.observation.external_unknown", loctext.P{"label": lp.loc})
		}
		name := named(e.ProviderName)
		if e.ProviderName == "" {
			name = lp
		}
		s := fmt.Sprintf("%s reports on its status page: %q", name.en, e.Title)
		p := loctext.P{"name": name.loc, "title": e.Title}
		key := "incident.observation.external"
		if e.Status != "" {
			s += fmt.Sprintf(" (status: %s)", e.Status)
			p["status"] = e.Status
			key = "incident.observation.external_status"
		}
		return s + ".", loctext.New(key, p)

	case anomaly.FamilyPath:
		if p := d.Path; p != nil {
			where := "to " + label
			key := "incident.observation.path_to"
			if a.ScopeType == anomaly.ScopeASN {
				where = "from " + label
				key = "incident.observation.path_from"
			}
			return fmt.Sprintf("%d of %s %s changed to an AS path not seen in the previous %s.", p.PairsChanged,
					plural(p.PairsObserved, "measured path", "measured paths"), where, plural(p.BaselineDays, "day", "days")),
				loctext.New(key, loctext.P{"changed": p.PairsChanged, "observed": p.PairsObserved, "label": lp.loc, "days": p.BaselineDays})
		}
		return fmt.Sprintf("Several traceroute paths to %s changed.", label), loctext.New("incident.observation.path_several", loctext.P{"label": lp.loc})

	case anomaly.FamilyPlatform:
		p := d.Platform
		unknown := loctext.New("incident.observation.platform_unknown", nil)
		if p == nil {
			return "The measurement platform reports a problem.", unknown
		}
		var parts []string
		var locs []*ltext
		for _, r := range p.Reasons {
			switch r {
			case "ingest_lag", "ingest_stalled":
				parts = append(parts, fmt.Sprintf("the newest measurement is %.0f s old", p.IngestLagSec))
				locs = append(locs, loctext.New("incident.platform_detail.ingest_lag", loctext.P{"seconds": loctext.Round(p.IngestLagSec, 0)}))
			case "mass_offline":
				parts = append(parts, fmt.Sprintf("%d of %s went offline at once", p.NodesOffline, plural(p.NodesTotal, "node", "nodes")))
				locs = append(locs, loctext.New("incident.platform_detail.mass_offline", loctext.P{"offline": p.NodesOffline, "total": p.NodesTotal}))
			case "volume_collapse":
				if p.VolumeRatio != nil {
					parts = append(parts, fmt.Sprintf("measurement volume is at %s of the expected volume", percent(100**p.VolumeRatio)))
					locs = append(locs, loctext.New("incident.platform_detail.volume", loctext.P{"share": pct(100 * *p.VolumeRatio)}))
				} else {
					parts = append(parts, "measurement volume collapsed")
					locs = append(locs, platformReasonText(r))
				}
			default:
				parts = append(parts, platformReason(r))
				locs = append(locs, platformReasonText(r))
			}
		}
		if len(parts) == 0 {
			return "The measurement platform reports a problem.", unknown
		}
		var t *ltext
		if list, ok := all(locs); ok {
			t = loctext.New("incident.observation.platform", loctext.P{"details": list})
		}
		return "Measurement platform: " + strings.Join(parts, ", ") + ". Conclusions about the Internet are paused.", t
	}
	return fmt.Sprintf("An anomaly of kind %s was detected for %s.", strings.ReplaceAll(a.Kind, "_", " "), label), nil
}

// routingKinds are the kinds of routing_notable a client has a word for.
var routingKinds = map[string]bool{"origin_change": true, "mass_withdrawal": true, "leak_suspected": true, "rpki_invalid": true,
	"visibility_loss": true, "instability": true, "new_prefix": true, "path_change": true}

func routingObservation(r *anomaly.Routing) (string, *ltext) {
	if r == nil {
		return "A routing event was observed on a related prefix.", loctext.New("incident.observation.routing_unknown", nil)
	}
	s := fmt.Sprintf("A routing event was observed for prefix %s", r.Prefix)
	p := loctext.P{"prefix": r.Prefix}
	hasEvent, known := false, true
	if sum := strings.TrimRight(strings.TrimSpace(r.Summary), "."); sum != "" {
		s += ": " + sum
		hasEvent, known = true, r.SummaryText != nil
		p["event"] = r.SummaryText
	} else if r.RoutingKind != "" {
		s += ": " + strings.ReplaceAll(r.RoutingKind, "_", " ")
		hasEvent, known = true, routingKinds[r.RoutingKind]
		p["event"] = loctext.New("incident.routing_kind", loctext.P{"kind": r.RoutingKind})
	}
	var parts []string
	var locs []*ltext
	if r.OriginASN != 0 {
		parts = append(parts, fmt.Sprintf("origin AS%d", r.OriginASN))
		locs = append(locs, loctext.New("incident.routing_detail.origin", loctext.P{"asn": r.OriginASN}))
	}
	if r.PreviousOriginASN != 0 && r.PreviousOriginASN != r.OriginASN {
		parts = append(parts, fmt.Sprintf("previously AS%d", r.PreviousOriginASN))
		locs = append(locs, loctext.New("incident.routing_detail.previously", loctext.P{"asn": r.PreviousOriginASN}))
	}
	if r.PeersSeen > 0 {
		parts = append(parts, "seen by "+plural(r.PeersSeen, "peer", "peers"))
		locs = append(locs, loctext.New("incident.routing_detail.seen_by", loctext.P{"peers": r.PeersSeen}))
	}
	var key string
	switch {
	case hasEvent && len(parts) > 0:
		key = "incident.observation.routing_event_details"
	case hasEvent:
		key = "incident.observation.routing_event"
	case len(parts) > 0:
		key = "incident.observation.routing_prefix_details"
	default:
		key = "incident.observation.routing_prefix"
	}
	if len(parts) > 0 {
		s += " (" + strings.Join(parts, ", ") + ")"
		p["details"] = locs
	}
	if !known {
		return s + ".", nil
	}
	return s + ".", loctext.New(key, p)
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

func errorClassLine(list []anomaly.Anomaly) (string, *ltext) {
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
		return "", nil
	}
	type kv struct {
		class string
		n     uint64
	}
	var top []kv
	for c, n := range sum {
		top = append(top, kv{c, n})
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].n != top[j].n {
			return top[i].n > top[j].n
		}
		return top[i].class < top[j].class
	})
	if len(top) > 3 {
		top = top[:3]
	}
	parts := make([]string, len(top))
	locs := make([]*ltext, len(top))
	known := true
	for i, e := range top {
		parts[i] = fmt.Sprintf("%s (%d)", errorClassNoun(e.class), e.n)
		locs[i] = loctext.New("incident.error_class", loctext.P{"class": e.class, "count": e.n})
		known = known && knownErrorClass(e.class)
	}
	s := "Most common failure types in the last window: " + strings.Join(parts, ", ") + "."
	if !known {
		return s, nil
	}
	return s, loctext.New("incident.observation.error_classes", loctext.P{"classes": locs})
}

// signalObservation says what an external observatory reported, with its
// name. The attribution its license requires is shown next to the incident,
// not in the sentence.
func signalObservation(sig *anomaly.ExternalSignal, lp phrase, ref time.Time) (string, *ltext) {
	name := sig.SourceName
	if name == "" {
		name = sig.SourceID
	}
	noun := "an outage"
	if sig.SignalType == "traffic_anomaly" {
		noun = "a traffic anomaly"
	}
	p := loctext.P{"name": name, "type": sig.SignalType, "label": lp.loc}
	if sig.EndedAt != nil {
		p["from"], p["to"] = loctext.Time(sig.StartedAt), loctext.Time(*sig.EndedAt)
		return fmt.Sprintf("%s reported %s for %s %s.", name, noun, lp.en, between(sig.StartedAt, *sig.EndedAt)),
			loctext.New("incident.observation.external_signal_ended", p)
	}
	p["since"], p["as_of"] = loctext.Time(sig.StartedAt), loctext.Time(ref)
	return fmt.Sprintf("%s reports %s for %s %s.", name, noun, lp.en, since(sig.StartedAt, ref)),
		loctext.New("incident.observation.external_signal", p)
}

// Observations lists the measured facts of a group, one per linked anomaly.
func Observations(g Group, wc WorldContext) []string {
	out, _ := observations(g, wc)
	return out
}

// observations returns the observations and, at the same index, their keys
// with params (nil where there is none).
func observations(g Group, wc WorldContext) ([]string, []*ltext) {
	out := []string{}
	locs := []*ltext{}
	seen := map[string]bool{}
	add := func(s string, t *ltext) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
			locs = append(locs, t)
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
			n := len(ordered) - maxObservations
			verb := "are"
			if n == 1 {
				verb = "is"
			}
			add(fmt.Sprintf("%s %s linked as evidence.", plural(n, "further anomaly", "further anomalies"), verb),
				loctext.New("incident.observation.further", loctext.P{"count": n}))
			break
		}
		add(observationFor(a, wc))
	}
	add(errorClassLine(g.Primary))
	for _, a := range g.Corroborating {
		add(observationFor(a, wc))
	}
	return out, locs
}

// Hypotheses derives possibilities from rules. Every text is worded as a
// suggestion.
func Hypotheses(g Group, a Assessment, wc WorldContext, cfg Config) []Hypothesis {
	var out []Hypothesis
	add := func(rule, text string, loc *ltext) { out = append(out, Hypothesis{Rule: rule, Text: text, Loc: loc}) }
	lp := groupPhrase(g, wc)
	label := lp.en
	key := func(k string, p loctext.P) *ltext {
		if p == nil {
			p = loctext.P{}
		}
		p["label"] = lp.loc
		return loctext.New(k, p)
	}
	f := countFamilies(g.Primary)
	if g.Side == SidePlatform {
		return nil
	}

	switch {
	case g.Rule == RuleObserverASN:
		add("limited_to_asn", fmt.Sprintf("The pattern is limited to nodes in %s, which suggests a problem in or near that network.", label),
			key("incident.hypothesis.limited_to_asn", nil))
	case g.Rule == RuleObserverCountry:
		if n := len(a.AffectedASNs); n >= 2 {
			add("limited_to_country", fmt.Sprintf("The pattern is limited to nodes in %s, across %d networks, which suggests a regional problem.", label, n),
				key("incident.hypothesis.limited_to_country_networks", loctext.P{"networks": n}))
		} else {
			add("limited_to_country", fmt.Sprintf("The pattern is limited to nodes in %s, which suggests a regional problem.", label),
				key("incident.hypothesis.limited_to_country", nil))
		}
	case g.Rule == RuleGlobal && a.ASNsObserving > 0 && 2*a.ASNsAffected >= a.ASNsObserving:
		add("seen_from_many_networks", fmt.Sprintf("The problem is seen from %s in %s and affects %s, which suggests a widespread problem rather than a problem at a single service.",
			plural(a.ASNsAffected, "independent network", "independent networks"), plural(a.CountriesAffected, "country", "countries"), label),
			key("incident.hypothesis.seen_from_many_networks_global", loctext.P{"networks": a.ASNsAffected, "countries": a.CountriesAffected}))
	case g.Rule == RuleGlobal && a.ASNsObserving > 0:
		add("partial", fmt.Sprintf("Only %d of %d observing networks see the failures of %s, which suggests a regional problem rather than a global one.",
			a.ASNsAffected, a.ASNsObserving, label),
			key("incident.hypothesis.partial_global", loctext.P{"affected": a.ASNsAffected, "observing": a.ASNsObserving}))
	case a.ASNsObserving > 0 && 2*a.ASNsAffected >= a.ASNsObserving:
		add("seen_from_many_networks", fmt.Sprintf("The problem is seen from %s in %s, which suggests a problem at %s or close to it rather than in the access networks.",
			plural(a.ASNsAffected, "independent network", "independent networks"), plural(a.CountriesAffected, "country", "countries"), label),
			key("incident.hypothesis.seen_from_many_networks", loctext.P{"networks": a.ASNsAffected, "countries": a.CountriesAffected}))
	case a.ASNsObserving > 0:
		add("partial", fmt.Sprintf("Only %d of %d observing networks are affected, which suggests a partial or regional problem rather than one that affects all users of %s.",
			a.ASNsAffected, a.ASNsObserving, label),
			key("incident.hypothesis.partial", loctext.P{"affected": a.ASNsAffected, "observing": a.ASNsObserving}))
	}
	if g.Side == SideObserver && f.dropout > 0 && f.dropout == len(g.Primary) {
		add("dropout_only", "Nodes going offline is missing data, not proof of an outage. The network may be down, or the nodes may have lost contact for another reason.",
			loctext.New("incident.hypothesis.dropout_only", nil))
	}
	switch g.CategoryRule {
	case "only_ipv6_affected":
		add("ipv6_only", "IPv4 works while IPv6 fails, which suggests a problem on the IPv6 path or at the IPv6 address of the service.",
			loctext.New("incident.hypothesis.ipv6_only", nil))
	case "only_ipv4_affected":
		add("ipv4_only", "IPv6 works while IPv4 fails, which suggests a problem on the IPv4 path or at the IPv4 address of the service.",
			loctext.New("incident.hypothesis.ipv4_only", nil))
	case "latency_without_loss":
		add("latency_without_loss", "Latency is elevated without additional failures or packet loss, which suggests congestion or a longer path rather than an outage.",
			loctext.New("incident.hypothesis.latency_without_loss", nil))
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
				len(g.Targets), total, name),
				loctext.New("incident.hypothesis.provider_wide_of", loctext.P{"affected": len(g.Targets), "total": total, "name": name}))
		} else {
			add("provider_wide", fmt.Sprintf("%s of %s are affected at the same time, which suggests a problem at the provider rather than at a single service.",
				plural(len(g.Targets), "monitored target", "monitored targets"), name),
				loctext.New("incident.hypothesis.provider_wide", loctext.P{"affected": len(g.Targets), "name": name}))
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
			add("dns_timeouts", "Most failed DNS queries are timeouts, which suggests the resolver is not reachable or not answering.",
				loctext.New("incident.hypothesis.dns_timeouts", nil))
		case float64(servfail) >= 0.6*float64(dnsTotal):
			add("dns_servfail", "Most failed DNS queries are SERVFAIL answers, which suggests the resolver is reachable but cannot resolve names.",
				loctext.New("incident.hypothesis.dns_servfail", nil))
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
					r.Prefix, r.PreviousOriginASN, r.OriginASN),
					loctext.New("incident.hypothesis.origin_changed", loctext.P{"prefix": r.Prefix, "previous": r.PreviousOriginASN, "origin": r.OriginASN}))
			} else {
				add("origin_change", fmt.Sprintf("A new origin AS%d was seen for %s at about the same time. This can be a hijack or a legitimate change. It is not confirmed.",
					r.OriginASN, r.Prefix),
					loctext.New("incident.hypothesis.origin_new", loctext.P{"prefix": r.Prefix, "origin": r.OriginASN}))
			}
		case anomaly.KindRPKIInvalid:
			if origin {
				continue
			}
			origin = true
			add("origin_change", fmt.Sprintf("An announcement of %s by AS%d is RPKI invalid. This can be a hijack or a misconfiguration. It is not confirmed.",
				r.Prefix, r.OriginASN),
				loctext.New("incident.hypothesis.rpki_invalid", loctext.P{"prefix": r.Prefix, "origin": r.OriginASN}))
		default:
			if routing {
				continue
			}
			routing = true
			add("routing_change", fmt.Sprintf("A routing change on a related prefix (%s) was observed at about the same time. It may be related. This is not confirmed.", r.Prefix),
				loctext.New("incident.hypothesis.routing_change", loctext.P{"prefix": r.Prefix}))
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

// stateText is the sentence on the state in Summary as a key, nil for a
// status without one.
func stateText(s State) *ltext {
	at := func(key, name string, t *time.Time) *ltext {
		return loctext.New(key, loctext.P{name: loctext.Time(*t)})
	}
	switch s.Status {
	case StatusSuspected, StatusInvestigating:
		return loctext.New("incident.state.not_confirmed", nil)
	case StatusConfirmed:
		if s.ConfirmedAt != nil {
			return at("incident.state.confirmed_at", "at", s.ConfirmedAt)
		}
		return loctext.New("incident.state.confirmed", nil)
	case StatusMonitoring:
		if s.RecoveringSince != nil {
			return at("incident.state.monitoring_since", "since", s.RecoveringSince)
		}
		return loctext.New("incident.state.monitoring", nil)
	case StatusResolved:
		if s.ResolvedAt != nil {
			return at("incident.state.resolved_at", "at", s.ResolvedAt)
		}
		return loctext.New("incident.state.resolved", nil)
	case StatusFalsePositive:
		return loctext.New("incident.state.false_positive", nil)
	}
	return nil
}

// SummaryText is Summary as a key with params. first is the key form of the
// first observation; observations without one give nil.
func SummaryText(observations []string, first *ltext, s State) *ltext {
	state := stateText(s)
	if state == nil {
		return nil
	}
	if len(observations) == 0 {
		return state
	}
	if first == nil {
		return nil
	}
	return loctext.New("incident.summary", loctext.P{"observation": first, "state": state})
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
