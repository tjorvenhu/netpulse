// Package testcontroller is a controller for tests and benchmarks. It
// implements the agent protocol the way a real controller must: enrollment
// with proof of possession, signature, timestamp and nonce checks on every
// signed request, signed plans, signed answers, key rotation, idempotent
// result intake. It keeps everything in memory and offers knobs to misbehave
// on purpose.
//
// It is not a production controller and is never linked into the agent.
package testcontroller

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/gzip"

	"github.com/tjorvenhu/netpulse/protocol"
)

// FailMode makes the controller misbehave for every request.
type FailMode int

const (
	FailNone        FailMode = iota
	FailDrop                 // close the connection without an answer
	FailUnavailable          // 503 with a protocol error body
	FailRateLimited          // 429 rate_limited with retry_after_sec
	FailGarbage              // 502 with an HTML body, like a broken proxy
)

// Forgery makes the controller's answers look like those of a party on the
// path between agent and controller. The answer itself is the controller's;
// only its signature is broken in the chosen way.
type Forgery int

const (
	ForgeNone       Forgery = iota
	ForgeUnsigned           // no signature headers
	ForgeForeignKey         // signed with a key nobody pinned, under the controller's key ID
	ForgeOtherNonce         // validly signed, but for another request: a replayed answer
	ForgeOtherNode          // validly signed for another node
	ForgeTampered           // validly signed, body changed afterwards
	ForgeStatus             // validly signed for another status code
)

// Node is what the controller knows about one enrolled node.
type Node struct {
	ID        string
	Name      string
	PublicKey string
	Revoked   bool
	// OldKeys are the keys rotations replaced, oldest first.
	OldKeys []string

	Enrollments int
	Enroll      protocol.EnrollRequest // the latest
	Heartbeats  []protocol.HeartbeatRequest
	Batches     int
	Results     []protocol.Result // accepted, without duplicates
	Duplicates  int
	Rejected    int
	Acked       []string // acknowledged command IDs, in order of arrival
	PlanFetches int
	// ReleaseFetches counts GET /agent/v1/release.
	ReleaseFetches int

	pub         ed25519.PublicKey
	oldPubs     []ed25519.PublicKey
	seen        map[string]struct{}
	nonces      map[string]struct{}
	planVersion string
	plan        protocol.SignedPlan
	commands    []protocol.Command
}

// Controller is the fake controller.
type Controller struct {
	Server *httptest.Server
	// URL is the base URL for NETPULSE_CONTROLLER.
	URL string

	KeyID string
	priv  ed25519.PrivateKey
	pub   ed25519.PublicKey

	mu      sync.Mutex
	nodes   map[string]*Node // by node id
	byKey   map[string]*Node
	nextNum int
	// replaced maps keys that rotations replaced to their node.
	replaced map[string]*Node
	// signers sign every answer, the controller's own key first.
	signers    []signer
	forgery    Forgery
	dropRotate int

	enrollNonces map[string]struct{}

	shift         time.Duration
	lie           time.Duration
	fail          FailMode
	retryAfterSec int
	requireToken  string
	heartbeatSec  int
	flushSec      int
	backoffMs     int
	dropAcks      int
	reject        func(protocol.Result) string
	requests      map[string]int // per path, including refused ones
	refused       map[string]int // per error code
	enrollKeys    []protocol.ControllerKey
	keyListMode   KeyListMode
	release       *protocol.ReleaseInfo
}

// KeyListMode controls how GET /agent/v1/controller-keys signs its list.
type KeyListMode int

const (
	// KeyListSigned signs the list with the controller's own key (default).
	KeyListSigned KeyListMode = iota
	// KeyListUnsigned omits the signed list, like a controller before the
	// key list was signed or a party that cannot sign.
	KeyListUnsigned
	// KeyListForeign signs the list with a key nobody pinned.
	KeyListForeign
)

// New starts a controller on a random local port.
func New() *Controller {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	c := &Controller{
		KeyID: "test-key-1", priv: priv, pub: pub,
		nodes: map[string]*Node{}, byKey: map[string]*Node{}, enrollNonces: map[string]struct{}{},
		replaced: map[string]*Node{}, signers: []signer{{"test-key-1", priv}},
		heartbeatSec: 30, flushSec: 10,
		requests: map[string]int{}, refused: map[string]int{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+protocol.PathEnroll, c.handleEnroll)
	mux.HandleFunc("POST "+protocol.PathHeartbeat, c.signed(c.handleHeartbeat))
	mux.HandleFunc("GET "+protocol.PathPlan, c.signed(c.handlePlan))
	mux.HandleFunc("GET "+protocol.PathControllerKey, c.signed(c.handleControllerKeys))
	mux.HandleFunc("POST "+protocol.PathResults, c.signed(c.handleResults))
	mux.HandleFunc("GET "+protocol.PathRelease, c.signed(c.handleRelease))
	mux.HandleFunc("POST "+protocol.PathRotateKey, c.signed(c.handleRotateKey))
	c.Server = httptest.NewServer(c.gate(mux))
	c.URL = c.Server.URL
	return c
}

// Close stops the server.
func (c *Controller) Close() { c.Server.Close() }

// PublicKey returns the plan signing key in wire form.
func (c *Controller) PublicKey() string { return protocol.EncodePublicKey(c.pub) }

// Now returns the controller's clock.
func (c *Controller) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now()
}

func (c *Controller) now() time.Time { return time.Now().Add(c.shift).UTC().Truncate(time.Millisecond) }

// told is the time the controller states in its answers. Callers hold c.mu.
func (c *Controller) told() time.Time { return c.now().Add(c.lie) }

// ShiftClock moves the controller's clock relative to the host clock.
func (c *Controller) ShiftClock(d time.Duration) {
	c.mu.Lock()
	c.shift = d
	c.mu.Unlock()
}

// LieAboutTime makes the controller state a time d away from its clock in
// every answer, and accept request timestamps whatever they say: a hostile
// controller, or a party on the path that rewrites server_time.
func (c *Controller) LieAboutTime(d time.Duration) {
	c.mu.Lock()
	c.lie = d
	c.mu.Unlock()
}

// SetFail selects a failure mode for all requests.
func (c *Controller) SetFail(m FailMode, retryAfterSec int) {
	c.mu.Lock()
	c.fail, c.retryAfterSec = m, retryAfterSec
	c.mu.Unlock()
}

// SetIntervals sets the heartbeat interval and the result flush interval
// announced to agents.
func (c *Controller) SetIntervals(heartbeatSec, flushSec int) {
	c.mu.Lock()
	c.heartbeatSec, c.flushSec = heartbeatSec, flushSec
	c.mu.Unlock()
}

// RequireToken makes enrollment fail unless the request carries the token.
func (c *Controller) RequireToken(token string) {
	c.mu.Lock()
	c.requireToken = token
	c.mu.Unlock()
}

// SetBackoff sets ResultAck.BackoffMs.
func (c *Controller) SetBackoff(ms int) {
	c.mu.Lock()
	c.backoffMs = ms
	c.mu.Unlock()
}

// SetReject installs a function that names the rejection reason of a result,
// or "" to accept it.
func (c *Controller) SetReject(f func(protocol.Result) string) {
	c.mu.Lock()
	c.reject = f
	c.mu.Unlock()
}

// SetKeyListMode sets how the key list is signed.
func (c *Controller) SetKeyListMode(m KeyListMode) {
	c.mu.Lock()
	c.keyListMode = m
	c.mu.Unlock()
}

// SetRelease offers a release to every node: heartbeat responses announce
// it and GET /agent/v1/release returns it. Nil withdraws it.
func (c *Controller) SetRelease(info *protocol.ReleaseInfo) {
	c.mu.Lock()
	c.release = info
	c.mu.Unlock()
}

// SetEnrollKeys replaces the controller keys announced at enrollment and by
// GET /agent/v1/controller-keys. By default the controller announces its own
// signing key.
func (c *Controller) SetEnrollKeys(keys []protocol.ControllerKey) {
	c.mu.Lock()
	c.enrollKeys = keys
	c.mu.Unlock()
}

// Requests returns how many requests arrived for a protocol path.
func (c *Controller) Requests(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests[path]
}

// Refused returns how many requests were answered with an error code.
func (c *Controller) Refused(code string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refused[code]
}

// NodeIDs lists the enrolled nodes.
func (c *Controller) NodeIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.nodes))
	for id := range c.nodes {
		out = append(out, id)
	}
	return out
}

// Node returns a copy of a node's record, or nil.
func (c *Controller) Node(id string) *Node {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.nodes[id]
	if !ok {
		return nil
	}
	cp := *n
	cp.Heartbeats = append([]protocol.HeartbeatRequest(nil), n.Heartbeats...)
	cp.Results = append([]protocol.Result(nil), n.Results...)
	cp.Acked = append([]string(nil), n.Acked...)
	return &cp
}

// NodeByKey returns a copy of the node enrolled with a public key, or nil.
func (c *Controller) NodeByKey(publicKeyB64 string) *Node {
	c.mu.Lock()
	n, ok := c.byKey[publicKeyB64]
	c.mu.Unlock()
	if !ok {
		return nil
	}
	return c.Node(n.ID)
}

// Revoke marks a node as revoked: every signed request is refused.
func (c *Controller) Revoke(id string) {
	c.mu.Lock()
	if n, ok := c.nodes[id]; ok {
		n.Revoked = true
	}
	c.mu.Unlock()
}

// Unrevoke lifts Revoke, for tests in which the revocation was only shown
// in a forged answer.
func (c *Controller) Unrevoke(id string) {
	c.mu.Lock()
	if n, ok := c.nodes[id]; ok {
		n.Revoked = false
	}
	c.mu.Unlock()
}

// SetForgery breaks the signature of every answer from now on.
func (c *Controller) SetForgery(f Forgery) {
	c.mu.Lock()
	c.forgery = f
	c.mu.Unlock()
}

// AddResponseKey makes the controller sign its answers with another key as
// well, as a real controller does with every valid key during a rotation.
func (c *Controller) AddResponseKey(keyID string, priv ed25519.PrivateKey) {
	c.mu.Lock()
	c.signers = append(c.signers, signer{keyID, priv})
	c.mu.Unlock()
}

// SetResponseKeys replaces the keys answers are signed with. With none,
// answers carry no signature, like a controller before signed answers.
func (c *Controller) SetResponseKeys(keys map[string]ed25519.PrivateKey) {
	c.mu.Lock()
	c.signers = nil
	for id, priv := range keys {
		c.signers = append(c.signers, signer{id, priv})
	}
	c.mu.Unlock()
}

// DropRotateAnswers makes the controller apply the next n key rotations and
// then cut the connection without answering, as a connection that breaks at
// the wrong moment does.
func (c *Controller) DropRotateAnswers(n int) {
	c.mu.Lock()
	c.dropRotate = n
	c.mu.Unlock()
}

// Forget deletes a node, as a controller restored from an old backup would.
func (c *Controller) Forget(id string) {
	c.mu.Lock()
	if n, ok := c.nodes[id]; ok {
		delete(c.nodes, id)
		delete(c.byKey, n.PublicKey)
	}
	c.mu.Unlock()
}

// Command queues a command for a node and returns its ID. It is delivered
// with every heartbeat response until the agent acknowledges it.
func (c *Controller) Command(id string, t protocol.CommandType, reason string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.nodes[id]
	if !ok {
		return ""
	}
	c.nextNum++
	cmd := protocol.Command{ID: fmt.Sprintf("cmd-%d", c.nextNum), Type: t, Reason: reason}
	n.commands = append(n.commands, cmd)
	return cmd.ID
}

// Sign signs a plan with the controller key.
func (c *Controller) Sign(p protocol.Plan) protocol.SignedPlan {
	return SignWith(c.priv, c.KeyID, p)
}

// SignWith signs a plan with any key and key ID.
func SignWith(priv ed25519.PrivateKey, keyID string, p protocol.Plan) protocol.SignedPlan {
	raw, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return protocol.SignedPlan{KeyID: keyID, Signature: protocol.Sign(priv, protocol.PlanSigningMessage(raw)), Plan: raw}
}

// SetPlan signs a plan and offers it to the node. Empty NodeID, IssuedAt and
// ExpiresAt are filled in.
func (c *Controller) SetPlan(id string, p protocol.Plan) protocol.Plan {
	c.mu.Lock()
	now := c.now()
	c.mu.Unlock()
	if p.NodeID == "" {
		p.NodeID = id
	}
	if p.IssuedAt.IsZero() {
		p.IssuedAt = now
	}
	if p.ExpiresAt.IsZero() {
		p.ExpiresAt = p.IssuedAt.Add(time.Hour)
	}
	c.SetSignedPlan(id, p.Version, c.Sign(p))
	return p
}

// SetSignedPlan offers arbitrary bytes as the node's plan under a version.
// Tests use it to serve tampered or wrongly signed plans.
func (c *Controller) SetSignedPlan(id, version string, sp protocol.SignedPlan) {
	c.mu.Lock()
	if n, ok := c.nodes[id]; ok {
		n.planVersion, n.plan = version, sp
	}
	c.mu.Unlock()
}

func (c *Controller) writeError(w http.ResponseWriter, status int, code, msg string, retryAfter int) {
	c.mu.Lock()
	c.refused[code]++
	now := c.told()
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(protocol.ErrorResponse{Code: code, Message: msg, ServerTime: now, RetryAfter: retryAfter})
}

type signer struct {
	id   string
	priv ed25519.PrivateKey
}

// signingWriter holds an answer until gate has signed it.
type signingWriter struct {
	w        http.ResponseWriter
	status   int
	buf      bytes.Buffer
	hijacked bool
}

func (s *signingWriter) Header() http.Header { return s.w.Header() }

func (s *signingWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
}

func (s *signingWriter) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.buf.Write(p)
}

func (s *signingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := s.w.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	s.hijacked = true
	return hj.Hijack()
}

// sign sends the held answer with the signature headers, broken as the
// forgery mode says.
func (c *Controller) sign(sw *signingWriter, r *http.Request) {
	if sw.hijacked {
		return
	}
	if sw.status == 0 {
		sw.status = http.StatusOK
	}
	c.mu.Lock()
	forgery, signers, ts := c.forgery, append([]signer(nil), c.signers...), c.told().UnixMilli()
	c.mu.Unlock()
	body := sw.buf.Bytes()
	status, node, nonce := sw.status, r.Header.Get(protocol.HeaderNode), r.Header.Get(protocol.HeaderNonce)
	switch forgery {
	case ForgeOtherNonce:
		nonce = "an-earlier-request"
	case ForgeOtherNode:
		node = "0192f0c0-0000-7000-8000-999999999999"
	case ForgeStatus:
		if status == http.StatusOK {
			status = http.StatusForbidden
		} else {
			status = http.StatusOK
		}
	case ForgeForeignKey:
		_, foreign, _ := ed25519.GenerateKey(rand.Reader)
		signers = []signer{{c.KeyID, foreign}}
	}
	msg := protocol.ResponseSigningMessage(status, r.Method, r.URL.RequestURI(), node, nonce, ts, body)
	if forgery != ForgeUnsigned && len(signers) > 0 {
		sigs := make([]protocol.KeySignature, 0, len(signers))
		for _, s := range signers {
			sigs = append(sigs, protocol.KeySignature{KeyID: s.id, Signature: protocol.Sign(s.priv, msg)})
		}
		sw.w.Header().Set(protocol.HeaderResponseTimestamp, strconv.FormatInt(ts, 10))
		sw.w.Header().Set(protocol.HeaderResponseSignature, protocol.FormatResponseSignatures(sigs))
	}
	if forgery == ForgeTampered {
		body = append(bytes.Clone(body), ' ')
	}
	sw.w.WriteHeader(sw.status)
	sw.w.Write(body)
}

// discard swallows a response so that the connection can be cut instead.
type discard struct{ http.ResponseWriter }

func (discard) Header() http.Header         { return http.Header{} }
func (discard) Write(p []byte) (int, error) { return len(p), nil }
func (discard) WriteHeader(int)             {}

// DropResultAcks makes the controller accept the next n result batches and
// then cut the connection without acknowledging them.
func (c *Controller) DropResultAcks(n int) {
	c.mu.Lock()
	c.dropAcks = n
	c.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// gate counts requests and applies the failure mode and the protocol version
// check before any handler runs. Every answer of the controller itself is
// signed; the failure modes that stand for a broken connection or a proxy
// are not.
func (c *Controller) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.requests[r.URL.Path]++
		fail, retry := c.fail, c.retryAfterSec
		c.mu.Unlock()
		switch fail {
		case FailDrop:
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
					return
				}
			}
			panic(http.ErrAbortHandler)
		case FailGarbage:
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, "<html><body>502 Bad Gateway</body></html>")
			return
		}
		sw := &signingWriter{w: w}
		defer c.sign(sw, r)
		switch fail {
		case FailUnavailable:
			c.writeError(sw, http.StatusServiceUnavailable, "unavailable", "controller is down for the test", 0)
			return
		case FailRateLimited:
			c.writeError(sw, http.StatusTooManyRequests, "rate_limited", "slow down", retry)
			return
		}
		v, err := strconv.Atoi(r.Header.Get(protocol.HeaderProtocol))
		if err != nil || v < protocol.MinSupportedVersion || v > protocol.Version {
			c.writeError(sw, http.StatusBadRequest, "unsupported_protocol", "protocol version not supported", 0)
			return
		}
		next.ServeHTTP(sw, r)
	})
}

// readBody returns the bytes on the wire and the decoded body.
func (c *Controller) readBody(w http.ResponseWriter, r *http.Request) (wire, body []byte, ok bool) {
	wire, err := io.ReadAll(io.LimitReader(r.Body, protocol.MaxRequestBytes+1))
	if err != nil || len(wire) > protocol.MaxRequestBytes {
		c.writeError(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large", 0)
		return nil, nil, false
	}
	body = wire
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(bytes.NewReader(wire))
		if err != nil {
			c.writeError(w, http.StatusBadRequest, "invalid", "body is not gzip", 0)
			return nil, nil, false
		}
		body, err = io.ReadAll(io.LimitReader(zr, protocol.MaxRequestBytes+1))
		if err != nil {
			c.writeError(w, http.StatusBadRequest, "invalid", "body is not gzip", 0)
			return nil, nil, false
		}
		if len(body) > protocol.MaxRequestBytes {
			c.writeError(w, http.StatusRequestEntityTooLarge, "too_large", "decompressed body too large", 0)
			return nil, nil, false
		}
	}
	return wire, body, true
}

func skewed(now time.Time, tsMs int64) bool {
	d := now.Sub(time.UnixMilli(tsMs))
	return d > protocol.MaxClockSkew || d < -protocol.MaxClockSkew
}

func (c *Controller) handleEnroll(w http.ResponseWriter, r *http.Request) {
	_, body, ok := c.readBody(w, r)
	if !ok {
		return
	}
	var req protocol.EnrollRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.writeError(w, http.StatusBadRequest, "invalid", "malformed enrollment request", 0)
		return
	}
	pub, err := protocol.DecodePublicKey(req.PublicKey)
	if err != nil || req.Nonce == "" {
		c.writeError(w, http.StatusBadRequest, "invalid", "malformed public key or nonce", 0)
		return
	}
	c.mu.Lock()
	now, token, lying := c.now(), c.requireToken, c.lie != 0
	c.mu.Unlock()
	if req.ProtocolVersion < protocol.MinSupportedVersion || req.ProtocolVersion > protocol.Version {
		c.writeError(w, http.StatusBadRequest, "unsupported_protocol", "protocol version not supported", 0)
		return
	}
	if !lying && skewed(now, req.Timestamp) {
		c.writeError(w, http.StatusUnauthorized, "clock_skew", "enrollment timestamp outside the accepted window", 0)
		return
	}
	// The audience is the host the agent addressed. A proof made for
	// another controller does not verify here.
	msg := protocol.EnrollProofMessage(strings.ToLower(r.Host), req.PublicKey, req.Timestamp, req.Nonce)
	if protocol.Verify(pub, msg, req.Proof) != nil {
		c.writeError(w, http.StatusUnauthorized, "bad_signature", "proof of possession does not verify", 0)
		return
	}
	// Like the controller, a known key enrolls again without a token.
	c.mu.Lock()
	_, known := c.byKey[req.PublicKey]
	c.mu.Unlock()
	if token != "" && !known && req.EnrollmentToken != token {
		c.writeError(w, http.StatusForbidden, "invalid", "enrollment token not accepted", 0)
		return
	}

	resp, code := c.enroll(req, pub, r.Host)
	switch code {
	case "replay":
		c.writeError(w, http.StatusUnauthorized, code, "nonce was used before", 0)
	case "revoked":
		c.writeError(w, http.StatusForbidden, code, "identity revoked", 0)
	case protocol.CodeKeyReplaced:
		c.writeError(w, http.StatusUnauthorized, code, "this key was replaced by a key rotation", 0)
	default:
		writeJSON(w, resp)
	}
}

func (c *Controller) enroll(req protocol.EnrollRequest, pub ed25519.PublicKey, host string) (protocol.EnrollResponse, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, replay := c.enrollNonces[req.Nonce]; replay {
		return protocol.EnrollResponse{}, "replay"
	}
	c.enrollNonces[req.Nonce] = struct{}{}
	if _, gone := c.replaced[req.PublicKey]; gone {
		return protocol.EnrollResponse{}, protocol.CodeKeyReplaced
	}
	n, known := c.byKey[req.PublicKey]
	if known && n.Revoked {
		return protocol.EnrollResponse{}, "revoked"
	}
	if !known {
		c.nextNum++
		n = &Node{
			ID:        fmt.Sprintf("0192f0c0-0000-7000-8000-%012d", c.nextNum),
			Name:      fmt.Sprintf("ZZ-TST-DC-%03d", c.nextNum),
			PublicKey: req.PublicKey, pub: pub,
			seen: map[string]struct{}{}, nonces: map[string]struct{}{},
		}
		c.nodes[n.ID], c.byKey[req.PublicKey] = n, n
	}
	n.Enrollments++
	n.Enroll = req
	keys := c.announcedKeys()
	return protocol.EnrollResponse{
		NodeID: n.ID, Name: n.Name, PublicID: "pub-" + n.ID[len(n.ID)-6:], Status: protocol.NodePending,
		ClaimCode: "TEST-" + n.ID[len(n.ID)-4:], ClaimURL: "http://" + host + "/claim",
		ControllerKeys: keys, HeartbeatIntervalSec: c.heartbeatSec, ServerTime: c.told(),
	}, ""
}

// signed verifies a signed request and hands the decoded body to next.
func (c *Controller) signed(next func(w http.ResponseWriter, r *http.Request, n *Node, body []byte)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		wire, body, ok := c.readBody(w, r)
		if !ok {
			return
		}
		nodeID := r.Header.Get(protocol.HeaderNode)
		nonce := r.Header.Get(protocol.HeaderNonce)
		ts, tsErr := strconv.ParseInt(r.Header.Get(protocol.HeaderTimestamp), 10, 64)

		c.mu.Lock()
		n, known := c.nodes[nodeID]
		now, lying := c.now(), c.lie != 0
		var pub ed25519.PublicKey
		var old []ed25519.PublicKey
		revoked := false
		if known {
			pub, revoked, old = n.pub, n.Revoked, append(old, n.oldPubs...)
		}
		c.mu.Unlock()

		switch {
		case !known:
			c.writeError(w, http.StatusNotFound, "unknown_node", "node is not enrolled", 0)
			return
		case tsErr != nil || nonce == "":
			c.writeError(w, http.StatusBadRequest, "invalid", "missing signature headers", 0)
			return
		}
		// The signature is checked before anything else is said about the
		// node, so that nobody but the key holder learns its status.
		msg := protocol.RequestSigningMessage(r.Method, r.URL.RequestURI(), nodeID, ts, nonce, wire)
		if protocol.Verify(pub, msg, r.Header.Get(protocol.HeaderSignature)) != nil {
			for _, k := range old {
				if protocol.Verify(k, msg, r.Header.Get(protocol.HeaderSignature)) == nil {
					c.writeError(w, http.StatusUnauthorized, protocol.CodeKeyReplaced, "this key was replaced by a key rotation", 0)
					return
				}
			}
			c.writeError(w, http.StatusUnauthorized, "bad_signature", "signature does not verify", 0)
			return
		}
		if revoked {
			c.writeError(w, http.StatusForbidden, "revoked", "identity revoked", 0)
			return
		}
		if !lying && skewed(now, ts) {
			c.writeError(w, http.StatusUnauthorized, "clock_skew", "timestamp outside the accepted window", 0)
			return
		}
		c.mu.Lock()
		_, replay := n.nonces[nonce]
		n.nonces[nonce] = struct{}{}
		c.mu.Unlock()
		if replay {
			c.writeError(w, http.StatusUnauthorized, "replay", "nonce was used before", 0)
			return
		}
		next(w, r, n, body)
	}
}

func (c *Controller) handleHeartbeat(w http.ResponseWriter, r *http.Request, n *Node, body []byte) {
	var hb protocol.HeartbeatRequest
	if err := json.Unmarshal(body, &hb); err != nil {
		c.writeError(w, http.StatusBadRequest, "invalid", "malformed heartbeat", 0)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n.Heartbeats = append(n.Heartbeats, hb)
	for _, id := range hb.AckedCommands {
		n.Acked = append(n.Acked, id)
		for i, cmd := range n.commands {
			if cmd.ID == id {
				n.commands = append(n.commands[:i], n.commands[i+1:]...)
				break
			}
		}
	}
	resp := protocol.HeartbeatResponse{
		ServerTime: c.told(), NodeID: n.ID, Name: n.Name, Status: protocol.NodeOnline,
		PlanVersion: n.planVersion, HeartbeatIntervalSec: c.heartbeatSec, ResultFlushSec: c.flushSec,
		Commands: append([]protocol.Command(nil), n.commands...),
	}
	if r := c.release; r != nil {
		resp.Update = &protocol.ReleaseInfo{Version: r.Version, Channel: r.Channel, MinProtocol: r.MinProtocol, ReleasedAt: r.ReleasedAt, Mandatory: r.Mandatory}
	}
	writeJSON(w, resp)
}

func (c *Controller) handleRelease(w http.ResponseWriter, _ *http.Request, n *Node, _ []byte) {
	c.mu.Lock()
	n.ReleaseFetches++
	r := c.release
	c.mu.Unlock()
	if r == nil {
		c.writeError(w, http.StatusNotFound, "no_release", "no release is available for this node", 0)
		return
	}
	writeJSON(w, r)
}

// announcedKeys returns the keys the controller names. Callers hold c.mu.
func (c *Controller) announcedKeys() []protocol.ControllerKey {
	if c.enrollKeys != nil {
		return append([]protocol.ControllerKey(nil), c.enrollKeys...)
	}
	return []protocol.ControllerKey{{KeyID: c.KeyID, PublicKey: protocol.EncodePublicKey(c.pub)}}
}

func (c *Controller) handleControllerKeys(w http.ResponseWriter, _ *http.Request, n *Node, _ []byte) {
	c.mu.Lock()
	keys, now, told, mode := c.announcedKeys(), c.now(), c.told(), c.keyListMode
	c.mu.Unlock()
	resp := protocol.ControllerKeysResponse{ControllerKeys: keys, ServerTime: told}
	if mode != KeyListUnsigned {
		raw, err := json.Marshal(protocol.KeyList{NodeID: n.ID, IssuedAt: now, ControllerKeys: keys})
		if err != nil {
			panic(err)
		}
		keyID, priv := c.KeyID, c.priv
		if mode == KeyListForeign {
			_, priv, _ = ed25519.GenerateKey(rand.Reader)
		}
		resp.Signed = &protocol.SignedKeyList{KeyList: raw, Signatures: []protocol.KeySignature{
			{KeyID: keyID, Signature: protocol.Sign(priv, protocol.KeyListSigningMessage(raw))},
		}}
	}
	writeJSON(w, resp)
}

func (c *Controller) handlePlan(w http.ResponseWriter, r *http.Request, n *Node, _ []byte) {
	c.mu.Lock()
	n.PlanFetches++
	sp, version := n.plan, n.planVersion
	c.mu.Unlock()
	if version == "" {
		c.writeError(w, http.StatusNotFound, "invalid", "no plan for this node", 0)
		return
	}
	writeJSON(w, sp)
}

func (c *Controller) handleResults(w http.ResponseWriter, r *http.Request, n *Node, body []byte) {
	if r.Header.Get("Content-Encoding") != "gzip" {
		c.writeError(w, http.StatusBadRequest, "invalid", "result batches must be gzip-compressed", 0)
		return
	}
	var batch protocol.ResultBatch
	if err := json.Unmarshal(body, &batch); err != nil {
		c.writeError(w, http.StatusBadRequest, "invalid", "malformed batch", 0)
		return
	}
	if batch.NodeID != n.ID || batch.BatchID == "" || len(batch.Results) > protocol.MaxResultsPerBatch {
		c.writeError(w, http.StatusBadRequest, "invalid", "batch does not belong to this node or is too large", 0)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n.Batches++
	if c.dropAcks > 0 {
		// Store the batch but lose the answer, as a connection that
		// breaks at the wrong moment does. The agent must send again.
		c.dropAcks--
		orig := w
		defer func() {
			if hj, ok := orig.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
				}
			}
		}()
		w = discard{w}
	}
	ack := protocol.ResultAck{BackoffMs: c.backoffMs, ServerTime: c.told()}
	for _, res := range batch.Results {
		if _, dup := n.seen[res.ID]; dup {
			ack.Duplicates++
			n.Duplicates++
			continue
		}
		reason := ""
		if res.ID == "" {
			reason = "schema"
		} else if c.reject != nil {
			reason = c.reject(res)
		}
		if reason != "" {
			ack.Rejected = append(ack.Rejected, protocol.RejectedResult{ID: res.ID, Reason: reason})
			n.Rejected++
			continue
		}
		n.seen[res.ID] = struct{}{}
		n.Results = append(n.Results, res)
		ack.Accepted++
	}
	writeJSON(w, ack)
}

func (c *Controller) handleRotateKey(w http.ResponseWriter, r *http.Request, n *Node, body []byte) {
	var req protocol.RotateKeyRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.writeError(w, http.StatusBadRequest, "invalid", "malformed rotation", 0)
		return
	}
	newPub, err := protocol.DecodePublicKey(req.NewPublicKey)
	if err != nil {
		c.writeError(w, http.StatusBadRequest, "invalid", "new_public_key is not an Ed25519 key", 0)
		return
	}
	ts, _ := strconv.ParseInt(r.Header.Get(protocol.HeaderTimestamp), 10, 64)
	c.mu.Lock()
	oldKey := n.PublicKey
	c.mu.Unlock()
	proof := protocol.RotateKeyProofMessage(strings.ToLower(r.Host), n.ID, oldKey, req.NewPublicKey, ts, r.Header.Get(protocol.HeaderNonce))
	if protocol.Verify(newPub, proof, req.Proof) != nil {
		c.writeError(w, http.StatusBadRequest, "invalid", "proof of possession of the new key does not verify", 0)
		return
	}
	c.mu.Lock()
	_, inUse := c.byKey[req.NewPublicKey]
	_, wasUsed := c.replaced[req.NewPublicKey]
	if inUse || wasUsed {
		c.mu.Unlock()
		c.writeError(w, http.StatusConflict, protocol.CodeKeyReused, "the new key is or was in use", 0)
		return
	}
	delete(c.byKey, oldKey)
	c.replaced[oldKey] = n
	n.OldKeys = append(n.OldKeys, oldKey)
	n.oldPubs = append(n.oldPubs, n.pub)
	n.PublicKey, n.pub = req.NewPublicKey, newPub
	c.byKey[req.NewPublicKey] = n
	drop := c.dropRotate > 0
	if drop {
		c.dropRotate--
	}
	resp := protocol.RotateKeyResponse{NodeID: n.ID, KeyFingerprint: protocol.KeyFingerprint(newPub), RotatedAt: c.now(), ServerTime: c.told()}
	c.mu.Unlock()
	if drop {
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				conn.Close()
				return
			}
		}
		panic(http.ErrAbortHandler)
	}
	writeJSON(w, resp)
}
