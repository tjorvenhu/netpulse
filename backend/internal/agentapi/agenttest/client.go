// Package agenttest is a minimal agent written against the wire contract in
// module protocol. Tests use it to talk to the agent API the way a real agent
// does: it enrolls with a proof of possession, signs every request, verifies
// plan signatures against the controller keys pinned at enrollment and
// uploads gzip batches. It measures nothing.
package agenttest

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Failure is a non-2xx answer of the agent API.
type Failure struct {
	Status int
	Body   protocol.ErrorResponse
	Raw    []byte
}

func (f *Failure) Error() string {
	return fmt.Sprintf("agent api: %d %s: %s", f.Status, f.Body.Code, f.Body.Message)
}

// Code returns the error code of err when it is a Failure, otherwise "".
func Code(err error) string {
	var f *Failure
	if errors.As(err, &f) {
		return f.Body.Code
	}
	return ""
}

// Client is one agent identity.
type Client struct {
	BaseURL  string
	Audience string // host of the agent URL, as signed in the enrollment proof
	HTTP     *http.Client
	Priv     ed25519.PrivateKey
	Pub      ed25519.PublicKey
	// ForwardedFor, when set, is sent as X-Forwarded-For. With the test
	// server's peer configured as a trusted proxy it sets the agent's public
	// source address.
	ForwardedFor string
	Now          func() time.Time

	NodeID         string
	Name           string
	ControllerKeys map[string]ed25519.PublicKey
	PlanVersion    string
}

// New creates an agent with a fresh key pair.
func New(baseURL, audience string) *Client {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return &Client{
		BaseURL: baseURL, Audience: audience, HTTP: &http.Client{Timeout: 30 * time.Second},
		Priv: priv, Pub: pub, Now: time.Now, ControllerKeys: map[string]ed25519.PublicKey{},
	}
}

// Restart returns a new client with the same key and nothing else: what an
// agent is after its state directory was lost but its key survived.
func (c *Client) Restart() *Client {
	n := New(c.BaseURL, c.Audience)
	n.Priv, n.Pub, n.HTTP, n.Now, n.ForwardedFor = c.Priv, c.Pub, c.HTTP, c.Now, c.ForwardedFor
	return n
}

// Nonce returns 16 random bytes, base64url.
func Nonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Agent returns plausible agent information.
func Agent() protocol.AgentInfo {
	return protocol.AgentInfo{
		Version: "0.1.0-test", OS: "linux", OSFamily: "debian", OSVersion: "12", Arch: "amd64", Runtime: "docker",
		Profile: protocol.ProfileBalanced, Channel: "stable", StartedAt: time.Now().UTC(),
	}
}

// Capabilities returns plausible capabilities.
func Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Types: []protocol.MeasurementType{protocol.TypePing, protocol.TypeDNS, protocol.TypeHTTP, protocol.TypeTCP, protocol.TypeTLS, protocol.TypeTraceroute},
		IPv4:  true, ICMP: true, ICMPDatagram: true, TCP: true, UDP: true, DNS: true, Traceroute: true, CPUCores: 2, MemoryMB: 2048,
	}
}

// EnrollRequest builds a valid enrollment request. Tests may alter it before
// passing it to EnrollWith.
func (c *Client) EnrollRequest(token string) protocol.EnrollRequest {
	ts := c.Now().UnixMilli()
	nonce := Nonce()
	pub := protocol.EncodePublicKey(c.Pub)
	return protocol.EnrollRequest{
		ProtocolVersion: protocol.Version, PublicKey: pub, Timestamp: ts, Nonce: nonce,
		Proof:           protocol.Sign(c.Priv, protocol.EnrollProofMessage(c.Audience, pub, ts, nonce)),
		EnrollmentToken: token, Agent: Agent(), Capabilities: Capabilities(),
		LocalLimits: protocol.LocalLimits{MaxQueueResults: 10000},
	}
}

// Enroll registers the identity and pins the controller keys.
func (c *Client) Enroll(ctx context.Context, token string) (*protocol.EnrollResponse, error) {
	return c.EnrollWith(ctx, c.EnrollRequest(token))
}

// EnrollWith sends a prepared enrollment request.
func (c *Client) EnrollWith(ctx context.Context, req protocol.EnrollRequest) (*protocol.EnrollResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+protocol.PathEnroll, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	if c.ForwardedFor != "" {
		r.Header.Set("X-Forwarded-For", c.ForwardedFor)
	}
	var resp protocol.EnrollResponse
	if err := c.send(r, &resp); err != nil {
		return nil, err
	}
	c.NodeID, c.Name = resp.NodeID, resp.Name
	for _, k := range resp.ControllerKeys {
		pub, err := protocol.DecodePublicKey(k.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("controller key %s: %w", k.KeyID, err)
		}
		c.ControllerKeys[k.KeyID] = pub
	}
	return &resp, nil
}

func (c *Client) send(r *http.Request, out any) error {
	resp, err := c.HTTP.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		f := &Failure{Status: resp.StatusCode, Raw: raw}
		_ = json.Unmarshal(raw, &f.Body)
		return f
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Request builds a signed request. body is sent as given: compress it first
// and pass encoding "gzip" for a compressed upload.
func (c *Client) Request(ctx context.Context, method, path string, body []byte, encoding string) (*http.Request, error) {
	r, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	ts := c.Now().UnixMilli()
	nonce := Nonce()
	r.Header.Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))
	r.Header.Set(protocol.HeaderNode, c.NodeID)
	r.Header.Set(protocol.HeaderTimestamp, strconv.FormatInt(ts, 10))
	r.Header.Set(protocol.HeaderNonce, nonce)
	r.Header.Set(protocol.HeaderSignature, protocol.Sign(c.Priv, protocol.RequestSigningMessage(method, path, c.NodeID, ts, nonce, body)))
	if len(body) > 0 {
		r.Header.Set("Content-Type", "application/json")
	}
	if encoding != "" {
		r.Header.Set("Content-Encoding", encoding)
	}
	if c.ForwardedFor != "" {
		r.Header.Set("X-Forwarded-For", c.ForwardedFor)
	}
	return r, nil
}

// Do sends a request built with Request and decodes the answer into out.
func (c *Client) Do(r *http.Request, out any) error { return c.send(r, out) }

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	r, err := c.Request(ctx, method, path, body, "")
	if err != nil {
		return err
	}
	return c.send(r, out)
}

// FetchControllerKeys asks for the controller's key list.
func (c *Client) FetchControllerKeys(ctx context.Context) (*protocol.ControllerKeysResponse, error) {
	var out protocol.ControllerKeysResponse
	if err := c.call(ctx, http.MethodGet, protocol.PathControllerKey, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Heartbeat sends a heartbeat. Zero fields of req are filled with defaults.
func (c *Client) Heartbeat(ctx context.Context, req protocol.HeartbeatRequest) (*protocol.HeartbeatResponse, error) {
	if req.Agent.Version == "" {
		req.Agent = Agent()
	}
	if req.State == "" {
		req.State = "running"
	}
	if req.PlanVersion == "" {
		req.PlanVersion = c.PlanVersion
	}
	var resp protocol.HeartbeatResponse
	if err := c.call(ctx, http.MethodPost, protocol.PathHeartbeat, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Plan fetches the plan and verifies it like an agent must: the signature has
// to come from a controller key pinned at enrollment, over the exact plan
// bytes, and the plan has to be for this node and not expired.
func (c *Client) Plan(ctx context.Context) (*protocol.Plan, error) {
	var signed protocol.SignedPlan
	if err := c.call(ctx, http.MethodGet, protocol.PathPlan, nil, &signed); err != nil {
		return nil, err
	}
	key, ok := c.ControllerKeys[signed.KeyID]
	if !ok {
		return nil, fmt.Errorf("plan signed with unknown controller key %q", signed.KeyID)
	}
	if err := protocol.Verify(key, protocol.PlanSigningMessage(signed.Plan), signed.Signature); err != nil {
		return nil, fmt.Errorf("plan signature: %w", err)
	}
	var plan protocol.Plan
	if err := json.Unmarshal(signed.Plan, &plan); err != nil {
		return nil, err
	}
	if plan.NodeID != c.NodeID {
		return nil, fmt.Errorf("plan is for node %s, not %s", plan.NodeID, c.NodeID)
	}
	if !plan.ExpiresAt.After(c.Now()) {
		return nil, errors.New("plan is expired")
	}
	if plan.ExpiresAt.Sub(plan.IssuedAt) > protocol.MaxPlanValidity {
		return nil, errors.New("plan validity exceeds the protocol maximum")
	}
	c.PlanVersion = plan.Version
	return &plan, nil
}

// Upload sends results as one gzip batch.
func (c *Client) Upload(ctx context.Context, results []protocol.Result) (*protocol.ResultAck, error) {
	batch := protocol.ResultBatch{
		BatchID: uuid.Must(uuid.NewV7()).String(), NodeID: c.NodeID, PlanVersion: c.PlanVersion,
		SentAt: c.Now().UTC(), Results: results,
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	r, err := c.Request(ctx, http.MethodPost, protocol.PathResults, buf.Bytes(), "gzip")
	if err != nil {
		return nil, err
	}
	var ack protocol.ResultAck
	if err := c.send(r, &ack); err != nil {
		return nil, err
	}
	return &ack, nil
}

// Deregister retires the node.
func (c *Client) Deregister(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, protocol.PathDeregister, nil, nil)
}

// NewResultID returns a UUIDv7 like agents generate for results.
func NewResultID() string { return uuid.Must(uuid.NewV7()).String() }
