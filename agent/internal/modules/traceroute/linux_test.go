//go:build linux

package traceroute

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// testNet is TEST-NET-1 (RFC 5737). Nothing on the Internet has these
// addresses, so a probe towards it can prove that routers answer without
// ever reaching a real host.
var testNet = netip.MustParsePrefix("192.0.2.0/24")

// defaultGateway reads the IPv4 default route from /proc/net/route.
func defaultGateway(t *testing.T) netip.Addr {
	t.Helper()
	f, err := os.Open("/proc/net/route")
	if err != nil {
		t.Skipf("no routing table: %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 || fields[1] != "00000000" {
			continue
		}
		flags, _ := strconv.ParseUint(fields[3], 16, 32)
		if flags&0x2 == 0 { // RTF_GATEWAY
			continue
		}
		v, err := strconv.ParseUint(fields[2], 16, 32)
		if err != nil {
			continue
		}
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(v)) // the kernel prints the address in host byte order
		return netip.AddrFrom4(b)
	}
	t.Skip("no IPv4 default gateway")
	return netip.Addr{}
}

func icmpModes(t *testing.T) []string {
	caps := Capabilities()
	var modes []string
	for _, mode := range []string{icmpModeDatagram, icmpModeRaw} {
		if reason, missing := caps.Missing["icmp_"+mode]; missing {
			t.Logf("icmp %s socket not available: %s", mode, reason)
			continue
		}
		modes = append(modes, mode)
	}
	return modes
}

// forcedICMP returns a module that uses the given ICMP socket type.
func forcedICMP(mode string) *Module {
	return &Module{open: func(env *measure.Env, cfg config, dst netip.Addr) (prober, error) {
		cfg.icmpMode = mode
		return openProber(env, cfg, dst)
	}}
}

func TestLinuxICMPSocketTypes(t *testing.T) {
	modes := icmpModes(t)
	if len(modes) == 0 {
		t.Skip("no ICMP socket type available")
	}
	hosts := []string{"127.0.0.1"}
	if hasIPv6Loopback() {
		hosts = append(hosts, "::1")
	}
	for _, mode := range modes {
		for _, host := range hosts {
			for _, paris := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/paris=%v", mode, host, paris), func(t *testing.T) {
					res := runModule(t, forcedICMP(mode), localEnv(), protocol.Target{Host: host},
						protocol.TracerouteParams{ProbesPerHop: 3, Paris: &paris}, 20*time.Second)
					logTrace(t, "icmp "+mode, res)
					expectOneHop(t, res, host, 3)
				})
			}
		}
	}
}

func TestLinuxICMPSocketTypeUnavailable(t *testing.T) {
	caps := Capabilities()
	for _, mode := range []string{icmpModeDatagram, icmpModeRaw} {
		reason, missing := caps.Missing["icmp_"+mode]
		if !missing {
			continue
		}
		res := runModule(t, forcedICMP(mode), localEnv(), protocol.Target{Host: "127.0.0.1"}, protocol.TracerouteParams{}, 5*time.Second)
		if res.ErrorClass != protocol.ErrUnsupported || !strings.Contains(res.ErrorDetail, reason) || res.BytesSent != 0 {
			t.Errorf("%s: class %q detail %q, want unsupported with %q", mode, res.ErrorClass, res.ErrorDetail, reason)
		}
		t.Logf("%s: %s", mode, res.ErrorDetail)
	}
}

func TestLinuxLoopbackUDPAndTCP(t *testing.T) {
	hosts := []string{"127.0.0.1"}
	if hasIPv6Loopback() {
		hosts = append(hosts, "::1")
	}
	for _, method := range []string{"udp", "tcp"} {
		for _, host := range hosts {
			for _, paris := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/paris=%v", method, host, paris), func(t *testing.T) {
					// Default ports: nothing listens there in the test
					// container. UDP ends with port unreachable, TCP with
					// a reset; both prove the destination.
					res := runModule(t, &Module{}, localEnv(), protocol.Target{Host: host},
						protocol.TracerouteParams{Method: method, ProbesPerHop: 3, Paris: &paris}, 20*time.Second)
					logTrace(t, method, res)
					expectOneHop(t, res, host, 3)
					if res.Traceroute.Hops[0].ICMPErr != "" {
						t.Errorf("the regular end of a %s trace is reported as error %q", method, res.Traceroute.Hops[0].ICMPErr)
					}
					wantPort := defaultUDPPort
					if method == "tcp" {
						wantPort = defaultTCPPort
					}
					if res.Traceroute.Port != wantPort {
						t.Errorf("port %d", res.Traceroute.Port)
					}
				})
			}
		}
	}
}

func TestLinuxTCPOpenPort(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepted, bytesSeen atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				n, _ := c.Read(make([]byte, 64))
				bytesSeen.Add(int64(n))
			}()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	for _, paris := range []bool{true, false} {
		res := runModule(t, &Module{}, localEnv(), protocol.Target{Host: "127.0.0.1", Port: port, Anchor: true},
			protocol.TracerouteParams{Method: "tcp", ProbesPerHop: 3, Paris: &paris}, 20*time.Second)
		logTrace(t, "tcp open port", res)
		expectOneHop(t, res, "127.0.0.1", 3)
	}
	time.Sleep(200 * time.Millisecond)
	if bytesSeen.Load() != 0 {
		t.Errorf("the probes sent %d bytes of data", bytesSeen.Load())
	}
	t.Logf("listener accepted %d connections, received 0 bytes", accepted.Load())
}

func TestLinuxUDPOpenPort(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 256)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(buf[:n], from)
		}
	}()
	port := pc.LocalAddr().(*net.UDPAddr).Port
	for _, paris := range []bool{true, false} {
		res := runModule(t, &Module{}, localEnv(), protocol.Target{Host: "127.0.0.1", Port: port, Anchor: true},
			protocol.TracerouteParams{Method: "udp", Paris: &paris}, 20*time.Second)
		logTrace(t, "udp open port", res)
		expectOneHop(t, res, "127.0.0.1", 2)
	}
}

// TestLinuxGateway traces to the default gateway (in a container: the bridge
// of the container network), one real hop away.
func TestLinuxGateway(t *testing.T) {
	gw := defaultGateway(t)
	env := localEnv(netip.PrefixFrom(gw, 32))
	type variant struct {
		name   string
		module *Module
		params protocol.TracerouteParams
	}
	var variants []variant
	for _, mode := range icmpModes(t) {
		variants = append(variants, variant{"icmp/" + mode, forcedICMP(mode), protocol.TracerouteParams{}})
	}
	no := false
	variants = append(variants,
		variant{"udp/paris", &Module{}, protocol.TracerouteParams{Method: "udp"}},
		variant{"udp", &Module{}, protocol.TracerouteParams{Method: "udp", Paris: &no}},
		variant{"tcp/paris", &Module{}, protocol.TracerouteParams{Method: "tcp"}},
		variant{"tcp", &Module{}, protocol.TracerouteParams{Method: "tcp", Paris: &no}},
	)
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			res := runModule(t, v.module, env, protocol.Target{Host: gw.String()}, v.params, 20*time.Second)
			logTrace(t, v.name+" to gateway "+gw.String(), res)
			if res.ErrorClass == protocol.ErrNoICMPReply {
				// A gateway may drop probes to itself (firewall). That is
				// its policy, not a defect of the prober.
				t.Skipf("gateway %s does not answer %s probes", gw, v.name)
			}
			expectOneHop(t, res, gw.String(), 2)
		})
	}
}

// firstHopTrace sends one probe with hop limit 1 towards TEST-NET-1. Linux
// routers limit ICMP errors to about one per second per destination, so the
// probe is repeated after a pause when the router stayed silent.
func firstHopTrace(t *testing.T, m *Module, method string, paris bool) protocol.Result {
	t.Helper()
	var res protocol.Result
	for attempt := 0; attempt < 4; attempt++ {
		time.Sleep(1100 * time.Millisecond)
		// The gateway is exempt so that its address is reported, see
		// TestLinuxPrivateHopIsMasked for the default.
		res = runModule(t, m, localEnv(testNet, netip.PrefixFrom(defaultGateway(t), 32)), protocol.Target{Host: "192.0.2.1"},
			protocol.TracerouteParams{Method: method, MaxTTL: 1, ProbesPerHop: 1, HopTimeoutMs: 500, Paris: &paris}, 20*time.Second)
		if res.ErrorClass != protocol.ErrNoICMPReply {
			break
		}
	}
	return res
}

// TestLinuxTimeExceeded makes the first router answer "time exceeded": the
// probes go towards TEST-NET-1 with a hop limit of 1, so they end at the
// default gateway. This exercises the socket error queue (and the raw socket
// parser) with real ICMP errors.
func TestLinuxTimeExceeded(t *testing.T) {
	if testing.Short() {
		t.Skip("waits a second per variant for the ICMP rate limit of the router")
	}
	gw := defaultGateway(t)
	type variant struct {
		name   string
		module *Module
		method string
		paris  bool
	}
	var variants []variant
	for _, mode := range icmpModes(t) {
		variants = append(variants, variant{"icmp/" + mode + "/paris", forcedICMP(mode), "icmp", true},
			variant{"icmp/" + mode, forcedICMP(mode), "icmp", false})
	}
	for _, method := range []string{"udp", "tcp"} {
		variants = append(variants, variant{method + "/paris", &Module{}, method, true}, variant{method, &Module{}, method, false})
	}
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			res := firstHopTrace(t, v.module, v.method, v.paris)
			logTrace(t, v.name+" towards 192.0.2.1, hop limit 1", res)
			if !res.Success {
				t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
			}
			d := res.Traceroute
			if d.Reached || d.HopCount != 1 || len(d.Hops) != 1 {
				t.Fatalf("reached=%v hop count %d hops %d", d.Reached, d.HopCount, len(d.Hops))
			}
			h := d.Hops[0]
			if len(h.Addrs) != 1 || h.Addrs[0] != gw.String() || h.Replies != 1 || h.ICMPErr != "" {
				t.Errorf("hop %+v, want one time exceeded reply from the gateway %s", h, gw)
			}
			if len(h.RTTsMs) != 1 || h.RTTsMs[0] < 0 || h.RTTsMs[0] > 400 {
				t.Errorf("rtts %v", h.RTTsMs)
			}
		})
	}
}

// TestLinuxRateLimitedHop sends three probes at once to the first router. Its
// ICMP rate limit lets only some of the answers through. That is the normal
// case on the Internet and must give a hop with fewer replies than probes, not
// a wrong responder and not a wrong round trip time.
func TestLinuxRateLimitedHop(t *testing.T) {
	if testing.Short() {
		t.Skip("waits a second per variant for the ICMP rate limit of the router")
	}
	gw := defaultGateway(t)
	for _, method := range []string{"icmp", "udp", "tcp"} {
		for _, paris := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/paris=%v", method, paris), func(t *testing.T) {
				if reason, missing := Capabilities().Missing[method]; missing {
					t.Skipf("%s not available: %s", method, reason)
				}
				time.Sleep(1100 * time.Millisecond)
				res := runModule(t, &Module{}, localEnv(testNet, netip.PrefixFrom(gw, 32)), protocol.Target{Host: "192.0.2.1"},
					protocol.TracerouteParams{Method: method, MaxTTL: 1, ProbesPerHop: 3, HopTimeoutMs: 1500, Paris: &paris}, 20*time.Second)
				logTrace(t, method, res)
				if res.ErrorClass != protocol.ErrNone && res.ErrorClass != protocol.ErrNoICMPReply {
					t.Fatalf("class %q (%s)", res.ErrorClass, res.ErrorDetail)
				}
				if len(res.Traceroute.Hops) != 1 {
					t.Fatalf("hops %+v", res.Traceroute.Hops)
				}
				h := res.Traceroute.Hops[0]
				if h.Replies > 3 || len(h.RTTsMs) != h.Replies {
					t.Errorf("hop %+v", h)
				}
				for _, a := range h.Addrs {
					if a != gw.String() {
						t.Errorf("responder %s, want the gateway %s", a, gw)
					}
				}
				for _, rtt := range h.RTTsMs {
					// The gateway is on the same host. A value near a
					// second would be the answer to a repeated SYN.
					if rtt < 0 || rtt > 400 {
						t.Errorf("rtt %v ms", rtt)
					}
				}
			})
		}
	}
}

// TestLinuxPrivateHopIsMasked: the first hop of a home node is its router,
// with an address of the operator's LAN. Unless the operator exempted it,
// the result names only its class, not the address, also not inside the
// path hash.
func TestLinuxPrivateHopIsMasked(t *testing.T) {
	gw := defaultGateway(t)
	class := netguard.CheckAddr(gw)
	if class == netguard.Allowed {
		t.Skipf("the gateway %s has a global address", gw)
	}
	var res protocol.Result
	for attempt := 0; attempt < 4; attempt++ {
		time.Sleep(1100 * time.Millisecond)
		res = runModule(t, &Module{}, localEnv(testNet), protocol.Target{Host: "192.0.2.1"},
			protocol.TracerouteParams{Method: "udp", MaxTTL: 1, ProbesPerHop: 1, HopTimeoutMs: 500}, 20*time.Second)
		if res.ErrorClass != protocol.ErrNoICMPReply {
			break
		}
	}
	logTrace(t, "udp towards 192.0.2.1, gateway not exempt", res)
	if !res.Success || len(res.Traceroute.Hops) != 1 {
		t.Fatalf("trace: %+v (%s %s)", res.Traceroute, res.ErrorClass, res.ErrorDetail)
	}
	h := res.Traceroute.Hops[0]
	if len(h.Addrs) != 0 || !slices.Equal(h.Masked, []string{string(class)}) || h.Replies != 1 || len(h.RTTsMs) != 1 {
		t.Errorf("hop %+v, want the gateway masked as %s with its reply", h, class)
	}
	if res.Traceroute.HopCount != 1 || res.Traceroute.PathHash == "" {
		t.Errorf("hop count %d, path hash %q", res.Traceroute.HopCount, res.Traceroute.PathHash)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), gw.String()) {
		t.Errorf("the result names the gateway %s: %s", gw, raw)
	}
}

// TestLinuxProberDoesNotProbeHops looks at the wire: with a raw socket
// that sees all ICMP traffic of the host, a trace towards TEST-NET-1 must not
// produce an echo request to anything else. Hop addresses are recorded, not
// probed.
func TestLinuxProberDoesNotProbeHops(t *testing.T) {
	gw := defaultGateway(t)
	if len(icmpModes(t)) == 0 {
		t.Skip("no ICMP socket type available")
	}
	// Count echo replies from the gateway: there must be none, because no
	// echo request is ever addressed to it.
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_RAW|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMP)
	if err != nil {
		t.Skipf("no raw socket to watch the traffic: %v", err)
	}
	defer unix.Close(fd)

	res := firstHopTrace(t, &Module{}, "icmp", true)
	if !res.Success || len(res.Traceroute.Hops) != 1 || len(res.Traceroute.Hops[0].Addrs) != 1 || res.Traceroute.Hops[0].Addrs[0] != gw.String() {
		t.Fatalf("trace: %+v (%s)", res.Traceroute, res.ErrorDetail)
	}
	time.Sleep(300 * time.Millisecond)
	buf := make([]byte, 1500)
	timeExceeded, echoReplies := 0, 0
	for {
		n, _, err := unix.Recvfrom(fd, buf, unix.MSG_DONTWAIT)
		if err != nil {
			break
		}
		msg, src, err := parseICMPv4(buf[:n], true)
		if err != nil || src != gw {
			continue
		}
		switch msg.typ {
		case icmp4TimeExceeded:
			timeExceeded++
		case icmp4EchoReply:
			echoReplies++
		}
	}
	if timeExceeded == 0 || echoReplies != 0 {
		t.Errorf("seen from the gateway: %d time exceeded, %d echo replies; want at least one and none", timeExceeded, echoReplies)
	}
}

// TestNetnsPath traces over a real path of two Linux routers. The path is
// built from network namespaces by testdata/netns.sh, which also starts this
// test; the addresses here are the ones of that script.
//
// The Guard exempts only the destinations. The routers answer from addresses
// it would refuse, which is fine: they are recorded, nothing is sent to them.
func TestNetnsPath(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_NETNS") != "1" {
		t.Skip("needs the network namespaces of testdata/netns.sh")
	}
	env := localEnv(
		netip.MustParsePrefix("192.0.2.10/32"), netip.MustParsePrefix("192.0.2.65/32"), netip.MustParsePrefix("192.0.2.129/32"),
		netip.MustParsePrefix("2001:db8:3::2/128"), netip.MustParsePrefix("2001:db8:f::1/128"),
	)
	type variant struct {
		name   string
		module *Module
		method string
		paris  bool
	}
	var variants []variant
	for _, paris := range []bool{true, false} {
		suffix := ""
		if paris {
			suffix = "/paris"
		}
		for _, mode := range icmpModes(t) {
			variants = append(variants, variant{"icmp/" + mode + suffix, forcedICMP(mode), "icmp", paris})
		}
		variants = append(variants, variant{"udp" + suffix, &Module{}, "udp", paris}, variant{"tcp" + suffix, &Module{}, "tcp", paris})
	}
	if len(variants) != 8 {
		t.Errorf("%d variants, the namespace should offer all 8", len(variants))
	}

	type hop struct {
		addr    string // "" for a silent hop
		icmpErr string
	}
	cases := []struct {
		name    string
		dst     string
		params  protocol.TracerouteParams
		hops    []hop
		reached bool
		// pause before each trace, for errors the routers send at most once
		// per second whatever the ICMP rate limit says (IPv4 route errors).
		pause time.Duration
	}{
		{"reached", "192.0.2.10", protocol.TracerouteParams{ProbesPerHop: 3},
			[]hop{{"192.0.2.1", ""}, {"192.0.2.6", ""}, {"192.0.2.10", ""}}, true, 0},
		{"reached ipv6", "2001:db8:3::2", protocol.TracerouteParams{ProbesPerHop: 3},
			[]hop{{"2001:db8:1::1", ""}, {"2001:db8:2::2", ""}, {"2001:db8:3::2", ""}}, true, 0},
		{"refused by a router", "192.0.2.129", protocol.TracerouteParams{ProbesPerHop: 1},
			[]hop{{"192.0.2.1", ""}, {"192.0.2.6", "admin_prohibited"}}, false, 1100 * time.Millisecond},
		{"refused by a router ipv6", "2001:db8:f::1", protocol.TracerouteParams{ProbesPerHop: 2},
			[]hop{{"2001:db8:1::1", ""}, {"2001:db8:2::2", "admin_prohibited"}}, false, 0},
		{"dropped by a router", "192.0.2.65", protocol.TracerouteParams{ProbesPerHop: 2, MaxSilentHops: 2, HopTimeoutMs: 200},
			[]hop{{"192.0.2.1", ""}, {}, {}}, false, 0},
		{"hop limit too small", "192.0.2.10", protocol.TracerouteParams{ProbesPerHop: 1, MaxTTL: 2},
			[]hop{{"192.0.2.1", ""}, {"192.0.2.6", ""}}, false, 0},
	}
	for _, tc := range cases {
		// The first packets on a fresh path wait for neighbour discovery,
		// which would show up as round trip time.
		warmUp := tc.params
		warmUp.Method, warmUp.ProbesPerHop = "udp", 1
		runModule(t, &Module{}, env, protocol.Target{Host: tc.dst}, warmUp, 30*time.Second)

		hashes := map[string]bool{}
		for _, v := range variants {
			t.Run(tc.name+"/"+v.name, func(t *testing.T) {
				time.Sleep(tc.pause)
				p := tc.params
				p.Method, p.Paris = v.method, &v.paris
				res := runModule(t, v.module, env, protocol.Target{Host: tc.dst}, p, 30*time.Second)
				logTrace(t, v.name+" to "+tc.dst, res)
				if !res.Success {
					t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
				}
				d := res.Traceroute
				if d.Reached != tc.reached || len(d.Hops) != len(tc.hops) {
					t.Fatalf("reached=%v with %d hops, want %v with %d", d.Reached, len(d.Hops), tc.reached, len(tc.hops))
				}
				answered := 0
				for i, want := range tc.hops {
					got := d.Hops[i]
					if got.TTL != i+1 || got.ICMPErr != want.icmpErr {
						t.Errorf("hop %d: %+v, want error %q", i+1, got, want.icmpErr)
					}
					if want.addr == "" {
						if got.Replies != 0 || len(got.Addrs) != 0 || len(got.RTTsMs) != 0 {
							t.Errorf("hop %d: %+v, want a silent hop", i+1, got)
						}
						continue
					}
					answered = i + 1
					if len(got.Addrs) != 1 || got.Addrs[0] != want.addr || got.Replies != p.ProbesPerHop || len(got.RTTsMs) != p.ProbesPerHop {
						t.Errorf("hop %d: %+v, want %d replies from %s", i+1, got, p.ProbesPerHop, want.addr)
					}
					for _, rtt := range got.RTTsMs {
						if rtt < 0 || rtt > 100 {
							t.Errorf("hop %d: rtt %v ms", i+1, rtt)
						}
					}
				}
				if d.HopCount != answered {
					t.Errorf("hop count %d, want %d", d.HopCount, answered)
				}
				if len(d.PathHash) != 32 {
					t.Errorf("path hash %q", d.PathHash)
				}
				hashes[d.PathHash] = true
			})
		}
		// One path, whatever the method.
		if len(hashes) > 1 {
			t.Errorf("%s: %d different path hashes for the same path", tc.name, len(hashes))
		}
	}
}

// TestLinuxCancel checks that a wait in poll ends when the context does. The
// probes go to a loopback UDP socket that never answers, so without the
// cancellation the run would wait three seconds per probe.
func TestLinuxCancel(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	port := pc.LocalAddr().(*net.UDPAddr).Port
	for _, paris := range []string{"true", "false"} {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(300*time.Millisecond, cancel)
		start := time.Now()
		res := (&Module{}).Run(ctx, localEnv(), measure.Request{
			Target: protocol.Target{Host: "127.0.0.1", Port: port, Anchor: true},
			Params: []byte(`{"method":"udp","hop_timeout_ms":3000,"probes_per_hop":3,"paris":` + paris + `}`),
		})
		cancel()
		if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
			t.Errorf("paris=%s: cancelled after 300 ms, returned after %v", paris, elapsed)
		}
		if res.Success || res.ErrorClass != protocol.ErrTimeout {
			t.Errorf("paris=%s: success=%v class %q", paris, res.Success, res.ErrorClass)
		}
	}
}

// TestRecordPackets prints real ICMP packets and error queue messages in hex,
// for use as test vectors in packet_test.go. Only with
// NETPULSE_TRACE_RECORD=1.
func TestRecordPackets(t *testing.T) {
	if os.Getenv("NETPULSE_TRACE_RECORD") != "1" {
		t.Skip("set NETPULSE_TRACE_RECORD=1 to run")
	}
	_ = defaultGateway(t)
	dst := netip.MustParseAddr("192.0.2.1")
	env := localEnv(testNet)
	pause := func() { time.Sleep(1200 * time.Millisecond) } // ICMP rate limit of the router

	// Raw socket: the whole time exceeded packet.
	cfg := config{method: methodICMP, maxTTL: 1, probes: 1, hopTimeout: time.Second, maxSilent: 1, paris: true, icmpMode: icmpModeRaw}
	if p, err := openProber(env, cfg, dst); err != nil {
		t.Logf("raw: %v", err)
	} else {
		ip := p.(*icmpProber)
		pause()
		if _, err := ip.Send(1, 7); err != nil {
			t.Fatal(err)
		}
		waitFDs(context.Background(), []unix.PollFd{{Fd: int32(ip.fd), Events: unix.POLLIN}}, time.Now().Add(time.Second))
		n, _, err := unix.Recvfrom(ip.fd, ip.buf, unix.MSG_DONTWAIT)
		t.Logf("raw icmp id=%#04x seq=7 tag=%#08x flow=%#04x: err=%v packet=%s", ip.id, ip.tag, ip.flow, err, hex.EncodeToString(ip.buf[:max(n, 0)]))
		p.Close()
	}

	record := func(name string, fd int, b *base) {
		waitFDs(context.Background(), []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, time.Now().Add(time.Second))
		n, oobn, _, _, err := unix.Recvmsg(fd, b.buf, b.oob, unix.MSG_ERRQUEUE|unix.MSG_DONTWAIT)
		if err != nil {
			t.Logf("%s: %v", name, err)
			return
		}
		cmsgs, _ := unix.ParseSocketControlMessage(b.oob[:oobn])
		for _, c := range cmsgs {
			t.Logf("%s: cmsg level=%d type=%d data=%s payload=%s", name, c.Header.Level, c.Header.Type,
				hex.EncodeToString(c.Data), hex.EncodeToString(b.buf[:n]))
		}
	}
	cfg.icmpMode = icmpModeDatagram
	if p, err := openProber(env, cfg, dst); err != nil {
		t.Logf("datagram: %v", err)
	} else {
		ip := p.(*icmpProber)
		pause()
		if _, err := ip.Send(1, 7); err != nil {
			t.Fatal(err)
		}
		t.Logf("datagram icmp id=%#04x seq=7 tag=%#08x flow=%#04x", ip.id, ip.tag, ip.flow)
		record("datagram icmp", ip.fd, &ip.base)
		p.Close()
	}
	cfg.method, cfg.port = methodUDP, defaultUDPPort
	if p, err := openProber(env, cfg, dst); err == nil {
		up := p.(*udpProber)
		pause()
		if _, err := up.Send(1, 7); err != nil {
			t.Fatal(err)
		}
		t.Logf("udp tag=%#08x seq=7", up.tag)
		record("udp", up.shared.fd, &up.base)
		p.Close()
	}
	cfg.method, cfg.port = methodTCP, defaultTCPPort
	if p, err := openProber(env, cfg, dst); err == nil {
		tp := p.(*tcpProber)
		pause()
		if _, err := tp.Send(1, 7); err != nil {
			t.Fatal(err)
		}
		fd := tp.socks[0].fd
		waitFDs(context.Background(), []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}, time.Now().Add(time.Second))
		t.Logf("tcp local port %d, SO_ERROR=%d", tp.localPort, clearPendingError(fd))
		record("tcp", fd, &tp.base)
		p.Close()
	}

	// Loopback, both families: echo replies as a raw socket delivers them and
	// the error queue message of a port unreachable.
	for _, host := range []string{"127.0.0.1", "::1"} {
		dst := netip.MustParseAddr(host)
		cfg := config{method: methodICMP, maxTTL: 1, probes: 1, hopTimeout: time.Second, maxSilent: 1, paris: true, icmpMode: icmpModeRaw}
		if p, err := openProber(localEnv(), cfg, dst); err != nil {
			t.Logf("raw %s: %v", host, err)
		} else {
			ip := p.(*icmpProber)
			if _, err := ip.Send(1, 7); err != nil {
				t.Fatal(err)
			}
			time.Sleep(100 * time.Millisecond)
			for {
				n, _, err := unix.Recvfrom(ip.fd, ip.buf, unix.MSG_DONTWAIT)
				if err != nil {
					break
				}
				t.Logf("raw icmp %s id=%#04x seq=7 tag=%#08x flow=%#04x: packet=%s", host, ip.id, ip.tag, ip.flow, hex.EncodeToString(ip.buf[:n]))
			}
			p.Close()
		}
		cfg.method, cfg.port = methodUDP, defaultUDPPort
		if p, err := openProber(localEnv(), cfg, dst); err == nil {
			up := p.(*udpProber)
			if _, err := up.Send(1, 7); err != nil {
				t.Fatal(err)
			}
			t.Logf("udp %s tag=%#08x seq=7", host, up.tag)
			record("udp "+host, up.shared.fd, &up.base)
			p.Close()
		}
	}
}
