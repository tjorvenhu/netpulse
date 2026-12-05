package contract

// GeoCity is one place of the gazetteer (GET /api/admin/v1/geo/cities):
// GeoNames, CC BY 4.0. Population is null where GeoNames has no number.
type GeoCity struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	Admin1     string  `json:"admin1"`
	Country    string  `json:"country"`
	Latitude   float64 `json:"latitude"`
	Longitude  float64 `json:"longitude"`
	Population *int64  `json:"population"`
}
