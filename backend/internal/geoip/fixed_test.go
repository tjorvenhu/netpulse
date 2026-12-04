package geoip

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestFixed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixed.json")
	err := os.WriteFile(path, []byte(`[
		{"prefix":"172.30.0.0/16","country":"de","city":"Frankfurt am Main","lat":50.11,"lon":8.68,"asn":64500,"as_name":"Test DC","network_type":"dc"},
		{"prefix":"172.30.5.0/24","country":"FR","city":"Paris","asn":64501,"network_type":"RES","confidence":0.4},
		{"prefix":"2001:db8::1","country":"JP","asn":64502}
	]`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f, err := LoadFixed(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tests := []struct {
		ip      string
		country string
		asn     uint32
		conf    float64
		found   bool
	}{
		{"172.30.1.9", "DE", 64500, 1, true},
		{"172.30.5.9", "FR", 64501, 0.4, true}, // longest prefix wins
		{"::ffff:172.30.5.9", "FR", 64501, 0.4, true},
		{"2001:db8::1", "JP", 64502, 1, true},
		{"8.8.8.8", "", 0, 0, false},
	}
	for _, tc := range tests {
		info, err := f.Lookup(ctx, netip.MustParseAddr(tc.ip))
		if tc.found != (err == nil) || info.Country != tc.country || info.ASN != tc.asn || info.Confidence != tc.conf {
			t.Errorf("%s: %+v %v", tc.ip, info, err)
		}
	}

	// Layered falls back only for unknown addresses.
	l := Layered{First: f, Then: Static{netip.MustParseAddr("8.8.8.8"): {Country: "US"}}}
	if info, err := l.Lookup(ctx, netip.MustParseAddr("8.8.8.8")); err != nil || info.Country != "US" {
		t.Fatalf("fallback: %+v %v", info, err)
	}
	if info, err := l.Lookup(ctx, netip.MustParseAddr("172.30.1.1")); err != nil || info.Country != "DE" {
		t.Fatalf("first: %+v %v", info, err)
	}
	if _, err := l.Lookup(ctx, netip.MustParseAddr("9.9.9.9")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown everywhere: %v", err)
	}

	if _, err := NewFixed([]FixedEntry{{Prefix: "nonsense"}}); err == nil {
		t.Fatal("bad prefix accepted")
	}
	if _, err := NewFixed([]FixedEntry{{Prefix: "10.0.0.0/8", NetworkType: "XYZ"}}); err == nil {
		t.Fatal("bad network type accepted")
	}
}
