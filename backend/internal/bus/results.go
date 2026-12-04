package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Headers of a message on StreamResults.
const (
	HeaderEncoding   = "Np-Encoding"
	EncodingZstdJSON = "zstd+json"
	HeaderDLQReason  = "Np-Dlq-Reason"
	HeaderDLQSubject = "Np-Dlq-Subject"
)

// EnvelopeVersion is the current version of ResultEnvelope.
const EnvelopeVersion = 1

// ResultEnvelope is the payload on np.results.<node_id>: the metadata of the
// upload a result arrived in, plus the results themselves. The API publishes
// one result per message so that the result ID can serve as the JetStream
// message ID (server-side deduplication) and a single bad result can be
// dead-lettered alone. The format allows several.
type ResultEnvelope struct {
	V           int       `json:"v"`
	BatchID     string    `json:"batch_id"`
	NodeID      string    `json:"node_id"`
	PlanVersion string    `json:"plan_version,omitempty"`
	SentAt      time.Time `json:"sent_at"`
	ReceivedAt  time.Time `json:"received_at"`
	// ClockOffsetMs is the node's clock offset known when the batch was
	// accepted (agent clock minus controller clock). The ingest worker
	// corrects agent timestamps with it.
	ClockOffsetMs int64             `json:"clock_offset_ms"`
	Results       []protocol.Result `json:"results"`
}

var (
	zenc, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	zdec, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxMemory(64<<20))
)

// EncodeEnvelope serializes an envelope (JSON, zstd).
func EncodeEnvelope(env *ResultEnvelope) ([]byte, error) {
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("bus: encode envelope: %w", err)
	}
	return zenc.EncodeAll(raw, make([]byte, 0, len(raw)/2+64)), nil
}

// DecodeEnvelope parses a payload produced by EncodeEnvelope.
func DecodeEnvelope(data []byte) (*ResultEnvelope, error) {
	raw, err := zdec.DecodeAll(data, nil)
	if err != nil {
		return nil, fmt.Errorf("bus: decompress envelope: %w", err)
	}
	var env ResultEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("bus: decode envelope: %w", err)
	}
	if env.V != EnvelopeVersion {
		return nil, fmt.Errorf("bus: unsupported envelope version %d", env.V)
	}
	return &env, nil
}

// ResultMessage is one encoded envelope with its deduplication ID.
type ResultMessage struct {
	ID   string // result ID, chosen by the node; see ResultMsgID
	Data []byte
}

// ResultMsgID is the Nats-Msg-Id of a result: the node ID and the result ID.
// The result ID alone is chosen by the node, and the duplicate window spans
// the whole stream: a node that reused the ID of another node's result would
// make JetStream drop that result as a duplicate.
func ResultMsgID(nodeID, resultID string) string {
	return nodeID + "/" + resultID
}

// PublishResults stores the messages on StreamResults and waits for every
// acknowledgement. duplicate[i] is true when JetStream had already stored a
// message of the same node with the same ID inside the duplicate window. On error nothing may
// be assumed about the batch: the caller reports the failure and the agent
// sends the batch again, which is safe because of the message IDs.
func (b *Bus) PublishResults(ctx context.Context, nodeID string, msgs []ResultMessage) (duplicate []bool, err error) {
	if !b.Connected() {
		return nil, ErrUnavailable
	}
	subject := b.Subject(ResultsSubject(nodeID))
	futures := make([]jetstream.PubAckFuture, 0, len(msgs))
	for _, m := range msgs {
		msg := &nats.Msg{Subject: subject, Data: m.Data, Header: nats.Header{HeaderEncoding: []string{EncodingZstdJSON}}}
		f, err := b.js.PublishMsgAsync(msg, jetstream.WithMsgID(ResultMsgID(nodeID, m.ID)))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		futures = append(futures, f)
	}
	duplicate = make([]bool, len(msgs))
	for i, f := range futures {
		select {
		case ack := <-f.Ok():
			duplicate[i] = ack.Duplicate
		case err := <-f.Err():
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, ctx.Err())
		}
	}
	return duplicate, nil
}

// ResultsBacklog returns how many results wait in the stream (not yet
// acknowledged by the ingest worker). The stream is a work queue, so its
// message count is the backlog.
func (b *Bus) ResultsBacklog(ctx context.Context) (uint64, error) {
	s, err := b.js.Stream(ctx, b.StreamName(StreamResults))
	if err != nil {
		return 0, fmt.Errorf("bus: results stream: %w", err)
	}
	return s.CachedInfo().State.Msgs, nil
}

// IngestConsumer creates or resumes the durable work-queue consumer.
func (b *Bus) IngestConsumer(ctx context.Context, maxAckPending int) (jetstream.Consumer, error) {
	if maxAckPending < 1000 {
		maxAckPending = 1000
	}
	cons, err := b.js.CreateOrUpdateConsumer(ctx, b.StreamName(StreamResults), jetstream.ConsumerConfig{
		Durable:       ConsumerIngest,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       60 * time.Second,
		MaxAckPending: maxAckPending,
		MaxDeliver:    -1, // the worker dead-letters by cause, see ingest
	})
	if err != nil {
		return nil, fmt.Errorf("bus: ingest consumer: %w", err)
	}
	return cons, nil
}

// DeadLetter copies a message to StreamDLQ with the reason attached. The
// caller terminates the original afterwards.
func (b *Bus) DeadLetter(ctx context.Context, m jetstream.Msg, reason string) error {
	hdr := nats.Header{}
	for k, v := range m.Headers() {
		if k == jetstream.MsgIDHeader {
			continue
		}
		hdr[k] = v
	}
	if len(reason) > 500 {
		reason = reason[:500]
	}
	hdr.Set(HeaderDLQReason, reason)
	hdr.Set(HeaderDLQSubject, b.unprefixed(m.Subject()))
	msg := &nats.Msg{Subject: b.Subject(SubjectDLQ + ".results"), Data: m.Data(), Header: hdr}
	if _, err := b.js.PublishMsg(ctx, msg); err != nil {
		return fmt.Errorf("bus: dead letter: %w", err)
	}
	return nil
}

// StreamMessages returns the number of messages currently held in a stream.
func (b *Bus) StreamMessages(ctx context.Context, stream string) (uint64, error) {
	s, err := b.js.Stream(ctx, b.StreamName(stream))
	if err != nil {
		if errors.Is(err, jetstream.ErrStreamNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("bus: stream %s: %w", stream, err)
	}
	return s.CachedInfo().State.Msgs, nil
}
