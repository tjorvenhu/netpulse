package intelligence

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

func TestMatchExternalSignals(t *testing.T) {
	m := Monitored{TargetASNs: map[uint32][]uuid.UUID{13335: {uuid.New()}}, NodeASNs: map[uint32]bool{3320: true}}
	countries := map[string]bool{"DE": true}
	sig := func(id, scope, cc string, asn uint32) anomaly.ExternalSignal {
		return anomaly.ExternalSignal{SignalID: id, ScopeType: scope, Country: cc, ASN: asn}
	}
	cases := []struct {
		name      string
		sig       anomaly.ExternalSignal
		scopeType string
		scopeID   string
	}{
		{"network of a node", sig("1", "asn", "", 3320), anomaly.ScopeASN, "3320"},
		{"network of a target", sig("2", "asn", "", 13335), anomaly.ScopeASN, "13335"},
		{"network in a region keeps the network", sig("3", "asn_region", "DE", 3320), anomaly.ScopeASN, "3320"},
		{"network nobody measures", sig("4", "asn", "DE", 64511), "", ""},
		{"country with nodes", sig("5", "country", "DE", 0), anomaly.ScopeCountry, "DE"},
		{"region of a country with nodes", sig("6", "region", "DE", 0), anomaly.ScopeCountry, "DE"},
		{"country without nodes", sig("7", "country", "IS", 0), "", ""},
		{"origin without network", sig("8", "origin", "DE", 0), "", ""},
		{"global", sig("9", "global", "", 0), "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := MatchExternalSignals([]anomaly.ExternalSignal{c.sig}, m, countries)
			if c.scopeType == "" {
				if len(got) != 0 {
					t.Fatalf("matched %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].ScopeType != c.scopeType || got[0].ScopeID != c.scopeID || got[0].Signal.SignalID != c.sig.SignalID {
				t.Fatalf("got %+v, want %s %s", got, c.scopeType, c.scopeID)
			}
		})
	}
}

func TestSignalCandidate(t *testing.T) {
	start := time.Date(2026, 12, 4, 9, 2, 0, 0, time.UTC)
	end := start.Add(38 * time.Minute)
	score := 7.5
	s := anomaly.ExternalSignal{SignalID: "0193", SourceID: "ioda", SourceName: "IODA", SignalType: "outage", ASN: 3320,
		Status: "VERIFIED", Datasource: "bgp", Score: &score, StartedAt: start, EndedAt: &end, License: "l", Attribution: "a"}
	c := signalCandidate(SignalMatch{ScopeType: anomaly.ScopeASN, ScopeID: "3320", Signal: s}, "AS3320 Deutsche Telekom AG")
	want := "IODA reports an outage for AS3320 Deutsche Telekom AG starting 2026-12-04 09:02 UTC and ending 2026-12-04 09:40 UTC (data source bgp, status VERIFIED). The signal only supports incidents of the same network or country and never opens one."
	if c.Details.Explanation != want {
		t.Errorf("explanation:\n%s\nwant:\n%s", c.Details.Explanation, want)
	}
	if strings.ContainsAny(c.Details.Explanation, "–—") {
		t.Error("dash in explanation")
	}
	if c.Kind != anomaly.KindExternalSignal || !c.Immediate || c.Severity != anomaly.SeverityInformational || c.Observed != 7.5 ||
		c.Dimension.Ref != "0193" || c.Details.Family != anomaly.FamilyExternal || c.Details.ExternalSignal == nil || !c.Details.OnsetAt.Equal(start) {
		t.Errorf("candidate %+v", c)
	}
	s.SignalType, s.Score = "traffic_anomaly", nil
	c = signalCandidate(SignalMatch{ScopeType: anomaly.ScopeCountry, ScopeID: "DE", Signal: s}, "DE")
	if !strings.Contains(c.Details.Explanation, "reports a traffic anomaly for DE") || c.Observed == c.Observed {
		t.Errorf("traffic anomaly: %q observed %v", c.Details.Explanation, c.Observed)
	}
}
