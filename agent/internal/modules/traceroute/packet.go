package traceroute

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
)

// ICMP message types used by traceroute.
const (
	icmp4EchoReply    = 0
	icmp4Unreachable  = 3
	icmp4Echo         = 8
	icmp4TimeExceeded = 11

	icmp6Unreachable  = 1
	icmp6TimeExceeded = 3
	icmp6Echo         = 128
	icmp6EchoReply    = 129

	protoICMP   = 1
	protoTCP    = 6
	protoUDP    = 17
	protoICMPv6 = 58

	// echoPayloadLen is the payload of an echo probe: two bytes that keep the
	// checksum constant, a four-byte tag and padding.
	echoPayloadLen = 24
	// udpPayloadLen is the payload of a UDP probe: tag and sequence number.
	udpPayloadLen = 12
)

// replyKind says what a reply means for the trace.
type replyKind int

const (
	// kindTimeExceeded is the normal answer of a router on the path.
	kindTimeExceeded replyKind = iota
	// kindDestination is an answer that proves the probe arrived: an echo
	// reply, a port unreachable from the target itself, a SYN-ACK or a RST.
	kindDestination
	// kindUnreachable is an ICMP destination unreachable. It ends the path.
	kindUnreachable
)

// onesAdd adds two 16-bit words in ones' complement arithmetic.
func onesAdd(a, b uint16) uint16 {
	s := uint32(a) + uint32(b)
	return uint16(s&0xffff + s>>16)
}

// checksum is the Internet checksum (RFC 1071) of b.
func checksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// buildEcho returns an ICMP or ICMPv6 echo request.
//
// The first payload word is chosen so that the sequence number and that word
// always add up to flow. Routers that balance ICMP per flow hash the first
// four bytes of the ICMP header, which include the checksum. Keeping
// "seq + word" constant keeps the checksum constant while the sequence number
// still tells the probes apart: that is the Paris traceroute technique. To
// probe different paths on purpose, pass a different flow per probe.
//
// For IPv4 the checksum is filled in. For ICMPv6 the kernel computes it,
// because it covers a pseudo header; the constant sum works there as well.
func buildEcho(v6 bool, id, seq, flow uint16, tag uint32) []byte {
	b := make([]byte, 8+echoPayloadLen)
	b[0] = icmp4Echo
	if v6 {
		b[0] = icmp6Echo
	}
	binary.BigEndian.PutUint16(b[4:], id)
	binary.BigEndian.PutUint16(b[6:], seq)
	binary.BigEndian.PutUint16(b[8:], onesAdd(flow, ^seq)) // flow - seq
	binary.BigEndian.PutUint32(b[10:], tag)
	copy(b[14:], "netpulse traceroute")
	if !v6 {
		binary.BigEndian.PutUint16(b[2:], checksum(b))
	}
	return b
}

// buildUDPPayload returns the payload of a UDP probe. Tag and sequence number
// let a quoted payload be matched to its probe when a router returns that
// much of the packet.
func buildUDPPayload(seq uint16, tag uint32) []byte {
	b := make([]byte, udpPayloadLen)
	binary.BigEndian.PutUint32(b[0:], tag)
	binary.BigEndian.PutUint16(b[4:], seq)
	copy(b[6:], "netpls")
	return b
}

// parseUDPPayload extracts the sequence number from a quoted probe payload.
// ok is false when the payload is too short or carries another tag.
func parseUDPPayload(b []byte, tag uint32) (seq uint16, ok bool) {
	if len(b) < 6 || binary.BigEndian.Uint32(b) != tag {
		return 0, false
	}
	return binary.BigEndian.Uint16(b[4:]), true
}

// quoted describes the start of the packet an ICMP error refers to.
type quoted struct {
	proto int
	dst   netip.Addr
	// ICMP echo: identifier and sequence number.
	id, seq uint16
	// UDP and TCP: ports.
	srcPort, dstPort uint16
	// payload is what the router returned beyond the transport header.
	payload []byte
}

// icmpMessage is a decoded ICMP or ICMPv6 message as far as traceroute needs
// it.
type icmpMessage struct {
	typ, code int
	// Echo reply.
	id, seq uint16
	// Errors: the packet that caused the error.
	inner quoted
}

var errShortPacket = errors.New("packet too short")

// parseICMPv4 decodes an ICMP message. With ipHeader set, b starts with the
// IPv4 header, as a raw socket delivers it; src is then taken from it.
func parseICMPv4(b []byte, ipHeader bool) (msg icmpMessage, src netip.Addr, err error) {
	if ipHeader {
		if len(b) < 20 || b[0]>>4 != 4 {
			return msg, src, errShortPacket
		}
		ihl := int(b[0]&0x0f) * 4
		if ihl < 20 || len(b) < ihl || b[9] != protoICMP {
			return msg, src, errShortPacket
		}
		src = netip.AddrFrom4([4]byte(b[12:16]))
		b = b[ihl:]
	}
	if len(b) < 8 {
		return msg, src, errShortPacket
	}
	msg.typ, msg.code = int(b[0]), int(b[1])
	switch msg.typ {
	case icmp4EchoReply:
		msg.id = binary.BigEndian.Uint16(b[4:])
		msg.seq = binary.BigEndian.Uint16(b[6:])
	case icmp4TimeExceeded, icmp4Unreachable:
		in := b[8:]
		if len(in) < 20 || in[0]>>4 != 4 {
			return msg, src, errShortPacket
		}
		ihl := int(in[0]&0x0f) * 4
		if ihl < 20 || len(in) < ihl+8 {
			return msg, src, errShortPacket
		}
		msg.inner.proto = int(in[9])
		msg.inner.dst = netip.AddrFrom4([4]byte(in[16:20]))
		parseQuotedTransport(&msg.inner, in[ihl:], icmp4Echo)
	}
	return msg, src, nil
}

// parseICMPv6 decodes an ICMPv6 message. A raw ICMPv6 socket never delivers
// the IPv6 header, so b starts at the ICMPv6 header.
func parseICMPv6(b []byte) (msg icmpMessage, err error) {
	if len(b) < 8 {
		return msg, errShortPacket
	}
	msg.typ, msg.code = int(b[0]), int(b[1])
	switch msg.typ {
	case icmp6EchoReply:
		msg.id = binary.BigEndian.Uint16(b[4:])
		msg.seq = binary.BigEndian.Uint16(b[6:])
	case icmp6TimeExceeded, icmp6Unreachable:
		in := b[8:]
		if len(in) < 40+8 || in[0]>>4 != 6 {
			return msg, errShortPacket
		}
		msg.inner.proto = int(in[6])
		msg.inner.dst = netip.AddrFrom16([16]byte(in[24:40]))
		parseQuotedTransport(&msg.inner, in[40:], icmp6Echo)
	}
	return msg, nil
}

// parseQuotedTransport reads the first eight bytes of the quoted transport
// header. t has at least eight bytes.
func parseQuotedTransport(q *quoted, t []byte, echoType byte) {
	switch q.proto {
	case protoICMP, protoICMPv6:
		if t[0] != echoType {
			q.proto = -1 // an error about something that is not an echo request
			return
		}
		q.id = binary.BigEndian.Uint16(t[4:])
		q.seq = binary.BigEndian.Uint16(t[6:])
		q.payload = t[8:]
	case protoUDP:
		q.srcPort = binary.BigEndian.Uint16(t[0:])
		q.dstPort = binary.BigEndian.Uint16(t[2:])
		q.payload = t[8:]
	case protoTCP:
		q.srcPort = binary.BigEndian.Uint16(t[0:])
		q.dstPort = binary.BigEndian.Uint16(t[2:])
	}
}

// extendedError is Linux' struct sock_extended_err with the address of the
// node that sent the ICMP error (SO_EE_OFFENDER).
type extendedError struct {
	errno    uint32
	origin   int
	typ      int
	code     int
	info     uint32
	offender netip.Addr // invalid if the kernel reported none
}

// Origins of a sock_extended_err (linux/errqueue.h).
const (
	eeOriginLocal = 1
	eeOriginICMP  = 2
	eeOriginICMP6 = 3
)

const (
	afInet  = 2
	afInet6 = 10
)

// parseExtendedError decodes the data of an IP_RECVERR or IPV6_RECVERR
// control message: struct sock_extended_err (16 bytes) followed by a
// sockaddr_in or sockaddr_in6. The integers are in host byte order, the
// address is in network byte order.
func parseExtendedError(b []byte) (extendedError, error) {
	if len(b) < 16 {
		return extendedError{}, errShortPacket
	}
	e := extendedError{
		errno:  binary.NativeEndian.Uint32(b[0:]),
		origin: int(b[4]),
		typ:    int(b[5]),
		code:   int(b[6]),
		info:   binary.NativeEndian.Uint32(b[8:]),
	}
	sa := b[16:]
	if len(sa) < 2 {
		return e, nil
	}
	switch binary.NativeEndian.Uint16(sa) {
	case afInet:
		if len(sa) >= 8 {
			e.offender = netip.AddrFrom4([4]byte(sa[4:8]))
		}
	case afInet6:
		if len(sa) >= 24 {
			e.offender = netip.AddrFrom16([16]byte(sa[8:24]))
		}
	}
	return e, nil
}

// classifyICMP maps an ICMP error to its meaning for the trace and to the
// name reported in TracerouteHop.ICMPErr. ok is false for messages that are
// not errors about a probe.
func classifyICMP(v6 bool, typ, code int) (kind replyKind, name string, ok bool) {
	if v6 {
		switch typ {
		case icmp6TimeExceeded:
			return kindTimeExceeded, "", true
		case icmp6Unreachable:
			switch code {
			case 0:
				return kindUnreachable, "no_route", true
			case 1:
				return kindUnreachable, "admin_prohibited", true
			case 2:
				return kindUnreachable, "beyond_scope", true
			case 3:
				return kindUnreachable, "host_unreachable", true
			case 4:
				return kindUnreachable, "port_unreachable", true
			case 5:
				return kindUnreachable, "policy_failed", true
			case 6:
				return kindUnreachable, "reject_route", true
			}
			return kindUnreachable, fmt.Sprintf("unreachable_code_%d", code), true
		}
		return 0, "", false
	}
	switch typ {
	case icmp4TimeExceeded:
		return kindTimeExceeded, "", true
	case icmp4Unreachable:
		switch code {
		case 0:
			return kindUnreachable, "net_unreachable", true
		case 1:
			return kindUnreachable, "host_unreachable", true
		case 2:
			return kindUnreachable, "protocol_unreachable", true
		case 3:
			return kindUnreachable, "port_unreachable", true
		case 4:
			return kindUnreachable, "frag_needed", true
		case 5:
			return kindUnreachable, "source_route_failed", true
		case 9, 10, 13:
			return kindUnreachable, "admin_prohibited", true
		}
		return kindUnreachable, fmt.Sprintf("unreachable_code_%d", code), true
	}
	return 0, "", false
}
