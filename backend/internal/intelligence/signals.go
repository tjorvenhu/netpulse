package intelligence

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

// SignalMatch is an outage signal of an external observatory that concerns
// a monitored network or a country with nodes, with the scope of its
// anomaly.
type SignalMatch struct {
	ScopeType string // asn or country
	ScopeID   string
	Signal    anomaly.ExternalSignal
}

// MatchExternalSignals keeps the signals that concern a network that hosts a
// monitored target or a node, or a country with nodes. A signal that names a
// network becomes an asn anomaly, one that names only a country a country
// anomaly. Signals for an origin, the whole world or an unknown scope have
// nothing to compare with and are dropped. The result is ordered by scope and
// signal id.
func MatchExternalSignals(sigs []anomaly.ExternalSignal, m Monitored, countries map[string]bool) []SignalMatch {
	var out []SignalMatch
	for _, s := range sigs {
		switch {
		case s.ASN != 0:
			if len(m.TargetASNs[s.ASN]) == 0 && !m.NodeASNs[s.ASN] {
				continue
			}
			out = append(out, SignalMatch{ScopeType: anomaly.ScopeASN, ScopeID: strconv.FormatUint(uint64(s.ASN), 10), Signal: s})
		case s.Country != "" && (s.ScopeType == "country" || s.ScopeType == "region"):
			if !countries[s.Country] {
				continue
			}
			out = append(out, SignalMatch{ScopeType: anomaly.ScopeCountry, ScopeID: s.Country, Signal: s})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ScopeType != out[j].ScopeType {
			return out[i].ScopeType < out[j].ScopeType
		}
		if out[i].ScopeID != out[j].ScopeID {
			return out[i].ScopeID < out[j].ScopeID
		}
		return out[i].Signal.SignalID < out[j].Signal.SignalID
	})
	return out
}

// nodeCountries lists the countries of nodes that take part in measuring.
func nodeCountries(w *World) map[string]bool {
	out := map[string]bool{}
	for _, n := range w.Nodes {
		if n.Country != "" && n.Status != "revoked" && n.Status != "retired" {
			out[n.Country] = true
		}
	}
	return out
}

// signalNoun is the English noun of a signal type.
func signalNoun(signalType string) string {
	if signalType == "traffic_anomaly" {
		return "a traffic anomaly"
	}
	return "an outage"
}

// SignalExplanation is the rule of an external signal anomaly in English.
func SignalExplanation(s anomaly.ExternalSignal, label string) string {
	source := s.SourceName
	if source == "" {
		source = s.SourceID
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s reports %s for %s starting %s UTC", source, signalNoun(s.SignalType), label, s.StartedAt.UTC().Format("2006-01-02 15:04"))
	if s.EndedAt != nil {
		fmt.Fprintf(&b, " and ending %s UTC", s.EndedAt.UTC().Format("2006-01-02 15:04"))
	}
	var facts []string
	if s.Datasource != "" {
		facts = append(facts, "data source "+s.Datasource)
	}
	if s.Status != "" {
		facts = append(facts, "status "+s.Status)
	}
	if len(facts) > 0 {
		b.WriteString(" (" + strings.Join(facts, ", ") + ")")
	}
	b.WriteString(". The signal only supports incidents of the same network or country and never opens one.")
	return b.String()
}

// signalCandidate turns a matched signal into an anomaly candidate.
func signalCandidate(m SignalMatch, label string) *Candidate {
	s := m.Signal
	start := s.StartedAt
	nan := math.NaN()
	observed := nan
	if s.Score != nil {
		observed = *s.Score
	}
	return &Candidate{Kind: anomaly.KindExternalSignal, Metric: "external_signal", ScopeType: m.ScopeType, ScopeID: m.ScopeID,
		Dimension: anomaly.Dimension{Ref: s.SignalID}, Severity: anomaly.SeverityInformational, Immediate: true,
		Observed: observed, Baseline: nan, Deviation: nan,
		Details: anomaly.Details{Family: anomaly.FamilyExternal, Rule: "external_observatory_signal", Impact: anomaly.ImpactUnknown,
			ExternalSignal: &s, OnsetAt: &start, ScopeLabel: label, Explanation: SignalExplanation(s, label)}}
}

// signalWindow is how long an ended signal still counts: it may overlap an
// incident that is still open.
func signalWindow(cfg Config, now time.Time) (endedAfter, sourceSuccessAfter time.Time) {
	return now.Add(-cfg.ExternalSignalGrace), now.Add(-cfg.ExternalMaxAge)
}
