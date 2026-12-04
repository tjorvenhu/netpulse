package publicapi

import (
	"math"
	"strconv"
	"testing"
)

var nextOperator int

// at is one community node with an operator of its own.
func at(lat, lon float64, country string) Placement {
	nextOperator++
	return Placement{Lat: lat, Lon: lon, HasPosition: true, Country: country, Community: 1, Operators: []string{"op" + strconv.Itoa(nextOperator)}}
}

// by is one community node of the given operator.
func by(operator string, lat, lon float64, country string) Placement {
	p := at(lat, lon, country)
	p.Operators = []string{operator}
	return p
}

// platform is one node owned by the platform.
func platform(lat, lon float64, country string) Placement {
	return Placement{Lat: lat, Lon: lon, HasPosition: true, Country: country}
}

func TestCellIndexStableAndCentered(t *testing.T) {
	cases := []struct {
		name     string
		lat, lon float64
	}{
		{"frankfurt", 50.1109, 8.6821}, {"sao paulo", -23.5505, -46.6333}, {"equator", 0, 0},
		{"just west of greenwich", 51.5, -0.0001}, {"north pole", 90, 0}, {"south pole", -90, 0},
		{"date line east", 10, 180}, {"date line west", 10, -180}, {"near date line", -16.5, 179.9999},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			idx, ok := CellIndex(c.lat, c.lon)
			if !ok {
				t.Fatalf("CellIndex(%v, %v) not ok", c.lat, c.lon)
			}
			if again, _ := CellIndex(c.lat, c.lon); again != idx {
				t.Fatalf("index not stable: %d then %d", idx, again)
			}
			lat, lon, ok := CellIndexCenter(idx)
			if !ok {
				t.Fatalf("CellIndexCenter(%d) not ok", idx)
			}
			if math.Abs(lat-c.lat) > 0.5+1e-9 {
				t.Errorf("centre latitude %v is outside the cell of %v", lat, c.lat)
			}
			dlon := math.Abs(lon - c.lon)
			if dlon > 180 {
				dlon = 360 - dlon
			}
			if dlon > 0.5+1e-9 {
				t.Errorf("centre longitude %v is outside the cell of %v", lon, c.lon)
			}
			if center, _ := CellIndex(lat, lon); center != idx {
				t.Errorf("the centre maps to cell %d, want %d", center, idx)
			}
			level, clat, clon, ok := CellCenter(fineCellID(c.lat, c.lon))
			if !ok || level != CellLevelFine || clat != lat || clon != lon {
				t.Errorf("CellCenter(%q) = %d %v %v %v, want level 1 at %v %v", fineCellID(c.lat, c.lon), level, clat, clon, ok, lat, lon)
			}
		})
	}
}

func TestCellIndexEdges(t *testing.T) {
	east, _ := CellIndex(10, 180)
	west, _ := CellIndex(10, -180)
	if east != west {
		t.Errorf("180 and -180 are the same meridian: got cells %d and %d", east, west)
	}
	if a, b := fineCellID(89.2, 12.3), fineCellID(90, 12.3); a != b {
		t.Errorf("the pole belongs to the last row: %s vs %s", a, b)
	}
	if a, b := coarseCellID(-90, -180), coarseCellID(-86, -176); a != b {
		t.Errorf("5 degree cell at the south pole: %s vs %s", a, b)
	}
	if a, b := fineCellID(50.99, 8.01), fineCellID(50.01, 8.99); a != b {
		t.Errorf("positions inside one cell must share its id: %s vs %s", a, b)
	}
	if a, b := fineCellID(50.5, 8.5), fineCellID(50.5, 9.5); a == b {
		t.Errorf("neighbouring cells share id %s", a)
	}
	for _, bad := range [][2]float64{{91, 0}, {-90.5, 0}, {0, 181}, {math.NaN(), 0}, {0, math.Inf(1)}} {
		if _, ok := CellIndex(bad[0], bad[1]); ok {
			t.Errorf("CellIndex(%v, %v) accepted a position that is not on Earth", bad[0], bad[1])
		}
	}
	for _, id := range []string{"", "g1-", "g1-64800", "g5-2592", "g5--1", "cc-ZZ", "x", "g1-abc"} {
		if _, _, _, ok := CellCenter(id); ok {
			t.Errorf("CellCenter(%q) accepted an id that is not a cell", id)
		}
	}
	if level, lat, lon, ok := CellCenter(coarseCellID(52.5, 13.4)); !ok || level != CellLevelCoarse || lat != 52.5 || lon != 12.5 {
		t.Errorf("5 degree centre = %d %v %v %v, want 52.5 12.5", level, lat, lon, ok)
	}
	if level, lat, lon, ok := CellCenter("cc-DE"); !ok || level != CellLevelCountry || lat != countryTable["DE"].Lat || lon != countryTable["DE"].Lon {
		t.Errorf("country centre = %d %v %v %v", level, lat, lon, ok)
	}
}

func TestAssignCellsMergeSteps(t *testing.T) {
	nodes := []Placement{
		// Three in one 1 degree cell: published at full grid precision.
		at(50.11, 8.68, "DE"), at(50.12, 8.65, "DE"), at(50.09, 8.70, "DE"),
		// Two cells of one and two nodes inside one 5 degree cell: merged there.
		at(40.71, -74.006, "US"), at(40.73, -73.98, "US"), at(40.74, -73.98, "US"),
		// Three nodes far apart in one country: country centroid.
		at(-23.55, -46.63, "BR"), at(-3.1, -60.0, "BR"), at(-30.0, -51.2, "BR"),
		// Two nodes alone in their 5 degree cell and in their country: no cell.
		at(52.52, 13.41, "NL"), at(52.49, 13.37, "NL"),
		// A single node: no cell, not even its country.
		at(35.67, 139.65, "JP"),
		// No coordinates but a country: counted with the country.
		{Country: "FR", Community: 1, Operators: []string{"fr1"}}, at(48.85, 2.35, "FR"), at(43.3, 5.4, "FR"),
		// Isolated and without a known country: no cell.
		at(10.5, 10.5, ""), {Country: "ZZ", Community: 1, Operators: []string{"zz"}},
	}
	got := AssignCells(nodes, 3, 3)
	want := []string{
		fineCellID(50.5, 8.5), fineCellID(50.5, 8.5), fineCellID(50.5, 8.5),
		coarseCellID(42, -73), coarseCellID(42, -73), coarseCellID(42, -73),
		"cc-BR", "cc-BR", "cc-BR",
		"", "",
		"",
		"cc-FR", "cc-FR", "cc-FR",
		"", "",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("node %d: cell %q, want %q", i, got[i], want[i])
		}
	}
	// NL, JP, the node without a country and ZZ.
	if n := withheldCells(nodes, got); n != 4 {
		t.Errorf("withheld groups = %d, want 4", n)
	}
}

func TestAssignCellsOperators(t *testing.T) {
	tests := []struct {
		name     string
		nodes    []Placement
		minGroup int
		want     []string
	}{
		{"three nodes of one operator are no cell", []Placement{
			by("u1", 50.11, 8.68, "DE"), by("u1", 50.12, 8.65, "DE"), by("u1", 50.09, 8.70, "DE"),
		}, 3, []string{"", "", ""}},
		{"three nodes of two operators are no cell", []Placement{
			by("u1", 50.11, 8.68, "DE"), by("u1", 50.12, 8.65, "DE"), by("u2", 50.09, 8.70, "DE"),
		}, 3, []string{"", "", ""}},
		{"a small operator group merges into a coarser cell", []Placement{
			by("u1", 50.11, 8.68, "DE"), by("u1", 50.12, 8.65, "DE"), by("u2", 50.09, 8.70, "DE"),
			by("u3", 51.4, 8.69, "DE"),
		}, 3, []string{coarseCellID(50.5, 8.5), coarseCellID(50.5, 8.5), coarseCellID(50.5, 8.5), coarseCellID(50.5, 8.5)}},
		{"platform nodes alone need no operators", []Placement{
			platform(50.11, 8.68, "DE"), platform(50.12, 8.65, "DE"), platform(50.09, 8.70, "DE"),
		}, 3, []string{fineCellID(50.5, 8.5), fineCellID(50.5, 8.5), fineCellID(50.5, 8.5)}},
		{"platform nodes do not lift a community node", []Placement{
			platform(50.11, 8.68, "DE"), platform(50.12, 8.65, "DE"), by("u1", 50.09, 8.70, "DE"),
		}, 3, []string{"", "", ""}},
		{"k of two", []Placement{
			by("u1", 50.11, 8.68, "DE"), by("u2", 50.12, 8.65, "DE"),
		}, 2, []string{fineCellID(50.5, 8.5), fineCellID(50.5, 8.5)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AssignCells(tt.nodes, 2, tt.minGroup)
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("node %d: cell %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestAssignCellsHiddenNodes(t *testing.T) {
	hidden := at(50.16, 8.61, "DE")
	hidden.Hidden = true
	// Two visible nodes and a hidden one: the hidden node must not lift the
	// cell, or the country, over the threshold, and it gets no cell itself.
	got := AssignCells([]Placement{at(50.11, 8.68, "DE"), at(50.12, 8.65, "DE"), hidden}, 3, 3)
	for i, id := range got {
		if id != "" {
			t.Errorf("node %d was placed in %q: a hidden node counted towards the threshold", i, id)
		}
	}
}

func TestAssignCellsWeightsAndFloor(t *testing.T) {
	group := at(48.85, 2.35, "FR")
	group.Weight, group.Community, group.Operators = 4, 4, []string{"a", "b", "c", "d"}
	got := AssignCells([]Placement{group, at(35.67, 139.65, "JP")}, 3, 3)
	if got[0] != fineCellID(48.5, 2.5) {
		t.Errorf("a group of four must stay in its 1 degree cell, got %q", got[0])
	}
	if got[1] != "" {
		t.Errorf("single node = %q, want no cell", got[1])
	}
	// A node threshold below 2 would publish single nodes: it is raised.
	if got := AssignCells([]Placement{platform(35.67, 139.65, "JP")}, 1, 3); got[0] != "cc-JP" {
		t.Errorf("threshold 1 published a single node at %q, want the country", got[0])
	}
	if got := AssignCells([]Placement{at(35.67, 139.65, "JP"), at(35.68, 139.69, "JP")}, 0, 2); got[0] != fineCellID(35.5, 139.5) {
		t.Errorf("threshold 0 is raised to 2, got %q", got[0])
	}
	// A group threshold below 2 selects the default of 3.
	if got := AssignCells([]Placement{at(35.67, 139.65, "JP"), at(35.68, 139.69, "JP")}, 2, 1); got[0] != "" {
		t.Errorf("group threshold 1 published two operators at %q", got[0])
	}
}

func TestCountryTable(t *testing.T) {
	if len(countryTable) < 240 {
		t.Fatalf("country table has %d entries", len(countryTable))
	}
	for code, c := range countryTable {
		if len(code) != 2 || c.Name == "" || continentNames[c.Continent] == "" {
			t.Errorf("%s: incomplete entry %+v", code, c)
		}
		if !validPosition(c.Lat, c.Lon) {
			t.Errorf("%s: centre %v, %v is not a position", code, c.Lat, c.Lon)
		}
	}
	if cityPrecision(50.1188) != 50.1 || cityPrecision(-77.4874) != -77.5 {
		t.Errorf("cityPrecision rounds to one decimal")
	}
}
