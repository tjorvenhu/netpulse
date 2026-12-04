package sysinfo

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/protocol"
)

type fakeModule struct {
	t       protocol.MeasurementType
	ok      bool
	reason  string
	details map[string]measure.CapabilityDetail
}

func (m fakeModule) Type() protocol.MeasurementType                         { return m.t }
func (fakeModule) Validate(protocol.Target, json.RawMessage) error          { return nil }
func (fakeModule) Cost(protocol.Target, json.RawMessage) measure.Cost       { return measure.Cost{} }
func (m fakeModule) Available(context.Context, *measure.Env) (bool, string) { return m.ok, m.reason }
func (fakeModule) Run(context.Context, *measure.Env, measure.Request) protocol.Result {
	return protocol.Result{}
}

type detailedModule struct{ fakeModule }

func (m detailedModule) CapabilityDetails(context.Context, *measure.Env) map[string]measure.CapabilityDetail {
	return m.details
}

type nopConn struct{ net.Conn }

func (nopConn) Close() error { return nil }

func TestDiscoverAddressFamilies(t *testing.T) {
	v4, v6 := netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("2001:db8::7")
	tests := []struct {
		name       string
		route      map[int]bool
		addrs      []netip.Addr
		lookupErr  bool
		reachable  map[string]bool // by family: "4", "6"
		ipv4, ipv6 bool
		missing    map[string]string
	}{
		{"dual stack, controller reachable both ways", map[int]bool{4: true, 6: true}, []netip.Addr{v4, v6},
			false, map[string]bool{"4": true, "6": true}, true, true, nil},
		{"ipv6 route but no ipv6 path to the controller", map[int]bool{4: true, 6: true}, []netip.Addr{v4, v6},
			false, map[string]bool{"4": true}, true, false, map[string]string{"ipv6": "route present, but the controller is not reachable over IPv6"}},
		{"no ipv6 route", map[int]bool{4: true}, []netip.Addr{v4, v6},
			false, map[string]bool{"4": true, "6": true}, true, false, map[string]string{"ipv6": "no route"}},
		{"controller has no ipv6 address: the route decides", map[int]bool{4: true, 6: true}, []netip.Addr{v4},
			false, map[string]bool{"4": true}, true, true, nil},
		{"ipv6 only host", map[int]bool{6: true}, []netip.Addr{v4, v6},
			false, map[string]bool{"6": true}, false, true, map[string]string{"ipv4": "no route"}},
		{"controller down: the routes decide", map[int]bool{4: true, 6: true}, []netip.Addr{v4, v6},
			false, map[string]bool{}, true, true, nil},
		{"controller name does not resolve: the routes decide", map[int]bool{4: true}, nil,
			true, nil, true, false, map[string]string{"ipv6": "no route"}},
		{"no network at all", map[int]bool{}, []netip.Addr{v4},
			false, nil, false, false, map[string]string{"ipv4": "no route", "ipv6": "no route"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var dialed []string
			rep := Discover(context.Background(), Deps{
				Env:        &measure.Env{},
				Controller: &url.URL{Scheme: "https", Host: "controller.example.org"},
				StateDir:   t.TempDir(),
				HasRoute:   func(v int) bool { return tc.route[v] },
				Lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
					if host != "controller.example.org" {
						t.Errorf("lookup of %q: discovery must only ask for the controller", host)
					}
					if tc.lookupErr {
						return nil, errors.New("no such host")
					}
					return tc.addrs, nil
				},
				Dial: func(_ context.Context, network, address string) (net.Conn, error) {
					dialed = append(dialed, address)
					fam := "4"
					if strings.HasPrefix(address, "[") {
						fam = "6"
					}
					if tc.reachable[fam] {
						return nopConn{}, nil
					}
					return nil, errors.New("unreachable")
				},
			})
			c := rep.Capabilities
			if c.IPv4 != tc.ipv4 || c.IPv6 != tc.ipv6 {
				t.Errorf("ipv4=%v ipv6=%v, want %v %v", c.IPv4, c.IPv6, tc.ipv4, tc.ipv6)
			}
			for k, want := range tc.missing {
				if c.Missing[k] != want {
					t.Errorf("missing[%s] = %q, want %q", k, c.Missing[k], want)
				}
			}
			for _, k := range []string{"ipv4", "ipv6"} {
				if _, wanted := tc.missing[k]; !wanted && c.Missing[k] != "" {
					t.Errorf("unexpected missing[%s] = %q", k, c.Missing[k])
				}
			}
			for _, a := range dialed {
				if a != "198.51.100.7:443" && a != "[2001:db8::7]:443" {
					t.Errorf("discovery connected to %s: only the controller may be contacted", a)
				}
			}
		})
	}
}

func TestDiscoverModulesAndHost(t *testing.T) {
	mods := []measure.Module{
		fakeModule{t: protocol.TypeDNS, ok: true},
		detailedModule{fakeModule{t: protocol.TypePing, ok: true, details: map[string]measure.CapabilityDetail{
			"icmp_raw":      {OK: false, Reason: "CAP_NET_RAW not granted"},
			"icmp_datagram": {OK: true},
			"something":     {OK: true},
		}}},
		fakeModule{t: protocol.TypeQUIC, ok: false, reason: "UDP blocked"},
		fakeModule{t: protocol.TypeTCP, ok: true},
		detailedModule{fakeModule{t: protocol.TypeTraceroute, ok: false, details: map[string]measure.CapabilityDetail{
			"traceroute_tcp": {OK: false, Reason: "needs raw sockets"},
		}}},
	}
	dir := t.TempDir()
	rep := Discover(context.Background(), Deps{
		Env: &measure.Env{}, Modules: mods, StateDir: dir,
		HasRoute: func(int) bool { return true },
	})
	c := rep.Capabilities
	if !slices.Equal(c.Types, []protocol.MeasurementType{protocol.TypeDNS, protocol.TypePing, protocol.TypeTCP}) {
		t.Errorf("types = %v", c.Types)
	}
	if !c.ICMP || c.ICMPRaw || !c.ICMPDatagram || !c.TCP || !c.DNS || c.QUIC || c.Traceroute || c.TracerouteTCP || !c.UDP {
		t.Errorf("flags = %+v", c)
	}
	want := map[string]string{
		"icmp_raw": "CAP_NET_RAW not granted", "quic": "UDP blocked",
		"traceroute": "not available", "traceroute_tcp": "needs raw sockets",
	}
	for k, v := range want {
		if c.Missing[k] != v {
			t.Errorf("missing[%s] = %q, want %q", k, c.Missing[k], v)
		}
	}
	if len(c.Missing) != len(want) {
		t.Errorf("missing = %v", c.Missing)
	}
	if rep.Unavailable[protocol.TypeQUIC] != "UDP blocked" || rep.Unavailable[protocol.TypeTraceroute] == "" || len(rep.Unavailable) != 2 {
		t.Errorf("unavailable = %v", rep.Unavailable)
	}
	if c.CPUCores != runtime.NumCPU() || c.CPUCores < 1 {
		t.Errorf("cpu cores = %d", c.CPUCores)
	}
	switch runtime.GOOS {
	case "linux", "windows", "darwin":
		if c.MemoryMB < 64 {
			t.Errorf("memory = %d MB", c.MemoryMB)
		}
		if c.DiskFreeMB <= 0 {
			t.Errorf("disk free = %d MB", c.DiskFreeMB)
		}
	}
	if !slices.Contains([]string{"ntp", "chrony", "systemd-timesyncd", "w32time", "unknown"}, c.TimeSource) {
		t.Errorf("time source = %q", c.TimeSource)
	}
	if c.ClockOffsetMs != nil {
		t.Error("discovery must not invent a clock offset")
	}
}

// The report must not carry anything that identifies the host or operator.
func TestNothingIdentifyingIsCollected(t *testing.T) {
	rep := Discover(context.Background(), Deps{Env: &measure.Env{}, StateDir: t.TempDir(), HasRoute: func(int) bool { return false }})
	info := AgentInfo("1.2.3", "abc", protocol.ProfileBalanced, "stable", false, time.Now())
	data, _ := json.Marshal(struct {
		C protocol.Capabilities
		A protocol.AgentInfo
	}{rep.Capabilities, info})
	if host, err := os.Hostname(); err == nil && len(host) >= 4 && strings.Contains(strings.ToLower(string(data)), strings.ToLower(host)) {
		t.Errorf("the report contains the hostname %q: %s", host, data)
	}
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if mac := ifc.HardwareAddr.String(); len(mac) >= 17 && strings.Contains(strings.ToLower(string(data)), mac) {
			t.Errorf("the report contains a MAC address")
		}
	}
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH || info.Version != "1.2.3" || info.Runtime == "" {
		t.Errorf("agent info = %+v", info)
	}
	if len(info.OSFamily) > 32 || len(info.OSVersion) > 32 {
		t.Errorf("os fields too long: %+v", info)
	}
}

func TestHash(t *testing.T) {
	off := int64(12)
	a := protocol.Capabilities{Types: []protocol.MeasurementType{protocol.TypeTCP}, IPv4: true, DiskFreeMB: 100}
	b := a
	b.DiskFreeMB, b.ClockOffsetMs = 5, &off
	l := protocol.LocalLimits{MaxConcurrent: 4}
	if Hash(a, l) != Hash(b, l) {
		t.Error("free disk space or clock offset changed the hash")
	}
	if len(Hash(a, l)) != 32 {
		t.Errorf("hash = %q", Hash(a, l))
	}
	c := a
	c.IPv6 = true
	if Hash(a, l) == Hash(c, l) {
		t.Error("a capability change did not change the hash")
	}
	if Hash(a, l) == Hash(a, protocol.LocalLimits{MaxConcurrent: 5}) {
		t.Error("a limit change did not change the hash")
	}
	if a.DiskFreeMB != 100 {
		t.Error("Hash modified its argument")
	}
}

func TestCleanToken(t *testing.T) {
	for in, want := range map[string]string{
		"Ubuntu": "ubuntu", "22.04": "22.04", "opensuse-leap": "opensuse-leap", "a b;c\n$(x)": "abcx",
		strings.Repeat("x", 100): strings.Repeat("x", 32), "": "",
	} {
		if got := cleanToken(in); got != want {
			t.Errorf("cleanToken(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSampler(t *testing.T) {
	start := time.Now()
	s := NewSampler(nil, start)
	// Use some CPU so that there is something to measure.
	deadline := time.Now().Add(300 * time.Millisecond)
	x := 0
	for time.Now().Before(deadline) {
		for i := 0; i < 1000; i++ {
			x += i * i
		}
	}
	_ = x
	cpu, rss := s.Sample()
	if rss < 1 || rss > 4096 {
		t.Errorf("rss = %v MB", rss)
	}
	switch runtime.GOOS {
	case "linux", "windows", "darwin":
		if cpu <= 0 || cpu > 100*float64(runtime.NumCPU()) {
			t.Errorf("cpu = %v%% after a busy loop", cpu)
		}
	}
	// An idle interval measures close to nothing.
	time.Sleep(300 * time.Millisecond)
	if idle, _ := s.Sample(); idle < 0 || idle > 60 {
		t.Errorf("cpu = %v%% while idle", idle)
	}
}

func TestTracerouteMethodsReported(t *testing.T) {
	mods := []measure.Module{
		detailedModule{fakeModule{t: protocol.TypeTraceroute, ok: true, details: map[string]measure.CapabilityDetail{
			"traceroute_tcp":  {OK: true},
			"traceroute_icmp": {OK: true},
			"traceroute_udp":  {OK: false, Reason: "port probes need raw sockets"},
		}}},
	}
	rep := Discover(context.Background(), Deps{
		Env: &measure.Env{}, Modules: mods, StateDir: t.TempDir(),
		HasRoute: func(int) bool { return true },
	})
	c := rep.Capabilities
	if !c.Traceroute || !c.TracerouteTCP {
		t.Errorf("traceroute = %v, tcp = %v", c.Traceroute, c.TracerouteTCP)
	}
	if !slices.Equal(c.TracerouteMethods, []string{"icmp", "tcp"}) {
		t.Errorf("methods = %v", c.TracerouteMethods)
	}
	if c.Missing["traceroute_udp"] != "port probes need raw sockets" {
		t.Errorf("missing = %v", c.Missing)
	}
}
