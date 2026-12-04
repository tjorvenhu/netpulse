//go:build linux

package traceroute

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
)

// The probers below work on plain file descriptors instead of package net:
// they need the socket error queue (MSG_ERRQUEUE), a per-packet hop limit and
// datagram ICMP sockets, none of which package net exposes. The Guard has no
// dialer for that, so every send and every connect goes through guardedDst
// first, which asks the Guard about the destination at that moment.

// family holds the constants that differ between IPv4 and IPv6.
type family struct {
	v6         bool
	af         int
	level      int // socket option level of the IP layer
	optTTL     int
	optRecvErr int
	icmpProto  int
	ipHeader   int64
}

func familyOf(a netip.Addr) family {
	if a.Is4() {
		return family{af: unix.AF_INET, level: unix.SOL_IP, optTTL: unix.IP_TTL, optRecvErr: unix.IP_RECVERR,
			icmpProto: unix.IPPROTO_ICMP, ipHeader: 20}
	}
	return family{v6: true, af: unix.AF_INET6, level: unix.SOL_IPV6, optTTL: unix.IPV6_UNICAST_HOPS,
		optRecvErr: unix.IPV6_RECVERR, icmpProto: unix.IPPROTO_ICMPV6, ipHeader: 40}
}

func sockaddr(a netip.Addr, port int) unix.Sockaddr {
	if a.Is4() {
		return &unix.SockaddrInet4{Port: port, Addr: a.As4()}
	}
	return &unix.SockaddrInet6{Port: port, Addr: a.As16()}
}

func addrOf(sa unix.Sockaddr) netip.Addr {
	switch v := sa.(type) {
	case *unix.SockaddrInet4:
		return netip.AddrFrom4(v.Addr)
	case *unix.SockaddrInet6:
		return netip.AddrFrom16(v.Addr).Unmap()
	}
	return netip.Addr{}
}

// base is what all Linux probers share.
type base struct {
	guard *netguard.Guard
	dst   netip.Addr
	fam   family
	cfg   config
	tag   uint32
	flow  uint16

	sent, received int64
	buf, oob       []byte
}

func newBase(env *measure.Env, cfg config, dst netip.Addr) (base, error) {
	var r [6]byte
	if _, err := rand.Read(r[:]); err != nil {
		return base{}, errors.New("no random source")
	}
	flow := binary.BigEndian.Uint16(r[4:])
	if flow == 0 || flow == 0xffff {
		flow = 0x4e50 // both are zero in ones' complement arithmetic
	}
	return base{
		guard: env.Guard, dst: dst, fam: familyOf(dst), cfg: cfg,
		tag: binary.BigEndian.Uint32(r[:4]), flow: flow,
		buf: make([]byte, 1500), oob: make([]byte, 512),
	}, nil
}

// guardedDst returns the destination socket address after the Guard approved
// it. It is the only place a destination address comes from.
func (b *base) guardedDst(port int) (unix.Sockaddr, error) {
	if err := b.guard.CheckAddr(b.dst); err != nil {
		return nil, err
	}
	return sockaddr(b.dst, port), nil
}

func (b *base) Counters() (int64, int64) { return b.sent, b.received }

func (b *base) setTTL(fd, ttl int) error {
	return unix.SetsockoptInt(fd, b.fam.level, b.fam.optTTL, ttl)
}

// clearPendingError reads SO_ERROR. With IP_RECVERR an ICMP error is put on
// the error queue and also left as pending socket error; unless it is cleared
// the next send would fail with the error of the previous probe.
func clearPendingError(fd int) int {
	v, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR)
	if err != nil {
		return 0
	}
	return v
}

// waitFDs waits until one of fds is ready, the deadline passes or ctx ends.
func waitFDs(ctx context.Context, fds []unix.PollFd, deadline time.Time) bool {
	for {
		if ctx.Err() != nil {
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		// Short slices keep the call responsive to cancellation.
		ms := int(min(remaining, 100*time.Millisecond) / time.Millisecond)
		if ms == 0 {
			ms = 1
		}
		n, err := unix.Poll(fds, ms)
		if err != nil && !errors.Is(err, unix.EINTR) {
			return false
		}
		if n > 0 {
			return true
		}
	}
}

// readErrQueue takes one message from the socket error queue. data is the
// part of the original packet the kernel hands back, see the callers for what
// that is per socket type. ok is false when the queue is empty.
func (b *base) readErrQueue(fd int) (ee extendedError, data []byte, at time.Time, ok bool) {
	for range 64 {
		n, oobn, _, _, err := unix.Recvmsg(fd, b.buf, b.oob, unix.MSG_ERRQUEUE|unix.MSG_DONTWAIT)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return ee, nil, at, false
		}
		at = time.Now()
		cmsgs, err := unix.ParseSocketControlMessage(b.oob[:oobn])
		if err != nil {
			continue
		}
		for _, c := range cmsgs {
			if int(c.Header.Level) != b.fam.level || int(c.Header.Type) != b.fam.optRecvErr {
				continue
			}
			ee, err := parseExtendedError(c.Data)
			if err != nil || (ee.origin != eeOriginICMP && ee.origin != eeOriginICMP6) || !ee.offender.IsValid() {
				continue
			}
			ee.offender = ee.offender.Unmap()
			return ee, b.buf[:n], at, true
		}
	}
	return ee, nil, at, false
}

// replyFromError turns an ICMP error into a reply. A port unreachable from
// the destination itself is the regular end of a UDP or TCP trace.
func (b *base) replyFromError(ee extendedError, seq int, at time.Time, portProbe bool) (probeReply, bool) {
	kind, name, ok := classifyICMP(b.fam.v6, ee.typ, ee.code)
	if !ok {
		return probeReply{}, false
	}
	if portProbe && kind == kindUnreachable && name == "port_unreachable" && ee.offender == b.dst {
		kind, name = kindDestination, ""
	}
	b.received += b.fam.ipHeader + 8 + b.fam.ipHeader + 8
	return probeReply{seq: seq, from: ee.offender, kind: kind, icmpErr: name, at: at}, true
}

func openProber(env *measure.Env, cfg config, dst netip.Addr) (prober, error) {
	b, err := newBase(env, cfg, dst)
	if err != nil {
		return nil, err
	}
	if _, err := b.guardedDst(0); err != nil {
		return nil, err
	}
	switch cfg.method {
	case methodICMP:
		return openICMP(b)
	case methodUDP:
		return openUDP(b)
	case methodTCP:
		return openTCP(b)
	}
	return nil, &errUnsupported{"unknown method " + cfg.method}
}

// ---------------------------------------------------------------------------
// ICMP
// ---------------------------------------------------------------------------

const (
	icmpModeDatagram = "datagram"
	icmpModeRaw      = "raw"
)

type icmpProber struct {
	base
	fd  int
	raw bool
	id  uint16
}

func openICMP(b base) (prober, error) {
	var dgramErr error
	if b.cfg.icmpMode != icmpModeRaw {
		p, err := openICMPDatagram(b)
		if err == nil {
			return p, nil
		}
		if netguard.IsBlocked(err) {
			return nil, err
		}
		dgramErr = err
		if b.cfg.icmpMode == icmpModeDatagram {
			return nil, &errUnsupported{"icmp: " + dgramErr.Error()}
		}
	}
	p, err := openICMPRaw(b)
	if err == nil {
		return p, nil
	}
	if netguard.IsBlocked(err) {
		return nil, err
	}
	if dgramErr != nil {
		return nil, &errUnsupported{fmt.Sprintf("icmp: %v; %v", dgramErr, err)}
	}
	return nil, &errUnsupported{"icmp: " + err.Error()}
}

// openICMPDatagram opens an unprivileged ICMP socket. The kernel assigns the
// echo identifier (it is the socket's "port") and delivers only replies and
// errors for that identifier.
func openICMPDatagram(b base) (*icmpProber, error) {
	fd, err := unix.Socket(b.fam.af, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, b.fam.icmpProto)
	if err != nil {
		return nil, fmt.Errorf("datagram socket: %w", explainSocketError(err, false))
	}
	p := &icmpProber{base: b, fd: fd}
	fail := func(step string, err error) (*icmpProber, error) {
		unix.Close(fd)
		return nil, fmt.Errorf("datagram socket: %s: %w", step, err)
	}
	if err := unix.SetsockoptInt(fd, b.fam.level, b.fam.optRecvErr, 1); err != nil {
		return fail("enable error queue", err)
	}
	sa, err := p.guardedDst(0)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	// Connecting pins the socket to the destination: the kernel refuses to
	// send anywhere else. It also assigns the identifier.
	if err := unix.Connect(fd, sa); err != nil {
		return fail("connect", err)
	}
	local, err := unix.Getsockname(fd)
	if err != nil {
		return fail("getsockname", err)
	}
	switch v := local.(type) {
	case *unix.SockaddrInet4:
		p.id = uint16(v.Port)
	case *unix.SockaddrInet6:
		p.id = uint16(v.Port)
	}
	return p, nil
}

// openICMPRaw opens a raw ICMP socket (CAP_NET_RAW). It sees every ICMP
// packet the host receives, so replies are filtered by identifier and tag.
func openICMPRaw(b base) (*icmpProber, error) {
	fd, err := unix.Socket(b.fam.af, unix.SOCK_RAW|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, b.fam.icmpProto)
	if err != nil {
		return nil, fmt.Errorf("raw socket: %w", explainSocketError(err, true))
	}
	var r [2]byte
	if _, err := rand.Read(r[:]); err != nil {
		unix.Close(fd)
		return nil, errors.New("no random source")
	}
	return &icmpProber{base: b, fd: fd, raw: true, id: binary.BigEndian.Uint16(r[:])}, nil
}

func explainSocketError(err error, raw bool) error {
	switch {
	case raw && (errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES)):
		return errors.New("CAP_NET_RAW not granted")
	case !raw && (errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM)):
		return errors.New("not permitted by net.ipv4.ping_group_range")
	case errors.Is(err, unix.EPROTONOSUPPORT), errors.Is(err, unix.EAFNOSUPPORT):
		return errors.New("not supported by this kernel")
	}
	return err
}

func (p *icmpProber) Sequential() bool { return false }

func (p *icmpProber) Close() { unix.Close(p.fd) }

func (p *icmpProber) Send(ttl, seq int) (time.Time, error) {
	sa, err := p.guardedDst(0)
	if err != nil {
		return time.Time{}, err
	}
	if err := p.setTTL(p.fd, ttl); err != nil {
		return time.Time{}, err
	}
	flow := p.flow
	if !p.cfg.paris {
		// A different checksum per probe: per-flow balancers spread them.
		flow = onesAdd(p.flow, uint16(seq)*2+1)
	}
	pkt := buildEcho(p.fam.v6, p.id, uint16(seq), flow, p.tag)
	if !p.raw {
		sa = nil // connected
	}
	var sentAt time.Time
	for attempt := 0; ; attempt++ {
		clearPendingError(p.fd)
		sentAt = time.Now()
		err = unix.Sendto(p.fd, pkt, 0, sa)
		if err == nil {
			break
		}
		// The error of an earlier probe may surface here once.
		if attempt >= 2 || !(errors.Is(err, unix.EINTR) || errors.Is(err, unix.EHOSTUNREACH) ||
			errors.Is(err, unix.ENETUNREACH) || errors.Is(err, unix.ECONNREFUSED) || errors.Is(err, unix.EPROTO)) {
			return time.Time{}, err
		}
	}
	p.sent += p.fam.ipHeader + int64(len(pkt))
	return sentAt, nil
}

func (p *icmpProber) Recv(ctx context.Context, deadline time.Time) (probeReply, bool) {
	fds := []unix.PollFd{{Fd: int32(p.fd), Events: unix.POLLIN}}
	for {
		if !p.raw {
			if r, ok := p.readError(); ok {
				return r, true
			}
		}
		if r, ok := p.readPacket(); ok {
			return r, true
		}
		clearPendingError(p.fd)
		if !waitFDs(ctx, fds, deadline) {
			return probeReply{}, false
		}
	}
}

// readError reads the error queue of a datagram ICMP socket. The kernel
// returns the quoted echo request from its ICMP header on, so identifier and
// sequence number are at the usual offsets.
func (p *icmpProber) readError() (probeReply, bool) {
	for {
		ee, data, at, ok := p.readErrQueue(p.fd)
		if !ok {
			return probeReply{}, false
		}
		if len(data) < 8 || binary.BigEndian.Uint16(data[4:]) != p.id {
			continue
		}
		if r, ok := p.replyFromError(ee, int(binary.BigEndian.Uint16(data[6:])), at, false); ok {
			return r, true
		}
	}
}

// readPacket reads ICMP packets: echo replies on a datagram socket, echo
// replies and errors on a raw socket.
func (p *icmpProber) readPacket() (probeReply, bool) {
	for range 256 {
		n, from, err := unix.Recvfrom(p.fd, p.buf, unix.MSG_DONTWAIT)
		if err != nil {
			if errors.Is(err, unix.EAGAIN) {
				return probeReply{}, false
			}
			continue // EINTR, or a pending ICMP error that is on the error queue as well
		}
		at := time.Now()
		var (
			msg icmpMessage
			src = addrOf(from)
		)
		echoReply := icmp4EchoReply
		if p.fam.v6 {
			echoReply = icmp6EchoReply
			msg, err = parseICMPv6(p.buf[:n])
		} else {
			var hdrSrc netip.Addr
			msg, hdrSrc, err = parseICMPv4(p.buf[:n], p.raw)
			if hdrSrc.IsValid() {
				src = hdrSrc
			}
		}
		if err != nil || !src.IsValid() {
			continue
		}
		size := int64(n)
		if !p.raw || p.fam.v6 {
			size += p.fam.ipHeader
		}
		if msg.typ == echoReply {
			if msg.id != p.id || !p.tagMatches(p.buf[:n]) {
				continue
			}
			p.received += size
			return probeReply{seq: int(msg.seq), from: src, kind: kindDestination, at: at}, true
		}
		if !p.raw {
			continue
		}
		kind, name, ok := classifyICMP(p.fam.v6, msg.typ, msg.code)
		if !ok || msg.inner.id != p.id || msg.inner.dst != p.dst ||
			(msg.inner.proto != protoICMP && msg.inner.proto != protoICMPv6) {
			continue
		}
		p.received += size
		return probeReply{seq: int(msg.inner.seq), from: src, kind: kind, icmpErr: name, at: at}, true
	}
	return probeReply{}, false
}

// tagMatches checks the tag in the payload of an echo reply. b is the packet
// as read; on a raw IPv4 socket it starts with the IP header.
func (p *icmpProber) tagMatches(b []byte) bool {
	if p.raw && !p.fam.v6 {
		ihl := int(b[0]&0x0f) * 4
		if len(b) < ihl {
			return false
		}
		b = b[ihl:]
	}
	return len(b) >= 14 && binary.BigEndian.Uint32(b[10:]) == p.tag
}

// ---------------------------------------------------------------------------
// UDP
// ---------------------------------------------------------------------------

type probeSock struct {
	fd     int
	seq    int
	ttl    int
	sentAt time.Time
}

// udpProber sends UDP datagrams with a limited hop limit from connected
// sockets and reads the ICMP errors from their error queues.
//
// Paris mode uses one socket for the whole trace: source and destination port
// stay the same. The error queue does not say which probe an error is about
// (routers usually quote only the UDP header), so probing is sequential. When
// a router quotes the payload, the sequence number in it is checked.
//
// Without Paris every probe gets its own socket and thereby its own source
// port. The destination port is the same in both modes.
type udpProber struct {
	base
	shared *probeSock // Paris mode
	socks  []*probeSock
}

func openUDP(b base) (prober, error) {
	p := &udpProber{base: b}
	if b.cfg.paris {
		s, err := p.newSock()
		if err != nil {
			return nil, err
		}
		p.shared = s
	}
	return p, nil
}

func (p *udpProber) newSock() (*probeSock, error) {
	sa, err := p.guardedDst(p.cfg.port)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Socket(p.fam.af, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_UDP)
	if err != nil {
		return nil, fmt.Errorf("udp socket: %w", err)
	}
	if err := unix.SetsockoptInt(fd, p.fam.level, p.fam.optRecvErr, 1); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("udp socket: enable error queue: %w", err)
	}
	if err := unix.Connect(fd, sa); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("udp socket: connect: %w", err)
	}
	return &probeSock{fd: fd}, nil
}

func (p *udpProber) Sequential() bool { return p.cfg.paris }

func (p *udpProber) Close() {
	if p.shared != nil {
		unix.Close(p.shared.fd)
	}
	for _, s := range p.socks {
		unix.Close(s.fd)
	}
	p.socks = nil
}

func (p *udpProber) Send(ttl, seq int) (time.Time, error) {
	if _, err := p.guardedDst(p.cfg.port); err != nil {
		return time.Time{}, err
	}
	s := p.shared
	if s == nil {
		// Sockets of earlier hops are done: their replies would be late.
		p.socks = closeSocks(p.socks, func(s *probeSock) bool { return s.ttl < ttl })
		var err error
		if s, err = p.newSock(); err != nil {
			return time.Time{}, err
		}
		p.socks = append(p.socks, s)
	}
	s.seq, s.ttl = seq, ttl
	if err := p.setTTL(s.fd, ttl); err != nil {
		return time.Time{}, err
	}
	payload := buildUDPPayload(uint16(seq), p.tag)
	var sentAt time.Time
	for attempt := 0; ; attempt++ {
		clearPendingError(s.fd)
		sentAt = time.Now()
		err := unix.Sendto(s.fd, payload, 0, nil)
		if err == nil {
			break
		}
		if attempt >= 2 || !(errors.Is(err, unix.EINTR) || errors.Is(err, unix.EHOSTUNREACH) ||
			errors.Is(err, unix.ENETUNREACH) || errors.Is(err, unix.ECONNREFUSED) || errors.Is(err, unix.EPROTO)) {
			return time.Time{}, err
		}
	}
	p.sent += p.fam.ipHeader + 8 + int64(len(payload))
	return sentAt, nil
}

func closeSocks(socks []*probeSock, drop func(*probeSock) bool) []*probeSock {
	kept := socks[:0]
	for _, s := range socks {
		if drop(s) {
			unix.Close(s.fd)
			continue
		}
		kept = append(kept, s)
	}
	return kept
}

func (p *udpProber) Recv(ctx context.Context, deadline time.Time) (probeReply, bool) {
	for {
		socks := p.socks
		if p.shared != nil {
			socks = []*probeSock{p.shared}
		}
		if len(socks) == 0 {
			return probeReply{}, false
		}
		fds := make([]unix.PollFd, len(socks))
		for i, s := range socks {
			fds[i] = unix.PollFd{Fd: int32(s.fd), Events: unix.POLLIN}
			if r, ok := p.readSock(s); ok {
				if p.shared == nil {
					p.socks = closeSocks(p.socks, func(c *probeSock) bool { return c == s })
				}
				return r, true
			}
			clearPendingError(s.fd)
		}
		if !waitFDs(ctx, fds, deadline) {
			return probeReply{}, false
		}
	}
}

func (p *udpProber) readSock(s *probeSock) (probeReply, bool) {
	for {
		// For UDP the kernel returns what the router quoted beyond the UDP
		// header: usually nothing, sometimes the payload.
		ee, data, at, ok := p.readErrQueue(s.fd)
		if !ok {
			break
		}
		seq := s.seq
		if p.shared != nil {
			seq = -1
			if len(data) > 0 {
				quotedSeq, ok := parseUDPPayload(data, p.tag)
				if !ok {
					continue
				}
				seq = int(quotedSeq)
			}
		}
		if r, ok := p.replyFromError(ee, seq, at, true); ok {
			return r, true
		}
	}
	// A datagram from the destination: something listens on the port.
	n, _, err := unix.Recvfrom(s.fd, p.buf, unix.MSG_DONTWAIT)
	if err != nil {
		return probeReply{}, false
	}
	p.received += p.fam.ipHeader + 8 + int64(n)
	seq := s.seq
	if p.shared != nil {
		seq = -1
	}
	return probeReply{seq: seq, from: p.dst, kind: kindDestination, at: time.Now()}, true
}

// ---------------------------------------------------------------------------
// TCP
// ---------------------------------------------------------------------------

// tcpProber makes ordinary non-blocking connect() calls with a limited hop
// limit. No packet is crafted, so no privilege is needed. The outcome of a
// probe is the outcome of the connect:
//
//   - connected (SYN-ACK) or refused (RST): the destination answered. The
//     connection is reset at once, no data is ever sent.
//   - failed with an ICMP error: the router that sent it is on the error
//     queue (Linux 5.10 and later; older kernels fail the connect without
//     naming the router, and the hop is then recorded as silent).
//
// In Paris mode all probes use the same source port, which requires probing
// one at a time.
//
// The kernel repeats an unanswered SYN after one second. An answer to that
// repetition would look like a reply with a round trip time of a second, so a
// probe is given up after tcpProbeLife, shortly before the repetition would be
// sent. For TCP the hop timeout is therefore at most tcpProbeLife, and no
// probe ever puts more than one packet on the wire.
type tcpProber struct {
	base
	socks     []*probeSock
	localPort int
}

const (
	// tcpProbeBytes is a SYN with the usual options.
	tcpProbeBytes = 40
	// tcpProbeLife is how long a TCP probe waits for its answer.
	tcpProbeLife = 950 * time.Millisecond
)

func openTCP(b base) (prober, error) {
	p := &tcpProber{base: b}
	if b.cfg.paris {
		// Reserve a source port for the whole trace.
		fd, err := unix.Socket(b.fam.af, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, unix.IPPROTO_TCP)
		if err != nil {
			return nil, fmt.Errorf("tcp socket: %w", err)
		}
		defer unix.Close(fd)
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
		if err := unix.Bind(fd, sockaddr(anyAddr(b.fam), 0)); err != nil {
			return nil, fmt.Errorf("tcp socket: bind: %w", err)
		}
		local, err := unix.Getsockname(fd)
		if err != nil {
			return nil, fmt.Errorf("tcp socket: getsockname: %w", err)
		}
		switch v := local.(type) {
		case *unix.SockaddrInet4:
			p.localPort = v.Port
		case *unix.SockaddrInet6:
			p.localPort = v.Port
		}
	}
	return p, nil
}

func anyAddr(f family) netip.Addr {
	if f.v6 {
		return netip.IPv6Unspecified()
	}
	return netip.IPv4Unspecified()
}

func (p *tcpProber) Sequential() bool { return p.cfg.paris }

func (p *tcpProber) Close() {
	p.socks = closeSocks(p.socks, func(*probeSock) bool { return true })
}

func (p *tcpProber) Send(ttl, seq int) (time.Time, error) {
	sa, err := p.guardedDst(p.cfg.port)
	if err != nil {
		return time.Time{}, err
	}
	if p.cfg.paris {
		p.Close() // same four-tuple: the previous attempt must be gone
	} else {
		p.socks = closeSocks(p.socks, func(s *probeSock) bool { return s.ttl < ttl })
	}
	fd, err := unix.Socket(p.fam.af, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_TCP)
	if err != nil {
		return time.Time{}, fmt.Errorf("tcp socket: %w", err)
	}
	fail := func(step string, err error) (time.Time, error) {
		unix.Close(fd)
		return time.Time{}, fmt.Errorf("tcp socket: %s: %w", step, err)
	}
	// Leave with a reset: no FIN exchange, no TIME_WAIT that would block the
	// source port for the next Paris probe.
	_ = unix.SetsockoptLinger(fd, unix.SOL_SOCKET, unix.SO_LINGER, &unix.Linger{Onoff: 1, Linger: 0})
	// The socket is closed before the first SYN repetition; this is the
	// backstop should that ever be late.
	_ = unix.SetsockoptInt(fd, unix.IPPROTO_TCP, unix.TCP_SYNCNT, 1)
	if err := p.setTTL(fd, ttl); err != nil {
		return fail("set hop limit", err)
	}
	if err := unix.SetsockoptInt(fd, p.fam.level, p.fam.optRecvErr, 1); err != nil {
		return fail("enable error queue", err)
	}
	if p.cfg.paris {
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
			return fail("reuse address", err)
		}
		if err := unix.Bind(fd, sockaddr(anyAddr(p.fam), p.localPort)); err != nil {
			return fail("bind", err)
		}
	}
	sentAt := time.Now()
	err = unix.Connect(fd, sa)
	if err != nil && !errors.Is(err, unix.EINPROGRESS) && !errors.Is(err, unix.EINTR) {
		// No route, no source address: nothing left the host.
		return fail("connect", err)
	}
	p.sent += p.fam.ipHeader + tcpProbeBytes
	p.socks = append(p.socks, &probeSock{fd: fd, seq: seq, ttl: ttl, sentAt: sentAt})
	return sentAt, nil
}

func (p *tcpProber) Recv(ctx context.Context, deadline time.Time) (probeReply, bool) {
	for {
		// Give up probes whose SYN is about to be repeated.
		now := time.Now()
		p.socks = closeSocks(p.socks, func(s *probeSock) bool { return now.Sub(s.sentAt) >= tcpProbeLife })
		if len(p.socks) == 0 {
			return probeReply{}, false
		}
		wake := deadline
		fds := make([]unix.PollFd, len(p.socks))
		for i, s := range p.socks {
			fds[i] = unix.PollFd{Fd: int32(s.fd), Events: unix.POLLOUT}
			if expiry := s.sentAt.Add(tcpProbeLife); expiry.Before(wake) {
				wake = expiry
			}
		}
		if !waitFDs(ctx, fds, wake) {
			if ctx.Err() != nil || !time.Now().Before(deadline) {
				return probeReply{}, false
			}
			continue
		}
		at := time.Now()
		for i, s := range p.socks {
			if fds[i].Revents&(unix.POLLOUT|unix.POLLERR|unix.POLLHUP) == 0 {
				continue
			}
			r, ok := p.result(s, at)
			p.socks = closeSocks(p.socks, func(c *probeSock) bool { return c == s })
			if ok {
				return r, true
			}
			break // the slice changed; poll again
		}
	}
}

// result reads the outcome of a finished connect.
func (p *tcpProber) result(s *probeSock, at time.Time) (probeReply, bool) {
	soErr := unix.Errno(clearPendingError(s.fd))
	seq := s.seq
	if p.cfg.paris {
		seq = -1
	}
	if soErr == 0 {
		p.received += p.fam.ipHeader + tcpProbeBytes
		return probeReply{seq: seq, from: p.dst, kind: kindDestination, at: at}, true
	}
	if ee, _, _, ok := p.readErrQueue(s.fd); ok {
		return p.replyFromError(ee, seq, at, true)
	}
	if soErr == unix.ECONNREFUSED {
		// No ICMP error behind it: a RST from the destination.
		p.received += p.fam.ipHeader + 20
		return probeReply{seq: seq, from: p.dst, kind: kindDestination, at: at}, true
	}
	return probeReply{}, false
}

// ---------------------------------------------------------------------------
// Capabilities
// ---------------------------------------------------------------------------

func capabilities() Caps {
	caps := Caps{Missing: map[string]string{}}

	try := func(typ, proto4, proto6 int) error {
		fd, err := unix.Socket(unix.AF_INET, typ|unix.SOCK_CLOEXEC, proto4)
		if err != nil {
			var err6 error
			fd, err6 = unix.Socket(unix.AF_INET6, typ|unix.SOCK_CLOEXEC, proto6)
			if err6 != nil {
				return err
			}
		}
		unix.Close(fd)
		return nil
	}
	dgramErr := try(unix.SOCK_DGRAM, unix.IPPROTO_ICMP, unix.IPPROTO_ICMPV6)
	rawErr := try(unix.SOCK_RAW, unix.IPPROTO_ICMP, unix.IPPROTO_ICMPV6)
	if dgramErr != nil {
		caps.Missing["icmp_datagram"] = explainSocketError(dgramErr, false).Error()
	}
	if rawErr != nil {
		caps.Missing["icmp_raw"] = explainSocketError(rawErr, true).Error()
	}
	switch {
	case dgramErr == nil:
		caps.ICMP, caps.ICMPMode = true, icmpModeDatagram
	case rawErr == nil:
		caps.ICMP, caps.ICMPMode = true, icmpModeRaw
	default:
		caps.Missing[methodICMP] = fmt.Sprintf("datagram socket: %s; raw socket: %s",
			caps.Missing["icmp_datagram"], caps.Missing["icmp_raw"])
	}

	// UDP and TCP need the error queue on ordinary sockets.
	recvErr := func(typ, proto int) error {
		fd, err := unix.Socket(unix.AF_INET, typ|unix.SOCK_CLOEXEC, proto)
		level, opt := unix.SOL_IP, unix.IP_RECVERR
		if err != nil {
			fd, err = unix.Socket(unix.AF_INET6, typ|unix.SOCK_CLOEXEC, proto)
			level, opt = unix.SOL_IPV6, unix.IPV6_RECVERR
		}
		if err != nil {
			return err
		}
		defer unix.Close(fd)
		return unix.SetsockoptInt(fd, level, opt, 1)
	}
	if err := recvErr(unix.SOCK_DGRAM, unix.IPPROTO_UDP); err != nil {
		caps.Missing[methodUDP] = "socket error queue not usable: " + err.Error()
	} else {
		caps.UDP = true
	}
	if err := recvErr(unix.SOCK_STREAM, unix.IPPROTO_TCP); err != nil {
		caps.Missing[methodTCP] = "socket error queue not usable: " + err.Error()
	} else {
		caps.TCP = true
	}
	return caps
}
