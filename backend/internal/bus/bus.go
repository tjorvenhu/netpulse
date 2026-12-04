// Package bus wraps NATS JetStream: the durable buffer between the result API
// and the ClickHouse writer, and the event fan-out between roles.
//
// All names are constants here. A prefix (NETPULSE_NATS_PREFIX, or a random
// one per test) is put in front of every stream and subject so that several
// installations and parallel tests can share one NATS server. Callers always
// pass the unprefixed subject.
package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Streams.
const (
	StreamResults = "NP_RESULTS" // work queue, one message per measurement result
	StreamEvents  = "NP_EVENTS"  // fan-out, kept 24 h
	StreamDLQ     = "NP_DLQ"     // poison messages of the ingest worker
)

// ConsumerIngest is the durable work-queue consumer of StreamResults.
const ConsumerIngest = "ingest"

// Subjects, without prefix.
const (
	SubjectResults        = "np.results"            // np.results.<node_id>
	SubjectNodeEvents     = "np.events.node"        // np.events.node.<kind>
	SubjectIncidentEvents = "np.events.incident"    // np.events.incident.<kind>
	SubjectAnomaly        = "np.events.anomaly"     //
	SubjectRouting        = "np.events.routing"     //
	SubjectMeasurement    = "np.events.measurement" // sampled live results
	SubjectRolloutEvents  = "np.events.rollout"     // np.events.rollout.<kind>, see package releases
	SubjectLive           = "np.live"               // np.live.<poll>: events of shared stream polls, core NATS only, not stored (see Live)
	SubjectDLQ            = "np.dlq"                // np.dlq.results
)

// Kinds published below SubjectNodeEvents by the core.
const (
	NodeEventStatus       = "status"
	NodeEventRegistered   = "registered"
	NodeEventNetwork      = "network_change"
	NodeEventLocation     = "location_change"
	NodeEventRenamed      = "renamed"
	NodeEventCapabilities = "capabilities_change"
	NodeEventRetired      = "retired"
	NodeEventMassOffline  = "mass_offline"
	// NodeEventMassOfflineResolved: the mass offline that was announced is
	// over, most of its nodes report again (or it was closed after its time
	// limit, see nodes.MassOfflineResolvedEvent).
	NodeEventMassOfflineResolved = "mass_offline_resolved"
	// NodeEventVersion: the agent reports another version than before. Only
	// a signal (dynamic node groups can select by version), no node_events
	// row is written for it.
	NodeEventVersion = "version_change"
)

// EventsMaxAge is the retention of StreamEvents.
const EventsMaxAge = 24 * time.Hour

// NodeSubject returns np.events.node.<kind>.
func NodeSubject(kind string) string { return SubjectNodeEvents + "." + kind }

// ResultsSubject returns np.results.<node_id>.
func ResultsSubject(nodeID string) string { return SubjectResults + "." + nodeID }

// ErrUnavailable is returned when NATS cannot take a message right now. The
// caller must keep the data and try again later.
var ErrUnavailable = errors.New("bus: unavailable")

// Publisher publishes a JSON event. Publish returns once JetStream stored the
// message.
type Publisher interface {
	Publish(ctx context.Context, subject string, v any) error
}

// Message is an event received from a subscription.
type Message struct {
	Subject string // without prefix
	Data    []byte
	Time    time.Time // when the stream stored it (zero for live subscriptions)
}

// Decode unmarshals the JSON payload.
func (m Message) Decode(v any) error { return json.Unmarshal(m.Data, v) }

// Handler processes one event. For durable subscriptions a returned error
// makes JetStream deliver the message again.
type Handler func(ctx context.Context, msg Message) error

// Subscription is stopped with Stop.
type Subscription interface {
	Stop()
}

// Subscriber receives events.
type Subscriber interface {
	// Subscribe delivers events published from now on (live fan-out, nothing
	// is replayed, a slow handler loses nothing but delays its own queue).
	Subscribe(ctx context.Context, subject string, h Handler) (Subscription, error)
	// SubscribeDurable creates or resumes a named consumer on StreamEvents.
	// Each event is delivered at least once per name, also across restarts.
	SubscribeDurable(ctx context.Context, name, subject string, h Handler) (Subscription, error)
}

// Options configures Connect.
type Options struct {
	URL    string
	Prefix string // optional, see package comment
	Name   string // connection name shown in NATS monitoring
	Logger *slog.Logger

	// Results stream.
	DedupWindow     time.Duration // default 10 min
	ResultsMaxBytes int64         // default 2 GiB
}

// Bus is a NATS connection with the NetPulse streams.
type Bus struct {
	nc     *nats.Conn
	js     jetstream.JetStream
	prefix string
	logger *slog.Logger
	opts   Options
}

var (
	_ Publisher  = (*Bus)(nil)
	_ Subscriber = (*Bus)(nil)
)

// Connect opens the connection. It does not create streams: call EnsureStreams.
func Connect(opts Options) (*Bus, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Name == "" {
		opts.Name = "netpulse-server"
	}
	if opts.DedupWindow <= 0 {
		opts.DedupWindow = 10 * time.Minute
	}
	if opts.ResultsMaxBytes <= 0 {
		opts.ResultsMaxBytes = 2 << 30
	}
	if strings.ContainsAny(opts.Prefix, ".*> ") {
		return nil, fmt.Errorf("bus: invalid prefix %q", opts.Prefix)
	}
	logger := opts.Logger
	nc, err := nats.Connect(opts.URL,
		nats.Name(opts.Name),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(time.Second),
		nats.Timeout(5*time.Second),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil { // nil on our own Close
				logger.Warn("nats disconnected", "error", err)
			}
		}),
		nats.ReconnectHandler(func(c *nats.Conn) {
			logger.Info("nats reconnected", "server", c.ConnectedUrlRedacted())
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("bus: connect: %w", err)
	}
	js, err := jetstream.New(nc, jetstream.WithPublishAsyncMaxPending(16384))
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("bus: jetstream: %w", err)
	}
	return &Bus{nc: nc, js: js, prefix: opts.Prefix, logger: logger, opts: opts}, nil
}

// Close drains outstanding publishes and closes the connection.
func (b *Bus) Close() {
	select {
	case <-b.js.PublishAsyncComplete():
	case <-time.After(3 * time.Second):
	}
	b.nc.Close()
}

// Connected reports whether the connection is currently up.
func (b *Bus) Connected() bool { return b.nc.Status() == nats.CONNECTED }

// Ping checks that the server answers and JetStream is enabled.
func (b *Bus) Ping(ctx context.Context) error {
	if !b.Connected() {
		return ErrUnavailable
	}
	if _, err := b.js.AccountInfo(ctx); err != nil {
		return fmt.Errorf("bus: jetstream: %w", err)
	}
	return nil
}

// StreamName returns the prefixed name of a stream.
func (b *Bus) StreamName(stream string) string {
	if b.prefix == "" {
		return stream
	}
	return b.prefix + "_" + stream
}

// Subject returns the prefixed form of a subject.
func (b *Bus) Subject(subject string) string {
	if b.prefix == "" {
		return subject
	}
	return b.prefix + "." + subject
}

func (b *Bus) unprefixed(subject string) string {
	if b.prefix == "" {
		return subject
	}
	return strings.TrimPrefix(subject, b.prefix+".")
}

// EnsureStreams creates the streams or updates them to the current settings.
func (b *Bus) EnsureStreams(ctx context.Context) error {
	configs := []jetstream.StreamConfig{
		{
			Name:        b.StreamName(StreamResults),
			Description: "measurement results waiting for the ingest worker",
			Subjects:    []string{b.Subject(SubjectResults + ".>")},
			Retention:   jetstream.WorkQueuePolicy,
			Storage:     jetstream.FileStorage,
			Discard:     jetstream.DiscardNew,
			MaxBytes:    b.opts.ResultsMaxBytes,
			MaxAge:      72 * time.Hour,
			Duplicates:  b.opts.DedupWindow,
		},
		{
			Name:        b.StreamName(StreamEvents),
			Description: "platform events for fan-out between roles",
			Subjects:    []string{b.Subject("np.events.>")},
			Retention:   jetstream.LimitsPolicy,
			Storage:     jetstream.FileStorage,
			Discard:     jetstream.DiscardOld,
			MaxBytes:    256 << 20,
			MaxAge:      EventsMaxAge,
			Duplicates:  2 * time.Minute,
		},
		{
			Name:        b.StreamName(StreamDLQ),
			Description: "messages the ingest worker could not process",
			Subjects:    []string{b.Subject(SubjectDLQ + ".>")},
			Retention:   jetstream.LimitsPolicy,
			Storage:     jetstream.FileStorage,
			Discard:     jetstream.DiscardOld,
			MaxBytes:    512 << 20,
			MaxAge:      14 * 24 * time.Hour,
			Duplicates:  2 * time.Minute,
		},
	}
	for _, cfg := range configs {
		if _, err := b.js.CreateOrUpdateStream(ctx, cfg); err != nil {
			return fmt.Errorf("bus: stream %s: %w", cfg.Name, err)
		}
	}
	return nil
}

// DeleteStreams removes all streams and key-value buckets of this prefix.
// Tests call it on cleanup.
func (b *Bus) DeleteStreams(ctx context.Context) {
	for _, s := range []string{StreamResults, StreamEvents, StreamDLQ, StreamLimits} {
		_ = b.js.DeleteStream(ctx, b.StreamName(s))
	}
	b.DeleteStores(ctx)
}

// Publish implements Publisher.
func (b *Bus) Publish(ctx context.Context, subject string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("bus: encode %s: %w", subject, err)
	}
	if !b.Connected() {
		return ErrUnavailable
	}
	if _, err := b.js.Publish(ctx, b.Subject(subject), data); err != nil {
		return fmt.Errorf("bus: publish %s: %w", subject, err)
	}
	return nil
}

// PublishAsync publishes an event without waiting for the acknowledgement.
// It is meant for high-rate, lossy events such as sampled live measurements.
func (b *Bus) PublishAsync(subject string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("bus: encode %s: %w", subject, err)
	}
	if !b.Connected() {
		return ErrUnavailable
	}
	return b.nc.Publish(b.Subject(subject), data)
}

type coreSub struct{ sub *nats.Subscription }

func (s coreSub) Stop() { _ = s.sub.Unsubscribe() }

// Subscribe implements Subscriber.
func (b *Bus) Subscribe(ctx context.Context, subject string, h Handler) (Subscription, error) {
	sub, err := b.nc.Subscribe(b.Subject(subject), func(m *nats.Msg) {
		if err := h(ctx, Message{Subject: b.unprefixed(m.Subject), Data: m.Data}); err != nil {
			b.logger.Warn("event handler failed", "subject", m.Subject, "error", err)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("bus: subscribe %s: %w", subject, err)
	}
	// A burst (mass offline) must not drop events for a slow consumer.
	_ = sub.SetPendingLimits(65536, 64<<20)
	return coreSub{sub}, nil
}

type durableSub struct{ cc jetstream.ConsumeContext }

func (s durableSub) Stop() { s.cc.Stop() }

// SubscribeDurable implements Subscriber.
func (b *Bus) SubscribeDurable(ctx context.Context, name, subject string, h Handler) (Subscription, error) {
	cons, err := b.js.CreateOrUpdateConsumer(ctx, b.StreamName(StreamEvents), jetstream.ConsumerConfig{
		Durable:       name,
		FilterSubject: b.Subject(subject),
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       30 * time.Second,
		DeliverPolicy: jetstream.DeliverNewPolicy,
		MaxDeliver:    10,
	})
	if err != nil {
		return nil, fmt.Errorf("bus: consumer %s: %w", name, err)
	}
	cc, err := cons.Consume(func(m jetstream.Msg) {
		msg := Message{Subject: b.unprefixed(m.Subject()), Data: m.Data()}
		if md, err := m.Metadata(); err == nil {
			msg.Time = md.Timestamp
		}
		if err := h(ctx, msg); err != nil {
			b.logger.Warn("event handler failed", "consumer", name, "subject", m.Subject(), "error", err)
			_ = m.NakWithDelay(2 * time.Second)
			return
		}
		_ = m.Ack()
	})
	if err != nil {
		return nil, fmt.Errorf("bus: consume %s: %w", name, err)
	}
	return durableSub{cc}, nil
}
