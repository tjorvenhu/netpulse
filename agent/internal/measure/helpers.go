package measure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// ErrUnsupported marks a Validate error that means "this agent cannot run
// this measurement" (a variant another module implements, a missing platform
// feature), as opposed to malformed parameters. The runtime reports it as
// protocol.ErrUnsupported instead of protocol.ErrInvalidParams.
var ErrUnsupported = errors.New("measure: unsupported")

// CapabilityDetail is one fine-grained capability flag of a module, e.g.
// "icmp_raw", with the reason it is missing.
type CapabilityDetail struct {
	OK     bool
	Reason string // why it is missing, empty when OK
}

// CapabilityDetailer is optionally implemented by modules that know more
// about the host than a single Available answer. Keys are the JSON names of
// the flags in protocol.Capabilities: icmp_raw, icmp_datagram,
// traceroute_tcp. Like Available it may open local sockets but must not send
// traffic to third parties.
type CapabilityDetailer interface {
	CapabilityDetails(ctx context.Context, env *Env) map[string]CapabilityDetail
}

// DecodeParams decodes module parameters strictly: unknown fields and
// trailing data are errors, because a field the agent does not know might
// change behaviour on a newer agent and must not be silently dropped. Empty
// input and JSON null select the zero value.
func DecodeParams(raw json.RawMessage, v any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("params: %w", err)
	}
	if dec.More() {
		return errors.New("params: trailing data")
	}
	return nil
}

// CheckTarget validates the parts of a target every module relies on.
func CheckTarget(t protocol.Target) error {
	if t.Host == "" {
		return errors.New("target: empty host")
	}
	if len(t.Host) > 255 {
		return errors.New("target: host too long")
	}
	if t.IPVersion != 0 && t.IPVersion != 4 && t.IPVersion != 6 {
		return fmt.Errorf("target: ip_version %d", t.IPVersion)
	}
	if t.Port < 0 || t.Port > 65535 {
		return fmt.Errorf("target: port %d", t.Port)
	}
	return nil
}

// Ms converts a duration to milliseconds with microsecond resolution.
func Ms(d time.Duration) float64 {
	return math.Round(float64(d)/float64(time.Microsecond)) / 1000
}

// Truncate shortens an error detail to the 200 characters the protocol
// allows.
func Truncate(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

// Resolved is the destination a module must connect to.
type Resolved struct {
	Addr      netip.Addr
	IPVersion int // 4 or 6
	// DNSMs is the time the lookup took, 0 for an IP literal.
	DNSMs float64
}

// Network returns the Go network name for the resolved family, e.g.
// Network("tcp") is "tcp4" or "tcp6".
func (r Resolved) Network(proto string) string {
	if r.IPVersion == 6 {
		return proto + "6"
	}
	return proto + "4"
}

// ResolveTarget resolves the target through env.Guard and picks the address
// to measure. target.IPVersion pins the family; 0 means "either, prefer what
// the node has". On failure it returns a failed result with ErrorClass and
// ErrorDetail set; the module adds its typed detail and duration.
func ResolveTarget(ctx context.Context, env *Env, target protocol.Target) (Resolved, *protocol.Result) {
	return ResolveHost(ctx, env, target.Host, target.IPVersion)
}

// ResolveHost is ResolveTarget for a host that is not the task target itself,
// such as a redirect destination.
func ResolveHost(ctx context.Context, env *Env, host string, ipVersion int) (Resolved, *protocol.Result) {
	// With both flags false the families were never discovered (tests, early
	// start): do not filter then.
	known := env.HasIPv4 || env.HasIPv6
	if known {
		if ipVersion == 4 && !env.HasIPv4 {
			r := Fail(protocol.ErrLocalNetwork, "node has no IPv4 connectivity")
			return Resolved{}, &r
		}
		if ipVersion == 6 && !env.HasIPv6 {
			r := Fail(protocol.ErrLocalNetwork, "node has no IPv6 connectivity")
			return Resolved{}, &r
		}
	}
	start := time.Now()
	addrs, err := env.Guard.Resolve(ctx, host, ipVersion)
	elapsed := time.Since(start)
	if err != nil {
		r := Fail(ClassifyResolveError(err), ErrorDetail(err))
		return Resolved{}, &r
	}
	var pick netip.Addr
	for _, a := range addrs {
		if known && ((a.Is4() && !env.HasIPv4) || (a.Is6() && !env.HasIPv6)) {
			continue
		}
		pick = a
		break
	}
	if !pick.IsValid() {
		r := Fail(protocol.ErrNoAddress, "no address in a family this node can reach")
		return Resolved{}, &r
	}
	res := Resolved{Addr: pick, IPVersion: 4}
	if pick.Is6() {
		res.IPVersion = 6
	}
	if _, perr := netip.ParseAddr(strings.TrimSuffix(strings.Trim(host, "[]"), ".")); perr != nil {
		res.DNSMs = Ms(elapsed)
	}
	return res, nil
}

// ClassifyResolveError maps an error of Guard.Resolve to an error class.
func ClassifyResolveError(err error) protocol.ErrorClass {
	switch {
	case err == nil:
		return protocol.ErrNone
	case netguard.IsBlocked(err):
		return protocol.ErrBlockedByPolicy
	case errors.Is(err, netguard.ErrNoAddress):
		return protocol.ErrNoAddress
	}
	var de *net.DNSError
	if errors.As(err, &de) {
		switch {
		case de.IsNotFound:
			return protocol.ErrDNSNXDomain
		case de.IsTimeout:
			return protocol.ErrDNSTimeout
		case strings.Contains(de.Err, "server misbehaving"):
			return protocol.ErrDNSServFail
		}
		return protocol.ErrDNSOther
	}
	if IsTimeout(err) {
		return protocol.ErrDNSTimeout
	}
	return protocol.ErrDNSOther
}

// IsTimeout reports whether err is a deadline or a network timeout.
func IsTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// ClassifyNetError maps a socket error (dial, read, write) to an error class.
// It returns protocol.ErrNone for errors it does not recognize; the caller
// decides what an unknown error means in its phase.
func ClassifyNetError(err error) protocol.ErrorClass {
	switch {
	case err == nil:
		return protocol.ErrNone
	case netguard.IsBlocked(err):
		return protocol.ErrBlockedByPolicy
	case IsTimeout(err):
		return protocol.ErrTimeout
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if c := classifyErrno(errno); c != protocol.ErrNone {
			return c
		}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return protocol.ErrConnReset
	}
	return protocol.ErrNone
}

// ClassifyDialError classifies a failed connect to addr. On top of
// ClassifyNetError it tells "the network said unreachable" apart from "this
// node has no route at all" (protocol.ErrNoRoute) by asking the local routing
// table, which sends no packet.
func ClassifyDialError(ctx context.Context, env *Env, addr netip.Addr, err error) protocol.ErrorClass {
	class := ClassifyNetError(err)
	switch class {
	case protocol.ErrNetUnreachable, protocol.ErrHostUnreachable:
		if !HasLocalRoute(env, addr) {
			return protocol.ErrNoRoute
		}
	case protocol.ErrNone:
		return protocol.ErrInternal
	}
	return class
}

// HasLocalRoute reports whether the local routing table has a route to addr.
// It connects a UDP socket, which selects a route and a source address but
// sends nothing. The destination still passes the Guard.
func HasLocalRoute(env *Env, addr netip.Addr) bool {
	network := "udp4"
	if addr.Is6() {
		network = "udp6"
	}
	conn, err := env.Guard.Dialer(time.Second).Dial(network, netip.AddrPortFrom(addr, 9).String())
	if err != nil {
		c := ClassifyNetError(err)
		return c != protocol.ErrNetUnreachable && c != protocol.ErrHostUnreachable
	}
	conn.Close()
	return true
}

// ErrorDetail renders an error for Result.ErrorDetail: short, one line, at
// most 200 characters.
func ErrorDetail(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, err.Error())
	return Truncate(s)
}

// CountingConn wraps a connection and counts the bytes that cross it, for
// traffic accounting.
type CountingConn struct {
	net.Conn
	sent, received atomic.Int64
}

// NewCountingConn wraps c.
func NewCountingConn(c net.Conn) *CountingConn { return &CountingConn{Conn: c} }

func (c *CountingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.received.Add(int64(n))
	return n, err
}

func (c *CountingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.sent.Add(int64(n))
	return n, err
}

// Sent returns the bytes written so far.
func (c *CountingConn) Sent() int64 { return c.sent.Load() }

// Received returns the bytes read so far.
func (c *CountingConn) Received() int64 { return c.received.Load() }

// TCPOverheadBytes estimates the header bytes of a short TCP connection
// (handshake and teardown) that a CountingConn does not see.
func TCPOverheadBytes(ipVersion int) (sent, received int64) {
	if ipVersion == 6 {
		return 224, 152
	}
	return 164, 112
}
