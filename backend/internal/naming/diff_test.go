package naming

import (
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/protocol"
)

func frankfurt() geoip.Info {
	return geoip.Info{
		Country: "DE", Continent: "EU", RegionCode: "HE", RegionName: "Hesse", City: "Frankfurt am Main",
		HasCoordinates: true, Latitude: 50.11, Longitude: 8.68, AccuracyKm: 20, Confidence: 0.65,
		ASN: 64500, ASName: "Example Hosting", Prefix: netip.MustParsePrefix("192.0.2.0/24"),
		NetworkType: protocol.NetDatacenter, NetworkTypeSource: "peeringdb",
	}
}

func TestDiff(t *testing.T) {
	change := func(fn func(*geoip.Info)) geoip.Info {
		info := frankfurt()
		fn(&info)
		return info
	}
	tests := []struct {
		name     string
		old, new geoip.Info
		want     Changes
		fields   []string
		moved    bool
		network  bool
		rename   bool
	}{
		{
			name: "identical",
			old:  frankfurt(), new: frankfurt(),
			want: Changes{OldLocationCode: "FRA", NewLocationCode: "FRA"},
		},
		{
			name: "fields that are not compared",
			old:  frankfurt(),
			new: change(func(i *geoip.Info) {
				i.IP = netip.MustParseAddr("192.0.2.7")
				i.Latitude, i.Longitude, i.AccuracyKm, i.Confidence = 50.12, 8.70, 10, 0.85
				i.ASName, i.ISP, i.Timezone, i.Source = "Example Hosting GmbH", "Example", "Europe/Berlin", "maxmind"
				i.Hosting, i.NetworkTypeSource, i.Sources = true, "provider", []string{"maxmind"}
			}),
			want: Changes{OldLocationCode: "FRA", NewLocationCode: "FRA"},
		},
		{
			name: "another spelling of everything",
			old:  frankfurt(),
			new: change(func(i *geoip.Info) {
				i.Country, i.RegionCode, i.RegionName, i.City = "de", "", "Hessen", "FRANKFURT"
			}),
			want: Changes{OldLocationCode: "FRA", NewLocationCode: "FRA"},
		},
		{
			name: "moved to Berlin",
			old:  frankfurt(),
			new: change(func(i *geoip.Info) {
				i.RegionCode, i.RegionName, i.City, i.Latitude, i.Longitude = "BE", "Berlin", "Berlin", 52.52, 13.40
			}),
			want:   Changes{Region: Changed, City: Changed, LocationCode: Changed, OldLocationCode: "FRA", NewLocationCode: "BER"},
			fields: []string{FieldRegion, FieldCity, FieldLocationCode},
			moved:  true, rename: true,
		},
		{
			name: "moved within the subdivision to a city outside the table",
			old:  frankfurt(),
			new: change(func(i *geoip.Info) {
				i.City, i.Latitude, i.Longitude = "Kassel", 51.31, 9.48
			}),
			want:   Changes{City: Changed, LocationCode: Changed, OldLocationCode: "FRA", NewLocationCode: "HE"},
			fields: []string{FieldCity, FieldLocationCode},
			moved:  true, rename: true,
		},
		{
			name: "moved to another country",
			old:  frankfurt(),
			new: change(func(i *geoip.Info) {
				i.Country, i.RegionCode, i.RegionName, i.City, i.Latitude, i.Longitude = "NL", "NH", "North Holland", "Amsterdam", 52.37, 4.90
			}),
			want: Changes{Country: Changed, Region: Changed, City: Changed, LocationCode: Changed,
				OldLocationCode: "FRA", NewLocationCode: "AMS"},
			fields: []string{FieldCountry, FieldRegion, FieldCity, FieldLocationCode},
			moved:  true, rename: true,
		},
		{
			name: "same region code in another country is another region",
			old:  place("DE", "BE", "Berlin"),
			new:  place("CH", "BE", "Bern"),
			want: Changes{Country: Changed, Region: Changed, City: Changed, LocationCode: Changed,
				OldLocationCode: "BER", NewLocationCode: "BRN"},
			fields: []string{FieldCountry, FieldRegion, FieldCity, FieldLocationCode},
			moved:  true, rename: true,
		},
		{
			name:   "same city name in another subdivision",
			old:    at(place("US", "OR", "Portland"), 45.52, -122.68),
			new:    at(place("US", "ME", "Portland"), 43.66, -70.26),
			want:   Changes{Region: Changed, LocationCode: Changed, OldLocationCode: "PDX", NewLocationCode: "ME"},
			fields: []string{FieldRegion, FieldLocationCode},
			moved:  true, rename: true,
		},
		{
			name: "the new lookup lost the city",
			old:  frankfurt(),
			new: change(func(i *geoip.Info) {
				i.City, i.HasCoordinates, i.Latitude, i.Longitude, i.AccuracyKm, i.Confidence = "", false, 0, 0, 0, 0.6
			}),
			want:   Changes{City: Lost, LocationCode: Lost, OldLocationCode: "FRA", NewLocationCode: "HE"},
			fields: []string{FieldCity, FieldLocationCode},
		},
		{
			name: "the new lookup found the city",
			old: change(func(i *geoip.Info) {
				i.City, i.HasCoordinates, i.Latitude, i.Longitude, i.AccuracyKm, i.Confidence = "", false, 0, 0, 0, 0.6
			}),
			new:    frankfurt(),
			want:   Changes{City: Gained, LocationCode: Gained, OldLocationCode: "HE", NewLocationCode: "FRA"},
			fields: []string{FieldCity, FieldLocationCode},
			rename: true,
		},
		{
			name:   "no city any more, and another subdivision",
			old:    frankfurt(),
			new:    geoip.Info{Country: "DE", RegionCode: "BY", Confidence: 0.6, ASN: 64500, Prefix: netip.MustParsePrefix("192.0.2.0/24"), NetworkType: protocol.NetDatacenter},
			want:   Changes{Region: Changed, City: Lost, LocationCode: Changed, OldLocationCode: "FRA", NewLocationCode: "BY"},
			fields: []string{FieldRegion, FieldCity, FieldLocationCode},
			moved:  true, rename: true,
		},
		{
			name:   "city without region, then the region the table knows for it",
			old:    place("DE", "", "Frankfurt am Main"),
			new:    geoip.Info{Country: "DE", RegionCode: "HE", Confidence: 0.6},
			want:   Changes{Region: Gained, City: Lost, LocationCode: Lost, OldLocationCode: "FRA", NewLocationCode: "HE"},
			fields: []string{FieldRegion, FieldCity, FieldLocationCode},
		},
		{
			name:   "city without region, then another region than the table knows for it",
			old:    place("DE", "", "Frankfurt am Main"),
			new:    geoip.Info{Country: "DE", RegionCode: "BY", Confidence: 0.6},
			want:   Changes{Region: Gained, City: Lost, LocationCode: Changed, OldLocationCode: "FRA", NewLocationCode: "BY"},
			fields: []string{FieldRegion, FieldCity, FieldLocationCode},
			moved:  true, rename: true,
		},
		{
			name:   "the new lookup knows only the country",
			old:    frankfurt(),
			new:    geoip.Info{Country: "DE", Confidence: 0.8, ASN: 64500, Prefix: netip.MustParsePrefix("192.0.2.0/24"), NetworkType: protocol.NetDatacenter},
			want:   Changes{Region: Lost, City: Lost, LocationCode: Lost, OldLocationCode: "FRA", NewLocationCode: "UNK"},
			fields: []string{FieldRegion, FieldCity, FieldLocationCode},
		},
		{
			name: "the new lookup failed",
			old:  frankfurt(),
			new:  geoip.Info{NetworkType: protocol.NetUnknown},
			want: Changes{Country: Lost, Region: Lost, City: Lost, LocationCode: Lost, ASN: Lost, Prefix: Lost, NetworkType: Lost,
				OldLocationCode: "FRA", NewLocationCode: "UNK"},
			fields: []string{FieldCountry, FieldRegion, FieldCity, FieldLocationCode, FieldASN, FieldPrefix, FieldNetworkType},
		},
		{
			name: "first successful lookup",
			old:  geoip.Info{NetworkType: protocol.NetUnknown},
			new:  frankfurt(),
			want: Changes{Country: Gained, Region: Gained, City: Gained, LocationCode: Gained, ASN: Gained, Prefix: Gained, NetworkType: Gained,
				OldLocationCode: "UNK", NewLocationCode: "FRA"},
			fields: []string{FieldCountry, FieldRegion, FieldCity, FieldLocationCode, FieldASN, FieldPrefix, FieldNetworkType},
			rename: true,
		},
		{
			name: "nothing known on either side",
			old:  geoip.Info{}, new: geoip.Info{NetworkType: protocol.NetUnknown},
			want: Changes{OldLocationCode: "UNK", NewLocationCode: "UNK"},
		},
		{
			name:   "confidence dropped: same city, weaker name",
			old:    frankfurt(),
			new:    change(func(i *geoip.Info) { i.Confidence = 0.25 }),
			want:   Changes{LocationCode: Lost, OldLocationCode: "FRA", NewLocationCode: "HE"},
			fields: []string{FieldLocationCode},
		},
		{
			name:   "confidence recovered: same city, better name",
			old:    change(func(i *geoip.Info) { i.Confidence = 0.25 }),
			new:    frankfurt(),
			want:   Changes{LocationCode: Gained, OldLocationCode: "HE", NewLocationCode: "FRA"},
			fields: []string{FieldLocationCode},
			rename: true,
		},
		{
			name:   "confidence dropped to nothing",
			old:    frankfurt(),
			new:    change(func(i *geoip.Info) { i.Confidence = 0.1 }),
			want:   Changes{LocationCode: Lost, OldLocationCode: "FRA", NewLocationCode: "UNK"},
			fields: []string{FieldLocationCode},
		},
		{
			name: "new provider network",
			old:  frankfurt(),
			new: change(func(i *geoip.Info) {
				i.ASN, i.Prefix = 64501, netip.MustParsePrefix("198.51.100.0/24")
			}),
			want:    Changes{ASN: Changed, Prefix: Changed, OldLocationCode: "FRA", NewLocationCode: "FRA"},
			fields:  []string{FieldASN, FieldPrefix},
			network: true,
		},
		{
			name:    "prefix deaggregated",
			old:     frankfurt(),
			new:     change(func(i *geoip.Info) { i.Prefix = netip.MustParsePrefix("192.0.2.0/25") }),
			want:    Changes{Prefix: Changed, OldLocationCode: "FRA", NewLocationCode: "FRA"},
			fields:  []string{FieldPrefix},
			network: true,
		},
		{
			name: "prefix written with host bits",
			old:  frankfurt(),
			new:  change(func(i *geoip.Info) { i.Prefix = netip.MustParsePrefix("192.0.2.77/24") }),
			want: Changes{OldLocationCode: "FRA", NewLocationCode: "FRA"},
		},
		{
			name:    "network type changed",
			old:     frankfurt(),
			new:     change(func(i *geoip.Info) { i.NetworkType = protocol.NetResidential }),
			want:    Changes{NetworkType: Changed, OldLocationCode: "FRA", NewLocationCode: "FRA"},
			fields:  []string{FieldNetworkType},
			network: true, rename: true,
		},
		{
			name:   "network type lost",
			old:    frankfurt(),
			new:    change(func(i *geoip.Info) { i.NetworkType = protocol.NetUnknown }),
			want:   Changes{NetworkType: Lost, OldLocationCode: "FRA", NewLocationCode: "FRA"},
			fields: []string{FieldNetworkType},
		},
		{
			name:   "network type gained",
			old:    change(func(i *geoip.Info) { i.NetworkType = "" }),
			new:    frankfurt(),
			want:   Changes{NetworkType: Gained, OldLocationCode: "FRA", NewLocationCode: "FRA"},
			fields: []string{FieldNetworkType},
			rename: true,
		},
		{
			name:   "region code against a name the table does not know",
			old:    geoip.Info{Country: "FI", RegionCode: "10", RegionName: "", City: "Rovaniemi", Confidence: 0.5},
			new:    geoip.Info{Country: "FI", RegionName: "Lapland", City: "Rovaniemi", Confidence: 0.5},
			want:   Changes{LocationCode: Lost, OldLocationCode: "R10", NewLocationCode: "UNK"},
			fields: []string{FieldLocationCode},
		},
		{
			name:   "region names without codes",
			old:    geoip.Info{Country: "FI", RegionName: "Lapland", City: "Rovaniemi", Confidence: 0.5},
			new:    geoip.Info{Country: "FI", RegionName: "North Savo", City: "Kuopio", Confidence: 0.5},
			want:   Changes{Region: Changed, City: Changed, OldLocationCode: "UNK", NewLocationCode: "UNK"},
			fields: []string{FieldRegion, FieldCity},
			moved:  true,
		},
		{
			// DB-IP names districts and suburbs. Another name within the
			// same metropolitan area is recorded but is not a move.
			name:   "another suburb of the same metropolitan area",
			old:    at(geoip.Info{Country: "BE", RegionName: "Brussels Capital", City: "Evere", Confidence: 0.5}, 50.87, 4.40),
			new:    at(geoip.Info{Country: "BE", RegionName: "Brussels Capital", City: "Schaerbeek", Confidence: 0.5}, 50.87, 4.38),
			want:   Changes{City: Changed, OldLocationCode: "BRU", NewLocationCode: "BRU"},
			fields: []string{FieldCity},
		},
		{
			name:   "from the city to its suburb",
			old:    frankfurt(),
			new:    change(func(i *geoip.Info) { i.City, i.Latitude, i.Longitude = "Eschborn", 50.14, 8.57 }),
			want:   Changes{City: Changed, OldLocationCode: "FRA", NewLocationCode: "FRA"},
			fields: []string{FieldCity},
		},
	}
	for _, tt := range tests {
		got := Diff(tt.old, tt.new)
		if got.OldLevel != Locate(tt.old, Options{}).Level || got.NewLevel != Locate(tt.new, Options{}).Level {
			t.Errorf("%s: levels %s, %s do not match Locate", tt.name, got.OldLevel, got.NewLevel)
		}
		tt.want.OldLevel, tt.want.NewLevel = got.OldLevel, got.NewLevel
		if got != tt.want {
			t.Errorf("%s:\n got  %+v\n want %+v", tt.name, got, tt.want)
		}
		if fields := got.Fields(); !slices.Equal(fields, tt.fields) {
			t.Errorf("%s: Fields = %v, want %v", tt.name, fields, tt.fields)
		}
		if got.Any() != (len(tt.fields) > 0) {
			t.Errorf("%s: Any = %v", tt.name, got.Any())
		}
		if got.Moved() != tt.moved || got.NetworkChanged() != tt.network || got.Rename() != tt.rename {
			t.Errorf("%s: Moved %v, NetworkChanged %v, Rename %v; want %v, %v, %v", tt.name,
				got.Moved(), got.NetworkChanged(), got.Rename(), tt.moved, tt.network, tt.rename)
		}
	}
}

// TestDiffIsSymmetric checks that swapping the sides swaps Gained and Lost
// and nothing else, on random pairs.
func TestDiffIsSymmetric(t *testing.T) {
	mirror := map[Change]Change{Same: Same, Changed: Changed, Gained: Lost, Lost: Gained}
	cities := Cities()
	rng := rand.New(rand.NewPCG(5, 5))
	for i := 0; i < 5000; i++ {
		a, b := randomInfo(rng, cities), randomInfo(rng, cities)
		ab, ba := Diff(a, b), Diff(b, a)
		want := Changes{
			Country: mirror[ab.Country], Region: mirror[ab.Region], City: mirror[ab.City],
			LocationCode: mirror[ab.LocationCode], ASN: mirror[ab.ASN], Prefix: mirror[ab.Prefix],
			NetworkType:     mirror[ab.NetworkType],
			OldLocationCode: ab.NewLocationCode, NewLocationCode: ab.OldLocationCode,
			OldLevel: ab.NewLevel, NewLevel: ab.OldLevel,
		}
		if ab.Moved() != ba.Moved() || ab.NetworkChanged() != ba.NetworkChanged() {
			t.Fatalf("Moved or NetworkChanged depends on the direction: %+v", ab)
		}
		if ba != want {
			t.Fatalf("Diff(a, b) = %+v\nDiff(b, a) = %+v\na = %+v\nb = %+v", ab, ba, a, b)
		}
		if same := Diff(a, a); same.Any() || same.Moved() || same.Rename() {
			t.Fatalf("Diff(a, a) = %+v for %+v", same, a)
		}
		if ab.OldLocationCode != LocationCode(a) || ab.NewLocationCode != LocationCode(b) {
			t.Fatalf("location codes of %+v do not match LocationCode", ab)
		}
	}
}

func TestDiffWith(t *testing.T) {
	weak := frankfurt()
	weak.Confidence = 0.25
	if got := Diff(frankfurt(), weak); got.LocationCode != Lost || got.NewLocationCode != "HE" {
		t.Errorf("default thresholds: %+v", got)
	}
	if got := DiffWith(frankfurt(), weak, Options{MinCityConfidence: 0.2}); got.Any() || got.NewLocationCode != "FRA" {
		t.Errorf("city threshold 0.2: %+v", got)
	}
}

func TestChangeString(t *testing.T) {
	for c, want := range map[Change]string{Same: "same", Gained: "gained", Lost: "lost", Changed: "changed"} {
		if c.String() != want {
			t.Errorf("%d = %q", c, c.String())
		}
	}
	for l, want := range map[Level]string{LevelUnknown: "unknown", LevelRegion: "region", LevelMetro: "metro"} {
		if l.String() != want {
			t.Errorf("%d = %q", l, l.String())
		}
	}
}
