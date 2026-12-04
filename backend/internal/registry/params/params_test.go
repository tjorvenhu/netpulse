package params

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// TestRandomPrefixOnlyInReferenceZones: a random label in front of the query
// name makes a resolver ask the zone's name servers every time. That load
// lands on the zone, so an anchor as target is no reason to allow it: only a
// name in a zone the platform operates is.
func TestRandomPrefixOnlyInReferenceZones(t *testing.T) {
	zones := []string{"ref.netpulse.example", ".Probe.NetPulse.Example."}
	tests := []struct {
		name  string
		qname string
		o     Options
		ok    bool
	}{
		{"anchor, third-party zone", "example.org", Options{Anchor: true}, false},
		{"anchor, no zones configured", "ref.netpulse.example", Options{Anchor: true}, false},
		{"anchor, third-party zone with zones", "example.org", Options{Anchor: true, ReferenceZones: zones}, false},
		{"zone apex", "ref.netpulse.example", Options{ReferenceZones: zones}, true},
		{"below the zone", "a.b.ref.netpulse.example.", Options{ReferenceZones: zones}, true},
		{"second zone, other case", "x.probe.netpulse.example", Options{ReferenceZones: zones}, true},
		{"look-alike", "xref.netpulse.example", Options{ReferenceZones: zones}, false},
		{"parent of the zone", "netpulse.example", Options{ReferenceZones: zones}, false},
		{"root", ".", Options{Anchor: true, ReferenceZones: zones}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(protocol.DNSParams{QName: tc.qname, RandomPrefix: true})
			err := ValidateWith(protocol.TypeDNS, raw, tc.o)
			if tc.ok && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrInvalidParams) {
				t.Fatalf("err = %v, want invalid params", err)
			}
		})
	}
	// Without the prefix the zone does not matter.
	if err := Validate(protocol.TypeDNS, json.RawMessage(`{"qname":"example.org"}`), false); err != nil {
		t.Fatalf("plain query: %v", err)
	}
}
