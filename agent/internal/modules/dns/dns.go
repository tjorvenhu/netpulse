// Package dns implements the DNS measurement module: one query to the task
// target over UDP, TCP, DNS over TLS, DNS over HTTPS or DNS over QUIC.
//
// The target is the server that is asked: a recursive resolver, or an
// authoritative server when Recursive is false. The module never talks to any
// other server. It does not follow referrals, does not walk zones and knows
// neither ANY nor zone transfers.
//
// # What success means
//
// A run succeeds when a well-formed response with the expected rcode arrived.
// The expected rcode is ExpectRCode, by default NOERROR. A reference name that
// is meant not to exist is therefore configured with ExpectRCode NXDOMAIN, and
// NXDOMAIN is then the success case. ExpectAnswers never decides success: it
// only feeds ExpectedMatch, because GeoDNS, CDNs and anycast legitimately
// answer differently per location.
//
// # DNSSEC
//
// The module is not a validator. With DNSSEC set it sends the DO bit and
// reports in DNSSECOK what the server claims:
//
//   - Recursive query: DNSSECOK is the AD flag, that is, "the resolver says it
//     validated the answer". Whether to believe that is a question of trust in
//     the resolver and the path to it.
//   - Non-recursive query to an authoritative server: DNSSECOK reports whether
//     RRSIG records came back in the answer or authority section. The
//     signatures are not verified.
//
// A SERVFAIL that carries an Extended DNS Error from the DNSSEC group
// (RFC 8914 codes 5 to 12) is classified as dnssec_bogus. A SERVFAIL without
// that hint stays dns_servfail; the module does not retry with CD to find out.
//
// # Timing
//
// ResolveMs covers everything from opening the socket to the last byte of the
// response: for TCP, DoT, DoH and DoQ that includes connection setup and the
// TLS or QUIC handshake, and for a truncated UDP answer the TCP retry. It is
// the time a cold client waits.
package dns

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"time"

	mdns "github.com/miekg/dns"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil"
	"github.com/tjorvenhu/netpulse/protocol"
)

const defaultTimeout = 5 * time.Second

// Module is the DNS measurement module.
type Module struct {
	// rootCAs replaces the system trust store. Tests only.
	rootCAs *x509.CertPool
}

func init() { measure.Register(&Module{}) }

// Type implements measure.Module.
func (*Module) Type() protocol.MeasurementType { return protocol.TypeDNS }

// Validate implements measure.Module.
func (*Module) Validate(target protocol.Target, params json.RawMessage) error {
	_, err := parse(target, params)
	return err
}

// Cost implements measure.Module. The numbers are upper estimates for one
// query including connection setup.
func (*Module) Cost(target protocol.Target, params json.RawMessage) measure.Cost {
	c, err := parse(target, params)
	if err != nil {
		return measure.Cost{}
	}
	switch c.transport {
	case transportTCP:
		return measure.Cost{Bytes: 6 << 10, Packets: 12}
	case transportDoT:
		return measure.Cost{Bytes: 12 << 10, Packets: 20}
	case transportDoH:
		return measure.Cost{Bytes: 16 << 10, Packets: 28}
	case transportDoQ:
		return measure.Cost{Bytes: 14 << 10, Packets: 16}
	default:
		// One query, one answer of at most ednsUDPSize, and the TCP retry a
		// truncated answer triggers.
		return measure.Cost{Bytes: 8 << 10, Packets: 14}
	}
}

// Available implements measure.Module. DNS needs nothing but ordinary
// sockets.
func (*Module) Available(context.Context, *measure.Env) (bool, string) { return true, "" }

// Run implements measure.Module.
func (m *Module) Run(ctx context.Context, env *measure.Env, req measure.Request) (res protocol.Result) {
	start := time.Now()
	detail := &protocol.DNSResult{}
	res.DNS = detail
	defer func() {
		if r := recover(); r != nil {
			modutil.Fail(&res, protocol.ErrInternal, "panic in dns module")
		}
		res.DurationMs = modutil.Ms(time.Since(start))
	}()

	cfg, err := parse(req.Target, req.Params)
	if err != nil {
		modutil.Fail(&res, protocol.ErrInvalidParams, err.Error())
		return res
	}
	detail.Transport = cfg.transport
	detail.QName = cfg.qname
	detail.QType = cfg.qtypeName

	if env == nil || env.Guard == nil {
		modutil.Fail(&res, protocol.ErrInternal, "no guard configured")
		return res
	}
	if err := env.Guard.CheckPort(protocol.TypeDNS, cfg.port, req.Target.Anchor); err != nil {
		modutil.Fail(&res, protocol.ErrBlockedByPolicy, err.Error())
		return res
	}
	// A resolver asked for a blocked name queries the name servers of
	// whoever opted out. A random label goes in front of the name, so
	// checking the name covers it.
	if err := env.Guard.CheckName(cfg.qname); err != nil {
		modutil.Fail(&res, protocol.ErrBlockedByPolicy, "qname: "+err.Error())
		return res
	}
	// A random label makes the resolver ask the zone's name servers every
	// time. Only the operator names zones where that is wanted, the
	// controller cannot.
	if cfg.randomPrefix && !inZone(cfg.qname, env.DNSReferenceZones) {
		modutil.Fail(&res, protocol.ErrBlockedByPolicy, "random_prefix: qname is not in a reference zone of this node (NETPULSE_DNS_REFERENCE_ZONES)")
		return res
	}

	deadline := modutil.Budget(ctx, req.Timeout, defaultTimeout)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	addr, class, err := modutil.PickAddr(ctx, env, req.Target)
	if err != nil {
		modutil.Fail(&res, class, "resolve target: "+err.Error())
		return res
	}
	res.IPVersion = modutil.IPVersion(addr)
	res.ResolvedIP = addr.String()
	dst := netip.AddrPortFrom(addr, uint16(cfg.port))

	x := &exchanger{env: env, cfg: cfg, dst: dst, deadline: deadline, rootCAs: m.rootCAs}
	detail.Server = dst.String()
	if cfg.transport == transportDoH {
		detail.Server = x.dohAuthority()
	}

	qname := cfg.qname
	if cfg.randomPrefix {
		label, err := randomLabel()
		if err != nil {
			modutil.Fail(&res, protocol.ErrInternal, "no random source")
			return res
		}
		if qname == "." {
			qname = label + "."
		} else {
			qname = label + "." + qname
		}
		detail.QName = qname
	}

	queryStart := time.Now()
	resp, size, rerr := x.exchange(ctx, qname)
	detail.ResolveMs = modutil.Ms(time.Since(queryStart))
	detail.Truncated = x.truncated
	detail.TCPFallback = x.tcpFallback
	res.BytesSent, res.BytesReceived = x.sent, x.recv
	if rerr != nil {
		modutil.Fail(&res, rerr.class, rerr.detail)
		return res
	}
	if resp == nil {
		modutil.Fail(&res, protocol.ErrDNSOther, "no usable response")
		return res
	}

	s := summarize(resp, cfg.qtype)
	detail.RCode = rcodeName(resp.Rcode)
	detail.AnswerCount = s.count
	detail.Answers = s.answers
	detail.MinTTL = s.minTTL
	detail.ResponseSz = size
	detail.AD = resp.AuthenticatedData
	if cfg.nsid {
		detail.NSID = nsid(resp)
	}
	if cfg.dnssec {
		ok := resp.AuthenticatedData
		if !cfg.recursive {
			ok = s.hasRRSIG
		}
		detail.DNSSECOK = &ok
	}
	if cfg.hasExpectation() {
		match := matchExpectation(cfg, resp.Rcode, s)
		detail.ExpectedMatch = &match
	}

	want := mdns.RcodeSuccess
	if cfg.expectRCode >= 0 {
		want = cfg.expectRCode
	}
	if resp.Rcode == want {
		res.Success = true
		return res
	}
	class, text := classifyRCode(resp, want)
	modutil.Fail(&res, class, text)
	return res
}

func rcodeName(rcode int) string {
	if s, ok := mdns.RcodeToString[rcode]; ok {
		return s
	}
	return fmt.Sprintf("RCODE%d", rcode)
}

// classifyRCode names the failure for a response whose rcode is not the
// expected one.
func classifyRCode(resp *mdns.Msg, want int) (protocol.ErrorClass, string) {
	text := fmt.Sprintf("rcode %s, expected %s", rcodeName(resp.Rcode), rcodeName(want))
	switch resp.Rcode {
	case mdns.RcodeNameError:
		return protocol.ErrDNSNXDomain, text
	case mdns.RcodeServerFailure:
		if code, ok := dnssecEDE(resp); ok {
			return protocol.ErrDNSSECBogus, fmt.Sprintf("%s, extended error %d (%s)", text, code, mdns.ExtendedErrorCodeToString[code])
		}
		return protocol.ErrDNSServFail, text
	case mdns.RcodeRefused:
		return protocol.ErrDNSRefused, text
	}
	return protocol.ErrDNSOther, text
}

// dnssecEDE returns the Extended DNS Error of the response if it says that
// DNSSEC validation failed (RFC 8914: 5 indeterminate, 6 bogus, 7 signature
// expired, 8 not yet valid, 9 DNSKEY missing, 10 RRSIGs missing, 11 no zone
// key bit, 12 NSEC missing).
func dnssecEDE(resp *mdns.Msg) (uint16, bool) {
	opt := resp.IsEdns0()
	if opt == nil {
		return 0, false
	}
	for _, o := range opt.Option {
		if ede, ok := o.(*mdns.EDNS0_EDE); ok && ede.InfoCode >= 5 && ede.InfoCode <= 12 {
			return ede.InfoCode, true
		}
	}
	return 0, false
}

// nsid returns the name server identifier of the response (RFC 5001). It is
// free-form bytes: printable ASCII is passed on as text, anything else as hex.
func nsid(resp *mdns.Msg) string {
	opt := resp.IsEdns0()
	if opt == nil {
		return ""
	}
	for _, o := range opt.Option {
		n, ok := o.(*mdns.EDNS0_NSID)
		if !ok || n.Nsid == "" {
			continue
		}
		out := n.Nsid
		if raw, err := hex.DecodeString(n.Nsid); err == nil && printable(raw) {
			out = string(raw)
		}
		if len(out) > 64 {
			out = out[:64]
		}
		return out
	}
	return ""
}

func printable(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return len(b) > 0
}

func randomLabel() (string, error) {
	var b [randomLabelLen / 2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return strings.ToLower(hex.EncodeToString(b[:])), nil
}
