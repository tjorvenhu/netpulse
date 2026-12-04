// Package client speaks the agent side of the controller protocol: enrollment
// with proof of possession, signed requests and signed answers. Every
// connection is opened by the agent.
//
// Every answer must carry a valid signature of a pinned controller key over
// its status, the request it answers and its body (protocol/response.go).
// An answer without one is an UnverifiedError: the caller treats it like a
// broken connection and retries, it never acts on what the answer says.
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
	CodeKeyReplaced  = protocol.CodeKeyReplaced
	CodeKeyReused    = protocol.CodeKeyReused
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
	// Unverified is set for an error answer to an enrollment that came
	// before any controller key was pinned: nothing can verify it. Its
	// code is shown, but CodeOf does not report it, so nobody acts on it.
	Unverified bool
}

func (e *APIError) Error() string {
	var msg string
	if e.Code == "" {
		msg = fmt.Sprintf("controller answered HTTP %d", e.Status)
	} else {
		msg = fmt.Sprintf("controller answered HTTP %d %s: %s", e.Status, e.Code, e.Message)
	}
	if e.Unverified {
		msg += " (unsigned answer before any controller key was pinned)"
	}
	return msg
}

// ErrUnverified is wrapped by every UnverifiedError.
var ErrUnverified = errors.New("client: answer not signed by a pinned controller key")

// UnverifiedError is an answer without a valid signature of a pinned
// controller key: unsigned, signed by another key, for another request or
// changed on the way. It may come from a proxy in front of the controller or
// from someone on the path. Its content is not used; it counts as a transport
// error.
type UnverifiedError struct {
	Method, Path string
	Status       int
	// RetryAfter is the Retry-After header of the answer, at most an hour.
	// Waiting longer is all anybody can make the agent do with it.
	RetryAfter time.Duration
	Reason     error
}

func (e *UnverifiedError) Error() string {
	return fmt.Sprintf("client: %s %s: answer (HTTP %d) not signed by a pinned controller key, ignored: %v",
		e.Method, e.Path, e.Status, e.Reason)
}

func (e *UnverifiedError) Unwrap() error { return ErrUnverified }

// CodeOf returns the protocol error code of a verified error answer, or "".
func CodeOf(err error) string {
	var ae *APIError
	if errors.As(err, &ae) && !ae.Unverified {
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
	var ue *UnverifiedError
	if errors.As(err, &ue) {
		return ue.RetryAfter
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
	// ResponseKeys returns the pinned controller keys that answers are
	// verified with. Nil or empty: no key is pinned yet, and only an
	// enrollment can succeed, verified against the keys it announces
	// (trust on first use).
	ResponseKeys func() []protocol.ControllerKey
}

// Client talks to one controller. It is safe for concurrent use.
type Client struct {
	d      Deps
	id     atomic.Pointer[state.Identity]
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
	c.id.Store(d.Identity)
	c.SetNodeID("")
	return c
}

// SetIdentity replaces the key requests are signed with, after a key
// rotation.
func (c *Client) SetIdentity(id *state.Identity) { c.id.Store(id) }

// Identity returns the key requests are signed with.
func (c *Client) Identity() *state.Identity { return c.id.Load() }

// WithIdentity returns a client that signs with another key and shares
// everything else, for checking whether the controller already holds a key.
func (c *Client) WithIdentity(id *state.Identity) *Client {
	d := c.d
	d.Identity = id
	n := New(d)
	n.SetNodeID(c.NodeID())
	return n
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

// attempt is what one try of a call is signed with.
type attempt struct {
	nonce string
	ts    int64 // unix milliseconds, corrected clock
	id    *state.Identity
	node  string
}

type call struct {
	method string
	path   string // protocol path, e.g. /agent/v1/heartbeat
	// body builds the JSON body for one attempt. It runs again on a retry
	// because an enrollment or rotation proof carries the timestamp and
	// nonce of its request.
	body   func(a attempt) (any, error)
	gzip   bool
	signed bool
	// tofuKeys returns the controller keys a successful answer announces.
	// It is set for enrollment, the only call that may succeed before a
	// key is pinned: the answer is then verified against them.
	tofuKeys func(body []byte) []protocol.ControllerKey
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
	n, err := nonce()
	if err != nil {
		return sent, received, fmt.Errorf("client: nonce: %w", err)
	}
	at := attempt{nonce: n, ts: c.d.Clock.Now().UnixMilli(), id: c.Identity()}
	if cl.signed {
		at.node = c.NodeID()
	}
	var wire []byte
	if cl.body != nil {
		v, err := cl.body(at)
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
	// Every request carries a fresh nonce, the enrollment too: the
	// controller binds its signed answer to it.
	req.Header.Set(protocol.HeaderNonce, at.nonce)
	if cl.signed {
		// The signature covers the protocol path, not a path prefix of the
		// base URL: a reverse proxy may add or strip such a prefix.
		msg := protocol.RequestSigningMessage(cl.method, cl.path, at.node, at.ts, at.nonce, wire)
		req.Header.Set(protocol.HeaderNode, at.node)
		req.Header.Set(protocol.HeaderTimestamp, strconv.FormatInt(at.ts, 10))
		req.Header.Set(protocol.HeaderSignature, protocol.Sign(at.id.Private, msg))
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
	ok := resp.StatusCode >= 200 && resp.StatusCode <= 299
	keys := c.pinnedKeys()
	switch {
	case len(keys) > 0:
	case cl.tofuKeys != nil && ok:
		keys = cl.tofuKeys(data)
	case cl.tofuKeys != nil:
		// An enrollment refused before any key is pinned: nothing can
		// verify the answer. Its code is shown, never acted upon.
		ae := apiError(resp, data)
		ae.Unverified = true
		return sent, received, ae
	}
	if err := verifyAnswer(keys, c.d.Clock.Expiry(), resp, cl, at, data); err != nil {
		return sent, received, &UnverifiedError{
			Method: cl.method, Path: cl.path, Status: resp.StatusCode, Reason: err,
			RetryAfter: min(retryAfterHeader(resp), time.Hour),
		}
	}
	if !ok {
		return sent, received, apiError(resp, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return sent, received, fmt.Errorf("client: decode response of %s: %w", cl.path, err)
		}
	}
	return sent, received, nil
}

func (c *Client) pinnedKeys() []protocol.ControllerKey {
	if c.d.ResponseKeys == nil {
		return nil
	}
	return c.d.ResponseKeys()
}

// verifyAnswer checks the signature of an answer against keys.
func verifyAnswer(keys []protocol.ControllerKey, expiry time.Time, resp *http.Response, cl call, at attempt, body []byte) error {
	if len(keys) == 0 {
		return errors.New("no controller key is pinned")
	}
	ts, err := strconv.ParseInt(resp.Header.Get(protocol.HeaderResponseTimestamp), 10, 64)
	if err != nil {
		return protocol.ErrUnsignedResponse
	}
	msg := protocol.ResponseSigningMessage(resp.StatusCode, cl.method, cl.path, at.node, at.nonce, ts, body)
	return protocol.VerifyResponse(keys, expiry, msg, resp.Header.Get(protocol.HeaderResponseSignature))
}

func retryAfterHeader(resp *http.Response) time.Duration {
	if s := strings.TrimSpace(resp.Header.Get("Retry-After")); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 0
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
		ae.RetryAfter = retryAfterHeader(resp)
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
	var out protocol.EnrollResponse
	sent, received, err := c.do(ctx, call{
		method:   http.MethodPost,
		path:     protocol.PathEnroll,
		tofuKeys: announcedKeys,
		body: func(a attempt) (any, error) {
			pub := a.id.PublicKeyB64()
			return protocol.EnrollRequest{
				ProtocolVersion: protocol.Version,
				PublicKey:       pub,
				Timestamp:       a.ts,
				Nonce:           a.nonce,
				Proof:           protocol.Sign(a.id.Private, protocol.EnrollProofMessage(c.d.Audience, pub, a.ts, a.nonce)),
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

// announcedKeys returns the controller keys an enrollment answer names.
func announcedKeys(body []byte) []protocol.ControllerKey {
	var er protocol.EnrollResponse
	if json.Unmarshal(body, &er) != nil {
		return nil
	}
	var out []protocol.ControllerKey
	for _, k := range er.ControllerKeys {
		if _, err := protocol.DecodePublicKey(k.PublicKey); err == nil && len(out) < 2*protocol.MaxResponseSignatures {
			out = append(out, k)
		}
	}
	return out
}

// Heartbeat sends one heartbeat.
func (c *Client) Heartbeat(ctx context.Context, hb *protocol.HeartbeatRequest) (*protocol.HeartbeatResponse, error) {
	var out protocol.HeartbeatResponse
	sent, received, err := c.do(ctx, call{
		method: http.MethodPost, path: protocol.PathHeartbeat, signed: true,
		body: func(attempt) (any, error) { return hb, nil },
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
		body: func(attempt) (any, error) { return batch, nil },
	}, &out)
	if err != nil {
		return nil, err
	}
	c.observe(out.ServerTime, sent, received)
	return &out, nil
}

// RotateKey asks the controller to replace the key this client signs with by
// next. The request is signed with the current key and carries a proof made
// with next. The caller adopts next only after this returned without error;
// after an UnverifiedError or a transport error it cannot know whether the
// controller swapped the keys and has to find out (Engine.RotateKey).
func (c *Client) RotateKey(ctx context.Context, next *state.Identity) (*protocol.RotateKeyResponse, error) {
	var out protocol.RotateKeyResponse
	sent, received, err := c.do(ctx, call{
		method: http.MethodPost, path: protocol.PathRotateKey, signed: true,
		body: func(a attempt) (any, error) {
			newPub := next.PublicKeyB64()
			proof := protocol.RotateKeyProofMessage(c.d.Audience, a.node, a.id.PublicKeyB64(), newPub, a.ts, a.nonce)
			return protocol.RotateKeyRequest{NewPublicKey: newPub, Proof: protocol.Sign(next.Private, proof)}, nil
		},
	}, &out)
	if err != nil {
		return nil, err
	}
	if out.KeyFingerprint != next.Fingerprint() {
		return nil, fmt.Errorf("client: the controller confirmed key %q, not %q", out.KeyFingerprint, next.Fingerprint())
	}
	c.observe(out.ServerTime, sent, received)
	return &out, nil
}
