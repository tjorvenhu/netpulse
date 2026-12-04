package incidents

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// DiagnosticsRequest asks the scheduler for a bounded set of one-off
// measurements around an incident.
type DiagnosticsRequest struct {
	IncidentID          uuid.UUID
	PublicID            string
	Category            string
	TargetIDs           []uuid.UUID // affected targets (observer incidents: the targets failing from there)
	ComparisonTargetIDs []uuid.UUID // healthy targets of the same category from other providers
	AffectedCountries   []string
	AffectedASNs        []uint32
	Types               []string // measurement types wanted
	IPVersions          []int    // 4, 6
	InsideAndOutside    bool     // wants nodes inside and outside the affected area
	MaxJobs             int
	Reason              string
	RequestedAt         time.Time
}

// Diagnostics is implemented by the scheduler. Results come back as normal
// measurements with job_id set.
type Diagnostics interface {
	RequestDiagnostics(ctx context.Context, req DiagnosticsRequest) error
}

const maxDiagnosticsScope = 20 // countries and ASNs listed in one request

// BuildDiagnosticsRequest builds the request for a group within the caps of
// cfg. busy holds targets that are part of an open group and therefore
// cannot serve as a healthy comparison.
func BuildDiagnosticsRequest(incidentID uuid.UUID, publicID string, g Group, a Assessment, wc WorldContext,
	busy map[uuid.UUID]bool, cfg Config, now time.Time) DiagnosticsRequest {
	req := DiagnosticsRequest{
		IncidentID:       incidentID,
		PublicID:         publicID,
		Category:         g.Category,
		IPVersions:       []int{4, 6},
		InsideAndOutside: true,
		MaxJobs:          cfg.DiagnosticsMaxJobs,
		RequestedAt:      now,
		Reason:           fmt.Sprintf("incident %s (%s), correlation rule %s", publicID, g.Category, g.Rule),
	}
	targets := g.Targets
	if g.Side == SideObserver {
		targets = g.RelatedTargets
	}
	// Highest priority first, so the cap drops the least important targets.
	targets = append([]uuid.UUID(nil), targets...)
	sort.SliceStable(targets, func(i, j int) bool {
		pi, pj := wc.Targets[targets[i]].Priority, wc.Targets[targets[j]].Priority
		if pi != pj {
			return pi > pj
		}
		return targets[i].String() < targets[j].String()
	})
	if len(targets) > cfg.DiagnosticsMaxTargets {
		targets = targets[:max(cfg.DiagnosticsMaxTargets, 0)]
	}
	req.TargetIDs = targets

	if len(targets) > 0 && cfg.DiagnosticsMaxComparisonTargets > 0 {
		ref := wc.Targets[targets[0]]
		inRequest := map[uuid.UUID]bool{}
		for _, id := range targets {
			inRequest[id] = true
		}
		var cands []TargetInfo
		for id, t := range wc.Targets {
			if !t.Monitored || inRequest[id] || busy[id] || t.Category != ref.Category {
				continue
			}
			if t.ProviderSlug != "" && t.ProviderSlug == ref.ProviderSlug {
				continue
			}
			cands = append(cands, t)
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].Priority != cands[j].Priority {
				return cands[i].Priority > cands[j].Priority
			}
			return cands[i].Slug < cands[j].Slug
		})
		for i := 0; i < len(cands) && i < cfg.DiagnosticsMaxComparisonTargets; i++ {
			req.ComparisonTargetIDs = append(req.ComparisonTargetIDs, cands[i].ID)
		}
	}

	req.AffectedCountries = append([]string(nil), a.AffectedCountries...)
	if len(req.AffectedCountries) > maxDiagnosticsScope {
		req.AffectedCountries = req.AffectedCountries[:maxDiagnosticsScope]
	}
	req.AffectedASNs = append([]uint32(nil), a.AffectedASNs...)
	if len(req.AffectedASNs) > maxDiagnosticsScope {
		req.AffectedASNs = req.AffectedASNs[:maxDiagnosticsScope]
	}
	req.Types = diagnosticTypes(g)
	return req
}

func diagnosticTypes(g Group) []string {
	want := map[string]bool{"traceroute": true}
	f := countFamilies(g.Primary)
	if f.latency > 0 || f.loss > 0 {
		want["ping"] = true
	}
	for i := range g.Primary {
		p := &g.Primary[i]
		if p.Details.Family != anomaly.FamilyAvailability && p.Details.Family != anomaly.FamilyDivergence {
			continue
		}
		switch measurementType(p) {
		case "dns":
			want["dns"], want["ping"] = true, true
		case "http", "tls", "tcp", "quic":
			want["tcp"], want["tls"], want["http"] = true, true, true
		default:
			want["ping"] = true
		}
	}
	if len(want) == 1 {
		want["ping"] = true
	}
	var out []string
	for _, t := range []string{"dns", "tcp", "tls", "http", "ping", "traceroute"} {
		if want[t] {
			out = append(out, t)
		}
	}
	return out
}

// DiagnosticResult is the aggregate of job results for one target,
// measurement type, IP version and side of the affected area.
type DiagnosticResult struct {
	TargetID   uuid.UUID
	Type       string
	IPVersion  int
	Inside     bool // node is in an affected ASN or country
	Comparison bool // target is a comparison target
	Total      uint64
	OK         uint64
}

// TraceComparison is one diagnostic traceroute next to the last regular
// traceroute of the same node and target before the incident.
type TraceComparison struct {
	NodeID   uuid.UUID
	TargetID uuid.UUID
	Inside   bool
	Before   []uint32 // AS path before the incident, empty when unknown
	After    []uint32 // AS path of the diagnostic traceroute
}

// DiagnosisScope names what was diagnosed.
type DiagnosisScope struct {
	Label string // target or provider name
	// LabelText is Label as a client phrases it (a name or a LocalizedText),
	// nil when unknown.
	LabelText       any
	ComparisonLabel string // "other DNS resolvers", "comparable targets"
}

// Finding is one derived result of the diagnostics. Summary is the measured
// fact, Hypothesis is what it points at.
type Finding struct {
	Rule       string
	Summary    string
	Hypothesis string
	// HypothesisText is Hypothesis as a key with params, nil when there is
	// none.
	HypothesisText *ltext
	Data           map[string]any
}

// comparisonText is the nested text of a comparison label of
// comparisonLabel.
func comparisonText(label string) *ltext {
	kind := ""
	switch label {
	case "other DNS resolvers":
		kind = "dns_resolvers"
	case "other CDNs":
		kind = "cdns"
	case "other cloud regions":
		kind = "cloud_regions"
	case "comparable targets", "":
		kind = "comparable"
	default:
		return nil
	}
	return loctext.New("incident.comparison", loctext.P{"kind": kind})
}

const (
	diagnosisOKShare   = 0.8
	diagnosisFailShare = 0.5
)

type tally struct{ total, ok uint64 }

func (t tally) okShare() float64 {
	if t.total == 0 {
		return 0
	}
	return float64(t.ok) / float64(t.total)
}
func (t tally) failShare() float64 {
	if t.total == 0 {
		return 0
	}
	return float64(t.total-t.ok) / float64(t.total)
}
func (t tally) enough(cfg Config) bool { return t.total >= uint64(max(cfg.DiagnosticsMinResults, 1)) }
func (t tally) healthy(cfg Config) bool {
	return t.enough(cfg) && t.okShare() >= diagnosisOKShare
}
func (t tally) failing(cfg Config) bool {
	return t.enough(cfg) && t.failShare() >= diagnosisFailShare
}
func (t tally) data() map[string]any {
	return map[string]any{"total": t.total, "ok": t.ok}
}
func (t tally) phrase(verb string) string {
	if verb == "ok" {
		return fmt.Sprintf("%d of %d succeeded", t.ok, t.total)
	}
	return fmt.Sprintf("%d of %d failed", t.total-t.ok, t.total)
}

// FirstDivergence returns the index of the first position where two AS
// paths differ, or -1 when they are equal. A path that is a prefix of the
// other diverges at its length.
func FirstDivergence(a, b []uint32) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) == len(b) {
		return -1
	}
	return n
}

// DeriveDiagnosis applies the diagnosis rules of the specification to the
// job results. Every finding needs DiagnosticsMinResults results on each
// side it compares.
func DeriveDiagnosis(results []DiagnosticResult, traces []TraceComparison, scope DiagnosisScope, cfg Config) []Finding {
	label := scope.Label
	labelText := scope.LabelText
	if label == "" {
		label, labelText = "the target", loctext.New("incident.label.the_target", nil)
	}
	alternatives := scope.ComparisonLabel
	altText := comparisonText(alternatives)
	if alternatives == "" {
		alternatives = "comparable targets"
	}
	// about is a hypothesis key that names the label, nil when the label or
	// another nested text has no key form.
	about := func(key string, p loctext.P) *ltext {
		if labelText == nil {
			return nil
		}
		if p == nil {
			p = loctext.P{}
		}
		if alt, ok := p["alternatives"]; ok && alt.(*ltext) == nil {
			return nil
		}
		p["label"] = labelText
		return loctext.New(key, p)
	}
	var tcp, tlsHTTP, v4, v6, inside, outside, altInside tally
	for _, r := range results {
		if r.Type == "traceroute" {
			continue
		}
		add := func(t *tally) { t.total += r.Total; t.ok += r.OK }
		if r.Comparison {
			if r.Inside {
				add(&altInside)
			}
			continue
		}
		switch r.Type {
		case "tcp":
			add(&tcp)
		case "tls", "http":
			add(&tlsHTTP)
		}
		switch r.IPVersion {
		case 4:
			add(&v4)
		case 6:
			add(&v6)
		}
		if r.Inside {
			add(&inside)
		} else {
			add(&outside)
		}
	}

	var out []Finding
	if tcp.healthy(cfg) && tlsHTTP.failing(cfg) {
		out = append(out, Finding{Rule: "tcp_ok_tls_or_http_fails",
			Summary:        fmt.Sprintf("Diagnostics: TCP connections to %s succeed (%s) while TLS or HTTP requests fail (%s).", label, tcp.phrase("ok"), tlsHTTP.phrase("fail")),
			Hypothesis:     fmt.Sprintf("TCP connections to %s succeed while TLS or HTTP requests fail, which points at the TLS or application layer rather than at basic reachability.", label),
			HypothesisText: about("incident.diagnosis.tcp_ok_tls_fails", nil),
			Data:           map[string]any{"tcp": tcp.data(), "tls_http": tlsHTTP.data()}})
	}
	if v4.healthy(cfg) && v6.failing(cfg) {
		out = append(out, Finding{Rule: "ipv4_ok_ipv6_fails",
			Summary:        fmt.Sprintf("Diagnostics: %s works over IPv4 (%s) and fails over IPv6 (%s).", label, v4.phrase("ok"), v6.phrase("fail")),
			Hypothesis:     "Diagnostic measurements work over IPv4 and fail over IPv6, which points at the IPv6 path or the IPv6 address of the service.",
			HypothesisText: loctext.New("incident.diagnosis.ipv4_ok_ipv6_fails", nil),
			Data:           map[string]any{"ipv4": v4.data(), "ipv6": v6.data()}})
	}
	if v6.healthy(cfg) && v4.failing(cfg) {
		out = append(out, Finding{Rule: "ipv6_ok_ipv4_fails",
			Summary:        fmt.Sprintf("Diagnostics: %s works over IPv6 (%s) and fails over IPv4 (%s).", label, v6.phrase("ok"), v4.phrase("fail")),
			Hypothesis:     "Diagnostic measurements work over IPv6 and fail over IPv4, which points at the IPv4 path or the IPv4 address of the service.",
			HypothesisText: loctext.New("incident.diagnosis.ipv6_ok_ipv4_fails", nil),
			Data:           map[string]any{"ipv4": v4.data(), "ipv6": v6.data()}})
	}
	if altInside.healthy(cfg) {
		out = append(out, Finding{Rule: "alternatives_ok",
			Summary:        fmt.Sprintf("Diagnostics: %s answered normally from the affected area (%s).", alternatives, altInside.phrase("ok")),
			Hypothesis:     fmt.Sprintf("%s work from the affected area, which points at %s rather than at the access networks.", upperFirst(alternatives), label),
			HypothesisText: about("incident.diagnosis.alternatives_ok", loctext.P{"alternatives": altText}),
			Data:           map[string]any{"comparison_inside": altInside.data()}})
	} else if altInside.failing(cfg) {
		out = append(out, Finding{Rule: "alternatives_fail",
			Summary:        fmt.Sprintf("Diagnostics: %s also fail from the affected area (%s).", alternatives, altInside.phrase("fail")),
			Hypothesis:     fmt.Sprintf("%s also fail from the affected area, which points at the affected networks rather than at %s.", upperFirst(alternatives), label),
			HypothesisText: about("incident.diagnosis.alternatives_fail", loctext.P{"alternatives": altText}),
			Data:           map[string]any{"comparison_inside": altInside.data()}})
	}
	if inside.failing(cfg) && outside.healthy(cfg) {
		out = append(out, Finding{Rule: "inside_fails_outside_ok",
			Summary:        fmt.Sprintf("Diagnostics: %s fails from inside the affected area (%s) and works from outside (%s).", label, inside.phrase("fail"), outside.phrase("ok")),
			Hypothesis:     "Diagnostic measurements fail inside the affected area and work outside, which suggests the problem is limited to that area.",
			HypothesisText: loctext.New("incident.diagnosis.inside_fails_outside_ok", nil),
			Data:           map[string]any{"inside": inside.data(), "outside": outside.data()}})
	}

	compared, changed := 0, 0
	hops := map[int]int{}
	type swap struct{ before, after uint32 }
	examples := map[int]swap{}
	for _, t := range traces {
		if len(t.Before) == 0 || len(t.After) == 0 {
			continue
		}
		compared++
		d := FirstDivergence(t.Before, t.After)
		if d < 0 {
			continue
		}
		changed++
		hops[d]++
		if _, ok := examples[d]; !ok {
			var s swap
			if d < len(t.Before) {
				s.before = t.Before[d]
			}
			if d < len(t.After) {
				s.after = t.After[d]
			}
			examples[d] = s
		}
	}
	if changed > 0 {
		hop, best := 0, 0
		for h, n := range hops {
			if n > best || (n == best && h < hop) {
				hop, best = h, n
			}
		}
		ex := examples[hop]
		detail := fmt.Sprintf("The path changed at AS hop %d", hop+1)
		switch {
		case ex.before != 0 && ex.after != 0:
			detail += fmt.Sprintf(" (AS%d instead of AS%d)", ex.after, ex.before)
		case ex.after != 0:
			detail += fmt.Sprintf(" (AS%d is new)", ex.after)
		}
		out = append(out, Finding{Rule: "path_changed",
			Summary: fmt.Sprintf("Diagnostic traceroutes from %d of %s show an AS path that differs from the last path before the incident. %s.",
				changed, plural(compared, "node", "nodes"), detail),
			Hypothesis:     fmt.Sprintf("The route to %s changed at AS hop %d. The change may be related. This is not confirmed.", label, hop+1),
			HypothesisText: about("incident.diagnosis.path_changed", loctext.P{"hop": hop + 1}),
			Data:           map[string]any{"compared": compared, "changed": changed, "as_hop": hop + 1, "as_before": ex.before, "as_after": ex.after}})
	}
	return out
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	if s[0] >= 'a' && s[0] <= 'z' {
		return string(s[0]-32) + s[1:]
	}
	return s
}
