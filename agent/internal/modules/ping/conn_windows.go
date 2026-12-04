//go:build windows

package ping

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"github.com/tjorvenhu/netpulse/agent/internal/winicmp"
	"github.com/tjorvenhu/netpulse/protocol"
)

// methodOrder is the order in which Run tries the methods. The IP helper API
// needs no privilege. Raw sockets work for administrators only, which the
// service never is; they stay as the fallback. Windows has no datagram ICMP
// sockets.
var methodOrder = []method{methodHelper, methodRaw}

func openDatagram(bool) (net.PacketConn, *ipv4.PacketConn, *ipv6.PacketConn, error) {
	return nil, nil, nil, errors.New("windows has no unprivileged ICMP sockets")
}

// helperConn implements echoConn on the IP helper API. Every probe is one
// blocking IcmpSendEcho2 call on a goroutine of its own. The API matches the
// reply to the request; the payload token is checked on top where the API
// returns the payload (IPv4).
type helperConn struct {
	dst    netip.Addr
	token  []byte
	events chan event
	wake   chan struct{}
	once   sync.Once
	closed atomic.Bool
}

func openHelper(dst netip.Addr, token []byte) (echoConn, error) {
	if err := winicmp.Available(dst.Is6()); err != nil {
		return nil, err
	}
	return &helperConn{
		dst: dst, token: token,
		// One slot per probe a run can send: a late answer never blocks.
		events: make(chan event, protocol.PingMaxCount),
		wake:   make(chan struct{}),
	}, nil
}

func (c *helperConn) Method() method { return methodHelper }

// Close returns at once. Calls still waiting end within probeTimeout and
// drop their answer.
func (c *helperConn) Close() error {
	c.closed.Store(true)
	return nil
}

func (c *helperConn) Wake() { c.once.Do(func() { close(c.wake) }) }

func (c *helperConn) Send(seq int, payload []byte) error {
	if c.closed.Load() {
		return net.ErrClosed
	}
	data := bytes.Clone(payload)
	go func() {
		r, err := winicmp.Echo(c.dst, 0, data, probeTimeout)
		ev, ok := c.toEvent(seq, r, err, time.Now())
		if !ok || c.closed.Load() {
			return
		}
		select {
		case c.events <- ev:
		default:
		}
	}()
	return nil
}

func (c *helperConn) Recv(deadline time.Time) (event, error) {
	select {
	case <-c.wake:
		return event{}, errRecvTimeout
	default:
	}
	wait := time.Until(deadline)
	if wait <= 0 {
		select {
		case ev := <-c.events:
			return ev, nil
		default:
			return event{}, errRecvTimeout
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case ev := <-c.events:
		return ev, nil
	case <-c.wake:
	case <-timer.C:
	}
	return event{}, errRecvTimeout
}

// toEvent turns the outcome of one call into an event of the echo loop. A
// probe without an answer yields none.
func (c *helperConn) toEvent(seq int, r winicmp.Reply, err error, at time.Time) (event, bool) {
	unreachable := func(class protocol.ErrorClass, detail string) (event, bool) {
		return event{kind: evUnreachable, seq: seq, at: at, class: class, detail: detail}, true
	}
	if err != nil {
		return unreachable(protocol.ErrLocalNetwork, "IP helper API: "+err.Error())
	}
	v6 := c.dst.Is6()
	switch r.Status {
	case winicmp.StatusReqTimedOut:
		return event{}, false
	case winicmp.StatusSuccess:
		if r.From.IsValid() && r.From.WithZone("") != c.dst {
			return event{}, false
		}
		if r.Data != nil && !bytes.HasPrefix(r.Data, c.token) {
			return event{}, false
		}
		rtt := r.RTT
		if rtt <= 0 {
			rtt = time.Nanosecond // answered: never taken for "not measured"
		}
		return event{kind: evReply, seq: seq, at: at, ttl: r.TTL, rtt: rtt}, true
	case winicmp.StatusTTLExpiredTransit, winicmp.StatusTTLExpiredReassem:
		return unreachable(protocol.ErrNetUnreachable, "time exceeded in transit")
	case winicmp.StatusDestNetUnreachable, winicmp.StatusBadRoute:
		if v6 {
			return unreachable(protocol.ErrNetUnreachable, "no route to destination")
		}
		return unreachable(protocol.ErrNetUnreachable, "network unreachable")
	case winicmp.StatusDestHostUnreachable:
		if v6 {
			return unreachable(protocol.ErrHostUnreachable, "address unreachable")
		}
		return unreachable(protocol.ErrHostUnreachable, "host unreachable")
	case winicmp.StatusDestProtUnreachable:
		if v6 {
			return unreachable(protocol.ErrHostUnreachable, "administratively prohibited")
		}
		return unreachable(protocol.ErrHostUnreachable, "protocol unreachable")
	case winicmp.StatusDestPortUnreachable:
		return unreachable(protocol.ErrHostUnreachable, "port unreachable")
	}
	return unreachable(protocol.ErrHostUnreachable, "destination unreachable")
}
