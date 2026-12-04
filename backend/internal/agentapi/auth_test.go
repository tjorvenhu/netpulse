package agentapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

type authFixture struct {
	api     *API
	clock   *platform.FakeClock
	nodeID  uuid.UUID
	priv    ed25519.PrivateKey
	node    authNode
	keys    []identityKey
	handler http.HandlerFunc
	calls   int
}

func newAuthFixture(t *testing.T) *authFixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &authFixture{
		clock:  platform.NewFakeClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)),
		nodeID: uuid.New(),
		priv:   priv,
	}
	f.node = authNode{ID: f.nodeID, Name: "DE-FRA-DC-001", Status: "online", TrustLevel: "trusted"}
	f.keys = []identityKey{{id: uuid.New(), pub: pub}}
	f.api = &API{
		clock:  f.clock,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		nonces: newNonceCache(2*protocol.MaxClockSkew+10*time.Second, 4096, 100_000),
		m:      newAPIMetrics(),
	}
	f.api.loadNodeFn = func(_ context.Context, id uuid.UUID) (*authNode, []identityKey, error) {
		if id != f.nodeID {
			return nil, nil, nil
		}
		n := f.node
		return &n, f.keys, nil
	}
	f.handler = f.api.signed(func(w http.ResponseWriter, _ *http.Request, n *authNode, body []byte) {
		f.calls++
		w.Header().Set("X-Test-Node", n.Name)
		_, _ = w.Write(body)
	})
	return f
}

type reqOpts struct {
	method, path string
	body         []byte
	at           time.Time // timestamp to sign, default: now
	nonce        string
	priv         ed25519.PrivateKey
	node         string
	encoding     string
	mutate       func(r *http.Request)
}

func newNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return protocol.EncodePublicKey(b)[:22]
}

func (f *authFixture) request(o reqOpts) *http.Request {
	if o.method == "" {
		o.method = http.MethodPost
	}
	if o.path == "" {
		o.path = protocol.PathHeartbeat
	}
	if o.at.IsZero() {
		o.at = f.clock.Now()
	}
	if o.nonce == "" {
		o.nonce = newNonce()
	}
	if o.priv == nil {
		o.priv = f.priv
	}
	if o.node == "" {
		o.node = f.nodeID.String()
	}
	ts := o.at.UnixMilli()
	r := httptest.NewRequest(o.method, o.path, bytes.NewReader(o.body))
	r.Header.Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))
	r.Header.Set(protocol.HeaderNode, o.node)
	r.Header.Set(protocol.HeaderTimestamp, strconv.FormatInt(ts, 10))
	r.Header.Set(protocol.HeaderNonce, o.nonce)
	r.Header.Set(protocol.HeaderSignature, protocol.Sign(o.priv, protocol.RequestSigningMessage(o.method, o.path, o.node, ts, o.nonce, o.body)))
	if o.encoding != "" {
		r.Header.Set("Content-Encoding", o.encoding)
	}
	if o.mutate != nil {
		o.mutate(r)
	}
	return r
}

// do sends the request and returns status, error code and raw body.
func (f *authFixture) do(t *testing.T, r *http.Request) (int, string, []byte) {
	t.Helper()
	w := httptest.NewRecorder()
	f.handler(w, r)
	body := w.Body.Bytes()
	if w.Code == http.StatusOK {
		return w.Code, "", body
	}
	var e protocol.ErrorResponse
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("error body is not an ErrorResponse: %s", body)
	}
	if e.Code == "" || e.Message == "" {
		t.Fatalf("error without code or message: %s", body)
	}
	if !e.ServerTime.Equal(f.clock.Now()) {
		t.Fatalf("error without server_time: %s", body)
	}
	return w.Code, e.Code, body
}

func TestSignedRequestAccepted(t *testing.T) {
	f := newAuthFixture(t)
	status, _, body := f.do(t, f.request(reqOpts{body: []byte(`{"state":"running"}`)}))
	if status != 200 || string(body) != `{"state":"running"}` {
		t.Fatalf("status %d body %s", status, body)
	}
	// GET with query string and empty body.
	status, _, _ = f.do(t, f.request(reqOpts{method: http.MethodGet, path: protocol.PathPlan + "?v=1"}))
	if status != 200 {
		t.Fatalf("GET: status %d", status)
	}
}

func TestSignatureVerification(t *testing.T) {
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	body := []byte(`{"state":"running"}`)

	tests := []struct {
		name string
		opts reqOpts
		want string
		code int
	}{
		{"signed with another key", reqOpts{body: body, priv: otherPriv}, CodeBadSignature, 401},
		{"body changed after signing", reqOpts{body: body, mutate: func(r *http.Request) {
			r.Body = io.NopCloser(bytes.NewReader([]byte(`{"state":"stopped"}`)))
		}}, CodeBadSignature, 401},
		{"one byte appended to the body", reqOpts{body: body, mutate: func(r *http.Request) {
			r.Body = io.NopCloser(bytes.NewReader(append(append([]byte{}, body...), ' ')))
			r.ContentLength = int64(len(body) + 1)
		}}, CodeBadSignature, 401},
		{"path changed after signing", reqOpts{body: body, mutate: func(r *http.Request) { r.URL.Path = protocol.PathDeregister }}, CodeBadSignature, 401},
		{"query added after signing", reqOpts{body: body, mutate: func(r *http.Request) { r.URL.RawQuery = "x=1" }}, CodeBadSignature, 401},
		{"method changed after signing", reqOpts{body: body, mutate: func(r *http.Request) { r.Method = http.MethodPut }}, CodeBadSignature, 401},
		{"nonce changed after signing", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Set(protocol.HeaderNonce, newNonce()) }}, CodeBadSignature, 401},
		{"timestamp changed after signing", reqOpts{body: body, mutate: func(r *http.Request) {
			ts, _ := strconv.ParseInt(r.Header.Get(protocol.HeaderTimestamp), 10, 64)
			r.Header.Set(protocol.HeaderTimestamp, strconv.FormatInt(ts+1, 10))
		}}, CodeBadSignature, 401},
		{"signature flipped", reqOpts{body: body, mutate: func(r *http.Request) {
			sig := []byte(r.Header.Get(protocol.HeaderSignature))
			if sig[10] == 'A' {
				sig[10] = 'B'
			} else {
				sig[10] = 'A'
			}
			r.Header.Set(protocol.HeaderSignature, string(sig))
		}}, CodeBadSignature, 401},
		{"signature missing", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Del(protocol.HeaderSignature) }}, CodeBadSignature, 401},
		{"signature not base64", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Set(protocol.HeaderSignature, "!!!") }}, CodeBadSignature, 401},
		{"nonce missing", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Del(protocol.HeaderNonce) }}, CodeBadSignature, 401},
		{"timestamp missing", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Del(protocol.HeaderTimestamp) }}, CodeBadSignature, 401},
		{"unknown node", reqOpts{body: body, node: uuid.NewString()}, CodeUnknownNode, 401},
		{"node id malformed", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Set(protocol.HeaderNode, "not-a-uuid") }}, CodeUnknownNode, 401},
		{"protocol header missing", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Del(protocol.HeaderProtocol) }}, CodeUnsupported, 400},
		{"protocol too old", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Set(protocol.HeaderProtocol, "0") }}, CodeUnsupported, 400},
		{"protocol too new", reqOpts{body: body, mutate: func(r *http.Request) { r.Header.Set(protocol.HeaderProtocol, "99") }}, CodeUnsupported, 400},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newAuthFixture(t)
			status, code, _ := f.do(t, f.request(tc.opts))
			if status != tc.code || code != tc.want {
				t.Fatalf("got %d %s, want %d %s", status, code, tc.code, tc.want)
			}
			if f.calls != 0 {
				t.Fatal("handler was called for a rejected request")
			}
		})
	}
}

func TestRevokedIdentityRejected(t *testing.T) {
	f := newAuthFixture(t)
	f.keys = nil // every identity of the node is revoked
	if status, code, _ := f.do(t, f.request(reqOpts{})); status != 403 || code != CodeRevoked {
		t.Fatalf("no identity left: got %d %s", status, code)
	}
	f = newAuthFixture(t)
	for _, s := range []string{"revoked", "retired"} {
		f.node.Status = s
		if status, code, _ := f.do(t, f.request(reqOpts{})); status != 403 || code != CodeRevoked {
			t.Fatalf("status %s: got %d %s", s, status, code)
		}
	}
	if f.calls != 0 {
		t.Fatal("handler was called for a revoked node")
	}
}

func TestClockSkew(t *testing.T) {
	tests := []struct {
		name   string
		offset time.Duration
		ok     bool
	}{
		{"exact", 0, true},
		{"89 s behind", -89 * time.Second, true},
		{"89 s ahead", 89 * time.Second, true},
		{"exactly the limit", -protocol.MaxClockSkew, true},
		{"91 s behind", -91 * time.Second, false},
		{"91 s ahead", 91 * time.Second, false},
		{"a day behind", -24 * time.Hour, false},
		{"a day ahead", 24 * time.Hour, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newAuthFixture(t)
			status, code, _ := f.do(t, f.request(reqOpts{at: f.clock.Now().Add(tc.offset)}))
			if tc.ok && status != 200 {
				t.Fatalf("rejected: %d %s", status, code)
			}
			if !tc.ok && (status != 401 || code != CodeClockSkew) {
				t.Fatalf("got %d %s, want 401 clock_skew", status, code)
			}
		})
	}
}

func TestReplayRejected(t *testing.T) {
	f := newAuthFixture(t)
	body := []byte(`{"state":"running"}`)
	first := reqOpts{body: body, nonce: newNonce()}
	if status, code, _ := f.do(t, f.request(first)); status != 200 {
		t.Fatalf("first request: %d %s", status, code)
	}
	// The identical request again.
	if status, code, _ := f.do(t, f.request(first)); status != 401 || code != CodeReplay {
		t.Fatalf("replay: got %d %s", status, code)
	}
	// The same nonce on another, validly signed request.
	if status, code, _ := f.do(t, f.request(reqOpts{body: []byte(`{}`), nonce: first.nonce, path: protocol.PathResults})); status != 401 || code != CodeReplay {
		t.Fatalf("nonce reuse: got %d %s", status, code)
	}
	if f.calls != 1 {
		t.Fatalf("handler ran %d times, want 1", f.calls)
	}

	// A request with a bad signature must not burn the nonce of the node.
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	nonce := newNonce()
	if _, code, _ := f.do(t, f.request(reqOpts{body: body, nonce: nonce, priv: otherPriv})); code != CodeBadSignature {
		t.Fatalf("forged request: %s", code)
	}
	if status, code, _ := f.do(t, f.request(reqOpts{body: body, nonce: nonce})); status != 200 {
		t.Fatalf("genuine request after a forged one with the same nonce: %d %s", status, code)
	}

	// Within the skew window a captured request stays rejected.
	f.clock.Advance(protocol.MaxClockSkew - time.Second)
	if status, code, _ := f.do(t, f.request(reqOpts{body: body, nonce: first.nonce, at: f.clock.Now().Add(-protocol.MaxClockSkew + time.Second)})); status != 401 || code != CodeReplay {
		t.Fatalf("replay inside the window: got %d %s", status, code)
	}
	// After the cache entry expired the timestamp check has taken over.
	f.clock.Advance(3 * protocol.MaxClockSkew)
	stale := f.request(reqOpts{body: body, nonce: first.nonce, at: f.clock.Now().Add(-4 * protocol.MaxClockSkew)})
	if status, code, _ := f.do(t, stale); status != 401 || code != CodeClockSkew {
		t.Fatalf("old capture: got %d %s", status, code)
	}
}

func TestNonceCacheBounds(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	c := newNonceCache(time.Minute, 3, 5)
	for i := 0; i < 3; i++ {
		if err := c.add("a", strconv.Itoa(i), now); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.add("a", "x", now); err != errNonceLimit {
		t.Fatalf("per-scope bound: %v", err)
	}
	if err := c.add("a", "0", now); err != errReplay {
		t.Fatalf("known nonce must still be a replay at the bound: %v", err)
	}
	// Another scope is not affected until the total bound.
	if err := c.add("b", "0", now); err != nil {
		t.Fatal(err)
	}
	if err := c.add("b", "1", now); err != nil {
		t.Fatal(err)
	}
	if err := c.add("c", "0", now); err != errNonceLimit {
		t.Fatalf("total bound: %v", err)
	}
	// Expired entries make room, and an expired nonce may be used again.
	later := now.Add(61 * time.Second)
	if err := c.add("a", "0", later); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	c.prune(later)
	if c.size() != 1 {
		t.Fatalf("size after prune = %d, want 1", c.size())
	}
}

func TestBodyLimits(t *testing.T) {
	f := newAuthFixture(t)

	// Exactly at the limit.
	atLimit := bytes.Repeat([]byte("a"), protocol.MaxRequestBytes)
	if status, code, body := f.do(t, f.request(reqOpts{body: atLimit})); status != 200 || len(body) != len(atLimit) {
		t.Fatalf("body at the limit: %d %s", status, code)
	}
	// One byte over, with a declared length.
	over := bytes.Repeat([]byte("a"), protocol.MaxRequestBytes+1)
	if status, code, _ := f.do(t, f.request(reqOpts{body: over})); status != 413 || code != CodeTooLarge {
		t.Fatalf("declared oversize: got %d %s", status, code)
	}
	// One byte over, without a declared length (chunked upload).
	if status, code, _ := f.do(t, f.request(reqOpts{body: over, mutate: func(r *http.Request) { r.ContentLength = -1 }})); status != 413 || code != CodeTooLarge {
		t.Fatalf("undeclared oversize: got %d %s", status, code)
	}
	// A declared length that lies.
	if status, code, _ := f.do(t, f.request(reqOpts{body: over, mutate: func(r *http.Request) { r.ContentLength = 10 }})); status != 413 || code != CodeTooLarge {
		t.Fatalf("lying content length: got %d %s", status, code)
	}
	if f.calls != 1 {
		t.Fatalf("handler ran %d times, want 1", f.calls)
	}
}

func gz(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGzipBodies(t *testing.T) {
	f := newAuthFixture(t)

	plain := []byte(`{"batch_id":"x","results":[]}`)
	if status, code, body := f.do(t, f.request(reqOpts{body: gz(t, plain), encoding: "gzip"})); status != 200 || !bytes.Equal(body, plain) {
		t.Fatalf("gzip body: %d %s %q", status, code, body)
	}

	// The signature covers the bytes on the wire, so a recompressed body with
	// the same content does not verify.
	wire := gz(t, plain)
	if status, code, _ := f.do(t, f.request(reqOpts{body: wire, encoding: "gzip", mutate: func(r *http.Request) {
		var other bytes.Buffer
		w, _ := gzip.NewWriterLevel(&other, gzip.NoCompression)
		_, _ = w.Write(plain)
		_ = w.Close()
		r.Body = io.NopCloser(&other)
		r.ContentLength = -1
	}})); status != 401 || code != CodeBadSignature {
		t.Fatalf("recompressed body: got %d %s", status, code)
	}

	// Gzip bomb: a few kilobytes on the wire, far more than the limit inflated.
	bomb := gz(t, make([]byte, 64<<20))
	if len(bomb) > 128<<10 {
		t.Fatalf("test setup: bomb is %d bytes on the wire", len(bomb))
	}
	if status, code, _ := f.do(t, f.request(reqOpts{body: bomb, encoding: "gzip"})); status != 413 || code != CodeTooLarge {
		t.Fatalf("gzip bomb: got %d %s", status, code)
	}
	// One byte over the limit after inflating.
	if status, code, _ := f.do(t, f.request(reqOpts{body: gz(t, make([]byte, protocol.MaxRequestBytes+1)), encoding: "gzip"})); status != 413 || code != CodeTooLarge {
		t.Fatalf("inflates one byte over: got %d %s", status, code)
	}
	// Exactly the limit after inflating.
	if status, code, body := f.do(t, f.request(reqOpts{body: gz(t, make([]byte, protocol.MaxRequestBytes)), encoding: "gzip"})); status != 200 || len(body) != protocol.MaxRequestBytes {
		t.Fatalf("inflates to the limit: got %d %s", status, code)
	}
	// Corrupt and truncated gzip, unknown encodings.
	for name, o := range map[string]reqOpts{
		"not gzip":         {body: []byte("plain text"), encoding: "gzip"},
		"truncated gzip":   {body: wire[:len(wire)-6], encoding: "gzip"},
		"unknown encoding": {body: plain, encoding: "br"},
		"stacked encoding": {body: wire, encoding: "gzip, gzip"},
	} {
		if status, code, _ := f.do(t, f.request(o)); status != 400 || code != CodeInvalid {
			t.Fatalf("%s: got %d %s", name, status, code)
		}
	}
	if f.calls != 2 {
		t.Fatalf("handler ran %d times, want 2", f.calls)
	}
}

func TestDecodeBodyStopsReadingAtLimit(t *testing.T) {
	// 1 GiB of zeros inflates from about 1 MiB. Decoding must stop at the
	// limit instead of producing the whole gigabyte.
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	chunk := make([]byte, 1<<20)
	for i := 0; i < 1024; i++ {
		_, _ = w.Write(chunk)
	}
	_ = w.Close()
	start := time.Now()
	if _, err := decodeBody(buf.Bytes(), "gzip", 1<<20); err != errBodyTooLarge {
		t.Fatalf("got %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("decoding took %v: the whole stream seems to have been inflated", d)
	}
}
