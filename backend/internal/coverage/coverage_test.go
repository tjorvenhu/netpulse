package coverage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/geo"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// A world small enough to compute by hand. Wanted nodes per country:
//
//	AA: sqrt(4) + sqrt(1)    = 3
//	BB: sqrt(1) + sqrt(0)    = 1
//	CC: sqrt(16) + sqrt(4)   = 6
//	DD: sqrt(9) + sqrt(0.25) = 3.5, rounded to 4
//
// The world has 30 million Internet users.
func handWorld() Input {
	return Input{
		Countries: []CountryStat{
			{Code: "AA", Continent: "EU", Users: 4e6, AreaKm2: 1e6},
			{Code: "BB", Continent: "EU", Users: 1e6, AreaKm2: 0},
			{Code: "CC", Continent: "AS", Users: 16e6, AreaKm2: 4e6},
			{Code: "DD", Continent: "AF", Users: 9e6, AreaKm2: 250000},
		},
		Nodes: []Node{
			{ID: "n1", Online: true, Country: "AA", ASN: 100, ASName: "HostCo", NetworkType: "DC", Lat: 10, Lon: 10, HasLocation: true},
			{ID: "n2", Online: true, Country: "AA", ASN: 100, ASName: "HostCo", NetworkType: "DC", HasIPv6: true},
			{ID: "n3", Online: true, Country: "AA", ASN: 100, ASName: "HostCo", NetworkType: "DC", HasIPv6: true},
			{ID: "n4", Online: true, Country: "CC", ASN: 200, ASName: "HomeNet", NetworkType: "RES", HasIPv6: true},
			{ID: "n5", Online: true, Country: "CC", ASN: 300, ASName: "CellNet", NetworkType: "MOB"},
			{ID: "n6", Online: true, Country: "DD", ASN: 400, ASName: "CableNet", NetworkType: "RES"},
			{ID: "n7", Online: true, Country: "DD", NetworkType: "UNK"},
			{ID: "n8", Online: false, Country: "BB", ASN: 500, NetworkType: "RES", HasIPv6: true},
		},
		Targets: []TargetObservation{
			{ID: "t1", Name: "Target one", Observers: 3, Wanted: 3},
			{ID: "t2", Name: "Target two", Observers: 1, Wanted: 3},
			{ID: "t3", Name: "Target three", Observers: 0, Wanted: 2},
			{ID: "t4", Name: "Target four", Observers: 5, Wanted: 1},
		},
		AccessNetworks: []AccessNetwork{
			{Country: "CC", ASN: 200, Name: "HomeNet", NetworkType: "RES", PrefixesV4: 50},
			{Country: "CC", ASN: 210, Name: "FibreNet", NetworkType: "RES", PrefixesV4: 80},
			{Country: "CC", ASN: 300, Name: "CellNet", NetworkType: "MOB", PrefixesV4: 10},
			{Country: "CC", ASN: 999, Name: "Hosting", NetworkType: "DC", PrefixesV4: 500},
			{Country: "BB", ASN: 500, Name: "NoNodeHere", NetworkType: "RES", PrefixesV4: 5},
		},
	}
}

func component(t *testing.T, r Report, key string) Component {
	t.Helper()
	for _, c := range r.Components {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("component %s missing", key)
	return Component{}
}

func TestComputeHandWorld(t *testing.T) {
	r := Compute(handWorld())

	// Geographic breadth, weighted by Internet users:
	//   AA 3 of 3 nodes: 4/30 * 1    = 0.13333
	//   BB 0 of 1:       1/30 * 0    = 0
	//   CC 2 of 6:       16/30 * 1/3 = 0.17778
	//   DD 2 of 4:       9/30 * 1/2  = 0.15
	//   sum 0.46111, component 46.1
	//
	// Network diversity: six nodes with a known network in four networks.
	//   shares 3/6, 1/6, 1/6, 1/6; sum of squares 1/4 + 3/36 = 1/3
	//   effective networks 3; evenness min(1, 3 / (6/2)) = 1
	//   breadth 4/100; component 100 * 0.04 * (0.5 + 0.5 * 1) = 4.0
	//
	// Access networks: 2 of 7 residential, 1 of 7 mobile.
	//   0.7 * min(1, 0.2857/0.40) + 0.3 * min(1, 0.1429/0.10) = 0.5 + 0.3; component 80.0
	//
	// IPv6: 3 of 7; min(1, 0.4286/0.50) = 0.8571; component 85.7
	//
	// Target observation: 2 of 4 targets have the observers they ask for; component 50.0
	//
	// Score: 0.30*46.1111 + 0.25*4 + 0.20*80 + 0.10*85.7143 + 0.15*50
	//      = 13.8333 + 1 + 16 + 8.5714 + 7.5 = 46.9048, rounded 46.9
	want := map[string]float64{"geographic_breadth": 46.1, "network_diversity": 4.0, "access_mix": 80.0, "ipv6": 85.7, "target_observation": 50.0}
	var weights float64
	for key, value := range want {
		c := component(t, r, key)
		if c.Value != value {
			t.Errorf("%s = %v, want %v (%s)", key, c.Value, value, c.Explanation)
		}
		if c.Label == "" || c.Explanation == "" || strings.ContainsAny(c.Explanation, "—–") {
			t.Errorf("%s: label %q explanation %q", key, c.Label, c.Explanation)
		}
		weights += c.Weight
	}
	if len(r.Components) != 5 || math.Abs(weights-1) > 1e-9 {
		t.Errorf("%d components, weights add up to %v", len(r.Components), weights)
	}
	if r.Score != 46.9 {
		t.Errorf("score %v, want 46.9", r.Score)
	}
	if want := (Totals{NodesOnline: 7, Countries: 3, ASNs: 4, IPv6Nodes: 3, ResidentialNodes: 2, MobileNodes: 1}); r.Totals != want {
		t.Errorf("totals %+v, want %+v", r.Totals, want)
	}

	g := r.Gaps
	if !slices.Equal(g.CountriesWithoutNodes, []string{"BB"}) {
		t.Errorf("countries without nodes %v", g.CountriesWithoutNodes)
	}
	// CC has 2 of 6, below half. DD has 2 of 4, exactly half, which is not below.
	if !reflect.DeepEqual(g.UnderrepresentedCountries, []CountryGap{{Code: "CC", Nodes: 2, Wanted: 6}}) {
		t.Errorf("under-represented %v", g.UnderrepresentedCountries)
	}
	// HostCo holds 3 of 7 online nodes: 0.429.
	if !reflect.DeepEqual(g.OverrepresentedASNs, []ASNGap{{ASN: 100, Name: "HostCo", Share: 0.429}}) {
		t.Errorf("over-represented %v", g.OverrepresentedASNs)
	}
	// Ordered by Internet users of the country: CC (complete), DD, AA.
	if !reflect.DeepEqual(g.MissingNetworkTypes, []NetworkTypeGap{{"DD", "MOB"}, {"AA", "RES"}, {"AA", "MOB"}}) {
		t.Errorf("missing network types %v", g.MissingNetworkTypes)
	}
	// Equal shortfall of two: ordered by name.
	if !reflect.DeepEqual(g.TargetsUnderObserved, []TargetGap{{"t3", "Target three", 0, 2}, {"t2", "Target two", 1, 3}}) {
		t.Errorf("targets under observed %v", g.TargetsUnderObserved)
	}
	if !slices.Equal(g.CountriesWithoutIPv6, []string{"DD"}) {
		t.Errorf("countries without IPv6 %v", g.CountriesWithoutIPv6)
	}
	// FibreNet is the largest access network of CC and has no node. The data
	// center network does not count, and BB has no node at all, so its
	// networks are not listed one by one.
	if !reflect.DeepEqual(g.MissingEyeballASNs, []AccessNetworkGap{{Country: "CC", ASN: 210, Name: "FibreNet", NetworkType: "RES"}}) {
		t.Errorf("missing eyeball networks %v", g.MissingEyeballASNs)
	}
	if len(g.UnderrepresentedRegions) != 0 {
		t.Errorf("regions %v", g.UnderrepresentedRegions)
	}

	// The same input gives the same report, and the input is not changed.
	in := handWorld()
	before := fmt.Sprintf("%+v", in)
	if again := Compute(in); !reflect.DeepEqual(again, r) {
		t.Error("report is not deterministic")
	}
	if fmt.Sprintf("%+v", in) != before {
		t.Error("Compute changed its input")
	}
}

func TestComputeEdges(t *testing.T) {
	t.Run("nothing at all", func(t *testing.T) {
		r := Compute(Input{Countries: []CountryStat{{Code: "AA", Users: 1e6}}})
		if r.Score != 0 || len(r.Components) != 5 {
			t.Errorf("score %v with %d components", r.Score, len(r.Components))
		}
		for _, c := range r.Components {
			if c.Value != 0 || math.IsNaN(c.Value) {
				t.Errorf("%s = %v", c.Key, c.Value)
			}
		}
		raw, _ := json.Marshal(r)
		if strings.Contains(string(raw), "null") {
			t.Errorf("empty lists must be [] in JSON: %s", raw)
		}
	})

	t.Run("full marks", func(t *testing.T) {
		// One country that wants one node. 100 nodes in 100 networks, 40
		// residential, 10 mobile, all with IPv6, every target observed.
		in := Input{Countries: []CountryStat{{Code: "AA", Users: 1e6}}, Targets: []TargetObservation{{ID: "t", Name: "T", Observers: 3, Wanted: 3}}}
		for i := 0; i < 100; i++ {
			typ := "DC"
			switch {
			case i < 40:
				typ = "RES"
			case i < 50:
				typ = "MOB"
			}
			in.Nodes = append(in.Nodes, Node{ID: fmt.Sprint(i), Online: true, Country: "AA", ASN: int64(1000 + i), NetworkType: typ, HasIPv6: true})
		}
		r := Compute(in)
		if r.Score != 100 {
			t.Errorf("score %v, want 100: %+v", r.Score, r.Components)
		}
		if len(r.Gaps.OverrepresentedASNs)+len(r.Gaps.UnderrepresentedCountries)+len(r.Gaps.CountriesWithoutNodes)+len(r.Gaps.MissingNetworkTypes) != 0 {
			t.Errorf("gaps in a full world: %+v", r.Gaps)
		}
	})

	t.Run("many networks, half the nodes in one", func(t *testing.T) {
		// 200 nodes: 100 in one network, 100 in a network each. 101 networks.
		// Sum of squares 0.25 + 100 * (1/200)^2 = 0.2525; effective 3.9604.
		// Evenness 3.9604 / 100 = 0.039604; breadth 1.
		// Component 100 * (0.5 + 0.5 * 0.039604) = 51.98, rounded 52.0.
		in := Input{Countries: []CountryStat{{Code: "AA", Users: 1e6}}}
		for i := 0; i < 200; i++ {
			asn := int64(1)
			if i >= 100 {
				asn = int64(1000 + i)
			}
			in.Nodes = append(in.Nodes, Node{ID: fmt.Sprint(i), Online: true, Country: "AA", ASN: asn, NetworkType: "DC"})
		}
		r := Compute(in)
		if c := component(t, r, "network_diversity"); c.Value != 52.0 {
			t.Errorf("network diversity %v, want 52.0", c.Value)
		}
		if len(r.Gaps.OverrepresentedASNs) != 1 || r.Gaps.OverrepresentedASNs[0].Share != 0.5 {
			t.Errorf("over-represented %v", r.Gaps.OverrepresentedASNs)
		}
	})

	t.Run("one network is not diverse", func(t *testing.T) {
		in := Input{Countries: []CountryStat{{Code: "AA", Users: 1e6}}, Nodes: []Node{
			{ID: "a", Online: true, Country: "AA", ASN: 1, NetworkType: "RES"}, {ID: "b", Online: true, Country: "AA", ASN: 1, NetworkType: "RES"}}}
		// Breadth 1/100, evenness min(1, 1 / (2/2)) = 1: component 1.0.
		if c := component(t, Compute(in), "network_diversity"); c.Value != 1.0 {
			t.Errorf("network diversity %v, want 1.0", c.Value)
		}
	})

	t.Run("nodes in one corner of a large country", func(t *testing.T) {
		// Five located nodes in a country of two million km². Four are in
		// the 8° cell around (42, 8): rows of 8° start at -90, so row 16 is
		// 38..46, columns start at -180, so column 23 is 4..12. Share
		// 4/5 = 0.8, above 0.6.
		in := Input{Countries: []CountryStat{{Code: "AA", Users: 1e6, AreaKm2: 2e6}, {Code: "BB", Users: 1e6, AreaKm2: 2e5}}}
		for i, pos := range [][2]float64{{39, 5}, {40, 6}, {43, 9}, {45, 11}, {55, 30}} {
			in.Nodes = append(in.Nodes, Node{ID: fmt.Sprint("a", i), Online: true, Country: "AA", Lat: pos[0], Lon: pos[1], HasLocation: true, ASN: int64(i + 1)})
			// The same pattern in a small country is not a concentration.
			in.Nodes = append(in.Nodes, Node{ID: fmt.Sprint("b", i), Online: true, Country: "BB", Lat: pos[0], Lon: pos[1], HasLocation: true, ASN: int64(i + 10)})
		}
		want := []RegionGap{{Country: "AA", Cell: "g2-16-23", Lat: 42, Lon: 8, Nodes: 4, Share: 0.8}}
		if got := Compute(in).Gaps.UnderrepresentedRegions; !reflect.DeepEqual(got, want) {
			t.Errorf("regions %+v, want %+v", got, want)
		}
		// With one of the four elsewhere the share is 3/5, which is not above 0.6.
		in.Nodes[0].Lat, in.Nodes[0].Lon = 60, 60
		if got := Compute(in).Gaps.UnderrepresentedRegions; len(got) != 0 {
			t.Errorf("regions %+v, want none", got)
		}
	})

	t.Run("offline nodes and unknown countries do not count", func(t *testing.T) {
		in := Input{Countries: []CountryStat{{Code: "AA", Users: 1e6}}, Nodes: []Node{
			{ID: "a", Online: false, Country: "AA", ASN: 1, NetworkType: "RES", HasIPv6: true},
			{ID: "b", Online: true, Country: "ZZ", ASN: 2, NetworkType: "RES", HasIPv6: true},
			{ID: "c", Online: true, Country: "", ASN: 3, NetworkType: "MOB"},
		}}
		r := Compute(in)
		if c := component(t, r, "geographic_breadth"); c.Value != 0 {
			t.Errorf("geographic breadth %v, want 0", c.Value)
		}
		if r.Totals.NodesOnline != 2 || r.Totals.Countries != 1 || !slices.Equal(r.Gaps.CountriesWithoutNodes, []string{"AA"}) {
			t.Errorf("totals %+v, without %v", r.Totals, r.Gaps.CountriesWithoutNodes)
		}
	})
}

func TestWantedNodes(t *testing.T) {
	cases := []struct {
		users, area float64
		want        int
	}{
		{0, 0, 1},
		{100_000, 0, 1},      // sqrt(0.1) = 0.32, never below one
		{1e6, 0, 1},          // 1
		{4e6, 1e6, 3},        // 2 + 1
		{9e6, 250_000, 4},    // 3 + 0.5, rounded up
		{100e6, 9e6, 13},     // 10 + 3
		{1e6, 17e6, 5},       // 1 + 4.12: few users, very large
		{-5, -5, 1},          // nonsense in, one out
		{900e6, 3.24e6, 32},  // 30 + 1.8
		{2.25e6, 640_000, 2}, // 1.5 + 0.8 = 2.3
	}
	for _, tc := range cases {
		if got := WantedNodes(tc.users, tc.area); got != tc.want {
			t.Errorf("WantedNodes(%v, %v) = %d, want %d", tc.users, tc.area, got, tc.want)
		}
	}
}

// The real country table: the numbers behind a perfect geographic score.
func TestDefaultCountries(t *testing.T) {
	countries := DefaultCountries()
	total, largest := 0, CountryGap{}
	for _, c := range countries {
		if c.Users < 0 || c.Code == "AQ" {
			t.Errorf("unexpected row %+v", c)
		}
		w := WantedNodes(c.Users, c.AreaKm2)
		total += w
		if w > largest.Wanted {
			largest = CountryGap{Code: c.Code, Wanted: w}
		}
	}
	t.Logf("%d countries, %d nodes wanted in total, the most in %s (%d)", len(countries), total, largest.Code, largest.Wanted)
	if len(countries) < 200 || total < len(countries) || total > 5000 {
		t.Errorf("%d countries want %d nodes", len(countries), total)
	}
	// No node anywhere: every country is a gap, the largest first.
	r := Compute(Input{})
	if len(r.Gaps.CountriesWithoutNodes) != len(countries) || r.Gaps.CountriesWithoutNodes[0] != largestByUsers(countries) {
		t.Errorf("%d countries without nodes, first %s", len(r.Gaps.CountriesWithoutNodes), r.Gaps.CountriesWithoutNodes[0])
	}
}

func largestByUsers(countries []CountryStat) string {
	best := countries[0]
	for _, c := range countries {
		if c.Users > best.Users {
			best = c
		}
	}
	return best.Code
}

func TestReportMatchesTheContract(t *testing.T) {
	raw, err := json.Marshal(Compute(handWorld()))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(raw, &doc)
	keys := func(raw json.RawMessage) []string {
		var m map[string]json.RawMessage
		_ = json.Unmarshal(raw, &m)
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	if got := keys(raw); !slices.Equal(got, []string{"components", "gaps", "score", "totals"}) {
		t.Errorf("report keys %v", got)
	}
	if got := keys(doc["totals"]); !slices.Equal(got, []string{"asns", "countries", "ipv6_nodes", "mobile_nodes", "nodes_online", "residential_nodes"}) {
		t.Errorf("totals keys %v", got)
	}
	for _, key := range []string{"countries_without_nodes", "underrepresented_countries", "overrepresented_asns", "missing_network_types", "targets_under_observed"} {
		if !slices.Contains(keys(doc["gaps"]), key) {
			t.Errorf("gaps lack %s", key)
		}
	}
	var components []map[string]json.RawMessage
	_ = json.Unmarshal(doc["components"], &components)
	for _, c := range components {
		for _, key := range []string{"key", "label", "value", "weight", "explanation"} {
			if _, ok := c[key]; !ok {
				t.Errorf("component lacks %s", key)
			}
		}
	}
	for _, sample := range []string{`{"code":"CC","nodes":2,"wanted":6}`, `{"asn":100,"name":"HostCo","share":0.429}`,
		`{"country":"DD","network_type":"MOB"}`, `{"target_id":"t3","name":"Target three","nodes":0,"wanted":2}`} {
		if !strings.Contains(string(raw), sample) {
			t.Errorf("report lacks %s", sample)
		}
	}
}

func mapNodes() []Node {
	return []Node{
		// Three nodes in the 2° cell around (51, 9), one of them offline.
		{ID: "a", Online: true, Country: "DE", Lat: 50.1, Lon: 8.6, HasLocation: true, ASN: 1, NetworkType: "DC", HasIPv6: true},
		{ID: "b", Online: true, Country: "DE", Lat: 50.9, Lon: 9.9, HasLocation: true, ASN: 2, NetworkType: "RES"},
		{ID: "c", Online: false, Country: "DE", Lat: 51.5, Lon: 8.1, HasLocation: true, ASN: 2, NetworkType: "RES", HasIPv6: true},
		// A single node in Iceland: hidden.
		{ID: "d", Online: true, Country: "IS", Lat: 64.1, Lon: -21.9, HasLocation: true, ASN: 3, NetworkType: "RES", HasIPv6: true},
		// Three Australian nodes far apart: one country cell.
		{ID: "e", Online: true, Country: "AU", Lat: -33.9, Lon: 151.2, HasLocation: true, ASN: 4, NetworkType: "MOB", HasIPv6: true},
		{ID: "f", Online: true, Country: "AU", Lat: -31.9, Lon: 115.9, HasLocation: true, ASN: 4, NetworkType: "MOB"},
		{ID: "g", Online: true, Country: "AU", Lat: -12.5, Lon: 130.8, HasLocation: true, ASN: 5, NetworkType: "RES"},
	}
}

func TestBuildMap(t *testing.T) {
	m := BuildMap(mapNodes(), geo.DefaultGrid, 3)
	if len(m.Cells) != 2 || m.Hidden != 1 || m.K != 3 {
		t.Fatalf("map: %d cells, %d hidden", len(m.Cells), m.Hidden)
	}
	au, de := m.Cells[0], m.Cells[1]
	if au.Cell.ID != "cc-AU" || au.Country != "AU" || au.Nodes != 3 || au.Online != 3 || au.IPv6 != 1 || !reflect.DeepEqual(au.NetworkTypes, map[string]int{"MOB": 2, "RES": 1}) {
		t.Errorf("Australia: %+v", au)
	}
	if de.Cell.ID != "g0-70-94" || de.Cell.Lat != 51 || de.Cell.Lon != 9 || de.Country != "DE" || de.Nodes != 3 || de.Online != 2 || de.IPv6 != 1 ||
		!reflect.DeepEqual(de.NetworkTypes, map[string]int{"DC": 1, "RES": 2}) || !slices.Equal(de.NodeIDs, []string{"a", "b", "c"}) {
		t.Errorf("Germany: %+v", de)
	}
	// Node IDs are for the server only.
	raw, _ := json.Marshal(m)
	if strings.Contains(string(raw), "NodeIDs") || strings.Contains(string(raw), `"a"`) {
		t.Errorf("node IDs in the JSON form: %s", raw)
	}
	// No cell of any map is smaller than k, for every k.
	for k := 0; k <= 5; k++ {
		for _, c := range BuildMap(mapNodes(), geo.DefaultGrid, k).Cells {
			if c.Nodes < max(k, 2) {
				t.Errorf("k=%d: cell %s has %d nodes", k, c.Cell.ID, c.Nodes)
			}
		}
	}
}

func TestBuildSnapshot(t *testing.T) {
	nodes := append(mapNodes(),
		// Online, but in no cell: a hidden node and an anchor.
		Node{ID: "h", Online: true, Country: "DE", Lat: 50.2, Lon: 8.7, HasLocation: true, ASN: 2, NetworkType: "RES", Hidden: true},
		Node{ID: "i", Online: true, Country: "DE", Lat: 50.11, Lon: 8.68, HasLocation: true, ASN: 6, NetworkType: "DC", HasIPv6: true, Anchor: true},
	)
	rows := BuildSnapshot(nodes, nil)
	// The privacy columns have their own test.
	for i := range rows {
		rows[i].PrivacyVersion, rows[i].CommunityNodes, rows[i].Operators, rows[i].CellCommunity, rows[i].CellOperators = 0, 0, nil, nil, nil
	}
	// Raw 1 degree cells (row from the south pole times 360 plus column
	// from the date line), online nodes only, no merge: Iceland's single
	// node is in its cell. Frankfurt (50.1, 8.6) is row 140, column 188.
	want := []SnapshotRow{
		{Country: "AU", NetworkType: "MOB", NodesOnline: 2, NodesTotal: 2, NodesIPv6: 1, ASNs: 1, Cells: []uint32{56*360 + 331, 58*360 + 295}, CellCounts: []uint16{1, 1}},
		{Country: "AU", NetworkType: "RES", NodesOnline: 1, NodesTotal: 1, NodesIPv6: 0, ASNs: 1, Cells: []uint32{77*360 + 310}, CellCounts: []uint16{1}},
		{Country: "DE", NetworkType: "DC", NodesOnline: 2, NodesTotal: 2, NodesIPv6: 2, ASNs: 2, Cells: []uint32{140*360 + 188}, CellCounts: []uint16{1}},
		{Country: "DE", NetworkType: "RES", NodesOnline: 2, NodesTotal: 3, NodesIPv6: 0, ASNs: 1, Cells: []uint32{140*360 + 189}, CellCounts: []uint16{1}},
		{Country: "IS", NetworkType: "RES", NodesOnline: 1, NodesTotal: 1, NodesIPv6: 1, ASNs: 1, Cells: []uint32{154*360 + 158}, CellCounts: []uint16{1}},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows:\n got %+v\nwant %+v", rows, want)
	}
	for _, r := range rows {
		for i, c := range r.Cells {
			if lat, lon, ok := geo.CellIndexCenter(c); !ok {
				t.Errorf("cell %d of %s/%s is not a 1 degree cell", c, r.Country, r.NetworkType)
			} else if back, _ := geo.CellIndex(lat, lon); back != c || r.CellCounts[i] == 0 {
				t.Errorf("cell %d of %s/%s", c, r.Country, r.NetworkType)
			}
		}
	}

	// Several online nodes in one cell are one entry with their count.
	two := BuildSnapshot(nil, nil)
	if len(two) != 0 {
		t.Errorf("an empty fleet has rows: %+v", two)
	}
	two = BuildSnapshot([]Node{
		{ID: "x", Online: true, Country: "DE", Lat: 50.1, Lon: 8.6, HasLocation: true, NetworkType: "RES"},
		{ID: "y", Online: true, Country: "DE", Lat: 50.9, Lon: 8.1, HasLocation: true, NetworkType: "RES"},
	}, nil)
	if len(two) != 1 || !slices.Equal(two[0].Cells, []uint32{140*360 + 188}) || !slices.Equal(two[0].CellCounts, []uint16{2}) {
		t.Errorf("two nodes in one cell: %+v", two)
	}
}

func TestBuildSnapshotPrivacyColumns(t *testing.T) {
	key := []byte("snapshot key")
	node := func(id, operator string, platform, online bool, lat float64) Node {
		return Node{ID: id, Online: online, Country: "DE", Lat: lat, Lon: 8.6, HasLocation: true, NetworkType: "RES",
			Operator: operator, Platform: platform, Member: true}
	}
	rows := BuildSnapshot([]Node{
		node("a", "u:1", false, true, 50.1), node("b", "u:1", false, true, 50.2), node("c", "u:2", false, true, 52.5),
		node("d", "", true, true, 50.3), node("e", "u:3", false, false, 50.4),
	}, key)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	t1, t2, t3 := OperatorToken(key, "u:1"), OperatorToken(key, "u:2"), OperatorToken(key, "u:3")
	if r.PrivacyVersion != SnapshotPrivacyVersion || r.CommunityNodes != 4 || len(r.Operators) != 3 ||
		!slices.Contains(r.Operators, t1) || !slices.Contains(r.Operators, t2) || !slices.Contains(r.Operators, t3) {
		t.Errorf("row: version %d, community %d, operators %v", r.PrivacyVersion, r.CommunityNodes, r.Operators)
	}
	// Online nodes per cell: Frankfurt holds a, b and the platform node d,
	// Berlin holds c. The offline node e is in no cell.
	if !slices.Equal(r.CellCounts, []uint16{3, 1}) || !slices.Equal(r.CellCommunity, []uint16{2, 1}) ||
		!slices.Equal(r.CellOperators[0], []uint64{t1}) || !slices.Equal(r.CellOperators[1], []uint64{t2}) {
		t.Errorf("cells %v counts %v community %v operators %v", r.Cells, r.CellCounts, r.CellCommunity, r.CellOperators)
	}
	// Another key gives other tokens: snapshots cannot be matched.
	if OperatorToken([]byte("another key"), "u:1") == t1 {
		t.Error("tokens do not depend on the key")
	}
}

func TestBuildMapLeavesOutHiddenNodesAndAnchors(t *testing.T) {
	nodes := mapNodes()
	nodes[0].Hidden = true // the German cell keeps two nodes
	nodes[1].Anchor = true
	m := BuildMap(nodes, geo.DefaultGrid, 2)
	for _, c := range m.Cells {
		if slices.Contains(c.NodeIDs, "a") || slices.Contains(c.NodeIDs, "b") {
			t.Errorf("cell %s holds a hidden node or an anchor: %v", c.Cell.ID, c.NodeIDs)
		}
	}
}

// ---------------------------------------------------------------------------
// With databases
// ---------------------------------------------------------------------------

func TestServiceReportMapAndSnapshot(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	id := func(kind string, i int) string { return fmt.Sprintf("%s0000-0000-7000-8000-%012d", kind, i) }
	type node struct {
		status, country string
		lat, lon        any
		asn             any
		netType         string
		v6              bool
	}
	nodes := []node{
		{"online", "DE", 50.1, 8.6, 3320, "RES", true},
		{"degraded", "DE", 50.9, 9.9, 3320, "RES", false},
		{"offline", "DE", 51.5, 8.1, 24940, "DC", true},
		{"online", "FR", 48.8, 2.3, 3215, "MOB", true},
		{"maintenance", "FR", 48.9, 2.4, 3215, "MOB", true},
		{"online", "US", nil, nil, nil, "UNK", false},
		// Never part of the fleet.
		{"pending", "DE", 50.2, 8.7, 3320, "RES", true},
		{"retired", "DE", 50.3, 8.8, 3320, "RES", true},
		{"revoked", "FR", 48.7, 2.2, 3215, "MOB", true},
		{"quarantined", "FR", 48.6, 2.1, 3215, "MOB", true},
	}
	for i, n := range nodes {
		exec(`INSERT INTO nodes (id, name, public_id, status, country, continent, latitude, longitude, asn, as_name, network_type, has_ipv6)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			id("0a0a", i), fmt.Sprintf("N-%03d", i), fmt.Sprintf("pub-%03d", i), n.status, n.country, geo.ContinentOf(n.country), n.lat, n.lon, n.asn, "AS name", n.netType, n.v6)
	}
	exec(`INSERT INTO measurement_plans (id, name, status, measurement_type, bucket) VALUES ($1::uuid, 'Plan', 'active', 'ping', 'global_reference')`, id("0c0c", 1))
	type target struct {
		name, status string
		enabled      bool
		minNodes     int
		observers    []int // node indexes
	}
	targets := []target{
		{"Observed", "approved", true, 2, []int{0, 1, 2}},       // two online observers, the third is offline
		{"Under observed", "approved", true, 3, []int{0, 2, 4}}, // one online observer
		{"Unobserved", "approved", true, 1, nil},
		{"Disabled", "disabled", false, 1, []int{0}},
		{"Pending", "pending_review", true, 1, nil},
	}
	for i, tg := range targets {
		exec(`INSERT INTO targets (id, slug, name, category, host, status, enabled, min_nodes, validation_status)
VALUES ($1::uuid, $2, $3, 'service', $4, $5, $6, $7, 'ok')`, id("0b0b", i), fmt.Sprintf("t-%d", i), tg.name, fmt.Sprintf("t%d.example.org", i), tg.status, tg.enabled, tg.minNodes)
		for _, n := range tg.observers {
			exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, interval_sec, timeout_ms, bucket)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'ping', 60, 5000, 'global_reference')`, id("0d0d", i*10+n), id("0a0a", n), id("0b0b", i), id("0c0c", 1))
		}
	}
	// An inactive assignment does not make an observer.
	exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, interval_sec, timeout_ms, bucket, active)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'ping', 60, 5000, 'global_reference', false)`, id("0d0d", 999), id("0a0a", 3), id("0b0b", 2), id("0c0c", 1))
	exec(`INSERT INTO autonomous_systems (asn, name, country, network_type, prefixes_v4) VALUES
(3320, 'DTAG', 'DE', 'RES', 600), (3209, 'Vodafone DE', 'DE', 'RES', 400), (6805, 'Telefonica DE', 'DE', 'MOB', 300),
(24940, 'Hetzner', 'DE', 'DC', 900), (3215, 'Orange', 'FR', 'MOB', 500), (12322, 'Free', 'FR', 'RES', 450), (7018, 'AT&T', 'US', 'RES', 0)`)

	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	svc := New(Deps{Pool: pool, Now: func() time.Time { return now }})

	report, err := svc.Report(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Online: two in DE (one residential network), one in FR (mobile), one
	// in US without network or position. Four nodes, three countries, two
	// known networks, two with IPv6.
	if want := (Totals{NodesOnline: 4, Countries: 3, ASNs: 2, IPv6Nodes: 2, ResidentialNodes: 2, MobileNodes: 1}); report.Totals != want {
		t.Errorf("totals %+v, want %+v", report.Totals, want)
	}
	// Access networks: 2 of 4 residential (full), 1 of 4 mobile (full): 100.
	// IPv6: 2 of 4 is the full share: 100. Targets: one of three measurable
	// targets has its observers: 33.3.
	for key, want := range map[string]float64{"access_mix": 100, "ipv6": 100, "target_observation": 33.3} {
		if c := component(t, report, key); c.Value != want {
			t.Errorf("%s = %v, want %v", key, c.Value, want)
		}
	}
	// Three nodes with a known network in two networks: shares 2/3 and 1/3,
	// sum of squares 5/9, effective 1.8, evenness min(1, 1.8/1.5) = 1,
	// breadth 2/100: component 2.0.
	if c := component(t, report, "network_diversity"); c.Value != 2.0 {
		t.Errorf("network_diversity = %v, want 2.0", c.Value)
	}
	wantTargets := []TargetGap{{id("0b0b", 1), "Under observed", 1, 3}, {id("0b0b", 2), "Unobserved", 0, 1}}
	if !reflect.DeepEqual(report.Gaps.TargetsUnderObserved, wantTargets) {
		t.Errorf("targets under observed %+v", report.Gaps.TargetsUnderObserved)
	}
	// Largest access networks without a node. AT&T has no prefix count and
	// is not ranked.
	var missing []int64
	for _, g := range report.Gaps.MissingEyeballASNs {
		missing = append(missing, g.ASN)
	}
	slices.Sort(missing)
	if !slices.Equal(missing, []int64{3209, 6805, 12322}) {
		t.Errorf("missing eyeball networks %v", missing)
	}
	if slices.Contains(report.Gaps.CountriesWithoutNodes, "DE") || !slices.Contains(report.Gaps.CountriesWithoutNodes, "IN") {
		t.Error("countries without nodes")
	}
	under := map[string]CountryGap{}
	for _, g := range report.Gaps.UnderrepresentedCountries {
		under[g.Code] = g
	}
	if g := under["US"]; g.Nodes != 1 || g.Wanted < 10 {
		t.Errorf("the United States with one node: %+v", g)
	}

	// The map: the fleet is six nodes. With k = 3 the three German nodes
	// share a cell, the two French ones and the one in the US are hidden.
	m, err := svc.Map(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Cells) != 1 || m.Hidden != 3 || m.Cells[0].Cell.ID != "g0-70-94" || m.Cells[0].Nodes != 3 || m.Cells[0].Online != 2 || m.Cells[0].IPv6 != 1 {
		t.Errorf("map %+v", m)
	}

	// Snapshot.
	if _, err := svc.WriteSnapshot(ctx); err != ErrNoClickHouse {
		t.Errorf("snapshot without ClickHouse: %v", err)
	}
	if err := svc.Run(ctx); err != nil {
		t.Errorf("Run without ClickHouse must return at once: %v", err)
	}
	ch := testdb.ClickHouse(t)
	svc = New(Deps{Pool: pool, ClickHouse: ch, Now: func() time.Time { return now }, K: 2})
	written, err := svc.WriteSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// DE/RES, DE/DC, FR/MOB, US/UNK.
	if written != 4 {
		t.Errorf("%d snapshot rows, want 4", written)
	}
	rows, err := ch.Query(ctx, `SELECT at, country, continent, network_type, nodes_online, nodes_total, nodes_ipv6, asns, cells, cell_counts FROM coverage_snapshots ORDER BY country, network_type`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var at time.Time
		var r SnapshotRow
		if err := rows.Scan(&at, &r.Country, &r.Continent, &r.NetworkType, &r.NodesOnline, &r.NodesTotal, &r.NodesIPv6, &r.ASNs, &r.Cells, &r.CellCounts); err != nil {
			t.Fatal(err)
		}
		if !at.Equal(now) {
			t.Errorf("snapshot time %v", at)
		}
		got = append(got, fmt.Sprintf("%s %s %s online=%d total=%d v6=%d asns=%d cells=%v counts=%v", r.Country, r.Continent, r.NetworkType, r.NodesOnline, r.NodesTotal, r.NodesIPv6, r.ASNs, r.Cells, r.CellCounts))
	}
	want := []string{
		"DE EU DC online=0 total=1 v6=0 asns=0 cells=[] counts=[]",
		fmt.Sprintf("DE EU RES online=2 total=2 v6=1 asns=1 cells=[%d %d] counts=[1 1]", 140*360+188, 140*360+189),
		fmt.Sprintf("FR EU MOB online=1 total=2 v6=1 asns=1 cells=[%d] counts=[1]", 138*360+182),
		"US NA UNK online=1 total=1 v6=0 asns=0 cells=[] counts=[]",
	}
	var version uint8
	if err := ch.QueryRow(ctx, `SELECT min(privacy_version) FROM coverage_snapshots`).Scan(&version); err != nil || version != SnapshotPrivacyVersion {
		t.Errorf("snapshot rows carry privacy version %d (%v), want %d", version, err, SnapshotPrivacyVersion)
	}
	if !slices.Equal(got, want) {
		t.Errorf("snapshot rows:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}

	// The loop writes at once and stops with its context.
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- svc.Run(runCtx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n uint64
		if err := ch.QueryRow(ctx, `SELECT count() FROM coverage_snapshots`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= 8 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the loop wrote no snapshot (%d rows)", n)
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Errorf("Run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}
