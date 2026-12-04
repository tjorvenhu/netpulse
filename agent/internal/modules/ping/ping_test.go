package ping

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/protocol"
)

func TestRegistered(t *testing.T) {
	m, ok := measure.Lookup(protocol.TypePing)
	if !ok || m.Type() != protocol.TypePing {
		t.Fatal("ping module is not registered")
	}
	if _, ok := m.(measure.CapabilityDetailer); !ok {
		t.Fatal("ping module does not report its socket methods")
	}
}

func TestValidate(t *testing.T) {
	tgt := protocol.Target{Host: "example.org"}
	cases := []struct {
		name   string
		target protocol.Target
		params string
		ok     bool
	}{
		{"defaults", tgt, ``, true},
		{"empty object", tgt, `{}`, true},
		{"maximum count", tgt, `{"count":20}`, true},
		{"minimum interval", tgt, `{"interval_ms":100}`, true},
		{"maximum size", tgt, `{"packet_size":1400}`, true},
		{"minimum size", tgt, `{"packet_size":16}`, true},
		{"ip literal v6", protocol.Target{Host: "2606:4700:4700::1111", IPVersion: 6}, ``, true},
		{"count above maximum", tgt, `{"count":21}`, false},
		{"negative count", tgt, `{"count":-1}`, false},
		{"flood interval", tgt, `{"interval_ms":10}`, false},
		{"interval 99", tgt, `{"interval_ms":99}`, false},
		{"interval too long", tgt, `{"interval_ms":60000}`, false},
		{"jumbo size", tgt, `{"packet_size":1401}`, false},
		{"size 65000", tgt, `{"packet_size":65000}`, false},
		{"size below token", tgt, `{"packet_size":8}`, false},
		{"negative size", tgt, `{"packet_size":-56}`, false},
		{"unknown field", tgt, `{"flood":true}`, false},
		{"pattern is not a parameter", tgt, `{"pattern":"ff"}`, false},
		{"no host", protocol.Target{}, ``, false},
		{"bad ip version", protocol.Target{Host: "example.org", IPVersion: 5}, ``, false},
	}
	m := &Module{}
	for _, tc := range cases {
		err := m.Validate(tc.target, json.RawMessage(tc.params))
		if (err == nil) != tc.ok {
			t.Errorf("%s: Validate = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestCost(t *testing.T) {
	m := &Module{}
	def := m.Cost(protocol.Target{Host: "example.org"}, nil)
	if def.Packets != 5 || def.Bytes != 2*5*(56+8+40) {
		t.Errorf("default cost = %+v", def)
	}
	big := m.Cost(protocol.Target{Host: "example.org"}, json.RawMessage(`{"count":20,"packet_size":1400}`))
	if big.Packets != 20 || big.Bytes != 2*20*(1400+8+40) {
		t.Errorf("maximum cost = %+v", big)
	}
	if bad := m.Cost(protocol.Target{Host: "example.org"}, json.RawMessage(`{"count":1000}`)); bad.Packets != 5 {
		t.Errorf("cost of invalid params = %+v, want the default", bad)
	}
}

func TestFillStats(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.0005 }
	t.Run("all received", func(t *testing.T) {
		var r protocol.PingResult
		fillStats(&r, []float64{10, 20, 30, 40})
		if r.Sent != 4 || r.Received != 4 || r.LossPct != 0 {
			t.Errorf("counts: %+v", r)
		}
		if r.MinMs != 10 || r.MaxMs != 40 || r.AvgMs != 25 || r.MedianMs != 25 {
			t.Errorf("min/max/avg/median: %+v", r)
		}
		if !near(r.StddevMs, 11.180) || r.JitterMs != 10 {
			t.Errorf("stddev=%v jitter=%v", r.StddevMs, r.JitterMs)
		}
		if len(r.RTTsMs) != 4 || r.RTTsMs[2] != 30 {
			t.Errorf("rtts: %v", r.RTTsMs)
		}
	})
	t.Run("with loss", func(t *testing.T) {
		var r protocol.PingResult
		fillStats(&r, []float64{12.3456, -1, 8, -1, 20})
		if r.Sent != 5 || r.Received != 3 || r.LossPct != 40 {
			t.Errorf("counts: %+v", r)
		}
		if r.MinMs != 8 || r.MaxMs != 20 || r.MedianMs != 12.346 || !near(r.AvgMs, 13.449) {
			t.Errorf("min/max/median/avg: %+v", r)
		}
		// |8-12.3456| and |20-8| over two pairs.
		if !near(r.JitterMs, 8.173) {
			t.Errorf("jitter=%v", r.JitterMs)
		}
		want := []float64{12.346, -1, 8, -1, 20}
		for i, v := range want {
			if r.RTTsMs[i] != v {
				t.Errorf("rtts[%d]=%v, want %v", i, r.RTTsMs[i], v)
			}
		}
	})
	t.Run("one reply", func(t *testing.T) {
		var r protocol.PingResult
		fillStats(&r, []float64{-1, 7.5, -1})
		if r.Received != 1 || r.MinMs != 7.5 || r.MaxMs != 7.5 || r.AvgMs != 7.5 || r.MedianMs != 7.5 || r.StddevMs != 0 || r.JitterMs != 0 {
			t.Errorf("%+v", r)
		}
		if !near(r.LossPct, 66.667) {
			t.Errorf("loss=%v", r.LossPct)
		}
	})
	t.Run("nothing received", func(t *testing.T) {
		var r protocol.PingResult
		fillStats(&r, []float64{-1, -1})
		if r.Sent != 2 || r.Received != 0 || r.LossPct != 100 || r.MinMs != 0 || r.AvgMs != 0 {
			t.Errorf("%+v", r)
		}
	})
	t.Run("nothing sent", func(t *testing.T) {
		var r protocol.PingResult
		fillStats(&r, nil)
		if r.Sent != 0 || r.Received != 0 || r.LossPct != 0 {
			t.Errorf("%+v", r)
		}
	})
}

// scripted is an echoConn that answers from a script. It does not wait:
// Recv returns the events that are due and then reports the deadline, so the
// loop runs through without sleeping.
type scripted struct {
	// answers maps a sequence number to the events delivered after that
	// probe was sent. An event's at is the RTT as an offset from the send.
	answers map[int][]event
	// sendErrs maps the n-th Send call (from 0) to an error.
	sendErrs map[int]error
	recvErr  error

	calls int
	sent  []int
	sizes []int
	ready []event
	woken atomic.Bool
}

func (s *scripted) Send(seq int, payload []byte) error {
	n := s.calls
	s.calls++
	if err := s.sendErrs[n]; err != nil {
		return err
	}
	now := time.Now()
	s.sent = append(s.sent, seq)
	s.sizes = append(s.sizes, len(payload))
	for _, ev := range s.answers[seq] {
		ev.at = now.Add(time.Duration(ev.at.UnixNano()))
		s.ready = append(s.ready, ev)
	}
	return nil
}

func (s *scripted) Recv(time.Time) (event, error) {
	if s.recvErr != nil {
		return event{}, s.recvErr
	}
	if len(s.ready) == 0 {
		return event{}, errRecvTimeout
	}
	ev := s.ready[0]
	s.ready = s.ready[1:]
	return ev, nil
}

func (s *scripted) Wake()          { s.woken.Store(true) }
func (s *scripted) Method() method { return methodRaw }
func (s *scripted) Close() error   { return nil }

// reply builds a scripted echo reply with the given RTT.
func reply(seq int, rtt time.Duration) event {
	return event{kind: evReply, seq: seq, at: time.Unix(0, int64(rtt)), ttl: 57}
}

func unreachable(seq int, class protocol.ErrorClass) event {
	return event{kind: evUnreachable, seq: seq, at: time.Unix(0, int64(time.Millisecond)), class: class, detail: "scripted"}
}

func sysErr(errno error) error {
	return &net.OpError{Op: "write", Net: "ip4:icmp", Err: os.NewSyscallError("sendto", errno)}
}

func TestEchoLoop(t *testing.T) {
	allow := func() error { return nil }
	p := params{count: 4, interval: 100 * time.Millisecond, size: 56}
	token := []byte("tokentok")
	// The scripted RTT is added to the conn's clock, the loop subtracts its
	// own send time. The two clocks are read one after the other.
	const slack = 25.0

	cases := []struct {
		name      string
		conn      *scripted
		check     func() error
		wantRTTs  []float64 // -1 lost, otherwise the scripted RTT in ms
		wantClass protocol.ErrorClass
		wantTTL   int
	}{
		{
			name: "every probe answered",
			conn: &scripted{answers: map[int][]event{
				0: {reply(0, 100*time.Millisecond)}, 1: {reply(1, 200*time.Millisecond)},
				2: {reply(2, 300*time.Millisecond)}, 3: {reply(3, 400*time.Millisecond)},
			}},
			wantRTTs: []float64{100, 200, 300, 400}, wantTTL: 57,
		},
		{
			name:      "no reply at all",
			conn:      &scripted{},
			wantRTTs:  []float64{-1, -1, -1, -1},
			wantClass: protocol.ErrNoICMPReply,
		},
		{
			name: "partial loss",
			conn: &scripted{answers: map[int][]event{
				0: {reply(0, 150*time.Millisecond)}, 2: {reply(2, 250*time.Millisecond)},
			}},
			wantRTTs: []float64{150, -1, 250, -1}, wantTTL: 57,
		},
		{
			name: "late reply for an earlier probe",
			conn: &scripted{answers: map[int][]event{
				1: {reply(1, 120*time.Millisecond)}, 3: {reply(0, 500*time.Millisecond), reply(3, 100*time.Millisecond)},
			}},
			// The reply to probe 0 is delivered after probe 3 was sent, so
			// its RTT is measured from the send of probe 0.
			wantRTTs: []float64{-2, 120, -1, 100}, wantTTL: 57,
		},
		{
			name: "duplicates and foreign sequence numbers are ignored",
			conn: &scripted{answers: map[int][]event{
				0: {reply(0, 100*time.Millisecond), reply(0, 900*time.Millisecond), reply(77, 50*time.Millisecond), reply(-3, 50*time.Millisecond)},
				1: {reply(1, 110*time.Millisecond)},
			}},
			wantRTTs: []float64{100, 110, -1, -1}, wantTTL: 57,
		},
		{
			name: "host unreachable for every probe (raw socket, attributed)",
			conn: &scripted{answers: map[int][]event{
				0: {unreachable(0, protocol.ErrHostUnreachable)}, 1: {unreachable(1, protocol.ErrHostUnreachable)},
				2: {unreachable(2, protocol.ErrHostUnreachable)}, 3: {unreachable(3, protocol.ErrHostUnreachable)},
			}},
			wantRTTs:  []float64{-1, -1, -1, -1},
			wantClass: protocol.ErrHostUnreachable,
		},
		{
			name: "network unreachable without attribution (datagram socket)",
			conn: &scripted{answers: map[int][]event{
				0: {unreachable(-1, protocol.ErrNetUnreachable)},
			}},
			wantRTTs:  []float64{-1, -1, -1, -1},
			wantClass: protocol.ErrNetUnreachable,
		},
		{
			name: "an unreachable answer does not hide replies",
			conn: &scripted{answers: map[int][]event{
				0: {unreachable(0, protocol.ErrHostUnreachable)}, 1: {reply(1, 90*time.Millisecond)},
			}},
			wantRTTs: []float64{-1, 90, -1, -1}, wantTTL: 57,
		},
		{
			name: "policy refuses the destination before the third packet",
			conn: &scripted{answers: map[int][]event{0: {reply(0, 80*time.Millisecond)}}},
			check: func() func() error {
				n := 0
				return func() error {
					n++
					if n >= 3 {
						return errors.New("netguard: destination blocked (blocklist)")
					}
					return nil
				}
			}(),
			wantRTTs: []float64{80, -1}, wantTTL: 57,
		},
		{
			name:      "policy refuses the first packet",
			conn:      &scripted{},
			check:     func() error { return errors.New("netguard: destination blocked (private)") },
			wantRTTs:  nil,
			wantClass: protocol.ErrBlockedByPolicy,
		},
		{
			name:      "no local route",
			conn:      &scripted{sendErrs: map[int]error{0: sysErr(measure.ErrnoNetUnreach)}},
			wantRTTs:  nil,
			wantClass: protocol.ErrNoRoute,
		},
		{
			name:      "host unreachable at the first send",
			conn:      &scripted{sendErrs: map[int]error{0: sysErr(measure.ErrnoHostUnreach)}},
			wantRTTs:  nil,
			wantClass: protocol.ErrHostUnreachable,
		},
		{
			name:      "local firewall refuses the send",
			conn:      &scripted{sendErrs: map[int]error{0: sysErr(os.ErrPermission)}},
			wantRTTs:  nil,
			wantClass: protocol.ErrLocalNetwork,
		},
		{
			name: "a pending ICMP error surfaces on a later send",
			conn: &scripted{sendErrs: map[int]error{1: sysErr(measure.ErrnoHostUnreach)}},
			// The second Send fails and consumes no sequence number: three
			// probes went out, the error is charged to the first.
			wantRTTs:  []float64{-1, -1, -1},
			wantClass: protocol.ErrHostUnreachable,
		},
		{
			name:      "socket breaks while receiving",
			conn:      &scripted{recvErr: errors.New("use of closed network connection")},
			wantRTTs:  []float64{-1},
			wantClass: protocol.ErrInternal,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			check := tc.check
			if check == nil {
				check = allow
			}
			out := echo(context.Background(), tc.conn, p, token, check)
			if len(out.rtts) != len(tc.wantRTTs) {
				t.Fatalf("rtts = %v, want %d entries", out.rtts, len(tc.wantRTTs))
			}
			received := 0
			for i, want := range tc.wantRTTs {
				got := out.rtts[i]
				switch {
				case want == -1:
					if got != -1 {
						t.Errorf("probe %d: rtt %v, want lost", i, got)
					}
				case want == -2: // answered, value depends on pacing
					if got < 0 {
						t.Errorf("probe %d: lost, want answered", i)
					}
					received++
				default:
					if math.Abs(got-want) > slack {
						t.Errorf("probe %d: rtt %v, want about %v", i, got, want)
					}
					received++
				}
			}
			if received == 0 && out.class != tc.wantClass {
				t.Errorf("class = %q (%s), want %q", out.class, out.detail, tc.wantClass)
			}
			if received > 0 && tc.wantClass != protocol.ErrNone {
				t.Fatalf("test case inconsistent")
			}
			if out.ttl != tc.wantTTL {
				t.Errorf("ttl = %d, want %d", out.ttl, tc.wantTTL)
			}
			for i, seq := range tc.conn.sent {
				if seq != i {
					t.Errorf("send %d used sequence number %d", i, seq)
				}
				if tc.conn.sizes[i] != p.size {
					t.Errorf("send %d carried %d payload bytes, want %d", i, tc.conn.sizes[i], p.size)
				}
			}
		})
	}
}

func TestEchoHonoursContext(t *testing.T) {
	p := params{count: 5, interval: 100 * time.Millisecond, size: 56}
	allow := func() error { return nil }

	t.Run("canceled before the start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c := &scripted{}
		out := echo(ctx, c, p, []byte("tokentok"), allow)
		if len(c.sent) != 0 || len(out.rtts) != 0 || out.class != protocol.ErrTimeout {
			t.Errorf("sent=%v rtts=%v class=%q", c.sent, out.rtts, out.class)
		}
	})
	t.Run("deadline already passed", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		c := &scripted{}
		out := echo(ctx, c, p, []byte("tokentok"), allow)
		if len(c.sent) != 0 || out.class != protocol.ErrTimeout {
			t.Errorf("sent=%v class=%q", c.sent, out.class)
		}
	})
	t.Run("canceled while running wakes the socket", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		c := &scripted{answers: map[int][]event{0: {reply(0, time.Millisecond)}}}
		calls := 0
		check := func() error {
			calls++
			if calls == 2 {
				cancel()
			}
			return nil
		}
		out := echo(ctx, c, p, []byte("tokentok"), check)
		if len(c.sent) > 2 {
			t.Errorf("%d probes were sent after the context ended", len(c.sent))
		}
		if len(out.rtts) == 0 || out.rtts[0] < 0 {
			t.Errorf("the reply received before the cancel was lost: %v", out.rtts)
		}
		deadline := time.Now().Add(2 * time.Second)
		for !c.woken.Load() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if !c.woken.Load() {
			t.Error("the socket was not woken")
		}
	})
}

// rawConn returns an icmpConn as openConn would build it for a raw socket,
// without a socket, to test the parser.
func rawConn(dst string) *icmpConn {
	return &icmpConn{method: methodRaw, dst: netip.MustParseAddr(dst), id: 0x1234, token: []byte("tokentok")}
}

func marshal(t *testing.T, m icmp.Message) []byte {
	t.Helper()
	b, err := m.Marshal(nil)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// quoted builds the start of the echo request an ICMP error quotes.
func quoted(v6 bool, dst string, id, seq int, typ byte) []byte {
	d := netip.MustParseAddr(dst)
	var hdr []byte
	if v6 {
		hdr = make([]byte, 40)
		hdr[0] = 0x60
		hdr[6] = protoICMPv6
		copy(hdr[24:], d.AsSlice())
	} else {
		hdr = make([]byte, 20)
		hdr[0] = 0x45
		hdr[9] = protoICMPv4
		copy(hdr[16:], d.AsSlice())
	}
	inner := make([]byte, 8)
	inner[0] = typ
	binary.BigEndian.PutUint16(inner[4:], uint16(id))
	binary.BigEndian.PutUint16(inner[6:], uint16(seq))
	return append(hdr, inner...)
}

func TestParse(t *testing.T) {
	const dst4, dst6 = "93.184.216.34", "2606:2800:220::1"
	src4 := &net.IPAddr{IP: net.ParseIP(dst4)}
	src6 := &net.IPAddr{IP: net.ParseIP(dst6)}
	payload := append([]byte("tokentok"), make([]byte, 48)...)
	at := time.Now()

	cases := []struct {
		name      string
		conn      *icmpConn
		msg       icmp.Message
		src       net.Addr
		wantOK    bool
		wantKind  eventKind
		wantSeq   int
		wantClass protocol.ErrorClass
	}{
		{name: "echo reply", conn: rawConn(dst4), src: src4, wantOK: true, wantKind: evReply, wantSeq: 7,
			msg: icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x1234, Seq: 7, Data: payload}}},
		{name: "echo reply v6", conn: rawConn(dst6), src: src6, wantOK: true, wantKind: evReply, wantSeq: 3,
			msg: icmp.Message{Type: ipv6.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x1234, Seq: 3, Data: payload}}},
		{name: "reply of another process (identifier)", conn: rawConn(dst4), src: src4,
			msg: icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x9999, Seq: 7, Data: payload}}},
		{name: "reply with a foreign payload (token)", conn: rawConn(dst4), src: src4,
			msg: icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x1234, Seq: 7, Data: append([]byte("otherone"), make([]byte, 48)...)}}},
		{name: "reply with a short payload", conn: rawConn(dst4), src: src4,
			msg: icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x1234, Seq: 7, Data: []byte("tok")}}},
		{name: "reply from another host (spoofed)", conn: rawConn(dst4), src: &net.IPAddr{IP: net.ParseIP("198.51.100.9")},
			msg: icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x1234, Seq: 7, Data: payload}}},
		{name: "our own echo request seen on the raw socket", conn: rawConn(dst4), src: src4,
			msg: icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: 0x1234, Seq: 7, Data: payload}}},
		{name: "host unreachable", conn: rawConn(dst4), src: &net.IPAddr{IP: net.ParseIP("198.51.100.1")},
			wantOK: true, wantKind: evUnreachable, wantSeq: 2, wantClass: protocol.ErrHostUnreachable,
			msg: icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 1,
				Body: &icmp.DstUnreach{Data: quoted(false, dst4, 0x1234, 2, 8)}}},
		{name: "network unreachable", conn: rawConn(dst4), src: &net.IPAddr{IP: net.ParseIP("198.51.100.1")},
			wantOK: true, wantKind: evUnreachable, wantSeq: 4, wantClass: protocol.ErrNetUnreachable,
			msg: icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 0,
				Body: &icmp.DstUnreach{Data: quoted(false, dst4, 0x1234, 4, 8)}}},
		{name: "administratively prohibited", conn: rawConn(dst4), src: &net.IPAddr{IP: net.ParseIP("198.51.100.1")},
			wantOK: true, wantKind: evUnreachable, wantSeq: 0, wantClass: protocol.ErrHostUnreachable,
			msg: icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 13,
				Body: &icmp.DstUnreach{Data: quoted(false, dst4, 0x1234, 0, 8)}}},
		{name: "time exceeded in transit", conn: rawConn(dst4), src: &net.IPAddr{IP: net.ParseIP("198.51.100.1")},
			wantOK: true, wantKind: evUnreachable, wantSeq: 1, wantClass: protocol.ErrNetUnreachable,
			msg: icmp.Message{Type: ipv4.ICMPTypeTimeExceeded, Code: 0,
				Body: &icmp.TimeExceeded{Data: quoted(false, dst4, 0x1234, 1, 8)}}},
		{name: "v6 no route", conn: rawConn(dst6), src: &net.IPAddr{IP: net.ParseIP("2001:db8::1")},
			wantOK: true, wantKind: evUnreachable, wantSeq: 5, wantClass: protocol.ErrNetUnreachable,
			msg: icmp.Message{Type: ipv6.ICMPTypeDestinationUnreachable, Code: 0,
				Body: &icmp.DstUnreach{Data: quoted(true, dst6, 0x1234, 5, 128)}}},
		{name: "v6 address unreachable", conn: rawConn(dst6), src: &net.IPAddr{IP: net.ParseIP("2001:db8::1")},
			wantOK: true, wantKind: evUnreachable, wantSeq: 6, wantClass: protocol.ErrHostUnreachable,
			msg: icmp.Message{Type: ipv6.ICMPTypeDestinationUnreachable, Code: 3,
				Body: &icmp.DstUnreach{Data: quoted(true, dst6, 0x1234, 6, 128)}}},
		{name: "unreachable for another destination", conn: rawConn(dst4), src: src4,
			msg: icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 1,
				Body: &icmp.DstUnreach{Data: quoted(false, "198.51.100.77", 0x1234, 2, 8)}}},
		{name: "unreachable for another process", conn: rawConn(dst4), src: src4,
			msg: icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 1,
				Body: &icmp.DstUnreach{Data: quoted(false, dst4, 0x4321, 2, 8)}}},
		{name: "unreachable quoting something that is not an echo request", conn: rawConn(dst4), src: src4,
			msg: icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 3,
				Body: &icmp.DstUnreach{Data: quoted(false, dst4, 0x1234, 2, 0)}}},
		{name: "unreachable with a truncated quote", conn: rawConn(dst4), src: src4,
			msg: icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 1,
				Body: &icmp.DstUnreach{Data: []byte{0x45, 0, 0}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := tc.conn.parse(marshal(t, tc.msg), tc.src, 55, at)
			if ok != tc.wantOK {
				t.Fatalf("accepted=%v, want %v (%+v)", ok, tc.wantOK, ev)
			}
			if !ok {
				return
			}
			if ev.kind != tc.wantKind || ev.seq != tc.wantSeq || ev.class != tc.wantClass || !ev.at.Equal(at) {
				t.Errorf("event = %+v", ev)
			}
			if ev.kind == evReply && ev.ttl != 55 {
				t.Errorf("ttl = %d", ev.ttl)
			}
		})
	}

	// Bytes that are not ICMP at all.
	for _, junk := range [][]byte{nil, {}, {0}, {8, 0, 0}, []byte("GET / HTTP/1.1\r\n")} {
		if ev, ok := rawConn(dst4).parse(junk, src4, 0, at); ok {
			t.Errorf("junk %q accepted as %+v", junk, ev)
		}
	}

	// A datagram socket has no identifier of its own to compare: the kernel
	// rewrites it and delivers only this socket's replies.
	dgram := rawConn(dst4)
	dgram.method = methodDatagram
	msg := marshal(t, icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x7777, Seq: 9, Data: payload}})
	if ev, ok := dgram.parse(msg, &net.UDPAddr{IP: net.ParseIP(dst4)}, 0, at); !ok || ev.seq != 9 {
		t.Errorf("datagram reply rejected: %+v %v", ev, ok)
	}
}

func TestUnreachableErrno(t *testing.T) {
	cases := []struct {
		err   error
		class protocol.ErrorClass
		ok    bool
	}{
		{sysErr(measure.ErrnoHostUnreach), protocol.ErrHostUnreachable, true},
		{sysErr(measure.ErrnoNetUnreach), protocol.ErrNetUnreachable, true},
		{sysErr(measure.ErrnoConnRefused), protocol.ErrHostUnreachable, true},
		{sysErr(measure.ErrnoConnReset), protocol.ErrNone, false},
		{errors.New("not pollable"), protocol.ErrNone, false},
	}
	for _, tc := range cases {
		class, ok := unreachableErrno(tc.err)
		if class != tc.class || ok != tc.ok {
			t.Errorf("unreachableErrno(%v) = %q, %v, want %q, %v", tc.err, class, ok, tc.class, tc.ok)
		}
	}
}

func TestCapabilityDetails(t *testing.T) {
	m := &Module{}
	env := modtest.Env(nil)
	d := m.CapabilityDetails(context.Background(), env)
	keys := []string{"icmp_datagram", "icmp_raw"}
	if runtime.GOOS == "windows" {
		keys = append(keys, "icmp_iphlpapi")
	} else if _, ok := d["icmp_iphlpapi"]; ok {
		t.Error("icmp_iphlpapi reported outside Windows")
	}
	for _, key := range keys {
		c, ok := d[key]
		if !ok {
			t.Fatalf("%s missing from the capability details", key)
		}
		if c.OK == (c.Reason != "") {
			t.Errorf("%s: ok=%v reason=%q: a missing method needs a reason, a working one none", key, c.OK, c.Reason)
		}
		t.Logf("%s: ok=%v %s", key, c.OK, c.Reason)
	}
	ok, reason := m.Available(context.Background(), env)
	if ok != (d["icmp_datagram"].OK || d["icmp_raw"].OK || d["icmp_iphlpapi"].OK) || ok == (reason != "") {
		t.Errorf("Available = %v, %q", ok, reason)
	}
}

// loopbacks returns the loopback addresses that can be pinged here.
func loopbacks() []netip.Addr {
	out := []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	if ln, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		ln.Close()
		out = append(out, netip.IPv6Loopback())
	}
	return out
}

// Every socket method the host offers is exercised against loopback, for
// both families. Without any method (no privileges) the test is skipped.
func TestLiveLoopbackEachMethod(t *testing.T) {
	ran := false
	for _, meth := range []method{methodDatagram, methodRaw, methodHelper} {
		for _, dst := range loopbacks() {
			token := []byte("livetest")
			c, err := openEcho(meth, dst, dst, token)
			if err != nil {
				t.Logf("%s to %s unavailable: %v", meth, dst, err)
				continue
			}
			ran = true
			p := params{count: 3, interval: 100 * time.Millisecond, size: 64}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			out := echo(ctx, c, p, token, func() error { return nil })
			cancel()
			c.Close()
			if len(out.rtts) != 3 {
				t.Errorf("%s to %s: %d probes sent, want 3", meth, dst, len(out.rtts))
				continue
			}
			for i, rtt := range out.rtts {
				if rtt < 0 || rtt > 1000 {
					t.Errorf("%s to %s: probe %d rtt %v ms", meth, dst, i, rtt)
				}
			}
			t.Logf("%s to %s: rtts %v ttl %d", meth, dst, out.rtts, out.ttl)
		}
	}
	if !ran {
		t.Skip("no ICMP socket method is available to this user")
	}
}

func TestLiveRun(t *testing.T) {
	m := &Module{}
	env := modtest.Env(map[string][]string{"ping.example.org": {"127.0.0.1"}})
	if ok, reason := m.Available(context.Background(), env); !ok {
		// Without sockets the module must say so in the result as well.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		res := m.Run(ctx, env, measure.Request{Target: protocol.Target{Host: "127.0.0.1"}})
		if res.Success || res.ErrorClass != protocol.ErrUnsupported || res.ErrorDetail == "" || res.Ping == nil {
			t.Errorf("without ICMP sockets: %+v", res)
		}
		t.Skipf("no ICMP socket method is available: %s", reason)
	}
	for _, dst := range loopbacks() {
		host := dst.String()
		if dst.Is4() {
			host = "ping.example.org"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		res := m.Run(ctx, env, measure.Request{
			Target: protocol.Target{Host: host},
			Params: json.RawMessage(`{"count":4,"interval_ms":100,"packet_size":120}`),
		})
		cancel()
		if !res.Success || res.ErrorClass != protocol.ErrNone || res.Ping == nil {
			t.Fatalf("%s: %+v", host, res)
		}
		d := res.Ping
		wire := int64(120 + 8 + 20)
		ver := 4
		if dst.Is6() {
			wire, ver = 120+8+40, 6
		}
		checks := map[string]bool{
			"method":   slices.Contains(methodOrder, method(d.Method)),
			"counts":   d.Sent == 4 && d.Received == 4 && d.LossPct == 0,
			"size":     d.PacketSize == 120,
			"rtts":     len(d.RTTsMs) == 4,
			"order":    d.MinMs <= d.MedianMs && d.MedianMs <= d.MaxMs && d.MinMs <= d.AvgMs && d.AvgMs <= d.MaxMs,
			"positive": d.MinMs >= 0 && d.StddevMs >= 0 && d.JitterMs >= 0,
			"ip":       res.IPVersion == ver && res.ResolvedIP == dst.String(),
			"bytes":    res.BytesSent == 4*wire && res.BytesReceived == 4*wire,
			"duration": res.DurationMs >= 300,
		}
		for name, ok := range checks {
			if !ok {
				t.Errorf("%s: %s is wrong: %+v (result %+v)", host, name, d, res)
			}
		}
	}
}

func TestRunRefusals(t *testing.T) {
	m := &Module{}
	strict := modtest.StrictEnv(map[string][]string{"rebind.example.org": {"127.0.0.1"}})
	cases := []struct {
		name   string
		env    *measure.Env
		target protocol.Target
		params string
		want   protocol.ErrorClass
	}{
		{"loopback", strict, protocol.Target{Host: "127.0.0.1"}, ``, protocol.ErrBlockedByPolicy},
		{"name resolving to loopback", strict, protocol.Target{Host: "rebind.example.org"}, ``, protocol.ErrBlockedByPolicy},
		{"private", strict, protocol.Target{Host: "192.168.1.1"}, ``, protocol.ErrBlockedByPolicy},
		{"broadcast", modtest.Env(nil), protocol.Target{Host: "255.255.255.255"}, ``, protocol.ErrBlockedByPolicy},
		{"multicast", modtest.Env(nil), protocol.Target{Host: "224.0.0.1"}, ``, protocol.ErrBlockedByPolicy},
		{"nxdomain", strict, protocol.Target{Host: "missing.example.org"}, ``, protocol.ErrDNSNXDomain},
		{"invalid params", strict, protocol.Target{Host: "1.1.1.1"}, `{"count":500}`, protocol.ErrInvalidParams},
	}
	for _, tc := range cases {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		res := m.Run(ctx, tc.env, measure.Request{Target: tc.target, Params: json.RawMessage(tc.params)})
		cancel()
		if res.Success || res.ErrorClass != tc.want || res.Ping == nil {
			t.Errorf("%s: class=%q (%s), want %q", tc.name, res.ErrorClass, res.ErrorDetail, tc.want)
		}
		if res.BytesSent != 0 || res.Ping.Sent != 0 {
			t.Errorf("%s: %d probes were sent", tc.name, res.Ping.Sent)
		}
	}
}
