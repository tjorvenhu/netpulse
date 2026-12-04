package publicapi

import (
	"fmt"
	"strconv"
	"strings"
)

// EnvAnonRate names the variable that sets Options.AnonRatePerMin.
const EnvAnonRate = "NETPULSE_PUBLIC_RATE_PER_MIN"

// DefaultAnonRatePerMin is the budget of an anonymous client address per
// minute. The website renders its pages on the server and asks the API for
// each of them on behalf of the visitor, a page with its prefetched links
// costs a visitor about a dozen requests. 120 was reached by one person
// clicking through the site.
const DefaultAnonRatePerMin = 600

// Bounds of NETPULSE_PUBLIC_RATE_PER_MIN.
const (
	AnonRateFloor   = 10
	AnonRateCeiling = 100_000
)

// ParseAnonRate reads NETPULSE_PUBLIC_RATE_PER_MIN. Empty selects the default;
// a value that is not a number or out of range is an error, so that a typo
// does not silently open or close the API.
func ParseAnonRate(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultAnonRatePerMin, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a whole number, got %q", EnvAnonRate, raw)
	}
	if n < AnonRateFloor || n > AnonRateCeiling {
		return 0, fmt.Errorf("%s must be between %d and %d, got %d", EnvAnonRate, AnonRateFloor, AnonRateCeiling, n)
	}
	return n, nil
}
