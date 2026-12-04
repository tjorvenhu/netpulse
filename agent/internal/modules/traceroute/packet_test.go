package traceroute

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// The packets below were recorded with TestRecordPackets (linux_test.go) in a
// golang:1.27 container on kernel 6.18 (amd64). 172.17.0.2 is the container,
// 172.17.0.1 its gateway; the probes went towards 192.0.2.1 with hop limit 1
// or to the loopback address. Where a vector is not a recording, it says so.
const (
	// Raw socket, IPv4: time exceeded from the gateway about echo request
	// id=0xce64 seq=7 tag=0x391f9a5c flow=0x46d1.
	recTimeExceeded4 = "45c000501fd20000400101f6ac110001ac110002" + // IPv4 header 172.17.0.1 -> 172.17.0.2
		"0b00f4ff00000000" + // ICMP time exceeded
		"45000034aa3840000101617cac110002c0000201" + // quoted IPv4 header, hop limit 1, to 192.0.2.1
		"08006587ce64000746ca391f9a5c6e657470756c7365207472616365726f7574" // quoted echo request, complete

	// Raw socket, IPv4 loopback: the echo request id=0x2c5a seq=7
	// tag=0x6e4b68d2 flow=0x6051 as sent, and its reply.
	recEchoRequest4 = "4500003410e1400001016ae67f0000017f000001" +
		"0800ea6f2c5a0007604a6e4b68d26e657470756c7365207472616365726f7574"
	recEchoReply4 = "4500003410e2000040016be57f0000017f000001" +
		"0000f26f2c5a0007604a6e4b68d26e657470756c7365207472616365726f7574"

	// Raw socket, IPv6 loopback (no IPv6 header is delivered): echo request
	// id=0x70ee seq=7 tag=0xbe3cf4a4 flow=0xe23d with the checksum the kernel
	// filled in, and its reply.
	recEchoRequest6 = "8000cfce70ee0007e236be3cf4a46e657470756c7365207472616365726f7574"
	recEchoReply6   = "8100cece70ee0007e236be3cf4a46e657470756c7365207472616365726f7574"

	// Error queue, IP_RECVERR (level 0, type 11): time exceeded from the
	// gateway. The same bytes came from a datagram ICMP, a UDP and a TCP
	// socket.
	recErrTimeExceeded4 = "71000000020b0000000000000000000002000000ac1100010000000000000000"
	// Error queue, IP_RECVERR: port unreachable from 127.0.0.1 on a UDP socket.
	recErrPortUnreachable4 = "6f000000020303000000000000000000020000007f0000010000000000000000"
	// Error queue, IPV6_RECVERR (level 41, type 25): port unreachable from ::1
	// on a UDP socket.
	recErrPortUnreachable6 = "6f0000000301040000000000000000000a000000000000000000000000000000000000000000000100000000"

	// What the kernel returned as data with the error queue messages: the
	// quoted echo request of a datagram ICMP socket (id=0xdba9 seq=7
	// tag=0x85466489 flow=0xe7c4) and the payload of the UDP probe
	// (tag=0x723625b4 seq=7).
	recErrDataICMP = "0800a0fadba90007e7bd854664896e657470756c7365207472616365726f7574"
	recErrDataUDP  = "723625b400076e6574706c73"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestChecksum(t *testing.T) {
	// The example of RFC 1071, section 3.
	if got := checksum([]byte{0x00, 0x01, 0xf2, 0x03, 0xf4, 0xf5, 0xf6, 0xf7}); got != 0x220d {
		t.Errorf("RFC 1071 example: %#04x, want 0x220d", got)
	}
	if got := checksum([]byte{0x12, 0x34, 0x56}); got != ^uint16(0x1234+0x5600) {
		t.Errorf("odd length: %#04x", got)
	}
	// Recorded packets carry valid checksums: the sum over a header that
	// includes its checksum is zero.
	pkt := unhex(t, recTimeExceeded4)
	if got := checksum(pkt[:20]); got != 0 {
		t.Errorf("recorded IPv4 header: %#04x", got)
	}
	if got := checksum(pkt[20:]); got != 0 {
		t.Errorf("recorded ICMP time exceeded: %#04x", got)
	}
	if got := checksum(unhex(t, recEchoReply4)[20:]); got != 0 {
		t.Errorf("recorded echo reply: %#04x", got)
	}
}

func TestBuildEchoMatchesRecording(t *testing.T) {
	got := buildEcho(false, 0x2c5a, 7, 0x6051, 0x6e4b68d2)
	if want := unhex(t, recEchoRequest4)[20:]; !bytes.Equal(got, want) {
		t.Errorf("IPv4 echo\n got %x\nwant %x", got, want)
	}
	got = buildEcho(false, 0xce64, 7, 0x46d1, 0x391f9a5c)
	if want := unhex(t, recTimeExceeded4)[48:]; !bytes.Equal(got, want) {
		t.Errorf("IPv4 echo quoted by the gateway\n got %x\nwant %x", got, want)
	}
	got = buildEcho(false, 0xdba9, 7, 0xe7c4, 0x85466489)
	if want := unhex(t, recErrDataICMP); !bytes.Equal(got, want) {
		t.Errorf("IPv4 echo returned with the error queue message\n got %x\nwant %x", got, want)
	}
	// ICMPv6: the kernel fills in the checksum.
	got = buildEcho(true, 0x70ee, 7, 0xe23d, 0xbe3cf4a4)
	want := unhex(t, recEchoRequest6)
	if got[2] != 0 || got[3] != 0 {
		t.Errorf("ICMPv6 checksum set by the module: %x", got[2:4])
	}
	want[2], want[3] = 0, 0
	if !bytes.Equal(got, want) {
		t.Errorf("ICMPv6 echo\n got %x\nwant %x", got, want)
	}
}

// icmp6Checksum computes what the kernel does for ICMPv6: the checksum over
// the pseudo header and the message.
func icmp6Checksum(src, dst netip.Addr, msg []byte) uint16 {
	s, d := src.As16(), dst.As16()
	b := append([]byte{}, s[:]...)
	b = append(b, d[:]...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(msg)))
	b = append(b, 0, 0, 0, protoICMPv6)
	b = append(b, msg...)
	return checksum(b)
}

// TestParisEchoKeepsChecksum is the point of Paris traceroute for ICMP: all
// probes of a run have the same checksum, so a router that balances per flow
// sends them the same way, and they still differ in the sequence number.
func TestParisEchoKeepsChecksum(t *testing.T) {
	for _, flow := range []uint16{0x6051, 0x46d1, 0x0001, 0xfffe, 0x4e50, 0x8000} {
		for _, v6 := range []bool{false, true} {
			var first uint16
			for seq := 0; seq <= 0xffff; seq++ {
				b := buildEcho(v6, 0x2c5a, uint16(seq), flow, 0x6e4b68d2)
				if len(b) != 8+echoPayloadLen || binary.BigEndian.Uint16(b[6:]) != uint16(seq) || binary.BigEndian.Uint16(b[4:]) != 0x2c5a {
					t.Fatalf("flow %#04x seq %d: packet %x", flow, seq, b)
				}
				var sum uint16
				if v6 {
					lo := netip.IPv6Loopback()
					sum = icmp6Checksum(lo, lo, b)
				} else {
					sum = binary.BigEndian.Uint16(b[2:])
					if checksum(b) != 0 {
						t.Fatalf("flow %#04x seq %d: invalid checksum in %x", flow, seq, b)
					}
				}
				if seq == 0 {
					first = sum
				} else if sum != first {
					t.Fatalf("v6=%v flow %#04x: checksum %#04x at seq %d, %#04x at seq 0", v6, flow, sum, seq, first)
				}
			}
		}
	}
	// The kernel's ICMPv6 checksum of the recorded probe is the one computed
	// here, so the argument holds for what really went out.
	b := buildEcho(true, 0x70ee, 7, 0xe23d, 0xbe3cf4a4)
	if got := icmp6Checksum(netip.IPv6Loopback(), netip.IPv6Loopback(), b); got != 0xcfce {
		t.Errorf("ICMPv6 checksum %#04x, the kernel sent 0xcfce", got)
	}
}

// Without Paris the prober passes a different flow per probe (see
// icmpProber.Send): the checksums then differ.
func TestEchoFlowChangesChecksum(t *testing.T) {
	seen := map[uint16]int{}
	for seq := 1; seq <= protocol.TracerouteMaxTTL*protocol.TracerouteMaxProbes; seq++ {
		flow := onesAdd(0x6051, uint16(seq)*2+1)
		b := buildEcho(false, 0x2c5a, uint16(seq), flow, 0x6e4b68d2)
		if checksum(b) != 0 {
			t.Fatalf("seq %d: invalid checksum", seq)
		}
		sum := binary.BigEndian.Uint16(b[2:])
		if prev, dup := seen[sum]; dup {
			t.Fatalf("probes %d and %d share checksum %#04x", prev, seq, sum)
		}
		seen[sum] = seq
	}
}

func TestUDPPayload(t *testing.T) {
	got := buildUDPPayload(7, 0x723625b4)
	if want := unhex(t, recErrDataUDP); !bytes.Equal(got, want) || len(got) != udpPayloadLen {
		t.Errorf("payload %x, want %x", got, want)
	}
	for _, seq := range []uint16{0, 1, 119, 0xffff} {
		if s, ok := parseUDPPayload(buildUDPPayload(seq, 0xdeadbeef), 0xdeadbeef); !ok || s != seq {
			t.Errorf("seq %d: got %d ok=%v", seq, s, ok)
		}
	}
	if _, ok := parseUDPPayload(got, 0x723625b5); ok {
		t.Error("payload with another tag accepted")
	}
	if _, ok := parseUDPPayload(got[:5], 0x723625b4); ok {
		t.Error("short payload accepted")
	}
	if _, ok := parseUDPPayload(nil, 0); ok {
		t.Error("empty payload accepted")
	}
}

func TestParseICMPv4Recorded(t *testing.T) {
	pkt := unhex(t, recTimeExceeded4)
	msg, src, err := parseICMPv4(pkt, true)
	if err != nil {
		t.Fatal(err)
	}
	if src != netip.MustParseAddr("172.17.0.1") || msg.typ != icmp4TimeExceeded || msg.code != 0 {
		t.Errorf("src %v type %d code %d", src, msg.typ, msg.code)
	}
	in := msg.inner
	if in.proto != protoICMP || in.dst != netip.MustParseAddr("192.0.2.1") || in.id != 0xce64 || in.seq != 7 {
		t.Errorf("quoted packet: %+v", in)
	}
	if len(in.payload) != echoPayloadLen || binary.BigEndian.Uint32(in.payload[2:]) != 0x391f9a5c {
		t.Errorf("quoted payload %x", in.payload)
	}
	if kind, name, ok := classifyICMP(false, msg.typ, msg.code); !ok || kind != kindTimeExceeded || name != "" {
		t.Errorf("classified as %v %q %v", kind, name, ok)
	}

	// The same message without IP header, as a datagram socket would hand
	// it over.
	msg, src, err = parseICMPv4(pkt[20:], false)
	if err != nil || src.IsValid() || msg.typ != icmp4TimeExceeded || msg.inner.seq != 7 {
		t.Errorf("without IP header: %+v src %v err %v", msg, src, err)
	}

	// A router that quotes only the 8 bytes RFC 792 asks for.
	short := append([]byte{}, pkt[:20+8+20+8]...)
	msg, _, err = parseICMPv4(short, true)
	if err != nil || msg.inner.id != 0xce64 || msg.inner.seq != 7 || len(msg.inner.payload) != 0 {
		t.Errorf("minimal quote: %+v err %v", msg, err)
	}

	msg, src, err = parseICMPv4(unhex(t, recEchoReply4), true)
	if err != nil || src != netip.MustParseAddr("127.0.0.1") || msg.typ != icmp4EchoReply || msg.id != 0x2c5a || msg.seq != 7 {
		t.Errorf("echo reply: %+v src %v err %v", msg, src, err)
	}
	// On loopback a raw socket also sees the request. It is neither a reply
	// nor an error.
	msg, _, err = parseICMPv4(unhex(t, recEchoRequest4), true)
	if err != nil || msg.typ != icmp4Echo {
		t.Errorf("echo request: %+v err %v", msg, err)
	}
	if _, _, ok := classifyICMP(false, msg.typ, msg.code); ok {
		t.Error("an echo request is classified as an error")
	}
}

func TestParseICMPv4Variants(t *testing.T) {
	pkt := unhex(t, recTimeExceeded4)

	// Destination unreachable, port unreachable, about a UDP probe. Not a
	// recording: the recorded time exceeded with type, code, protocol and
	// transport header replaced.
	udp := append([]byte{}, pkt...)
	udp[20], udp[21] = icmp4Unreachable, 3
	udp[28+9] = protoUDP
	copy(udp[48:], []byte{0x9c, 0x40, 0x82, 0x9a, 0x00, 0x14, 0x00, 0x00}) // 40000 -> 33434
	copy(udp[56:], buildUDPPayload(9, 0x01020304))
	msg, _, err := parseICMPv4(udp, true)
	if err != nil || msg.typ != icmp4Unreachable || msg.code != 3 {
		t.Fatalf("%+v err %v", msg, err)
	}
	if msg.inner.proto != protoUDP || msg.inner.srcPort != 40000 || msg.inner.dstPort != 33434 {
		t.Errorf("quoted UDP header: %+v", msg.inner)
	}
	if seq, ok := parseUDPPayload(msg.inner.payload, 0x01020304); !ok || seq != 9 {
		t.Errorf("quoted UDP payload: seq %d ok=%v", seq, ok)
	}

	tcp := append([]byte{}, udp...)
	tcp[28+9] = protoTCP
	msg, _, err = parseICMPv4(tcp, true)
	if err != nil || msg.inner.proto != protoTCP || msg.inner.srcPort != 40000 || msg.inner.dstPort != 33434 {
		t.Errorf("quoted TCP header: %+v err %v", msg.inner, err)
	}

	// An error about an ICMP message that is not an echo request must not be
	// matched to a probe.
	other := append([]byte{}, pkt...)
	other[48] = icmp4EchoReply
	msg, _, err = parseICMPv4(other, true)
	if err != nil || msg.inner.proto == protoICMP {
		t.Errorf("error about an echo reply: %+v err %v", msg.inner, err)
	}

	// IP options in the outer and in the quoted header.
	opts := append([]byte{0x46}, pkt[1:20]...)
	opts = append(opts, 1, 1, 1, 1)
	opts = append(opts, pkt[20:28]...)
	opts = append(opts, 0x46)
	opts = append(opts, pkt[29:48]...)
	opts = append(opts, 1, 1, 1, 1)
	opts = append(opts, pkt[48:]...)
	msg, src, err := parseICMPv4(opts, true)
	if err != nil || src != netip.MustParseAddr("172.17.0.1") || msg.inner.id != 0xce64 || msg.inner.seq != 7 {
		t.Errorf("with IP options: %+v src %v err %v", msg, src, err)
	}

	bad := map[string][]byte{
		"empty":             nil,
		"ipv6 header":       append([]byte{0x60}, pkt[1:]...),
		"header length 16":  append([]byte{0x44}, pkt[1:]...),
		"header length 60":  append([]byte{0x4f}, pkt[1:40]...),
		"not icmp":          append(append(append([]byte{}, pkt[:9]...), protoUDP), pkt[10:]...),
		"quote not ipv4":    append(append(append([]byte{}, pkt[:28]...), 0x65), pkt[29:]...),
		"quote hdr len 16":  append(append(append([]byte{}, pkt[:28]...), 0x44), pkt[29:]...),
		"quote hdr len 60":  append(append(append([]byte{}, pkt[:28]...), 0x4f), pkt[29:]...),
		"quote without l4":  pkt[:20+8+20+7],
		"icmp header short": pkt[:20+7],
	}
	for name, b := range bad {
		if _, _, err := parseICMPv4(b, true); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseICMPv6(t *testing.T) {
	msg, err := parseICMPv6(unhex(t, recEchoReply6))
	if err != nil || msg.typ != icmp6EchoReply || msg.id != 0x70ee || msg.seq != 7 {
		t.Errorf("echo reply: %+v err %v", msg, err)
	}
	msg, err = parseICMPv6(unhex(t, recEchoRequest6))
	if err != nil || msg.typ != icmp6Echo {
		t.Errorf("echo request: %+v err %v", msg, err)
	}
	if _, _, ok := classifyICMP(true, msg.typ, msg.code); ok {
		t.Error("an echo request is classified as an error")
	}

	// Time exceeded. Not a recording (the test container has no IPv6 route):
	// built after RFC 4443 section 3.3 around the recorded echo request.
	src, dst := netip.MustParseAddr("2001:db8::2"), netip.MustParseAddr("2001:db8:ffff::1")
	s, d := src.As16(), dst.As16()
	quote := []byte{0x60, 0, 0, 0, 0, 32, protoICMPv6, 1}
	quote = append(quote, s[:]...)
	quote = append(quote, d[:]...)
	quote = append(quote, unhex(t, recEchoRequest6)...)
	pkt := append([]byte{icmp6TimeExceeded, 0, 0, 0, 0, 0, 0, 0}, quote...)
	msg, err = parseICMPv6(pkt)
	if err != nil || msg.typ != icmp6TimeExceeded {
		t.Fatalf("time exceeded: %+v err %v", msg, err)
	}
	if in := msg.inner; in.proto != protoICMPv6 || in.dst != dst || in.id != 0x70ee || in.seq != 7 || len(in.payload) != echoPayloadLen {
		t.Errorf("quoted packet: %+v", in)
	}

	udp := append([]byte{}, pkt...)
	udp[0], udp[1] = icmp6Unreachable, 4
	udp[8+6] = protoUDP
	copy(udp[48:], []byte{0x9c, 0x40, 0x82, 0x9a, 0x00, 0x14, 0x00, 0x00})
	msg, err = parseICMPv6(udp)
	if err != nil || msg.inner.proto != protoUDP || msg.inner.srcPort != 40000 || msg.inner.dstPort != 33434 {
		t.Errorf("port unreachable: %+v err %v", msg, err)
	}
	if kind, name, ok := classifyICMP(true, msg.typ, msg.code); !ok || kind != kindUnreachable || name != "port_unreachable" {
		t.Errorf("classified as %v %q %v", kind, name, ok)
	}

	for name, b := range map[string][]byte{
		"empty":            nil,
		"header short":     pkt[:7],
		"quote short":      pkt[:8+40+7],
		"quote not ipv6":   append(append(append([]byte{}, pkt[:8]...), 0x45), pkt[9:]...),
		"no quote at all":  pkt[:8],
		"quote header cut": pkt[:8+39],
	} {
		if _, err := parseICMPv6(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestParsersSurviveAnyPrefix cuts every recorded packet at every length and
// flips every byte: the parsers must return, not panic.
func TestParsersSurviveAnyPrefix(t *testing.T) {
	for _, rec := range []string{recTimeExceeded4, recEchoRequest4, recEchoReply4, recEchoRequest6, recEchoReply6,
		recErrTimeExceeded4, recErrPortUnreachable4, recErrPortUnreachable6, recErrDataICMP, recErrDataUDP} {
		pkt := unhex(t, rec)
		for n := 0; n <= len(pkt); n++ {
			b := pkt[:n]
			_, _, _ = parseICMPv4(b, true)
			_, _, _ = parseICMPv4(b, false)
			_, _ = parseICMPv6(b)
			_, _ = parseExtendedError(b)
			_, _ = parseUDPPayload(b, 0)
		}
		for i := range pkt {
			for _, v := range []byte{0x00, 0x0f, 0x45, 0x4f, 0x60, 0xff} {
				b := append([]byte{}, pkt...)
				b[i] = v
				_, _, _ = parseICMPv4(b, true)
				_, _, _ = parseICMPv4(b, false)
				_, _ = parseICMPv6(b)
				_, _ = parseExtendedError(b)
			}
		}
	}
}

func TestParseExtendedErrorRecorded(t *testing.T) {
	// struct sock_extended_err is in host byte order; the recordings are
	// from a little-endian machine.
	if binary.NativeEndian.Uint16([]byte{1, 0}) != 1 {
		t.Skip("recorded on a little-endian machine")
	}
	cases := []struct {
		name      string
		rec       string
		v6        bool
		errno     uint32
		origin    int
		typ, code int
		offender  string
		kind      replyKind
		icmpErr   string
	}{
		{"time exceeded from the gateway", recErrTimeExceeded4, false, 113, eeOriginICMP, 11, 0, "172.17.0.1", kindTimeExceeded, ""},
		{"port unreachable from 127.0.0.1", recErrPortUnreachable4, false, 111, eeOriginICMP, 3, 3, "127.0.0.1", kindUnreachable, "port_unreachable"},
		{"port unreachable from ::1", recErrPortUnreachable6, true, 111, eeOriginICMP6, 1, 4, "::1", kindUnreachable, "port_unreachable"},
	}
	for _, tc := range cases {
		ee, err := parseExtendedError(unhex(t, tc.rec))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if ee.errno != tc.errno || ee.origin != tc.origin || ee.typ != tc.typ || ee.code != tc.code || ee.offender != netip.MustParseAddr(tc.offender) {
			t.Errorf("%s: %+v", tc.name, ee)
		}
		if kind, name, ok := classifyICMP(tc.v6, ee.typ, ee.code); !ok || kind != tc.kind || name != tc.icmpErr {
			t.Errorf("%s: classified as %v %q %v", tc.name, kind, name, ok)
		}
	}

	rec := unhex(t, recErrTimeExceeded4)
	if _, err := parseExtendedError(rec[:15]); err == nil {
		t.Error("15 bytes accepted")
	}
	// Without the offender address there is nothing to record.
	for _, n := range []int{16, 17, 18, 23} {
		ee, err := parseExtendedError(rec[:n])
		if err != nil || ee.offender.IsValid() || ee.typ != 11 {
			t.Errorf("%d bytes: %+v err %v", n, ee, err)
		}
	}
	rec6 := unhex(t, recErrPortUnreachable6)
	if ee, err := parseExtendedError(rec6[:16+23]); err != nil || ee.offender.IsValid() {
		t.Errorf("cut sockaddr_in6: %+v err %v", ee, err)
	}
	unknown := append([]byte{}, rec...)
	unknown[16] = 99 // address family
	if ee, err := parseExtendedError(unknown); err != nil || ee.offender.IsValid() {
		t.Errorf("unknown address family: %+v err %v", ee, err)
	}
}

func TestClassifyICMP(t *testing.T) {
	cases := []struct {
		v6        bool
		typ, code int
		kind      replyKind
		name      string
		ok        bool
	}{
		{false, 11, 0, kindTimeExceeded, "", true},
		{false, 11, 1, kindTimeExceeded, "", true},
		{false, 3, 0, kindUnreachable, "net_unreachable", true},
		{false, 3, 1, kindUnreachable, "host_unreachable", true},
		{false, 3, 2, kindUnreachable, "protocol_unreachable", true},
		{false, 3, 3, kindUnreachable, "port_unreachable", true},
		{false, 3, 4, kindUnreachable, "frag_needed", true},
		{false, 3, 5, kindUnreachable, "source_route_failed", true},
		{false, 3, 9, kindUnreachable, "admin_prohibited", true},
		{false, 3, 10, kindUnreachable, "admin_prohibited", true},
		{false, 3, 13, kindUnreachable, "admin_prohibited", true},
		{false, 3, 7, kindUnreachable, "unreachable_code_7", true},
		{false, 0, 0, 0, "", false},
		{false, 8, 0, 0, "", false},
		{false, 5, 1, 0, "", false},  // redirect
		{false, 12, 0, 0, "", false}, // parameter problem
		{true, 3, 0, kindTimeExceeded, "", true},
		{true, 1, 0, kindUnreachable, "no_route", true},
		{true, 1, 1, kindUnreachable, "admin_prohibited", true},
		{true, 1, 2, kindUnreachable, "beyond_scope", true},
		{true, 1, 3, kindUnreachable, "host_unreachable", true},
		{true, 1, 4, kindUnreachable, "port_unreachable", true},
		{true, 1, 5, kindUnreachable, "policy_failed", true},
		{true, 1, 6, kindUnreachable, "reject_route", true},
		{true, 1, 9, kindUnreachable, "unreachable_code_9", true},
		{true, 129, 0, 0, "", false},
		{true, 2, 0, 0, "", false},   // packet too big
		{true, 135, 0, 0, "", false}, // neighbour solicitation
		// IPv4 numbers must not be read as IPv6 and the other way round.
		{true, 11, 0, 0, "", false},
		{false, 1, 4, 0, "", false},
	}
	for _, tc := range cases {
		kind, name, ok := classifyICMP(tc.v6, tc.typ, tc.code)
		if ok != tc.ok || name != tc.name || (ok && kind != tc.kind) {
			t.Errorf("v6=%v type %d code %d: %v %q %v, want %v %q %v", tc.v6, tc.typ, tc.code, kind, name, ok, tc.kind, tc.name, tc.ok)
		}
	}
}

func TestOnesAdd(t *testing.T) {
	cases := []struct{ a, b, want uint16 }{
		{1, 2, 3},
		{0xffff, 1, 1},
		{0x8000, 0x8000, 1},
		{0xfffe, 1, 0xffff},
		{0, 0, 0},
	}
	for _, tc := range cases {
		if got := onesAdd(tc.a, tc.b); got != tc.want {
			t.Errorf("%#04x + %#04x = %#04x, want %#04x", tc.a, tc.b, got, tc.want)
		}
	}
}
