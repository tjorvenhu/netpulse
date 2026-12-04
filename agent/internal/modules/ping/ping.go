// Package ping implements the ICMP echo measurement over IPv4 and IPv6.
//
// Three methods exist. Unprivileged datagram ICMP sockets are preferred
// because they need no capability; raw sockets are the fallback. Windows has
// no datagram ICMP sockets and raw sockets only for administrators: there the
// IP helper API (IcmpSendEcho2) comes first, which needs no privilege. Which
// method is in use is part of every result, and why one is missing is part of
// the capability report.
package ping

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/protocol"
)

func init() { measure.Register(&Module{}) }

const (
	defaultCount      = 5
	defaultIntervalMs = 200
	maxIntervalMs     = 5000
	defaultSize       = 56
	// minSize leaves room for the token and the sequence stamp.
	minSize = 16
	// probeTimeout is how long the last probe is waited for.
	probeTimeout = 2 * time.Second
	// deadlineMargin keeps the run inside its context deadline.
	deadlineMargin = 20 * time.Millisecond
)

// Module is the ping module. It remembers which socket method worked last so
// that a host without datagram sockets does not retry them on every run.
type Module struct {
	preferRaw atomic.Bool
}

// Type implements measure.Module.
func (*Module) Type() protocol.MeasurementType { return protocol.TypePing }

type params struct {
	count    int
	interval time.Duration
	size     int
}

func decode(target protocol.Target, raw json.RawMessage) (params, error) {
	var in protocol.PingParams
	var p params
	if err := measure.DecodeParams(raw, &in); err != nil {
		return p, err
	}
	if err := measure.CheckTarget(target); err != nil {
		return p, err
	}
	switch {
	case in.Count == 0:
		p.count = defaultCount
	case in.Count > 0 && in.Count <= protocol.PingMaxCount:
		p.count = in.Count
	default:
		return p, fmt.Errorf("params: count %d", in.Count)
	}
	switch {
	case in.IntervalMs == 0:
		p.interval = defaultIntervalMs * time.Millisecond
	case in.IntervalMs >= protocol.PingMinIntervalMs && in.IntervalMs <= maxIntervalMs:
		p.interval = time.Duration(in.IntervalMs) * time.Millisecond
	default:
		return p, fmt.Errorf("params: interval_ms %d", in.IntervalMs)
	}
	switch {
	case in.PacketSize == 0:
		p.size = defaultSize
	case in.PacketSize >= minSize && in.PacketSize <= protocol.PingMaxPacketSize:
		p.size = in.PacketSize
	default:
		return p, fmt.Errorf("params: packet_size %d (allowed: %d to %d)", in.PacketSize, minSize, protocol.PingMaxPacketSize)
	}
	return p, nil
}

// Validate implements measure.Module.
func (*Module) Validate(target protocol.Target, raw json.RawMessage) error {
	_, err := decode(target, raw)
	return err
}

// packetBytes is the size of one echo packet on the wire, with ICMP and IP
// headers.
func packetBytes(size int, v6 bool) int64 {
	if v6 {
		return int64(size + 8 + 40)
	}
	return int64(size + 8 + 20)
}

// Cost implements measure.Module.
func (*Module) Cost(target protocol.Target, raw json.RawMessage) measure.Cost {
	p, err := decode(target, raw)
	if err != nil {
		p = params{count: defaultCount, size: defaultSize}
	}
	return measure.Cost{Bytes: 2 * int64(p.count) * packetBytes(p.size, true), Packets: p.count}
}

// probeMethod reports whether a socket of the method can be opened, trying
// IPv4 first and IPv6 second. It sends nothing.
func probeMethod(m method) measure.CapabilityDetail {
	var firstErr error
	for _, dst := range []netip.Addr{netip.IPv4Unspecified(), netip.IPv6Unspecified()} {
		c, err := openEcho(m, dst, netip.Addr{}, nil)
		if err == nil {
			c.Close()
			return measure.CapabilityDetail{OK: true}
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return measure.CapabilityDetail{Reason: missingReason(m, firstErr)}
}

// missingReason explains in words an operator can act on why a socket method
// is unavailable.
func missingReason(m method, err error) string {
	detail := measure.ErrorDetail(err)
	switch {
	case m == methodDatagram && runtime.GOOS == "linux":
		return "unprivileged ICMP sockets are not permitted for this user (sysctl net.ipv4.ping_group_range): " + detail
	case m == methodHelper:
		return "the IP helper API (iphlpapi.dll) is not usable: " + detail
	case m == methodDatagram && runtime.GOOS == "windows":
		return "Windows has no unprivileged ICMP sockets"
	case m == methodDatagram:
		return "unprivileged ICMP sockets are not available: " + detail
	case runtime.GOOS == "linux":
		return "CAP_NET_RAW not granted: " + detail
	case runtime.GOOS == "windows":
		return "raw ICMP sockets need administrator rights: " + detail
	}
	return "raw ICMP sockets need root: " + detail
}

// CapabilityDetails implements measure.CapabilityDetailer.
func (*Module) CapabilityDetails(context.Context, *measure.Env) map[string]measure.CapabilityDetail {
	d := map[string]measure.CapabilityDetail{
		"icmp_datagram": probeMethod(methodDatagram),
		"icmp_raw":      probeMethod(methodRaw),
	}
	if slices.Contains(methodOrder, methodHelper) {
		d[string(methodHelper)] = probeMethod(methodHelper)
	}
	return d
}

// Available implements measure.Module.
func (m *Module) Available(ctx context.Context, env *measure.Env) (bool, string) {
	d := m.CapabilityDetails(ctx, env)
	var reasons []string
	for _, meth := range methodOrder {
		if d[string(meth)].OK {
			return true, ""
		}
		reasons = append(reasons, d[string(meth)].Reason)
	}
	return false, strings.Join(reasons, "; ")
}

// open returns a connection for dst, in the order of methodOrder, and raw
// sockets first once they were the method that worked.
func (m *Module) open(dst, local netip.Addr, token []byte) (echoConn, error) {
	order := slices.Clone(methodOrder)
	if m.preferRaw.Load() {
		order = slices.DeleteFunc(order, func(x method) bool { return x == methodRaw })
		order = slices.Insert(order, 0, methodRaw)
	}
	var errs []error
	for _, meth := range order {
		c, err := openEcho(meth, dst, local, token)
		if err == nil {
			m.preferRaw.Store(meth == methodRaw)
			return c, nil
		}
		errs = append(errs, fmt.Errorf("%s: %s", meth, missingReason(meth, err)))
	}
	return nil, errors.Join(errs...)
}

// localAddr returns the source address the routing table selects for dst. It
// connects a UDP socket through the Guard, which sends nothing.
func localAddr(env *measure.Env, dst netip.Addr) netip.Addr {
	network := "udp4"
	if dst.Is6() {
		network = "udp6"
	}
	conn, err := env.Guard.Dialer(time.Second).Dial(network, netip.AddrPortFrom(dst, 9).String())
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	ap, err := netip.ParseAddrPort(conn.LocalAddr().String())
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap().WithZone("")
}

// Run implements measure.Module.
func (m *Module) Run(ctx context.Context, env *measure.Env, req measure.Request) protocol.Result {
	start := time.Now()
	detail := &protocol.PingResult{}
	finish := func(r protocol.Result) protocol.Result {
		r.Ping = detail
		r.DurationMs = measure.Ms(time.Since(start))
		return r
	}
	p, err := decode(req.Target, req.Params)
	if err != nil {
		return finish(measure.Fail(protocol.ErrInvalidParams, measure.ErrorDetail(err)))
	}
	detail.PacketSize = p.size
	dst, failed := measure.ResolveTarget(ctx, env, req.Target)
	if failed != nil {
		return finish(*failed)
	}
	withAddr := func(r protocol.Result) protocol.Result {
		r.IPVersion = dst.IPVersion
		r.ResolvedIP = dst.Addr.String()
		return finish(r)
	}

	token := make([]byte, tokenLen)
	if _, err := rand.Read(token); err != nil {
		return withAddr(measure.Fail(protocol.ErrInternal, "no randomness"))
	}
	var local netip.Addr
	if runtime.GOOS == "windows" {
		local = localAddr(env, dst.Addr)
	}
	conn, err := m.open(dst.Addr, local, token)
	if err != nil {
		return withAddr(measure.Fail(protocol.ErrUnsupported, measure.ErrorDetail(err)))
	}
	defer conn.Close()
	detail.Method = string(conn.Method())

	// ICMP sockets do not go through the Guard's dialer, so the destination
	// is checked here, immediately before every packet.
	check := func() error { return env.Guard.CheckAddr(dst.Addr) }
	out := echo(ctx, conn, p, token, check)

	fillStats(detail, out.rtts)
	detail.TTL = out.ttl
	res := protocol.Result{Success: detail.Received > 0}
	if !res.Success {
		res = measure.Fail(out.class, out.detail)
	}
	wire := packetBytes(p.size, dst.Addr.Is6())
	res.BytesSent = int64(detail.Sent) * wire
	res.BytesReceived = int64(detail.Received) * wire
	return withAddr(res)
}

// outcome is what the echo loop observed.
type outcome struct {
	// rtts has one entry per probe sent, in milliseconds, -1 for a lost one.
	rtts []float64
	ttl  int
	// class and detail describe the failure when no probe was answered.
	class  protocol.ErrorClass
	detail string
}

// echo sends the probes on their schedule and collects the answers. It runs
// on one goroutine: between two sends it reads until the next send is due.
func echo(ctx context.Context, c echoConn, p params, token []byte, check func() error) outcome {
	deadline := time.Now().Add(time.Duration(p.count)*p.interval + probeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Add(-deadlineMargin).Before(deadline) {
		deadline = d.Add(-deadlineMargin)
	}
	// Wake a blocked read when the context ends early.
	stop := context.AfterFunc(ctx, c.Wake)
	defer stop()

	var (
		out      outcome
		sentAt   = make([]time.Time, 0, p.count)
		resolved = make([]bool, 0, p.count)
		pending  int
		recvErr  error
		sendErr  error
		blocked  error
		unreach  *event
	)
	handle := func(ev event) {
		seq := ev.seq
		if ev.kind == evUnreachable {
			unreach = &ev
			if seq < 0 { // not attributable: charge the oldest open probe
				for i, done := range resolved {
					if !done {
						seq = i
						break
					}
				}
			}
		}
		if seq < 0 || seq >= len(resolved) || resolved[seq] {
			return // unknown or duplicate
		}
		resolved[seq] = true
		pending--
		if ev.kind == evReply {
			rtt := ev.rtt
			if rtt <= 0 {
				rtt = ev.at.Sub(sentAt[seq])
			}
			out.rtts[seq] = float64(rtt) / float64(time.Millisecond)
			if ev.ttl > 0 {
				out.ttl = ev.ttl
			}
		}
	}
	// receive reads events until t. It returns false when the loop must end.
	receive := func(t time.Time, onlyWhilePending bool) bool {
		for recvErr == nil && ctx.Err() == nil && !(onlyWhilePending && pending == 0) {
			ev, err := c.Recv(t)
			if errors.Is(err, errRecvTimeout) {
				return ctx.Err() == nil
			}
			if err != nil {
				recvErr = err
				return false
			}
			handle(ev)
		}
		return recvErr == nil && ctx.Err() == nil
	}

	payload := make([]byte, p.size)
	copy(payload, token)
	for i := range payload[tokenLen:] {
		payload[tokenLen+i] = byte(i)
	}
	first := time.Now()
	for attempt := 0; attempt < p.count; attempt++ {
		due := first.Add(time.Duration(attempt) * p.interval)
		if !due.Before(deadline) || ctx.Err() != nil {
			break
		}
		if attempt > 0 && !receive(due, false) {
			break
		}
		if blocked = check(); blocked != nil {
			break
		}
		// A probe that could not be sent does not consume a sequence
		// number, so sequence numbers and slice indexes stay equal.
		seq := len(sentAt)
		binary.BigEndian.PutUint64(payload[tokenLen:], uint64(seq))
		now := time.Now()
		if err := c.Send(seq, payload); err != nil {
			// A pending ICMP error surfaces on the next socket call of a
			// datagram socket. It is an answer, not a local failure.
			if class, ok := unreachableErrno(err); ok && len(sentAt) > 0 {
				handle(event{kind: evUnreachable, seq: -1, at: now, class: class, detail: "ICMP error received"})
				continue
			}
			sendErr = err
			break
		}
		sentAt = append(sentAt, now)
		resolved = append(resolved, false)
		out.rtts = append(out.rtts, -1)
		pending++
	}
	if len(sentAt) > 0 && blocked == nil {
		last := sentAt[len(sentAt)-1].Add(probeTimeout)
		if last.Before(deadline) {
			deadline = last
		}
		receive(deadline, true)
	}

	switch {
	case blocked != nil:
		out.class, out.detail = protocol.ErrBlockedByPolicy, measure.ErrorDetail(blocked)
	case len(sentAt) == 0 && sendErr != nil:
		out.class, out.detail = classifySendError(sendErr), measure.ErrorDetail(sendErr)
	case len(sentAt) == 0:
		out.class, out.detail = protocol.ErrTimeout, "no probe could be sent before the deadline"
	case unreach != nil:
		out.class, out.detail = unreach.class, unreach.detail
	case recvErr != nil:
		out.class, out.detail = protocol.ErrInternal, measure.ErrorDetail(recvErr)
	default:
		out.class, out.detail = protocol.ErrNoICMPReply, fmt.Sprintf("no reply to %d probes", len(sentAt))
	}
	return out
}

// classifySendError maps a failure to send the first probe. Nothing left the
// host, so these are conditions of the node, not of the target.
func classifySendError(err error) protocol.ErrorClass {
	switch measure.ClassifyNetError(err) {
	case protocol.ErrNetUnreachable:
		return protocol.ErrNoRoute // the local routing table has no route
	case protocol.ErrHostUnreachable:
		return protocol.ErrHostUnreachable
	case protocol.ErrLocalNetwork:
		return protocol.ErrLocalNetwork
	case protocol.ErrTimeout:
		return protocol.ErrTimeout
	}
	return protocol.ErrLocalNetwork
}
