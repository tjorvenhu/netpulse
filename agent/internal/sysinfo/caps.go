package sysinfo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Deps are the inputs of capability discovery.
type Deps struct {
	Env     *measure.Env
	Modules []measure.Module
	// Controller is the only remote host discovery talks to.
	Controller *url.URL
	StateDir   string
	Logger     *slog.Logger

	// The functions below default to the real network and exist for tests.
	Lookup   func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial     func(ctx context.Context, network, address string) (net.Conn, error)
	HasRoute func(ipVersion int) bool
}

// Report is the outcome of discovery.
type Report struct {
	Capabilities protocol.Capabilities
	// Unavailable lists built-in modules that cannot run on this host.
	Unavailable map[protocol.MeasurementType]string
}

// Addresses from the documentation ranges (RFC 5737, RFC 3849). Connecting a
// UDP socket sends nothing: it only asks the kernel for a route.
var routeProbe = map[int]string{4: "192.0.2.1:9", 6: "[2001:db8::1]:9"}

func hasRoute(ipVersion int) bool {
	network := "udp4"
	if ipVersion == 6 {
		network = "udp6"
	}
	c, err := net.Dial(network, routeProbe[ipVersion])
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func cleanToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if b.Len() >= 32 {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// controllerReach reports, per address family, whether the controller has an
// address in it and whether a TCP connection to it succeeds.
func controllerReach(ctx context.Context, d Deps) (has, ok map[int]bool) {
	has, ok = map[int]bool{}, map[int]bool{}
	if d.Controller == nil {
		return has, ok
	}
	host, port := d.Controller.Hostname(), d.Controller.Port()
	if port == "" {
		port = "443"
		if d.Controller.Scheme == "http" {
			port = "80"
		}
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	addrs, err := d.Lookup(lctx, host)
	cancel()
	if err != nil {
		return has, ok
	}
	tried := map[int]int{}
	for _, a := range addrs {
		a = a.Unmap()
		v := 4
		if a.Is6() {
			v = 6
		}
		has[v] = true
		if ok[v] || tried[v] >= 2 {
			continue
		}
		tried[v]++
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		c, err := d.Dial(dctx, "tcp", net.JoinHostPort(a.String(), port))
		cancel()
		if err == nil {
			c.Close()
			ok[v] = true
		}
	}
	return has, ok
}

// Discover probes the host. It asks every module whether it can run, checks
// the address families against the local routing table and the controller,
// and reads the size of the machine. It contacts no third party.
func Discover(ctx context.Context, d Deps) Report {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Lookup == nil {
		d.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			if a, err := netip.ParseAddr(host); err == nil {
				return []netip.Addr{a}, nil
			}
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	if d.Dial == nil {
		d.Dial = (&net.Dialer{}).DialContext
	}
	if d.HasRoute == nil {
		d.HasRoute = hasRoute
	}
	rep := Report{Unavailable: map[protocol.MeasurementType]string{}}
	caps := &rep.Capabilities
	caps.Types = []protocol.MeasurementType{}
	missing := map[string]string{}

	// Address families: a route must exist, and where the controller has
	// an address in the family, a connection to it must succeed.
	route := map[int]bool{4: d.HasRoute(4), 6: d.HasRoute(6)}
	has, reach := controllerReach(ctx, d)
	family := map[int]bool{}
	for _, v := range []int{4, 6} {
		name := "ipv4"
		if v == 6 {
			name = "ipv6"
		}
		switch {
		case !route[v]:
			missing[name] = "no route"
		case has[v] && !reach[v]:
			missing[name] = "route present, but the controller is not reachable over " + strings.ToUpper(name[:2]) + name[2:]
		default:
			family[v] = true
		}
	}
	if !family[4] && !family[6] && (route[4] || route[6]) {
		// The controller answers neither way although routes exist: it
		// is down or only reachable through a proxy. The routing table
		// is the better evidence then.
		family[4], family[6] = route[4], route[6]
		for _, name := range []string{"ipv4", "ipv6"} {
			if strings.HasPrefix(missing[name], "route present") {
				delete(missing, name)
			}
		}
		d.Logger.Info("capabilities: controller not directly reachable, address families taken from the routing table")
	}
	caps.IPv4, caps.IPv6 = family[4], family[6]

	env := *d.Env
	env.HasIPv4, env.HasIPv6 = caps.IPv4, caps.IPv6
	available := map[protocol.MeasurementType]bool{}
	for _, m := range d.Modules {
		mctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ok, reason := m.Available(mctx, &env)
		if ok {
			caps.Types = append(caps.Types, m.Type())
			available[m.Type()] = true
		} else {
			if reason == "" {
				reason = "not available"
			}
			rep.Unavailable[m.Type()] = reason
			missing[string(m.Type())] = reason
		}
		if det, isDetailer := m.(measure.CapabilityDetailer); isDetailer {
			for key, c := range det.CapabilityDetails(mctx, &env) {
				switch key {
				case "icmp_raw":
					caps.ICMPRaw = c.OK
				case "icmp_datagram":
					caps.ICMPDatagram = c.OK
				case "traceroute_tcp":
					caps.TracerouteTCP = c.OK
					if c.OK {
						caps.TracerouteMethods = append(caps.TracerouteMethods, "tcp")
					}
				case "traceroute_icmp", "traceroute_udp":
					if c.OK {
						caps.TracerouteMethods = append(caps.TracerouteMethods, strings.TrimPrefix(key, "traceroute_"))
					}
				default:
					continue
				}
				if !c.OK && c.Reason != "" {
					missing[key] = c.Reason
				}
			}
		}
		cancel()
	}
	caps.ICMP = caps.ICMPRaw || caps.ICMPDatagram || available[protocol.TypePing]
	caps.TCP = available[protocol.TypeTCP]
	caps.QUIC = available[protocol.TypeQUIC]
	caps.DNS = available[protocol.TypeDNS]
	caps.Traceroute = available[protocol.TypeTraceroute]
	sort.Strings(caps.TracerouteMethods)
	if pc, err := net.ListenPacket("udp", ":0"); err == nil {
		pc.Close()
		caps.UDP = true
	} else {
		missing["udp"] = "cannot open a UDP socket"
	}

	caps.CPUCores = runtime.NumCPU()
	caps.MemoryMB = int(totalMemory() >> 20)
	if free := diskFree(d.StateDir); free >= 0 {
		caps.DiskFreeMB = int(free >> 20)
	}
	caps.TimeSource = timeSource()
	if len(missing) > 0 {
		caps.Missing = missing
	}
	return rep
}

// Hash returns a short digest of what the controller must know about: the
// capabilities and the local limits. Values that drift without meaning
// (free disk space, clock offset) are left out, so that the hash only
// changes when something has to be reported again.
func Hash(caps protocol.Capabilities, limits protocol.LocalLimits) string {
	caps.DiskFreeMB, caps.ClockOffsetMs = 0, nil
	data, _ := json.Marshal(struct {
		C protocol.Capabilities
		L protocol.LocalLimits
	}{caps, limits})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// Runtime names what the agent runs in: native, docker, podman or
// kubernetes.
func Runtime() string {
	switch {
	case os.Getenv("KUBERNETES_SERVICE_HOST") != "":
		return "kubernetes"
	case os.Getenv("container") == "podman" || exists("/run/.containerenv"):
		return "podman"
	case os.Getenv("container") == "docker" || exists("/.dockerenv"):
		return "docker"
	}
	return "native"
}

// AgentInfo describes the build and the host class.
func AgentInfo(version, commit string, profile protocol.Profile, channel string, autoUpdate bool, startedAt time.Time) protocol.AgentInfo {
	family, osVersion := osRelease()
	return protocol.AgentInfo{
		Version: version, Commit: commit,
		OS: runtime.GOOS, OSFamily: family, OSVersion: osVersion, Arch: runtime.GOARCH,
		Runtime: Runtime(), Profile: profile, Channel: channel, AutoUpdate: autoUpdate,
		StartedAt: startedAt.UTC().Truncate(time.Millisecond),
	}
}
