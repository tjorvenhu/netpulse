package discovery

// cloudCity is the city a provider names for a region, with the coordinates of
// that city. No provider publishes region coordinates in a public file, so
// this table is kept by hand. The position is the city, not a data center:
// entities built from it carry an accuracy of 100 km.
type cloudCity struct {
	City    string
	Country string
	Lat     float64
	Lon     float64
}

const cloudGeoAccuracyKm = 100

var cloudGeo = map[string]map[string]cloudCity{
	"aws": {
		"us-east-1":      {"Ashburn", "US", 39.04, -77.49},
		"us-east-2":      {"Columbus", "US", 39.96, -83.00},
		"us-west-1":      {"San Jose", "US", 37.34, -121.89},
		"us-west-2":      {"Boardman", "US", 45.84, -119.70},
		"ca-central-1":   {"Montreal", "CA", 45.50, -73.57},
		"ca-west-1":      {"Calgary", "CA", 51.05, -114.07},
		"mx-central-1":   {"Queretaro", "MX", 20.59, -100.39},
		"sa-east-1":      {"Sao Paulo", "BR", -23.55, -46.63},
		"eu-west-1":      {"Dublin", "IE", 53.35, -6.26},
		"eu-west-2":      {"London", "GB", 51.51, -0.13},
		"eu-west-3":      {"Paris", "FR", 48.86, 2.35},
		"eu-central-1":   {"Frankfurt", "DE", 50.11, 8.68},
		"eu-central-2":   {"Zurich", "CH", 47.38, 8.54},
		"eu-north-1":     {"Stockholm", "SE", 59.33, 18.07},
		"eu-south-1":     {"Milan", "IT", 45.46, 9.19},
		"eu-south-2":     {"Zaragoza", "ES", 41.65, -0.89},
		"me-south-1":     {"Manama", "BH", 26.23, 50.59},
		"me-central-1":   {"Dubai", "AE", 25.20, 55.27},
		"il-central-1":   {"Tel Aviv", "IL", 32.09, 34.78},
		"af-south-1":     {"Cape Town", "ZA", -33.92, 18.42},
		"ap-south-1":     {"Mumbai", "IN", 19.08, 72.88},
		"ap-south-2":     {"Hyderabad", "IN", 17.39, 78.49},
		"ap-southeast-1": {"Singapore", "SG", 1.35, 103.82},
		"ap-southeast-2": {"Sydney", "AU", -33.87, 151.21},
		"ap-southeast-3": {"Jakarta", "ID", -6.21, 106.85},
		"ap-southeast-4": {"Melbourne", "AU", -37.81, 144.96},
		"ap-southeast-5": {"Kuala Lumpur", "MY", 3.14, 101.69},
		"ap-southeast-7": {"Bangkok", "TH", 13.76, 100.50},
		"ap-east-1":      {"Hong Kong", "HK", 22.32, 114.17},
		"ap-northeast-1": {"Tokyo", "JP", 35.68, 139.69},
		"ap-northeast-2": {"Seoul", "KR", 37.57, 126.98},
		"ap-northeast-3": {"Osaka", "JP", 34.69, 135.50},
	},
	"gcp": {
		"us-central1":             {"Council Bluffs", "US", 41.26, -95.86},
		"us-east1":                {"Moncks Corner", "US", 33.20, -80.01},
		"us-east4":                {"Ashburn", "US", 39.04, -77.49},
		"us-east5":                {"Columbus", "US", 39.96, -83.00},
		"us-south1":               {"Dallas", "US", 32.78, -96.80},
		"us-west1":                {"The Dalles", "US", 45.59, -121.18},
		"us-west2":                {"Los Angeles", "US", 34.05, -118.24},
		"us-west3":                {"Salt Lake City", "US", 40.76, -111.89},
		"us-west4":                {"Las Vegas", "US", 36.17, -115.14},
		"northamerica-northeast1": {"Montreal", "CA", 45.50, -73.57},
		"northamerica-northeast2": {"Toronto", "CA", 43.65, -79.38},
		"northamerica-south1":     {"Queretaro", "MX", 20.59, -100.39},
		"southamerica-east1":      {"Sao Paulo", "BR", -23.55, -46.63},
		"southamerica-west1":      {"Santiago", "CL", -33.45, -70.67},
		"europe-west1":            {"Saint-Ghislain", "BE", 50.45, 3.82},
		"europe-west2":            {"London", "GB", 51.51, -0.13},
		"europe-west3":            {"Frankfurt", "DE", 50.11, 8.68},
		"europe-west4":            {"Eemshaven", "NL", 53.44, 6.83},
		"europe-west6":            {"Zurich", "CH", 47.38, 8.54},
		"europe-west8":            {"Milan", "IT", 45.46, 9.19},
		"europe-west9":            {"Paris", "FR", 48.86, 2.35},
		"europe-west10":           {"Berlin", "DE", 52.52, 13.40},
		"europe-west12":           {"Turin", "IT", 45.07, 7.69},
		"europe-north1":           {"Hamina", "FI", 60.57, 27.20},
		"europe-north2":           {"Stockholm", "SE", 59.33, 18.07},
		"europe-central2":         {"Warsaw", "PL", 52.23, 21.01},
		"europe-southwest1":       {"Madrid", "ES", 40.42, -3.70},
		"me-west1":                {"Tel Aviv", "IL", 32.09, 34.78},
		"me-central1":             {"Doha", "QA", 25.29, 51.53},
		"me-central2":             {"Dammam", "SA", 26.42, 50.09},
		"africa-south1":           {"Johannesburg", "ZA", -26.20, 28.05},
		"asia-east1":              {"Changhua County", "TW", 24.05, 120.52},
		"asia-east2":              {"Hong Kong", "HK", 22.32, 114.17},
		"asia-northeast1":         {"Tokyo", "JP", 35.68, 139.69},
		"asia-northeast2":         {"Osaka", "JP", 34.69, 135.50},
		"asia-northeast3":         {"Seoul", "KR", 37.57, 126.98},
		"asia-south1":             {"Mumbai", "IN", 19.08, 72.88},
		"asia-south2":             {"Delhi", "IN", 28.61, 77.21},
		"asia-southeast1":         {"Singapore", "SG", 1.35, 103.82},
		"asia-southeast2":         {"Jakarta", "ID", -6.21, 106.85},
		"australia-southeast1":    {"Sydney", "AU", -33.87, 151.21},
		"australia-southeast2":    {"Melbourne", "AU", -37.81, 144.96},
	},
}
