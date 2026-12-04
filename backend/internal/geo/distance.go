// Package geo holds what the controller knows about geography without asking
// anybody: great-circle distance, a country table (continent, area,
// population, Internet users), a grid over the globe, and the helper that
// makes node positions safe to publish (k-anonymity).
package geo

import "math"

// EarthRadiusKm is the mean Earth radius (IUGG).
const EarthRadiusKm = 6371.0088

// DistanceKm returns the great-circle distance between two points given in
// decimal degrees, using the haversine formula. The error against the
// ellipsoid stays below 0.5 %, far below the accuracy of IP geolocation.
func DistanceKm(lat1, lon1, lat2, lon2 float64) float64 {
	const rad = math.Pi / 180
	p1, p2 := lat1*rad, lat2*rad
	dp := (lat2 - lat1) * rad
	dl := (lon2 - lon1) * rad
	a := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	if a > 1 {
		a = 1
	}
	return 2 * EarthRadiusKm * math.Asin(math.Sqrt(a))
}

// ValidCoordinates reports whether lat and lon are a usable position. The
// exact point 0,0 is treated as "not set": no node or target sits there and it
// is the usual placeholder of location databases.
func ValidCoordinates(lat, lon float64) bool {
	if math.IsNaN(lat) || math.IsNaN(lon) {
		return false
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return false
	}
	return lat != 0 || lon != 0
}
