// Package throughput measures bandwidth against a NetPulse throughput
// endpoint (docs/architecture/throughput.md).
//
// It is not a download client. The far end is a target that is an anchor and
// whose host the signed plan lists, reached over HTTPS on port 443 with a
// verified certificate. Before any volume moves, every connection asks the
// handshake route and requires the marker header and the echo of a fresh
// nonce, so a server that is not a NetPulse endpoint gets a few hundred
// bytes. The budget gate of the agent (measure.Env.Throughput) admits every
// test and caps its bytes; every connection is dialed through the Guard.
package throughput

import (
	"context"
	"crypto/rand"
	stdtls "crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	mrand "math/rand/v2"
	"net"
	nethttp "net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

func init() { measure.Register(Module{}) }

const (
	maxHeaderBytes    = 16 << 10
	maxAnswerBytes    = 4 << 10
	readBuffer        = 64 << 10
	fallbackUserAgent = "NetPulse-Agent"

	phaseDNS      = "dns"
	phaseConnect  = "connect"
	phaseTLS      = "tls"
	phaseHello    = "hello"
	phaseTransfer = "transfer"

	limitedBytes = "bytes"
	limitedTime  = "time"
)

// Module is the throughput module.
type Module struct {
	// Roots replaces the system trust store. nil in the registered module,
	// set by tests that run against a local CA.
	Roots *x509.CertPool
}

// Type implements measure.Module.
func (Module) Type() protocol.MeasurementType { return protocol.TypeThroughput }

type config struct {
	download bool
	duration time.Duration
	maxBytes int64
	streams  int
	version  string // "", "1.1", "2"
	port     int
}

func decode(target protocol.Target, raw json.RawMessage) (config, error) {
	var p protocol.ThroughputParams
	var c config
	if err := measure.DecodeParams(raw, &p); err != nil {
		return c, err
	}
	if err := measure.CheckTarget(target); err != nil {
		return c, err
	}
	if !target.Anchor {
		return c, errors.New("target: throughput measurements need an anchor target")
	}
	if _, err := netip.ParseAddr(strings.Trim(target.Host, "[]")); err == nil {
		return c, errors.New("target: a throughput endpoint is named by host name, not by address")
	}
	switch p.Direction {
	case "download":
		c.download = true
	case "upload":
	default:
		return c, fmt.Errorf("params: direction %q (download or upload)", p.Direction)
	}
	switch {
	case p.DurationSec == 0:
		c.duration = protocol.ThroughputDefaultSec * time.Second
	case p.DurationSec > 0 && p.DurationSec <= protocol.ThroughputMaxSec:
		c.duration = time.Duration(p.DurationSec) * time.Second
	default:
		return c, fmt.Errorf("params: duration_sec %d outside 1..%d", p.DurationSec, protocol.ThroughputMaxSec)
	}
	switch {
	case p.MaxBytes == 0:
		c.maxBytes = protocol.ThroughputDefaultSize
	case p.MaxBytes > 0 && p.MaxBytes <= protocol.ThroughputMaxBytes:
		c.maxBytes = p.MaxBytes
	default:
		return c, fmt.Errorf("params: max_bytes %d outside 1..%d", p.MaxBytes, protocol.ThroughputMaxBytes)
	}
	switch {
	case p.Streams == 0:
		c.streams = 1
	case p.Streams > 0 && p.Streams <= protocol.ThroughputMaxStreams:
		c.streams = p.Streams
	default:
		return c, fmt.Errorf("params: streams %d outside 1..%d", p.Streams, protocol.ThroughputMaxStreams)
	}
	switch p.HTTPVersion {
	case "", "1.1", "2":
		c.version = p.HTTPVersion
	default:
		return c, fmt.Errorf("params: http_version %q (1.1 or 2)", p.HTTPVersion)
	}
	c.port = target.Port
	if c.port == 0 {
		c.port = protocol.ThroughputPort
	}
	if !netguard.PortPlausible(protocol.TypeThroughput, c.port, target.Anchor) {
		return c, fmt.Errorf("target: port %d", c.port)
	}
	return c, nil
}

// Validate implements measure.Module.
func (Module) Validate(target protocol.Target, params json.RawMessage) error {
	_, err := decode(target, params)
	return err
}

// Cost implements measure.Module. The gate lowers the real cap further.
func (Module) Cost(target protocol.Target, params json.RawMessage) measure.Cost {
	c, err := decode(target, params)
	if err != nil {
		return measure.Cost{Bytes: protocol.ThroughputDefaultSize, Packets: protocol.ThroughputDefaultSize / 1400}
	}
	over := int64(c.streams) * (16 << 10)
	return measure.Cost{Bytes: c.maxBytes + over, Packets: int((c.maxBytes + over) / 1400)}
}

// Available implements measure.Module.
func (Module) Available(context.Context, *measure.Env) (bool, string) { return true, "" }

// stream is one connection of a test.
type stream struct {
	m    Module
	env  *measure.Env
	cfg  config
	host string
	base string // https://host[:port]
	dst  measure.Resolved
	tok  string
	tr   *nethttp.Transport

	mu       sync.Mutex
	conns    []*measure.CountingConn
	raws     []net.Conn
	connect  time.Duration
	tlsStart time.Time
	tlsDur   time.Duration
	tlsOK    bool
	proto    string // HTTP version of the handshake answer
	dialErr  error
	retrans  *int64
	firstPay time.Time
	lastPay  time.Time
	bytes    int64
	ttfb     time.Duration
	limited  string
	answer   int64 // bytes the endpoint confirmed (upload), -1 unknown
}

// outcome of one stream.
type outcome struct {
	class      protocol.ErrorClass
	detail     string
	phase      string
	retryAfter time.Duration
}

func (o outcome) failed() bool { return o.class != protocol.ErrNone }

func newNonce() string {
	var b [18]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func (s *stream) transport() *nethttp.Transport {
	dialer := s.env.Guard.DialerFor(protocol.TypeThroughput, true, 0)
	var protocols nethttp.Protocols
	switch s.cfg.version {
	case "1.1":
		protocols.SetHTTP1(true)
	case "2":
		protocols.SetHTTP2(true)
	default:
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)
	}
	return &nethttp.Transport{
		Proxy: nil, // a measurement never goes through a proxy
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			// The connection goes to the address that was resolved and
			// checked; the dialer checks address and port again.
			start := time.Now()
			c, err := dialer.DialContext(ctx, s.dst.Network("tcp"), netip.AddrPortFrom(s.dst.Addr, uint16(s.cfg.port)).String())
			s.mu.Lock()
			defer s.mu.Unlock()
			if err != nil {
				s.dialErr = err
				return nil, err
			}
			if s.connect == 0 {
				s.connect = time.Since(start)
			}
			cc := measure.NewCountingConn(c)
			s.conns = append(s.conns, cc)
			s.raws = append(s.raws, c)
			return cc, nil
		},
		TLSClientConfig:        &stdtls.Config{RootCAs: s.m.Roots, MinVersion: stdtls.VersionTLS12, ServerName: s.host},
		Protocols:              &protocols,
		DisableCompression:     true,
		MaxConnsPerHost:        1,
		MaxIdleConnsPerHost:    1,
		IdleConnTimeout:        30 * time.Second,
		MaxResponseHeaderBytes: maxHeaderBytes,
	}
}

func (s *stream) request(ctx context.Context, method, path string, body io.Reader, nonce string) (*nethttp.Request, error) {
	req, err := nethttp.NewRequestWithContext(ctx, method, s.base+path, body)
	if err != nil {
		return nil, err
	}
	ua := s.env.UserAgent
	if ua == "" {
		ua = fallbackUserAgent
	}
	req.Header = nethttp.Header{
		"User-Agent":                   {ua},
		"Accept":                       {"*/*"},
		"Authorization":                {"Bearer " + s.tok},
		protocol.HeaderThroughputNonce: {nonce},
		"Cache-Control":                {"no-store"},
		"Accept-Encoding":              {"identity"},
	}
	return req, nil
}

// checkAnswer verifies that the far end speaks the throughput protocol and
// accepted the request.
func checkAnswer(resp *nethttp.Response, nonce string, want int) outcome {
	if resp.Header.Get(protocol.HeaderThroughput) != protocol.ThroughputMarker || resp.Header.Get(protocol.HeaderThroughputNonce) != nonce {
		return outcome{class: protocol.ErrBlockedByPolicy, detail: fmt.Sprintf("the far end is not a NetPulse throughput endpoint (status %d)", resp.StatusCode)}
	}
	if resp.StatusCode != want {
		o := outcome{class: protocol.ErrHTTPStatus, detail: fmt.Sprintf("status %d", resp.StatusCode)}
		if resp.StatusCode == nethttp.StatusTooManyRequests || resp.StatusCode == nethttp.StatusServiceUnavailable {
			if n, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && n > 0 {
				o.retryAfter = time.Duration(min(n, 86400)) * time.Second
			}
			o.detail = fmt.Sprintf("status %d: the throughput endpoint is busy", resp.StatusCode)
		}
		return o
	}
	return outcome{}
}

// hello runs the handshake on the stream's connection.
func (s *stream) hello(ctx context.Context) outcome {
	nonce := newNonce()
	var sent, first time.Time
	trace := &httptrace.ClientTrace{
		TLSHandshakeStart: func() {
			s.mu.Lock()
			s.tlsStart = time.Now()
			s.mu.Unlock()
		},
		TLSHandshakeDone: func(_ stdtls.ConnectionState, err error) {
			s.mu.Lock()
			if !s.tlsStart.IsZero() {
				s.tlsDur = time.Since(s.tlsStart)
			}
			s.tlsOK = err == nil
			s.mu.Unlock()
		},
		WroteRequest:         func(httptrace.WroteRequestInfo) { sent = time.Now() },
		GotFirstResponseByte: func() { first = time.Now() },
	}
	req, err := s.request(httptrace.WithClientTrace(ctx, trace), nethttp.MethodGet, protocol.ThroughputPathHello, nil, nonce)
	if err != nil {
		return outcome{class: protocol.ErrInternal, detail: "request does not build", phase: phaseHello}
	}
	resp, err := s.tr.RoundTrip(req)
	if err != nil {
		return s.connError(ctx, err, phaseHello)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxAnswerBytes))
	resp.Body.Close()
	s.mu.Lock()
	if !sent.IsZero() && !first.IsZero() {
		s.ttfb = first.Sub(sent)
	}
	s.proto = "1.1"
	if resp.ProtoMajor == 2 {
		s.proto = "2"
	}
	s.mu.Unlock()
	if s.cfg.version == "2" && resp.ProtoMajor != 2 {
		return outcome{class: protocol.ErrHTTPProtocol, detail: "the endpoint did not speak HTTP/2", phase: phaseHello}
	}
	o := checkAnswer(resp, nonce, nethttp.StatusNoContent)
	o.phase = phaseHello
	return o
}

// connError classifies an error of a round trip.
func (s *stream) connError(ctx context.Context, err error, phase string) outcome {
	s.mu.Lock()
	connected, derr, tlsOK := len(s.conns) > 0, s.dialErr, s.tlsOK
	s.mu.Unlock()
	switch {
	case !connected:
		if derr != nil {
			err = derr
		}
		return outcome{class: measure.ClassifyDialError(ctx, s.env, s.dst.Addr, err), detail: measure.ErrorDetail(err), phase: phaseConnect}
	case !tlsOK:
		return outcome{class: classifyTLS(err), detail: measure.ErrorDetail(err), phase: phaseTLS}
	}
	return outcome{class: classifyExchange(err), detail: measure.ErrorDetail(err), phase: phase}
}

// pay records payload bytes moved at t.
func (s *stream) pay(n int64, t time.Time) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	if s.firstPay.IsZero() {
		s.firstPay = t
	}
	s.lastPay = t
	s.bytes += n
	s.mu.Unlock()
}

// download fetches up to limit bytes until stop.
func (s *stream) download(ctx context.Context, limit int64, stop time.Time) outcome {
	nonce := newNonce()
	tctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// At the time cap the retransmit counters are read before the request
	// is cancelled, which may close the connection.
	timer := time.AfterFunc(time.Until(stop), func() {
		s.snapRetransmits()
		cancel()
	})
	defer timer.Stop()
	req, err := s.request(tctx, nethttp.MethodGet, protocol.ThroughputPathDownload+"?bytes="+strconv.FormatInt(limit, 10), nil, nonce)
	if err != nil {
		return outcome{class: protocol.ErrInternal, detail: "request does not build", phase: phaseTransfer}
	}
	resp, err := s.tr.RoundTrip(req)
	if err != nil {
		if ctx.Err() == nil && !time.Now().Before(stop) {
			s.limited = limitedTime
			return outcome{}
		}
		return s.connError(ctx, err, phaseTransfer)
	}
	defer func() {
		s.snapRetransmits()
		resp.Body.Close()
	}()
	if o := checkAnswer(resp, nonce, nethttp.StatusOK); o.failed() {
		o.phase = phaseTransfer
		return o
	}
	buf := make([]byte, readBuffer)
	var got int64
	for got < limit {
		n, rerr := resp.Body.Read(buf[:min(int64(len(buf)), limit-got)])
		got += int64(n)
		s.pay(int64(n), time.Now())
		if rerr == nil {
			continue
		}
		switch {
		case errors.Is(rerr, io.EOF):
			if got < limit {
				return outcome{class: protocol.ErrHTTPProtocol, detail: fmt.Sprintf("the endpoint ended the stream after %d of %d bytes", got, limit), phase: phaseTransfer}
			}
		case ctx.Err() == nil && !time.Now().Before(stop):
			s.limited = limitedTime
			return outcome{}
		default:
			return outcome{class: classifyExchange(rerr), detail: measure.ErrorDetail(rerr), phase: phaseTransfer}
		}
	}
	s.limited = limitedBytes
	return outcome{}
}

// payload is the body of an upload: incompressible bytes, until the limit or
// the stop time, whichever comes first.
type payload struct {
	s     *stream
	rng   *mrand.ChaCha8
	left  int64
	stop  time.Time
	timed bool
}

func (p *payload) Read(b []byte) (int, error) {
	if p.left <= 0 {
		return 0, io.EOF
	}
	now := time.Now()
	if !now.Before(p.stop) {
		p.timed = true
		return 0, io.EOF
	}
	n := int(min(int64(len(b)), p.left, readBuffer))
	_, _ = p.rng.Read(b[:n])
	p.left -= int64(n)
	p.s.pay(int64(n), now)
	return n, nil
}

// upload sends up to limit bytes until stop.
func (s *stream) upload(ctx context.Context, limit int64, stop time.Time) outcome {
	nonce := newNonce()
	var seed [32]byte
	_, _ = rand.Read(seed[:])
	body := &payload{s: s, rng: mrand.NewChaCha8(seed), left: limit, stop: stop}
	req, err := s.request(ctx, nethttp.MethodPost, protocol.ThroughputPathUpload, body, nonce)
	if err != nil {
		return outcome{class: protocol.ErrInternal, detail: "request does not build", phase: phaseTransfer}
	}
	req.ContentLength = -1 // chunked: the body may end early at the time cap
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := s.tr.RoundTrip(req)
	if err != nil {
		return s.connError(ctx, err, phaseTransfer)
	}
	defer func() {
		s.snapRetransmits()
		resp.Body.Close()
	}()
	answered := time.Now()
	if o := checkAnswer(resp, nonce, nethttp.StatusOK); o.failed() {
		o.phase = phaseTransfer
		return o
	}
	var a protocol.ThroughputUploadAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswerBytes)).Decode(&a); err != nil || a.Bytes < 0 {
		return outcome{class: protocol.ErrHTTPProtocol, detail: "the endpoint's answer does not parse", phase: phaseTransfer}
	}
	s.mu.Lock()
	// The transfer ends when the endpoint confirmed what it received. It
	// counts what arrived, not what was handed to the connection.
	s.lastPay = answered
	s.answer = a.Bytes
	s.bytes = min(s.bytes, a.Bytes)
	s.mu.Unlock()
	if body.timed {
		s.limited = limitedTime
	} else {
		s.limited = limitedBytes
	}
	return outcome{}
}

// Run implements measure.Module.
func (m Module) Run(ctx context.Context, env *measure.Env, req measure.Request) protocol.Result {
	start := time.Now()
	cfg, err := decode(req.Target, req.Params)
	if err != nil {
		return measure.Fail(protocol.ErrInvalidParams, measure.ErrorDetail(err))
	}
	if env.Throughput == nil {
		return measure.Fail(protocol.ErrLocalLimit, "throughput measurements are not enabled on this node")
	}
	host := strings.ToLower(strings.TrimSuffix(req.Target.Host, "."))
	adm, class, why := env.Throughput.Admit(host, cfg.maxBytes)
	if class != protocol.ErrNone {
		return measure.Fail(class, why)
	}
	detail := &protocol.ThroughputResult{HTTPVersion: "", Streams: cfg.streams, Direction: "upload"}
	if cfg.download {
		detail.Direction = "download"
	}
	var (
		res        protocol.Result
		streams    []*stream
		retryAfter time.Duration
	)
	finish := func(o outcome) protocol.Result {
		r := protocol.Result{Success: !o.failed()}
		if o.failed() {
			r = measure.Fail(o.class, o.detail)
			detail.FailedPhase = o.phase
		}
		r.IPVersion, r.ResolvedIP = res.IPVersion, res.ResolvedIP
		var first, last time.Time
		for i, s := range streams {
			s.tr.CloseIdleConnections()
			s.mu.Lock()
			for _, c := range s.conns {
				sent, recv := measure.TCPOverheadBytes(s.dst.IPVersion)
				r.BytesSent += c.Sent() + sent
				r.BytesReceived += c.Received() + recv
			}
			detail.Bytes += s.bytes
			if !s.firstPay.IsZero() && (first.IsZero() || s.firstPay.Before(first)) {
				first = s.firstPay
			}
			if s.lastPay.After(last) {
				last = s.lastPay
			}
			if s.retrans != nil {
				if detail.TCPRetransmits == nil {
					detail.TCPRetransmits = new(int64)
				}
				*detail.TCPRetransmits += *s.retrans
			}
			if s.limited == limitedTime || detail.LimitedBy == "" {
				detail.LimitedBy = s.limited
			}
			if i == 0 {
				detail.ConnectMs = measure.Ms(s.connect)
				if s.tlsOK {
					detail.TLSMs = measure.Ms(s.tlsDur)
				}
				detail.TTFBMs = measure.Ms(s.ttfb)
			}
			s.mu.Unlock()
		}
		if !first.IsZero() && last.After(first) {
			detail.TransferMs = measure.Ms(last.Sub(first))
			if r.Success && detail.Bytes > 0 {
				detail.Mbps = math.Round(float64(detail.Bytes)*8/detail.TransferMs/1000*1000) / 1000
			}
		}
		if r.Success && (detail.Bytes == 0 || detail.TransferMs <= 0) {
			r = measure.Fail(protocol.ErrHTTPProtocol, "no payload moved")
			detail.FailedPhase = phaseTransfer
			r.IPVersion, r.ResolvedIP = res.IPVersion, res.ResolvedIP
		}
		if !r.Success {
			detail.Mbps = 0
		}
		r.Throughput = detail
		r.DurationMs = measure.Ms(time.Since(start))
		// A refusal of the agent itself is not the endpoint's fault and
		// does not count toward the backoff.
		failed := !r.Success && r.ErrorClass != protocol.ErrLocalLimit && r.ErrorClass != protocol.ErrInvalidParams
		env.Throughput.Done(r.BytesSent+r.BytesReceived, failed, retryAfter)
		return r
	}

	if err := env.Guard.CheckPort(protocol.TypeThroughput, cfg.port, true); err != nil {
		return finish(outcome{class: protocol.ErrBlockedByPolicy, detail: measure.ErrorDetail(err), phase: phaseConnect})
	}
	dst, failed := measure.ResolveHost(ctx, env, host, req.Target.IPVersion)
	if failed != nil {
		return finish(outcome{class: failed.ErrorClass, detail: failed.ErrorDetail, phase: phaseDNS})
	}
	res.IPVersion, res.ResolvedIP = dst.IPVersion, dst.Addr.String()
	base := (&url.URL{Scheme: "https", Host: host}).String()
	if cfg.port != protocol.ThroughputPort {
		base = (&url.URL{Scheme: "https", Host: net.JoinHostPort(host, strconv.Itoa(cfg.port))}).String()
	}
	per := max(adm.MaxBytes/int64(cfg.streams), 1)
	for range cfg.streams {
		s := &stream{m: m, env: env, cfg: cfg, host: host, base: base, dst: dst, tok: adm.Token, answer: -1}
		s.tr = s.transport()
		streams = append(streams, s)
	}

	// Phase 1: every connection proves the far end before volume moves.
	outs := make([]outcome, len(streams))
	var wg sync.WaitGroup
	for i, s := range streams {
		wg.Go(func() { outs[i] = s.hello(ctx) })
	}
	wg.Wait()
	for _, o := range outs {
		if o.failed() {
			retryAfter = max(retryAfter, o.retryAfter)
			return finish(o)
		}
	}
	detail.HTTPVersion = streams[0].httpVersion()

	// Phase 2: all streams transfer at once until the byte or time cap.
	stop := time.Now().Add(cfg.duration)
	for i, s := range streams {
		wg.Go(func() {
			if cfg.download {
				outs[i] = s.download(ctx, per, stop)
			} else {
				outs[i] = s.upload(ctx, per, stop)
			}
		})
	}
	wg.Wait()
	for _, o := range outs {
		if o.failed() {
			retryAfter = max(retryAfter, o.retryAfter)
			return finish(o)
		}
	}
	return finish(outcome{})
}

// httpVersion names the HTTP version the handshake was answered in.
func (s *stream) httpVersion() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proto
}

// snapRetransmits reads the retransmit counters of the stream's
// connections. A connection that is closed already keeps the last value.
func (s *stream) snapRetransmits() {
	s.mu.Lock()
	raws := append([]net.Conn(nil), s.raws...)
	s.mu.Unlock()
	if n := tcpRetransmits(raws); n != nil {
		s.mu.Lock()
		s.retrans = n
		s.mu.Unlock()
	}
}

// classifyTLS maps a failed handshake to an error class. The certificate is
// verified during the handshake: nothing is sent to a server that failed.
func classifyTLS(err error) protocol.ErrorClass {
	var (
		invalid  x509.CertificateInvalidError
		hostname x509.HostnameError
		unknown  x509.UnknownAuthorityError
		verify   *stdtls.CertificateVerificationError
	)
	switch {
	case errors.As(err, &invalid):
		if invalid.Reason == x509.Expired {
			return protocol.ErrTLSCertExpired
		}
		return protocol.ErrTLSCertInvalid
	case errors.As(err, &hostname):
		return protocol.ErrTLSHostname
	case errors.As(err, &unknown), errors.As(err, &verify):
		return protocol.ErrTLSCertInvalid
	}
	if c := measure.ClassifyNetError(err); c != protocol.ErrNone {
		return c
	}
	return protocol.ErrTLSHandshake
}

// classifyExchange maps an error while sending a request or reading an
// answer.
func classifyExchange(err error) protocol.ErrorClass {
	if strings.Contains(err.Error(), "server response headers exceeded") {
		return protocol.ErrResponseTooLarge
	}
	if c := measure.ClassifyNetError(err); c != protocol.ErrNone {
		return c
	}
	return protocol.ErrHTTPProtocol
}
