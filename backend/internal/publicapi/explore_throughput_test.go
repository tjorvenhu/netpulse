package publicapi

import (
	"fmt"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

func TestThroughputValueFollowsThePrivacyGate(t *testing.T) {
	gate := privacy.NewGate(5)
	ops := make([]string, 10)
	for i := range ops {
		ops[i] = fmt.Sprintf("op-%d", i)
	}
	gate.AddCounts(privacy.Country("DE"), 0, 10, ops)
	published := func(row chq.Row) bool {
		s := scope{}
		if row.Country != "" {
			s.countries = []string{row.Country}
		}
		return s.allowsMeasured(gate, row.Nodes)
	}
	median := 87.5
	for _, tc := range []struct {
		name        string
		nodes, asns int
		want        bool
	}{
		{"fewer throughput nodes than k", 4, 4, false},
		{"enough throughput nodes", 8, 4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := chq.ThroughputRow{Country: "DE", Type: "throughput",
				Download: chq.ThroughputSide{Median: &median, Tests: 200, Nodes: tc.nodes, ASNs: tc.asns, Countries: 1}}
			tp := exploreThroughputs{groups: map[string]chq.ThroughputRow{groupKey(g.Counts("")): g}}
			row := chq.Row{Country: "DE", Type: "throughput", Nodes: 40, Total: 4000, OK: 4000}
			got := tp.value(row, "download", false, false, published)
			if (got != nil) != tc.want {
				t.Fatalf("value = %v, want published %v", got, tc.want)
			}
		})
	}
}
