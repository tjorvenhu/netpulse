package geoip

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"testing"
	"time"
)

// The tests in this file talk to the real services. They run only with
// NETPULSE_TEST_INTERNET=1 and make few requests: two database downloads
// (about 65 MB), two page fetches, two RIPEstat calls and two PeeringDB
// calls.

func requireInternet(t *testing.T) {
	t.Helper()
	if os.Getenv("NETPULSE_TEST_INTERNET") != "1" {
		t.Skip("set NETPULSE_TEST_INTERNET=1 to run tests against real services")
	}
}

const internetTestAgent = "netpulse-geoip-test/1"

func TestInternetDBIPDownload(t *testing.T) {
	requireInternet(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	dir := t.TempDir()
	m, err := NewManager(ManagerConfig{
		Dir: dir, AutoDownload: true, UserAgent: internetTestAgent,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	start := time.Now()
	if err := m.Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	t.Logf("download and verification took %s", time.Since(start).Round(time.Second))
	for _, st := range m.Status() {
		t.Logf("%s: version %s, type %q, built %s, checksum: %s, file %s",
			st.Edition, st.Version, st.DatabaseType, st.Build.UTC().Format(time.DateOnly), st.Checksum, st.Path)
		if st.Health != HealthOK || st.LastError != "" || st.Path == "" {
			t.Errorf("%s is not healthy: %+v", st.Edition, st)
		}
		if st.Checksum != "sha1 verified" {
			t.Errorf("%s: checksum state %q, want \"sha1 verified\"", st.Edition, st.Checksum)
		}
		if info, err := os.Stat(st.Path); err != nil || info.Size() < 1<<20 {
			t.Errorf("%s: file missing or tiny: %v", st.Edition, err)
		}
	}

	chain := NewChain(ChainConfig{Providers: m.Providers()})
	tests := []struct {
		ip      string
		country string
		asn     uint32
	}{
		{"193.0.6.139", "NL", 3333},               // ripe.net
		{"2001:67c:2e8:22::c100:68b", "NL", 3333}, // ripe.net
	}
	for _, tt := range tests {
		info, err := chain.Lookup(ctx, netip.MustParseAddr(tt.ip))
		if err != nil {
			t.Errorf("Lookup(%s): %v", tt.ip, err)
			continue
		}
		t.Logf("%s: %s %s %q (%s), AS%d %q, prefix %v, type %s, confidence %.2f, accuracy %d km, sources %v",
			tt.ip, info.Continent, info.Country, info.City, info.RegionName, info.ASN, info.ASName, info.Prefix,
			info.NetworkType, info.Confidence, info.AccuracyKm, info.Sources)
		if info.Country != tt.country || info.ASN != tt.asn || info.Source != SourceDBIP || info.City == "" || !info.HasCoordinates {
			t.Errorf("Lookup(%s) = %+v", tt.ip, info)
		}
	}
	if a := m.Attributions(); len(a) != 1 || a[0].Source != SourceDBIP {
		t.Errorf("attributions = %+v", a)
	}

	// A second refresh in the same month must not download anything. It is
	// fast because it makes no request at all.
	start = time.Now()
	if err := m.Refresh(ctx); err != nil || time.Since(start) > 2*time.Second {
		t.Errorf("second refresh: %v after %s", err, time.Since(start))
	}
}

func TestInternetRIPEstat(t *testing.T) {
	requireInternet(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r, err := NewRIPEstat(RIPEstatConfig{SourceApp: "netpulse-test", UserAgent: internetTestAgent})
	if err != nil {
		t.Fatal(err)
	}
	ip := netip.MustParseAddr("193.0.6.139")
	rec, err := r.Lookup(ctx, ip)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	t.Logf("193.0.6.139: AS%d %q, announced prefix %v", rec.ASN, rec.ASName, rec.Prefix)
	if rec.ASN != 3333 || !rec.Prefix.Contains(ip) || !rec.PrefixAnnounced || rec.ASName == "" {
		t.Errorf("record = %+v", rec)
	}
	if h := r.Health(); h.Status != HealthOK {
		t.Errorf("health = %+v", h)
	}
}

func TestInternetPeeringDB(t *testing.T) {
	requireInternet(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	p := NewPeeringDB(PeeringDBConfig{
		UserAgent: internetTestAgent,
		APIKey:    os.Getenv("NETPULSE_PEERINGDB_API_KEY"),
	}, nil)
	nets, err := p.FetchByASN(ctx, []uint32{3333, 13335, 24940, 3320})
	if err != nil {
		t.Fatalf("FetchByASN: %v", err)
	}
	if len(nets) != 4 {
		t.Errorf("%d networks, want 4", len(nets))
	}

	// One page of the bulk listing, then stop.
	stop := errors.New("one page is enough")
	paged := NewPeeringDB(PeeringDBConfig{
		UserAgent: internetTestAgent, PageSize: 50,
		APIKey: os.Getenv("NETPULSE_PEERINGDB_API_KEY"),
	}, nil)
	paged.lastRequest = time.Now() // keep the pause after the request above
	var first []PeeringDBNetwork
	if _, err := paged.FetchNetworks(ctx, time.Time{}, func(page []PeeringDBNetwork) error {
		first = page
		return stop
	}); !errors.Is(err, stop) {
		t.Fatalf("FetchNetworks: %v", err)
	}
	seenTypes := map[string]int{}
	for _, n := range first {
		for _, typ := range n.Types() {
			seenTypes[typ]++
			if _, ok := peeringDBTypes[typ]; !ok {
				t.Errorf("AS%d has info type %q, which the mapping does not know", n.ASN, typ)
			}
		}
	}
	t.Logf("first page: %d networks, info types %v", len(first), seenTypes)
	if len(first) != 50 {
		t.Errorf("page has %d networks, want 50", len(first))
	}

	store := MemoryASStore{}
	store.SetPeeringDB(nets)
	c := &Classifier{Store: store}
	for _, n := range nets {
		cl := c.Classify(ctx, Evidence{ASN: n.ASN})
		t.Logf("AS%d %q: info_type %q, info_types %q, status %s, classified %s (%s)",
			n.ASN, n.Name, n.InfoType, n.InfoTypes, n.Status, cl.Type, cl.Reason)
		if n.ID == 0 || n.Name == "" || n.Status != "ok" {
			t.Errorf("incomplete network %+v", n)
		}
		for _, typ := range n.Types() {
			if _, ok := peeringDBTypes[typ]; !ok {
				t.Errorf("AS%d has info type %q, which the mapping does not know", n.ASN, typ)
			}
		}
	}
}
