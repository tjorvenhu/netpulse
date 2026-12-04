package modutil

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
)

// UDPConn is a UDP socket connected to exactly one Guard-approved address.
// The Guard validates the address in the dialer's Control hook, and because
// the socket is connected the kernel refuses to send anywhere else and drops
// datagrams from any other source.
type UDPConn struct {
	conn     *net.UDPConn
	remote   netip.AddrPort
	overhead int64 // IP + UDP header bytes per datagram

	sentBytes, recvBytes atomic.Int64
	sentPkts, recvPkts   atomic.Int64

	refused   atomic.Bool
	onRefused atomic.Pointer[func()]
}

// DialUDP opens a UDP socket connected to ap after the Guard approved it.
func DialUDP(ctx context.Context, g *netguard.Guard, ap netip.AddrPort) (*UDPConn, error) {
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	if err := g.CheckAddr(ap.Addr()); err != nil {
		return nil, err
	}
	network, overhead := "udp4", int64(28)
	if ap.Addr().Is6() {
		network, overhead = "udp6", 48
	}
	c, err := g.Dialer(0).DialContext(ctx, network, ap.String())
	if err != nil {
		return nil, err
	}
	uc, ok := c.(*net.UDPConn)
	if !ok {
		c.Close()
		return nil, errors.New("modutil: dialer did not return a UDP socket")
	}
	return &UDPConn{conn: uc, remote: ap, overhead: overhead}, nil
}

// Remote returns the address the socket is connected to.
func (u *UDPConn) Remote() netip.AddrPort { return u.remote }

// Write sends one datagram to the connected address.
func (u *UDPConn) Write(b []byte) (int, error) {
	n, err := u.conn.Write(b)
	if err == nil {
		u.sentBytes.Add(int64(n))
		u.sentPkts.Add(1)
	}
	return n, err
}

// Read receives one datagram from the connected address.
func (u *UDPConn) Read(b []byte) (int, error) {
	n, err := u.conn.Read(b)
	if err == nil {
		u.recvBytes.Add(int64(n))
		u.recvPkts.Add(1)
	}
	return n, err
}

// SetDeadline sets the read and write deadline.
func (u *UDPConn) SetDeadline(t time.Time) error { return u.conn.SetDeadline(t) }

// SetReadDeadline sets the read deadline.
func (u *UDPConn) SetReadDeadline(t time.Time) error { return u.conn.SetReadDeadline(t) }

// Close closes the socket.
func (u *UDPConn) Close() error { return u.conn.Close() }

// BytesSent estimates the bytes sent on the wire, IP and UDP headers included.
func (u *UDPConn) BytesSent() int64 { return u.sentBytes.Load() + u.sentPkts.Load()*u.overhead }

// BytesReceived estimates the bytes received, IP and UDP headers included.
func (u *UDPConn) BytesReceived() int64 {
	return u.recvBytes.Load() + u.recvPkts.Load()*u.overhead
}

// PacketsSent returns the number of datagrams sent.
func (u *UDPConn) PacketsSent() int64 { return u.sentPkts.Load() }

// Refused reports whether an ICMP port unreachable was seen on the socket.
func (u *UDPConn) Refused() bool { return u.refused.Load() }

// OnRefused registers f to run when an ICMP port unreachable is seen while
// the socket is used through PacketConn.
func (u *UDPConn) OnRefused(f func()) { u.onRefused.Store(&f) }

// PacketConn adapts the socket for libraries that want a net.PacketConn
// (quic-go). WriteTo refuses every address but the connected one.
func (u *UDPConn) PacketConn() net.PacketConn { return &pinnedPacketConn{u: u} }

type pinnedPacketConn struct{ u *UDPConn }

func (p *pinnedPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for refusals := 0; ; refusals++ {
		n, err := p.u.Read(b)
		if err != nil && IsRefused(err) && refusals < 16 {
			// quic-go would tear the transport down with an opaque error.
			// Remember the refusal and let the dial be cancelled instead.
			p.u.refused.Store(true)
			if f := p.u.onRefused.Load(); f != nil {
				(*f)()
			}
			continue
		}
		return n, net.UDPAddrFromAddrPort(p.u.remote), err
	}
}

func (p *pinnedPacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	ua, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, &netguard.BlockedError{Addr: addr.String(), Reason: netguard.ReasonInvalid}
	}
	ap := ua.AddrPort()
	if netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()) != p.u.remote {
		return 0, &netguard.BlockedError{Addr: addr.String(), Reason: netguard.ReasonInvalid}
	}
	return p.u.Write(b)
}

func (p *pinnedPacketConn) Close() error                       { return p.u.Close() }
func (p *pinnedPacketConn) LocalAddr() net.Addr                { return p.u.conn.LocalAddr() }
func (p *pinnedPacketConn) SetDeadline(t time.Time) error      { return p.u.conn.SetDeadline(t) }
func (p *pinnedPacketConn) SetReadDeadline(t time.Time) error  { return p.u.conn.SetReadDeadline(t) }
func (p *pinnedPacketConn) SetWriteDeadline(t time.Time) error { return p.u.conn.SetWriteDeadline(t) }

// SetReadBuffer and SetWriteBuffer exist so quic-go does not log a warning
// about a socket it cannot size. A measurement moves a few kilobytes; the
// result of the request does not matter.
func (p *pinnedPacketConn) SetReadBuffer(n int) error {
	_ = p.u.conn.SetReadBuffer(n)
	return nil
}

func (p *pinnedPacketConn) SetWriteBuffer(n int) error {
	_ = p.u.conn.SetWriteBuffer(n)
	return nil
}

// CountingConn counts the bytes moved over a stream connection.
type CountingConn struct {
	net.Conn
	sent, recv atomic.Int64
}

// DialTCP connects to ap through the Guard and returns a counting connection.
func DialTCP(ctx context.Context, g *netguard.Guard, ap netip.AddrPort) (*CountingConn, error) {
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	if err := g.CheckAddr(ap.Addr()); err != nil {
		return nil, err
	}
	network := "tcp4"
	if ap.Addr().Is6() {
		network = "tcp6"
	}
	c, err := g.Dialer(0).DialContext(ctx, network, ap.String())
	if err != nil {
		return nil, err
	}
	return &CountingConn{Conn: c}, nil
}

func (c *CountingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.recv.Add(int64(n))
	return n, err
}

func (c *CountingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.sent.Add(int64(n))
	return n, err
}

// BytesSent returns the payload bytes written to the connection.
func (c *CountingConn) BytesSent() int64 { return c.sent.Load() }

// BytesReceived returns the payload bytes read from the connection.
func (c *CountingConn) BytesReceived() int64 { return c.recv.Load() }
