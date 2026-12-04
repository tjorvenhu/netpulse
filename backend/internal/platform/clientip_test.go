package platform

import (
	"net/http"
	"net/netip"
	"testing"
)

func TestClientIPFrom(t *testing.T) {
	trusted, err := ParseTrustedProxies("10.0.0.0/8, 172.16.0.0/12, 192.0.2.10, 2001:db8:ffff::/48")
	if err != nil {
		t.Fatal(err)
	}
	none := TrustedProxies{}

	tests := []struct {
		name    string
		remote  string
		xff     []string
		trusted TrustedProxies
		want    string // "" means the zero Addr
	}{
		{"direct connection, no header", "203.0.113.7:51000", nil, trusted, "203.0.113.7"},
		{"direct connection ignores a forged header", "203.0.113.7:51000", []string{"198.51.100.1"}, trusted, "203.0.113.7"},
		{"no trusted proxies configured: header never read", "10.0.0.5:4000", []string{"198.51.100.1"}, none, "10.0.0.5"},
		{"one trusted proxy", "10.0.0.5:4000", []string{"198.51.100.1"}, trusted, "198.51.100.1"},
		{"forged entry left of the real client loses", "10.0.0.5:4000", []string{"1.2.3.4, 198.51.100.1"}, trusted, "198.51.100.1"},
		{"forged entry that claims to be a trusted proxy loses", "10.0.0.5:4000", []string{"10.9.9.9, 198.51.100.1"}, trusted, "198.51.100.1"},
		{"two trusted proxies in a row", "10.0.0.5:4000", []string{"198.51.100.1, 172.16.3.3"}, trusted, "198.51.100.1"},
		{"forged, client, proxy, proxy", "10.0.0.5:4000", []string{"8.8.8.8, 198.51.100.1, 172.16.3.3, 10.1.1.1"}, trusted, "198.51.100.1"},
		{"several header lines are one chain", "10.0.0.5:4000", []string{"8.8.8.8", "198.51.100.1", "172.16.3.3"}, trusted, "198.51.100.1"},
		{"only trusted hops: leftmost is returned", "10.0.0.5:4000", []string{"10.2.2.2, 172.16.3.3"}, trusted, "10.2.2.2"},
		{"trusted proxy without header: the proxy itself", "10.0.0.5:4000", nil, trusted, "10.0.0.5"},
		{"empty header value", "10.0.0.5:4000", []string{""}, trusted, "10.0.0.5"},
		{"garbage at the right end stops the walk at the proxy", "10.0.0.5:4000", []string{"198.51.100.1, not-an-ip"}, trusted, "10.0.0.5"},
		{"garbage left of a trusted hop stops there", "10.0.0.5:4000", []string{"<script>, 172.16.3.3"}, trusted, "172.16.3.3"},
		{"empty element in the chain stops the walk", "10.0.0.5:4000", []string{"198.51.100.1, , 172.16.3.3"}, trusted, "172.16.3.3"},
		{"entry with port", "10.0.0.5:4000", []string{"198.51.100.1:1234"}, trusted, "198.51.100.1"},
		{"IPv6 client", "10.0.0.5:4000", []string{"2001:db8::1"}, trusted, "2001:db8::1"},
		{"IPv6 client in brackets with port", "10.0.0.5:4000", []string{"[2001:db8::1]:443"}, trusted, "2001:db8::1"},
		{"IPv6 trusted proxy", "[2001:db8:ffff::1]:4000", []string{"198.51.100.1"}, trusted, "198.51.100.1"},
		{"IPv6 peer outside the trusted network", "[2001:db8:1::1]:4000", []string{"198.51.100.1"}, trusted, "2001:db8:1::1"},
		{"IPv4-mapped peer is unmapped and matched", "[::ffff:10.0.0.5]:4000", []string{"198.51.100.1"}, trusted, "198.51.100.1"},
		{"IPv4-mapped client is unmapped", "10.0.0.5:4000", []string{"::ffff:198.51.100.1"}, trusted, "198.51.100.1"},
		{"single trusted address", "192.0.2.10:4000", []string{"198.51.100.1"}, trusted, "198.51.100.1"},
		{"neighbour of the single trusted address is not trusted", "192.0.2.11:4000", []string{"198.51.100.1"}, trusted, "192.0.2.11"},
		{"zone is dropped", "10.0.0.5:4000", []string{"fe80::1%eth0"}, trusted, "fe80::1"},
		{"unusable peer", "@", []string{"198.51.100.1"}, trusted, ""},
		{"peer without port", "203.0.113.7", nil, trusted, "203.0.113.7"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClientIPFrom(tc.remote, tc.xff, tc.trusted)
			var want netip.Addr
			if tc.want != "" {
				want = netip.MustParseAddr(tc.want)
			}
			if got != want {
				t.Fatalf("ClientIPFrom(%q, %q) = %v, want %v", tc.remote, tc.xff, got, want)
			}
		})
	}
}

func TestClientIPReadsAllHeaderLines(t *testing.T) {
	trusted, _ := ParseTrustedProxies("10.0.0.0/8")
	r, _ := http.NewRequest(http.MethodGet, "http://example.test/", nil)
	r.RemoteAddr = "10.0.0.5:4000"
	r.Header.Add("X-Forwarded-For", "6.6.6.6")
	r.Header.Add("X-Forwarded-For", "198.51.100.1")
	if got := ClientIP(r, trusted); got != netip.MustParseAddr("198.51.100.1") {
		t.Fatalf("got %v", got)
	}
}

func TestParseTrustedProxies(t *testing.T) {
	if _, err := ParseTrustedProxies("10.0.0.0/8, nonsense"); err == nil {
		t.Fatal("expected an error for an invalid entry")
	}
	empty, err := ParseTrustedProxies("  ")
	if err != nil || !empty.Empty() {
		t.Fatalf("empty list: %v %v", empty, err)
	}
	p, err := ParseTrustedProxies("10.1.2.3/8")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Contains(netip.MustParseAddr("10.200.0.1")) {
		t.Fatal("a prefix with host bits must be masked, not rejected")
	}
}

func TestRateLimitPrefix(t *testing.T) {
	tests := map[string]string{
		"198.51.100.77":            "198.51.100.0/24",
		"2001:db8:1234:5678::1":    "2001:db8:1234::/48",
		"::ffff:198.51.100.77":     "198.51.100.0/24",
		"2001:db8:1234:ffff:1::99": "2001:db8:1234::/48",
	}
	for in, want := range tests {
		if got := RateLimitPrefix(netip.MustParseAddr(in)).String(); got != want {
			t.Errorf("RateLimitPrefix(%s) = %s, want %s", in, got, want)
		}
	}
}
