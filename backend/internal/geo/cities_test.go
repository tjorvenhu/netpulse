package geo

import (
	"strings"
	"testing"
)

func TestCitiesLoad(t *testing.T) {
	ix := loadCities()
	if len(ix.list) < 60000 {
		t.Fatalf("%d cities, want the GeoNames cities5000 list", len(ix.list))
	}
	for _, c := range ix.list {
		if len(c.Country) != 2 || c.Name == "" || c.ASCIIName == "" ||
			c.Latitude < -90 || c.Latitude > 90 || c.Longitude < -180 || c.Longitude > 180 || c.Population < 0 {
			t.Fatalf("bad row: %+v", c)
		}
	}
}

func TestFold(t *testing.T) {
	for in, want := range map[string]string{
		"Köln":             "koln",
		"  São   Paulo ":   "sao paulo",
		"Łódź":             "lodz",
		"Straße":           "strasse",
		"ÉCOLE":            "ecole",
		"Ho Chi Minh Ciţy": "ho chi minh city",
		"Hà Nội":           "ha noi",
		"東京":               "東京",
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCityByID(t *testing.T) {
	c, ok := CityByID(2867714)
	if !ok || c.Name != "Munich" || c.Country != "DE" || c.Admin1 != "Bavaria" {
		t.Fatalf("2867714 = %+v, %v", c, ok)
	}
	if c.Latitude != 48.1374 || c.Longitude != 11.5755 {
		t.Errorf("Munich at %v, %v", c.Latitude, c.Longitude)
	}
	if _, ok := CityByID(1); ok {
		t.Error("id 1 found")
	}
}

func TestSearchCities(t *testing.T) {
	cases := []struct {
		name, country, q string
		limit            int
		first            string // name and country of the first hit
		all              func(City) bool
		n                int // expected count, -1: not checked
	}{
		{"exact before prefix", "DE", "Berlin", 0, "Berlin DE", nil, -1},
		{"accent insensitive", "DE", "munchen", 0, "Munich DE", nil, -1},
		{"German alternate name", "", "München", 0, "Munich DE", nil, -1},
		{"umlaut in the query", "DE", "Köln", 0, "Köln DE", nil, -1},
		{"case insensitive", "AT", "VIENNA", 0, "Vienna AT", nil, -1},
		{"country filter", "US", "vienna", 0, "Vienna US", func(c City) bool { return c.Country == "US" }, -1},
		{"lower-case country", "fr", "gravelines", 0, "Gravelines FR", nil, 1},
		{"population decides without country", "", "Paris", 0, "Paris FR", nil, -1},
		{"substring", "DE", "furt am main", 0, "Frankfurt am Main DE", nil, -1},
		{"empty query lists the largest", "JP", "", 3, "Tokyo JP", func(c City) bool { return c.Country == "JP" }, 3},
		{"default limit", "", "a", 0, "", nil, CityLimitDefault},
		{"limit capped", "", "a", 500, "", nil, CityLimitMax},
		{"unknown country", "ZZ", "a", 0, "", nil, 0},
		{"no match", "", "qqqxqqq", 0, "", nil, 0},
	}
	for _, c := range cases {
		got := SearchCities(c.country, c.q, c.limit)
		if c.n >= 0 && len(got) != c.n {
			t.Errorf("%s: %d hits, want %d", c.name, len(got), c.n)
		}
		if c.first != "" {
			if len(got) == 0 {
				t.Errorf("%s: no hit", c.name)
				continue
			}
			if first := got[0].Name + " " + got[0].Country; first != c.first {
				t.Errorf("%s: first hit %q, want %q", c.name, first, c.first)
			}
		}
		for _, x := range got {
			if c.all != nil && !c.all(x) {
				t.Errorf("%s: unexpected hit %+v", c.name, x)
			}
		}
	}
}

func TestSearchCitiesOrder(t *testing.T) {
	got := SearchCities("DE", "frank", 50)
	if len(got) < 2 {
		t.Fatalf("%d hits", len(got))
	}
	rank := func(c City) int {
		q := "frank"
		r := 2
		for _, k := range append([]string{c.Name, c.ASCIIName}, c.AltNames...) {
			k = Fold(k)
			if k == q {
				return 0
			}
			if strings.HasPrefix(k, q) {
				r = 1
			}
		}
		return r
	}
	for i := 1; i < len(got); i++ {
		a, b := got[i-1], got[i]
		if rank(a) > rank(b) || rank(a) == rank(b) && a.Population < b.Population {
			t.Errorf("%s (%d) before %s (%d)", a.Name, a.Population, b.Name, b.Population)
		}
	}
}

func BenchmarkSearchCities(b *testing.B) {
	loadCities()
	for b.Loop() {
		SearchCities("", "san", CityLimitDefault)
	}
}
