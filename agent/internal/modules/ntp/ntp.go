// Package ntp implements the NTP measurement module: an SNTP client exchange
// (RFC 5905 packet format, RFC 4330 client behaviour) with the task target on
// UDP port 123.
//
// Up to NTPMaxSamples exchanges are made and the one with the lowest round
// trip delay is reported, because it has the smallest offset error. A run
// succeeds when at least one valid server reply arrived. Whether the server
// claims to be synchronized is reported separately in Synchronized.
//
// A kiss-of-death packet (stratum 0, codes such as RATE or DENY) ends the run
// at once with ntp_kiss_of_death: the server asks to back off, and the module
// sends nothing more in that run. The controller decides about the schedule.
//
// The transmit timestamp of each request is a random 64-bit value instead of
// the local time. The server must echo it as origin timestamp; replies that do
// not are discarded, which defeats off-path spoofing and does not reveal the
// node's clock.
package ntp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	defaultPort    = 123
	defaultTimeout = 5 * time.Second
	packetSize     = 48
	// sampleGap separates two requests of one run. Servers treat faster
	// bursts as abuse.
	sampleGap        = 250 * time.Millisecond
	maxSampleTimeout = 3 * time.Second
	// eraSeconds is the offset between the NTP epoch (1900) and the Unix
	// epoch (1970).
	eraSeconds = 2208988800

	modeClient = 3
	modeServer = 4
	version    = 4
)

// Module is the NTP measurement module.
type Module struct{}

func init() { measure.Register(&Module{}) }

type config struct {
	samples int
	port    int
}

func parse(target protocol.Target, raw []byte) (config, error) {
	var p protocol.NTPParams
	if err := modutil.DecodeParams(raw, &p); err != nil {
		return config{}, err
	}
	if err := modutil.CheckHostSyntax(target.Host); err != nil {
		return config{}, err
	}
	if err := modutil.CheckIPVersion(target.IPVersion); err != nil {
		return config{}, err
	}
	c := config{samples: p.Samples, port: target.Port}
	if c.samples == 0 {
		c.samples = 1
	}
	if c.samples < 1 || c.samples > protocol.NTPMaxSamples {
		return config{}, fmt.Errorf("samples %d outside 1..%d", p.Samples, protocol.NTPMaxSamples)
	}
	if c.port == 0 {
		c.port = defaultPort
	}
	if c.port < 1 || c.port > 65535 {
		return config{}, fmt.Errorf("port %d out of range", c.port)
	}
	if !target.Anchor && !slices.Contains(protocol.AllowedPorts[protocol.TypeNTP], c.port) {
		return config{}, fmt.Errorf("port %d is not an allowed NTP port", c.port)
	}
	return c, nil
}

// Type implements measure.Module.
func (*Module) Type() protocol.MeasurementType { return protocol.TypeNTP }

// Validate implements measure.Module.
func (*Module) Validate(target protocol.Target, params json.RawMessage) error {
	_, err := parse(target, params)
	return err
}

// Cost implements measure.Module: one 48-byte datagram each way per sample,
// counted with IPv6 and UDP headers. Packets is the number of requests.
func (*Module) Cost(target protocol.Target, params json.RawMessage) measure.Cost {
	c, err := parse(target, params)
	if err != nil {
		return measure.Cost{}
	}
	return measure.Cost{Bytes: int64(c.samples) * 2 * (packetSize + 48), Packets: c.samples}
}

// Available implements measure.Module. NTP needs an ordinary UDP socket.
func (*Module) Available(context.Context, *measure.Env) (bool, string) { return true, "" }

// sample is one valid exchange.
type sample struct {
	reply  reply
	offset time.Duration
	delay  time.Duration
}

// Run implements measure.Module.
func (*Module) Run(ctx context.Context, env *measure.Env, req measure.Request) (res protocol.Result) {
	start := time.Now()
	detail := &protocol.NTPResult{}
	res.NTP = detail
	defer func() {
		if r := recover(); r != nil {
			modutil.Fail(&res, protocol.ErrInternal, "panic in ntp module")
		}
		res.DurationMs = modutil.Ms(time.Since(start))
	}()

	cfg, err := parse(req.Target, req.Params)
	if err != nil {
		modutil.Fail(&res, protocol.ErrInvalidParams, err.Error())
		return res
	}
	if env == nil || env.Guard == nil {
		modutil.Fail(&res, protocol.ErrInternal, "no guard configured")
		return res
	}
	if err := env.Guard.CheckPort(protocol.TypeNTP, cfg.port, req.Target.Anchor); err != nil {
		modutil.Fail(&res, protocol.ErrBlockedByPolicy, err.Error())
		return res
	}
	now := env.Now
	if now == nil {
		now = time.Now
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

	conn, err := modutil.DialUDP(ctx, env.Guard, netip.AddrPortFrom(addr, uint16(cfg.port)))
	if err != nil {
		modutil.Fail(&res, modutil.Classify(err, protocol.ErrInternal), "udp socket: "+err.Error())
		return res
	}
	defer func() {
		res.BytesSent, res.BytesReceived = conn.BytesSent(), conn.BytesReceived()
		conn.Close()
	}()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	var (
		best      *sample
		lastClass = protocol.ErrTimeout
		lastText  = "no reply before the deadline"
		discarded int
	)
	for i := 0; i < cfg.samples; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(sampleGap):
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 || ctx.Err() != nil {
			break
		}
		// Split what is left evenly, so one lost reply cannot use up the
		// budget of the samples after it.
		wait := min(remaining/time.Duration(cfg.samples-i), maxSampleTimeout)
		s, kiss, n, err := exchange(conn, now, time.Now().Add(wait))
		discarded += n
		if kiss != nil {
			fill(detail, *kiss, 0, 0)
			modutil.Fail(&res, protocol.ErrNTPKissOfDeath, "kiss code "+kiss.referenceID())
			return res
		}
		if err != nil {
			lastClass = modutil.Classify(err, protocol.ErrInternal)
			lastText = err.Error()
			if modutil.IsRefused(err) {
				// ICMP port unreachable; Windows reports it as a reset.
				lastClass = protocol.ErrConnRefused
			}
			if lastClass == protocol.ErrTimeout {
				lastText = "no reply before the deadline"
				continue
			}
			break // a socket error will not get better with the next sample
		}
		if best == nil || s.delay < best.delay {
			best = s
		}
	}
	if best == nil {
		if discarded > 0 {
			lastText = fmt.Sprintf("%s, %d invalid replies discarded", lastText, discarded)
		}
		modutil.Fail(&res, lastClass, lastText)
		return res
	}
	fill(detail, best.reply, best.offset, best.delay)
	res.Success = true
	return res
}

func fill(d *protocol.NTPResult, r reply, offset, delay time.Duration) {
	d.Stratum = r.stratum
	d.OffsetMs = modutil.Ms(offset)
	d.DelayMs = modutil.Ms(delay)
	d.RootDelayMs = modutil.Ms(r.rootDelay)
	d.RootDispMs = modutil.Ms(r.rootDispersion)
	d.ReferenceID = r.referenceID()
	d.Leap = r.leap
	d.Version = r.version
	d.Synchronized = r.leap != 3 && r.stratum >= 1 && r.stratum <= 15
}

// exchange sends one request and waits for the matching reply. It returns a
// valid sample, or a kiss-of-death reply, or an error. discarded counts
// datagrams that were not a valid answer to this request.
func exchange(conn *modutil.UDPConn, now func() time.Time, deadline time.Time) (s *sample, kiss *reply, discarded int, err error) {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, nil, 0, errors.New("no random source")
	}
	_ = conn.SetDeadline(deadline)
	t1 := now()
	mono := time.Now()
	if _, err := conn.Write(buildRequest(nonce)); err != nil {
		return nil, nil, 0, err
	}
	buf := make([]byte, 1024)
	for {
		n, err := conn.Read(buf)
		elapsed := time.Since(mono)
		if err != nil {
			return nil, nil, discarded, err
		}
		r, err := parseReply(buf[:n])
		// The origin check comes before everything else, kiss codes
		// included: a forged RATE must not be able to silence a node.
		if err != nil || r.origin != nonce || r.mode != modeServer {
			discarded++
			continue
		}
		if r.stratum == 0 {
			return nil, &r, discarded, nil
		}
		if r.transmit.IsZero() || r.receive.IsZero() {
			discarded++
			continue
		}
		t4 := t1.Add(elapsed)
		// RFC 5905 section 8: offset = ((T2-T1)+(T3-T4))/2,
		// delay = (T4-T1)-(T3-T2).
		offset := (r.receive.Sub(t1) + r.transmit.Sub(t4)) / 2
		delay := max(elapsed-r.transmit.Sub(r.receive), 0)
		return &sample{reply: r, offset: offset, delay: delay}, nil, discarded, nil
	}
}

// buildRequest returns a client request: LI 0, VN 4, mode 3, everything else
// zero except the transmit timestamp, which carries the nonce.
func buildRequest(nonce [8]byte) []byte {
	b := make([]byte, packetSize)
	b[0] = version<<3 | modeClient
	copy(b[40:48], nonce[:])
	return b
}

// reply is a decoded server packet.
type reply struct {
	leap, version, mode, stratum int
	rootDelay, rootDispersion    time.Duration
	refID                        [4]byte
	origin                       [8]byte
	receive, transmit            time.Time
}

var errShort = errors.New("packet shorter than an NTP header")

func parseReply(b []byte) (reply, error) {
	if len(b) < packetSize {
		return reply{}, errShort
	}
	r := reply{
		leap:           int(b[0] >> 6),
		version:        int(b[0] >> 3 & 0x7),
		mode:           int(b[0] & 0x7),
		stratum:        int(b[1]),
		rootDelay:      shortDuration(binary.BigEndian.Uint32(b[4:8])),
		rootDispersion: shortDuration(binary.BigEndian.Uint32(b[8:12])),
		receive:        timestamp(binary.BigEndian.Uint64(b[32:40])),
		transmit:       timestamp(binary.BigEndian.Uint64(b[40:48])),
	}
	copy(r.refID[:], b[12:16])
	copy(r.origin[:], b[24:32])
	if r.version < 1 || r.version > 4 {
		return reply{}, fmt.Errorf("unsupported NTP version %d", r.version)
	}
	return r, nil
}

// shortDuration converts the 16.16 fixed point "NTP short" format.
func shortDuration(v uint32) time.Duration {
	return time.Duration(uint64(v) * uint64(time.Second) >> 16)
}

// timestamp converts a 64-bit NTP timestamp. Zero means "not set". Values
// with the top bit clear belong to era 1, which starts in February 2036.
func timestamp(v uint64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	sec := int64(v >> 32)
	frac := v & 0xffffffff
	if sec&0x80000000 == 0 {
		sec += 1 << 32
	}
	nsec := int64(frac * uint64(time.Second) >> 32)
	return time.Unix(sec-eraSeconds, nsec).UTC()
}

// referenceID renders the reference identifier: an ASCII code for stratum 0
// (kiss code) and stratum 1 (clock source), otherwise the four bytes in
// dotted form (the IPv4 address of the upstream server, or a hash for IPv6).
func (r reply) referenceID() string {
	if r.stratum <= 1 {
		out := make([]byte, 0, 4)
		for _, c := range r.refID {
			if c == 0 {
				break
			}
			if c < 0x20 || c > 0x7e {
				return fmt.Sprintf("%d.%d.%d.%d", r.refID[0], r.refID[1], r.refID[2], r.refID[3])
			}
			out = append(out, c)
		}
		return string(out)
	}
	return fmt.Sprintf("%d.%d.%d.%d", r.refID[0], r.refID[1], r.refID[2], r.refID[3])
}
