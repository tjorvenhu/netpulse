package bus_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

func connect(t *testing.T, url, prefix string, opts bus.Options) *bus.Bus {
	t.Helper()
	opts.URL, opts.Prefix = url, prefix
	opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	b, err := bus.Connect(opts)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		b.DeleteStreams(ctx)
		b.Close()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.EnsureStreams(ctx); err != nil {
		t.Fatalf("streams: %v", err)
	}
	// Idempotent: a second process starting up changes nothing.
	if err := b.EnsureStreams(ctx); err != nil {
		t.Fatalf("streams, second call: %v", err)
	}
	return b
}

type collector struct {
	mu   sync.Mutex
	msgs []bus.Message
}

func (c *collector) handle(_ context.Context, m bus.Message) error {
	c.mu.Lock()
	c.msgs = append(c.msgs, m)
	c.mu.Unlock()
	return nil
}

func (c *collector) snapshot() []bus.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]bus.Message(nil), c.msgs...)
}

func (c *collector) wait(t *testing.T, n int) []bus.Message {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := c.snapshot(); len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("received %d messages, want %d", len(c.snapshot()), n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestInvalidPrefix(t *testing.T) {
	if _, err := bus.Connect(bus.Options{URL: "nats://127.0.0.1:1", Prefix: "a.b"}); err == nil {
		t.Fatal("a prefix with a dot must be refused")
	}
}

func TestEnvelopeRoundTrip(t *testing.T) {
	in := &bus.ResultEnvelope{
		V: bus.EnvelopeVersion, BatchID: "b", NodeID: "n", PlanVersion: "p", ClockOffsetMs: -1234,
		SentAt: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC), ReceivedAt: time.Date(2026, 3, 1, 12, 0, 1, 0, time.UTC),
		Results: []protocol.Result{{ID: "r1", Type: protocol.TypePing, Success: true, Ping: &protocol.PingResult{Sent: 4, Received: 4, AvgMs: 1.5}}},
	}
	data, err := bus.EncodeEnvelope(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := bus.DecodeEnvelope(data)
	if err != nil {
		t.Fatal(err)
	}
	if out.NodeID != "n" || out.ClockOffsetMs != -1234 || !out.ReceivedAt.Equal(in.ReceivedAt) || len(out.Results) != 1 || out.Results[0].Ping.AvgMs != 1.5 {
		t.Fatalf("round trip: %+v", out)
	}
	if _, err := bus.DecodeEnvelope([]byte("not zstd")); err == nil {
		t.Fatal("garbage decoded")
	}
	in.V = 99
	data, _ = bus.EncodeEnvelope(in)
	if _, err := bus.DecodeEnvelope(data); err == nil {
		t.Fatal("unknown envelope version accepted")
	}
}

func TestPublishSubscribe(t *testing.T) {
	url, prefix := testdb.NATS(t)
	b := connect(t, url, prefix, bus.Options{})
	other := connect(t, url, prefix+"x", bus.Options{})
	ctx := context.Background()

	if err := b.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if b.StreamName(bus.StreamResults) != prefix+"_NP_RESULTS" || b.Subject("np.events.anomaly") != prefix+".np.events.anomaly" {
		t.Fatalf("prefixing: %s %s", b.StreamName(bus.StreamResults), b.Subject("np.events.anomaly"))
	}

	var status, all, foreign collector
	sub, err := b.Subscribe(ctx, bus.NodeSubject(bus.NodeEventStatus), status.handle)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Subscribe(ctx, "np.events.>", all.handle); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Subscribe(ctx, "np.events.>", foreign.handle); err != nil {
		t.Fatal(err)
	}

	type payload struct {
		N int `json:"n"`
	}
	if err := b.Publish(ctx, bus.NodeSubject(bus.NodeEventStatus), payload{1}); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, bus.SubjectAnomaly, payload{2}); err != nil {
		t.Fatal(err)
	}
	if err := b.PublishAsync(bus.SubjectMeasurement, payload{3}); err != nil {
		t.Fatal(err)
	}
	got := all.wait(t, 3)
	if got[0].Subject != "np.events.node.status" {
		t.Fatalf("subject = %q, want it without the prefix", got[0].Subject)
	}
	var p payload
	if err := got[0].Decode(&p); err != nil || p.N != 1 {
		t.Fatalf("payload: %+v (%v)", p, err)
	}
	if n := len(status.wait(t, 1)); n != 1 {
		t.Fatalf("status subscriber got %d messages, want 1", n)
	}

	// Another prefix on the same server sees nothing: this is what keeps
	// parallel test runs and several installations apart.
	time.Sleep(200 * time.Millisecond)
	if n := len(foreign.snapshot()); n != 0 {
		t.Fatalf("subscriber of another prefix received %d messages", n)
	}
	// Events are kept in the stream for the durable consumers.
	if n, err := b.StreamMessages(ctx, bus.StreamEvents); err != nil || n != 3 {
		t.Fatalf("events in the stream = %d (%v), want 3", n, err)
	}

	sub.Stop()
	if err := b.Publish(ctx, bus.NodeSubject(bus.NodeEventStatus), payload{4}); err != nil {
		t.Fatal(err)
	}
	all.wait(t, 4)
	if n := len(status.snapshot()); n != 1 {
		t.Fatalf("stopped subscriber got %d messages, want 1", n)
	}

	// A value that cannot be encoded is an error, not a panic or an empty event.
	if err := b.Publish(ctx, bus.SubjectAnomaly, func() {}); err == nil {
		t.Fatal("unencodable payload published")
	}
}

func TestDurableSubscription(t *testing.T) {
	url, prefix := testdb.NATS(t)
	b := connect(t, url, prefix, bus.Options{})
	ctx := context.Background()

	var mu sync.Mutex
	var seen []string
	attempts := map[string]int{}
	handler := func(_ context.Context, m bus.Message) error {
		var s string
		if err := m.Decode(&s); err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		attempts[s]++
		if s == "flaky" && attempts[s] == 1 {
			return errors.New("first attempt fails")
		}
		if m.Time.IsZero() {
			return errors.New("durable message without stream time")
		}
		seen = append(seen, s)
		return nil
	}
	have := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
	waitFor := func(n int) []string {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for len(have()) < n {
			if time.Now().After(deadline) {
				t.Fatalf("handled %v, want %d messages", have(), n)
			}
			time.Sleep(20 * time.Millisecond)
		}
		return have()
	}

	sub, err := b.SubscribeDurable(ctx, "incidents", "np.events.incident.>", handler)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, bus.SubjectIncidentEvents+".opened", "first"); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, bus.SubjectAnomaly, "not for this consumer"); err != nil {
		t.Fatal(err)
	}
	waitFor(1)

	// While the consumer is away, events wait for it.
	sub.Stop()
	if err := b.Publish(ctx, bus.SubjectIncidentEvents+".updated", "while away"); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, bus.SubjectIncidentEvents+".updated", "flaky"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if got := have(); len(got) != 1 {
		t.Fatalf("stopped consumer handled %v", got)
	}
	sub, err = b.SubscribeDurable(ctx, "incidents", "np.events.incident.>", handler)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Stop()
	got := waitFor(3)
	if got[0] != "first" || got[1] != "while away" || got[2] != "flaky" {
		t.Fatalf("handled %v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts["flaky"] != 2 || attempts["first"] != 1 {
		t.Fatalf("attempts = %v: a failed handler is retried, a successful one is not", attempts)
	}
}

func TestResultStream(t *testing.T) {
	url, prefix := testdb.NATS(t)
	b := connect(t, url, prefix, bus.Options{})
	ctx := context.Background()

	msgs := []bus.ResultMessage{{ID: "r1", Data: []byte("one")}, {ID: "r2", Data: []byte("two")}, {ID: "r3", Data: []byte("three")}}
	dup, err := b.PublishResults(ctx, "node-a", msgs)
	if err != nil {
		t.Fatal(err)
	}
	if len(dup) != 3 || dup[0] || dup[1] || dup[2] {
		t.Fatalf("first publish: duplicates = %v", dup)
	}
	// The resend of a batch, extended by one new result.
	dup, err = b.PublishResults(ctx, "node-a", append(msgs, bus.ResultMessage{ID: "r4", Data: []byte("four")}))
	if err != nil {
		t.Fatal(err)
	}
	if !dup[0] || !dup[1] || !dup[2] || dup[3] {
		t.Fatalf("resend: duplicates = %v, want the first three", dup)
	}
	if n, err := b.ResultsBacklog(ctx); err != nil || n != 4 {
		t.Fatalf("backlog = %d (%v), want 4", n, err)
	}
	// The result ID is the node's choice. Another node that sends the ID
	// of node-a's result is not a resend of it, and node-a's next result
	// is not lost because node-b used its ID first.
	dup, err = b.PublishResults(ctx, "node-b", []bus.ResultMessage{{ID: "r1", Data: []byte("b-one")}, {ID: "r5", Data: []byte("b-five")}})
	if err != nil {
		t.Fatal(err)
	}
	if dup[0] || dup[1] {
		t.Fatalf("other node: duplicates = %v, want none", dup)
	}
	dup, err = b.PublishResults(ctx, "node-a", []bus.ResultMessage{{ID: "r5", Data: []byte("five")}})
	if err != nil {
		t.Fatal(err)
	}
	if dup[0] {
		t.Fatal("node-a's result dropped as a duplicate of node-b's")
	}
	if n, err := b.ResultsBacklog(ctx); err != nil || n != 7 {
		t.Fatalf("backlog = %d (%v), want 7", n, err)
	}

	cons, err := b.IngestConsumer(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := cons.Fetch(10, jetstream.FetchMaxWait(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var got []jetstream.Msg
	for m := range batch.Messages() {
		got = append(got, m)
	}
	if len(got) != 7 {
		t.Fatalf("fetched %d messages, want 7", len(got))
	}
	if string(got[0].Data()) != "one" || got[0].Headers().Get(bus.HeaderEncoding) != bus.EncodingZstdJSON {
		t.Fatalf("first message: %q %v", got[0].Data(), got[0].Headers())
	}
	if id := got[0].Headers().Get(jetstream.MsgIDHeader); id != bus.ResultMsgID("node-a", "r1") {
		t.Fatalf("message id %q", id)
	}

	// One is dead-lettered, the others acknowledged: the work queue is empty
	// and the dead letter stream holds the bad one with its reason.
	if err := b.DeadLetter(ctx, got[3], "cannot be decoded"); err != nil {
		t.Fatal(err)
	}
	if err := got[3].Term(); err != nil {
		t.Fatal(err)
	}
	for _, m := range append(got[:3:3], got[4:]...) {
		if err := m.DoubleAck(ctx); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, err := b.ResultsBacklog(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backlog = %d after acknowledging everything", n)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n, err := b.StreamMessages(ctx, bus.StreamDLQ); err != nil || n != 1 {
		t.Fatalf("dead letters = %d (%v), want 1", n, err)
	}

	// An acknowledged result that is sent again inside the duplicate window is
	// still recognised: the stream remembers IDs, not only stored messages.
	dup, err = b.PublishResults(ctx, "node-a", msgs[:1])
	if err != nil || !dup[0] {
		t.Fatalf("resend after ack: duplicates = %v (%v)", dup, err)
	}
}

// TestResultStreamFull: when the stream reaches its size limit, new results
// are refused with an error instead of pushing out results that wait for the
// ingest worker.
func TestResultStreamFull(t *testing.T) {
	url, prefix := testdb.NATS(t)
	b := connect(t, url, prefix, bus.Options{ResultsMaxBytes: 256 << 10})
	ctx := context.Background()

	payload := make([]byte, 16<<10)
	_, _ = rand.Read(payload)
	var stored int
	var publishErr error
	for i := range 64 {
		id := string(bytes.Repeat([]byte{byte('a' + i%26)}, 1+i/26))
		if _, publishErr = b.PublishResults(ctx, "node-a", []bus.ResultMessage{{ID: id, Data: payload}}); publishErr != nil {
			break
		}
		stored++
	}
	if publishErr == nil {
		t.Fatalf("stored %d x 16 KiB in a 256 KiB stream without an error", stored)
	}
	if !errors.Is(publishErr, bus.ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", publishErr)
	}
	if stored == 0 {
		t.Fatal("nothing fit into the stream")
	}
	if n, err := b.ResultsBacklog(ctx); err != nil || int(n) != stored {
		t.Fatalf("backlog = %d (%v), want the %d stored messages", n, err, stored)
	}
}
