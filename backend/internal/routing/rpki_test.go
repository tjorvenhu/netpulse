package routing

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func vrp(prefix string, maxLen uint8, asn uint32) VRP {
	return VRP{Prefix: netip.MustParsePrefix(prefix), MaxLength: maxLen, ASN: asn}
}

// TestValidateRFC6811 follows the definitions of RFC 6811 section 2.
func TestValidateRFC6811(t *testing.T) {
	table := NewVRPTable([]VRP{
		vrp("203.0.113.0/24", 24, 64496),
		vrp("198.51.100.0/22", 24, 64497),
		// Overlapping ROAs: the same prefix for two origins, and a covering
		// less specific for a third one.
		vrp("192.0.2.0/24", 24, 64500),
		vrp("192.0.2.0/24", 24, 64501),
		vrp("192.0.0.0/16", 16, 64502),
		// AS0: "do not route" (RFC 6483 section 4).
		vrp("100.64.0.0/10", 32, 0),
		// AS0 next to a real ROA for the same space.
		vrp("100.100.0.0/16", 16, 0),
		vrp("100.100.0.0/16", 24, 64510),
		vrp("2001:db8::/32", 48, 64496),
		vrp("2001:db8:ff00::/40", 40, 64499),
		vrp("0.0.0.0/0", 0, 64999), // covers everything at length 0 only
	})

	tests := []struct {
		name     string
		prefix   string
		origin   uint32
		status   RPKIStatus
		reason   string
		covering int
	}{
		{"valid exact", "203.0.113.0/24", 64496, RPKIValid, "", 2},
		{"invalid ASN", "203.0.113.0/24", 64511, RPKIInvalid, RPKIReasonASN, 2},
		{"invalid length", "203.0.113.128/25", 64496, RPKIInvalid, RPKIReasonLength, 2},
		{"invalid length with wrong ASN too", "203.0.113.128/25", 64511, RPKIInvalid, RPKIReasonASN, 2},
		{"valid within max length", "198.51.101.0/24", 64497, RPKIValid, "", 2},
		{"valid at ROA length", "198.51.100.0/22", 64497, RPKIValid, "", 2},
		{"invalid beyond max length", "198.51.101.0/25", 64497, RPKIInvalid, RPKIReasonLength, 2},
		{"less specific than the ROA is covered only by the default", "198.51.0.0/16", 64497, RPKIInvalid, RPKIReasonASN, 1},

		{"overlapping: first origin", "192.0.2.0/24", 64500, RPKIValid, "", 4},
		{"overlapping: second origin", "192.0.2.0/24", 64501, RPKIValid, "", 4},
		{"overlapping: covering ROA origin, too specific", "192.0.2.0/24", 64502, RPKIInvalid, RPKIReasonLength, 4},
		{"overlapping: covering ROA origin, exact", "192.0.0.0/16", 64502, RPKIValid, "", 2},
		{"overlapping: unrelated origin", "192.0.2.0/24", 64503, RPKIInvalid, RPKIReasonASN, 4},

		{"AS0 ROA makes any origin invalid", "100.64.1.0/24", 64496, RPKIInvalid, RPKIReasonASN, 2},
		{"AS0 never matches, even for origin 0", "100.64.1.0/24", 0, RPKIInvalid, RPKIReasonNoOrigin, 2},
		{"AS0 next to a matching ROA", "100.100.5.0/24", 64510, RPKIValid, "", 4},
		{"AS0 next to a ROA for someone else", "100.100.5.0/24", 64511, RPKIInvalid, RPKIReasonASN, 4},

		{"AS_SET origin, covered", "203.0.113.0/24", 0, RPKIInvalid, RPKIReasonNoOrigin, 2},

		{"IPv6 valid", "2001:db8:1::/48", 64496, RPKIValid, "", 1},
		{"IPv6 invalid length", "2001:db8:1:1::/64", 64496, RPKIInvalid, RPKIReasonLength, 1},
		{"IPv6 invalid ASN", "2001:db8::/32", 64499, RPKIInvalid, RPKIReasonASN, 1},
		{"IPv6 overlapping, more specific ROA wins for its origin", "2001:db8:ff00::/40", 64499, RPKIValid, "", 2},
		{"IPv6 not found", "2001:db9::/32", 64496, RPKINotFound, "", 0},
		{"IPv6 AS_SET origin, not covered", "2001:db9::/32", 0, RPKINotFound, "", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := table.Validate(netip.MustParsePrefix(tc.prefix), tc.origin)
			if got.Status != tc.status || got.Reason != tc.reason || got.CoveringCount != tc.covering {
				t.Errorf("Validate(%s, AS%d) = %s/%q with %d covering, want %s/%q with %d",
					tc.prefix, tc.origin, got.Status, got.Reason, got.CoveringCount, tc.status, tc.reason, tc.covering)
			}
			if len(got.Covering) != min(got.CoveringCount, maxCoveringVRPs) {
				t.Errorf("covering list has %d entries for count %d", len(got.Covering), got.CoveringCount)
			}
			for _, c := range got.Covering {
				if !c.Prefix.Contains(netip.MustParsePrefix(tc.prefix).Addr()) || c.Prefix.Bits() > netip.MustParsePrefix(tc.prefix).Bits() {
					t.Errorf("VRP %v does not cover %s", c, tc.prefix)
				}
			}
		})
	}
}

func TestValidateNotFoundWithoutDefault(t *testing.T) {
	table := NewVRPTable([]VRP{vrp("203.0.113.0/24", 24, 64496)})
	tests := []struct {
		prefix string
		origin uint32
		status RPKIStatus
	}{
		{"203.0.112.0/24", 64496, RPKINotFound},
		{"203.0.112.0/23", 64496, RPKINotFound}, // less specific: not covered
		{"203.0.113.0/24", 64496, RPKIValid},
		{"0.0.0.0/0", 64496, RPKINotFound},
	}
	for _, tc := range tests {
		if got := table.Validate(netip.MustParsePrefix(tc.prefix), tc.origin); got.Status != tc.status {
			t.Errorf("%s: %s, want %s", tc.prefix, got.Status, tc.status)
		}
	}
	var none *VRPTable
	if got := none.Validate(netip.MustParsePrefix("203.0.113.0/24"), 64496); got.Status != RPKIUnknown {
		t.Errorf("nil table: %s, want unknown", got.Status)
	}
	if none.Len() != 0 {
		t.Error("nil table has a length")
	}
}

func TestVRPTableDeduplicates(t *testing.T) {
	table := NewVRPTable([]VRP{
		vrp("203.0.113.0/24", 24, 64496),
		vrp("203.0.113.0/24", 24, 64496),
		vrp("203.0.113.77/24", 24, 64496), // host bits set: same VRP
		vrp("203.0.113.0/24", 25, 64496),
		{Prefix: netip.MustParsePrefix("203.0.113.0/24"), MaxLength: 23, ASN: 1}, // maxLength < length: dropped
		{Prefix: netip.MustParsePrefix("203.0.113.0/24"), MaxLength: 33, ASN: 1}, // out of range: dropped
	})
	if table.Len() != 2 {
		t.Errorf("table has %d VRPs, want 2", table.Len())
	}
}

func openFixture(t testing.TB, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// The fixtures are a sample of the export of 2026-12-03 in the three formats
// operators are likely to point the loader at.
func TestParseVRPFixtures(t *testing.T) {
	tests := []struct {
		file      string
		format    string
		generated bool
	}{
		{"vrps_routinator.json", "json", true},
		{"vrps_rpkiclient.json", "json", true},
		{"vrps.csv", "csv", false},
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			table, stats, err := ParseVRPs(openFixture(t, tc.file), 0)
			if err != nil {
				t.Fatal(err)
			}
			if stats.Format != tc.format || stats.Skipped != 0 || stats.Entries != 196 || table.Len() != 196 {
				t.Errorf("stats %+v, table %d", stats, table.Len())
			}
			if tc.generated != !stats.Generated.IsZero() {
				t.Errorf("generated: %v", stats.Generated)
			}
			if tc.generated && stats.Generated.UTC().Format(time.RFC3339) != "2026-12-03T21:49:28Z" {
				t.Errorf("generated at %s", stats.Generated.UTC().Format(time.RFC3339))
			}
			v4, v6 := table.Counts()
			if v4 == 0 || v6 == 0 || v4+v6 != table.Len() {
				t.Errorf("v4 %d, v6 %d", v4, v6)
			}
			checks := []struct {
				prefix string
				origin uint32
				status RPKIStatus
				reason string
			}{
				{"193.0.0.0/21", 3333, RPKIValid, ""},
				{"193.0.0.0/21", 64496, RPKIInvalid, RPKIReasonASN},
				{"193.0.0.0/24", 3333, RPKIInvalid, RPKIReasonLength},
				{"1.1.1.0/24", 13335, RPKIValid, ""},
				{"8.8.8.0/24", 15169, RPKIValid, ""},
				{"2001:67c:2e8::/48", 3333, RPKIValid, ""},
				{"2.56.15.0/24", 64496, RPKIInvalid, RPKIReasonASN}, // AS0 ROA
				{"192.0.2.0/24", 64496, RPKINotFound, ""},
			}
			for _, c := range checks {
				got := table.Validate(netip.MustParsePrefix(c.prefix), c.origin)
				if got.Status != c.status || got.Reason != c.reason {
					t.Errorf("%s AS%d: %s/%q, want %s/%q", c.prefix, c.origin, got.Status, got.Reason, c.status, c.reason)
				}
			}
		})
	}
}

func TestParseVRPsRejectsBrokenInput(t *testing.T) {
	tests := []struct {
		name  string
		input string
		limit int64
		want  string
	}{
		{"empty", "", 0, "empty"},
		{"html error page", "<html><body>502 Bad Gateway</body></html>", 0, "no ROA payloads"},
		{"json without roas", `{"metadata":{"generated":1}}`, 0, `no "roas" member`},
		{"empty roas", `{"roas":[]}`, 0, "no ROA payloads"},
		{"truncated", `{"roas":[{"asn":"AS1","prefix":"192.0.2.0/24","maxLength":24},`, 0, "VRP JSON"},
		{"roas is not an array", `{"roas":{"asn":"AS1"}}`, 0, "not an array"},
		{"mostly malformed", `{"roas":[{"asn":"AS1","prefix":"192.0.2.0/24","maxLength":24},{"asn":"x","prefix":"y","maxLength":1},{"asn":"x","prefix":"y","maxLength":1}]}`, 0, "malformed"},
		{"too large", `{"roas":[` + strings.Repeat(`{"asn":"AS1","prefix":"192.0.2.0/24","maxLength":24},`, 2000) + `{"asn":"AS1","prefix":"192.0.2.0/24","maxLength":24}]}`, 4096, "larger than the limit"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseVRPs(strings.NewReader(tc.input), tc.limit)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestParseVRPsToleratesFewBadEntries(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"roas":[`)
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&sb, `{"asn":%d,"prefix":"10.%d.%d.0/24","maxLength":24,"ta":"test"},`, 64496+i, i/256, i%256)
	}
	sb.WriteString(`{"asn":"ASx","prefix":"10.0.0.0/8","maxLength":8}],"aspas":[{"customer":"AS1","providers":["AS2"]}],"routerKeys":[]}`)
	table, stats, err := ParseVRPs(strings.NewReader(sb.String()), 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Skipped != 1 || table.Len() != 300 {
		t.Errorf("skipped %d, table %d", stats.Skipped, table.Len())
	}
}

func fixtureBytes(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVRPSourceFetch(t *testing.T) {
	body := fixtureBytes(t, "vrps_routinator.json")
	var requests, conditional atomic.Int32
	var userAgent atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		userAgent.Store(r.Header.Get("User-Agent"))
		if r.Header.Get("If-None-Match") == `"v1"` {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", "Thu, 03 Dec 2026 21:49:36 GMT")
		w.Header().Set("Content-Type", "application/json")
		// The real export is served gzip-compressed.
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write(body)
			_ = gz.Close()
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 3, 22, 0, 0, 0, time.UTC)
	src := &vrpSource{url: srv.URL + "/json", client: srv.Client(), userAgent: "netpulse-test", maxBytes: 1 << 20, minVRPs: 100, maxShrink: 0.2}
	load, err := src.Fetch(context.Background(), now, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if load.NotModified || load.Table.Len() != 196 || load.Stats.Bytes != int64(len(body)) {
		t.Fatalf("first load: %+v", load.Stats)
	}
	if got := load.DataTime.Format(time.RFC3339); got != "2026-12-03T21:49:28Z" {
		t.Errorf("data time %s, want the validator's own timestamp", got)
	}
	if userAgent.Load() != "netpulse-test" {
		t.Errorf("user agent %v", userAgent.Load())
	}

	// The second fetch is conditional and costs no download.
	load, err = src.Fetch(context.Background(), now.Add(time.Hour), 196, false)
	if err != nil {
		t.Fatal(err)
	}
	if !load.NotModified || load.Table != nil || conditional.Load() != 1 {
		t.Errorf("second load: not modified %v, conditional requests %d", load.NotModified, conditional.Load())
	}

	// force skips the conditional request.
	load, err = src.Fetch(context.Background(), now.Add(2*time.Hour), 196, true)
	if err != nil || load.NotModified || load.Table.Len() != 196 {
		t.Errorf("forced load: %v %+v", err, load.Stats)
	}
	if requests.Load() != 3 {
		t.Errorf("%d requests", requests.Load())
	}
}

func TestVRPSourceValidatesDownload(t *testing.T) {
	body := fixtureBytes(t, "vrps_routinator.json")
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	now := time.Date(2026, 12, 3, 22, 0, 0, 0, time.UTC)
	newSource := func() *vrpSource {
		return &vrpSource{url: srv.URL, client: srv.Client(), userAgent: "t", maxBytes: 1 << 20, minVRPs: 100, maxShrink: 0.2}
	}

	t.Run("fewer than the minimum", func(t *testing.T) {
		src := newSource()
		src.minVRPs = 1000
		if _, err := src.Fetch(context.Background(), now, 0, false); err == nil || !strings.Contains(err.Error(), "fewer than the required minimum") {
			t.Errorf("error %v", err)
		}
	})
	t.Run("shrink is rejected", func(t *testing.T) {
		src := newSource()
		// 196 entries against 300 in use is a drop of 35 %.
		_, err := src.Fetch(context.Background(), now, 300, false)
		if !errors.Is(err, ErrVRPShrink) {
			t.Errorf("error %v, want ErrVRPShrink", err)
		}
	})
	t.Run("shrink within the threshold", func(t *testing.T) {
		src := newSource()
		if _, err := src.Fetch(context.Background(), now, 240, false); err != nil {
			t.Errorf("a drop of 18 %% was rejected: %v", err)
		}
	})
	t.Run("shrink accepted when forced", func(t *testing.T) {
		src := newSource()
		load, err := src.Fetch(context.Background(), now, 300, true)
		if err != nil || load.Table.Len() != 196 {
			t.Errorf("forced: %v", err)
		}
	})
	t.Run("size limit", func(t *testing.T) {
		src := newSource()
		src.maxBytes = 2048
		if _, err := src.Fetch(context.Background(), now, 0, false); !errors.Is(err, errVRPTooLarge) {
			t.Errorf("error %v, want errVRPTooLarge", err)
		}
	})
	t.Run("http error", func(t *testing.T) {
		status = http.StatusBadGateway
		defer func() { status = http.StatusOK }()
		if _, err := newSource().Fetch(context.Background(), now, 0, false); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
			t.Errorf("error %v", err)
		}
	})
}

func TestVRPSourceFile(t *testing.T) {
	abs, err := filepath.Abs(filepath.Join("testdata", "vrps_rpkiclient.json"))
	if err != nil {
		t.Fatal(err)
	}
	u := "file://" + filepath.ToSlash(abs)
	if !strings.HasPrefix(filepath.ToSlash(abs), "/") {
		u = "file:///" + filepath.ToSlash(abs) // Windows drive path
	}
	src := &vrpSource{url: u, userAgent: "t", maxBytes: 1 << 20, minVRPs: 100, maxShrink: 0.2}
	load, err := src.Fetch(context.Background(), time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if load.Table.Len() != 196 {
		t.Errorf("table %d", load.Table.Len())
	}
}

func TestRPKIDataUnknownWhenMissingOrStale(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	prefix := netip.MustParsePrefix("203.0.113.0/24")
	table := NewVRPTable([]VRP{vrp("203.0.113.0/24", 24, 64496)})

	var none *rpkiData
	if got := none.validate(now, 24*time.Hour, prefix, 64496); got.Status != RPKIUnknown {
		t.Errorf("no data: %s", got.Status)
	}
	fresh := &rpkiData{table: table, dataTime: now.Add(-23 * time.Hour)}
	if got := fresh.validate(now, 24*time.Hour, prefix, 64496); got.Status != RPKIValid {
		t.Errorf("fresh data: %s", got.Status)
	}
	// Old data is not used for a guess: a route that would be "valid" is
	// reported as unknown.
	stale := &rpkiData{table: table, dataTime: now.Add(-25 * time.Hour)}
	if got := stale.validate(now, 24*time.Hour, prefix, 64496); got.Status != RPKIUnknown {
		t.Errorf("stale data: %s", got.Status)
	}
}

func BenchmarkValidate(b *testing.B) {
	var bld vrpBuilder
	for i := 0; i < 1_000_000; i++ {
		a := netip.AddrFrom4([4]byte{byte(1 + i>>16&0x7f), byte(i >> 8), byte(i), 0})
		_ = bld.Add(netip.PrefixFrom(a, 24), 24, uint32(64496+i%1000))
	}
	table := bld.Build()
	prefixes := make([]netip.Prefix, 1024)
	for i := range prefixes {
		prefixes[i] = netip.PrefixFrom(netip.AddrFrom4([4]byte{byte(1 + i%120), byte(i), byte(i * 7), 0}), 24)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		table.Validate(prefixes[i%len(prefixes)], 64500)
	}
}
