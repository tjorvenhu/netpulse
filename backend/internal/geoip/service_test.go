package geoip

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestConfigFromEnvDefaults(t *testing.T) {
	cfg, err := ConfigFromEnv(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Dir != filepath.Join("data", "geoip") || !cfg.AutoDownload || len(cfg.Databases) != 0 || len(cfg.Order) != 0 ||
		cfg.RIPEstatMode != RoutingFallback || cfg.RIPEstatSourceApp != "netpulse" || cfg.RIPEstatDailyLimit != 1000 ||
		cfg.UserAgent != DefaultUserAgent || cfg.MaxMindAccountID != "" || cfg.IPinfoToken != "" || cfg.PeeringDBAPIKey != "" {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestConfigFromEnv(t *testing.T) {
	cfg, err := ConfigFromEnv(env(map[string]string{
		"NETPULSE_GEOIP_DIR":            "/var/lib/netpulse/geoip",
		"NETPULSE_GEOIP_AUTO_DOWNLOAD":  "false",
		"NETPULSE_GEOIP_DATABASES":      " /db/GeoLite2-City.mmdb , /db/GeoLite2-ASN.mmdb ,",
		"NETPULSE_GEOIP_ORDER":          "DBIP, maxmind",
		"NETPULSE_MAXMIND_ACCOUNT_ID":   "123456",
		"NETPULSE_MAXMIND_LICENSE_KEY":  "key",
		"NETPULSE_IPINFO_TOKEN":         "token",
		"NETPULSE_RIPESTAT_MODE":        "CrossCheck",
		"NETPULSE_RIPESTAT_SOURCEAPP":   "netpulse-example-org",
		"NETPULSE_RIPESTAT_DAILY_LIMIT": "250",
		"NETPULSE_PEERINGDB_API_KEY":    "pdb-key",
		"NETPULSE_REPOSITORY_URL":       "https://example.org/netpulse",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Dir != "/var/lib/netpulse/geoip" || cfg.AutoDownload ||
		!slices.Equal(cfg.Databases, []string{"/db/GeoLite2-City.mmdb", "/db/GeoLite2-ASN.mmdb"}) ||
		!slices.Equal(cfg.Order, []string{SourceDBIP, SourceMaxMind}) ||
		cfg.MaxMindAccountID != "123456" || cfg.MaxMindLicenseKey != "key" || cfg.IPinfoToken != "token" ||
		cfg.RIPEstatMode != RoutingCrossCheck || cfg.RIPEstatSourceApp != "netpulse-example-org" ||
		cfg.RIPEstatDailyLimit != 250 || cfg.PeeringDBAPIKey != "pdb-key" ||
		cfg.UserAgent != "netpulse-geoip/1 (+https://example.org/netpulse)" {
		t.Errorf("config = %+v", cfg)
	}

	invalid := []map[string]string{
		{"NETPULSE_GEOIP_AUTO_DOWNLOAD": "sometimes"},
		{"NETPULSE_GEOIP_ORDER": "dbip,geoplugin"},
		{"NETPULSE_MAXMIND_ACCOUNT_ID": "123456"},
		{"NETPULSE_MAXMIND_LICENSE_KEY": "key"},
		{"NETPULSE_RIPESTAT_MODE": "always"},
		{"NETPULSE_RIPESTAT_SOURCEAPP": "net pulse"},
		{"NETPULSE_RIPESTAT_DAILY_LIMIT": "many"},
		{"NETPULSE_RIPESTAT_DAILY_LIMIT": "0"},
	}
	for _, values := range invalid {
		if _, err := ConfigFromEnv(env(values)); err == nil {
			t.Errorf("no error for %v", values)
		}
	}
	for _, v := range []string{"true", "1", "TRUE", "false", "0"} {
		if _, err := ConfigFromEnv(env(map[string]string{"NETPULSE_GEOIP_AUTO_DOWNLOAD": v})); err != nil {
			t.Errorf("NETPULSE_GEOIP_AUTO_DOWNLOAD=%s rejected: %v", v, err)
		}
	}
}

// TestServiceEndToEnd wires everything the way the controller does, with
// database files instead of downloads and a local stand-in for RIPEstat.
func TestServiceEndToEnd(t *testing.T) {
	dir := t.TempDir()
	clock := newFakeClock()
	city := newMMDB("GeoLite2-City", clock.Now().Unix()).
		add("193.0.0.0/21", geoliteCityRecord("EU", "NL", "NH", "North Holland", "Amsterdam", 52.3759, 4.8975, 20, "Europe/Amsterdam")).
		add("2001:67c:2e8::/48", geoliteCityRecord("EU", "NL", "NH", "North Holland", "Amsterdam", 52.3759, 4.8975, 50, "Europe/Amsterdam")).
		write(t, filepath.Join(dir, "GeoLite2-City.mmdb"))
	dbipCity := newMMDB("DBIP-City-Lite", clock.Now().Unix()).
		add("193.0.0.0/21", dbipCityRecord("EU", "NL", "North Holland", "Amsterdam (Amsterdam-Centrum)", 52.3717, 4.88519)).
		write(t, filepath.Join(dir, "dbip-city.mmdb"))
	dbipASN := newMMDB("DBIP-ASN-Lite (compat=GeoLite2-ASN)", clock.Now().Unix()).
		add("193.0.0.0/21", asnRecord(3333, "Reseaux IP Europeens Network Coordination Centre (RIPE NCC)")).
		write(t, filepath.Join(dir, "dbip-asn.mmdb"))

	ripe := newRIPEServer(t)
	cfg, err := ConfigFromEnv(env(map[string]string{
		"NETPULSE_GEOIP_DIR":           dir,
		"NETPULSE_GEOIP_AUTO_DOWNLOAD": "false",
		"NETPULSE_GEOIP_DATABASES":     strings.Join([]string{dbipASN, dbipCity, city}, ","),
		"NETPULSE_RIPESTAT_MODE":       "crosscheck",
	}))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(cfg, Deps{Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	// Point the RIPEstat client at the stand-in.
	svc.RIPEstat.cfg.BaseURL = ripe.srv.URL
	var resolver Resolver = svc
	ctx := context.Background()

	info, err := resolver.Lookup(ctx, addr("193.0.6.139"))
	if err != nil {
		t.Fatal(err)
	}
	want := Info{
		IP:      addr("193.0.6.139"),
		Country: "NL", Continent: "EU", RegionCode: "NH", RegionName: "North Holland", City: "Amsterdam",
		Timezone: "Europe/Amsterdam", HasCoordinates: true, Latitude: 52.3759, Longitude: 4.8975,
		AccuracyKm: 20,
		Confidence: 0.85, // 0.65 for a 20 km radius, +0.20 because DB-IP names the same city
		Source:     SourceMaxMind,
		ASN:        3333, ASName: "Reseaux IP Europeens Network Coordination Centre (RIPE NCC)",
		Prefix:      netip.MustParsePrefix("193.0.0.0/21"),
		NetworkType: protocol.NetUnknown,
		Sources:     []string{SourceMaxMind, SourceDBIP, SourceRIPEstat},
	}
	if info.Country != want.Country || info.City != want.City || info.RegionCode != want.RegionCode ||
		info.Timezone != want.Timezone || info.AccuracyKm != want.AccuracyKm || info.Confidence != want.Confidence ||
		info.Source != want.Source || info.ASN != want.ASN || info.ASName != want.ASName || info.Prefix != want.Prefix ||
		info.NetworkType != want.NetworkType || !slices.Equal(info.Sources, want.Sources) || info.Hosting || info.Anycast {
		t.Errorf("Lookup\n got  %+v\n want %+v", info, want)
	}

	// IPv6: only GeoLite2 knows the address, RIPEstat supplies the network.
	v6, err := svc.LookupWithHints(ctx, addr("2001:67c:2e8:22::c100:68b"), Hints{CGNAT: true})
	if err != nil {
		t.Fatal(err)
	}
	if v6.City != "Amsterdam" || v6.Confidence != 0.30 || v6.ASN != 3333 || v6.Prefix != netip.MustParsePrefix("2001:67c:2e8::/48") ||
		!slices.Equal(v6.Sources, []string{SourceMaxMind, SourceRIPEstat}) {
		t.Errorf("IPv6 lookup = %+v", v6)
	}

	if _, err := svc.Lookup(ctx, addr("192.168.1.1")); !errors.Is(err, ErrNotFound) {
		t.Errorf("private address: %v", err)
	}
	before := ripe.count()
	if _, err := svc.Lookup(ctx, addr("10.20.30.40")); !errors.Is(err, ErrNotFound) || ripe.count() != before {
		t.Errorf("private address reached RIPEstat: %v", err)
	}

	var sources []string
	for _, a := range svc.Attributions() {
		sources = append(sources, a.Source)
	}
	if !slices.Equal(sources, []string{SourceMaxMind, SourceDBIP, SourceRIPEstat}) {
		t.Errorf("attributions = %v", sources)
	}
	health := svc.Health()
	if len(health) != 4 {
		t.Fatalf("health = %+v", health)
	}
	for _, h := range health {
		if h.Status != HealthOK {
			t.Errorf("health of %s = %+v", h.Provider, h)
		}
	}
	if _, err := svc.SyncNetworks(ctx); !errors.Is(err, ErrNoDatabase) {
		t.Errorf("SyncNetworks without a pool: %v", err)
	}
}

func TestServiceWithoutRouting(t *testing.T) {
	dir := t.TempDir()
	newMMDB("DBIP-City-Lite", newFakeClock().Now().Unix()).
		add("193.0.0.0/21", dbipCityRecord("EU", "NL", "North Holland", "Amsterdam", 52.3717, 4.88519)).
		write(t, filepath.Join(dir, "city.mmdb"))
	svc, err := New(Config{Dir: dir, RIPEstatMode: RoutingOff}, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if svc.RIPEstat != nil {
		t.Error("RIPEstat client built although the mode is off")
	}
	info, err := svc.Lookup(context.Background(), addr("193.0.6.139"))
	if err != nil || info.City != "Amsterdam" || info.Confidence != 0.50 || info.ASN != 0 {
		t.Errorf("Lookup = %+v, %v", info, err)
	}
	if a := svc.Attributions(); len(a) != 1 || a[0].Source != SourceDBIP {
		t.Errorf("attributions = %+v", a)
	}
}
