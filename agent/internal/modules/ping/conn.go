package ping

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"runtime"
	"sync/atomic"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/protocol"
)

// method is the kind of socket a run uses. The values are the wire names in
// protocol.PingResult.Method.
type method string

const (
	methodDatagram method = "icmp_datagram" // unprivileged SOCK_DGRAM ICMP socket
	methodRaw      method = "icmp_raw"      // raw socket, needs CAP_NET_RAW or administrator rights
	methodHelper   method = "icmp_iphlpapi" // IP helper API of Windows, unprivileged
)

type eventKind int

const (
	evReply eventKind = iota
	evUnreachable
)

// event is something the network said about one of our probes.
type event struct {
	kind eventKind
	// seq is the probe the event belongs to, or -1 when an ICMP error could
	// not be attributed (datagram sockets report errors without the probe).
	seq int
	at  time.Time
	ttl int
	// rtt is the round trip time when the connection measured it itself,
	// more precisely than at minus the send time allows. Zero otherwise.
	rtt    time.Duration
	class  protocol.ErrorClass
	detail string
}

var errRecvTimeout = errors.New("ping: receive deadline reached")

// echoConn is the socket abstraction the measurement loop runs on. Tests
// replace it with a scripted implementation.
type echoConn interface {
	Send(seq int, payload []byte) error
	// Recv returns the next event that belongs to this run, or
	// errRecvTimeout once the deadline has passed.
	Recv(deadline time.Time) (event, error)
	// Wake makes a blocked or upcoming Recv return errRecvTimeout. It is the
	// only method that may be called from another goroutine.
	Wake()
	Method() method
	Close() error
}

const (
	protoICMPv4 = 1
	protoICMPv6 = 58
	tokenLen    = 8
)

// icmpConn implements echoConn on a raw or datagram ICMP socket.
type icmpConn struct {
	pc      net.PacketConn
	p4      *ipv4.PacketConn
	p6      *ipv6.PacketConn
	cm      bool // control messages (TTL, hop limit) are delivered
	method  method
	dst     netip.Addr
	dstAddr net.Addr
	id      int
	token   []byte
	buf     []byte
	woken   atomic.Bool
}

// openEcho opens a connection of the given method for the family of dst.
func openEcho(m method, dst, local netip.Addr, token []byte) (echoConn, error) {
	if m == methodHelper {
		return openHelper(dst, token)
	}
	c, err := openConn(m, dst, local, token)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// openConn opens a socket of the given method for the family of dst. local
// is the source address the route to dst uses; it is only needed where a raw
// socket must be bound to a concrete address to receive anything (Windows).
func openConn(m method, dst, local netip.Addr, token []byte) (*icmpConn, error) {
	c := &icmpConn{method: m, dst: dst, token: token, buf: make([]byte, 1500+tokenLen)}
	var idb [2]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return nil, err
	}
	c.id = int(binary.BigEndian.Uint16(idb[:]))
	v6 := dst.Is6()
	switch m {
	case methodRaw:
		network, addr := "ip4:icmp", "0.0.0.0"
		if v6 {
			network, addr = "ip6:ipv6-icmp", "::"
		}
		if runtime.GOOS == "windows" && local.IsValid() {
			addr = local.String()
		}
		pc, err := icmp.ListenPacket(network, addr)
		if err != nil {
			return nil, err
		}
		c.pc, c.p4, c.p6 = pc, pc.IPv4PacketConn(), pc.IPv6PacketConn()
		c.dstAddr = &net.IPAddr{IP: dst.AsSlice()}
	case methodDatagram:
		pc, p4, p6, err := openDatagram(v6)
		if err != nil {
			return nil, err
		}
		c.pc, c.p4, c.p6 = pc, p4, p6
		c.dstAddr = &net.UDPAddr{IP: dst.AsSlice()}
	default:
		return nil, errors.New("ping: unknown method")
	}
	// The TTL of replies and kernel-side filtering are optional: not every
	// platform supports them, and the loop works without.
	if c.p4 != nil {
		c.cm = c.p4.SetControlMessage(ipv4.FlagTTL, true) == nil
		if m == methodRaw {
			var f ipv4.ICMPFilter
			f.SetAll(true)
			f.Accept(ipv4.ICMPTypeEchoReply)
			f.Accept(ipv4.ICMPTypeDestinationUnreachable)
			f.Accept(ipv4.ICMPTypeTimeExceeded)
			_ = c.p4.SetICMPFilter(&f)
		}
	}
	if c.p6 != nil {
		c.cm = c.p6.SetControlMessage(ipv6.FlagHopLimit, true) == nil
		if m == methodRaw {
			var f ipv6.ICMPFilter
			f.SetAll(true)
			f.Accept(ipv6.ICMPTypeEchoReply)
			f.Accept(ipv6.ICMPTypeDestinationUnreachable)
			f.Accept(ipv6.ICMPTypeTimeExceeded)
			_ = c.p6.SetICMPFilter(&f)
		}
	}
	return c, nil
}

func (c *icmpConn) Method() method { return c.method }
func (c *icmpConn) Close() error   { return c.pc.Close() }

func (c *icmpConn) Wake() {
	c.woken.Store(true)
	_ = c.pc.SetReadDeadline(time.Unix(1, 0))
}

func (c *icmpConn) Send(seq int, payload []byte) error {
	var typ icmp.Type = ipv4.ICMPTypeEcho
	if c.dst.Is6() {
		typ = ipv6.ICMPTypeEchoRequest
	}
	// The kernel computes the ICMPv6 checksum, and on Linux datagram sockets
	// it also replaces the identifier with the socket's own.
	msg := icmp.Message{Type: typ, Code: 0, Body: &icmp.Echo{ID: c.id, Seq: seq, Data: payload}}
	b, err := msg.Marshal(nil)
	if err != nil {
		return err
	}
	_, err = c.pc.WriteTo(b, c.dstAddr)
	return err
}

func (c *icmpConn) Recv(deadline time.Time) (event, error) {
	for {
		if err := c.pc.SetReadDeadline(deadline); err != nil {
			return event{}, err
		}
		// Checked after the deadline is set: a Wake that comes later moves
		// the deadline itself, one that came earlier is seen here.
		if c.woken.Load() {
			return event{}, errRecvTimeout
		}
		var (
			n   int
			ttl int
			src net.Addr
			err error
		)
		switch {
		case c.p4 != nil && c.cm:
			var cm *ipv4.ControlMessage
			n, cm, src, err = c.p4.ReadFrom(c.buf)
			if cm != nil {
				ttl = cm.TTL
			}
		case c.p6 != nil && c.cm:
			var cm *ipv6.ControlMessage
			n, cm, src, err = c.p6.ReadFrom(c.buf)
			if cm != nil {
				ttl = cm.HopLimit
			}
		default:
			n, src, err = c.pc.ReadFrom(c.buf)
		}
		at := time.Now()
		if err != nil {
			if measure.IsTimeout(err) {
				return event{}, errRecvTimeout
			}
			// A datagram socket reports an ICMP error as the errno of the
			// next socket call, without saying which probe it was for.
			if class, ok := unreachableErrno(err); ok {
				return event{kind: evUnreachable, seq: -1, at: at, class: class, detail: "ICMP error received"}, nil
			}
			return event{}, err
		}
		if ev, ok := c.parse(c.buf[:n], src, ttl, at); ok {
			return ev, nil
		}
	}
}

// unreachableErrno recognizes the socket errors an ICMP destination
// unreachable message turns into.
func unreachableErrno(err error) (protocol.ErrorClass, bool) {
	switch c := measure.ClassifyNetError(err); c {
	case protocol.ErrNetUnreachable, protocol.ErrHostUnreachable:
		return c, true
	case protocol.ErrConnRefused: // protocol or port unreachable
		return protocol.ErrHostUnreachable, true
	}
	return protocol.ErrNone, false
}

func addrOf(a net.Addr) netip.Addr {
	switch v := a.(type) {
	case *net.IPAddr:
		ip, _ := netip.AddrFromSlice(v.IP)
		return ip.Unmap()
	case *net.UDPAddr:
		ip, _ := netip.AddrFromSlice(v.IP)
		return ip.Unmap()
	}
	return netip.Addr{}
}

// parse decides whether a received ICMP message belongs to this run. Raw
// sockets see every ICMP packet of the host, so the identifier, the source
// and a random token in the payload must all match.
func (c *icmpConn) parse(b []byte, src net.Addr, ttl int, at time.Time) (event, bool) {
	proto := protoICMPv4
	if c.dst.Is6() {
		proto = protoICMPv6
	}
	m, err := icmp.ParseMessage(proto, b)
	if err != nil {
		return event{}, false
	}
	switch body := m.Body.(type) {
	case *icmp.Echo:
		if m.Type != ipv4.ICMPTypeEchoReply && m.Type != ipv6.ICMPTypeEchoReply {
			return event{}, false
		}
		if c.method == methodRaw && body.ID != c.id {
			return event{}, false
		}
		if from := addrOf(src); from.IsValid() && from.WithZone("") != c.dst {
			return event{}, false
		}
		if len(body.Data) < tokenLen || !bytes.Equal(body.Data[:tokenLen], c.token) {
			return event{}, false
		}
		return event{kind: evReply, seq: body.Seq, at: at, ttl: ttl}, true
	case *icmp.DstUnreach:
		seq, ok := c.matchQuoted(body.Data)
		if !ok {
			return event{}, false
		}
		class, detail := unreachableCode(c.dst.Is6(), m.Code)
		return event{kind: evUnreachable, seq: seq, at: at, class: class, detail: detail}, true
	case *icmp.TimeExceeded:
		seq, ok := c.matchQuoted(body.Data)
		if !ok {
			return event{}, false
		}
		return event{kind: evUnreachable, seq: seq, at: at, class: protocol.ErrNetUnreachable, detail: "time exceeded in transit"}, true
	}
	return event{}, false
}

// matchQuoted checks the packet an ICMP error quotes: it must be an echo
// request of this run to this destination. It returns the probe's sequence
// number.
func (c *icmpConn) matchQuoted(data []byte) (int, bool) {
	var inner []byte
	if c.dst.Is6() {
		if len(data) < 48 || data[6] != protoICMPv6 {
			return 0, false
		}
		if d, ok := netip.AddrFromSlice(data[24:40]); !ok || d != c.dst {
			return 0, false
		}
		inner = data[40:]
		if inner[0] != byte(ipv6.ICMPTypeEchoRequest) {
			return 0, false
		}
	} else {
		if len(data) < 20 {
			return 0, false
		}
		ihl := int(data[0]&0x0f) * 4
		if ihl < 20 || len(data) < ihl+8 || data[9] != protoICMPv4 {
			return 0, false
		}
		if d, ok := netip.AddrFromSlice(data[16:20]); !ok || d != c.dst {
			return 0, false
		}
		inner = data[ihl:]
		if inner[0] != byte(ipv4.ICMPTypeEcho) {
			return 0, false
		}
	}
	id := int(binary.BigEndian.Uint16(inner[4:6]))
	if c.method == methodRaw && id != c.id {
		return 0, false
	}
	return int(binary.BigEndian.Uint16(inner[6:8])), true
}

// unreachableCode maps the code of a destination unreachable message.
func unreachableCode(v6 bool, code int) (protocol.ErrorClass, string) {
	if v6 {
		switch code {
		case 0:
			return protocol.ErrNetUnreachable, "no route to destination"
		case 1:
			return protocol.ErrHostUnreachable, "administratively prohibited"
		case 3:
			return protocol.ErrHostUnreachable, "address unreachable"
		case 4:
			return protocol.ErrHostUnreachable, "port unreachable"
		}
		return protocol.ErrHostUnreachable, "destination unreachable"
	}
	switch code {
	case 0, 6, 9, 11:
		detail := "network unreachable"
		if code == 9 {
			detail = "network administratively prohibited"
		}
		return protocol.ErrNetUnreachable, detail
	case 1, 7, 12:
		return protocol.ErrHostUnreachable, "host unreachable"
	case 2:
		return protocol.ErrHostUnreachable, "protocol unreachable"
	case 3:
		return protocol.ErrHostUnreachable, "port unreachable"
	case 10, 13:
		return protocol.ErrHostUnreachable, "administratively prohibited"
	}
	return protocol.ErrHostUnreachable, "destination unreachable"
}
