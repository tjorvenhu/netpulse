package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/protocol"
)

func identity(t *testing.T) *state.Identity {
	t.Helper()
	s, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	id, _, _, err := s.LoadOrCreateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// recorder keeps the last request that went out, body included.
type recorder struct {
	mu   sync.Mutex
	last *http.Request
	body []byte
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	r.mu.Lock()
	r.last, r.body = req.Clone(context.Background()), body
	r.mu.Unlock()
	return http.DefaultTransport.RoundTrip(req)
}

type fixture struct {
	ctl *testcontroller.Controller
	cl  *client.Client
	id  *state.Identity
	rec *recorder

	mu     sync.Mutex
	pinned []protocol.ControllerKey // pinned at the first enrollment, like the engine does
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctl := testcontroller.New()
	t.Cleanup(ctl.Close)
	f := &fixture{ctl: ctl, id: identity(t), rec: &recorder{}}
	f.cl = newClientWith(t, ctl, f.id, f.rec, f.keys)
	return f
}

func (f *fixture) keys() []protocol.ControllerKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pinned
}

// newClient returns a client that has the controller's key pinned, as from
// NETPULSE_CONTROLLER_KEY.
func newClient(t *testing.T, ctl *testcontroller.Controller, id *state.Identity, rt http.RoundTripper) *client.Client {
	t.Helper()
	return newClientWith(t, ctl, id, rt, func() []protocol.ControllerKey {
		return []protocol.ControllerKey{{KeyID: ctl.KeyID, PublicKey: ctl.PublicKey()}}
	})
}

func newClientWith(t *testing.T, ctl *testcontroller.Controller, id *state.Identity, rt http.RoundTripper, keys func() []protocol.ControllerKey) *client.Client {
	t.Helper()
	u, err := url.Parse(ctl.URL)
	if err != nil {
		t.Fatal(err)
	}
	hc := client.NewHTTPClient()
	if rt != nil {
		hc.Transport = rt
	}
	return client.New(client.Deps{
		Base: u, Audience: u.Host, HTTP: hc, Identity: id,
		Clock: client.NewClock(nil, 0, false), UserAgent: "netpulse-agent/test", ResponseKeys: keys,
	})
}

func (f *fixture) enroll(t *testing.T) *protocol.EnrollResponse {
	t.Helper()
	resp, err := f.cl.Enroll(context.Background(), "", protocol.AgentInfo{Version: "test", OS: "linux", Arch: "amd64"},
		protocol.Capabilities{TCP: true}, protocol.LocalLimits{MaxConcurrent: 4})
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	f.cl.SetNodeID(resp.NodeID)
	f.mu.Lock()
	if len(f.pinned) == 0 {
		f.pinned = resp.ControllerKeys
	}
	f.mu.Unlock()
	return resp
}

func TestEnrollWithProofOfPossession(t *testing.T) {
	f := setup(t)
	resp := f.enroll(t)
	if resp.NodeID == "" || resp.Name == "" || len(resp.ControllerKeys) != 1 || resp.ControllerKeys[0].PublicKey != f.ctl.PublicKey() {
		t.Fatalf("response = %+v", resp)
	}
	n := f.ctl.Node(resp.NodeID)
	if n == nil || n.PublicKey != f.id.PublicKeyB64() || n.Enroll.Capabilities.TCP != true || n.Enroll.LocalLimits.MaxConcurrent != 4 {
		t.Fatalf("controller record = %+v", n)
	}
	if f.rec.last.Header.Get(protocol.HeaderProtocol) != "1" || f.rec.last.Header.Get("User-Agent") != "netpulse-agent/test" {
		t.Errorf("headers = %v", f.rec.last.Header)
	}
	if f.rec.last.Header.Get(protocol.HeaderSignature) != "" {
		t.Error("an enrollment request must not carry a request signature")
	}
	if off, known := f.cl.Clock().Offset(); !known || off < -2*time.Second || off > 2*time.Second {
		t.Errorf("clock offset after enrollment = %v known=%v", off, known)
	}

	// The same key again: the same node.
	again := f.enroll(t)
	if again.NodeID != resp.NodeID || again.Name != resp.Name {
		t.Errorf("second enrollment made a new node: %s vs %s", again.NodeID, resp.NodeID)
	}
	if n := f.ctl.Node(resp.NodeID); n.Enrollments != 2 || len(f.ctl.NodeIDs()) != 1 {
		t.Errorf("enrollments=%d nodes=%d", n.Enrollments, len(f.ctl.NodeIDs()))
	}
}

func TestEnrollProofIsBoundToTheController(t *testing.T) {
	f := setup(t)
	u, _ := url.Parse(f.ctl.URL)
	other := client.New(client.Deps{Base: u, Audience: "another-controller.example.org", Identity: f.id, UserAgent: "x",
		ResponseKeys: func() []protocol.ControllerKey { return []protocol.ControllerKey{{PublicKey: f.ctl.PublicKey()}} }})
	_, err := other.Enroll(context.Background(), "", protocol.AgentInfo{}, protocol.Capabilities{}, protocol.LocalLimits{})
	if client.CodeOf(err) != client.CodeBadSignature {
		t.Fatalf("a proof for another audience was accepted: %v", err)
	}
	if len(f.ctl.NodeIDs()) != 0 {
		t.Error("a node was created from a foreign proof")
	}
}

func TestEnrollmentToken(t *testing.T) {
	f := setup(t)
	f.ctl.RequireToken("s3cret")
	// Before any key is pinned, a refusal cannot be verified: its code is
	// shown, but not reported to callers that would act on it.
	_, err := f.cl.Enroll(context.Background(), "wrong", protocol.AgentInfo{}, protocol.Capabilities{}, protocol.LocalLimits{})
	var ae *client.APIError
	if !errors.As(err, &ae) || ae.Code != client.CodeInvalid || !ae.Unverified || client.CodeOf(err) != "" {
		t.Fatalf("wrong token: %v", err)
	}
	if _, err := f.cl.Enroll(context.Background(), "s3cret", protocol.AgentInfo{}, protocol.Capabilities{}, protocol.LocalLimits{}); err != nil {
		t.Fatalf("right token: %v", err)
	}
}

func TestSignedRequests(t *testing.T) {
	f := setup(t)
	resp := f.enroll(t)
	ctx := context.Background()

	hb, err := f.cl.Heartbeat(ctx, &protocol.HeartbeatRequest{State: "running", PlanVersion: ""})
	if err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if hb.NodeID != resp.NodeID || hb.HeartbeatIntervalSec != 30 || hb.ResultFlushSec != 10 {
		t.Errorf("heartbeat response = %+v", hb)
	}
	h := f.rec.last.Header
	for _, name := range []string{protocol.HeaderNode, protocol.HeaderTimestamp, protocol.HeaderNonce, protocol.HeaderSignature, protocol.HeaderProtocol} {
		if h.Get(name) == "" {
			t.Errorf("header %s missing", name)
		}
	}

	t.Run("replayed request is refused", func(t *testing.T) {
		req, _ := http.NewRequest(f.rec.last.Method, f.rec.last.URL.String(), bytes.NewReader(f.rec.body))
		req.Header = f.rec.last.Header.Clone()
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var er protocol.ErrorResponse
		json.NewDecoder(r.Body).Decode(&er)
		if r.StatusCode != http.StatusUnauthorized || er.Code != "replay" {
			t.Errorf("replay answered %d %q", r.StatusCode, er.Code)
		}
	})
	t.Run("changed body breaks the signature", func(t *testing.T) {
		body := bytes.Replace(f.rec.body, []byte("running"), []byte("stopped"), 1)
		req, _ := http.NewRequest(f.rec.last.Method, f.rec.last.URL.String(), bytes.NewReader(body))
		req.Header = f.rec.last.Header.Clone()
		req.Header.Set(protocol.HeaderNonce, "fresh-nonce")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var er protocol.ErrorResponse
		json.NewDecoder(r.Body).Decode(&er)
		if er.Code != "bad_signature" {
			t.Errorf("tampered request answered %d %q", r.StatusCode, er.Code)
		}
	})
	t.Run("another key cannot speak for the node", func(t *testing.T) {
		thief := newClient(t, f.ctl, identity(t), nil)
		thief.SetNodeID(resp.NodeID)
		if _, err := thief.Heartbeat(ctx, &protocol.HeartbeatRequest{State: "running"}); client.CodeOf(err) != client.CodeBadSignature {
			t.Errorf("foreign key: %v", err)
		}
	})
	t.Run("unknown node", func(t *testing.T) {
		stranger := newClient(t, f.ctl, f.id, nil)
		stranger.SetNodeID("0192f0c0-0000-7000-8000-999999999999")
		if _, err := stranger.Heartbeat(ctx, &protocol.HeartbeatRequest{}); client.CodeOf(err) != client.CodeUnknownNode {
			t.Errorf("unknown node: %v", err)
		}
	})
	if n := f.ctl.Node(resp.NodeID); len(n.Heartbeats) != 1 || n.Heartbeats[0].State != "running" {
		t.Errorf("controller saw %d heartbeats", len(n.Heartbeats))
	}
}

func TestPlanAndResults(t *testing.T) {
	f := setup(t)
	resp := f.enroll(t)
	ctx := context.Background()

	if _, err := f.cl.FetchPlan(ctx); client.CodeOf(err) != client.CodeInvalid {
		t.Errorf("no plan yet: %v", err)
	}
	plan := f.ctl.SetPlan(resp.NodeID, protocol.Plan{Version: "v1", Tasks: []protocol.Task{{ID: "t1", Type: protocol.TypeTCP}}})
	sp, err := f.cl.FetchPlan(ctx)
	if err != nil {
		t.Fatalf("FetchPlan: %v", err)
	}
	pub, _ := protocol.DecodePublicKey(f.ctl.PublicKey())
	if sp.KeyID != f.ctl.KeyID || protocol.Verify(pub, protocol.PlanSigningMessage(sp.Plan), sp.Signature) != nil {
		t.Fatal("the plan bytes did not arrive as signed")
	}
	var got protocol.Plan
	if err := json.Unmarshal(sp.Plan, &got); err != nil || got.Version != "v1" || got.NodeID != plan.NodeID || len(got.Tasks) != 1 {
		t.Errorf("plan = %+v (%v)", got, err)
	}

	batch := &client.RawBatch{BatchID: "b1", NodeID: resp.NodeID, PlanVersion: "v1", SentAt: time.Now().UTC()}
	for _, id := range []string{"r1", "r2", "r3"} {
		raw, _ := json.Marshal(protocol.Result{ID: id, TaskID: "t1", Type: protocol.TypeTCP, Success: true})
		batch.Results = append(batch.Results, raw)
	}
	f.ctl.SetReject(func(r protocol.Result) string {
		if r.ID == "r2" {
			return "unknown_task"
		}
		return ""
	})
	f.ctl.SetBackoff(1500)
	ack, err := f.cl.UploadResults(ctx, batch)
	if err != nil {
		t.Fatalf("UploadResults: %v", err)
	}
	if ack.Accepted != 2 || len(ack.Rejected) != 1 || ack.Rejected[0].ID != "r2" || ack.BackoffMs != 1500 {
		t.Errorf("ack = %+v", ack)
	}
	if f.rec.last.Header.Get("Content-Encoding") != "gzip" || !bytes.HasPrefix(f.rec.body, []byte{0x1f, 0x8b}) {
		t.Error("the batch did not travel gzip-compressed")
	}
	// The same batch again: nothing is stored twice.
	f.ctl.SetReject(nil)
	ack, err = f.cl.UploadResults(ctx, batch)
	if err != nil || ack.Accepted != 1 || ack.Duplicates != 2 {
		t.Errorf("resend: ack=%+v err=%v", ack, err)
	}
	if n := f.ctl.Node(resp.NodeID); len(n.Results) != 3 || n.Batches != 2 {
		t.Errorf("controller holds %d results from %d batches", len(n.Results), n.Batches)
	}
}

func TestClockSkewRecovery(t *testing.T) {
	// Both shifts and the second move stay inside client.DefaultMaxOffset.
	for _, shift := range []time.Duration{4 * time.Minute, -9 * time.Minute} {
		t.Run(shift.String(), func(t *testing.T) {
			f := setup(t)
			f.ctl.ShiftClock(shift)

			// Enrollment hits the skew first, adopts the controller's
			// time and succeeds on the single retry.
			resp := f.enroll(t)
			if got := f.ctl.Refused("clock_skew"); got != 1 {
				t.Fatalf("clock_skew answers = %d, want 1", got)
			}
			off, known := f.cl.Clock().Offset()
			if !known || off < shift-3*time.Second || off > shift+3*time.Second {
				t.Fatalf("offset = %v, want about %v", off, shift)
			}
			if _, err := f.cl.Heartbeat(context.Background(), &protocol.HeartbeatRequest{}); err != nil {
				t.Fatalf("heartbeat with corrected clock: %v", err)
			}
			if got := f.ctl.Refused("clock_skew"); got != 1 {
				t.Errorf("clock_skew answers = %d after a corrected heartbeat", got)
			}

			// The controller's clock moves again while the agent runs.
			f.ctl.ShiftClock(shift + 5*time.Minute)
			if _, err := f.cl.Heartbeat(context.Background(), &protocol.HeartbeatRequest{}); err != nil {
				t.Fatalf("heartbeat after a second shift: %v", err)
			}
			if got := f.ctl.Refused("clock_skew"); got != 2 {
				t.Errorf("clock_skew answers = %d, want 2", got)
			}
			if n := f.ctl.Node(resp.NodeID); len(n.Heartbeats) != 2 {
				t.Errorf("heartbeats accepted = %d, want 2", len(n.Heartbeats))
			}
		})
	}
}

func TestErrorClassification(t *testing.T) {
	f := setup(t)
	f.enroll(t)
	ctx := context.Background()
	hb := &protocol.HeartbeatRequest{}

	f.ctl.SetFail(testcontroller.FailUnavailable, 0)
	if _, err := f.cl.Heartbeat(ctx, hb); client.CodeOf(err) != client.CodeUnavailable {
		t.Errorf("unavailable: %v", err)
	}
	f.ctl.SetFail(testcontroller.FailRateLimited, 17)
	_, err := f.cl.Heartbeat(ctx, hb)
	if client.CodeOf(err) != client.CodeRateLimited || client.RetryAfterOf(err) != 17*time.Second {
		t.Errorf("rate limited: %v retry=%v", err, client.RetryAfterOf(err))
	}
	// A proxy's error page is not signed: a transport error, nothing more.
	f.ctl.SetFail(testcontroller.FailGarbage, 0)
	if _, err := f.cl.Heartbeat(ctx, hb); client.CodeOf(err) != "" || !errors.Is(err, client.ErrUnverified) || !strings.Contains(err.Error(), "502") {
		t.Errorf("proxy error page: %v", err)
	}
	f.ctl.SetFail(testcontroller.FailDrop, 0)
	if _, err := f.cl.Heartbeat(ctx, hb); err == nil || client.CodeOf(err) != "" {
		t.Errorf("dropped connection: %v", err)
	}
	f.ctl.SetFail(testcontroller.FailNone, 0)
	if _, err := f.cl.Heartbeat(ctx, hb); err != nil {
		t.Errorf("after recovery: %v", err)
	}

	f.ctl.Revoke(f.cl.NodeID())
	if _, err := f.cl.Heartbeat(ctx, hb); client.CodeOf(err) != client.CodeRevoked {
		t.Errorf("revoked: %v", err)
	}
	if _, err := f.cl.Enroll(ctx, "", protocol.AgentInfo{}, protocol.Capabilities{}, protocol.LocalLimits{}); client.CodeOf(err) != client.CodeRevoked {
		t.Errorf("enrollment of a revoked key: %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.cl.Heartbeat(canceled, hb); err == nil {
		t.Error("canceled context: no error")
	}
}

func TestClock(t *testing.T) {
	local := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	c := client.NewClock(func() time.Time { return local }, 0, false)
	if _, known := c.Offset(); known {
		t.Fatal("offset known before any sample")
	}
	// Request took 200 ms; the server stamped 5 s ahead of the midpoint.
	c.Observe(local.Add(100*time.Millisecond+5*time.Second), local, local.Add(200*time.Millisecond))
	if off, known := c.Offset(); !known || off != 5*time.Second {
		t.Fatalf("first sample: %v %v", off, known)
	}
	if !c.Now().Equal(local.Add(5*time.Second)) || !c.Local().Equal(local) {
		t.Errorf("Now = %v", c.Now())
	}
	// A small deviation is smoothed, not adopted.
	c.Observe(local.Add(5*time.Second+400*time.Millisecond), local, local)
	if off, _ := c.Offset(); off != 5*time.Second+100*time.Millisecond {
		t.Errorf("smoothed offset = %v", off)
	}
	// A step of the local clock is adopted at once.
	if c.Observe(local.Add(-8*time.Minute), local, local) {
		t.Error("a step inside the bound reported as clamped")
	}
	if off, _ := c.Offset(); off != -8*time.Minute {
		t.Errorf("after a step: %v", off)
	}
	// Nonsense samples are ignored.
	c.Observe(time.Time{}, local, local)
	c.Observe(local, local, local.Add(-time.Second))
	if off, _ := c.Offset(); off != -8*time.Minute {
		t.Errorf("after nonsense: %v", off)
	}
	saved := client.NewClock(func() time.Time { return local }, 42*time.Millisecond, true)
	if off, known := saved.Offset(); !known || off != 42*time.Millisecond {
		t.Errorf("saved offset: %v %v", off, known)
	}
}

// TestClockOffsetIsBounded: whoever answers in the controller's name cannot
// move the corrected clock further than the bound the operator allows.
func TestClockOffsetIsBounded(t *testing.T) {
	local := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	base := func() time.Time { return local }
	month := 31 * 24 * time.Hour
	tests := []struct {
		name  string
		max   time.Duration // 0: default
		feed  func(c *client.Clock) bool
		want  time.Duration
		clamp bool
	}{
		{"sample a month ahead", 0, func(c *client.Clock) bool { return c.Observe(local.Add(month), local, local) }, client.DefaultMaxOffset, true},
		{"sample a month back", 0, func(c *client.Clock) bool { return c.Observe(local.Add(-month), local, local) }, -client.DefaultMaxOffset, true},
		{"clock_skew answer a month ahead", 0, func(c *client.Clock) bool { return c.Set(month) }, client.DefaultMaxOffset, true},
		{"inside the bound", 0, func(c *client.Clock) bool { return c.Set(9 * time.Minute) }, 9 * time.Minute, false},
		{"bound raised by the operator", 2 * time.Hour, func(c *client.Clock) bool { return c.Set(90 * time.Minute) }, 90 * time.Minute, false},
		{"beyond the raised bound", 2 * time.Hour, func(c *client.Clock) bool { return c.Set(month) }, 2 * time.Hour, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := client.NewClock(base, 0, false)
			c.SetMaxOffset(tc.max)
			if got := tc.feed(c); got != tc.clamp {
				t.Errorf("clamped = %v, want %v", got, tc.clamp)
			}
			if off, _ := c.Offset(); off != tc.want {
				t.Errorf("offset = %v, want %v", off, tc.want)
			}
			if _, refused := c.Refused(); refused != tc.clamp {
				t.Errorf("Refused = %v, want %v", refused, tc.clamp)
			}
		})
	}

	// A saved offset from a build without the bound is held to it.
	saved := client.NewClock(base, month, true)
	if off, _ := saved.Offset(); off != client.DefaultMaxOffset {
		t.Errorf("saved offset of a month kept as %v", off)
	}
	// Expiry is the later of the corrected and the local clock.
	back := client.NewClock(base, -5*time.Minute, true)
	if !back.Expiry().Equal(local) || !back.Now().Equal(local.Add(-5*time.Minute)) {
		t.Errorf("offset back: Expiry %v, Now %v", back.Expiry(), back.Now())
	}
	ahead := client.NewClock(base, 5*time.Minute, true)
	if !ahead.Expiry().Equal(local.Add(5 * time.Minute)) {
		t.Errorf("offset ahead: Expiry %v", ahead.Expiry())
	}
}

func TestBackoff(t *testing.T) {
	b := client.Backoff{Base: time.Second, Max: 30 * time.Second, Min: 200 * time.Millisecond}
	ceilings := []time.Duration{1, 2, 4, 8, 16, 30, 30, 30}
	for round := 0; round < 200; round++ {
		b.Reset()
		for i, c := range ceilings {
			d := b.Next()
			if d < 200*time.Millisecond || d > c*time.Second {
				t.Fatalf("attempt %d: delay %v outside [200ms, %ds]", i, d, c)
			}
		}
	}
	if b.Attempt() != len(ceilings) {
		t.Errorf("Attempt = %d", b.Attempt())
	}
	// Jitter: the delays of one attempt are not all the same.
	seen := map[time.Duration]bool{}
	for i := 0; i < 50; i++ {
		b.Reset()
		b.Next()
		b.Next()
		seen[b.Next()] = true
	}
	if len(seen) < 10 {
		t.Errorf("only %d distinct delays in 50 draws: no jitter", len(seen))
	}
	// Many failures do not overflow.
	for i := 0; i < 200; i++ {
		if d := b.Next(); d < 0 || d > 30*time.Second {
			t.Fatalf("delay %v after %d attempts", d, b.Attempt())
		}
	}
}
