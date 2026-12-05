package geo

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// cities.tsv.gz holds the GeoNames places with more than 5000 inhabitants
// and the seats of first-level divisions (cities5000).
// See gen_cities.go for the source, the licence and how to rebuild it.
//
//go:embed cities.tsv.gz
var citiesGz []byte

// City is one place of the gazetteer.
type City struct {
	// ID is the GeoNames id.
	ID        int64
	Name      string
	ASCIIName string
	Country   string // ISO 3166-1 alpha-2
	// Admin1 is the first-level subdivision (state, province, region), "" if
	// GeoNames has none.
	Admin1     string
	Latitude   float64 // rounded to 4 decimals
	Longitude  float64
	Population int64
	// AltNames are German and English names that differ from Name.
	AltNames []string
}

const (
	// CityLimitDefault and CityLimitMax bound the answer of SearchCities.
	CityLimitDefault = 20
	CityLimitMax     = 50
)

type cityIndex struct {
	list      []City
	keys      [][]string // folded Name, ASCIIName and AltNames per city
	byID      map[int64]int
	byCountry map[string][]int
}

var (
	citiesOnce sync.Once
	cities     cityIndex
	citiesErr  error
)

func parseCities(gz []byte) (cityIndex, error) {
	var ix cityIndex
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return ix, fmt.Errorf("geo: cities: %w", err)
	}
	ix.byID = map[int64]int{}
	ix.byCountry = map[string][]int{}
	s := bufio.NewScanner(zr)
	s.Buffer(make([]byte, 64<<10), 1<<20)
	n := 0
	for s.Scan() {
		n++
		line := s.Text()
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 9 {
			return ix, fmt.Errorf("geo: cities line %d: %d columns", n, len(f))
		}
		c := City{Name: f[1], ASCIIName: f[2], Country: f[3], Admin1: f[4]}
		if c.ASCIIName == "" {
			c.ASCIIName = c.Name
		}
		var e1, e2, e3, e4 error
		c.ID, e1 = strconv.ParseInt(f[0], 10, 64)
		c.Latitude, e2 = strconv.ParseFloat(f[5], 64)
		c.Longitude, e3 = strconv.ParseFloat(f[6], 64)
		c.Population, e4 = strconv.ParseInt(f[7], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			return ix, fmt.Errorf("geo: cities line %d: bad number", n)
		}
		if f[8] != "" {
			c.AltNames = strings.Split(f[8], "|")
		}
		keys := []string{Fold(c.Name)}
		for _, k := range append([]string{c.ASCIIName}, c.AltNames...) {
			if k := Fold(k); k != "" && !contains(keys, k) {
				keys = append(keys, k)
			}
		}
		if _, dup := ix.byID[c.ID]; dup {
			return ix, fmt.Errorf("geo: cities line %d: id %d twice", n, c.ID)
		}
		ix.byID[c.ID] = len(ix.list)
		ix.byCountry[c.Country] = append(ix.byCountry[c.Country], len(ix.list))
		ix.list = append(ix.list, c)
		ix.keys = append(ix.keys, keys)
	}
	if err := s.Err(); err != nil {
		return ix, fmt.Errorf("geo: cities: %w", err)
	}
	if err := zr.Close(); err != nil {
		return ix, fmt.Errorf("geo: cities: %w", err)
	}
	return ix, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// loadCities parses the gazetteer on first use. It takes some 100 ms and
// about 20 MB, which a server that never corrects a location does not pay.
func loadCities() *cityIndex {
	citiesOnce.Do(func() { cities, citiesErr = parseCities(citiesGz) })
	if citiesErr != nil {
		// The file is compiled in and covered by a test.
		panic(citiesErr)
	}
	return &cities
}

// Fold brings a name into the form the city search compares: lower case,
// accents of Latin letters removed, ß as ss, spaces collapsed.
func Fold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		if r < 0x80 {
			b.WriteRune(unicode.ToLower(r))
		} else if base, ok := foldTable[r]; ok {
			b.WriteString(base)
		} else if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// CityByID returns the city with the GeoNames id.
func CityByID(id int64) (City, bool) {
	ix := loadCities()
	i, ok := ix.byID[id]
	if !ok {
		return City{}, false
	}
	return ix.list[i], true
}

// SearchCities finds cities whose name, ASCII name or alternate name contains
// the query, ignoring case and accents. country (ISO 3166-1 alpha-2, may be
// empty) narrows the search to one country. Exact matches come first, then
// names that start with the query, then the rest; within each group larger
// cities first. An empty query lists the largest cities. limit is clamped to
// 1..CityLimitMax, 0 means CityLimitDefault.
func SearchCities(country, query string, limit int) []City {
	if limit <= 0 {
		limit = CityLimitDefault
	}
	limit = min(limit, CityLimitMax)
	ix := loadCities()
	q := Fold(query)

	type hit struct{ i, rank int }
	var hits []hit
	consider := func(i int) {
		best := -1
		if q == "" {
			best = 2
		}
		for _, k := range ix.keys[i] {
			switch {
			case k == q:
				best = 0
			case strings.HasPrefix(k, q):
				if best < 0 || best > 1 {
					best = 1
				}
			case strings.Contains(k, q):
				if best < 0 {
					best = 2
				}
			}
			if best == 0 {
				break
			}
		}
		if best >= 0 {
			hits = append(hits, hit{i, best})
		}
	}
	if country = strings.ToUpper(strings.TrimSpace(country)); country != "" {
		for _, i := range ix.byCountry[country] {
			consider(i)
		}
	} else {
		for i := range ix.list {
			consider(i)
		}
	}
	sort.Slice(hits, func(a, b int) bool {
		x, y := hits[a], hits[b]
		if x.rank != y.rank {
			return x.rank < y.rank
		}
		cx, cy := &ix.list[x.i], &ix.list[y.i]
		if cx.Population != cy.Population {
			return cx.Population > cy.Population
		}
		if cx.Name != cy.Name {
			return cx.Name < cy.Name
		}
		return cx.ID < cy.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]City, len(hits))
	for k, h := range hits {
		out[k] = ix.list[h.i]
	}
	return out
}
