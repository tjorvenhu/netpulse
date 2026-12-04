//go:build windows

package winicmp

import (
	"bytes"
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"
	"unsafe"
)

// Loopback answers without leaving the machine and without any privilege:
// the test process runs as an ordinary user.
func TestEchoLoopback(t *testing.T) {
	for _, dst := range []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()} {
		if dst.Is6() && !hasIPv6Loopback() {
			t.Log("no IPv6 loopback on this machine")
			continue
		}
		if err := Available(dst.Is6()); err != nil {
			t.Fatalf("%s: Available: %v", dst, err)
		}
		payload := []byte("netpulse winicmp test payload")
		r, err := Echo(dst, 0, payload, 2*time.Second)
		if err != nil {
			t.Fatalf("%s: %v", dst, err)
		}
		if r.Status != StatusSuccess || r.From != dst || !r.Answered() {
			t.Fatalf("%s: reply %+v", dst, r)
		}
		if r.RTT <= 0 || r.RTT > 2*time.Second {
			t.Errorf("%s: rtt %v", dst, r.RTT)
		}
		if dst.Is4() {
			if r.TTL <= 0 {
				t.Errorf("%s: ttl %d", dst, r.TTL)
			}
			if !bytes.Equal(r.Data, payload) {
				t.Errorf("%s: echoed %q", dst, r.Data)
			}
		}
		// A hop limit of 1 still reaches loopback.
		if r, err := Echo(dst, 1, payload, 2*time.Second); err != nil || r.Status != StatusSuccess {
			t.Errorf("%s with ttl 1: %+v %v", dst, r, err)
		}
	}
}

func hasIPv6Loopback() bool {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

func TestEchoRefusesBadInput(t *testing.T) {
	for name, call := range map[string]func() error{
		"no address":     func() error { _, err := Echo(netip.Addr{}, 0, nil, time.Second); return err },
		"mapped address": func() error { _, err := Echo(netip.MustParseAddr("::ffff:127.0.0.1"), 0, nil, time.Second); return err },
		"large payload": func() error {
			_, err := Echo(netip.MustParseAddr("127.0.0.1"), 0, make([]byte, MaxData+1), time.Second)
			return err
		},
		"ttl 256": func() error { _, err := Echo(netip.MustParseAddr("127.0.0.1"), 256, nil, time.Second); return err },
	} {
		if call() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParse4(t *testing.T) {
	buf := make([]byte, 128)
	base := uintptr(unsafe.Pointer(&buf[0]))
	copy(buf[0:4], []byte{192, 0, 2, 7})
	binary.LittleEndian.PutUint32(buf[4:], StatusSuccess)
	binary.LittleEndian.PutUint16(buf[12:], 4)
	var er icmpEchoReply
	dataAt := uintptr(96)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		binary.LittleEndian.PutUint64(buf[unsafe.Offsetof(er.Data):], uint64(base+dataAt))
	} else {
		binary.LittleEndian.PutUint32(buf[unsafe.Offsetof(er.Data):], uint32(base+dataAt))
	}
	buf[unsafe.Offsetof(er.Options)] = 57
	copy(buf[dataAt:], "ping")
	r := parse4(buf, base)
	if r.From != netip.MustParseAddr("192.0.2.7") || r.Status != StatusSuccess || r.TTL != 57 || string(r.Data) != "ping" {
		t.Fatalf("parse4 = %+v", r)
	}

	// A data pointer outside the buffer is not followed.
	binary.LittleEndian.PutUint16(buf[12:], 200)
	if r := parse4(buf, base); r.Data != nil {
		t.Errorf("data beyond the buffer: %q", r.Data)
	}

	// A router's "time exceeded": the router's address and the status.
	copy(buf[0:4], []byte{198, 51, 100, 1})
	binary.LittleEndian.PutUint32(buf[4:], StatusTTLExpiredTransit)
	if r := parse4(buf, base); r.From != netip.MustParseAddr("198.51.100.1") || r.Status != StatusTTLExpiredTransit || r.TTL != 0 || r.Data != nil {
		t.Errorf("time exceeded = %+v", r)
	}
	if r := parse4(buf[:8], base); r.Status != StatusGeneralFailure {
		t.Errorf("short buffer = %+v", r)
	}
}

func TestParse6(t *testing.T) {
	buf := make([]byte, icmpv6EchoReplySize)
	a := netip.MustParseAddr("2001:db8::1").As16()
	copy(buf[6:22], a[:])
	binary.LittleEndian.PutUint32(buf[28:], StatusDestHostUnreachable)
	r := parse6(buf)
	if r.From != netip.MustParseAddr("2001:db8::1") || r.Status != StatusDestHostUnreachable || !r.Answered() {
		t.Fatalf("parse6 = %+v", r)
	}
	if r := parse6(make([]byte, icmpv6EchoReplySize)); r.From.IsValid() || r.Answered() {
		t.Errorf("unspecified source = %+v", r)
	}
}
