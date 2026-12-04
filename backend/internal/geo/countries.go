package geo

import (
	_ "embed"
	"encoding/csv"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

//go:embed countries.csv
var countriesCSV string

// Country is one row of the country table. See countries.csv for the sources.
type Country struct {
	Code      string // ISO 3166-1 alpha-2
	Name      string
	Continent string // AF, AN, AS, EU, NA, OC, SA
	AreaKm2   float64
	// Population is the most recent published total. PopulationSource is
	// "worldbank" or "geonames".
	Population       float64
	PopulationSource string
	// InternetPct is the share of individuals using the Internet, in percent.
	// HasInternetPct is false where the World Bank publishes no value.
	InternetPct    float64
	HasInternetPct bool
}

type countryTable struct {
	list   []Country
	byCode map[string]int
	// worldPct is the population-weighted Internet share of all countries
	// that have a value. It stands in where a country has none.
	worldPct   float64
	worldUsers float64
}

var (
	tableOnce sync.Once
	table     countryTable
	tableErr  error
)

func parseCountries(data string) (countryTable, error) {
	var t countryTable
	var lines []string
	for _, line := range strings.Split(data, "\n") {
		if !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	rows, err := csv.NewReader(strings.NewReader(strings.Join(lines, "\n"))).ReadAll()
	if err != nil {
		return t, fmt.Errorf("geo: countries.csv: %w", err)
	}
	t.byCode = map[string]int{}
	for i, row := range rows {
		if i == 0 {
			continue
		}
		if len(row) != 9 {
			return t, fmt.Errorf("geo: countries.csv line %d: %d columns", i+1, len(row))
		}
		c := Country{Code: row[0], Name: row[1], Continent: row[2], PopulationSource: row[6]}
		if c.AreaKm2, err = strconv.ParseFloat(row[3], 64); err != nil {
			return t, fmt.Errorf("geo: countries.csv %s: area: %w", c.Code, err)
		}
		if row[4] != "" {
			if c.Population, err = strconv.ParseFloat(row[4], 64); err != nil {
				return t, fmt.Errorf("geo: countries.csv %s: population: %w", c.Code, err)
			}
		}
		if row[7] != "" {
			if c.InternetPct, err = strconv.ParseFloat(row[7], 64); err != nil {
				return t, fmt.Errorf("geo: countries.csv %s: internet share: %w", c.Code, err)
			}
			c.HasInternetPct = true
		}
		t.byCode[c.Code] = len(t.list)
		t.list = append(t.list, c)
	}
	sort.SliceStable(t.list, func(a, b int) bool { return t.list[a].Code < t.list[b].Code })
	for i := range t.list {
		t.byCode[t.list[i].Code] = i
	}
	var people, users float64
	for i := range t.list {
		if c := &t.list[i]; c.HasInternetPct {
			people += c.Population
			users += c.Population * c.InternetPct / 100
		}
	}
	if people > 0 {
		t.worldPct = 100 * users / people
	}
	for i := range t.list {
		u, _ := t.internetUsers(&t.list[i])
		t.worldUsers += u
	}
	return t, nil
}

func (t *countryTable) internetUsers(c *Country) (users float64, estimated bool) {
	if c.HasInternetPct {
		return c.Population * c.InternetPct / 100, false
	}
	return c.Population * t.worldPct / 100, true
}

func loadTable() *countryTable {
	tableOnce.Do(func() { table, tableErr = parseCountries(countriesCSV) })
	if tableErr != nil {
		// The table is compiled in and covered by a test.
		panic(tableErr)
	}
	return &table
}

// Countries returns the country table ordered by code. The slice is shared:
// do not change it.
func Countries() []Country {
	return loadTable().list
}

// CountryByCode returns the country with the ISO 3166-1 alpha-2 code.
func CountryByCode(code string) (Country, bool) {
	t := loadTable()
	i, ok := t.byCode[strings.ToUpper(code)]
	if !ok {
		return Country{}, false
	}
	return t.list[i], true
}

// ContinentOf returns the continent code of a country, or "" if unknown.
func ContinentOf(code string) string {
	c, _ := CountryByCode(code)
	return c.Continent
}

// InternetUsers returns the number of Internet users of the country:
// population times the published share. Where no share is published, the
// population-weighted share of all other countries is used and estimated is
// true.
func (c Country) InternetUsers() (users float64, estimated bool) {
	return loadTable().internetUsers(&c)
}

// WorldInternetUsers is the sum of InternetUsers over all countries.
func WorldInternetUsers() float64 {
	return loadTable().worldUsers
}

// WorldInternetPct is the population-weighted share of Internet users over
// all countries with a published value, in percent.
func WorldInternetPct() float64 {
	return loadTable().worldPct
}
