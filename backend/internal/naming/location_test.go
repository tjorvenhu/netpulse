package naming

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/protocol"
)

// place builds a city-level Info the way a database without a radius
// reports it.
func place(country, region, city string) geoip.Info {
	return geoip.Info{Country: country, RegionCode: region, City: city, Confidence: 0.5}
}

func at(info geoip.Info, lat, lon float64) geoip.Info {
	info.HasCoordinates, info.Latitude, info.Longitude = true, lat, lon
	return info
}

func TestTableLoads(t *testing.T) {
	tbl, err := load(citiesData, regionsData)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(tbl.cities); n < 400 {
		t.Errorf("table has %d cities, want at least 400", n)
	}
	t.Logf("%d cities in %d countries, %d names; %d region names", len(tbl.cities), len(tbl.byCountry), len(tbl.byName), len(tbl.regions))
}

func TestTableWellFormed(t *testing.T) {
	codes := map[string]string{}
	for _, c := range Cities() {
		if len(c.Code) != 3 || strings.ToUpper(c.Code) != c.Code || strings.Trim(c.Code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
			t.Errorf("%s (%s): code is not three upper-case letters", c.Code, c.Name)
		}
		if c.Code == UnknownLocation {
			t.Errorf("%s uses the placeholder as its code", c.Name)
		}
		if other, dup := codes[c.Code]; dup {
			t.Errorf("code %s used for %s and %s", c.Code, other, c.Name)
		}
		codes[c.Code] = c.Name
		if !ValidCountry(c.Country) || c.Country == UnknownCountry {
			t.Errorf("%s: country %q", c.Code, c.Country)
		}
		if c.Latitude == 0 && c.Longitude == 0 {
			t.Errorf("%s: no coordinates", c.Code)
		}
		if strings.TrimSpace(c.Name) != c.Name || c.Name == "" {
			t.Errorf("%s: name %q", c.Code, c.Name)
		}
		if !ValidLocationCode(c.Code) {
			t.Errorf("%s is not a valid location code", c.Code)
		}
		got, ok := CityByCode(strings.ToLower(c.Code))
		if !ok || got.Name != c.Name {
			t.Errorf("CityByCode(%s) = %+v, %v", c.Code, got, ok)
		}
	}
	if _, ok := CityByCode("UNK"); ok {
		t.Error("CityByCode(UNK) found something")
	}
}

// TestTableNotAmbiguous checks the property the lookup relies on: within a
// country every name, alias and spelling variant stands for one entry, and no
// two entries sit on the same spot.
func TestTableNotAmbiguous(t *testing.T) {
	cities := Cities()
	names := map[string]string{}
	for _, c := range cities {
		for _, name := range append([]string{c.Name}, c.Aliases...) {
			for _, key := range placeKeys(name) {
				full := c.Country + "/" + key
				if other, dup := names[full]; dup && other != c.Code {
					t.Errorf("%q in %s stands for %s and %s", name, c.Country, other, c.Code)
				}
				names[full] = c.Code
			}
		}
	}
	whole := map[string]string{}
	perCountry := map[string]int{}
	for _, c := range cities {
		perCountry[c.Country]++
		if c.WholeCountry {
			whole[c.Country] = c.Code
		}
	}
	for country, code := range whole {
		if perCountry[country] != 1 {
			t.Errorf("%s is a city state (%s) but has %d entries", country, code, perCountry[country])
		}
	}
	for i, a := range cities {
		for _, b := range cities[i+1:] {
			d := geoip.DistanceKm(a.Latitude, a.Longitude, b.Latitude, b.Longitude)
			limit := 5.0
			if a.Country == b.Country {
				limit = 10
			}
			if d < limit {
				t.Errorf("%s (%s) and %s (%s) are only %.1f km apart", a.Code, a.Name, b.Code, b.Name, d)
			}
		}
	}
}

func TestLoadRejectsBrokenTables(t *testing.T) {
	const good = "FRA;DE;HE;50.11;8.68;Frankfurt am Main;Frankfurt\n"
	tests := map[string]string{
		"duplicate code":         good + "FRA;DE;BE;52.52;13.40;Berlin;\n",
		"duplicate name":         good + "FFM;DE;BB;52.34;14.55;Frankfurt;\n",
		"alias of another entry": good + "FFM;DE;BB;52.34;14.55;Frankfurt (Oder);\n",
		"umlaut variant":         "MUC;DE;BY;48.14;11.58;München;\nMUN;DE;BY;48.00;11.00;Muenchen;\n",
		"two city states":        "SIN;SG;*;1.35;103.82;Singapore;\nSGP;SG;*;1.30;103.80;Singapur;\n",
		"lower-case code":        "fra;DE;HE;50.11;8.68;Frankfurt;\n",
		"code with digit":        "FR1;DE;HE;50.11;8.68;Frankfurt;\n",
		"four-letter code":       "FRAN;DE;HE;50.11;8.68;Frankfurt;\n",
		"placeholder as code":    "UNK;DE;HE;50.11;8.68;Frankfurt;\n",
		"bad country":            "FRA;D;HE;50.11;8.68;Frankfurt;\n",
		"unknown country":        "FRA;XX;HE;50.11;8.68;Frankfurt;\n",
		"bad region":             "FRA;DE;DE-HE;50.11;8.68;Frankfurt;\n",
		"bad latitude":           "FRA;DE;HE;95;8.68;Frankfurt;\n",
		"bad longitude":          "FRA;DE;HE;50.11;east;Frankfurt;\n",
		"no name":                "FRA;DE;HE;50.11;8.68;;\n",
		"missing field":          "FRA;DE;HE;50.11;8.68;Frankfurt\n",
	}
	for name, data := range tests {
		if _, err := load(data, ""); err == nil {
			t.Errorf("%s: load accepted the table", name)
		}
	}
	regions := map[string]string{
		"two codes for a name": "DE;HE;Hesse;\nDE;HH;Hessen|Hesse\n",
		"bad code":             "DE;DE-HE;Hesse;\n",
		"no code":              "DE;;Hesse;\n",
		"no name":              "DE;HE;;\n",
		"missing field":        "DE;HE;Hesse\n",
	}
	for name, data := range regions {
		if _, err := load(good, data); err == nil {
			t.Errorf("%s: load accepted the region table", name)
		}
	}
	if _, err := load(good+"\n# comment\n\n", "# only a comment\n"); err != nil {
		t.Errorf("comments and blank lines: %v", err)
	}
}

// TestRegionsOfCitiesExist catches typos in the region column: where the
// region table covers a country, every region a city refers to must be in it.
func TestRegionsOfCitiesExist(t *testing.T) {
	rows, err := parseRegions(regionsData)
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]map[string]bool{}
	for _, r := range rows {
		if known[r.Country] == nil {
			known[r.Country] = map[string]bool{}
		}
		if known[r.Country][r.Code] {
			t.Errorf("%s-%s listed twice", r.Country, r.Code)
		}
		known[r.Country][r.Code] = true
		if code, ok := RegionCode(r.Country, r.Name); !ok || code != r.Code {
			t.Errorf("RegionCode(%s, %q) = %q, %v", r.Country, r.Name, code, ok)
		}
	}
	for _, c := range Cities() {
		if c.Region == "" || known[c.Country] == nil {
			continue
		}
		if !known[c.Country][c.Region] {
			t.Errorf("%s (%s): region %s-%s is not in the region table", c.Code, c.Name, c.Country, c.Region)
		}
	}
	for country, want := range map[string]int{"DE": 16, "AT": 9, "CH": 26, "NL": 12, "US": 51, "CA": 13, "MX": 32, "BR": 27, "AU": 8, "JP": 47, "IT": 20, "ES": 19, "GB": 4, "BE": 3, "FR": 13, "CN": 31, "KR": 17, "IN": 36, "ZA": 9, "SE": 21, "PL": 16} {
		if got := len(known[country]); got != want {
			t.Errorf("%s has %d regions in the table, want %d", country, got, want)
		}
	}
}

// TestEveryCityResolves is the table checked against itself: every entry is
// found by its name, by every alias, by name plus its own coordinates and by
// its coordinates alone.
func TestEveryCityResolves(t *testing.T) {
	for _, c := range Cities() {
		for _, name := range append([]string{c.Name}, c.Aliases...) {
			for _, variant := range []string{name, strings.ToUpper(name), strings.ToLower(name), "  " + name + " ", umlauts.Replace(name)} {
				if got := LocationCode(place(c.Country, "", variant)); got != c.Code {
					t.Errorf("%s: LocationCode(%q) = %s", c.Code, variant, got)
				}
			}
			if got := LocationCode(at(place(c.Country, c.Region, name), c.Latitude, c.Longitude)); got != c.Code {
				t.Errorf("%s: with coordinates, LocationCode(%q) = %s", c.Code, name, got)
			}
		}
		if got := LocationCode(place(strings.ToLower(c.Country), c.Region, c.Name)); got != c.Code {
			t.Errorf("%s: lower-case country gives %s", c.Code, got)
		}
		nameless := at(geoip.Info{Country: c.Country, Confidence: 0.8}, c.Latitude, c.Longitude)
		if got := LocationCode(nameless); got != c.Code {
			t.Errorf("%s: by coordinates alone = %s", c.Code, got)
		}
	}
}

func TestLocationCodeEveryContinent(t *testing.T) {
	tests := []struct {
		continent, country, city, want string
	}{
		{"EU", "DE", "Frankfurt am Main", "FRA"},
		{"EU", "DE", "Berlin", "BER"},
		{"EU", "GB", "London", "LON"},
		{"EU", "FR", "Paris", "PAR"},
		{"EU", "NL", "Amsterdam", "AMS"},
		{"EU", "SE", "Stockholm", "STO"},
		{"EU", "PL", "Warsaw", "WAW"},
		{"EU", "ES", "Madrid", "MAD"},
		{"EU", "IT", "Milan", "MIL"},
		{"EU", "UA", "Kyiv", "IEV"},
		{"EU", "IS", "Reykjavik", "REK"},
		{"NA", "US", "New York", "NYC"},
		{"NA", "US", "Ashburn", "IAD"},
		{"NA", "US", "Los Angeles", "LAX"},
		{"NA", "US", "Chicago", "CHI"},
		{"NA", "US", "Honolulu", "HNL"},
		{"NA", "CA", "Toronto", "YTO"},
		{"NA", "CA", "Montréal", "YMQ"},
		{"NA", "MX", "Mexico City", "MEX"},
		{"NA", "PA", "Panama City", "PTY"},
		{"NA", "JM", "Kingston", "KIN"},
		{"SA", "BR", "São Paulo", "SAO"},
		{"SA", "BR", "Rio de Janeiro", "RIO"},
		{"SA", "AR", "Buenos Aires", "BUE"},
		{"SA", "CL", "Santiago", "SCL"},
		{"SA", "CO", "Bogotá", "BOG"},
		{"SA", "PE", "Lima", "LIM"},
		{"AS", "JP", "Tokyo", "TYO"},
		{"AS", "SG", "Singapore", "SIN"},
		{"AS", "HK", "Hong Kong", "HKG"},
		{"AS", "IN", "Mumbai", "BOM"},
		{"AS", "KR", "Seoul", "SEL"},
		{"AS", "CN", "Shanghai", "SHA"},
		{"AS", "AE", "Dubai", "DXB"},
		{"AS", "IL", "Tel Aviv", "TLV"},
		{"AS", "ID", "Jakarta", "JKT"},
		{"AS", "KZ", "Almaty", "ALA"},
		{"AF", "ZA", "Johannesburg", "JNB"},
		{"AF", "ZA", "Cape Town", "CPT"},
		{"AF", "NG", "Lagos", "LOS"},
		{"AF", "KE", "Nairobi", "NBO"},
		{"AF", "EG", "Cairo", "CAI"},
		{"AF", "MA", "Casablanca", "CAS"},
		{"AF", "SN", "Dakar", "DKR"},
		{"OC", "AU", "Sydney", "SYD"},
		{"OC", "AU", "Perth", "PER"},
		{"OC", "NZ", "Auckland", "AKL"},
		{"OC", "FJ", "Suva", "SUV"},
	}
	seen := map[string]int{}
	for _, tt := range tests {
		info := place(tt.country, "", tt.city)
		info.Continent = tt.continent
		if got := LocationCode(info); got != tt.want {
			t.Errorf("%s %s %q = %s, want %s", tt.continent, tt.country, tt.city, got, tt.want)
		}
		seen[tt.continent]++
	}
	for _, continent := range []string{"AF", "AS", "EU", "NA", "OC", "SA"} {
		if seen[continent] < 4 {
			t.Errorf("only %d sample cities for %s", seen[continent], continent)
		}
	}
	// Antarctica has no cities in the table and no subdivisions.
	if got := LocationCode(geoip.Info{Country: "AQ", Continent: "AN", Confidence: 0.8}); got != "UNK" {
		t.Errorf("Antarctica = %s", got)
	}
}

func TestLocationCodeSpellings(t *testing.T) {
	tests := []struct{ country, city, want string }{
		{"DE", "München", "MUC"},
		{"DE", "Muenchen", "MUC"},
		{"DE", "Munchen", "MUC"},
		{"DE", "Munich", "MUC"},
		{"DE", "MÜNCHEN", "MUC"},
		{"DE", "Köln", "CGN"},
		{"DE", "Koeln", "CGN"},
		{"DE", "Cologne", "CGN"},
		{"DE", "Frankfurt", "FRA"},
		{"DE", "Frankfurt am Main", "FRA"},
		{"DE", "Frankfurt a.M.", "FRA"},
		{"DE", "Frankfurt/Main", "FRA"},
		{"DE", "Düsseldorf", "DUS"},
		{"DE", "Duesseldorf", "DUS"},
		{"DE", "Nürnberg", "NUE"},
		{"AT", "Wien", "VIE"},
		{"CH", "Zürich", "ZRH"},
		{"CH", "Zuerich", "ZRH"},
		{"CH", "Genève", "GVA"},
		{"NL", "Amsterdam (Amsterdam-Centrum)", "AMS"}, // DB-IP appends the district
		{"NL", "Den Haag", "HAG"},
		{"NL", "'s-Gravenhage", "HAG"},
		{"DK", "København", "CPH"},
		{"SE", "Göteborg", "GOT"},
		{"PL", "Kraków", "KRK"},
		{"PL", "Krakow", "KRK"},
		{"PL", "Łódź", "LCJ"},
		{"CZ", "Praha", "PRG"},
		{"RO", "București", "BUH"},
		{"TR", "İstanbul", "IST"},
		{"RU", "St. Petersburg", "LED"},
		{"RU", "Saint Petersburg", "LED"},
		{"RU", "Moskva", "MOW"},
		{"UA", "Kiev", "IEV"},
		{"US", "New York City", "NYC"},
		{"US", "Washington D.C.", "WAS"},
		{"US", "Washington, D.C.", "WAS"},
		{"US", "St. Louis", "STL"},
		{"US", "Saint Louis", "STL"},
		{"CA", "Montreal", "YMQ"},
		{"CA", "Québec", "YQB"},
		{"MX", "Ciudad de México", "MEX"},
		{"BR", "Sao Paulo", "SAO"},
		{"BR", "Brasilia", "BSB"},
		{"CO", "Bogota", "BOG"},
		{"JP", "Tōkyō", "TYO"},
		{"JP", "Osaka", "OSA"},
		{"CN", "Peking", "BJS"},
		{"CN", "Xi'an", "XIY"},
		{"CN", "Xian", "XIY"},
		{"VN", "Saigon", "SGN"},
		{"VN", "Ho Chi Minh City", "SGN"},
		{"IN", "Bombay", "BOM"},
		{"IN", "Bangalore", "BLR"},
		{"IN", "New Delhi", "DEL"},
		{"MM", "Rangoon", "RGN"},
		{"IL", "Tel Aviv-Yafo", "TLV"},
		{"ZA", "Kapstadt", "CPT"},
		{"ZA", "Port Elizabeth", "PLZ"},
		{"TD", "N'Djamena", "NDJ"},
		{"TD", "NDjamena", "NDJ"},
	}
	for _, tt := range tests {
		if got := LocationCode(place(tt.country, "", tt.city)); got != tt.want {
			t.Errorf("%s %q = %s, want %s", tt.country, tt.city, got, tt.want)
		}
	}
	// A name belongs to its country: Munich is not in Austria, and London,
	// Ontario is not in the table.
	for _, tt := range []struct{ country, region, city, want string }{
		{"AT", "", "München", "UNK"},
		{"CA", "ON", "London", "ON"},
		{"US", "KY", "London", "KY"},
		{"ES", "AN", "Córdoba", "AN"},
	} {
		if got := LocationCode(place(tt.country, tt.region, tt.city)); got != tt.want {
			t.Errorf("%s-%s %q = %s, want %s", tt.country, tt.region, tt.city, got, tt.want)
		}
	}
}

func TestLocationCodeSameNameOtherPlace(t *testing.T) {
	tests := []struct {
		name string
		info geoip.Info
		want string
	}{
		{"Portland, Oregon with coordinates", at(place("US", "OR", "Portland"), 45.52, -122.68), "PDX"},
		{"Portland, Maine with coordinates", at(place("US", "ME", "Portland"), 43.66, -70.26), "ME"},
		{"Portland, Maine without coordinates", place("US", "ME", "Portland"), "ME"},
		{"Portland, Maine by region name", geoip.Info{Country: "US", RegionName: "Maine", City: "Portland", Confidence: 0.5}, "ME"},
		{"Portland without anything else", place("US", "", "Portland"), "PDX"},
		{"Birmingham, England", place("GB", "ENG", "Birmingham"), "BHX"},
		{"Birmingham, Alabama", place("US", "AL", "Birmingham"), "BHM"},
		{"Richmond, Texas", at(place("US", "TX", "Richmond"), 29.58, -95.76), "TX"},
		{"Richmond, Virginia", at(place("US", "VA", "Richmond"), 37.54, -77.44), "RIC"},
		{"Suzhou, Anhui", place("CN", "AH", "Suzhou"), "AH"},
		{"Suzhou, Jiangsu", place("CN", "JS", "Suzhou"), "SZV"},
		// The coordinates decide even if the database names a different
		// subdivision, and a suburb's coordinates stay within the city.
		{"Frankfurt, coordinates 15 km off", at(place("DE", "HE", "Frankfurt am Main"), 50.05, 8.50), "FRA"},
		{"Frankfurt (Oder) by coordinates", at(place("DE", "BB", "Frankfurt"), 52.34, 14.55), "BB"},
		{"Frankfurt (Oder) by region", place("DE", "BB", "Frankfurt"), "BB"},
	}
	for _, tt := range tests {
		res := Locate(tt.info, Options{})
		if res.Code != tt.want {
			t.Errorf("%s: %s (%s), want %s", tt.name, res.Code, res.Reason, tt.want)
		}
	}
}

func TestLocationCodeByCoordinates(t *testing.T) {
	nameless := func(country, region string, lat, lon float64, radius int) geoip.Info {
		return geoip.Info{
			Country: country, RegionCode: region, Confidence: 0.6,
			HasCoordinates: true, Latitude: lat, Longitude: lon, AccuracyKm: radius,
		}
	}
	tests := []struct {
		name string
		info geoip.Info
		want string
	}{
		{"8 km from Frankfurt, radius 10", nameless("DE", "HE", 50.14, 8.57, 10), "FRA"},
		{"8 km from Frankfurt, radius unknown", nameless("DE", "HE", 50.14, 8.57, 0), "FRA"},
		{"8 km from Frankfurt, radius 20", nameless("DE", "HE", 50.14, 8.57, 20), "FRA"},
		{"8 km from Frankfurt, radius 50", nameless("DE", "HE", 50.14, 8.57, 50), "HE"},
		{"8 km from Frankfurt, radius 200", nameless("DE", "HE", 50.14, 8.57, 200), "HE"},
		{"40 km from Frankfurt", nameless("DE", "HE", 50.00, 8.15, 5), "HE"},
		{"centre of Germany, radius 200", nameless("DE", "", 51.30, 9.49, 200), "UNK"},
		// The centre a database reports for the Netherlands as a whole lies
		// in Amsterdam. Its radius keeps it from becoming a city.
		{"centre of the Netherlands, radius 100", nameless("NL", "", 52.38, 4.90, 100), "UNK"},
		{"Amsterdam, radius 5", nameless("NL", "", 52.38, 4.90, 5), "AMS"},
		// Coordinates in another country do not match across the border.
		{"Kehl, across the Rhine from Strasbourg", nameless("DE", "BW", 48.57, 7.81, 5), "BW"},
		{"Strasbourg", nameless("FR", "GES", 48.58, 7.75, 5), "SXB"},
		// Between two cities the nearer one wins.
		{"between Düsseldorf and Cologne, nearer Düsseldorf", nameless("DE", "NW", 51.15, 6.83, 5), "DUS"},
		{"between Düsseldorf and Cologne, nearer Cologne", nameless("DE", "NW", 51.02, 6.93, 5), "CGN"},
		{"no coordinates", geoip.Info{Country: "DE", RegionCode: "HE", Confidence: 0.6}, "HE"},
	}
	for _, tt := range tests {
		res := Locate(tt.info, Options{})
		if res.Code != tt.want {
			t.Errorf("%s: %s (%s), want %s", tt.name, res.Code, res.Reason, tt.want)
		}
	}
}

// TestLocationCodeSuburbs covers places that have a name the table does not
// know: within 25 km of a city of the table they belong to its metropolitan
// area. The names and coordinates are the ones DB-IP Lite reports.
func TestLocationCodeSuburbs(t *testing.T) {
	radius := func(info geoip.Info, km int) geoip.Info {
		info.AccuracyKm = km
		return info
	}
	tests := []struct {
		name string
		info geoip.Info
		want string
	}{
		{"Eschborn, 8 km from Frankfurt", at(place("DE", "HE", "Eschborn"), 50.14, 8.57), "FRA"},
		{"Eschborn, radius 20", radius(at(place("DE", "HE", "Eschborn"), 50.14, 8.57), 20), "FRA"},
		{"Eschborn, radius 50", radius(at(place("DE", "HE", "Eschborn"), 50.14, 8.57), 50), "HE"},
		{"Eschborn without coordinates", place("DE", "HE", "Eschborn"), "HE"},
		{"Darmstadt, 27 km from Frankfurt", at(place("DE", "HE", "Darmstadt"), 49.87, 8.65), "HE"},
		{"Mainz, 32 km from Frankfurt, another state", at(place("DE", "RP", "Mainz"), 50.00, 8.27), "RP"},
		{"Evere, Brussels", at(geoip.Info{Country: "BE", RegionName: "Brussels Capital", City: "Evere", Confidence: 0.5}, 50.87, 4.40), "BRU"},
		{"Chiyoda City, Tokyo", at(geoip.Info{Country: "JP", RegionName: "Tokyo", City: "Chiyoda City", Confidence: 0.5}, 35.69, 139.75), "TYO"},
		{"Newark, New Jersey", at(geoip.Info{Country: "US", RegionName: "New Jersey", City: "Newark", Confidence: 0.5}, 40.74, -74.17), "NYC"},
		{"Santa Clara, next to San Jose", at(place("US", "CA", "Santa Clara"), 37.35, -121.96), "SJC"},
		{"Fornebu, Oslo", at(geoip.Info{Country: "NO", City: "Fornebu", Confidence: 0.5}, 59.90, 10.63), "OSL"},
		// A city of the table's name somewhere else, but next to another
		// city of the table.
		{"Richmond, California, 20 km from San Francisco", at(place("US", "CA", "Richmond"), 37.94, -122.35), "SFO"},
		// A doubtful city stays a subdivision, suburb or not.
		{"Eschborn in a mobile network", func() geoip.Info {
			info := at(place("DE", "HE", "Eschborn"), 50.14, 8.57)
			info.Confidence = 0.25
			return info
		}(), "HE"},
		// The border holds for suburbs too.
		{"Kehl, 5 km from Strasbourg", at(place("DE", "BW", "Kehl"), 48.57, 7.81), "BW"},
	}
	for _, tt := range tests {
		res := Locate(tt.info, Options{})
		if res.Code != tt.want {
			t.Errorf("%s: %s (%s), want %s", tt.name, res.Code, res.Reason, tt.want)
		}
	}
}

func TestLocationCodeConfidence(t *testing.T) {
	frankfurt := func(conf float64) geoip.Info {
		info := at(place("DE", "HE", "Frankfurt am Main"), 50.11, 8.68)
		info.Confidence = conf
		return info
	}
	tests := []struct {
		conf float64
		want string
		lvl  Level
	}{
		{0.95, "FRA", LevelMetro},
		{0.50, "FRA", LevelMetro},   // one database, no radius
		{0.45, "FRA", LevelMetro},   // radius up to 100 km
		{0.40, "FRA", LevelMetro},   // the threshold itself
		{0.39, "HE", LevelRegion},   //
		{0.35, "HE", LevelRegion},   // radius up to 250 km
		{0.30, "HE", LevelRegion},   // carrier-grade NAT, or databases disagree on the country
		{0.25, "HE", LevelRegion},   // mobile network
		{0.20, "HE", LevelRegion},   // the threshold itself
		{0.19, "UNK", LevelUnknown}, //
		{0.10, "UNK", LevelUnknown}, // anycast
		{0.05, "UNK", LevelUnknown},
		{0, "UNK", LevelUnknown}, // nothing known
	}
	for _, tt := range tests {
		res := Locate(frankfurt(tt.conf), Options{})
		if res.Code != tt.want || res.Level != tt.lvl {
			t.Errorf("confidence %.2f: %s/%s (%s), want %s/%s", tt.conf, res.Code, res.Level, res.Reason, tt.want, tt.lvl)
		}
		if (res.City != nil) != (tt.lvl == LevelMetro) {
			t.Errorf("confidence %.2f: City = %+v at level %s", tt.conf, res.City, res.Level)
		}
	}

	// Without a subdivision a doubtful city ends as UNK, not as the city.
	noRegion := frankfurt(0.25)
	noRegion.RegionCode = ""
	if got := LocationCode(noRegion); got != "UNK" {
		t.Errorf("doubtful city without subdivision = %s", got)
	}
	// Other thresholds.
	if got := LocationCodeWith(frankfurt(0.25), Options{MinCityConfidence: 0.2}); got != "FRA" {
		t.Errorf("city threshold 0.2 = %s", got)
	}
	if got := LocationCodeWith(frankfurt(0.6), Options{MinCityConfidence: 0.7}); got != "HE" {
		t.Errorf("city threshold 0.7 = %s", got)
	}
	if got := LocationCodeWith(frankfurt(0.6), Options{MinCityConfidence: 0.7, MinRegionConfidence: 0.65}); got != "UNK" {
		t.Errorf("region threshold 0.65 = %s", got)
	}
	// An Info written by hand without a confidence needs negative thresholds.
	if got := LocationCodeWith(frankfurt(0), Options{MinCityConfidence: -1, MinRegionConfidence: -1}); got != "FRA" {
		t.Errorf("without thresholds = %s", got)
	}
	if got := LocationCodeWith(frankfurt(0), Options{MinRegionConfidence: -1}); got != "HE" {
		t.Errorf("without region threshold = %s", got)
	}
}

func TestLocationCodeCityStates(t *testing.T) {
	tests := []struct {
		info geoip.Info
		want string
	}{
		{geoip.Info{Country: "SG", Confidence: 0.8}, "SIN"},
		{geoip.Info{Country: "SG", City: "Singapore", Confidence: 0.5}, "SIN"},
		{geoip.Info{Country: "SG", City: "Jurong West", RegionName: "South West", Confidence: 0.5}, "SIN"},
		{geoip.Info{Country: "SG", City: "Singapore", Confidence: 0.25}, "SIN"}, // mobile: still Singapore
		{geoip.Info{Country: "SG", City: "Singapore", Confidence: 0.10}, "UNK"}, // anycast
		{geoip.Info{Country: "HK", City: "Central", Confidence: 0.5}, "HKG"},
		{geoip.Info{Country: "MO", Confidence: 0.8}, "MFM"},
		{geoip.Info{Country: "MT", City: "Sliema", Confidence: 0.5}, "MLA"},
		{geoip.Info{Country: "BH", Confidence: 0.8}, "BAH"},
		{geoip.Info{Country: "GU", City: "Dededo", Confidence: 0.5}, "GUM"},
	}
	for _, tt := range tests {
		if got := LocationCode(tt.info); got != tt.want {
			t.Errorf("%+v = %s, want %s", tt.info, got, tt.want)
		}
	}
}

func TestSubdivisionCode(t *testing.T) {
	tests := []struct{ country, region, want string }{
		{"DE", "HE", "HE"},
		{"DE", "he", "HE"},
		{"DE", "DE-BY", "BY"},
		{"de", "de-by", "BY"},
		{"DE", " NW ", "NW"},
		{"US", "CA", "CA"},
		{"GB", "ENG", "ENG"},
		{"AU", "NSW", "NSW"},
		{"FR", "IDF", "IDF"},
		{"FR", "20R", "20R"}, // Corsica: a digit, but also a letter
		{"AT", "9", "R9"},
		{"AT", "AT-9", "R9"},
		{"JP", "13", "R13"},
		{"JP", "01", "R01"},
		{"IT", "62", "R62"},
		{"PL", "14", "R14"},
		{"KR", "11", "R11"},
		{"IE", "D", "RD"},
		{"AR", "C", "RC"},
		{"SI", "061", "R061"},
		// A code that is also a metro code of the same country.
		{"MX", "MEX", "RMEX"},
		{"BE", "BRU", "RBRU"},
		{"RU", "MOW", "RMOW"},
		{"PE", "LIM", "RLIM"},
		{"MX", "JAL", "JAL"},
		{"MX", "GUA", "GUA"}, // GUA is Guatemala City, in another country
		{"US", "SIN", "SIN"}, // not a US subdivision, but no clash either
		// Nothing usable.
		{"DE", "", ""},
		{"DE", "-", ""},
		{"DE", "UNK", ""},
		{"DE", "HESSE", ""},
		{"DE", "1234", ""},
		{"", "", ""},
	}
	for _, tt := range tests {
		got := SubdivisionCode(tt.country, tt.region)
		if got != tt.want {
			t.Errorf("SubdivisionCode(%q, %q) = %q, want %q", tt.country, tt.region, got, tt.want)
		}
		if got != "" && !ValidLocationCode(got) {
			t.Errorf("SubdivisionCode(%q, %q) = %q is not a valid location code", tt.country, tt.region, got)
		}
	}
}

// TestSubdivisionCodesStayApart checks, for every country of the region
// table, that subdivision codes are distinct from each other and from the
// metro codes of the country, and pins down which codes needed the prefix.
func TestSubdivisionCodesStayApart(t *testing.T) {
	rows, err := parseRegions(regionsData)
	if err != nil {
		t.Fatal(err)
	}
	metros := map[string]map[string]bool{}
	for _, c := range Cities() {
		if metros[c.Country] == nil {
			metros[c.Country] = map[string]bool{}
		}
		metros[c.Country][c.Code] = true
	}
	var prefixed []string
	used := map[string]string{}
	for _, r := range rows {
		code := SubdivisionCode(r.Country, r.Code)
		if code == "" {
			t.Errorf("%s-%s (%s) has no location code", r.Country, r.Code, r.Name)
			continue
		}
		if metros[r.Country][code] {
			t.Errorf("%s-%s: location code %s is also a metro code of the country", r.Country, r.Code, code)
		}
		key := r.Country + "-" + code
		if other, dup := used[key]; dup {
			t.Errorf("%s stands for %s and %s", key, other, r.Name)
		}
		used[key] = r.Name
		if metros[r.Country][r.Code] {
			prefixed = append(prefixed, r.Country+"-"+r.Code)
		}
	}
	sort.Strings(prefixed)
	if got, want := strings.Join(prefixed, " "), "BE-BRU MX-MEX"; got != want {
		t.Errorf("subdivision codes that are also metro codes: %q, want %q", got, want)
	}
}

func TestLocationCodeRegionFallback(t *testing.T) {
	tests := []struct {
		name string
		info geoip.Info
		want string
	}{
		{"city not in the table, code", place("DE", "RP", "Koblenz"), "RP"},
		{"city not in the table, name only", geoip.Info{Country: "DE", RegionName: "Rhineland-Palatinate", City: "Koblenz", Confidence: 0.5}, "RP"},
		{"German region name", geoip.Info{Country: "DE", RegionName: "Rheinland-Pfalz", City: "Koblenz", Confidence: 0.5}, "RP"},
		{"umlaut written out", geoip.Info{Country: "DE", RegionName: "Thueringen", City: "Jena", Confidence: 0.5}, "TH"},
		{"umlaut dropped", geoip.Info{Country: "DE", RegionName: "Baden-Wurttemberg", City: "Ulm", Confidence: 0.5}, "BW"},
		{"numeric code by name", geoip.Info{Country: "AT", RegionName: "Tyrol", City: "Kufstein", Confidence: 0.5}, "R7"},
		{"numeric code", place("JP", "22", "Hamamatsu"), "R22"},
		{"region only", geoip.Info{Country: "US", RegionCode: "MT", Confidence: 0.6}, "MT"},
		{"region only, by name", geoip.Info{Country: "US", RegionName: "New York", Confidence: 0.6}, "NY"},
		{"State of México", geoip.Info{Country: "MX", RegionName: "México", City: "Toluca", Confidence: 0.5}, "RMEX"},
		{"Mexico City", geoip.Info{Country: "MX", RegionName: "Mexico City", City: "Mexico City", Confidence: 0.5}, "MEX"},
		{"code wins over name", geoip.Info{Country: "DE", RegionCode: "BY", RegionName: "Hesse", City: "Hof", Confidence: 0.5}, "BY"},
		{"region name the table does not know", geoip.Info{Country: "DE", RegionName: "Franken", City: "Hof", Confidence: 0.5}, "UNK"},
		{"country without region table", geoip.Info{Country: "FI", RegionName: "Lapland", City: "Rovaniemi", Confidence: 0.5}, "UNK"},
		{"single-letter code by name", geoip.Info{Country: "SE", RegionName: "Skåne", City: "Lund", Confidence: 0.5}, "RM"},
		{"database spelling of a region", geoip.Info{Country: "KR", RegionName: "Gyeonggi-do", City: "Suwon", Confidence: 0.5}, "R41"},
		{"country only", geoip.Info{Country: "DE", Confidence: 0.8}, "UNK"},
		{"no country", geoip.Info{City: "Frankfurt am Main", RegionCode: "HE", Confidence: 0.9}, "UNK"},
		{"placeholder country", geoip.Info{Country: "XX", City: "Frankfurt am Main", Confidence: 0.9}, "UNK"},
		{"bad country", geoip.Info{Country: "Germany", City: "Frankfurt am Main", Confidence: 0.9}, "UNK"},
		{"zero value", geoip.Info{}, "UNK"},
	}
	for _, tt := range tests {
		res := Locate(tt.info, Options{})
		if res.Code != tt.want {
			t.Errorf("%s: %s (%s), want %s", tt.name, res.Code, res.Reason, tt.want)
		}
		if res.Reason == "" {
			t.Errorf("%s: no reason", tt.name)
		}
	}
}

// randomInfo builds an Info from a mix of table entries, near misses and
// noise, so that every rule of Locate is exercised.
func randomInfo(rng *rand.Rand, cities []City) geoip.Info {
	c := cities[rng.IntN(len(cities))]
	info := geoip.Info{Confidence: float64(rng.IntN(101)) / 100}
	switch rng.IntN(8) {
	case 0:
		info.Country = ""
	case 1:
		info.Country = string([]byte{byte('A' + rng.IntN(26)), byte('A' + rng.IntN(26))})
	case 2:
		info.Country = strings.ToLower(c.Country)
	default:
		info.Country = c.Country
	}
	names := append([]string{c.Name}, c.Aliases...)
	switch rng.IntN(6) {
	case 0:
	case 1:
		info.City = randomString(rng)
	case 2:
		info.City = strings.ToUpper(names[rng.IntN(len(names))]) + " (district)"
	default:
		info.City = names[rng.IntN(len(names))]
	}
	switch rng.IntN(5) {
	case 0:
	case 1:
		info.RegionCode = randomString(rng)
	case 2:
		info.RegionName = randomString(rng)
	case 3:
		info.RegionCode = fmt.Sprint(rng.IntN(100))
	default:
		info.RegionCode = c.Region
	}
	if rng.IntN(3) > 0 {
		info.HasCoordinates = true
		info.Latitude = c.Latitude + rng.NormFloat64()*0.3
		info.Longitude = c.Longitude + rng.NormFloat64()*0.3
		if rng.IntN(5) == 0 {
			info.Latitude, info.Longitude = rng.Float64()*180-90, rng.Float64()*360-180
		}
		info.Latitude = min(90, max(-90, info.Latitude))
		info.Longitude = min(180, max(-180, info.Longitude))
		info.AccuracyKm = []int{0, 0, 5, 20, 50, 200, 1000}[rng.IntN(7)]
	}
	return info
}

func randomString(rng *rand.Rand) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyzäöüßéñ0123456789 -'.()/;|\x00"
	runes := []rune(alphabet)
	n := rng.IntN(12)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteRune(runes[rng.IntN(len(runes))])
	}
	return b.String()
}

// TestLocationCodeDeterministic is the property test: the code depends on
// nothing but the location fields of the Info. The same Info gives the same
// code again, from any goroutine, whatever the other fields say and however
// the names are cased or padded, and it is always a valid location code.
func TestLocationCodeDeterministic(t *testing.T) {
	cities := Cities()
	rng := rand.New(rand.NewPCG(2026, 12))
	const n = 20000
	infos := make([]geoip.Info, n)
	want := make([]string, n)
	levels := map[Level]int{}
	for i := range infos {
		infos[i] = randomInfo(rng, cities)
		res := Locate(infos[i], Options{})
		want[i] = res.Code
		levels[res.Level]++
		if !ValidLocationCode(res.Code) {
			t.Fatalf("%+v: %q is not a valid location code", infos[i], res.Code)
		}
		switch res.Level {
		case LevelUnknown:
			if res.Code != UnknownLocation || res.City != nil {
				t.Fatalf("%+v: unknown level with %+v", infos[i], res)
			}
		case LevelMetro:
			if res.City == nil || res.City.Code != res.Code || len(res.Code) != 3 ||
				res.City.Country != strings.ToUpper(infos[i].Country) {
				t.Fatalf("%+v: metro level with %+v", infos[i], res)
			}
		case LevelRegion:
			if res.Code == UnknownLocation || res.City != nil {
				t.Fatalf("%+v: region level with %+v", infos[i], res)
			}
			if c, ok := CityByCode(res.Code); ok && c.Country == strings.ToUpper(infos[i].Country) {
				t.Fatalf("%+v: region code %s is the metro code of %s", infos[i], res.Code, c.Name)
			}
		}
		if res.Code == UnknownLocation && res.Level != LevelUnknown {
			t.Fatalf("%+v: UNK at level %s", infos[i], res.Level)
		}
	}
	for _, level := range []Level{LevelUnknown, LevelRegion, LevelMetro} {
		if levels[level] < n/20 {
			t.Errorf("the generator reached level %s only %d times", level, levels[level])
		}
	}

	// Again, and with every field that must not matter changed.
	for i, info := range infos {
		if got := LocationCode(info); got != want[i] {
			t.Fatalf("%+v: %s, then %s", info, want[i], got)
		}
		noise := info
		noise.IP = netip.AddrFrom4([4]byte{byte(i), byte(i >> 8), 3, 4})
		noise.Continent, noise.Timezone, noise.Source = "EU", "Europe/Berlin", "dbip"
		noise.ASN, noise.ASName, noise.ISP = uint32(i), "Example", "Example"
		noise.Prefix = netip.MustParsePrefix("192.0.2.0/24")
		noise.Hosting, noise.Anycast = i%2 == 0, i%3 == 0
		noise.NetworkType, noise.NetworkTypeSource = protocol.NetDatacenter, "peeringdb"
		noise.Sources = []string{"dbip", "maxmind"}
		if got := LocationCode(noise); got != want[i] {
			t.Fatalf("%+v: %s, with unrelated fields changed %s", info, want[i], got)
		}
		spelled := info
		spelled.Country = " " + strings.ToLower(info.Country) + " "
		spelled.City = "  " + strings.ToUpper(info.City)
		spelled.RegionCode = strings.ToLower(info.RegionCode) + " "
		spelled.RegionName = strings.ToUpper(info.RegionName)
		if got := LocationCode(spelled); got != want[i] {
			t.Fatalf("%+v: %s, in another case %s", info, want[i], got)
		}
	}

	// From many goroutines at once.
	var wg sync.WaitGroup
	errs := make(chan string, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := g; i < n; i += 8 {
				if got := LocationCode(infos[i]); got != want[i] {
					errs <- fmt.Sprintf("%+v: %s, concurrently %s", infos[i], want[i], got)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}

	// A second table built from the same files gives the same answers: the
	// result does not depend on map order while loading.
	again, err := load(citiesData, regionsData)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.byName) != len(tables.byName) || len(again.regions) != len(tables.regions) {
		t.Fatal("a second load built different tables")
	}
	for key, i := range tables.byName {
		if j, ok := again.byName[key]; !ok || again.cities[j].Code != tables.cities[i].Code {
			t.Fatalf("name %q resolves differently after a second load", key)
		}
	}
}

func TestResultIsACopy(t *testing.T) {
	res := Locate(place("CH", "", "Geneva"), Options{})
	if res.City == nil || len(res.City.Aliases) == 0 {
		t.Fatalf("result = %+v", res)
	}
	res.City.Code, res.City.Aliases[0] = "ZZZ", "changed"
	all := Cities()
	all[0].Code = "ZZZ"
	if got := LocationCode(place("CH", "", "Genève")); got != "GVA" {
		t.Errorf("after changing returned values: %s", got)
	}
	if c, ok := CityByCode("GVA"); !ok || c.Aliases[0] == "changed" {
		t.Errorf("table was changed through a returned value: %+v", c)
	}
}
