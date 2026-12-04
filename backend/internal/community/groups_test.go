package community

import (
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

func TestNeedViewWithholdsSmallGroups(t *testing.T) {
	g := privacy.NewGate(3)
	// IS: one node of one operator. DE: three nodes of three operators.
	g.Add("is-1", "u:a", false, privacy.Keys(privacy.Node{Country: "IS", ASN: 64500, NetworkType: "RES", Region: "1"})...)
	for _, op := range []string{"u:b", "u:c", "u:d"} {
		g.Add("de-"+op, op, false, privacy.Keys(privacy.Node{Country: "DE", ASN: 3320, NetworkType: "RES", Region: "BE"})...)
	}
	tests := []struct {
		name     string
		row      NeedRow
		withheld bool
	}{
		{"small country", NeedRow{NeedSpec: NeedSpec{ScopeType: "country", Country: "IS", NodesCurrent: 1}}, true},
		{"small region", NeedRow{NeedSpec: NeedSpec{ScopeType: "region", Country: "IS", RegionCode: "1", NodesCurrent: 1}}, true},
		{"small network", NeedRow{NeedSpec: NeedSpec{ScopeType: "asn", Country: "IS", ASN: 64500, NodesCurrent: 1}}, true},
		{"small access type", NeedRow{NeedSpec: NeedSpec{ScopeType: "access_type", Country: "IS", NetworkType: "RES", NodesCurrent: 1}}, true},
		{"small country, IPv6", NeedRow{NeedSpec: NeedSpec{ScopeType: "ipv6", Country: "IS", NodesCurrent: 1}}, true},
		{"large country", NeedRow{NeedSpec: NeedSpec{ScopeType: "country", Country: "DE", NodesCurrent: 3}}, false},
		{"large network", NeedRow{NeedSpec: NeedSpec{ScopeType: "asn", Country: "DE", ASN: 3320, NodesCurrent: 3}}, false},
		{"region nobody is in", NeedRow{NeedSpec: NeedSpec{ScopeType: "region", Country: "DE", RegionCode: "BY", NodesCurrent: 0}}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n := needView(tc.row, nil, nil, g)
			if n.Suppressed != tc.withheld {
				t.Fatalf("suppressed = %v, want %v", n.Suppressed, tc.withheld)
			}
			if tc.withheld && n.NodesCurrent != 0 {
				t.Errorf("a withheld need counts %d nodes", n.NodesCurrent)
			}
			if !tc.withheld && n.NodesCurrent != tc.row.NodesCurrent {
				t.Errorf("nodes_current = %d, want %d", n.NodesCurrent, tc.row.NodesCurrent)
			}
			if admin := needView(tc.row, nil, nil, nil); admin.Suppressed || admin.NodesCurrent != tc.row.NodesCurrent {
				t.Errorf("the admin view withholds: %+v", admin)
			}
		})
	}
}
