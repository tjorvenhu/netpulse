package publicapi

import (
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

func TestLinkOrigins(t *testing.T) {
	anchor := func(id, country string, lat, lon float64, state string) contract.GlobePoint {
		return contract.GlobePoint{ID: id, Kind: "anchor", Lat: lat, Lon: lon, Country: contract.S(country), State: state}
	}
	cell := func(id string, country *string, lat, lon float64, online int) contract.ProbeCell {
		return contract.ProbeCell{ID: id, Lat: lat, Lon: lon, Country: country, Nodes: online, Online: online}
	}
	type pos struct{ lat, lon float64 }
	cases := []struct {
		name    string
		cells   []contract.ProbeCell
		anchors []contract.GlobePoint
		want    map[string]pos
	}{
		{
			// The production case: one anchor per country, no cells. The link
			// starts on the anchor, not at the centre of Germany or Finland.
			name: "anchor only",
			anchors: []contract.GlobePoint{
				anchor("np-a", "DE", 49.5, 11.1, contract.StateOperational),
				anchor("np-b", "FI", 60.2, 24.9, contract.StateOperational),
			},
			want: map[string]pos{"DE": {49.5, 11.1}, "FI": {60.2, 24.9}},
		},
		{
			name:    "cell with more online nodes than the anchor",
			anchors: []contract.GlobePoint{anchor("np-a", "DE", 49.5, 11.1, contract.StateOperational)},
			cells:   []contract.ProbeCell{cell("c1", contract.S("DE"), 52.5, 13.5, 3)},
			want:    map[string]pos{"DE": {52.5, 13.5}},
		},
		{
			name:    "tie goes to the anchor",
			anchors: []contract.GlobePoint{anchor("np-a", "DE", 49.5, 11.1, contract.StateDegraded)},
			cells:   []contract.ProbeCell{cell("c1", contract.S("DE"), 52.5, 13.5, 1)},
			want:    map[string]pos{"DE": {49.5, 11.1}},
		},
		{
			name:    "offline anchor loses to a reporting cell",
			anchors: []contract.GlobePoint{anchor("np-a", "DE", 49.5, 11.1, contract.StateOutage)},
			cells:   []contract.ProbeCell{cell("c1", contract.S("DE"), 52.5, 13.5, 1)},
			want:    map[string]pos{"DE": {52.5, 13.5}},
		},
		{
			name: "offline markers still beat the country centre",
			cells: []contract.ProbeCell{
				cell("c2", contract.S("DE"), 50.5, 8.5, 0),
				cell("c1", contract.S("DE"), 52.5, 13.5, 0),
			},
			want: map[string]pos{"DE": {52.5, 13.5}},
		},
		{
			name: "mixed cell belongs to no country",
			cells: []contract.ProbeCell{
				cell("c1", nil, 47.5, 9.5, 8),
				cell("c2", contract.S("AT"), 48.2, 16.4, 2),
			},
			want: map[string]pos{"AT": {48.2, 16.4}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := linkOrigins(tc.cells, tc.anchors)
			if len(got) != len(tc.want) {
				t.Fatalf("origins = %+v, want %+v", got, tc.want)
			}
			for country, want := range tc.want {
				o, ok := got[country]
				if !ok || o.Lat != want.lat || o.Lon != want.lon {
					t.Errorf("origin of %s = %+v (%v), want %v", country, o, ok, want)
				}
			}
		})
	}
}

// assertLinksOnMarkers pins the invariant the globe relies on: the node end
// of a link lies exactly on a published anchor or cell of its country, or at
// the centre of a country that has no marker of its own.
func assertLinksOnMarkers(t *testing.T, g contract.GlobeData) {
	t.Helper()
	markers := map[[2]float64]bool{}
	marked := map[string]bool{}
	for _, p := range g.Anchors {
		markers[[2]float64{p.Lat, p.Lon}] = true
		if p.Country != nil {
			marked[*p.Country] = true
		}
	}
	for _, c := range g.Cells {
		markers[[2]float64{c.Lat, c.Lon}] = true
		if c.Country != nil {
			marked[*c.Country] = true
		}
	}
	centre := map[string]string{}
	for code, c := range countryTable {
		centre[c.Name] = code
	}
	for _, l := range g.Links {
		if markers[[2]float64{l.From.Lat, l.From.Lon}] {
			continue
		}
		code := centre[l.From.Label]
		if c, ok := countryTable[code]; ok && !marked[code] && c.Lat == l.From.Lat && c.Lon == l.From.Lon {
			continue
		}
		t.Errorf("link from %s at %v,%v starts on no marker", l.From.Label, l.From.Lat, l.From.Lon)
	}
}
