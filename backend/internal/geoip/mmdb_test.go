package geoip

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

var fixtureBuild = time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

func openFixture(t *testing.T, b *mmdbBuilder) *MMDB {
	t.Helper()
	path := b.write(t, filepath.Join(t.TempDir(), "fixture.mmdb"))
	db, err := OpenMMDB(MMDBConfig{Path: path, Now: func() time.Time { return fixtureBuild.Add(24 * time.Hour) }})
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestDetectSchema(t *testing.T) {
	tests := []struct {
		databaseType string
		want         Schema
		vendor       string
		ok           bool
	}{
		// Types read from real files on 2026-12-03.
		{"DBIP-City-Lite", SchemaDBIPCity, SourceDBIP, true},
		{"DBIP-ASN-Lite (compat=GeoLite2-ASN)", SchemaDBIPASN, SourceDBIP, true},
		{"GeoLite2-City", SchemaGeoLite2City, SourceMaxMind, true},
		{"GeoLite2-ASN", SchemaGeoLite2ASN, SourceMaxMind, true},
		{"ipinfo bundle_location_lite_sample.mmdb", SchemaIPinfoLite, SourceIPinfo, true},
		// Related products with the same layout.
		{"DBIP-Country-Lite", SchemaDBIPCity, SourceDBIP, true},
		{"GeoLite2-Country", SchemaGeoLite2City, SourceMaxMind, true},
		{"GeoIP2-City", SchemaGeoLite2City, SourceMaxMind, true},
		{"GeoIP2-ISP", SchemaGeoLite2ASN, SourceMaxMind, true},
		{"ipinfo bundle_location_core_sample.mmdb", SchemaIPinfoLite, SourceIPinfo, true},
		{"GeoIP2-Anonymous-IP", "", "", false},
		{"something else", "", "", false},
		{"", "", "", false},
	}
	for _, tt := range tests {
		got, ok := DetectSchema(tt.databaseType)
		if got != tt.want || ok != tt.ok {
			t.Errorf("DetectSchema(%q) = %q, %v; want %q, %v", tt.databaseType, got, ok, tt.want, tt.ok)
		}
		if got.Vendor() != tt.vendor {
			t.Errorf("DetectSchema(%q).Vendor() = %q, want %q", tt.databaseType, got.Vendor(), tt.vendor)
		}
	}
}

func TestMMDBSchemaMapping(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		db     *mmdbBuilder
		ip     string
		vendor string
		want   Record
	}{
		{
			name: "DB-IP City Lite",
			db: newMMDB("DBIP-City-Lite", fixtureBuild.Unix()).
				add("193.0.0.0/21", dbipCityRecord("EU", "NL", "North Holland", "Amsterdam (Amsterdam-Centrum)", 52.3717, 4.88519)),
			ip:     "193.0.6.139",
			vendor: SourceDBIP,
			want: Record{
				Country: "NL", Continent: "EU", RegionName: "North Holland", City: "Amsterdam",
				HasCoordinates: true, Latitude: 52.3717, Longitude: 4.88519,
			},
		},
		{
			name: "DB-IP City Lite IPv6",
			db: newMMDB("DBIP-City-Lite", fixtureBuild.Unix()).
				add("2001:67c:2e8::/48", dbipCityRecord("EU", "NL", "North Holland", "Amsterdam", 52.3676, 4.90414)),
			ip:     "2001:67c:2e8:22::c100:68b",
			vendor: SourceDBIP,
			want: Record{
				Country: "NL", Continent: "EU", RegionName: "North Holland", City: "Amsterdam",
				HasCoordinates: true, Latitude: 52.3676, Longitude: 4.90414,
			},
		},
		{
			name: "DB-IP ASN Lite",
			db: newMMDB("DBIP-ASN-Lite (compat=GeoLite2-ASN)", fixtureBuild.Unix()).
				add("193.0.0.0/21", asnRecord(3333, "Reseaux IP Europeens Network Coordination Centre (RIPE NCC)")),
			ip:     "193.0.6.139",
			vendor: SourceDBIP,
			want: Record{
				ASN: 3333, ASName: "Reseaux IP Europeens Network Coordination Centre (RIPE NCC)",
				Prefix: netip.MustParsePrefix("193.0.0.0/21"),
			},
		},
		{
			name: "GeoLite2 City",
			db: newMMDB("GeoLite2-City", fixtureBuild.Unix()).
				add("81.2.69.142/31", geoliteCityRecord("EU", "GB", "ENG", "England", "London", 51.5142, -0.0931, 10, "Europe/London")),
			ip:     "81.2.69.142",
			vendor: SourceMaxMind,
			want: Record{
				Country: "GB", Continent: "EU", RegionCode: "ENG", RegionName: "England", City: "London",
				Timezone: "Europe/London", HasCoordinates: true, Latitude: 51.5142, Longitude: -0.0931, AccuracyKm: 10,
			},
		},
		{
			name: "GeoLite2 City, country only",
			db: newMMDB("GeoLite2-City", fixtureBuild.Unix()).
				add("2001:218::/32", geoliteCityRecord("AS", "JP", "", "", "", 35.68536, 139.75309, 100, "Asia/Tokyo")),
			ip:     "2001:218::1",
			vendor: SourceMaxMind,
			want: Record{
				Country: "JP", Continent: "AS", Timezone: "Asia/Tokyo",
				HasCoordinates: true, Latitude: 35.68536, Longitude: 139.75309, AccuracyKm: 100,
			},
		},
		{
			name: "GeoLite2 ASN",
			db: newMMDB("GeoLite2-ASN", fixtureBuild.Unix()).
				add("1.128.0.0/11", asnRecord(1221, "Telstra Pty Ltd")),
			ip:     "1.128.0.1",
			vendor: SourceMaxMind,
			want:   Record{ASN: 1221, ASName: "Telstra Pty Ltd", Prefix: netip.MustParsePrefix("1.128.0.0/11")},
		},
		{
			name: "IPinfo Lite",
			db: newMMDB("ipinfo bundle_location_lite.mmdb", fixtureBuild.Unix()).
				add("1.0.0.0/24", ipinfoLiteRecord("OC", "AU", "AS13335", "Cloudflare, Inc.", "cloudflare.com")),
			ip:     "1.0.0.1",
			vendor: SourceIPinfo,
			want: Record{
				Country: "AU", Continent: "OC", ASN: 13335, ASName: "Cloudflare, Inc.",
				Prefix: netip.MustParsePrefix("1.0.0.0/24"),
			},
		},
		{
			name: "IPinfo Lite without ASN",
			db: newMMDB("ipinfo bundle_location_lite.mmdb", fixtureBuild.Unix()).
				add("1.0.1.0/24", ipinfoLiteRecord("AS", "CN", "", "", "")),
			ip:     "1.0.1.1",
			vendor: SourceIPinfo,
			want:   Record{Country: "CN", Continent: "AS"},
		},
		{
			// Shape of the public IPinfo Core sample: flags and coordinates
			// as native types.
			name: "IPinfo Core",
			db: newMMDB("ipinfo bundle_location_core.mmdb", fixtureBuild.Unix()).
				add("1.0.0.0/31", map[string]any{
					"as_domain": "cloudflare.com", "as_name": "Cloudflare, Inc.", "as_type": "hosting", "asn": "AS13335",
					"city": "Sydney", "continent": "Oceania", "continent_code": "OC", "country": "Australia",
					"country_code": "AU", "is_anonymous": false, "is_anycast": true, "is_hosting": true,
					"is_mobile": false, "is_satellite": false, "latitude": -33.86785, "longitude": 151.20732,
					"postal_code": "1001", "region": "New South Wales", "region_code": "NSW",
					"timezone": "Australia/Sydney", "radius": uint32(5000),
				}),
			ip:     "1.0.0.1",
			vendor: SourceIPinfo,
			want: Record{
				Country: "AU", Continent: "OC", RegionCode: "NSW", RegionName: "New South Wales", City: "Sydney",
				Timezone: "Australia/Sydney", HasCoordinates: true, Latitude: -33.86785, Longitude: 151.20732,
				AccuracyKm: 5000, ASN: 13335, ASName: "Cloudflare, Inc.", Prefix: netip.MustParsePrefix("1.0.0.0/31"),
				Hosting: true, Anycast: true, NetworkType: protocol.NetDatacenter,
			},
		},
		{
			// GeoIP2 Enterprise carries traits; GeoLite2 does not.
			name: "MaxMind traits",
			db: newMMDB("GeoIP2-Enterprise", fixtureBuild.Unix()).
				add("203.0.112.0/24", map[string]any{
					"country": map[string]any{"iso_code": "DE"},
					"traits": map[string]any{
						"user_type": "cellular", "autonomous_system_number": uint32(64500),
						"autonomous_system_organization": "Example Mobile", "isp": "Example", "is_anycast": false,
					},
				}),
			ip:     "203.0.112.9",
			vendor: SourceMaxMind,
			want: Record{
				Country: "DE", ASN: 64500, ASName: "Example Mobile", ISP: "Example",
				Mobile: true, NetworkType: protocol.NetMobile,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := openFixture(t, tt.db)
			if db.Name() != tt.vendor {
				t.Errorf("Name() = %q, want %q", db.Name(), tt.vendor)
			}
			got, err := db.Lookup(ctx, addr(tt.ip))
			if err != nil {
				t.Fatalf("Lookup: %v", err)
			}
			if got != tt.want {
				t.Errorf("record mismatch\n got  %+v\n want %+v", got, tt.want)
			}
			if attr, ok := db.Attribution(); !ok || attr.Source != tt.vendor || !attr.Required || attr.Text == "" {
				t.Errorf("Attribution() = %+v, %v", attr, ok)
			}
		})
	}
}

func TestMMDBNotFound(t *testing.T) {
	db := openFixture(t, newMMDB("DBIP-ASN-Lite (compat=GeoLite2-ASN)", fixtureBuild.Unix()).
		add("193.0.0.0/21", asnRecord(3333, "RIPE NCC")).
		add("198.51.100.0/24", asnRecord(0, "")))
	for _, ip := range []string{"8.8.8.8", "2001:db8::1", "198.51.100.7"} {
		if _, err := db.Lookup(context.Background(), addr(ip)); !errors.Is(err, ErrNotFound) {
			t.Errorf("Lookup(%s) error = %v, want ErrNotFound", ip, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := db.Lookup(ctx, addr("193.0.6.139")); !errors.Is(err, context.Canceled) {
		t.Errorf("Lookup with cancelled context: %v", err)
	}
}

func TestOpenMMDBRejectsUnknownAndBroken(t *testing.T) {
	dir := t.TempDir()
	unknown := newMMDB("Some-Other-Database", fixtureBuild.Unix()).add("193.0.0.0/21", asnRecord(1, "x")).
		write(t, filepath.Join(dir, "unknown.mmdb"))
	if _, err := OpenMMDB(MMDBConfig{Path: unknown}); err == nil || !strings.Contains(err.Error(), "unsupported database type") {
		t.Errorf("unknown type: %v", err)
	}
	broken := filepath.Join(dir, "broken.mmdb")
	if err := os.WriteFile(broken, []byte("<html>not a database</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenMMDB(MMDBConfig{Path: broken}); err == nil {
		t.Error("broken file opened")
	}
	if _, err := OpenMMDB(MMDBConfig{Path: filepath.Join(dir, "missing.mmdb")}); err == nil {
		t.Error("missing file opened")
	}
}

func TestMMDBHotReload(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "asn.mmdb")
	newMMDB("GeoLite2-ASN", fixtureBuild.Unix()).add("193.0.0.0/21", asnRecord(3333, "old")).write(t, path)

	now := fixtureBuild.Add(time.Hour)
	db, err := OpenMMDB(MMDBConfig{Path: path, ReloadCheck: 30 * time.Second, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lookup := func() string {
		t.Helper()
		rec, err := db.Lookup(ctx, addr("193.0.6.139"))
		if err != nil {
			t.Fatalf("Lookup: %v", err)
		}
		return rec.ASName
	}
	if got := lookup(); got != "old" {
		t.Fatalf("before reload: %q", got)
	}

	replace := func(b *mmdbBuilder, raw []byte) {
		t.Helper()
		if b != nil {
			raw = b.bytes()
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		// File systems with coarse timestamps would hide a quick rewrite of
		// the same size.
		stamp := now.Add(time.Minute)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}

	replace(newMMDB("GeoLite2-ASN", fixtureBuild.Add(24*time.Hour).Unix()).add("193.0.0.0/21", asnRecord(3333, "new")), nil)
	if got := lookup(); got != "old" {
		t.Errorf("reloaded before the check interval passed: %q", got)
	}
	now = now.Add(31 * time.Second)
	if got := lookup(); got != "new" {
		t.Errorf("after reload: %q, want new", got)
	}
	if !db.Build().Equal(fixtureBuild.Add(24 * time.Hour)) {
		t.Errorf("Build() = %v", db.Build())
	}

	// A broken replacement must not take the working database away.
	replace(nil, []byte("truncated download"))
	now = now.Add(31 * time.Second)
	if got := lookup(); got != "new" {
		t.Errorf("after broken replacement: %q, want new", got)
	}
	if h := db.Health(); h.Status != HealthDegraded || h.LastError == "" {
		t.Errorf("health after broken replacement = %+v", h)
	}

	// And a good file afterwards is picked up again.
	replace(newMMDB("GeoLite2-ASN", fixtureBuild.Add(48*time.Hour).Unix()).add("193.0.0.0/21", asnRecord(3333, "newest")), nil)
	now = now.Add(31 * time.Second)
	if got := lookup(); got != "newest" {
		t.Errorf("after recovery: %q, want newest", got)
	}
	if h := db.Health(); h.Status != HealthOK {
		t.Errorf("health after recovery = %+v", h)
	}
}

func TestMMDBHealthStale(t *testing.T) {
	path := newMMDB("DBIP-City-Lite", fixtureBuild.Unix()).
		add("193.0.0.0/21", dbipCityRecord("EU", "NL", "", "Amsterdam", 52.37, 4.89)).
		write(t, filepath.Join(t.TempDir(), "city.mmdb"))
	now := fixtureBuild.Add(24 * time.Hour)
	db, err := OpenMMDB(MMDBConfig{Path: path, ReloadCheck: -1, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if h := db.Health(); h.Status != HealthOK || !h.DatabaseBuild.Equal(fixtureBuild) {
		t.Errorf("fresh database: %+v", h)
	}
	now = fixtureBuild.Add(80 * 24 * time.Hour)
	if h := db.Health(); h.Status != HealthDegraded || !strings.Contains(h.LastError, "older than 75 days") {
		t.Errorf("stale database: %+v", h)
	}
	_ = db.Close()
	if h := db.Health(); h.Status != HealthFailing {
		t.Errorf("closed database: %+v", h)
	}
	if _, err := db.Lookup(context.Background(), addr("193.0.6.139")); !errors.Is(err, ErrUnavailable) {
		t.Errorf("lookup on closed database: %v", err)
	}
}

// TestRealSampleDatabases checks the mappings against real files when a
// directory with them is given. The files are not part of the repository:
// the vendors' licenses do not allow that for all of them. Expected names:
// dbip-city.mmdb, dbip-asn.mmdb (DB-IP Lite downloads), geolite2-city.mmdb,
// geolite2-asn.mmdb (MaxMind-DB test data), ipinfo-lite.mmdb (IPinfo sample).
func TestRealSampleDatabases(t *testing.T) {
	dir := os.Getenv("NETPULSE_TEST_GEOIP_SAMPLES")
	if dir == "" {
		t.Skip("NETPULSE_TEST_GEOIP_SAMPLES not set")
	}
	ctx := context.Background()
	tests := []struct {
		file   string
		schema Schema
		ip     string
		check  func(t *testing.T, r Record)
	}{
		{"dbip-city.mmdb", SchemaDBIPCity, "193.0.6.139", func(t *testing.T, r Record) {
			if r.Country != "NL" || r.Continent != "EU" || r.City != "Amsterdam" || !r.HasCoordinates || r.RegionName == "" {
				t.Errorf("unexpected record %+v", r)
			}
		}},
		{"dbip-asn.mmdb", SchemaDBIPASN, "193.0.6.139", func(t *testing.T, r Record) {
			if r.ASN != 3333 || r.ASName == "" || !r.Prefix.Contains(addr("193.0.6.139")) {
				t.Errorf("unexpected record %+v", r)
			}
		}},
		{"geolite2-city.mmdb", SchemaGeoLite2City, "81.2.69.142", func(t *testing.T, r Record) {
			if r.Country != "GB" || r.City != "London" || r.RegionCode != "ENG" || r.AccuracyKm != 10 || r.Timezone != "Europe/London" {
				t.Errorf("unexpected record %+v", r)
			}
		}},
		{"geolite2-asn.mmdb", SchemaGeoLite2ASN, "1.128.0.1", func(t *testing.T, r Record) {
			if r.ASN != 1221 || r.ASName != "Telstra Pty Ltd" {
				t.Errorf("unexpected record %+v", r)
			}
		}},
		{"ipinfo-lite.mmdb", SchemaIPinfoLite, "1.0.0.1", func(t *testing.T, r Record) {
			if r.Country != "AU" || r.Continent != "OC" || r.ASN != 13335 || r.ASName != "Cloudflare, Inc." {
				t.Errorf("unexpected record %+v", r)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			path := filepath.Join(dir, tt.file)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", tt.file)
			}
			db, err := OpenMMDB(MMDBConfig{Path: path, ReloadCheck: -1})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if db.Schema() != tt.schema {
				t.Fatalf("schema %q, want %q (database type %q)", db.Schema(), tt.schema, db.DatabaseType())
			}
			rec, err := db.Lookup(ctx, addr(tt.ip))
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s %s: %+v", db.DatabaseType(), tt.ip, rec)
			tt.check(t, rec)
		})
	}
}
