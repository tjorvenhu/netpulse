package geo

import (
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

func TestCountryTable(t *testing.T) {
	list := Countries()
	if len(list) < 240 {
		t.Fatalf("only %d countries", len(list))
	}
	continents := map[string]int{}
	seen := map[string]bool{}
	for _, c := range list {
		if len(c.Code) != 2 || c.Name == "" || seen[c.Code] {
			t.Errorf("bad or duplicate row %q", c.Code)
		}
		seen[c.Code] = true
		if !slices.Contains([]string{"AF", "AN", "AS", "EU", "NA", "OC", "SA"}, c.Continent) {
			t.Errorf("%s: continent %q", c.Code, c.Continent)
		}
		continents[c.Continent]++
		if c.AreaKm2 < 0 || c.Population < 0 || c.InternetPct < 0 || c.InternetPct > 100 {
			t.Errorf("%s: values out of range: %+v", c.Code, c)
		}
		if c.PopulationSource != "worldbank" && c.PopulationSource != "geonames" {
			t.Errorf("%s: population source %q", c.Code, c.PopulationSource)
		}
	}
	if !slices.IsSortedFunc(list, func(a, b Country) int { return cmpString(a.Code, b.Code) }) {
		t.Error("table is not ordered by code")
	}
	for _, continent := range []string{"AF", "AS", "EU", "NA", "OC", "SA"} {
		if continents[continent] < 10 {
			t.Errorf("continent %s has only %d countries", continent, continents[continent])
		}
	}

	de, ok := CountryByCode("de")
	if !ok || de.Name != "Germany" || de.Continent != "EU" || !de.HasInternetPct || de.PopulationSource != "worldbank" {
		t.Fatalf("Germany: %+v", de)
	}
	users, estimated := de.InternetUsers()
	if estimated || math.Abs(users-de.Population*de.InternetPct/100) > 1 {
		t.Errorf("Germany: users %f estimated %v", users, estimated)
	}
	if _, ok := CountryByCode("ZZ"); ok {
		t.Error("ZZ is not a country")
	}
	if ContinentOf("BR") != "SA" || ContinentOf("zz") != "" {
		t.Error("ContinentOf")
	}

	// A country without a published share gets the world share, and says so.
	var missing *Country
	for i := range list {
		if !list[i].HasInternetPct && list[i].Population > 1e6 {
			missing = &list[i]
			break
		}
	}
	if missing == nil {
		t.Skip("every large country has a published share")
	}
	users, estimated = missing.InternetUsers()
	want := missing.Population * WorldInternetPct() / 100
	if !estimated || math.Abs(users-want) > 1 {
		t.Errorf("%s: users %f estimated %v, want %f", missing.Code, users, estimated, want)
	}

	// The world total is the sum of the parts, and the world share is inside
	// the range of the country shares.
	var sum float64
	for _, c := range list {
		u, _ := c.InternetUsers()
		sum += u
	}
	if math.Abs(sum-WorldInternetUsers()) > 1 || WorldInternetUsers() <= 0 {
		t.Errorf("world users %f, sum %f", WorldInternetUsers(), sum)
	}
	if WorldInternetPct() <= 0 || WorldInternetPct() >= 100 {
		t.Errorf("world share %f", WorldInternetPct())
	}
}

func cmpString(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func TestParseCountriesRejectsBrokenData(t *testing.T) {
	header := "code,name,continent,area_km2,population,population_year,population_source,internet_pct,internet_year\n"
	for name, data := range map[string]string{
		"short row":      header + "DE,Germany,EU\n",
		"bad area":       header + "DE,Germany,EU,x,1,2025,worldbank,90,2024\n",
		"bad population": header + "DE,Germany,EU,1,x,2025,worldbank,90,2024\n",
		"bad share":      header + "DE,Germany,EU,1,1,2025,worldbank,x,2024\n",
	} {
		if _, err := parseCountries(data); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	// Hand-computed: 100 people at 50 % and 300 at 90 % give 320 users of
	// 400, a world share of 80 %. The third country has no share and gets
	// 80 % of its 50 people, 40 users.
	table, err := parseCountries("# comment\n" + header +
		"AA,A,EU,10,100,2025,worldbank,50,2024\nBB,B,AS,10,300,2025,worldbank,90,2024\nCC,C,AF,10,50,,geonames,,\n")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(table.worldPct-80) > 1e-9 || math.Abs(table.worldUsers-360) > 1e-9 {
		t.Errorf("world share %f users %f, want 80 and 360", table.worldPct, table.worldUsers)
	}
}

func TestDistanceKm(t *testing.T) {
	quarter := math.Pi * EarthRadiusKm / 2
	cases := []struct {
		name                   string
		lat1, lon1, lat2, lon2 float64
		want                   float64
	}{
		{"same point", 50, 8, 50, 8, 0},
		{"equator to pole", 0, 0, 90, 0, quarter},
		{"half way round the equator", 0, 0, 0, 180, 2 * quarter},
		{"pole to pole", -90, 0, 90, 0, 2 * quarter},
		{"one degree of latitude", 10, 20, 11, 20, quarter / 90},
		{"across the date line", 0, 179.5, 0, -179.5, quarter / 90},
		{"one degree of longitude at 60 degrees north", 60, 0, 60, 1, 55.597},
	}
	for _, tc := range cases {
		got := DistanceKm(tc.lat1, tc.lon1, tc.lat2, tc.lon2)
		if math.Abs(got-tc.want) > 0.01 {
			t.Errorf("%s: %f km, want %f", tc.name, got, tc.want)
		}
	}
}

func TestCellAt(t *testing.T) {
	cases := []struct {
		name          string
		lat, lon      float64
		level         int
		id            string
		lat0, lon0    float64
		height, width float64
	}{
		{"Frankfurt, level 0", 50.11, 8.68, 0, "g0-70-94", 51, 9, 2, 2},
		{"Frankfurt, level 1", 50.11, 8.68, 1, "g1-35-47", 52, 10, 4, 4},
		{"Frankfurt, level 3", 50.11, 8.68, 3, "g3-8-11", 46, 4, 16, 16},
		{"Reykjavik: twice as wide from 60 degrees", 64.15, -21.94, 0, "g0-77-39", 65, -22, 2, 4},
		{"Longyearbyen: four times as wide from 75 degrees", 78.22, 15.65, 0, "g0-84-24", 79, 16, 2, 8},
		{"near the south pole: eight times as wide", -89.9, 0, 0, "g0-0-11", -89, 4, 2, 16},
		{"north pole on the date line", 90, 180, 0, "g0-89-0", 89, -172, 2, 16},
		{"equator at the date line", 0, -180, 0, "g0-45-0", 1, -179, 2, 2},
		{"just south and east of the origin", -0.5, 0.5, 0, "g0-44-90", -1, 1, 2, 2},
		{"last row of the coarsest level is cut at the pole", 88, 10, 3, "g3-11-1", 88, 12, 4, 128},
		{"level above the maximum is clamped", 50.11, 8.68, 9, "g3-8-11", 46, 4, 16, 16},
		{"latitude beyond the pole is clamped", 95, 0, 0, "g0-89-11", 89, 4, 2, 16},
		{"longitude is wrapped", 50.11, 368.68, 0, "g0-70-94", 51, 9, 2, 2},
	}
	for _, tc := range cases {
		c := DefaultGrid.CellAt(tc.lat, tc.lon, tc.level)
		if c.ID != tc.id || c.Lat != tc.lat0 || c.Lon != tc.lon0 || c.HeightDeg != tc.height || c.WidthDeg != tc.width || !c.HasCenter {
			t.Errorf("%s: got %+v, want %s centre (%v, %v) size %v x %v", tc.name, c, tc.id, tc.lat0, tc.lon0, tc.height, tc.width)
		}
	}
	// Hand-computed: level 0, row 70, column 94.
	if c := DefaultGrid.CellAt(50.11, 8.68, 0); c.Num != 70<<14|94 {
		t.Errorf("Num %d", c.Num)
	}
	if c := DefaultGrid.CellAt(50.11, 8.68, 1); c.Num != 1<<28|35<<14|47 {
		t.Errorf("Num %d", c.Num)
	}
	if c := CountryCell("DE"); c.ID != "cc-DE" || c.Level != LevelCountry || c.Num != 15<<28|uint32('D')<<8|uint32('E') || c.HasCenter {
		t.Errorf("country cell %+v", c)
	}

	// Every point is inside its cell, cell numbers are unique per ID, and a
	// grid size below one degree is not accepted (it would be a position,
	// not an area).
	rng := rand.New(rand.NewSource(1))
	nums := map[uint32]string{}
	for i := 0; i < 20000; i++ {
		lat, lon := rng.Float64()*180-90, rng.Float64()*360-180
		level := rng.Intn(MaxLevel + 1)
		c := DefaultGrid.CellAt(lat, lon, level)
		if math.Abs(lat-c.Lat) > c.HeightDeg/2+1e-9 || math.Abs(lon-c.Lon) > c.WidthDeg/2+1e-9 {
			t.Fatalf("(%f, %f) is outside its cell %+v", lat, lon, c)
		}
		if prev, ok := nums[c.Num]; ok && prev != c.ID {
			t.Fatalf("Num %d stands for %s and %s", c.Num, prev, c.ID)
		}
		nums[c.Num] = c.ID
	}
	if c := (Grid{SizeDeg: 0.01}).CellAt(50.11, 8.68, 0); c.HeightDeg != 1 {
		t.Errorf("a grid below one degree: height %v", c.HeightDeg)
	}
}

func TestAnonymize(t *testing.T) {
	at := func(lat, lon float64, country string) Point {
		return Point{Lat: lat, Lon: lon, HasLocation: true, Country: country}
	}
	points := []Point{
		// 0-2: three nodes in one 2° cell around Frankfurt.
		at(50.1, 8.6, "DE"), at(50.9, 9.9, "DE"), at(51.5, 8.1, "DE"),
		// 3-5: Paris has two, Rouen one. Level 0 cells g0-69-91 and g0-69-90
		// hold fewer than three, the 4° cell g1-34-45 holds all three.
		at(48.8, 2.3, "FR"), at(48.9, 2.4, "FR"), at(49.4, 1.1, "FR"),
		// 6-8: three Australian nodes thousands of km apart. No grid cell
		// holds three of them, the country does.
		at(-33.9, 151.2, "AU"), at(-31.9, 115.9, "AU"), at(-12.5, 130.8, "AU"),
		// 9: a single node in Iceland. Not published.
		at(64.1, -21.9, "IS"),
		// 10-12: positions unknown. Two in Japan are not enough, the third
		// one below makes it three.
		{Country: "JP"}, {Country: "JP"}, {},
		// 13: one Japanese node with a position, alone in every grid cell.
		at(35.7, 139.7, "JP"),
		// 14-15: two nodes without a country in one cell. Fewer than three.
		at(10.1, 10.1, ""), at(10.2, 10.2, ""),
	}
	groups, suppressed := DefaultGrid.Anonymize(points, 3)
	got := map[string][]int{}
	for _, g := range groups {
		got[g.Cell.ID] = g.Members
	}
	want := map[string][]int{
		"g0-70-94": {0, 1, 2},
		"g1-34-45": {3, 4, 5},
		"cc-AU":    {6, 7, 8},
		"cc-JP":    {10, 11, 13},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groups %v, want %v", got, want)
	}
	if !slices.Equal(suppressed, []int{9, 12, 14, 15}) {
		t.Errorf("suppressed %v, want [9 12 14 15]", suppressed)
	}
	for _, g := range groups {
		switch g.Cell.ID {
		case "cc-JP":
			// The only member with a position is in Tokyo: level 3 cell
			// centre, hand-computed (row 7: 22..38, column 19: 124..140).
			if !g.Cell.HasCenter || g.Cell.Lat != 30 || g.Cell.Lon != 132 || g.Cell.Country != "JP" {
				t.Errorf("cc-JP centre: %+v", g.Cell)
			}
		case "cc-AU":
			if !g.Cell.HasCenter || g.Cell.Level != LevelCountry {
				t.Errorf("cc-AU: %+v", g.Cell)
			}
		}
	}

	// With k = 2 the Paris pair and the pair without a country are published
	// at level 0, Rouen moves on alone and is suppressed with France's count
	// of one.
	groups, suppressed = DefaultGrid.Anonymize(points, 2)
	got = map[string][]int{}
	for _, g := range groups {
		got[g.Cell.ID] = g.Members
	}
	if !slices.Equal(got["g0-69-91"], []int{3, 4}) || !slices.Equal(got["g0-50-95"], []int{14, 15}) || !slices.Contains(suppressed, 5) {
		t.Errorf("k=2: groups %v suppressed %v", got, suppressed)
	}
	// k below 2 would publish single nodes: it is raised.
	groups, _ = DefaultGrid.Anonymize(points, 0)
	for _, g := range groups {
		if len(g.Members) < 2 {
			t.Errorf("k=0 published a group of %d", len(g.Members))
		}
	}
	if groups, suppressed := DefaultGrid.Anonymize(nil, 3); len(groups) != 0 || len(suppressed) != 0 {
		t.Error("no points, no groups")
	}
}

// The property the public map relies on, for random worlds: no group is
// smaller than k, every point is in exactly one group or suppressed, and the
// result does not depend on anything but the input.
func TestAnonymizeProperties(t *testing.T) {
	countries := []string{"DE", "FR", "US", "BR", "IN", "JP", "ZA", "AU", "IS", ""}
	for seed := int64(1); seed <= 30; seed++ {
		rng := rand.New(rand.NewSource(seed))
		n := 1 + rng.Intn(400)
		k := 2 + rng.Intn(5)
		points := make([]Point, n)
		for i := range points {
			// Clustered positions, so every level of the grid gets used.
			centreLat, centreLon := float64(rng.Intn(9)*20-80), float64(rng.Intn(18)*20-170)
			points[i] = Point{
				Lat: centreLat + rng.NormFloat64()*float64(1+rng.Intn(6)), Lon: centreLon + rng.NormFloat64()*float64(1+rng.Intn(6)),
				HasLocation: rng.Intn(10) > 0, Country: countries[rng.Intn(len(countries))],
			}
		}
		groups, suppressed := DefaultGrid.Anonymize(points, k)
		seen := make([]int, n)
		levels := map[int]bool{}
		for _, g := range groups {
			if len(g.Members) < k {
				t.Fatalf("seed %d: group %s has %d members, k is %d", seed, g.Cell.ID, len(g.Members), k)
			}
			levels[g.Cell.Level] = true
			for _, i := range g.Members {
				seen[i]++
				p := points[i]
				if g.Cell.Level == LevelCountry {
					if p.Country != g.Cell.Country || p.Country == "" {
						t.Fatalf("seed %d: point %d of %q is in %s", seed, i, p.Country, g.Cell.ID)
					}
					continue
				}
				if !p.HasLocation || DefaultGrid.CellAt(p.Lat, p.Lon, g.Cell.Level).ID != g.Cell.ID {
					t.Fatalf("seed %d: point %d is not inside %s", seed, i, g.Cell.ID)
				}
			}
		}
		for _, i := range suppressed {
			seen[i]++
		}
		for i, c := range seen {
			if c != 1 {
				t.Fatalf("seed %d: point %d appears %d times", seed, i, c)
			}
		}
		again, suppressedAgain := DefaultGrid.Anonymize(points, k)
		if !reflect.DeepEqual(groups, again) || !slices.Equal(suppressed, suppressedAgain) {
			t.Fatalf("seed %d: result is not deterministic", seed)
		}
		if n > 300 && len(levels) < 2 {
			t.Errorf("seed %d: only levels %v were used, the test world is too uniform", seed, levels)
		}
	}
}

// The vectors are shared with publicapi.CellIndex: coverage_snapshots.cells
// is written here and read there.
func TestCellIndex(t *testing.T) {
	tests := []struct {
		name     string
		lat, lon float64
		want     uint32
		ok       bool
	}{
		{"origin", 0, 0, 32580, true},
		{"south pole, date line", -90, -180, 0, true},
		{"north pole belongs to the last row", 90, 0, 179*360 + 180, true},
		{"longitude 180 is column 0", 0, 180, 90 * 360, true},
		{"just west of the date line", 0, 179.99, 90*360 + 359, true},
		{"Berlin", 52.52, 13.40, 142*360 + 193, true},
		{"Sydney", -33.87, 151.21, 56*360 + 331, true},
		{"just west of Greenwich", 10, -0.5, 100*360 + 179, true},
		{"latitude out of range", 91, 0, 0, false},
		{"longitude out of range", 0, -181, 0, false},
		{"NaN", math.NaN(), 0, 0, false},
		{"infinity", math.Inf(1), 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := CellIndex(tt.lat, tt.lon)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("CellIndex(%v, %v) = %d, %v; want %d, %v", tt.lat, tt.lon, got, ok, tt.want, tt.ok)
			}
			if !ok {
				return
			}
			lat, lon, ok := CellIndexCenter(got)
			if !ok {
				t.Fatalf("CellIndexCenter(%d) not ok", got)
			}
			if back, _ := CellIndex(lat, lon); back != got {
				t.Fatalf("centre (%v, %v) of cell %d lies in cell %d", lat, lon, got, back)
			}
			if math.Abs(lat-tt.lat) > 0.5 || (math.Abs(lon-tt.lon) > 0.5 && math.Abs(math.Abs(lon-tt.lon)-360) > 0.5) {
				t.Fatalf("centre (%v, %v) is not within half a degree of (%v, %v)", lat, lon, tt.lat, tt.lon)
			}
		})
	}
	if _, _, ok := CellIndexCenter(CellIndexCount); ok {
		t.Fatal("CellIndexCenter accepts an index beyond the grid")
	}
}
