// Package client speaks the agent side of the controller protocol: enrollment
// with proof of possession and signed requests. Every connection is opened by
// the agent.
//
// The controller is not a measurement target: its address comes from the
// operator's configuration and does not pass through netguard.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/gzip"

	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Error codes of protocol.ErrorResponse the agent reacts to.
const (
	CodeBadSignature = "bad_signature"
	CodeClockSkew    = "clock_skew"
	CodeReplay       = "replay"
	CodeRevoked      = "revoked"
	CodeRateLimited  = "rate_limited"
	CodeTooLarge     = "too_large"
	CodeUnsupported  = "unsupported_protocol"
	CodeInvalid      = "invalid"
	CodeUnknownNode  = "unknown_node"
	CodeUnavailable  = "unavailable"
	CodeNoRelease    = "no_release"
)

// maxResponseBytes bounds what the agent reads from the controller. The
// largest response is a plan with protocol.MaxPlanTasks tasks.
const maxResponseBytes = 8 << 20

// APIError is a non-2xx answer of the controller.
type APIError struct {
	Status     int
	Code       string
	Message    string
	RetryAfter time.Duration
	ServerTime time.Time
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("controller answered HTTP %d", e.Status)
	}
	return fmt.Sprintf("controller answered HTTP %d %s: %s", e.Status, e.Code, e.Message)
}

// CodeOf returns the protocol error code carried by err, or "".
func CodeOf(err error) string {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

// RetryAfterOf returns the delay the controller asked for, or zero.
func RetryAfterOf(err error) time.Duration {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.RetryAfter
	}
	return 0
}

// Deps are the dependencies of a Client.
type Deps struct {
	// Base is the controller base URL. Protocol paths are appended to it.
	Base *url.URL
	// Audience is the controller host signed into the enrollment proof.
	Audience string
	HTTP     *http.Client // nil selects NewHTTPClient()
	Identity *state.Identity
	Clock    *Clock
	Logger   *slog.Logger
	// UserAgent identifies the agent build to the controller.
	UserAgent string
}

// Client talks to one controller. It is safe for concurrent use.
type Client struct {
	d      Deps
	nodeID atomic.Pointer[string]
	// clampLogged is the local time in Unix nanoseconds of the last log
	// line about an offset beyond the bound.
	clampLogged atomic.Int64
}

// clampLogEvery spaces the log lines about a clock that is too far off.
const clampLogEvery = 10 * time.Minute

// NewHTTPClient returns the HTTP client for the controller connection: TLS
// 1.2 or newer, bounded timeouts, a small idle pool, no redirects.
func NewHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConns:          2,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       120 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   60 * time.Second,
		// A signed request is for this controller only. A redirect is an
		// error, not something to follow.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// New returns a Client.
func New(d Deps) *Client {
	if d.HTTP == nil {
		d.HTTP = NewHTTPClient()
	}
	if d.Clock == nil {
		d.Clock = NewClock(nil, 0, false)
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	c := &Client{d: d}
	c.SetNodeID("")
	return c
}

// SetNodeID sets the node identifier sent with signed requests.
func (c *Client) SetNodeID(id string) { c.nodeID.Store(&id) }

// NodeID returns the node identifier in use.
func (c *Client) NodeID() string { return *c.nodeID.Load() }

// Clock returns the corrected clock.
func (c *Client) Clock() *Clock { return c.d.Clock }

func nonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func gzipBytes(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	buf.Grow(len(data)/4 + 64)
	zw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(data); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type call struct {
	method string
	path   string // protocol path, e.g. /agent/v1/heartbeat
	// body builds the JSON body for one attempt. It runs again on a retry
	// because an enrollment proof carries its own timestamp.
	body   func() (any, error)
	gzip   bool
	signed bool
}

// do runs one call. On clock_skew it adopts the controller's time and tries
// exactly once more.
func (c *Client) do(ctx context.Context, cl call, out any) (sent, received time.Time, err error) {
	for attempt := 0; ; attempt++ {
		sent, received, err = c.once(ctx, cl, out)
		var ae *APIError
		if attempt == 0 && errors.As(err, &ae) && ae.Code == CodeClockSkew && !ae.ServerTime.IsZero() {
			if c.d.Clock.Set(ae.ServerTime.Sub(sent.Add(received.Sub(sent) / 2))) {
				c.logClamped()
			}
			off, _ := c.d.Clock.Offset()
			c.d.Logger.Warn("controller rejected the request timestamp, local clock offset adopted",
				"offset_ms", off.Milliseconds())
			continue
		}
		return sent, received, err
	}
}

// observe feeds a server timestamp to the clock.
func (c *Client) observe(server, sent, received time.Time) {
	if c.d.Clock.Observe(server, sent, received) {
		c.logClamped()
	}
}

// logClamped reports a controller time beyond the offset bound. The offset is
// held at the bound; whether the controller then accepts the requests depends
// on how far the clocks really are apart.
func (c *Client) logClamped() {
	now := c.d.Clock.Local().UnixNano()
	last := c.clampLogged.Load()
	if last != 0 && time.Duration(now-last) < clampLogEvery {
		return
	}
	c.clampLogged.Store(now)
	measured, _ := c.d.Clock.Refused()
	bound := c.d.Clock.MaxOffset()
	c.d.Logger.Error("THE CONTROLLER'S TIME DIFFERS FROM THE SYSTEM CLOCK BY MORE THAN THE ALLOWED OFFSET: "+
		"the offset is held at the bound and the controller may refuse requests until the clocks agree. "+
		"Synchronize the system clock (NTP); raise NETPULSE_MAX_CLOCK_OFFSET only if this host's clock cannot be fixed",
		"measured_offset", measured.Round(time.Second).String(), "allowed", bound.String())
}

func (c *Client) once(ctx context.Context, cl call, out any) (sent, received time.Time, err error) {
	var wire []byte
	if cl.body != nil {
		v, err := cl.body()
		if err != nil {
			return sent, received, err
		}
		if wire, err = json.Marshal(v); err != nil {
			return sent, received, fmt.Errorf("client: encode request: %w", err)
		}
		if len(wire) > protocol.MaxRequestBytes {
			return sent, received, fmt.Errorf("client: request of %d bytes exceeds the protocol limit", len(wire))
		}
		if cl.gzip {
			if wire, err = gzipBytes(wire); err != nil {
				return sent, received, fmt.Errorf("client: compress request: %w", err)
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, cl.method, c.d.Base.String()+cl.path, bytes.NewReader(wire))
	if err != nil {
		return sent, received, fmt.Errorf("client: %w", err)
	}
	if cl.body != nil {
		req.Header.Set("Content-Type", "application/json")
		if cl.gzip {
			req.Header.Set("Content-Encoding", "gzip")
		}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.d.UserAgent)
	req.Header.Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))
	if cl.signed {
		n, err := nonce()
		if err != nil {
			return sent, received, fmt.Errorf("client: nonce: %w", err)
		}
		ts := c.d.Clock.Now().UnixMilli()
		node := c.NodeID()
		// The signature covers the protocol path, not a path prefix of the
		// base URL: a reverse proxy may add or strip such a prefix.
		msg := protocol.RequestSigningMessage(cl.method, cl.path, node, ts, n, wire)
		req.Header.Set(protocol.HeaderNode, node)
		req.Header.Set(protocol.HeaderTimestamp, strconv.FormatInt(ts, 10))
		req.Header.Set(protocol.HeaderNonce, n)
		req.Header.Set(protocol.HeaderSignature, protocol.Sign(c.d.Identity.Private, msg))
	}

	sent = c.d.Clock.Local()
	resp, err := c.d.HTTP.Do(req)
	received = c.d.Clock.Local()
	if err != nil {
		return sent, received, fmt.Errorf("client: %s %s: %w", cl.method, cl.path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	received = c.d.Clock.Local()
	if err != nil {
		return sent, received, fmt.Errorf("client: read response of %s: %w", cl.path, err)
	}
	if len(data) > maxResponseBytes {
		return sent, received, fmt.Errorf("client: response of %s exceeds %d bytes", cl.path, maxResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return sent, received, apiError(resp, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return sent, received, fmt.Errorf("client: decode response of %s: %w", cl.path, err)
		}
	}
	return sent, received, nil
}

func apiError(resp *http.Response, data []byte) *APIError {
	ae := &APIError{Status: resp.StatusCode}
	var er protocol.ErrorResponse
	if json.Unmarshal(data, &er) == nil && er.Code != "" {
		ae.Code, ae.ServerTime = er.Code, er.ServerTime
		ae.Message = er.Message
		if len(ae.Message) > 200 {
			ae.Message = ae.Message[:200]
		}
		if er.RetryAfter > 0 {
			ae.RetryAfter = time.Duration(er.RetryAfter) * time.Second
		}
	} else {
		// Not from the controller itself: a proxy or load balancer.
		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			ae.Code = CodeRateLimited
		case http.StatusRequestEntityTooLarge:
			ae.Code = CodeTooLarge
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			ae.Code = CodeUnavailable
		}
		ae.Message = "no protocol error body"
	}
	if ae.RetryAfter == 0 {
		if s := strings.TrimSpace(resp.Header.Get("Retry-After")); s != "" {
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				ae.RetryAfter = time.Duration(n) * time.Second
			}
		}
	}
	ae.RetryAfter = min(ae.RetryAfter, time.Hour)
	if ae.ServerTime.IsZero() {
		if t, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
			ae.ServerTime = t
		}
	}
	return ae
}

// Enroll registers the node key. The request is not signed with the request
// scheme but carries a proof of possession bound to this controller.
// Enrolling a known key returns the existing node.
func (c *Client) Enroll(ctx context.Context, token string, agent protocol.AgentInfo, caps protocol.Capabilities, limits protocol.LocalLimits) (*protocol.EnrollResponse, error) {
	pub := c.d.Identity.PublicKeyB64()
	var out protocol.EnrollResponse
	sent, received, err := c.do(ctx, call{
		method: http.MethodPost,
		path:   protocol.PathEnroll,
		body: func() (any, error) {
			n, err := nonce()
			if err != nil {
				return nil, err
			}
			ts := c.d.Clock.Now().UnixMilli()
			return protocol.EnrollRequest{
				ProtocolVersion: protocol.Version,
				PublicKey:       pub,
				Timestamp:       ts,
				Nonce:           n,
				Proof:           protocol.Sign(c.d.Identity.Private, protocol.EnrollProofMessage(c.d.Audience, pub, ts, n)),
				EnrollmentToken: token,
				Agent:           agent,
				Capabilities:    caps,
				LocalLimits:     limits,
			}, nil
		},
	}, &out)
	if err != nil {
		return nil, err
	}
	if out.NodeID == "" {
		return nil, errors.New("client: enrollment response carries no node id")
	}
	c.observe(out.ServerTime, sent, received)
	return &out, nil
}

// Heartbeat sends one heartbeat.
func (c *Client) Heartbeat(ctx context.Context, hb *protocol.HeartbeatRequest) (*protocol.HeartbeatResponse, error) {
	var out protocol.HeartbeatResponse
	sent, received, err := c.do(ctx, call{
		method: http.MethodPost, path: protocol.PathHeartbeat, signed: true,
		body: func() (any, error) { return hb, nil },
	}, &out)
	if err != nil {
		return nil, err
	}
	c.observe(out.ServerTime, sent, received)
	return &out, nil
}

// FetchPlan downloads the signed plan. The caller verifies it.
func (c *Client) FetchPlan(ctx context.Context) (*protocol.SignedPlan, error) {
	var out protocol.SignedPlan
	if _, _, err := c.do(ctx, call{method: http.MethodGet, path: protocol.PathPlan, signed: true}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FetchControllerKeys asks the controller for its plan signing keys. The
// caller verifies the signed list against its pinned keys before pinning
// anything.
func (c *Client) FetchControllerKeys(ctx context.Context) (*protocol.ControllerKeysResponse, error) {
	var out protocol.ControllerKeysResponse
	sent, received, err := c.do(ctx, call{method: http.MethodGet, path: protocol.PathControllerKey, signed: true}, &out)
	if err != nil {
		return nil, err
	}
	c.observe(out.ServerTime, sent, received)
	return &out, nil
}

// FetchRelease asks the controller for the release offered to this node. A
// controller without one answers 404 with the code CodeNoRelease. The caller
// verifies the release against its own release keys.
func (c *Client) FetchRelease(ctx context.Context) (*protocol.ReleaseInfo, error) {
	var out protocol.ReleaseInfo
	if _, _, err := c.do(ctx, call{method: http.MethodGet, path: protocol.PathRelease, signed: true}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RawBatch is protocol.ResultBatch with results that are already encoded.
type RawBatch struct {
	BatchID     string            `json:"batch_id"`
	NodeID      string            `json:"node_id"`
	PlanVersion string            `json:"plan_version"`
	SentAt      time.Time         `json:"sent_at"`
	Results     []json.RawMessage `json:"results"`
}

// UploadResults sends one batch, gzip-compressed. The signature covers the
// compressed bytes.
func (c *Client) UploadResults(ctx context.Context, batch *RawBatch) (*protocol.ResultAck, error) {
	var out protocol.ResultAck
	sent, received, err := c.do(ctx, call{
		method: http.MethodPost, path: protocol.PathResults, signed: true, gzip: true,
		body: func() (any, error) { return batch, nil },
	}, &out)
	if err != nil {
		return nil, err
	}
	c.observe(out.ServerTime, sent, received)
	return &out, nil
}
