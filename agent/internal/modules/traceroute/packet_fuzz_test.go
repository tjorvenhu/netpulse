package traceroute

import (
	"encoding/hex"
	"testing"
)

// Fuzz tests of the packet parsers. Every byte they read comes from the
// network or from the kernel's error queue about a packet from the network.
// go test runs the seeds only; .github/workflows/fuzz.yml runs the fuzzers on
// a schedule.

func fuzzSeeds(f *testing.F) {
	for _, rec := range []string{recTimeExceeded4, recEchoRequest4, recEchoReply4, recEchoRequest6, recEchoReply6,
		recErrTimeExceeded4, recErrPortUnreachable4, recErrPortUnreachable6, recErrDataICMP, recErrDataUDP} {
		b, err := hex.DecodeString(rec)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b, uint32(0x723625b4))
	}
	// A time exceeded quoting a UDP probe, and an ICMPv6 time exceeded
	// quoting an echo request (constructed, not recorded).
	udp, _ := hex.DecodeString("0b00000000000000" + "4500002000000000011100000a000001c0000201" + "a1b282be000c0000" + "723625b400076e6574706c73")
	f.Add(udp, uint32(0x723625b4))
	v6, _ := hex.DecodeString("0300000000000000" + "6000000000200101" + "20010db8000000000000000000000001" + "20010db8000000000000000000000002" +
		"800000001234000700000000")
	f.Add(v6, uint32(0))
	f.Add([]byte{0x4f, 0, 0, 0, 0, 0, 0, 0, 0, 1}, uint32(0))
}

func FuzzParseICMP(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, b []byte, tag uint32) {
		orig := append([]byte(nil), b...)
		for _, ipHeader := range []bool{true, false} {
			msg, src, err := parseICMPv4(b, ipHeader)
			if err != nil {
				continue
			}
			if ipHeader != src.IsValid() || (src.IsValid() && !src.Is4()) {
				t.Fatalf("ipHeader %v but source %v", ipHeader, src)
			}
			if msg.typ < 0 || msg.typ > 255 || msg.code < 0 || msg.code > 255 {
				t.Fatalf("type %d code %d", msg.typ, msg.code)
			}
			if msg.inner.dst.IsValid() && !msg.inner.dst.Is4() {
				t.Fatalf("IPv4 error quotes %v", msg.inner.dst)
			}
			checkQuoted(t, msg, b)
		}
		if msg, err := parseICMPv6(b); err == nil {
			if msg.inner.dst.IsValid() && !msg.inner.dst.Is6() {
				t.Fatalf("ICMPv6 error quotes %v", msg.inner.dst)
			}
			checkQuoted(t, msg, b)
		}
		if seq, ok := parseUDPPayload(b, tag); ok {
			if len(b) < 6 || uint16(b[4])<<8|uint16(b[5]) != seq {
				t.Fatalf("sequence %d from %x", seq, b)
			}
		}
		for _, v6 := range []bool{false, true} {
			if msg, _, err := parseICMPv4(b, false); err == nil {
				kind, name, ok := classifyICMP(v6, msg.typ, msg.code)
				if ok && (kind < kindTimeExceeded || kind > kindUnreachable || len(name) > 32) {
					t.Fatalf("classified as %v %q", kind, name)
				}
			}
		}
		if string(orig) != string(b) {
			t.Fatal("a parser changed its input")
		}
	})
}

// checkQuoted: the quoted payload is a part of the packet, and a protocol
// the parser did not understand carries no ports.
func checkQuoted(t *testing.T, msg icmpMessage, b []byte) {
	t.Helper()
	if len(msg.inner.payload) > len(b) {
		t.Fatalf("payload of %d bytes from a packet of %d", len(msg.inner.payload), len(b))
	}
	if msg.inner.proto == -1 && (msg.inner.id != 0 || msg.inner.seq != 0 || msg.inner.payload != nil) {
		t.Fatalf("not an echo but id %d seq %d", msg.inner.id, msg.inner.seq)
	}
}

func FuzzParseExtendedError(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, b []byte, _ uint32) {
		ee, err := parseExtendedError(b)
		if err != nil {
			if len(b) >= 16 {
				t.Fatalf("%d bytes refused: %v", len(b), err)
			}
			return
		}
		if ee.typ > 255 || ee.code > 255 || ee.origin > 255 || ee.typ < 0 || ee.code < 0 || ee.origin < 0 {
			t.Fatalf("%+v", ee)
		}
		if ee.offender.IsValid() && ee.offender.Zone() != "" {
			t.Fatalf("offender with zone %v", ee.offender)
		}
		if _, name, ok := classifyICMP(ee.origin == eeOriginICMP6, ee.typ, ee.code); ok && len(name) > 32 {
			t.Fatalf("icmp error name %q", name)
		}
	})
}

// FuzzEchoRoundTrip: an echo request built by the agent decodes to the same
// identifier and sequence number, and its checksum verifies.
func FuzzEchoRoundTrip(f *testing.F) {
	f.Add(uint16(0xce64), uint16(7), uint16(0x46d1), uint32(0x391f9a5c))
	f.Add(uint16(0), uint16(0xffff), uint16(0xffff), uint32(0))
	f.Fuzz(func(t *testing.T, id, seq, flow uint16, tag uint32) {
		b := buildEcho(false, id, seq, flow, tag)
		if checksum(b) != 0 {
			t.Fatal("checksum of the built echo does not verify")
		}
		b[0] = icmp4EchoReply
		msg, _, err := parseICMPv4(b, false)
		if err != nil || msg.id != id || msg.seq != seq {
			t.Fatalf("echo %d/%d parsed as %+v (%v)", id, seq, msg, err)
		}
		if s, ok := parseUDPPayload(buildUDPPayload(seq, tag), tag); !ok || s != seq {
			t.Fatalf("udp payload seq %d parsed as %d %v", seq, s, ok)
		}
	})
}
