package trust

import "math"

const earthRadiusKm = 6371.0

// fibreKmPerMsRoundTrip: light in fibre covers about 200 km per millisecond,
// so a round trip covers at most 100 km of distance per millisecond.
const fibreKmPerMsRoundTrip = 100.0

// Point is a location in degrees.
type Point struct{ Lat, Lon float64 }

// DistanceKm is the great circle distance between two points.
func DistanceKm(a, b Point) float64 {
	rad := math.Pi / 180
	dLat := (b.Lat - a.Lat) * rad
	dLon := (b.Lon - a.Lon) * rad
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusKm * math.Asin(math.Min(1, math.Sqrt(h)))
}

// LatencyFloorMs returns the latency below which a result between node and
// target is impossible, and false when the floor does not apply: a location
// is unknown, the target is anycast, or the distance is within the error of
// IP-based location.
func LatencyFloorMs(node, target *Point, anycast bool, cfg Config) (float64, bool) {
	if node == nil || target == nil || anycast {
		return 0, false
	}
	d := DistanceKm(*node, *target)
	if d <= cfg.FloorMinDistanceKm {
		return 0, false
	}
	return cfg.FloorFactor * d / fibreKmPerMsRoundTrip, true
}
