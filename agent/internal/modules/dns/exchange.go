package dns

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	mdns "github.com/miekg/dns"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/quicutil"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	// ednsUDPSize is the advertised UDP payload size (DNS flag day 2020).
	ednsUDPSize = 1232
	maxMessage  = 65535
	dohMIME     = "application/dns-message"
)

// runError is a failure with its class.
type runError struct {
	class  protocol.ErrorClass
	detail string
}

func (e *runError) Error() string { return e.detail }

func failf(class protocol.ErrorClass, format string, args ...any) *runError {
	return &runError{class: class, detail: fmt.Sprintf(format, args...)}
}

// netFail classifies a network error. A plain timeout becomes dns_timeout:
// for this module "no answer in time" is a statement about the DNS server.
func netFail(phase string, err error) *runError {
	class := modutil.Classify(err, protocol.ErrDNSOther)
	if class == protocol.ErrTimeout {
		return failf(protocol.ErrDNSTimeout, "%s: no response before the deadline", phase)
	}
	return failf(class, "%s: %v", phase, err)
}

// exchanger performs one query over one transport and accounts for traffic.
type exchanger struct {
	env      *measure.Env
	cfg      config
	dst      netip.AddrPort
	deadline time.Time
	rootCAs  *x509.CertPool

	sent, recv  int64
	truncated   bool
	tcpFallback bool
}

func buildQuery(c config, qname string, id uint16) *mdns.Msg {
	m := new(mdns.Msg)
	m.Id = id
	m.Opcode = mdns.OpcodeQuery
	m.RecursionDesired = c.recursive
	m.AuthenticatedData = c.dnssec
	m.Question = []mdns.Question{{Name: qname, Qtype: c.qtype, Qclass: mdns.ClassINET}}
	opt := &mdns.OPT{Hdr: mdns.RR_Header{Name: ".", Rrtype: mdns.TypeOPT}}
	opt.SetUDPSize(ednsUDPSize)
	if c.dnssec {
		opt.SetDo()
	}
	if c.nsid {
		opt.Option = append(opt.Option, &mdns.EDNS0_NSID{Code: mdns.EDNS0NSID})
	}
	m.Extra = append(m.Extra, opt)
	return m
}

// checkResponse verifies that resp answers q.
func checkResponse(q, resp *mdns.Msg) error {
	if !resp.Response || resp.Id != q.Id || resp.Opcode != mdns.OpcodeQuery {
		return errors.New("response does not belong to the query")
	}
	if len(resp.Question) == 0 {
		// Servers may drop the question when they refuse or cannot parse.
		if resp.Rcode == mdns.RcodeSuccess || resp.Rcode == mdns.RcodeNameError {
			return errors.New("response without question section")
		}
		return nil
	}
	rq, qq := resp.Question[0], q.Question[0]
	if len(resp.Question) != 1 || !strings.EqualFold(rq.Name, qq.Name) || rq.Qtype != qq.Qtype || rq.Qclass != qq.Qclass {
		return errors.New("response answers a different question")
	}
	return nil
}

// exchange runs the query over the configured transport.
func (x *exchanger) exchange(ctx context.Context, qname string) (*mdns.Msg, int, *runError) {
	ctx, cancel := context.WithDeadline(ctx, x.deadline)
	defer cancel()
	switch x.cfg.transport {
	case transportUDP:
		resp, size, rerr := x.udp(ctx, buildQuery(x.cfg, qname, mdns.Id()))
		if rerr != nil || !x.truncated {
			return resp, size, rerr
		}
		x.tcpFallback = true
		return x.tcp(ctx, buildQuery(x.cfg, qname, mdns.Id()), false)
	case transportTCP:
		return x.tcp(ctx, buildQuery(x.cfg, qname, mdns.Id()), false)
	case transportDoT:
		return x.tcp(ctx, buildQuery(x.cfg, qname, mdns.Id()), true)
	case transportDoH:
		// RFC 8484 section 4.1: ID 0 keeps responses cacheable.
		return x.doh(ctx, buildQuery(x.cfg, qname, 0))
	case transportDoQ:
		// RFC 9250 section 4.2.1: the ID must be 0.
		return x.doq(ctx, buildQuery(x.cfg, qname, 0))
	}
	return nil, 0, failf(protocol.ErrUnsupported, "transport %s is not implemented", x.cfg.transport)
}

func (x *exchanger) udp(ctx context.Context, q *mdns.Msg) (*mdns.Msg, int, *runError) {
	wire, err := q.Pack()
	if err != nil {
		return nil, 0, failf(protocol.ErrInternal, "pack query: %v", err)
	}
	conn, err := modutil.DialUDP(ctx, x.env.Guard, x.dst)
	if err != nil {
		return nil, 0, netFail("udp socket", err)
	}
	defer func() {
		x.sent += conn.BytesSent()
		x.recv += conn.BytesReceived()
		conn.Close()
	}()
	_ = conn.SetDeadline(x.deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	if _, err := conn.Write(wire); err != nil {
		return nil, 0, netFail("udp send", err)
	}
	buf := make([]byte, maxMessage)
	discarded := 0
	for {
		n, err := conn.Read(buf)
		if err != nil {
			rerr := netFail("udp receive", err)
			if modutil.IsRefused(err) {
				// ICMP port unreachable; Windows reports it as a reset.
				rerr.class = protocol.ErrConnRefused
			}
			if rerr.class == protocol.ErrDNSTimeout && discarded > 0 {
				return nil, 0, failf(protocol.ErrDNSOther, "%d malformed or mismatched responses discarded, none valid", discarded)
			}
			return nil, 0, rerr
		}
		// Header check first: a datagram that is not the answer to this
		// query (wrong ID, not a response) is ignored, not trusted.
		if n < 12 || binary.BigEndian.Uint16(buf[:2]) != q.Id || buf[2]&0x80 == 0 {
			discarded++
			continue
		}
		tc := buf[2]&0x02 != 0
		resp := new(mdns.Msg)
		if err := resp.Unpack(buf[:n]); err != nil {
			if tc {
				// Some servers cut the message in the middle of a record.
				x.truncated = true
				return nil, n, nil
			}
			discarded++
			continue
		}
		if err := checkResponse(q, resp); err != nil {
			discarded++
			continue
		}
		if resp.Truncated {
			x.truncated = true
		}
		return resp, n, nil
	}
}

func (x *exchanger) tlsConfig(alpn ...string) *tls.Config {
	return &tls.Config{
		ServerName: x.cfg.serverName,
		RootCAs:    x.rootCAs,
		NextProtos: alpn,
		MinVersion: tls.VersionTLS12,
	}
}

func (x *exchanger) tcp(ctx context.Context, q *mdns.Msg, useTLS bool) (*mdns.Msg, int, *runError) {
	raw, err := modutil.DialTCP(ctx, x.env.Guard, x.dst)
	if err != nil {
		return nil, 0, netFail("tcp connect", err)
	}
	defer func() {
		x.sent += raw.BytesSent()
		x.recv += raw.BytesReceived()
		raw.Close()
	}()
	_ = raw.SetDeadline(x.deadline)
	stop := context.AfterFunc(ctx, func() { _ = raw.SetDeadline(time.Now()) })
	defer stop()

	var conn net.Conn = raw
	if useTLS {
		tc := tls.Client(raw, x.tlsConfig("dot"))
		if err := tc.HandshakeContext(ctx); err != nil {
			rerr := netFail("tls handshake", err)
			if rerr.class == protocol.ErrDNSOther {
				rerr.class = protocol.ErrTLSHandshake
			}
			return nil, 0, rerr
		}
		conn = tc
	}
	resp, size, err := streamExchange(conn, nil, q)
	if err != nil {
		var re *runError
		if errors.As(err, &re) {
			return nil, 0, re
		}
		return nil, 0, netFail("tcp exchange", err)
	}
	if resp.Truncated {
		x.truncated = true
	}
	return resp, size, nil
}

// streamExchange sends q with the two-byte length prefix of RFC 1035 section
// 4.2.2 and reads one response. closeWrite, if set, ends the sending side
// after the query (QUIC streams).
func streamExchange(rw io.ReadWriter, closeWrite func() error, q *mdns.Msg) (*mdns.Msg, int, error) {
	wire, err := q.Pack()
	if err != nil {
		return nil, 0, failf(protocol.ErrInternal, "pack query: %v", err)
	}
	out := make([]byte, 2+len(wire))
	binary.BigEndian.PutUint16(out, uint16(len(wire)))
	copy(out[2:], wire)
	if _, err := rw.Write(out); err != nil {
		return nil, 0, err
	}
	if closeWrite != nil {
		if err := closeWrite(); err != nil {
			return nil, 0, err
		}
	}
	var prefix [2]byte
	if _, err := io.ReadFull(rw, prefix[:]); err != nil {
		return nil, 0, err
	}
	size := int(binary.BigEndian.Uint16(prefix[:]))
	if size < 12 {
		return nil, 0, failf(protocol.ErrDNSOther, "response of %d bytes is shorter than a DNS header", size)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(rw, body); err != nil {
		return nil, 0, err
	}
	resp := new(mdns.Msg)
	if err := resp.Unpack(body); err != nil {
		return nil, 0, failf(protocol.ErrDNSOther, "malformed response")
	}
	if err := checkResponse(q, resp); err != nil {
		return nil, 0, failf(protocol.ErrDNSOther, "%v", err)
	}
	return resp, size, nil
}

// dohAuthority is the host part of the DoH URL.
func (x *exchanger) dohAuthority() string {
	host := x.cfg.serverName
	if a, err := netip.ParseAddr(host); err == nil && a.Is6() {
		host = "[" + host + "]"
	}
	if x.cfg.port != 443 {
		host += ":" + strconv.Itoa(x.cfg.port)
	}
	return host
}

func (x *exchanger) doh(ctx context.Context, q *mdns.Msg) (*mdns.Msg, int, *runError) {
	wire, err := q.Pack()
	if err != nil {
		return nil, 0, failf(protocol.ErrInternal, "pack query: %v", err)
	}
	var (
		mu    sync.Mutex
		conns []*modutil.CountingConn
	)
	tr := &http.Transport{
		// No proxy, ever: the measurement must describe the direct path.
		Proxy: nil,
		// The address is fixed to the one the Guard approved. Whatever name
		// is in the URL, the connection goes there and nowhere else.
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := modutil.DialTCP(ctx, x.env.Guard, x.dst)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			return c, nil
		},
		TLSClientConfig:        x.tlsConfig(),
		ForceAttemptHTTP2:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 16 << 10,
		MaxConnsPerHost:        1,
	}
	defer func() {
		tr.CloseIdleConnections()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			x.sent += c.BytesSent()
			x.recv += c.BytesReceived()
			c.Close()
		}
	}()
	client := &http.Client{
		Transport: tr,
		// A redirect would lead to a host nobody approved.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+x.dohAuthority()+x.cfg.dohPath, bytes.NewReader(wire))
	if err != nil {
		return nil, 0, failf(protocol.ErrInternal, "build request: %v", err)
	}
	req.Header.Set("Content-Type", dohMIME)
	req.Header.Set("Accept", dohMIME)
	if x.env.UserAgent != "" {
		req.Header.Set("User-Agent", x.env.UserAgent)
	}
	httpResp, err := client.Do(req)
	if err != nil {
		rerr := netFail("doh request", err)
		if rerr.class == protocol.ErrDNSOther {
			rerr.class = protocol.ErrHTTPProtocol
		}
		return nil, 0, rerr
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		return nil, 0, failf(protocol.ErrHTTPStatus, "doh: HTTP status %d", httpResp.StatusCode)
	}
	if mt, _, _ := mime.ParseMediaType(httpResp.Header.Get("Content-Type")); mt != dohMIME {
		return nil, 0, failf(protocol.ErrHTTPProtocol, "doh: response is not %s", dohMIME)
	}
	body, err := io.ReadAll(io.LimitReader(httpResp.Body, maxMessage+1))
	if err != nil {
		return nil, 0, netFail("doh response", err)
	}
	if len(body) > maxMessage {
		return nil, 0, failf(protocol.ErrResponseTooLarge, "doh: response larger than a DNS message")
	}
	resp := new(mdns.Msg)
	if err := resp.Unpack(body); err != nil {
		return nil, 0, failf(protocol.ErrDNSOther, "malformed response")
	}
	if err := checkResponse(q, resp); err != nil {
		return nil, 0, failf(protocol.ErrDNSOther, "%v", err)
	}
	if resp.Truncated {
		x.truncated = true
	}
	return resp, len(body), nil
}

func (x *exchanger) doq(ctx context.Context, q *mdns.Msg) (*mdns.Msg, int, *runError) {
	session, class, err := quicutil.Dial(ctx, x.env.Guard, x.dst, x.tlsConfig("doq"), x.deadline)
	defer func() {
		x.sent += session.BytesSent()
		x.recv += session.BytesReceived()
		session.Close(0) // DOQ_NO_ERROR
	}()
	if err != nil {
		if class == protocol.ErrTimeout {
			return nil, 0, failf(protocol.ErrDNSTimeout, "quic handshake: no response before the deadline")
		}
		return nil, 0, failf(class, "quic handshake: %v", err)
	}
	stream, err := session.Conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, 0, doqFail("open stream", err)
	}
	_ = stream.SetDeadline(x.deadline)
	resp, size, err := streamExchange(stream, stream.Close, q)
	if err != nil {
		var re *runError
		if errors.As(err, &re) {
			return nil, 0, re
		}
		return nil, 0, doqFail("doq exchange", err)
	}
	if resp.Truncated {
		x.truncated = true
	}
	return resp, size, nil
}

func doqFail(phase string, err error) *runError {
	class := quicutil.Classify(err)
	switch class {
	case protocol.ErrTimeout:
		return failf(protocol.ErrDNSTimeout, "%s: no response before the deadline", phase)
	case protocol.ErrQUICHandshake:
		// The handshake is done at this point; what failed is the DNS
		// exchange on the stream.
		class = protocol.ErrDNSOther
	}
	return failf(class, "%s: %v", phase, err)
}
