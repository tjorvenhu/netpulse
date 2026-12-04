// Package tcp implements the TCP connect measurement: one handshake to an
// approved port, timed, then closed. No payload is sent.
package tcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

func init() { measure.Register(Module{}) }

// Module is the TCP connect module.
type Module struct{}

// Type implements measure.Module.
func (Module) Type() protocol.MeasurementType { return protocol.TypeTCP }

// Validate implements measure.Module.
func (Module) Validate(target protocol.Target, params json.RawMessage) error {
	var p protocol.TCPParams
	if err := measure.DecodeParams(params, &p); err != nil {
		return err
	}
	if err := measure.CheckTarget(target); err != nil {
		return err
	}
	if !netguard.PortPlausible(protocol.TypeTCP, target.Port, target.Anchor) {
		return fmt.Errorf("target: port %d is not on the tcp port list", target.Port)
	}
	return nil
}

// Cost implements measure.Module.
func (Module) Cost(protocol.Target, json.RawMessage) measure.Cost {
	return measure.Cost{Bytes: 400, Packets: 6}
}

// Available implements measure.Module.
func (Module) Available(context.Context, *measure.Env) (bool, string) { return true, "" }

// Run implements measure.Module.
func (m Module) Run(ctx context.Context, env *measure.Env, req measure.Request) protocol.Result {
	start := time.Now()
	detail := &protocol.TCPResult{Port: req.Target.Port}
	finish := func(r protocol.Result) protocol.Result {
		r.TCP = detail
		r.DurationMs = measure.Ms(time.Since(start))
		return r
	}
	if err := m.Validate(req.Target, req.Params); err != nil {
		return finish(measure.Fail(protocol.ErrInvalidParams, measure.ErrorDetail(err)))
	}
	if err := env.Guard.CheckPort(protocol.TypeTCP, req.Target.Port, req.Target.Anchor); err != nil {
		return finish(measure.Fail(protocol.ErrBlockedByPolicy, measure.ErrorDetail(err)))
	}
	dst, failed := measure.ResolveTarget(ctx, env, req.Target)
	if failed != nil {
		return finish(*failed)
	}

	dialer := env.Guard.DialerFor(protocol.TypeTCP, req.Target.Anchor, 0)
	t0 := time.Now()
	conn, err := dialer.DialContext(ctx, dst.Network("tcp"), netip.AddrPortFrom(dst.Addr, uint16(req.Target.Port)).String())
	elapsed := time.Since(t0)

	var res protocol.Result
	if err != nil {
		class := measure.ClassifyDialError(ctx, env, dst.Addr, err)
		res = measure.Fail(class, measure.ErrorDetail(err))
		res.BytesSent, res.BytesReceived = failedConnectBytes(dst.IPVersion, class, elapsed)
	} else {
		conn.Close()
		detail.ConnectMs = measure.Ms(elapsed)
		res.Success = true
		res.BytesSent, res.BytesReceived = measure.TCPOverheadBytes(dst.IPVersion)
	}
	res.IPVersion = dst.IPVersion
	res.ResolvedIP = dst.Addr.String()
	return finish(res)
}

// failedConnectBytes estimates the traffic of a connect that did not
// complete. A SYN is retransmitted with exponential backoff (1 s, 2 s, 4 s,
// ...) while nothing answers; a refusal is one SYN and one RST.
func failedConnectBytes(ipVersion int, class protocol.ErrorClass, elapsed time.Duration) (sent, received int64) {
	syn := int64(60)
	if ipVersion == 6 {
		syn = 80
	}
	switch class {
	case protocol.ErrBlockedByPolicy, protocol.ErrNoRoute, protocol.ErrLocalNetwork, protocol.ErrInternal:
		return 0, 0
	case protocol.ErrConnRefused, protocol.ErrConnReset:
		return syn, syn - 20
	case protocol.ErrNetUnreachable, protocol.ErrHostUnreachable:
		return syn, syn + 8 // the ICMP error quotes the header
	}
	n := 1 + int64(math.Floor(math.Log2(elapsed.Seconds()+1)))
	return syn * n, 0
}
