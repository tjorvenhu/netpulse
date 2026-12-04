package naming

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
)

//go:embed cities.txt
var citiesData string

//go:embed regions.txt
var regionsData string

// City is one row of the table of metropolitan areas.
type City struct {
	Code    string // three upper-case letters, unique in the table
	Country string // ISO 3166-1 alpha-2
	// Region is the ISO 3166-2 subdivision without the country prefix. It is
	// empty where the table does not need it.
	Region    string
	Name      string
	Aliases   []string
	Latitude  float64
	Longitude float64
	// WholeCountry marks city states: every location in the country gets
	// this code.
	WholeCountry bool
}

// Thresholds and distances of LocationCode.
const (
	// DefaultMinCityConfidence is the confidence a city-level result needs to
	// be named after its city. The resolver chain gives a city without a
	// stated radius 0.50 and a city of a mobile network at most 0.25.
	DefaultMinCityConfidence = 0.40
	// DefaultMinRegionConfidence is the confidence below which not even the
	// subdivision is used. Anycast addresses are capped at 0.10.
	DefaultMinRegionConfidence = 0.20

	// sameCityKm is how far the coordinates of a result may be from the
	// centre of the city it names. Further away it is another city of the
	// same name.
	sameCityKm = 100
	// nearbyKm is how close coordinates must be to a city centre to get its
	// code when the result names no city of the table.
	nearbyKm = 25
	// nearbyRadiusKm limits the uncertainty of such coordinates: distance to
	// the centre plus the radius the database states must stay within it.
	nearbyRadiusKm = 50
)

// Options tune LocationCodeWith. The zero value means the defaults.
type Options struct {
	// MinCityConfidence replaces DefaultMinCityConfidence. Negative: a city
	// is used whatever the confidence.
	MinCityConfidence float64
	// MinRegionConfidence replaces DefaultMinRegionConfidence. Negative: no
	// threshold.
	MinRegionConfidence float64
}

func (o Options) thresholds() (city, region float64) {
	city, region = o.MinCityConfidence, o.MinRegionConfidence
	if city == 0 {
		city = DefaultMinCityConfidence
	}
	if region == 0 {
		region = DefaultMinRegionConfidence
	}
	return city, region
}

// Level says what a location code stands for.
type Level int

const (
	LevelUnknown Level = iota // "UNK"
	LevelRegion               // code of the subdivision
	LevelMetro                // code of a metropolitan area from the table
)

func (l Level) String() string {
	switch l {
	case LevelRegion:
		return "region"
	case LevelMetro:
		return "metro"
	}
	return "unknown"
}

// Result is a location code with the way it was found.
type Result struct {
	Code  string
	Level Level
	// City is the table entry for LevelMetro, nil otherwise.
	City *City
	// Reason says in a few words which rule decided. It is meant for logs
	// and for the operator, not for parsing.
	Reason string
}

// LocationCode returns the location component of a node name for info: the
// code of the metropolitan area, else the code of the subdivision, else
// "UNK". The result is always two to four upper-case letters and digits and
// depends on nothing but info and the tables compiled into the binary.
//
// The rules, in order:
//
//  1. No country, or Confidence below 0.20: "UNK".
//  2. The country is a city state of the table (SG, HK, ...): its code.
//  3. The result names a city and Confidence is at least 0.40: the code of
//     that city if the table lists it under this name in this country. A
//     result with coordinates more than 100 km from the city centre, or
//     without coordinates but in another subdivision, is a different city of
//     the same name and does not match.
//  4. Rule 3 found nothing, the result has coordinates and Confidence is at
//     least 0.40: the code of the nearest city of the country whose centre
//     is at most 25 km away, provided that distance plus AccuracyKm is at
//     most 50 km. This covers results without a city name and results that
//     name a suburb or a district; the code stands for the metropolitan
//     area. (DB-IP Lite names the district for most addresses in large
//     cities: "Evere" for Brussels, "Chiyoda City" for Tokyo.)
//  5. Otherwise the subdivision, see SubdivisionCode.
//  6. Otherwise "UNK".
//
// Confidence is taken as the resolver chain defines it: 0 means nothing is
// known. An Info built by hand (an operator override, a test table) must set
// Confidence, or use LocationCodeWith with negative thresholds.
func LocationCode(info geoip.Info) string {
	return Locate(info, Options{}).Code
}

// LocationCodeWith is LocationCode with other thresholds.
func LocationCodeWith(info geoip.Info, opt Options) string {
	return Locate(info, opt).Code
}

// Locate is LocationCodeWith with the reason for the result.
func Locate(info geoip.Info, opt Options) Result {
	t := tables
	minCity, minRegion := opt.thresholds()
	country := strings.ToUpper(strings.TrimSpace(info.Country))
	if !ValidCountry(country) || country == UnknownCountry {
		return unknown("no country")
	}
	if info.Confidence < minRegion {
		return unknown("confidence below the threshold for a subdivision")
	}
	if i, ok := t.whole[country]; ok {
		return metro(&t.cities[i], "city state")
	}

	region := t.regionOf(country, info)
	cityKey := geoip.NormalizePlace(info.City)
	cityReason := ""
	switch {
	case info.Confidence < minCity:
		cityReason = "confidence below the threshold for a city"
	case cityKey != "":
		c, why := t.matchCity(country, cityKey, region, info)
		if c != nil {
			return metro(c, "city name")
		}
		cityReason = why
		if info.HasCoordinates {
			if c := t.nearest(country, info); c != nil {
				return metro(c, cityReason+", but within the metropolitan area")
			}
		}
	case info.HasCoordinates:
		if c := t.nearest(country, info); c != nil {
			return metro(c, "coordinates near the city centre")
		}
		cityReason = "no city name and no city of the table nearby"
	default:
		cityReason = "no city"
	}

	if code := t.subdivisionCode(country, region); code != "" {
		return Result{Code: code, Level: LevelRegion, Reason: cityReason + ", subdivision used"}
	}
	return unknown(cityReason + ", no usable subdivision")
}

func unknown(reason string) Result {
	return Result{Code: UnknownLocation, Level: LevelUnknown, Reason: reason}
}

func metro(c *City, reason string) Result {
	copied := *c
	copied.Aliases = append([]string(nil), c.Aliases...)
	return Result{Code: c.Code, Level: LevelMetro, City: &copied, Reason: reason}
}

// SubdivisionCode turns an ISO 3166-2 subdivision code into a location code.
// It returns "" if there is none.
//
// The rule: take the part after the country prefix, in upper case, letters
// and digits only. A code that has no letter or is a single character gets
// the prefix "R" (AT-9 becomes R9, JP-13 becomes R13), so that every code has
// two characters and none is a bare number. A code that is also the metro
// code of a city in the same country gets the prefix "R" as well (MX-MEX, the
// State of México, becomes RMEX and stays apart from Mexico City). The result
// has two to four characters; anything else, and the placeholder "UNK", is
// rejected.
func SubdivisionCode(country, regionCode string) string {
	country = strings.ToUpper(strings.TrimSpace(country))
	return tables.subdivisionCode(country, cleanRegion(country, regionCode))
}

// RegionCode returns the ISO 3166-2 subdivision code (without country prefix)
// for a subdivision name, from the partial table compiled into the binary.
func RegionCode(country, regionName string) (string, bool) {
	country = strings.ToUpper(strings.TrimSpace(country))
	code, ok := tables.regions[country+"\x00"+geoip.NormalizePlace(regionName)]
	return code, ok
}

// Cities returns a copy of the table of metropolitan areas in file order.
func Cities() []City {
	out := make([]City, len(tables.cities))
	for i, c := range tables.cities {
		c.Aliases = append([]string(nil), c.Aliases...)
		out[i] = c
	}
	return out
}

// CityByCode returns the table entry for a metro code. Metro codes are unique
// across countries.
func CityByCode(code string) (City, bool) {
	i, ok := tables.byCode[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return City{}, false
	}
	c := tables.cities[i]
	c.Aliases = append([]string(nil), c.Aliases...)
	return c, true
}

// table is the parsed form of cities.txt and regions.txt.
type table struct {
	cities    []City
	byCode    map[string]int   // metro code -> index
	byName    map[string]int   // country NUL normalized name -> index
	byCountry map[string][]int // country -> indexes
	whole     map[string]int   // country -> index of its city state entry
	regions   map[string]string
}

var tables = mustLoad()

func mustLoad() *table {
	t, err := load(citiesData, regionsData)
	if err != nil {
		// The tables are compiled in and checked by the tests of this
		// package; a broken table is a build defect.
		panic(err)
	}
	return t
}

func load(cities, regions string) (*table, error) {
	list, err := parseCities(cities)
	if err != nil {
		return nil, err
	}
	t := &table{
		cities:    list,
		byCode:    make(map[string]int, len(list)),
		byName:    make(map[string]int, 3*len(list)),
		byCountry: map[string][]int{},
		whole:     map[string]int{},
		regions:   map[string]string{},
	}
	for i, c := range list {
		if j, dup := t.byCode[c.Code]; dup {
			return nil, fmt.Errorf("naming: code %s used for %s and %s", c.Code, list[j].Name, c.Name)
		}
		t.byCode[c.Code] = i
		t.byCountry[c.Country] = append(t.byCountry[c.Country], i)
		if c.WholeCountry {
			if j, dup := t.whole[c.Country]; dup {
				return nil, fmt.Errorf("naming: %s has two entries for the whole country: %s and %s", c.Country, list[j].Code, c.Code)
			}
			t.whole[c.Country] = i
		}
		for _, name := range append([]string{c.Name}, c.Aliases...) {
			for _, key := range placeKeys(name) {
				full := c.Country + "\x00" + key
				if j, dup := t.byName[full]; dup && j != i {
					return nil, fmt.Errorf("naming: name %q in %s stands for %s and %s", name, c.Country, list[j].Code, c.Code)
				}
				t.byName[full] = i
			}
		}
	}
	rows, err := parseRegions(regions)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		for _, name := range append([]string{r.Name}, r.Aliases...) {
			for _, key := range placeKeys(name) {
				full := r.Country + "\x00" + key
				if code, dup := t.regions[full]; dup && code != r.Code {
					return nil, fmt.Errorf("naming: region name %q in %s stands for %s and %s", name, r.Country, code, r.Code)
				}
				t.regions[full] = r.Code
			}
		}
	}
	return t, nil
}

var umlauts = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "Ä", "Ae", "Ö", "Oe", "Ü", "Ue")

// placeKeys returns the comparison keys of a name: the normalized name, and
// the one with "ae", "oe", "ue" for the umlauts if that differs.
func placeKeys(name string) []string {
	plain := geoip.NormalizePlace(name)
	if plain == "" {
		return nil
	}
	if expanded := geoip.NormalizePlace(umlauts.Replace(name)); expanded != plain {
		return []string{plain, expanded}
	}
	return []string{plain}
}

// regionOf returns the ISO 3166-2 code of the subdivision of info without
// the country prefix, in upper case, or "".
func (t *table) regionOf(country string, info geoip.Info) string {
	if code := cleanRegion(country, info.RegionCode); code != "" {
		return code
	}
	return t.regions[country+"\x00"+geoip.NormalizePlace(info.RegionName)]
}

// cleanRegion strips the country prefix and everything that is not a letter
// or digit.
func cleanRegion(country, code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	code = strings.TrimPrefix(code, country+"-")
	var b strings.Builder
	for i := 0; i < len(code); i++ {
		if isUpper(code[i]) || isDigit(code[i]) {
			b.WriteByte(code[i])
		}
	}
	return b.String()
}

func (t *table) matchCity(country, key, region string, info geoip.Info) (*City, string) {
	i, ok := t.byName[country+"\x00"+key]
	if !ok {
		return nil, "city not in the table"
	}
	c := &t.cities[i]
	switch {
	case info.HasCoordinates:
		if geoip.DistanceKm(info.Latitude, info.Longitude, c.Latitude, c.Longitude) > sameCityKm {
			return nil, "another city of the same name (too far from " + c.Code + ")"
		}
	case region != "" && c.Region != "" && region != c.Region:
		return nil, "another city of the same name (subdivision differs from " + c.Code + ")"
	}
	return c, ""
}

func (t *table) nearest(country string, info geoip.Info) *City {
	radius := float64(info.AccuracyKm)
	if radius < 0 {
		radius = 0
	}
	var best *City
	bestKm := 0.0
	for _, i := range t.byCountry[country] {
		c := &t.cities[i]
		d := geoip.DistanceKm(info.Latitude, info.Longitude, c.Latitude, c.Longitude)
		if d > nearbyKm || d+radius > nearbyRadiusKm {
			continue
		}
		if best == nil || d < bestKm || d == bestKm && c.Code < best.Code {
			best, bestKm = c, d
		}
	}
	return best
}

func (t *table) subdivisionCode(country, region string) string {
	if region == "" {
		return ""
	}
	if len(region) == 1 || !hasLetter(region) {
		region = "R" + region
	}
	if i, ok := t.byCode[region]; ok && t.cities[i].Country == country {
		region = "R" + region
	}
	if !ValidLocationCode(region) || region == UnknownLocation {
		return ""
	}
	return region
}

func hasLetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if isUpper(s[i]) {
			return true
		}
	}
	return false
}

type regionRow struct {
	Country, Code, Name string
	Aliases             []string
}

// lines yields the data lines of a table file with their line numbers.
func lines(data string, fields int, fn func(n int, f []string) error) error {
	for n, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, ";")
		if len(f) != fields {
			return fmt.Errorf("line %d: %d fields, want %d", n+1, len(f), fields)
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		if err := fn(n+1, f); err != nil {
			return fmt.Errorf("line %d: %w", n+1, err)
		}
	}
	return nil
}

func splitAliases(s string) []string {
	var out []string
	for _, a := range strings.Split(s, "|") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func parseCities(data string) ([]City, error) {
	var out []City
	err := lines(data, 7, func(_ int, f []string) error {
		c := City{Code: f[0], Country: f[1], Region: f[2], Name: f[5], Aliases: splitAliases(f[6])}
		if len(c.Code) != 3 || hasDigit(c.Code) || !ValidLocationCode(c.Code) || c.Code == UnknownLocation {
			return fmt.Errorf("code %q is not three upper-case letters", c.Code)
		}
		if !ValidCountry(c.Country) || c.Country == UnknownCountry {
			return fmt.Errorf("country %q of %s", c.Country, c.Code)
		}
		if c.Region == "*" {
			c.Region, c.WholeCountry = "", true
		} else if c.Region != "" && (len(c.Region) > 3 || cleanRegion(c.Country, c.Region) != c.Region) {
			return fmt.Errorf("region %q of %s", c.Region, c.Code)
		}
		var err error
		if c.Latitude, err = strconv.ParseFloat(f[3], 64); err != nil || c.Latitude < -90 || c.Latitude > 90 {
			return fmt.Errorf("latitude %q of %s", f[3], c.Code)
		}
		if c.Longitude, err = strconv.ParseFloat(f[4], 64); err != nil || c.Longitude < -180 || c.Longitude > 180 {
			return fmt.Errorf("longitude %q of %s", f[4], c.Code)
		}
		if geoip.NormalizePlace(c.Name) == "" {
			return fmt.Errorf("%s has no name", c.Code)
		}
		out = append(out, c)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("naming: cities.txt: %w", err)
	}
	return out, nil
}

func parseRegions(data string) ([]regionRow, error) {
	var out []regionRow
	err := lines(data, 4, func(_ int, f []string) error {
		r := regionRow{Country: f[0], Code: f[1], Name: f[2], Aliases: splitAliases(f[3])}
		if !ValidCountry(r.Country) {
			return fmt.Errorf("country %q", r.Country)
		}
		if r.Code == "" || len(r.Code) > 3 || cleanRegion(r.Country, r.Code) != r.Code {
			return fmt.Errorf("region code %q of %s", r.Code, r.Country)
		}
		if geoip.NormalizePlace(r.Name) == "" {
			return fmt.Errorf("%s-%s has no name", r.Country, r.Code)
		}
		out = append(out, r)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("naming: regions.txt: %w", err)
	}
	return out, nil
}

func hasDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if isDigit(s[i]) {
			return true
		}
	}
	return false
}
