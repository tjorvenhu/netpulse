package main

import (
	"math"
	"math/rand/v2"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

func TestSpreadAddr(t *testing.T) {
	p := netip.MustParsePrefix("198.18.0.0/16")
	tests := []struct {
		i    int
		want string
	}{
		{0, "198.18.0.1"},
		{1, "198.18.1.1"},
		{255, "198.18.255.1"},
		{256, "198.18.0.2"},
		{257, "198.18.1.2"},
	}
	for _, tt := range tests {
		if got := spreadAddr(p, tt.i).String(); got != tt.want {
			t.Errorf("spreadAddr(%d) = %s, want %s", tt.i, got, tt.want)
		}
	}
	seen := map[netip.Addr]bool{}
	for i := range 254 * 256 {
		a := spreadAddr(p, i)
		if !p.Contains(a) || seen[a] || a.As4()[3] == 0 || a.As4()[3] == 255 {
			t.Fatalf("agent %d: address %s is outside, repeated, or a network/broadcast address", i, a)
		}
		seen[a] = true
	}
	if got := xffAddr(p, 0).String(); got != "198.18.0.1" {
		t.Errorf("xffAddr(0) = %s", got)
	}
}

func TestOptionsCheck(t *testing.T) {
	base := options{URL: "http://server:8080/", Token: "t", Agents: 10, EnrollRate: 1, EnrollWorkers: 1, Duration: time.Minute, SuccessRate: 0.9, RateFactor: 1}
	tests := []struct {
		name   string
		mutate func(o *options)
		ok     bool
	}{
		{"valid", func(*options) {}, true},
		{"no token", func(o *options) { o.Token = "" }, false},
		{"readers only need no token", func(o *options) { o.Token, o.Agents, o.Readers = "", 0, 3 }, true},
		{"relative url", func(o *options) { o.URL = "/x" }, false},
		{"xff prefix too small", func(o *options) { o.XFFCIDR, o.Agents = "198.18.0.0/24", 255 }, false},
		{"xff prefix fits", func(o *options) { o.XFFCIDR, o.Agents = "198.18.0.0/24", 254 }, true},
		{"xff prefix not ipv4", func(o *options) { o.XFFCIDR = "2001:db8::/48" }, false},
		{"success rate", func(o *options) { o.SuccessRate = 1.5 }, false},
		{"rate factor", func(o *options) { o.RateFactor = 0 }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := base
			tt.mutate(&o)
			err := o.check()
			if (err == nil) != tt.ok {
				t.Fatalf("check() = %v, want ok %v", err, tt.ok)
			}
			if err == nil && (o.Audience != "server:8080" || o.URL != "http://server:8080") {
				t.Errorf("normalized url %q audience %q", o.URL, o.Audience)
			}
		})
	}
}

func TestQuantile(t *testing.T) {
	v := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if quantile(v, 0.5) != 5 || quantile(v, 0.95) != 10 || quantile(v, 0.99) != 10 || quantile(nil, 0.5) != 0 {
		t.Errorf("quantiles %v %v %v", quantile(v, 0.5), quantile(v, 0.95), quantile(v, 0.99))
	}
}

// TestFakeResultShape checks what the agent API's validateResult checks:
// exactly the detail of the result's type, or none on a failure; finite,
// non-negative timings; addresses that parse; and the task's identity. The
// load runs check the rest: the server must reject none of them.
func TestFakeResultShape(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	now := time.Now()
	for _, typ := range []protocol.MeasurementType{protocol.TypePing, protocol.TypeDNS, protocol.TypeHTTP, protocol.TypeTCP,
		protocol.TypeTLS, protocol.TypeTraceroute, protocol.TypeNTP, protocol.TypeQUIC} {
		for _, success := range []float64{0, 1} {
			task := protocol.Task{ID: uuid.NewString(), Type: typ, Target: protocol.Target{ID: uuid.NewString(), Port: 443}, IntervalSec: 60}
			r := fakeResult(rng, task, now, now, 20, success)
			if r.TaskID != task.ID || r.Target != task.Target.ID || r.Type != typ || r.Success != (success == 1) {
				t.Fatalf("%s: identity %+v", typ, r)
			}
			if _, err := uuid.Parse(r.ID); err != nil {
				t.Fatalf("%s: id %q", typ, r.ID)
			}
			if _, err := netip.ParseAddr(r.ResolvedIP); err != nil {
				t.Fatalf("%s: resolved ip %q", typ, r.ResolvedIP)
			}
			details := map[protocol.MeasurementType]bool{
				protocol.TypePing: r.Ping != nil, protocol.TypeDNS: r.DNS != nil, protocol.TypeHTTP: r.HTTP != nil, protocol.TypeTCP: r.TCP != nil,
				protocol.TypeTLS: r.TLS != nil, protocol.TypeTraceroute: r.Traceroute != nil, protocol.TypeNTP: r.NTP != nil, protocol.TypeQUIC: r.QUIC != nil,
			}
			set := 0
			for dt, present := range details {
				if present {
					set++
					if dt != typ {
						t.Fatalf("%s carries a %s detail", typ, dt)
					}
				}
			}
			if set > 1 || (r.Success && set == 0) {
				t.Fatalf("%s success %v: %d details", typ, r.Success, set)
			}
			if !r.Success && r.ErrorClass == "" {
				t.Fatalf("%s: failure without error class", typ)
			}
			if math.IsNaN(r.DurationMs) || r.DurationMs < 0 {
				t.Fatalf("%s: duration %v", typ, r.DurationMs)
			}
			if tr := r.Traceroute; tr != nil {
				for _, h := range tr.Hops {
					for _, a := range h.Addrs {
						if _, err := netip.ParseAddr(a); err != nil {
							t.Fatalf("hop address %q", a)
						}
					}
					if len(h.Addrs)+len(h.Masked) > 16 {
						t.Fatalf("hop with %d responders", len(h.Addrs)+len(h.Masked))
					}
				}
			}
		}
	}
}
