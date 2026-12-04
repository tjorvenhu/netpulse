package geoip

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// fakeProvider answers every address with the same record.
type fakeProvider struct {
	name  string
	rec   Record
	err   error
	calls atomic.Int32
}

func (p *fakeProvider) Name() string { return p.name }

func (p *fakeProvider) Lookup(ctx context.Context, _ netip.Addr) (Record, error) {
	p.calls.Add(1)
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if p.err != nil {
		return Record{}, p.err
	}
	return p.rec, nil
}

func (p *fakeProvider) Health() Health {
	return Health{Provider: p.name, Status: HealthOK}
}

func (p *fakeProvider) Attribution() (Attribution, bool) { return AttributionFor(p.name) }

func provider(name string, rec Record) *fakeProvider { return &fakeProvider{name: name, rec: rec} }

var (
	frankfurt = Record{Country: "DE", Continent: "EU", RegionName: "Hesse", City: "Frankfurt am Main",
		HasCoordinates: true, Latitude: 50.1109, Longitude: 8.6821}
	frankfurtMM = Record{Country: "DE", Continent: "EU", RegionCode: "HE", RegionName: "Hesse", City: "Frankfurt am Main",
		Timezone: "Europe/Berlin", HasCoordinates: true, Latitude: 50.1188, Longitude: 8.6843, AccuracyKm: 10}
	offenbach = Record{Country: "DE", Continent: "EU", RegionName: "Hesse", City: "Offenbach",
		HasCoordinates: true, Latitude: 50.1006, Longitude: 8.7665}
	berlin = Record{Country: "DE", Continent: "EU", RegionName: "Berlin", City: "Berlin",
		HasCoordinates: true, Latitude: 52.5200, Longitude: 13.4050}
	amsterdam = Record{Country: "NL", Continent: "EU", RegionName: "North Holland", City: "Amsterdam",
		HasCoordinates: true, Latitude: 52.3676, Longitude: 4.9041}
	germany = Record{Country: "DE", Continent: "EU"}
	hesse   = Record{Country: "DE", Continent: "EU", RegionCode: "HE", RegionName: "Hesse"}
)

func withRadius(r Record, km int) Record { r.AccuracyKm = km; return r }

func newTestChain(mutate func(*ChainConfig), providers ...Provider) *Chain {
	cfg := ChainConfig{Providers: providers}
	if mutate != nil {
		mutate(&cfg)
	}
	return NewChain(cfg)
}

var publicIP = netip.MustParseAddr("193.0.6.139")

func TestChainRefusesNonPublicAddressesWithoutAsking(t *testing.T) {
	db := provider(SourceDBIP, frankfurt)
	routing := provider(SourceRIPEstat, Record{ASN: 3333})
	c := newTestChain(func(cfg *ChainConfig) {
		cfg.Routing = routing
		cfg.RoutingMode = RoutingCrossCheck
	}, db)
	for _, ip := range []string{
		"10.0.0.1", "192.168.1.10", "172.20.1.1", "127.0.0.1", "169.254.1.1", "100.64.3.4",
		"192.0.2.1", "198.18.5.5", "224.0.0.1", "0.0.0.0", "::1", "fe80::1", "fd00::1", "2001:db8::1",
		"::ffff:192.168.1.1",
	} {
		info, err := c.Lookup(context.Background(), addr(ip))
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("Lookup(%s) error = %v, want ErrNotFound", ip, err)
		}
		if info.NetworkType != protocol.NetUnknown || info.Country != "" || info.IP != addr(ip).Unmap() {
			t.Errorf("Lookup(%s) info = %+v", ip, info)
		}
	}
	if _, err := c.Lookup(context.Background(), netip.Addr{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Lookup(invalid) error = %v", err)
	}
	if db.calls.Load() != 0 || routing.calls.Load() != 0 {
		t.Errorf("providers were asked: database %d, routing %d", db.calls.Load(), routing.calls.Load())
	}
}

func TestChainConfidence(t *testing.T) {
	mobile := frankfurt
	mobile.Mobile = true
	tests := []struct {
		name         string
		providers    []Provider
		hints        Hints
		ip           string
		wantConf     float64
		wantAccuracy int
		wantSource   string
		wantCity     string
	}{
		{
			name:      "one database, city without radius",
			providers: []Provider{provider(SourceDBIP, frankfurt)},
			wantConf:  0.50, wantSource: SourceDBIP, wantCity: "Frankfurt am Main",
		},
		{
			name:      "one database, city with 10 km radius",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM)},
			wantConf:  0.70, wantAccuracy: 10, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "radius 50 km",
			providers: []Provider{provider(SourceMaxMind, withRadius(frankfurtMM, 50))},
			wantConf:  0.55, wantAccuracy: 50, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "radius 200 km",
			providers: []Provider{provider(SourceMaxMind, withRadius(frankfurtMM, 200))},
			wantConf:  0.35, wantAccuracy: 200, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "radius 1000 km",
			providers: []Provider{provider(SourceMaxMind, withRadius(frankfurtMM, 1000))},
			wantConf:  0.25, wantAccuracy: 1000, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "two databases agree on the city",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, frankfurt)},
			wantConf:  0.90, wantAccuracy: 10, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "two databases agree, primary without radius",
			providers: []Provider{provider(SourceDBIP, frankfurt), provider(SourceMaxMind, frankfurtMM)},
			wantConf:  0.70, wantSource: SourceDBIP, wantCity: "Frankfurt am Main",
		},
		{
			name: "three databases agree",
			providers: []Provider{provider(SourceDBIP, frankfurt), provider(SourceMaxMind, frankfurtMM),
				provider(SourceIPinfo, frankfurt)},
			wantConf: 0.80, wantSource: SourceDBIP, wantCity: "Frankfurt am Main",
		},
		{
			name:      "confidence never reaches certainty",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, frankfurt), provider(SourceIPinfo, frankfurt)},
			wantConf:  0.95, wantAccuracy: 10, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "neighbouring town within 50 km counts as agreement",
			providers: []Provider{provider(SourceDBIP, frankfurt), provider(SourceMaxMind, offenbach)},
			wantConf:  0.70, wantSource: SourceDBIP, wantCity: "Frankfurt am Main",
		},
		{
			name:      "two databases of one vendor are not independent",
			providers: []Provider{provider(SourceDBIP, frankfurt), provider(SourceDBIP, frankfurt)},
			wantConf:  0.50, wantSource: SourceDBIP, wantCity: "Frankfurt am Main",
		},
		{
			name:      "second database only confirms the country",
			providers: []Provider{provider(SourceDBIP, frankfurt), provider(SourceIPinfo, germany)},
			wantConf:  0.55, wantSource: SourceDBIP, wantCity: "Frankfurt am Main",
		},
		{
			name:      "the more precise database is the primary, whatever the order",
			providers: []Provider{provider(SourceIPinfo, germany), provider(SourceDBIP, frankfurt)},
			wantConf:  0.55, wantSource: SourceDBIP, wantCity: "Frankfurt am Main",
		},
		{
			name:      "databases disagree on the city",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, berlin)},
			wantConf:  0.50, wantAccuracy: 423, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "databases disagree on the city, no radius",
			providers: []Provider{provider(SourceDBIP, frankfurt), provider(SourceMaxMind, berlin)},
			wantConf:  0.30, wantAccuracy: 424, wantSource: SourceDBIP, wantCity: "Frankfurt am Main",
		},
		{
			name:      "one agrees, one disagrees",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, frankfurt), provider(SourceIPinfo, berlin)},
			wantConf:  0.70, wantAccuracy: 423, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "databases disagree on the country",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, amsterdam)},
			wantConf:  0.30, wantAccuracy: 363, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "country clash outweighs agreement",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, frankfurt), provider(SourceIPinfo, Record{Country: "US"})},
			wantConf:  0.30, wantAccuracy: 10, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "country only",
			providers: []Provider{provider(SourceIPinfo, germany)},
			wantConf:  0.80, wantSource: SourceIPinfo,
		},
		{
			name:      "country only, two vendors agree",
			providers: []Provider{provider(SourceIPinfo, germany), provider(SourceDBIP, germany)},
			wantConf:  0.95, wantSource: SourceIPinfo,
		},
		{
			name:      "country only, vendors disagree",
			providers: []Provider{provider(SourceIPinfo, germany), provider(SourceDBIP, Record{Country: "AT"})},
			wantConf:  0.30, wantSource: SourceIPinfo,
		},
		{
			name:      "region only",
			providers: []Provider{provider(SourceMaxMind, hesse)},
			wantConf:  0.60, wantSource: SourceMaxMind,
		},
		{
			name:      "region, second vendor names another region",
			providers: []Provider{provider(SourceMaxMind, hesse), provider(SourceIPinfo, Record{Country: "DE", RegionCode: "BY", RegionName: "Bavaria"})},
			wantConf:  0.40, wantSource: SourceMaxMind,
		},
		{
			name:      "mobile network flagged by the database: city is not trusted",
			providers: []Provider{provider(SourceMaxMind, withRadius(mobile, 10)), provider(SourceDBIP, frankfurt)},
			wantConf:  0.25, wantAccuracy: 10, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "node reports a cellular uplink",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, frankfurt)},
			hints:     Hints{Mobile: true},
			wantConf:  0.25, wantAccuracy: 10, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "node behind carrier-grade NAT",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, frankfurt)},
			hints:     Hints{CGNAT: true},
			wantConf:  0.30, wantAccuracy: 10, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
		{
			name:      "mobile hint does not touch a country-level answer",
			providers: []Provider{provider(SourceIPinfo, germany)},
			hints:     Hints{Mobile: true, CGNAT: true},
			wantConf:  0.80, wantSource: SourceIPinfo,
		},
		{
			name:      "anycast address",
			providers: []Provider{provider(SourceMaxMind, frankfurtMM), provider(SourceDBIP, frankfurt)},
			ip:        "1.1.1.1",
			wantConf:  0.10, wantAccuracy: 0, wantSource: SourceMaxMind, wantCity: "Frankfurt am Main",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := publicIP
			if tt.ip != "" {
				ip = addr(tt.ip)
			}
			info, err := newTestChain(nil, tt.providers...).LookupWithHints(context.Background(), ip, tt.hints)
			if err != nil {
				t.Fatal(err)
			}
			if info.Confidence != tt.wantConf {
				t.Errorf("Confidence = %v, want %v", info.Confidence, tt.wantConf)
			}
			if info.AccuracyKm != tt.wantAccuracy {
				t.Errorf("AccuracyKm = %d, want %d", info.AccuracyKm, tt.wantAccuracy)
			}
			if info.Source != tt.wantSource || info.City != tt.wantCity || info.Country != "DE" {
				t.Errorf("location = %s/%s from %q, want DE/%s from %q", info.Country, info.City, info.Source, tt.wantCity, tt.wantSource)
			}
		})
	}
}

func TestChainMerge(t *testing.T) {
	asnDB := provider(SourceDBIP, Record{ASN: 3320, ASName: "Deutsche Telekom AG", Prefix: netip.MustParsePrefix("193.0.0.0/21")})
	c := newTestChain(nil,
		provider(SourceDBIP, frankfurt), asnDB,
		provider(SourceMaxMind, frankfurtMM),
		provider(SourceMaxMind, Record{ASN: 64999, ASName: "ignored, the first ASN wins"}),
		provider(SourceIPinfo, Record{Country: "DE", Continent: "EU", ASN: 3320, ASName: "ignored"}),
	)
	info, err := c.Lookup(context.Background(), addr("::ffff:193.0.6.139"))
	if err != nil {
		t.Fatal(err)
	}
	want := Info{
		IP:      publicIP,
		Country: "DE", Continent: "EU", RegionCode: "HE", RegionName: "Hesse", City: "Frankfurt am Main",
		Timezone:       "Europe/Berlin", // filled from MaxMind, which names the same city
		HasCoordinates: true, Latitude: 50.1109, Longitude: 8.6821,
		Confidence: 0.75, // 0.50, +0.20 MaxMind agrees, +0.05 IPinfo confirms the country
		Source:     SourceDBIP,
		ASN:        3320, ASName: "Deutsche Telekom AG", Prefix: netip.MustParsePrefix("193.0.0.0/21"),
		NetworkType: protocol.NetUnknown,
	}
	want.Sources = []string{SourceDBIP, SourceMaxMind}
	if !reflect.DeepEqual(info, want) {
		t.Errorf("merged info\n got  %+v\n want %+v", info, want)
	}
}

func TestChainDoesNotMixLocationsOfDifferentCities(t *testing.T) {
	// MaxMind names another city: its time zone and region code must not be
	// attached to the DB-IP location.
	other := berlin
	other.RegionCode, other.Timezone = "BE", "Europe/Berlin"
	info, err := newTestChain(nil, provider(SourceDBIP, frankfurt), provider(SourceMaxMind, other)).
		Lookup(context.Background(), publicIP)
	if err != nil {
		t.Fatal(err)
	}
	if info.RegionCode != "" || info.Timezone != "" || info.City != "Frankfurt am Main" {
		t.Errorf("fields of another city were mixed in: %+v", info)
	}
	if !slices.Equal(info.Sources, []string{SourceDBIP}) {
		t.Errorf("Sources = %v", info.Sources)
	}
}

func TestChainNetworkTypeAndFlags(t *testing.T) {
	store := MemoryASStore{
		13335: {ASN: 13335, Name: "Cloudflare", PeeringDBInfoType: "Content"},
		3209:  {ASN: 3209, Name: "Vodafone", PeeringDBInfoType: "Cable/DSL/ISP"},
		64510: {ASN: 64510, NetworkType: protocol.NetEducation, NetworkTypeSource: TypeSourceManual},
	}
	tests := []struct {
		name        string
		rec         Record
		wantType    protocol.NetworkType
		wantSource  string
		wantHosting bool
		wantPDB     bool
	}{
		{"PeeringDB content network", Record{ASN: 13335}, protocol.NetDatacenter, TypeSourcePeeringDB, true, true},
		{"PeeringDB access network", Record{ASN: 3209}, protocol.NetResidential, TypeSourcePeeringDB, false, true},
		{"operator override", Record{ASN: 64510, Hosting: true}, protocol.NetEducation, TypeSourceManual, true, false},
		{"database hosting flag", Record{ASN: 64500, Hosting: true}, protocol.NetDatacenter, TypeSourceProvider, true, false},
		{"database mobile flag", Record{ASN: 64500, Mobile: true}, protocol.NetMobile, TypeSourceProvider, false, false},
		{"built-in hosting list", Record{ASN: 24940, ASName: "Hetzner Online GmbH"}, protocol.NetDatacenter, TypeSourceHeuristic, true, false},
		{"name heuristic does not set the hosting flag", Record{ASN: 64500, ASName: "Example Hosting"}, protocol.NetDatacenter, TypeSourceHeuristic, false, false},
		{"weak evidence", Record{ASN: 64500, ASName: "Example Telecom"}, protocol.NetUnknown, "", false, false},
		{"no network data", Record{}, protocol.NetUnknown, "", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestChain(func(cfg *ChainConfig) { cfg.Classifier = &Classifier{Store: store} },
				provider(SourceDBIP, frankfurt), provider(SourceIPinfo, tt.rec))
			info, err := c.Lookup(context.Background(), publicIP)
			if err != nil {
				t.Fatal(err)
			}
			if info.NetworkType != tt.wantType || info.NetworkTypeSource != tt.wantSource || info.Hosting != tt.wantHosting {
				t.Errorf("type %s from %q, hosting %v; want %s from %q, hosting %v",
					info.NetworkType, info.NetworkTypeSource, info.Hosting, tt.wantType, tt.wantSource, tt.wantHosting)
			}
			if got := slices.Contains(info.Sources, SourcePeeringDB); got != tt.wantPDB {
				t.Errorf("Sources = %v, peeringdb listed = %v, want %v", info.Sources, got, tt.wantPDB)
			}
		})
	}
}

func TestChainRouting(t *testing.T) {
	ripePrefix := netip.MustParsePrefix("193.0.0.0/21")
	ripe := Record{ASN: 3333, ASName: "RIPE NCC", Prefix: ripePrefix, PrefixAnnounced: true}
	dbASN := Record{ASN: 3333, ASName: "Reseaux IP Europeens", Prefix: netip.MustParsePrefix("193.0.0.0/20")}
	dbOther := Record{ASN: 64999, ASName: "Stale owner", ISP: "Stale ISP", Prefix: netip.MustParsePrefix("193.0.0.0/16")}

	tests := []struct {
		name        string
		mode        RoutingMode
		database    *Record
		routingErr  error
		wantCalls   int32
		wantASN     uint32
		wantName    string
		wantPrefix  netip.Prefix
		wantSources []string
	}{
		{name: "fallback, database knows the ASN", mode: RoutingFallback, database: &dbASN, wantCalls: 0,
			wantASN: 3333, wantName: "Reseaux IP Europeens", wantPrefix: dbASN.Prefix, wantSources: []string{SourceDBIP}},
		{name: "fallback, no ASN database", mode: RoutingFallback, wantCalls: 1,
			wantASN: 3333, wantName: "RIPE NCC", wantPrefix: ripePrefix, wantSources: []string{SourceDBIP, SourceRIPEstat}},
		{name: "default mode is fallback", mode: "", wantCalls: 1,
			wantASN: 3333, wantName: "RIPE NCC", wantPrefix: ripePrefix, wantSources: []string{SourceDBIP, SourceRIPEstat}},
		{name: "cross-check agrees: announced prefix replaces the database range", mode: RoutingCrossCheck, database: &dbASN, wantCalls: 1,
			wantASN: 3333, wantName: "Reseaux IP Europeens", wantPrefix: ripePrefix, wantSources: []string{SourceDBIP, SourceRIPEstat}},
		{name: "cross-check disagrees: routing data wins", mode: RoutingCrossCheck, database: &dbOther, wantCalls: 1,
			wantASN: 3333, wantName: "RIPE NCC", wantPrefix: ripePrefix, wantSources: []string{SourceDBIP, SourceRIPEstat}},
		{name: "cross-check, routing source down: database answer stands", mode: RoutingCrossCheck, database: &dbASN,
			routingErr: ErrUnavailable, wantCalls: 1,
			wantASN: 3333, wantName: "Reseaux IP Europeens", wantPrefix: dbASN.Prefix, wantSources: []string{SourceDBIP}},
		{name: "cross-check, address not routed", mode: RoutingCrossCheck, database: &dbASN,
			routingErr: ErrNotFound, wantCalls: 1,
			wantASN: 3333, wantName: "Reseaux IP Europeens", wantPrefix: dbASN.Prefix, wantSources: []string{SourceDBIP}},
		{name: "off", mode: RoutingOff, wantCalls: 0, wantSources: []string{SourceDBIP}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			routing := provider(SourceRIPEstat, ripe)
			routing.err = tt.routingErr
			providers := []Provider{provider(SourceDBIP, frankfurt)}
			if tt.database != nil {
				providers = append(providers, provider(SourceDBIP, *tt.database))
			}
			c := newTestChain(func(cfg *ChainConfig) {
				cfg.Routing = routing
				cfg.RoutingMode = tt.mode
			}, providers...)
			info, err := c.Lookup(context.Background(), publicIP)
			if err != nil {
				t.Fatal(err)
			}
			if routing.calls.Load() != tt.wantCalls {
				t.Errorf("routing source asked %d times, want %d", routing.calls.Load(), tt.wantCalls)
			}
			if info.ASN != tt.wantASN || info.ASName != tt.wantName || info.Prefix != tt.wantPrefix || info.ISP != "" {
				t.Errorf("network = AS%d %q %v (ISP %q), want AS%d %q %v", info.ASN, info.ASName, info.Prefix, info.ISP,
					tt.wantASN, tt.wantName, tt.wantPrefix)
			}
			if !slices.Equal(info.Sources, tt.wantSources) {
				t.Errorf("Sources = %v, want %v", info.Sources, tt.wantSources)
			}
			if info.City != "Frankfurt am Main" {
				t.Errorf("location lost: %+v", info)
			}
		})
	}

	t.Run("routing source alone is enough for an answer", func(t *testing.T) {
		routing := provider(SourceRIPEstat, ripe)
		c := newTestChain(func(cfg *ChainConfig) { cfg.Routing = routing },
			&fakeProvider{name: SourceDBIP, err: ErrNotFound})
		info, err := c.Lookup(context.Background(), publicIP)
		if err != nil {
			t.Fatal(err)
		}
		if info.ASN != 3333 || info.Country != "" || info.Confidence != 0 || info.Source != "" {
			t.Errorf("info = %+v", info)
		}
	})
}

func TestChainCache(t *testing.T) {
	clock := newFakeClock()
	db := provider(SourceDBIP, frankfurt)
	c := newTestChain(func(cfg *ChainConfig) {
		cfg.Now = clock.Now
		cfg.CacheTTL = 6 * time.Hour
		cfg.NegativeTTL = 10 * time.Minute
	}, db)
	ctx := context.Background()

	first, err := c.Lookup(ctx, publicIP)
	if err != nil {
		t.Fatal(err)
	}
	first.Sources[0] = "tampered" // the caller's copy must not reach the cache
	for i := 0; i < 5; i++ {
		got, err := c.Lookup(ctx, publicIP)
		if err != nil || got.Sources[0] != SourceDBIP {
			t.Fatalf("cached lookup = %+v, %v", got, err)
		}
	}
	if db.calls.Load() != 1 {
		t.Errorf("provider asked %d times for 6 lookups, want 1", db.calls.Load())
	}
	// Hints are part of the key: they change the confidence.
	if _, err := c.LookupWithHints(ctx, publicIP, Hints{Mobile: true}); err != nil {
		t.Fatal(err)
	}
	if db.calls.Load() != 2 {
		t.Errorf("lookup with hints was served from the entry without hints")
	}
	// The IPv4-mapped form is the same address.
	if _, err := c.Lookup(ctx, addr("::ffff:193.0.6.139")); err != nil || db.calls.Load() != 2 {
		t.Errorf("mapped address missed the cache: %v, calls %d", err, db.calls.Load())
	}

	clock.Advance(6 * time.Hour)
	_, _ = c.Lookup(ctx, publicIP)
	if db.calls.Load() != 3 {
		t.Errorf("entry still served after its TTL")
	}

	c.Purge()
	_, _ = c.Lookup(ctx, publicIP)
	if db.calls.Load() != 4 {
		t.Errorf("entry still served after Purge")
	}
}

func TestChainNegativeCache(t *testing.T) {
	clock := newFakeClock()
	db := &fakeProvider{name: SourceDBIP, err: ErrNotFound}
	c := newTestChain(func(cfg *ChainConfig) {
		cfg.Now = clock.Now
		cfg.NegativeTTL = 10 * time.Minute
	}, db)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		info, err := c.Lookup(ctx, publicIP)
		if !errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) || info.NetworkType != protocol.NetUnknown {
			t.Fatalf("Lookup = %+v, %v", info, err)
		}
	}
	if db.calls.Load() != 1 {
		t.Errorf("provider asked %d times, want 1", db.calls.Load())
	}
	clock.Advance(10 * time.Minute)
	_, _ = c.Lookup(ctx, publicIP)
	if db.calls.Load() != 2 {
		t.Errorf("negative entry outlived its TTL")
	}
}

func TestChainUnavailableProviders(t *testing.T) {
	clock := newFakeClock()
	ctx := context.Background()

	t.Run("nothing can answer", func(t *testing.T) {
		down := &fakeProvider{name: SourceDBIP, err: ErrUnavailable}
		broken := &fakeProvider{name: SourceMaxMind, err: errors.New("corrupt record")}
		c := newTestChain(func(cfg *ChainConfig) { cfg.Now = clock.Now }, down, broken)
		for i := 0; i < 2; i++ {
			_, err := c.Lookup(ctx, publicIP)
			if !errors.Is(err, ErrNotFound) || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("error = %v, want ErrNotFound and ErrUnavailable", err)
			}
		}
		if down.calls.Load() != 2 {
			t.Errorf("an outage was cached: provider asked %d times, want 2", down.calls.Load())
		}
	})

	t.Run("incomplete answer is cached only briefly", func(t *testing.T) {
		good := provider(SourceDBIP, frankfurt)
		down := &fakeProvider{name: SourceMaxMind, err: ErrUnavailable}
		c := newTestChain(func(cfg *ChainConfig) {
			cfg.Now = clock.Now
			cfg.CacheTTL = 6 * time.Hour
			cfg.NegativeTTL = 10 * time.Minute
		}, good, down)
		if info, err := c.Lookup(ctx, publicIP); err != nil || info.City != "Frankfurt am Main" {
			t.Fatalf("Lookup = %+v, %v", info, err)
		}
		clock.Advance(9 * time.Minute)
		_, _ = c.Lookup(ctx, publicIP)
		if good.calls.Load() != 1 {
			t.Errorf("incomplete answer was not cached at all")
		}
		clock.Advance(2 * time.Minute)
		down.err, down.rec = nil, frankfurtMM
		info, err := c.Lookup(ctx, publicIP)
		if err != nil || good.calls.Load() != 2 {
			t.Fatalf("after the short TTL: %v, calls %d", err, good.calls.Load())
		}
		if info.Confidence != 0.70 || info.RegionCode != "HE" {
			t.Errorf("answer after the second provider came back = %+v", info)
		}
	})
}

func TestChainContextCancelled(t *testing.T) {
	db := provider(SourceDBIP, frankfurt)
	c := newTestChain(nil, db)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Lookup(ctx, publicIP); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	// The failed lookup must not be cached as "not found".
	if info, err := c.Lookup(context.Background(), publicIP); err != nil || info.Country != "DE" {
		t.Errorf("lookup after a cancelled one = %+v, %v", info, err)
	}
}

func TestChainHealthAndAttributions(t *testing.T) {
	routing := provider(SourceRIPEstat, Record{ASN: 3333})
	providers := []Provider{provider(SourceDBIP, frankfurt), provider(SourceDBIP, Record{ASN: 1}), provider(SourceMaxMind, frankfurtMM)}

	c := newTestChain(func(cfg *ChainConfig) { cfg.Routing = routing }, providers...)
	var sources []string
	for _, a := range c.Attributions() {
		if !a.Required || a.Text == "" || a.URL == "" || a.License == "" {
			t.Errorf("incomplete attribution %+v", a)
		}
		sources = append(sources, a.Source)
	}
	if !slices.Equal(sources, []string{SourceDBIP, SourceMaxMind, SourceRIPEstat}) {
		t.Errorf("attributions = %v", sources)
	}
	if h := c.Health(); len(h) != 4 || h[3].Provider != SourceRIPEstat || h[3].Status != HealthOK {
		t.Errorf("Health = %+v", h)
	}

	off := newTestChain(func(cfg *ChainConfig) {
		cfg.Routing = routing
		cfg.RoutingMode = RoutingOff
	}, providers...)
	if a := off.Attributions(); len(a) != 2 {
		t.Errorf("attributions with routing off = %+v", a)
	}
	if h := off.Health(); h[3].Status != HealthDisabled {
		t.Errorf("routing health with mode off = %+v", h[3])
	}
}

func TestAttributionTexts(t *testing.T) {
	// The wording the vendors ask for, checked 2026-12-03.
	dbip, _ := AttributionFor(SourceDBIP)
	if dbip.HTML != `<a href='https://db-ip.com'>IP Geolocation by DB-IP</a>` || dbip.License != "CC BY 4.0" {
		t.Errorf("DB-IP attribution = %+v", dbip)
	}
	maxmind, _ := AttributionFor(SourceMaxMind)
	if maxmind.Text != "This product includes GeoLite Data created by MaxMind, available from https://www.maxmind.com" {
		t.Errorf("MaxMind attribution = %+v", maxmind)
	}
	ipinfo, _ := AttributionFor(SourceIPinfo)
	if ipinfo.HTML != `<p>IP address data powered by <a href="https://ipinfo.io">IPinfo</a></p>` || ipinfo.License != "CC BY-SA 4.0" {
		t.Errorf("IPinfo attribution = %+v", ipinfo)
	}
	if _, ok := AttributionFor("unknown"); ok {
		t.Error("attribution for an unknown source")
	}
}
