// Package http implements the HTTP measurement over HTTP/1.1 and HTTP/2.
//
// It is deliberately not a general HTTP client: GET and HEAD only, no request
// body, no cookies, no credentials, two fixed headers. Redirects are followed
// by hand so that every hop is resolved, checked and dialed through the
// Guard. The response body is read up to a cap and discarded; nothing of it
// is kept. HTTP/3 is measured by the quic module.
package http

import (
	"context"
	stdtls "crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	nethttp "net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/tls"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

func init() { measure.Register(Module{}) }

const (
	defaultRedirects   = 3
	maxPathLen         = 2048
	maxHeaderBytes     = 64 << 10
	fallbackUserAgent  = "NetPulse-Agent"
	phaseDNS           = "dns"
	phaseConnect       = "connect"
	phaseTLS           = "tls"
	phaseRequest       = "request"
	phaseResponse      = "response"
	defaultExpectLower = 200
	defaultExpectUpper = 399
)

// Module is the HTTP module.
type Module struct {
	// Roots replaces the system trust store. It is nil in the registered
	// module and only set by tests that run against a local CA.
	Roots *x509.CertPool
}

// Type implements measure.Module.
func (Module) Type() protocol.MeasurementType { return protocol.TypeHTTP }

type config struct {
	scheme       string
	method       string
	path         *url.URL // path and query only
	version      string   // "", "1.1", "2"
	maxRedirects int      // 0 means do not follow
	maxBody      int64
	expect       []int
	sameHost     bool
	port         int
}

func defaultPort(scheme string) int {
	if scheme == "http" {
		return 80
	}
	return 443
}

func decode(target protocol.Target, raw json.RawMessage) (config, error) {
	var p protocol.HTTPParams
	var c config
	if err := measure.DecodeParams(raw, &p); err != nil {
		return c, err
	}
	if err := measure.CheckTarget(target); err != nil {
		return c, err
	}
	switch p.Scheme {
	case "", "https":
		c.scheme = "https"
	case "http":
		c.scheme = "http"
	default:
		return c, fmt.Errorf("params: scheme %q", p.Scheme)
	}
	switch p.Method {
	case "", nethttp.MethodGet:
		c.method = nethttp.MethodGet
	case nethttp.MethodHead:
		c.method = nethttp.MethodHead
	default:
		return c, fmt.Errorf("params: method %q (only GET and HEAD exist)", p.Method)
	}
	path := p.Path
	if path == "" {
		path = "/"
	}
	if len(path) > maxPathLen || path[0] != '/' || strings.HasPrefix(path, "//") {
		return c, errors.New("params: path must start with one slash and have at most 2048 bytes")
	}
	for i := 0; i < len(path); i++ {
		if path[i] <= 0x20 || path[i] >= 0x7f || path[i] == '#' || path[i] == '\\' {
			return c, errors.New("params: path contains a character that must be percent-encoded")
		}
	}
	u, err := url.ParseRequestURI(path)
	if err != nil {
		return c, errors.New("params: path does not parse")
	}
	c.path = u
	switch p.HTTPVersion {
	case "", "1.1", "2":
		c.version = p.HTTPVersion
	case "3":
		return c, fmt.Errorf("params: http_version 3 is measured by the quic module: %w", measure.ErrUnsupported)
	default:
		return c, fmt.Errorf("params: http_version %q", p.HTTPVersion)
	}
	switch {
	case p.MaxRedirects == 0:
		c.maxRedirects = defaultRedirects
	case p.MaxRedirects == -1:
		c.maxRedirects = 0
	case p.MaxRedirects > 0 && p.MaxRedirects <= protocol.HTTPMaxRedirects:
		c.maxRedirects = p.MaxRedirects
	default:
		return c, fmt.Errorf("params: max_redirects %d", p.MaxRedirects)
	}
	switch {
	case p.MaxBodyBytes == 0:
		c.maxBody = protocol.HTTPDefaultBodyBytes
	case p.MaxBodyBytes > 0 && p.MaxBodyBytes <= protocol.HTTPMaxBodyBytes:
		c.maxBody = p.MaxBodyBytes
	default:
		return c, fmt.Errorf("params: max_body_bytes %d", p.MaxBodyBytes)
	}
	if len(p.ExpectStatus) > 32 {
		return c, errors.New("params: more than 32 expect_status codes")
	}
	for _, s := range p.ExpectStatus {
		if s < 100 || s > 599 {
			return c, fmt.Errorf("params: expect_status %d", s)
		}
	}
	c.expect = p.ExpectStatus
	c.sameHost = p.SameHostRedirectsOnly == nil || *p.SameHostRedirectsOnly
	c.port = target.Port
	if c.port == 0 {
		c.port = defaultPort(c.scheme)
	}
	if !netguard.PortPlausible(protocol.TypeHTTP, c.port, target.Anchor) {
		return c, fmt.Errorf("target: port %d is not on the http port list", c.port)
	}
	return c, nil
}

// Validate implements measure.Module.
func (Module) Validate(target protocol.Target, params json.RawMessage) error {
	_, err := decode(target, params)
	return err
}

// Cost implements measure.Module.
func (Module) Cost(target protocol.Target, params json.RawMessage) measure.Cost {
	c, err := decode(target, params)
	if err != nil {
		return measure.Cost{Bytes: protocol.HTTPDefaultBodyBytes + 8<<10, Packets: 64}
	}
	hops := int64(c.maxRedirects + 1)
	return measure.Cost{Bytes: c.maxBody + hops*(8<<10), Packets: int(c.maxBody/1400) + int(hops)*16}
}

// Available implements measure.Module.
func (Module) Available(context.Context, *measure.Env) (bool, string) { return true, "" }

// hostOnly normalizes a host for comparison and for building URLs.
func hostOnly(h string) string {
	return strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
}

func hostPort(host string, port int, scheme string) string {
	if port == defaultPort(scheme) {
		if strings.Contains(host, ":") {
			return "[" + host + "]"
		}
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

type hop struct {
	url    *url.URL
	host   string
	port   int
	anchor bool
}

type hopResult struct {
	resp     *nethttp.Response
	class    protocol.ErrorClass
	detail   string
	phase    string
	dst      measure.Resolved
	dnsMs    float64
	connect  time.Duration
	tls      time.Duration
	ttfb     time.Duration
	body     int64
	truncate bool
}

type runState struct {
	sent, received int64
}

// Run implements measure.Module.
func (m Module) Run(ctx context.Context, env *measure.Env, req measure.Request) protocol.Result {
	start := time.Now()
	detail := &protocol.HTTPResult{}
	var st runState
	var res protocol.Result
	finish := func(r protocol.Result) protocol.Result {
		r.HTTP = detail
		r.IPVersion, r.ResolvedIP = res.IPVersion, res.ResolvedIP
		r.BytesSent, r.BytesReceived = st.sent, st.received
		detail.TotalMs = measure.Ms(time.Since(start))
		r.DurationMs = detail.TotalMs
		return r
	}
	cfg, err := decode(req.Target, req.Params)
	if err != nil {
		class := protocol.ErrInvalidParams
		if errors.Is(err, measure.ErrUnsupported) {
			class = protocol.ErrUnsupported
		}
		return finish(measure.Fail(class, measure.ErrorDetail(err)))
	}
	targetHost := hostOnly(req.Target.Host)
	first := &url.URL{
		Scheme:   cfg.scheme,
		Host:     hostPort(targetHost, cfg.port, cfg.scheme),
		Path:     cfg.path.Path,
		RawPath:  cfg.path.RawPath,
		RawQuery: cfg.path.RawQuery,
	}
	detail.URL = first.String()
	detail.Method = cfg.method

	cur := hop{url: first, host: targetHost, port: cfg.port, anchor: req.Target.Anchor}
	for {
		hr := m.roundTrip(ctx, env, cfg, cur, req.Target.IPVersion, &st)
		if hr.dst.Addr.IsValid() {
			res.IPVersion, res.ResolvedIP = hr.dst.IPVersion, hr.dst.Addr.String()
		}
		detail.DNSMs = hr.dnsMs
		detail.ConnectMs = measure.Ms(hr.connect)
		detail.TLSMs = measure.Ms(hr.tls)
		detail.TTFBMs = measure.Ms(hr.ttfb)
		detail.BodyBytes = hr.body
		detail.BodyTruncated = hr.truncate
		if hr.resp != nil {
			detail.StatusCode = hr.resp.StatusCode
			detail.HTTPVersion = versionName(hr.resp)
			if hr.resp.TLS != nil {
				detail.TLSVersion = tls.VersionName(hr.resp.TLS.Version)
				detail.ALPN = hr.resp.TLS.NegotiatedProtocol
			}
		}
		if hr.class != protocol.ErrNone {
			detail.FailedPhase = hr.phase
			return finish(measure.Fail(hr.class, hr.detail))
		}

		location := hr.resp.Header.Get("Location")
		if !isRedirect(hr.resp.StatusCode) || location == "" || cfg.maxRedirects == 0 {
			break
		}
		if detail.Redirects >= cfg.maxRedirects {
			return finish(measure.Fail(protocol.ErrTooManyRedirects,
				fmt.Sprintf("more than %d redirects", cfg.maxRedirects)))
		}
		next, class, why := nextHop(env, cfg, cur, targetHost, req.Target.Anchor, location)
		if class != protocol.ErrNone {
			return finish(measure.Fail(class, why))
		}
		detail.Redirects++
		cur = next
	}

	if !statusExpected(cfg.expect, detail.StatusCode) {
		return finish(measure.Fail(protocol.ErrHTTPStatus, fmt.Sprintf("status %d", detail.StatusCode)))
	}
	return finish(protocol.Result{Success: true})
}

func isRedirect(status int) bool {
	switch status {
	case nethttp.StatusMovedPermanently, nethttp.StatusFound, nethttp.StatusSeeOther,
		nethttp.StatusTemporaryRedirect, nethttp.StatusPermanentRedirect:
		return true
	}
	return false
}

func statusExpected(expect []int, status int) bool {
	if len(expect) == 0 {
		return status >= defaultExpectLower && status <= defaultExpectUpper
	}
	return slices.Contains(expect, status)
}

func versionName(r *nethttp.Response) string {
	if r.ProtoMajor == 1 {
		return fmt.Sprintf("1.%d", r.ProtoMinor)
	}
	return strconv.Itoa(r.ProtoMajor)
}

// nextHop validates a redirect target. The address policy itself is applied
// when the hop is resolved and again when it is dialed; this function covers
// what can be decided from the URL alone.
func nextHop(env *measure.Env, cfg config, cur hop, targetHost string, targetAnchor bool, location string) (hop, protocol.ErrorClass, string) {
	if len(location) > maxPathLen {
		return hop{}, protocol.ErrHTTPProtocol, "redirect location too long"
	}
	u, err := cur.url.Parse(location)
	if err != nil {
		return hop{}, protocol.ErrHTTPProtocol, "redirect location does not parse"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return hop{}, protocol.ErrBlockedByPolicy, "redirect to a scheme other than http or https"
	}
	if u.User != nil {
		return hop{}, protocol.ErrBlockedByPolicy, "redirect carries credentials"
	}
	host := hostOnly(u.Hostname())
	if host == "" {
		return hop{}, protocol.ErrHTTPProtocol, "redirect without host"
	}
	same := host == targetHost
	if cfg.sameHost && !same {
		return hop{}, protocol.ErrBlockedByPolicy, "redirect leaves the target host"
	}
	port := defaultPort(u.Scheme)
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return hop{}, protocol.ErrHTTPProtocol, "redirect with an invalid port"
		}
		port = n
	}
	// Only the target itself can be an anchor. Another host reached through a
	// redirect is held to the closed port list.
	anchor := targetAnchor && same
	if err := env.Guard.CheckPort(protocol.TypeHTTP, port, anchor); err != nil {
		return hop{}, protocol.ErrBlockedByPolicy, measure.ErrorDetail(err)
	}
	if err := env.Guard.CheckHost(host); err != nil {
		return hop{}, protocol.ErrBlockedByPolicy, measure.ErrorDetail(err)
	}
	u.Fragment, u.RawFragment = "", ""
	return hop{url: u, host: host, port: port, anchor: anchor}, protocol.ErrNone, ""
}

// roundTrip performs one request without following redirects.
func (m Module) roundTrip(ctx context.Context, env *measure.Env, cfg config, h hop, ipVersion int, st *runState) hopResult {
	var hr hopResult
	hopStart := time.Now()
	if err := env.Guard.CheckPort(protocol.TypeHTTP, h.port, h.anchor); err != nil {
		hr.class, hr.detail, hr.phase = protocol.ErrBlockedByPolicy, measure.ErrorDetail(err), phaseConnect
		return hr
	}
	dst, failed := measure.ResolveHost(ctx, env, h.host, ipVersion)
	if failed != nil {
		hr.class, hr.detail, hr.phase = failed.ErrorClass, failed.ErrorDetail, phaseDNS
		return hr
	}
	hr.dst, hr.dnsMs = dst, dst.DNSMs

	var (
		mu                          sync.Mutex
		conn                        *measure.CountingConn
		dialErr                     error
		connStart, connDone         time.Time
		tlsStart, tlsDone, firstByt time.Time
		tlsOK                       bool
	)
	dialer := env.Guard.DialerFor(protocol.TypeHTTP, h.anchor, 0)
	var protocols nethttp.Protocols
	tlsCfg := &stdtls.Config{RootCAs: m.Roots, MinVersion: stdtls.VersionTLS12}
	switch {
	case cfg.version == "1.1":
		protocols.SetHTTP1(true) // the transport then offers no ALPN at all
	case cfg.version == "2" && h.url.Scheme == "http":
		protocols.SetUnencryptedHTTP2(true)
	case cfg.version == "2":
		protocols.SetHTTP2(true)
	default:
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)
	}
	tr := &nethttp.Transport{
		Proxy: nil, // a measurement never goes through a proxy
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			// The transport asks for the URL's host. The connection goes to
			// the address that was resolved and checked above, and the
			// dialer checks address and port once more at connect time.
			mu.Lock()
			connStart = time.Now()
			mu.Unlock()
			c, err := dialer.DialContext(ctx, dst.Network("tcp"), netip.AddrPortFrom(dst.Addr, uint16(h.port)).String())
			mu.Lock()
			defer mu.Unlock()
			connDone = time.Now()
			if err != nil {
				dialErr = err
				return nil, err
			}
			conn = measure.NewCountingConn(c)
			return conn, nil
		},
		TLSClientConfig:        tlsCfg,
		Protocols:              &protocols,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: maxHeaderBytes,
	}
	defer tr.CloseIdleConnections()

	trace := &httptrace.ClientTrace{
		TLSHandshakeStart: func() {
			mu.Lock()
			tlsStart = time.Now()
			mu.Unlock()
		},
		TLSHandshakeDone: func(_ stdtls.ConnectionState, err error) {
			mu.Lock()
			tlsDone, tlsOK = time.Now(), err == nil
			mu.Unlock()
		},
		GotFirstResponseByte: func() {
			mu.Lock()
			firstByt = time.Now()
			mu.Unlock()
		},
	}
	hreq, err := nethttp.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), cfg.method, h.url.String(), nil)
	if err != nil {
		hr.class, hr.detail, hr.phase = protocol.ErrInvalidParams, "request URL does not parse", phaseRequest
		return hr
	}
	ua := env.UserAgent
	if ua == "" {
		ua = fallbackUserAgent
	}
	hreq.Header = nethttp.Header{"User-Agent": {ua}, "Accept": {"*/*"}}

	resp, err := tr.RoundTrip(hreq)

	account := func() {
		mu.Lock()
		defer mu.Unlock()
		if conn != nil {
			overheadSent, overheadRecv := measure.TCPOverheadBytes(dst.IPVersion)
			st.sent += conn.Sent() + overheadSent
			st.received += conn.Received() + overheadRecv
		}
	}
	timings := func() {
		mu.Lock()
		defer mu.Unlock()
		if !connStart.IsZero() && !connDone.IsZero() {
			hr.connect = connDone.Sub(connStart)
		}
		if !tlsStart.IsZero() && !tlsDone.IsZero() {
			hr.tls = tlsDone.Sub(tlsStart)
		}
		if !firstByt.IsZero() {
			hr.ttfb = firstByt.Sub(hopStart)
		}
	}

	if err != nil {
		timings()
		account()
		mu.Lock()
		connected, derr, handshakeOK, gotByte := conn != nil, dialErr, tlsOK, !firstByt.IsZero()
		mu.Unlock()
		switch {
		case !connected:
			hr.phase = phaseConnect
			if derr != nil {
				err = derr
			}
			hr.class = measure.ClassifyDialError(ctx, env, dst.Addr, err)
		case h.url.Scheme == "https" && !handshakeOK:
			hr.phase = phaseTLS
			hr.class = classifyTLS(err)
			// A server that refuses the only protocol offered ends the
			// handshake with an alert. That is a statement about HTTP/2.
			if cfg.version == "2" && strings.Contains(err.Error(), "no application protocol") {
				hr.class = protocol.ErrHTTPProtocol
			}
		case !gotByte:
			hr.phase = phaseRequest
			hr.class = classifyExchange(err)
		default:
			hr.phase = phaseResponse
			hr.class = classifyExchange(err)
		}
		hr.detail = measure.ErrorDetail(err)
		return hr
	}
	defer resp.Body.Close()
	hr.resp = resp
	if cfg.version == "2" && resp.ProtoMajor != 2 {
		timings()
		account()
		hr.class, hr.detail, hr.phase = protocol.ErrHTTPProtocol, "server did not speak HTTP/2", phaseRequest
		return hr
	}

	// A redirect that will be followed is not the response being measured.
	follow := isRedirect(resp.StatusCode) && resp.Header.Get("Location") != "" && cfg.maxRedirects != 0
	if cfg.method != nethttp.MethodHead && !follow {
		n, rerr := io.CopyN(io.Discard, resp.Body, cfg.maxBody)
		hr.body = n
		switch {
		case rerr == nil:
			// The cap was reached. One more byte tells whether the body
			// ends exactly here or was cut.
			var one [1]byte
			if k, _ := io.ReadFull(resp.Body, one[:]); k == 1 {
				hr.truncate = true
			}
		case errors.Is(rerr, io.EOF):
			// The body is shorter than the cap.
		default:
			timings()
			account()
			hr.class, hr.detail, hr.phase = classifyExchange(rerr), measure.ErrorDetail(rerr), phaseResponse
			return hr
		}
	}
	resp.Body.Close()
	tr.CloseIdleConnections()
	timings()
	account()
	return hr
}

// classifyTLS maps a failed handshake to an error class. Unlike the tls
// module, HTTP verifies the certificate during the handshake: a request is
// never sent to a server that failed verification.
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

// classifyExchange maps an error while sending the request or reading the
// response.
func classifyExchange(err error) protocol.ErrorClass {
	if strings.Contains(err.Error(), "server response headers exceeded") {
		return protocol.ErrResponseTooLarge
	}
	if c := measure.ClassifyNetError(err); c != protocol.ErrNone {
		return c
	}
	return protocol.ErrHTTPProtocol
}
