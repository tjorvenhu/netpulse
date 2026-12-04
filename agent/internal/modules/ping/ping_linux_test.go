package ping

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// unusedNeighbour returns an address on the test machine's own private /24
// that is very unlikely to be in use. Pinging it never leaves the local
// segment: the kernel fails to resolve the neighbour and reports "host
// unreachable" itself.
func unusedNeighbour(t *testing.T) netip.Addr {
	t.Helper()
	// Selects the outgoing interface address without sending anything.
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		t.Skipf("no IPv4 route: %v", err)
	}
	local := netip.MustParseAddrPort(c.LocalAddr().String()).Addr()
	c.Close()
	if !local.IsPrivate() {
		t.Skipf("local address %s is not private, not probing its neighbours", local)
	}
	b := local.As4()
	b[3] = 254
	if local.As4()[3] == 254 {
		b[3] = 253
	}
	return netip.AddrFrom4(b)
}

// A destination that answers with an ICMP error is host_unreachable, which
// is a different statement from no_icmp_reply. Both socket methods must tell
// the two apart: raw sockets see the ICMP message, datagram sockets get it
// through IP_RECVERR.
func TestLiveHostUnreachable(t *testing.T) {
	dst := unusedNeighbour(t)
	env := modtest.EnvWith(netguard.Options{AllowPrivate: []netip.Prefix{netip.PrefixFrom(dst, 32)}})
	ran := false
	for _, meth := range []method{methodDatagram, methodRaw} {
		token := []byte("unreach!")
		c, err := openConn(meth, dst, netip.Addr{}, token)
		if err != nil {
			t.Logf("%s unavailable: %v", meth, err)
			continue
		}
		ran = true
		// Neighbour resolution gives up after about three seconds, so the
		// probe train has to last longer than that.
		p := params{count: 20, interval: 250 * time.Millisecond, size: 56}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		out := echo(ctx, c, p, token, func() error { return env.Guard.CheckAddr(dst) })
		cancel()
		c.Close()
		for _, rtt := range out.rtts {
			if rtt >= 0 {
				t.Skipf("%s is in use on this network", dst)
			}
		}
		if out.class != protocol.ErrHostUnreachable {
			t.Errorf("%s to %s: class = %q (%s), want host_unreachable", meth, dst, out.class, out.detail)
		}
		t.Logf("%s to %s: %d probes, class %s (%s)", meth, dst, len(out.rtts), out.class, out.detail)
	}
	if !ran {
		t.Skip("no ICMP socket method is available to this user")
	}
}
