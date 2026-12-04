package agentapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// faultyBus wraps the real result stream and lets a test break it.
type faultyBus struct {
	real         *bus.Bus
	disconnected atomic.Bool
	publishFails atomic.Bool
	backlog      atomic.Int64 // reported instead of the real backlog when > 0
	published    atomic.Int64
}

func (f *faultyBus) PublishResults(ctx context.Context, nodeID string, msgs []bus.ResultMessage) ([]bool, error) {
	if f.publishFails.Load() {
		return nil, errors.New("stream storage is full")
	}
	f.published.Add(int64(len(msgs)))
	return f.real.PublishResults(ctx, nodeID, msgs)
}

func (f *faultyBus) ResultsBacklog(ctx context.Context) (uint64, error) {
	if n := f.backlog.Load(); n > 0 {
		return uint64(n), nil
	}
	return f.real.ResultsBacklog(ctx)
}

func (f *faultyBus) Connected() bool { return !f.disconnected.Load() && f.real.Connected() }

func TestResultPipelineUnavailable(t *testing.T) {
	fb := &faultyBus{}
	e := newEnv(t, envOpts{results: func(real *bus.Bus) agentapi.ResultBus { fb.real = real; return fb }})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)
	target := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")
	task := e.assign(agent.NodeID, target, "ping", 60, `{}`)
	results := []protocol.Result{pingResult(task.String(), target.String(), time.Now().Add(-time.Second), 10, 4)}

	// No connection to the stream: nothing is taken, the agent keeps its
	// buffer and is told when to come back.
	fb.disconnected.Store(true)
	_, err := agent.Upload(ctx, results)
	if f := wantCode(t, err, http.StatusServiceUnavailable, agentapi.CodeUnavailable); f.Body.RetryAfter != 15 {
		t.Fatalf("retry_after = %d, want 15", f.Body.RetryAfter)
	}
	// The stream refuses the publish: same answer, nothing acknowledged.
	fb.disconnected.Store(false)
	fb.publishFails.Store(true)
	_, err = agent.Upload(ctx, results)
	wantCode(t, err, http.StatusServiceUnavailable, agentapi.CodeUnavailable)
	if n, err := fb.real.ResultsBacklog(ctx); err != nil || n != 0 {
		t.Fatalf("backlog after refused uploads = %d (%v), want 0", n, err)
	}

	// Once the pipeline is back, the very same results go through.
	fb.publishFails.Store(false)
	ack, err := agent.Upload(ctx, results)
	if err != nil || ack.Accepted != 1 {
		t.Fatalf("upload after recovery: %+v (%v)", ack, err)
	}
	if n, err := fb.real.ResultsBacklog(ctx); err != nil || n != 1 {
		t.Fatalf("backlog = %d (%v), want 1 (no ingest worker in this test)", n, err)
	}
}

func TestBackpressure(t *testing.T) {
	fb := &faultyBus{}
	e := newEnv(t, envOpts{backpressure: 100, results: func(real *bus.Bus) agentapi.ResultBus { fb.real = real; return fb }})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)

	ack, err := agent.Upload(ctx, nil)
	if err != nil || ack.BackoffMs != 0 {
		t.Fatalf("idle pipeline: %+v (%v)", ack, err)
	}
	// The backlog is polled every two seconds.
	fb.backlog.Store(400)
	eventually(t, 10*time.Second, "backoff_ms in the acknowledgement", func() bool {
		ack, err := agent.Upload(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ack.BackoffMs == 20_000
	})
	fb.backlog.Store(1_000_000)
	eventually(t, 10*time.Second, "backoff_ms capped at two minutes", func() bool {
		ack, err := agent.Upload(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ack.BackoffMs == 120_000
	})
	fb.backlog.Store(0)
	eventually(t, 10*time.Second, "backoff_ms gone", func() bool {
		ack, err := agent.Upload(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ack.BackoffMs == 0
	})
}

// TestResultRateLimit: a node cannot push more results than its plan
// justifies. Without assignments the budget is the baseline of 120 results
// per minute with a burst of one full batch.
func TestResultRateLimit(t *testing.T) {
	clock := platform.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	fb := &faultyBus{}
	e := newEnv(t, envOpts{clock: clock, results: func(real *bus.Bus) agentapi.ResultBus { fb.real = real; return fb }})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)
	other := e.onlineAgent(ipAmsterdam)
	target := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")

	full := make([]protocol.Result, protocol.MaxResultsPerBatch)
	for i := range full {
		full[i] = pingResult(agenttest.NewResultID(), target.String(), clock.Now(), 10, 4) // unknown task: rejected, but counted
	}
	ack, err := agent.Upload(ctx, full)
	if err != nil || len(ack.Rejected) != len(full) {
		t.Fatalf("first full batch: accepted=%d rejected=%d (%v)", ack.Accepted, len(ack.Rejected), err)
	}
	_, err = agent.Upload(ctx, full[:500])
	f := wantCode(t, err, http.StatusTooManyRequests, agentapi.CodeRateLimited)
	if f.Body.RetryAfter != 250 {
		t.Fatalf("retry_after = %d, want 250 (500 results at 2 per second)", f.Body.RetryAfter)
	}
	// Another node has its own budget.
	if _, err := other.Upload(ctx, full[:10]); err != nil {
		t.Fatalf("other node: %v", err)
	}
	clock.Advance(250 * time.Second)
	if _, err := agent.Upload(ctx, full[:500]); err != nil {
		t.Fatalf("after waiting: %v", err)
	}
	if fb.published.Load() != 0 {
		t.Fatalf("%d results of unknown tasks reached the stream", fb.published.Load())
	}
}

func TestResultBatchChecks(t *testing.T) {
	e := newEnv(t, envOpts{})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)
	other := e.onlineAgent(ipAmsterdam)
	target := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")
	task := e.assign(agent.NodeID, target, "ping", 60, `{}`)
	one := pingResult(task.String(), target.String(), time.Now().Add(-time.Second), 10, 4)

	send := func(c *agenttest.Client, batch protocol.ResultBatch) error {
		t.Helper()
		raw, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		req, err := c.Request(ctx, http.MethodPost, protocol.PathResults, raw, "")
		if err != nil {
			t.Fatal(err)
		}
		return c.Do(req, nil)
	}

	// A batch in another node's name.
	err := send(agent, protocol.ResultBatch{BatchID: agenttest.NewResultID(), NodeID: other.NodeID, SentAt: time.Now(), Results: []protocol.Result{one}})
	wantCode(t, err, http.StatusBadRequest, agentapi.CodeInvalid)

	// Another node cannot deliver results for a task that is not its own.
	ack, err := other.Upload(ctx, []protocol.Result{one})
	if err != nil || ack.Accepted != 0 || len(ack.Rejected) != 1 || ack.Rejected[0].Reason != agentapi.RejectUnknownTask {
		t.Fatalf("foreign task: %+v (%v)", ack, err)
	}

	// More results than a batch may hold.
	many := make([]protocol.Result, protocol.MaxResultsPerBatch+1)
	for i := range many {
		many[i] = protocol.Result{ID: agenttest.NewResultID(), TaskID: task.String(), Target: target.String(), Type: protocol.TypePing}
	}
	err = send(agent, protocol.ResultBatch{BatchID: agenttest.NewResultID(), NodeID: agent.NodeID, SentAt: time.Now(), Results: many})
	wantCode(t, err, http.StatusRequestEntityTooLarge, agentapi.CodeTooLarge)

	// Not JSON.
	req, _ := agent.Request(ctx, http.MethodPost, protocol.PathResults, []byte(`{"results": [`), "")
	wantCode(t, agent.Do(req, nil), http.StatusBadRequest, agentapi.CodeInvalid)

	// Of everything above, only the node's own valid result reaches the stream.
	if ack, err := agent.Upload(ctx, []protocol.Result{one}); err != nil || ack.Accepted != 1 {
		t.Fatalf("valid result: %+v (%v)", ack, err)
	}
	if n, err := e.bus.ResultsBacklog(ctx); err != nil || n != 1 {
		t.Fatalf("backlog = %d (%v), want 1", n, err)
	}
}

// TestClockOffsetCorrection: an agent whose clock is 30 s ahead (inside the
// accepted skew) gets its result times corrected by the offset the controller
// observed, and the result loses quality.
func TestClockOffsetCorrection(t *testing.T) {
	e := newEnv(t, envOpts{ingest: true})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)
	agent.Now = func() time.Time { return time.Now().Add(30 * time.Second) }
	target := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")
	task := e.assign(agent.NodeID, target, "ping", 60, `{}`)

	mustHeartbeat(t, agent, protocol.HeartbeatRequest{})
	offset := e.count(`SELECT clock_offset_ms FROM nodes WHERE id = $1`, agent.NodeID)
	if offset < 29_000 || offset > 31_000 {
		t.Fatalf("clock_offset_ms = %d, want about 30000", offset)
	}

	trueStart := time.Now().Add(-2 * time.Second)
	res := pingResult(task.String(), target.String(), trueStart.Add(30*time.Second), 10, 4)
	ack, err := agent.Upload(ctx, []protocol.Result{res})
	if err != nil || ack.Accepted != 1 {
		t.Fatalf("upload: %+v (%v)", ack, err)
	}
	eventually(t, 20*time.Second, "row in measurements", func() bool {
		return e.chCount(`SELECT count() FROM measurements WHERE result_id = ?`, res.ID) == 1
	})
	var startedAt, receivedAt time.Time
	var quality uint8
	if err := e.ch.QueryRow(ctx, `SELECT started_at, received_at, quality FROM measurements WHERE result_id = ?`, res.ID).Scan(&startedAt, &receivedAt, &quality); err != nil {
		t.Fatal(err)
	}
	if d := startedAt.Sub(trueStart); d < -1500*time.Millisecond || d > 1500*time.Millisecond {
		t.Fatalf("started_at is %s off the true start, the offset was not corrected", d)
	}
	if startedAt.After(receivedAt) {
		t.Fatalf("started_at %s after received_at %s", startedAt, receivedAt)
	}
	// 100 for a trusted node, minus 25 for an offset of 10 s or more.
	if quality != 75 {
		t.Fatalf("quality = %d, want 75", quality)
	}
}
