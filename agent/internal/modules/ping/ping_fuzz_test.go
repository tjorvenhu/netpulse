package ping

import (
	"bytes"
	"encoding/json"
	"net"
	"testing"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz tests of the ping module: the ICMP messages a raw or datagram socket
// delivers, and the params of a plan. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzers on a schedule.

const (
	fuzzDst4 = "93.184.216.34"
	fuzzDst6 = "2606:2800:220::1"
)

func FuzzParse(f *testing.F) {
	payload := append([]byte("tokentok"), make([]byte, 48)...)
	for _, m := range []struct {
		msg icmp.Message
		v6  bool
	}{
		{icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x1234, Seq: 7, Data: payload}}, false},
		{icmp.Message{Type: ipv6.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x1234, Seq: 3, Data: payload}}, true},
		{icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 1, Body: &icmp.DstUnreach{Data: quoted(false, fuzzDst4, 0x1234, 2, 8)}}, false},
		{icmp.Message{Type: ipv4.ICMPTypeTimeExceeded, Body: &icmp.TimeExceeded{Data: quoted(false, fuzzDst4, 0x1234, 1, 8)}}, false},
		{icmp.Message{Type: ipv6.ICMPTypeDestinationUnreachable, Code: 3, Body: &icmp.DstUnreach{Data: quoted(true, fuzzDst6, 0x1234, 6, 128)}}, true},
		{icmp.Message{Type: ipv6.ICMPTypeTimeExceeded, Body: &icmp.TimeExceeded{Data: quoted(true, fuzzDst6, 0x1234, 6, 128)}}, true},
		{icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: 0x1234, Seq: 7, Data: payload}}, false},
	} {
		b, err := m.msg.Marshal(nil)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b, m.v6, true, byte(0))
		f.Add(b, m.v6, false, byte(1))
	}
	f.Add([]byte("GET / HTTP/1.1\r\n"), false, true, byte(2))

	f.Fuzz(func(t *testing.T, b []byte, v6, raw bool, srcSel byte) {
		dst := fuzzDst4
		if v6 {
			dst = fuzzDst6
		}
		c := rawConn(dst)
		if !raw {
			c.method = methodDatagram
		}
		var src net.Addr
		switch srcSel % 4 {
		case 0:
			src = &net.IPAddr{IP: net.ParseIP(dst)}
		case 1:
			src = &net.UDPAddr{IP: net.ParseIP(dst)}
		case 2:
			src = &net.IPAddr{IP: net.ParseIP("198.51.100.9")}
		}
		at := time.Unix(1764849600, 0)
		orig := append([]byte(nil), b...)
		ev, ok := c.parse(b, src, 64, at)
		if !bytes.Equal(orig, b) {
			t.Fatal("parse changed its input")
		}
		if !ok {
			return
		}
		if ev.seq < 0 || ev.seq > 0xffff || !ev.at.Equal(at) {
			t.Fatalf("event %+v", ev)
		}
		switch ev.kind {
		case evReply:
			// A reply is accepted only from the destination and only with
			// the token of this run in its payload.
			if from := addrOf(src); from.IsValid() && from.WithZone("") != c.dst {
				t.Fatalf("reply from %v accepted for %v", from, c.dst)
			}
			proto := 1
			if v6 {
				proto = 58
			}
			m, err := icmp.ParseMessage(proto, b)
			if err != nil {
				t.Fatalf("accepted bytes do not parse: %v", err)
			}
			e, isEcho := m.Body.(*icmp.Echo)
			if !isEcho || !bytes.HasPrefix(e.Data, c.token) || (raw && e.ID != c.id) {
				t.Fatalf("reply %+v accepted", m)
			}
			if ev.class != "" {
				t.Fatalf("reply with class %s", ev.class)
			}
		case evUnreachable:
			if ev.class != protocol.ErrNetUnreachable && ev.class != protocol.ErrHostUnreachable {
				t.Fatalf("unreachable with class %q", ev.class)
			}
			if ev.detail == "" {
				t.Fatal("unreachable without detail")
			}
		default:
			t.Fatalf("event kind %d", ev.kind)
		}
	})
}

func FuzzDecodeParams(f *testing.F) {
	for _, p := range []string{``, `{}`, `{"count":3,"interval_ms":200}`, `{"count":21}`, `{"interval_ms":99}`, `{"packet_size":1400}`,
		`{"packet_size":1401}`, `{"count":-1}`, `{"unknown":1}`, `[]`, `null`} {
		f.Add([]byte(p), "192.0.2.1")
	}
	f.Fuzz(func(t *testing.T, raw []byte, host string) {
		p, err := decode(protocol.Target{ID: "tg", Host: host}, json.RawMessage(raw))
		if err != nil {
			return
		}
		if p.count < 1 || p.count > protocol.PingMaxCount || p.interval < protocol.PingMinIntervalMs*time.Millisecond ||
			p.size < minSize || p.size > protocol.PingMaxPacketSize {
			t.Fatalf("params %+v accepted", p)
		}
	})
}
