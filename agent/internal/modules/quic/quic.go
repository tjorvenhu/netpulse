// Package quic implements the QUIC measurement module: a QUIC handshake with
// the task target and, optionally, one HTTP/3 GET request.
//
// The ALPN follows the port: "doq" on 853, "h3" everywhere else. With H3Path
// set, the module requests that path once, reads at most 64 KiB of the body
// and throws it away. Redirects are not followed; a 3xx status is the result.
//
// The UDP socket is connected to the address the Guard approved, so the
// connection cannot be moved to another address by the peer.
package quic

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quic-go/quic-go/http3"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/quicutil"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	defaultPort    = 443
	doqPort        = 853
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 64 << 10
	maxHeaderBytes = 64 << 10
	maxPathLen     = 1024

	alpnH3  = "h3"
	alpnDoQ = "doq"

	// Application error codes for a clean close.
	h3NoError  = 0x100 // RFC 9114 section 8.1
	doqNoError = 0x0   // RFC 9250 section 4.3
)

// Module is the QUIC measurement module.
type Module struct {
	// rootCAs replaces the system trust store. Tests only.
	rootCAs *x509.CertPool
}

func init() { measure.Register(&Module{}) }

type config struct {
	port       int
	serverName string
	alpn       string
	h3Path     string
}

func parse(target protocol.Target, raw []byte) (config, error) {
	var p protocol.QUICParams
	if err := modutil.DecodeParams(raw, &p); err != nil {
		return config{}, err
	}
	if err := modutil.CheckHostSyntax(target.Host); err != nil {
		return config{}, err
	}
	if err := modutil.CheckIPVersion(target.IPVersion); err != nil {
		return config{}, err
	}
	c := config{port: target.Port, alpn: alpnH3, h3Path: p.H3Path}
	if c.port == 0 {
		c.port = defaultPort
	}
	if c.port < 1 || c.port > 65535 {
		return config{}, fmt.Errorf("port %d out of range", c.port)
	}
	if !target.Anchor && !slices.Contains(protocol.AllowedPorts[protocol.TypeQUIC], c.port) {
		return config{}, fmt.Errorf("port %d is not an allowed QUIC port", c.port)
	}
	if c.port == doqPort {
		c.alpn = alpnDoQ
	}

	if p.ServerName != "" {
		if modutil.IsIPLiteral(p.ServerName) {
			return config{}, errors.New("server_name must be a hostname")
		}
		if err := modutil.CheckHostname(p.ServerName); err != nil {
			return config{}, fmt.Errorf("server_name: %w", err)
		}
		c.serverName = strings.ToLower(strings.TrimSuffix(p.ServerName, "."))
	} else {
		c.serverName = strings.ToLower(strings.TrimSuffix(target.Host, "."))
	}

	if c.h3Path != "" {
		if c.alpn != alpnH3 {
			return config{}, errors.New("h3_path cannot be used on the DNS over QUIC port")
		}
		if err := checkPath(c.h3Path); err != nil {
			return config{}, err
		}
	}
	return c, nil
}

// checkPath accepts an absolute path with an optional query, made of the
// characters RFC 3986 allows there. No fragment, no whitespace, nothing that
// could be read as a second header line.
func checkPath(p string) error {
	if len(p) > maxPathLen || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return fmt.Errorf("h3_path must start with a single / and have at most %d characters", maxPathLen)
	}
	for i := 0; i < len(p); i++ {
		ch := p[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
		case strings.IndexByte("/-._~!$&'()*+,;=:@%?", ch) >= 0:
		default:
			return errors.New("h3_path has a character that is not allowed in a URL path or query")
		}
	}
	return nil
}

// Type implements measure.Module.
func (*Module) Type() protocol.MeasurementType { return protocol.TypeQUIC }

// Validate implements measure.Module.
func (*Module) Validate(target protocol.Target, params json.RawMessage) error {
	_, err := parse(target, params)
	return err
}

// Cost implements measure.Module. A handshake is a few padded 1280-byte
// datagrams each way plus the certificate chain; the HTTP/3 request adds the
// response headers and at most 64 KiB of body.
func (*Module) Cost(target protocol.Target, params json.RawMessage) measure.Cost {
	c, err := parse(target, params)
	if err != nil {
		return measure.Cost{}
	}
	cost := measure.Cost{Bytes: 16 << 10, Packets: 24}
	if c.h3Path != "" {
		cost.Bytes += maxBodyBytes + 16<<10
		cost.Packets += 90
	}
	return cost
}

// Available implements measure.Module. QUIC needs an ordinary UDP socket.
func (*Module) Available(context.Context, *measure.Env) (bool, string) { return true, "" }

// Run implements measure.Module.
func (m *Module) Run(ctx context.Context, env *measure.Env, req measure.Request) (res protocol.Result) {
	start := time.Now()
	detail := &protocol.QUICResult{}
	res.QUIC = detail
	defer func() {
		if r := recover(); r != nil {
			modutil.Fail(&res, protocol.ErrInternal, "panic in quic module")
		}
		res.DurationMs = modutil.Ms(time.Since(start))
	}()

	cfg, err := parse(req.Target, req.Params)
	if err != nil {
		modutil.Fail(&res, protocol.ErrInvalidParams, err.Error())
		return res
	}
	detail.Port = cfg.port
	if env == nil || env.Guard == nil {
		modutil.Fail(&res, protocol.ErrInternal, "no guard configured")
		return res
	}
	if err := env.Guard.CheckPort(protocol.TypeQUIC, cfg.port, req.Target.Anchor); err != nil {
		modutil.Fail(&res, protocol.ErrBlockedByPolicy, err.Error())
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

	tlsConf := &tls.Config{
		ServerName: cfg.serverName,
		NextProtos: []string{cfg.alpn},
		RootCAs:    m.rootCAs,
		MinVersion: tls.VersionTLS13,
	}
	closeCode := uint64(doqNoError)
	if cfg.alpn == alpnH3 {
		closeCode = h3NoError
	}
	session, class, err := quicutil.Dial(ctx, env.Guard, dst, tlsConf, deadline)
	defer func() {
		session.Close(closeCode)
		res.BytesSent, res.BytesReceived = session.BytesSent(), session.BytesReceived()
	}()
	if err != nil {
		text := "quic handshake: " + err.Error()
		if class == protocol.ErrTimeout {
			text = "quic handshake: no response before the deadline"
		}
		modutil.Fail(&res, class, text)
		return res
	}
	state := session.Conn.ConnectionState()
	detail.HandshakeMs = modutil.Ms(session.Handshake)
	detail.QUICVersion = state.Version.String()
	detail.ALPN = state.TLS.NegotiatedProtocol

	if cfg.h3Path == "" {
		res.Success = true
		return res
	}
	class, text := m.get(ctx, env, cfg, session, detail)
	if class != protocol.ErrNone {
		modutil.Fail(&res, class, text)
		return res
	}
	res.Success = true
	return res
}

// authority is the host of the request URL.
func (c config) authority() string {
	host := c.serverName
	if a, err := netip.ParseAddr(host); err == nil && a.Is6() {
		host = "[" + host + "]"
	}
	if c.port != defaultPort {
		host += ":" + strconv.Itoa(c.port)
	}
	return host
}

// get performs one HTTP/3 GET on the established connection.
func (m *Module) get(ctx context.Context, env *measure.Env, cfg config, session *quicutil.Session, detail *protocol.QUICResult) (protocol.ErrorClass, string) {
	tr := &http3.Transport{MaxResponseHeaderBytes: maxHeaderBytes, DisableCompression: true}
	client := tr.NewClientConn(session.Conn)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+cfg.authority()+cfg.h3Path, nil)
	if err != nil {
		return protocol.ErrInvalidParams, "h3_path does not form a valid URL"
	}
	if env.UserAgent != "" {
		httpReq.Header.Set("User-Agent", env.UserAgent)
	}
	httpReq.Header.Set("Accept", "*/*")

	start := time.Now()
	// ClientConn.RoundTrip sends exactly this request. Redirects are a
	// feature of http.Client, which is not involved here.
	resp, err := client.RoundTrip(httpReq)
	if err != nil {
		return h3Class(ctx, err), "http/3 request: " + err.Error()
	}
	detail.H3Status = resp.StatusCode
	detail.H3TTFBMs = modutil.Ms(time.Since(start))
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
	_ = resp.Body.Close()
	detail.H3TotalMs = modutil.Ms(time.Since(start))
	if err != nil {
		return h3Class(ctx, err), "http/3 response body: " + err.Error()
	}
	if resp.StatusCode < 200 || resp.StatusCode > 399 {
		return protocol.ErrHTTPStatus, fmt.Sprintf("HTTP status %d", resp.StatusCode)
	}
	return protocol.ErrNone, ""
}

// h3Class classifies a failure after the handshake.
func h3Class(ctx context.Context, err error) protocol.ErrorClass {
	// When the deadline passes, http3 cancels the request stream and reports
	// that as H3_REQUEST_CANCELLED; the cause is the deadline.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return protocol.ErrTimeout
	}
	class := quicutil.Classify(err)
	if class == protocol.ErrQUICHandshake {
		// The handshake succeeded; what failed is the HTTP exchange.
		return protocol.ErrHTTPProtocol
	}
	return class
}
