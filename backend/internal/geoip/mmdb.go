package geoip

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Schema names the record layout of a MaxMind-format database.
type Schema string

const (
	// SchemaDBIPCity is DB-IP City (Lite): MaxMind-compatible city record
	// without accuracy radius, time zone and subdivision codes.
	SchemaDBIPCity Schema = "dbip-city"
	// SchemaDBIPASN is DB-IP ASN (Lite), compatible with GeoLite2 ASN.
	SchemaDBIPASN Schema = "dbip-asn"
	// SchemaGeoLite2City is MaxMind GeoLite2/GeoIP2 City, Country and
	// Enterprise.
	SchemaGeoLite2City Schema = "geolite2-city"
	// SchemaGeoLite2ASN is MaxMind GeoLite2 ASN and GeoIP2 ISP.
	SchemaGeoLite2ASN Schema = "geolite2-asn"
	// SchemaIPinfoLite is the flat IPinfo layout: Lite (country and ASN) and,
	// with more keys of the same style, Core and Plus.
	SchemaIPinfoLite Schema = "ipinfo-lite"
)

// DetectSchema maps the database_type of the MMDB metadata to a schema.
//
// Values seen in real files on 2026-12-03: "DBIP-City-Lite",
// "DBIP-ASN-Lite (compat=GeoLite2-ASN)", "GeoLite2-City", "GeoLite2-ASN",
// "ipinfo bundle_location_lite_sample.mmdb".
func DetectSchema(databaseType string) (Schema, bool) {
	t := strings.ToLower(databaseType)
	switch {
	case strings.HasPrefix(t, "dbip-"):
		switch {
		case strings.Contains(t, "asn"), strings.HasPrefix(t, "dbip-isp"):
			return SchemaDBIPASN, true
		case strings.Contains(t, "city"), strings.Contains(t, "country"), strings.Contains(t, "location"):
			return SchemaDBIPCity, true
		}
	case strings.HasPrefix(t, "geolite2-"), strings.HasPrefix(t, "geoip2-"):
		switch {
		case strings.Contains(t, "asn"), strings.Contains(t, "isp"):
			return SchemaGeoLite2ASN, true
		case strings.Contains(t, "city"), strings.Contains(t, "country"), strings.Contains(t, "enterprise"):
			return SchemaGeoLite2City, true
		}
	case strings.Contains(t, "ipinfo"):
		return SchemaIPinfoLite, true
	}
	return "", false
}

// Vendor returns the provider name for a schema.
func (s Schema) Vendor() string {
	switch s {
	case SchemaDBIPCity, SchemaDBIPASN:
		return SourceDBIP
	case SchemaGeoLite2City, SchemaGeoLite2ASN:
		return SourceMaxMind
	case SchemaIPinfoLite:
		return SourceIPinfo
	}
	return ""
}

// MMDBConfig configures one database file.
type MMDBConfig struct {
	Path string
	// ReloadCheck is how often Lookup looks at the file to see whether it
	// changed. Default 30 s. A negative value turns hot reload off.
	ReloadCheck time.Duration
	// MaxAge is the build age after which the provider reports itself
	// degraded. Default 75 days: a monthly database that missed one release
	// and is late for the second.
	MaxAge time.Duration
	Now    func() time.Time
	Logger *slog.Logger
}

// MMDB is a Provider backed by one MaxMind-format file. The record layout is
// detected from the metadata. When the file is replaced, the next lookup
// after ReloadCheck opens the new file and switches to it only if it is a
// valid database; otherwise the old one stays in use.
type MMDB struct {
	cfg MMDBConfig

	mu      sync.RWMutex
	reader  *maxminddb.Reader
	schema  Schema
	dbType  string
	build   time.Time
	path    string
	modTime time.Time
	size    int64
	health  healthTracker

	nextCheck atomic.Int64 // unix nanoseconds
	reloading atomic.Bool
}

// OpenMMDB opens path and detects its schema.
func OpenMMDB(cfg MMDBConfig) (*MMDB, error) {
	if cfg.ReloadCheck == 0 {
		cfg.ReloadCheck = 30 * time.Second
	}
	if cfg.MaxAge == 0 {
		cfg.MaxAge = 75 * 24 * time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	m := &MMDB{cfg: cfg}
	if err := m.Swap(cfg.Path); err != nil {
		return nil, err
	}
	return m, nil
}

// openReader opens a database. On Windows the file is read into memory
// because a memory-mapped file cannot be replaced or deleted while it is
// open, which would break hot reload and the cleanup of old editions.
func openReader(path string) (*maxminddb.Reader, error) {
	if runtime.GOOS == "windows" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return maxminddb.OpenBytes(data)
	}
	return maxminddb.Open(path)
}

// Swap loads the database at path and, if it is valid, serves it from now
// on. On error the current database stays in use.
func (m *MMDB) Swap(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return m.loadFailed(fmt.Errorf("geoip: stat %s: %w", path, err))
	}
	reader, err := openReader(path)
	if err != nil {
		return m.loadFailed(fmt.Errorf("geoip: open %s: %w", path, err))
	}
	schema, ok := DetectSchema(reader.Metadata.DatabaseType)
	if !ok {
		_ = reader.Close()
		return m.loadFailed(fmt.Errorf("geoip: %s: unsupported database type %q", path, reader.Metadata.DatabaseType))
	}
	if reader.Metadata.NodeCount == 0 {
		_ = reader.Close()
		return m.loadFailed(fmt.Errorf("geoip: %s: empty database", path))
	}

	m.mu.Lock()
	old := m.reader
	m.reader, m.schema, m.path = reader, schema, path
	m.dbType = reader.Metadata.DatabaseType
	m.build = reader.Metadata.BuildTime()
	m.modTime, m.size = st.ModTime(), st.Size()
	m.health.ok(m.cfg.Now())
	m.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	m.cfg.Logger.Info("geoip database loaded", "path", path, "type", reader.Metadata.DatabaseType,
		"schema", string(schema), "build", m.build.UTC().Format(time.DateOnly))
	return nil
}

func (m *MMDB) loadFailed(err error) error {
	m.mu.Lock()
	m.health.fail(m.cfg.Now(), err)
	m.mu.Unlock()
	return err
}

// Reload checks the file now and loads it if size or modification time
// changed. It reports whether a new database was loaded.
func (m *MMDB) Reload() (bool, error) {
	m.mu.RLock()
	path, modTime, size := m.path, m.modTime, m.size
	m.mu.RUnlock()
	st, err := os.Stat(path)
	if err != nil {
		// A file that is being replaced can be missing for a moment. The
		// loaded database keeps serving.
		return false, m.loadFailed(fmt.Errorf("geoip: stat %s: %w", path, err))
	}
	if st.ModTime().Equal(modTime) && st.Size() == size {
		return false, nil
	}
	if err := m.Swap(path); err != nil {
		m.cfg.Logger.Warn("geoip database reload failed, keeping the loaded one", "path", path, "error", err)
		return false, err
	}
	return true, nil
}

func (m *MMDB) maybeReload() {
	if m.cfg.ReloadCheck < 0 {
		return
	}
	now := m.cfg.Now().UnixNano()
	if now < m.nextCheck.Load() || !m.reloading.CompareAndSwap(false, true) {
		return
	}
	defer m.reloading.Store(false)
	m.nextCheck.Store(now + int64(m.cfg.ReloadCheck))
	_, _ = m.Reload()
}

// Name implements Provider.
func (m *MMDB) Name() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.schema.Vendor()
}

// Schema returns the detected record layout.
func (m *MMDB) Schema() Schema {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.schema
}

// Path returns the file being served.
func (m *MMDB) Path() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.path
}

// DatabaseType returns the database_type of the loaded file's metadata.
func (m *MMDB) DatabaseType() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.dbType
}

// Build returns when the loaded database was built.
func (m *MMDB) Build() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.build
}

// Close releases the database.
func (m *MMDB) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reader == nil {
		return nil
	}
	err := m.reader.Close()
	m.reader = nil
	return err
}

// Health implements Provider.
func (m *MMDB) Health() Health {
	m.mu.RLock()
	defer m.mu.RUnlock()
	h := Health{
		Provider:      m.schema.Vendor(),
		Detail:        m.dbType + " " + m.path,
		LastSuccess:   m.health.lastSuccess,
		LastFailure:   m.health.lastFailure,
		LastError:     m.health.lastError,
		DatabaseBuild: m.build,
	}
	switch {
	case m.reader == nil:
		h.Status = HealthFailing
	case m.cfg.Now().Sub(m.build) > m.cfg.MaxAge:
		h.Status = HealthDegraded
		if m.health.failures == 0 {
			h.LastError = fmt.Sprintf("database was built on %s and is older than %d days",
				m.build.UTC().Format(time.DateOnly), int(m.cfg.MaxAge.Hours()/24))
		}
	case m.health.failures > 0:
		h.Status = HealthDegraded
	default:
		h.Status = HealthOK
	}
	return h
}

// Attribution implements Attributor.
func (m *MMDB) Attribution() (Attribution, bool) {
	return AttributionFor(m.Name())
}

// Lookup implements Provider.
func (m *MMDB) Lookup(ctx context.Context, ip netip.Addr) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	m.maybeReload()

	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.reader == nil {
		return Record{}, ErrUnavailable
	}
	ip = ip.Unmap()
	if ip.Is6() && m.reader.Metadata.IPVersion == 4 {
		return Record{}, ErrNotFound
	}
	res := m.reader.Lookup(ip)
	if err := res.Err(); err != nil {
		return Record{}, fmt.Errorf("geoip: %s lookup: %w", m.schema, err)
	}
	if !res.Found() {
		return Record{}, ErrNotFound
	}
	var (
		rec Record
		err error
	)
	switch m.schema {
	case SchemaDBIPCity, SchemaGeoLite2City:
		rec, err = decodeCity(res, m.schema)
	case SchemaDBIPASN, SchemaGeoLite2ASN:
		rec, err = decodeASN(res)
	case SchemaIPinfoLite:
		rec, err = decodeIPinfo(res)
	default:
		err = errors.New("no schema")
	}
	if err != nil {
		return Record{}, fmt.Errorf("geoip: %s decode: %w", m.schema, err)
	}
	if !rec.HasLocation() && !rec.HasNetwork() {
		return Record{}, ErrNotFound
	}
	return rec, nil
}

// ---------------------------------------------------------------------------
// MaxMind-compatible city layout (GeoLite2 City, DB-IP City Lite)
// ---------------------------------------------------------------------------

type mmNames struct {
	En string `maxminddb:"en"`
}

type mmCity struct {
	City struct {
		Names mmNames `maxminddb:"names"`
	} `maxminddb:"city"`
	Continent struct {
		Code string `maxminddb:"code"`
	} `maxminddb:"continent"`
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	Location struct {
		Latitude       *float64 `maxminddb:"latitude"`
		Longitude      *float64 `maxminddb:"longitude"`
		AccuracyRadius uint16   `maxminddb:"accuracy_radius"`
		TimeZone       string   `maxminddb:"time_zone"`
	} `maxminddb:"location"`
	Subdivisions []struct {
		ISOCode string  `maxminddb:"iso_code"`
		Names   mmNames `maxminddb:"names"`
	} `maxminddb:"subdivisions"`
	// Traits are empty in GeoLite2 and DB-IP Lite. The paid MaxMind
	// databases fill them.
	Traits struct {
		IsAnycast         bool   `maxminddb:"is_anycast"`
		IsHostingProvider bool   `maxminddb:"is_hosting_provider"`
		UserType          string `maxminddb:"user_type"`
		ConnectionType    string `maxminddb:"connection_type"`
		ASN               uint32 `maxminddb:"autonomous_system_number"`
		ASOrg             string `maxminddb:"autonomous_system_organization"`
		ISP               string `maxminddb:"isp"`
	} `maxminddb:"traits"`
}

func decodeCity(res maxminddb.Result, schema Schema) (Record, error) {
	var c mmCity
	if err := res.Decode(&c); err != nil {
		return Record{}, err
	}
	rec := Record{
		Country:   strings.ToUpper(c.Country.ISOCode),
		Continent: strings.ToUpper(c.Continent.Code),
		City:      cleanCity(c.City.Names.En),
		Timezone:  c.Location.TimeZone,
	}
	// Subdivisions are ordered from the largest to the smallest. The first
	// one is the ISO 3166-2 first-level subdivision.
	if len(c.Subdivisions) > 0 {
		rec.RegionCode = strings.ToUpper(c.Subdivisions[0].ISOCode)
		rec.RegionName = c.Subdivisions[0].Names.En
	}
	if c.Location.Latitude != nil && c.Location.Longitude != nil {
		rec.HasCoordinates = true
		rec.Latitude, rec.Longitude = *c.Location.Latitude, *c.Location.Longitude
	}
	if schema == SchemaGeoLite2City {
		// accuracy_radius is "the radius in kilometers around the specified
		// location where the IP address is likely to be". DB-IP Lite has no
		// such field.
		rec.AccuracyKm = int(c.Location.AccuracyRadius)
	}
	rec.Anycast = c.Traits.IsAnycast
	rec.Hosting = c.Traits.IsHostingProvider
	rec.ASN, rec.ASName, rec.ISP = c.Traits.ASN, c.Traits.ASOrg, c.Traits.ISP
	rec.NetworkType = maxmindNetworkType(c.Traits.UserType, c.Traits.ConnectionType)
	switch rec.NetworkType {
	case protocol.NetDatacenter:
		rec.Hosting = true
	case protocol.NetMobile:
		rec.Mobile = true
	}
	return rec, nil
}

// cleanCity drops the district DB-IP appends in parentheses, as in
// "Amsterdam (Amsterdam-Centrum)".
func cleanCity(name string) string {
	if i := strings.Index(name, " ("); i > 0 && strings.HasSuffix(name, ")") {
		name = name[:i]
	}
	return strings.TrimSpace(name)
}

// maxmindNetworkType maps traits.user_type and traits.connection_type of the
// paid MaxMind databases. Values that do not say what kind of access network
// it is (for example "traveler", "router", "search_engine_spider") give no
// hint.
func maxmindNetworkType(userType, connectionType string) protocol.NetworkType {
	switch strings.ToLower(userType) {
	case "hosting", "content_delivery_network":
		return protocol.NetDatacenter
	case "cellular":
		return protocol.NetMobile
	case "residential":
		return protocol.NetResidential
	case "business", "government", "military":
		return protocol.NetEnterprise
	case "college", "school", "library":
		return protocol.NetEducation
	}
	switch strings.ToLower(connectionType) {
	case "cellular":
		return protocol.NetMobile
	case "cable/dsl":
		return protocol.NetResidential
	case "corporate":
		return protocol.NetEnterprise
	}
	return ""
}

// ---------------------------------------------------------------------------
// ASN layout (GeoLite2 ASN, DB-IP ASN Lite, GeoIP2 ISP)
// ---------------------------------------------------------------------------

type mmASN struct {
	ASN   uint32 `maxminddb:"autonomous_system_number"`
	ASOrg string `maxminddb:"autonomous_system_organization"`
	ISP   string `maxminddb:"isp"`
}

func decodeASN(res maxminddb.Result) (Record, error) {
	var a mmASN
	if err := res.Decode(&a); err != nil {
		return Record{}, err
	}
	rec := Record{ASN: a.ASN, ASName: a.ASOrg, ISP: a.ISP}
	if a.ASN != 0 {
		rec.Prefix = res.Prefix()
	}
	return rec, nil
}

// ---------------------------------------------------------------------------
// IPinfo layout
// ---------------------------------------------------------------------------

// decodeIPinfo reads the flat IPinfo record. IPinfo Lite has country_code,
// continent_code, asn ("AS13335"), as_name and as_domain. Core and Plus add
// city, region, coordinates, radius and flags under keys of the same style;
// they are read when present. Values are decoded leniently because IPinfo
// has shipped numbers both as strings and as numbers.
func decodeIPinfo(res maxminddb.Result) (Record, error) {
	var raw map[string]any
	if err := res.Decode(&raw); err != nil {
		return Record{}, err
	}
	str := func(key string) string {
		s, _ := raw[key].(string)
		return strings.TrimSpace(s)
	}
	num := func(key string) (float64, bool) {
		switch v := raw[key].(type) {
		case float64:
			return v, true
		case float32:
			return float64(v), true
		case uint16:
			return float64(v), true
		case uint32:
			return float64(v), true
		case uint64:
			return float64(v), true
		case int32:
			return float64(v), true
		case int:
			return float64(v), true
		case uint:
			return float64(v), true
		case string:
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			return f, err == nil
		}
		return 0, false
	}
	flag := func(key string) bool {
		switch v := raw[key].(type) {
		case bool:
			return v
		case string:
			return strings.EqualFold(v, "true")
		}
		return false
	}

	rec := Record{
		Country:    strings.ToUpper(str("country_code")),
		Continent:  strings.ToUpper(str("continent_code")),
		RegionCode: strings.ToUpper(str("region_code")),
		RegionName: str("region"),
		City:       str("city"),
		Timezone:   str("timezone"),
		ASName:     str("as_name"),
		Hosting:    flag("is_hosting"),
		Mobile:     flag("is_mobile"),
		Anycast:    flag("is_anycast"),
	}
	if asn := strings.TrimPrefix(strings.ToUpper(str("asn")), "AS"); asn != "" {
		if n, err := strconv.ParseUint(asn, 10, 32); err == nil {
			rec.ASN = uint32(n)
			rec.Prefix = res.Prefix()
		}
	}
	lat, okLat := num("latitude")
	lon, okLon := num("longitude")
	if okLat && okLon {
		rec.HasCoordinates = true
		rec.Latitude, rec.Longitude = lat, lon
	}
	// radius: "Location accuracy radius in terms of kilometers" (IPinfo Plus).
	if r, ok := num("radius"); ok && r > 0 && r < 25000 {
		rec.AccuracyKm = int(r)
	}
	switch strings.ToLower(str("as_type")) {
	case "hosting":
		rec.NetworkType = protocol.NetDatacenter
		rec.Hosting = true
	case "education":
		rec.NetworkType = protocol.NetEducation
	case "business", "government":
		rec.NetworkType = protocol.NetEnterprise
	}
	// "isp" does not tell fixed from mobile access. The flags do.
	switch {
	case rec.Mobile:
		rec.NetworkType = protocol.NetMobile
	case rec.Hosting:
		rec.NetworkType = protocol.NetDatacenter
	}
	return rec, nil
}
