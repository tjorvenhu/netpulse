package geoip

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Vendor names. They are the values of Info.Source and Info.Sources and of
// node_locations.source.
const (
	SourceDBIP      = "dbip"
	SourceMaxMind   = "maxmind"
	SourceIPinfo    = "ipinfo"
	SourceRIPEstat  = "ripestat"
	SourcePeeringDB = "peeringdb"
)

// Network type sources, in order of trust. They are the values of
// Info.NetworkTypeSource and autonomous_systems.network_type_source.
const (
	TypeSourceManual    = "manual"
	TypeSourcePeeringDB = "peeringdb"
	TypeSourceProvider  = "provider"
	TypeSourceHeuristic = "heuristic"
)

// ErrUnavailable is returned by a provider that cannot answer right now: no
// database loaded yet, request budget used up, upstream down. The chain
// treats it as "no answer" and moves on.
var ErrUnavailable = errors.New("geoip: provider unavailable")

// Record is what one provider knows about an address. An empty field means
// the provider does not know it.
type Record struct {
	Country    string
	Continent  string
	RegionCode string
	RegionName string
	City       string
	Timezone   string

	HasCoordinates bool
	Latitude       float64
	Longitude      float64
	AccuracyKm     int // radius stated by the database, 0 if it states none

	ASN    uint32
	ASName string
	ISP    string
	// Prefix is the network the answer applies to. For a database it is the
	// range of the matching record, which is not necessarily what is
	// announced in BGP. PrefixAnnounced is true when it comes from routing
	// data.
	Prefix          netip.Prefix
	PrefixAnnounced bool

	Hosting bool
	Mobile  bool
	Anycast bool
	// NetworkType is a hint taken from explicit database fields (user type,
	// connection type, AS type). Empty when the schema has no such field.
	NetworkType protocol.NetworkType
}

// HasLocation reports whether the record says where the address is.
func (r Record) HasLocation() bool { return r.Country != "" }

// HasNetwork reports whether the record says which network the address is in.
func (r Record) HasNetwork() bool { return r.ASN != 0 }

// Provider is one source of address data. Implementations are safe for
// concurrent use, bound their own run time and keep their own health state.
type Provider interface {
	// Name is the vendor: dbip, maxmind, ipinfo, ripestat. Two providers with
	// the same name are not independent of each other.
	Name() string
	// Lookup returns ErrNotFound when the provider does not know the address
	// and ErrUnavailable when it cannot answer at the moment.
	Lookup(ctx context.Context, ip netip.Addr) (Record, error)
	Health() Health
}

// HealthStatus uses the vocabulary of external_sources.health.
type HealthStatus string

const (
	HealthOK       HealthStatus = "ok"
	HealthDegraded HealthStatus = "degraded"
	HealthFailing  HealthStatus = "failing"
	HealthDisabled HealthStatus = "disabled"
	HealthUnknown  HealthStatus = "unknown"
)

// Health is the state of one provider.
type Health struct {
	Provider    string
	Status      HealthStatus
	Detail      string // what the provider is, e.g. database type and path
	LastSuccess time.Time
	LastFailure time.Time
	LastError   string
	// DatabaseBuild is when the loaded database was built. Zero for online
	// providers.
	DatabaseBuild time.Time
}

// Attribution is a credit the license of a data source asks for. The website
// shows every attribution with Required set.
type Attribution struct {
	Source     string // vendor name
	Text       string // plain text of the credit
	URL        string // link target
	HTML       string // snippet as the vendor words it
	License    string
	LicenseURL string
	Required   bool
}

// Attributor is implemented by providers whose data needs a credit.
type Attributor interface {
	Attribution() (Attribution, bool)
}

// attributions holds the credit per vendor as checked on 2026-12-03. Sources
// are in docs/architecture/geolocation.md.
var attributions = map[string]Attribution{
	SourceDBIP: {
		Source:     SourceDBIP,
		Text:       "IP Geolocation by DB-IP",
		URL:        "https://db-ip.com",
		HTML:       `<a href='https://db-ip.com'>IP Geolocation by DB-IP</a>`,
		License:    "CC BY 4.0",
		LicenseURL: "https://creativecommons.org/licenses/by/4.0/",
		Required:   true,
	},
	SourceMaxMind: {
		Source:     SourceMaxMind,
		Text:       "This product includes GeoLite Data created by MaxMind, available from https://www.maxmind.com",
		URL:        "https://www.maxmind.com",
		HTML:       `This product includes GeoLite Data created by MaxMind, available from <a href="https://www.maxmind.com">https://www.maxmind.com</a>.`,
		License:    "GeoLite End User License Agreement",
		LicenseURL: "https://www.maxmind.com/en/geolite/eula",
		Required:   true,
	},
	SourceIPinfo: {
		Source:     SourceIPinfo,
		Text:       "IP address data powered by IPinfo",
		URL:        "https://ipinfo.io",
		HTML:       `<p>IP address data powered by <a href="https://ipinfo.io">IPinfo</a></p>`,
		License:    "CC BY-SA 4.0",
		LicenseURL: "https://creativecommons.org/licenses/by-sa/4.0/",
		Required:   true,
	},
	SourceRIPEstat: {
		Source:     SourceRIPEstat,
		Text:       "Routing data from RIPEstat, RIPE NCC",
		URL:        "https://stat.ripe.net",
		HTML:       `Routing data from <a href="https://stat.ripe.net">RIPEstat</a>, RIPE NCC`,
		License:    "RIPEstat Service Terms and Conditions",
		LicenseURL: "https://www.ripe.net/about-us/legal/ripestat-service-terms-and-conditions",
		// The terms ask for attribution in published research. Showing it is
		// the safe reading for a public observatory.
		Required: true,
	},
}

// AttributionFor returns the credit for a vendor name.
func AttributionFor(source string) (Attribution, bool) {
	a, ok := attributions[source]
	return a, ok
}

// healthTracker is the shared bookkeeping behind Provider.Health.
type healthTracker struct {
	lastSuccess time.Time
	lastFailure time.Time
	lastError   string
	// consecutive failures since the last success
	failures int
}

func (h *healthTracker) ok(now time.Time) {
	h.lastSuccess = now
	h.failures = 0
}

func (h *healthTracker) fail(now time.Time, err error) {
	h.lastFailure = now
	h.failures++
	if err != nil {
		h.lastError = err.Error()
	}
}
