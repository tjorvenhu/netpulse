package geoip

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"
)

func TestLookupASN(t *testing.T) {
	city := provider(SourceDBIP, frankfurt)
	asnDB := provider(SourceDBIP, Record{ASN: 3320, ASName: "DTAG"})
	other := provider(SourceMaxMind, Record{ASN: 64500})
	down := &fakeProvider{name: SourceIPinfo, err: ErrUnavailable}
	unknown := &fakeProvider{name: SourceMaxMind, err: ErrNotFound}

	cases := []struct {
		name      string
		providers []Provider
		ip        string
		want      uint32
		wantErr   error
		unavail   bool
	}{
		{"first database with an ASN wins", []Provider{city, asnDB, other}, "193.0.6.139", 3320, nil, false},
		{"location-only answers are skipped", []Provider{city, other}, "193.0.6.139", 64500, nil, false},
		{"nobody knows it", []Provider{city, unknown}, "193.0.6.139", 0, ErrNotFound, false},
		{"a database is still loading", []Provider{down, unknown}, "193.0.6.139", 0, ErrNotFound, true},
		{"a loading database does not hide a known ASN", []Provider{down, asnDB}, "193.0.6.139", 3320, nil, false},
		{"private address is never asked", []Provider{asnDB}, "192.168.1.1", 0, ErrNotFound, false},
		{"mapped address is unmapped", []Provider{asnDB}, "::ffff:193.0.6.139", 3320, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lookupASN(context.Background(), tc.providers, netip.MustParseAddr(tc.ip))
			if got != tc.want {
				t.Fatalf("asn = %d, want %d", got, tc.want)
			}
			if tc.wantErr == nil && err != nil || tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if errors.Is(err, ErrUnavailable) != tc.unavail {
				t.Fatalf("unavailable = %v, want %v (err %v)", errors.Is(err, ErrUnavailable), tc.unavail, err)
			}
		})
	}
}

func TestASNCache(t *testing.T) {
	clock := newFakeClock()
	answers := map[string]struct {
		asn uint32
		err error
	}{
		"193.0.6.139": {3333, nil},
		"185.1.2.3":   {0, ErrNotFound},
		"91.2.3.4":    {0, errors.Join(ErrNotFound, ErrUnavailable)},
		"8.8.8.8":     {0, context.DeadlineExceeded},
	}
	calls := map[string]int{}
	c := NewASNCache(func(_ context.Context, ip netip.Addr) (uint32, error) {
		calls[ip.String()]++
		a := answers[ip.String()]
		return a.asn, a.err
	}, ASNCacheConfig{TTL: time.Hour, NegativeTTL: 10 * time.Minute, Now: clock.Now})

	cases := []struct {
		ip        string
		want      uint32
		wantCalls int
	}{
		{"193.0.6.139", 3333, 1},
		{"193.0.6.139", 3333, 1}, // cached
		{"185.1.2.3", 0, 1},
		{"185.1.2.3", 0, 1}, // negative answer cached
		{"91.2.3.4", 0, 1},
		{"91.2.3.4", 0, 2}, // unavailable is not cached
		{"8.8.8.8", 0, 1},
		{"8.8.8.8", 0, 2}, // a timeout is not cached
		{"10.1.2.3", 0, 0},
	}
	for i, tc := range cases {
		if got := c.ASN(netip.MustParseAddr(tc.ip)); got != tc.want {
			t.Fatalf("step %d: ASN(%s) = %d, want %d", i, tc.ip, got, tc.want)
		}
		if calls[tc.ip] != tc.wantCalls {
			t.Fatalf("step %d: %s looked up %d times, want %d", i, tc.ip, calls[tc.ip], tc.wantCalls)
		}
	}

	clock.Advance(11 * time.Minute)
	c.ASN(netip.MustParseAddr("185.1.2.3"))
	c.ASN(netip.MustParseAddr("193.0.6.139"))
	if calls["185.1.2.3"] != 2 || calls["193.0.6.139"] != 1 {
		t.Fatalf("after the negative TTL: calls %v", calls)
	}
	clock.Advance(time.Hour)
	c.ASN(netip.MustParseAddr("193.0.6.139"))
	if calls["193.0.6.139"] != 2 {
		t.Fatalf("after the TTL: calls %v", calls)
	}
}
