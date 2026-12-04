package safedial

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckAddr(t *testing.T) {
	cases := []struct {
		addr string
		ok   bool
	}{
		{"8.8.8.8", true},
		{"193.0.6.139", true},
		{"2001:67c:2e8:22::c100:68b", true},
		{"2606:4700:4700::1111", true},
		{"0.0.0.0", false},
		{"0.1.2.3", false},
		{"10.0.0.1", false},
		{"100.64.0.1", false},
		{"100.127.255.254", false},
		{"100.100.100.200", false},
		{"168.63.129.16", false},
		{"::ffff:168.63.129.16", false},
		{"fd00:ec2::254", false},
		{"168.63.129.17", true},
		{"127.0.0.1", false},
		{"127.255.255.254", false},
		{"169.254.169.254", false},
		{"169.254.0.1", false},
		{"172.16.0.1", false},
		{"172.31.255.255", false},
		{"172.32.0.1", true},
		{"192.0.0.8", false},
		{"192.0.2.1", false},
		{"192.88.99.1", false},
		{"192.168.1.1", false},
		{"198.18.0.1", false},
		{"198.19.255.255", false},
		{"198.51.100.7", false},
		{"203.0.113.9", false},
		{"224.0.0.1", false},
		{"239.255.255.250", false},
		{"240.0.0.1", false},
		{"255.255.255.255", false},
		{"::", false},
		{"::1", false},
		{"::ffff:127.0.0.1", false},
		{"::ffff:10.0.0.1", false},
		{"::ffff:169.254.169.254", false},
		{"::ffff:8.8.8.8", true},
		{"64:ff9b::7f00:1", false},
		{"64:ff9b::808:808", false},
		{"64:ff9b:1::1", false},
		{"100::1", false},
		{"2001::1", false},
		{"2001:db8::1", false},
		{"2002:7f00:1::1", false},
		{"3fff::1", false},
		{"fc00::1", false},
		{"fd00:ec2::254", false},
		{"fe80::1", false},
		{"fe80::1%eth0", false},
		{"ff02::1", false},
		{"4000::1", false},
	}
	for _, c := range cases {
		err := CheckAddr(netip.MustParseAddr(c.addr))
		if c.ok && err != nil {
			t.Errorf("%s: unexpected refusal: %v", c.addr, err)
		}
		if !c.ok {
			if err == nil {
				t.Errorf("%s: allowed, want refusal", c.addr)
			} else if !errors.Is(err, ErrBlockedAddress) {
				t.Errorf("%s: error does not wrap ErrBlockedAddress: %v", c.addr, err)
			}
		}
	}
	if err := CheckAddr(netip.Addr{}); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("zero address: %v", err)
	}
}

func TestCheckURL(t *testing.T) {
	cases := []struct {
		name string
		p    Policy
		url  string
		ok   bool
	}{
		{"https public", Policy{}, "https://hooks.example.org/x", true},
		{"http refused", Policy{}, "http://hooks.example.org/x", false},
		{"http dev option", Policy{AllowHTTP: true}, "http://hooks.example.org/x", true},
		{"file scheme", Policy{AllowHTTP: true}, "file:///etc/passwd", false},
		{"gopher scheme", Policy{}, "gopher://example.org/", false},
		{"no host", Policy{}, "https:///x", false},
		{"userinfo", Policy{}, "https://user:pw@example.org/", false},
		{"loopback literal", Policy{}, "https://127.0.0.1/x", false},
		{"loopback v6 literal", Policy{}, "https://[::1]/x", false},
		{"mapped literal", Policy{}, "https://[::ffff:127.0.0.1]/x", false},
		{"metadata literal", Policy{}, "https://169.254.169.254/latest/meta-data", false},
		{"decimal host is not an ip literal but localhost is refused", Policy{}, "https://localhost/x", false},
		{"sub localhost", Policy{}, "https://a.localhost/x", false},
		{"bad port", Policy{}, "https://example.org:0/x", false},
		{"allow list hit", Policy{AllowedHosts: []string{"discord.com", ".slack.com"}}, "https://hooks.slack.com/services/T/B/x", true},
		{"allow list exact", Policy{AllowedHosts: []string{"discord.com"}}, "https://discord.com/api/webhooks/1/x", true},
		{"allow list miss", Policy{AllowedHosts: []string{"discord.com"}}, "https://discord.com.evil.example/api", false},
		{"allow list suffix trick", Policy{AllowedHosts: []string{".slack.com"}}, "https://notslack.com/", false},
		{"private with dev option", Policy{AllowPrivate: true, AllowHTTP: true}, "http://127.0.0.1:8080/x", true},
	}
	for _, c := range cases {
		_, err := c.p.CheckURL(c.url)
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestControlChecksTheSocketAddress(t *testing.T) {
	p := Policy{}
	for addr, ok := range map[string]bool{
		"8.8.8.8:443":                true,
		"127.0.0.1:443":              false,
		"[::ffff:10.1.2.3]:443":      false,
		"[fd00:ec2::254]:80":         false,
		"8.8.8.8:0":                  false,
		"not-an-address":             false,
		"[2606:4700:4700::1111]:443": true,
	} {
		err := p.Control("tcp4", addr, nil)
		if (err == nil) != ok {
			t.Errorf("%s: err=%v, want ok=%v", addr, err, ok)
		}
	}
	if err := p.Control("udp", "8.8.8.8:53", nil); err == nil {
		t.Error("udp must be refused")
	}
	if err := (Policy{AllowPrivate: true}).Control("tcp", "127.0.0.1:1", nil); err != nil {
		t.Errorf("AllowPrivate: %v", err)
	}
}

// A hostname that answers with a public address during validation and with a
// loopback address when the connection is made must not reach the local server.
func TestRebindingIsRefusedAtConnectTime(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	var lookups atomic.Int32
	p := Policy{AllowHTTP: true, Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::ffff:127.0.0.1")}, nil
	}}
	raw := "http://rebind.example.test:" + port + "/hook"
	u, err := p.CheckURL(raw)
	if err != nil {
		t.Fatalf("CheckURL: %v", err)
	}
	if _, err := p.Resolve(context.Background(), u.Hostname()); err != nil {
		t.Fatalf("first resolution must pass: %v", err)
	}
	client := NewClient(p, 2*time.Second)
	resp, err := client.Get(raw)
	if err == nil {
		resp.Body.Close()
		t.Fatal("request succeeded, want refusal")
	}
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("error does not wrap ErrBlockedAddress: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("local server was reached %d times", hits.Load())
	}
}

// Even if the resolver step were bypassed, the Control hook refuses the socket.
func TestDialerControlRefusesLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, err = Policy{}.Dialer(time.Second).Dial("tcp", ln.Addr().String())
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("want ErrBlockedAddress, got %v", err)
	}
	c, err := Policy{AllowPrivate: true}.Dialer(time.Second).Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("AllowPrivate dial: %v", err)
	}
	c.Close()
}

func TestMixedAnswerUsesOnlyPublicAddresses(t *testing.T) {
	p := Policy{Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("8.8.4.4")}, nil
	}}
	got, err := p.Resolve(context.Background(), "mixed.example.test")
	if err != nil || len(got) != 1 || got[0].String() != "8.8.4.4" {
		t.Fatalf("got %v, %v", got, err)
	}
	p.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
	}
	if _, err := p.Resolve(context.Background(), "private.example.test"); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("want ErrBlockedAddress, got %v", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetHits.Add(1) }))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()
	client := NewClient(Policy{AllowHTTP: true, AllowPrivate: true}, 2*time.Second)
	resp, err := client.Get(redirector.URL)
	if err != nil {
		t.Fatal(err)
	}
	Drain(resp.Body, 1024)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status %d, want 302 returned as is", resp.StatusCode)
	}
	if targetHits.Load() != 0 {
		t.Fatal("redirect was followed")
	}
}

func TestDrainCapsTheBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := strings.Repeat("x", 1<<16)
		for i := 0; i < 64; i++ {
			if _, err := w.Write([]byte(chunk)); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	client := NewClient(Policy{AllowHTTP: true, AllowPrivate: true}, 5*time.Second)
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cr := &countingBody{rc: resp.Body}
	Drain(cr, 4096)
	if cr.n > 4096 {
		t.Fatalf("read %d bytes, cap is 4096", cr.n)
	}
	if !cr.closed {
		t.Fatal("body not closed")
	}
}

type countingBody struct {
	rc interface {
		Read([]byte) (int, error)
		Close() error
	}
	n      int
	closed bool
}

func (c *countingBody) Read(p []byte) (int, error) { n, err := c.rc.Read(p); c.n += n; return n, err }
func (c *countingBody) Close() error               { c.closed = true; return c.rc.Close() }
