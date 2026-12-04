package community

import (
	"math"
	"sync"
)

// Country is one row of the embedded country table (countries_data.go,
// generated from Natural Earth, public domain).
type Country struct {
	Code       string // ISO 3166-1 alpha-2
	Name       string
	Continent  string // AF, AS, EU, NA, SA, OC
	Population int64  // Natural Earth estimate (POP_EST)
	Lat, Lon   float64
}

// Subdivision is a populous first-level subdivision of a large country.
type Subdivision struct {
	Country  string
	Code     string // ISO 3166-2 without the country prefix
	Name     string
	Lat, Lon float64
}

var countryIndex = sync.OnceValue(func() map[string]Country {
	m := make(map[string]Country, len(countryTable))
	for _, c := range countryTable {
		m[c.Code] = c
	}
	return m
})

var subdivisionIndex = sync.OnceValue(func() map[string][]Subdivision {
	m := map[string][]Subdivision{}
	for _, s := range subdivisionTable {
		m[s.Country] = append(m[s.Country], s)
	}
	return m
})

func countryByCode(code string) (Country, bool) {
	c, ok := countryIndex()[code]
	return c, ok
}

// countryName returns the English name, or the code for an unknown country.
func countryName(code string) string {
	if c, ok := countryByCode(code); ok {
		return c.Name
	}
	return code
}

// isLargeCountry reports whether subdivisions are tracked for the country.
func isLargeCountry(code string) bool {
	return len(subdivisionIndex()[code]) > 0
}

// NodesWanted is the number of validated nodes the network aims for in a
// country: ceil(1.5 * sqrt(population in millions)), at least 2 (1 below
// 500,000 inhabitants), at most 40.
func NodesWanted(population int64) int {
	if population < 500_000 {
		return 1
	}
	n := int(math.Ceil(1.5 * math.Sqrt(float64(population)/1e6)))
	return min(max(n, 2), 40)
}

// populationWeight maps a population to 0.35..1 on a logarithmic scale. The
// most populous country in the table weighs 1.
func populationWeight(population int64) float64 {
	const top = 1400.0 // millions
	m := float64(max(population, 0)) / 1e6
	return 0.35 + 0.65*math.Min(1, math.Log10(1+m)/math.Log10(1+top))
}

// haversineKm is the great-circle distance between two points.
func haversineKm(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(a)))
}
