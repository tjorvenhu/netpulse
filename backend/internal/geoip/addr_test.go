package geoip

import (
	"math"
	"testing"
)

func TestIsPublic(t *testing.T) {
	tests := []struct {
		ip   string
		want bool
	}{
		{"193.0.6.139", true},
		{"8.8.8.8", true},
		{"2001:67c:2e8:22::c100:68b", true},
		{"2a01:4f8::1", true},
		{"::ffff:8.8.8.8", true}, // IPv4-mapped form of a public address

		{"10.1.2.3", false},
		{"172.16.0.1", false},
		{"172.31.255.255", false},
		{"192.168.178.20", false},
		{"127.0.0.1", false},
		{"169.254.10.1", false},
		{"100.64.0.1", false},      // carrier-grade NAT
		{"100.127.255.254", false}, // carrier-grade NAT
		{"0.0.0.0", false},
		{"0.1.2.3", false},
		{"192.0.0.8", false},
		{"192.0.2.55", false},
		{"198.18.0.1", false},
		{"198.51.100.1", false},
		{"203.0.113.9", false},
		{"224.0.0.251", false},
		{"240.0.0.1", false},
		{"255.255.255.255", false},
		{"::", false},
		{"::1", false},
		{"fe80::1", false},
		{"fc00::1", false},
		{"fd12:3456:789a::1", false},
		{"ff02::1", false},
		{"2001:db8::1", false},
		{"2001::1", false}, // Teredo
		{"2002:c000:204::1", false},
		{"64:ff9b::808:808", false},
		{"100::1", false},
		{"4000::1", false}, // outside 2000::/3
		{"::ffff:10.0.0.1", false},
	}
	for _, tt := range tests {
		if got := IsPublic(addr(tt.ip)); got != tt.want {
			t.Errorf("IsPublic(%s) = %v, want %v", tt.ip, got, tt.want)
		}
	}
	if IsPublic(addr("0.0.0.0").Prev()) { // invalid address
		t.Error("IsPublic(invalid) = true")
	}
}

func TestIsKnownAnycast(t *testing.T) {
	for ip, want := range map[string]bool{
		"1.1.1.1":              true,
		"8.8.8.8":              true,
		"9.9.9.9":              true,
		"2001:4860:4860::8888": true,
		"193.0.14.129":         true, // k.root-servers.net
		"193.0.6.139":          false,
		"2a01:4f8::1":          false,
	} {
		if got := IsKnownAnycast(addr(ip)); got != want {
			t.Errorf("IsKnownAnycast(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestNormalizePlace(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Frankfurt am Main", "frankfurt am main"},
		{"  München ", "munchen"},
		{"Zürich", "zurich"},
		{"São Paulo", "sao paulo"},
		{"Amsterdam (Amsterdam-Centrum)", "amsterdam"},
		{"Saint-Étienne", "saint etienne"},
		{"Xi'an", "xian"},
		{"Kazan’", "kazan"}, // DB-IP's spelling, with a typographic apostrophe
		{"Nukuʻalofa", "nukualofa"},
		{"Kraków", "krakow"},
		{"Łódź", "lodz"},
		{"Reykjavík", "reykjavik"},
		{"Washington, D.C.", "washington d c"},
		{"(Oder) Frankfurt", "oder frankfurt"},
		{"  (Oder) Frankfurt", "oder frankfurt"}, // padding does not change the result
		{"東京", "東京"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := NormalizePlace(tt.in); got != tt.want {
			t.Errorf("NormalizePlace(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestDistanceKm(t *testing.T) {
	tests := []struct {
		name                   string
		lat1, lon1, lat2, lon2 float64
		want, tolerance        float64
	}{
		{"same point", 50.11, 8.68, 50.11, 8.68, 0, 0.001},
		{"Frankfurt to Berlin", 50.1109, 8.6821, 52.5200, 13.4050, 424, 5},
		{"London to New York", 51.5074, -0.1278, 40.7128, -74.0060, 5570, 20},
		{"across the date line", 0, 179.5, 0, -179.5, 111.2, 1},
	}
	for _, tt := range tests {
		got := DistanceKm(tt.lat1, tt.lon1, tt.lat2, tt.lon2)
		if math.Abs(got-tt.want) > tt.tolerance {
			t.Errorf("%s: %.1f km, want %.1f ± %.1f", tt.name, got, tt.want, tt.tolerance)
		}
	}
}
