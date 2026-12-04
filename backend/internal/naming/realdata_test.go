package naming

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
)

// TestRealDatabaseCoverage runs the tables against every record of a real
// DB-IP City Lite database. It needs NETPULSE_TEST_GEOIP_SAMPLES to name a
// directory with dbip-city.mmdb and is skipped otherwise; the file is not
// part of the repository.
//
// It checks what the unit tests cannot: that the names, coordinates and
// regions written into the tables are the ones a database really reports.
func TestRealDatabaseCoverage(t *testing.T) {
	dir := os.Getenv("NETPULSE_TEST_GEOIP_SAMPLES")
	if dir == "" {
		t.Skip("NETPULSE_TEST_GEOIP_SAMPLES not set")
	}
	reader, err := maxminddb.Open(filepath.Join(dir, "dbip-city.mmdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	type names struct {
		En string `maxminddb:"en"`
	}
	type record struct {
		City struct {
			Names names `maxminddb:"names"`
		} `maxminddb:"city"`
		Country struct {
			ISOCode string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
		Location struct {
			Latitude  *float64 `maxminddb:"latitude"`
			Longitude *float64 `maxminddb:"longitude"`
		} `maxminddb:"location"`
		Subdivisions []struct {
			Names names `maxminddb:"names"`
		} `maxminddb:"subdivisions"`
	}

	type cityStat struct {
		records, far int
		maxKm        float64
		regions      map[string]int // region code the database implies -> records
	}
	var (
		records      int
		byLevel      = map[Level]int{}
		v4ByLevel    = map[Level]float64{}
		stats        = map[string]*cityStat{}
		unknownNames = map[string]int{} // country/region name without a code, in countries the region table covers
		knownNames   = map[string]int{}
		noCity       int
		noCoords     int
		unknownV4    = map[string]float64{}        // country -> IPv4 addresses that end as UNK
		nearAll      = map[string]int{}            // metro code -> records within 15 km of its centre
		nearOther    = map[string]map[string]int{} // metro code -> other city name there -> records
	)
	regionCountries := map[string]bool{}
	rows, err := parseRegions(regionsData)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		regionCountries[r.Country] = true
	}

	for res := range reader.Networks() {
		var rec record
		if err := res.Decode(&rec); err != nil {
			t.Fatalf("decode %v: %v", res.Prefix(), err)
		}
		records++
		info := geoip.Info{
			Country: rec.Country.ISOCode, City: rec.City.Names.En, Confidence: 0.5,
		}
		if len(rec.Subdivisions) > 0 {
			info.RegionName = rec.Subdivisions[0].Names.En
		}
		if rec.Location.Latitude != nil && rec.Location.Longitude != nil {
			info.HasCoordinates, info.Latitude, info.Longitude = true, *rec.Location.Latitude, *rec.Location.Longitude
		} else {
			noCoords++
		}
		if info.City == "" {
			noCity++
		}
		loc := Locate(info, Options{})
		byLevel[loc.Level]++
		country := strings.ToUpper(info.Country)
		if p := res.Prefix(); p.Addr().Is4() {
			n := float64(uint64(1) << (32 - p.Bits()))
			v4ByLevel[loc.Level] += n
			if loc.Level == LevelUnknown {
				unknownV4[country] += n
			}
		}
		// Which names does the database use right at the centre of a city of
		// the table? A frequent one that the table does not know is a
		// missing alias.
		if info.HasCoordinates {
			named, isNamed := tables.byName[country+"\x00"+geoip.NormalizePlace(info.City)]
			for _, i := range tables.byCountry[country] {
				c := &tables.cities[i]
				if d := info.Latitude - c.Latitude; d > 0.15 || d < -0.15 {
					continue
				}
				if geoip.DistanceKm(info.Latitude, info.Longitude, c.Latitude, c.Longitude) > 15 {
					continue
				}
				nearAll[c.Code]++
				if !isNamed || named != i {
					if nearOther[c.Code] == nil {
						nearOther[c.Code] = map[string]int{}
					}
					nearOther[c.Code][info.City]++
				}
			}
		}

		if regionCountries[country] && info.RegionName != "" {
			if _, ok := RegionCode(country, info.RegionName); ok {
				knownNames[country]++
			} else {
				unknownNames[country+"/"+info.RegionName]++
			}
		}
		// Compare with the table entry of that name before the distance rule
		// of Locate has its say, to see wrong coordinates in the table.
		if i, ok := tables.byName[country+"\x00"+geoip.NormalizePlace(info.City)]; ok && info.HasCoordinates {
			c := tables.cities[i]
			st := stats[c.Code]
			if st == nil {
				st = &cityStat{regions: map[string]int{}}
				stats[c.Code] = st
			}
			st.records++
			d := geoip.DistanceKm(info.Latitude, info.Longitude, c.Latitude, c.Longitude)
			if d > sameCityKm {
				st.far++
			} else {
				st.maxKm = max(st.maxKm, d)
				if code, ok := RegionCode(country, info.RegionName); ok {
					st.regions[code]++
				}
			}
		}
	}

	total := float64(records)
	t.Logf("%d records; %d without city, %d without coordinates", records, noCity, noCoords)
	t.Logf("records:        metro %.1f %%, region %.1f %%, unknown %.1f %%",
		100*float64(byLevel[LevelMetro])/total, 100*float64(byLevel[LevelRegion])/total, 100*float64(byLevel[LevelUnknown])/total)
	v4 := v4ByLevel[LevelMetro] + v4ByLevel[LevelRegion] + v4ByLevel[LevelUnknown]
	t.Logf("IPv4 addresses: metro %.1f %%, region %.1f %%, unknown %.1f %%",
		100*v4ByLevel[LevelMetro]/v4, 100*v4ByLevel[LevelRegion]/v4, 100*v4ByLevel[LevelUnknown]/v4)

	type share struct {
		name string
		n    float64
	}
	var unknownCountries []share
	for country, n := range unknownV4 {
		unknownCountries = append(unknownCountries, share{country, n})
	}
	sort.Slice(unknownCountries, func(i, j int) bool { return unknownCountries[i].n > unknownCountries[j].n })
	var top []string
	for i, s := range unknownCountries {
		if i == 25 {
			break
		}
		top = append(top, fmt.Sprintf("%s %.1f %%", s.name, 100*s.n/v4))
	}
	t.Logf("IPv4 addresses that end as UNK, by country (share of all): %s", strings.Join(top, ", "))

	for _, c := range Cities() {
		all := nearAll[c.Code]
		if all == 0 {
			if !c.WholeCountry {
				t.Logf("%s (%s): the database has no record within 15 km of the centre", c.Code, c.Name)
			}
			continue
		}
		best, n := "", 0
		for name, count := range nearOther[c.Code] {
			if count > n || count == n && name < best {
				best, n = name, count
			}
		}
		if n*4 >= all && !c.WholeCountry {
			t.Logf("%s (%s): %d of %d records within 15 km are named %q", c.Code, c.Name, n, all, best)
		}
	}

	// Cities of the table the database never names.
	var missing, offCentre, wrongRegion []string
	for _, c := range Cities() {
		st := stats[c.Code]
		switch {
		case c.WholeCountry:
			continue
		case st == nil:
			missing = append(missing, fmt.Sprintf("%s (%s, %s)", c.Code, c.Name, c.Country))
			continue
		case st.records == st.far:
			offCentre = append(offCentre, fmt.Sprintf("%s (%s): all %d records are more than %d km from the table's centre", c.Code, c.Name, st.records, sameCityKm))
		case st.maxKm > 60:
			t.Logf("%s (%s): records up to %.0f km from the centre", c.Code, c.Name, st.maxKm)
		}
		if c.Region != "" && len(st.regions) > 0 {
			best, n := "", 0
			for code, count := range st.regions {
				if count > n || count == n && code < best {
					best, n = code, count
				}
			}
			if best != c.Region {
				wrongRegion = append(wrongRegion, fmt.Sprintf("%s (%s): table says %s, the database mostly %s", c.Code, c.Name, c.Region, best))
			}
		}
	}
	sort.Strings(missing)
	t.Logf("%d of %d cities are never named by the database: %s", len(missing), len(tables.cities), strings.Join(missing, ", "))
	for _, s := range offCentre {
		t.Errorf("coordinates: %s", s)
	}
	for _, s := range wrongRegion {
		t.Errorf("region: %s", s)
	}
	if len(missing) > len(tables.cities)/20 {
		t.Errorf("%d cities of the table are never named by the database, more than 5 %%", len(missing))
	}

	// Region names the table does not resolve, most frequent first.
	type miss struct {
		name string
		n    int
	}
	var misses []miss
	unresolved := 0
	for name, n := range unknownNames {
		misses = append(misses, miss{name, n})
		unresolved += n
	}
	sort.Slice(misses, func(i, j int) bool {
		if misses[i].n != misses[j].n {
			return misses[i].n > misses[j].n
		}
		return misses[i].name < misses[j].name
	})
	resolved := 0
	for _, n := range knownNames {
		resolved += n
	}
	t.Logf("region names in the %d countries of the region table: %d records resolved, %d not (%d distinct names)",
		len(regionCountries), resolved, unresolved, len(misses))
	for i, m := range misses {
		if i == 40 {
			break
		}
		t.Logf("  unresolved: %s (%d records)", m.name, m.n)
	}
	if share := float64(unresolved) / float64(resolved+unresolved); share > 0.02 {
		t.Errorf("%.1f %% of the records in covered countries have a region name the table does not resolve", 100*share)
	}
}
