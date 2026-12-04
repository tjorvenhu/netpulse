package bus

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Key-value buckets. They hold state that several server processes share and
// that expires on its own. The prefix is put in front like for streams.
const (
	// BucketNonces holds the nonces of accepted agent requests for the
	// replay window (agentapi).
	BucketNonces = "NP_NONCES"
	// BucketTicks decides which process produces a periodic stream event
	// (sse.Broker).
	BucketTicks = "NP_TICKS"
	// BucketResultsSeen holds the IDs of late results that the ingest worker
	// is storing or has stored.
	BucketResultsSeen = "NP_RESULTS_SEEN"
)

var allBuckets = []string{BucketNonces, BucketTicks, BucketResultsSeen}

// StoreOptions configure a bucket or a counter stream. TTL is required.
type StoreOptions struct {
	// TTL is how long a key lives after its last write.
	TTL time.Duration
	// MaxBytes bounds the bucket. A full bucket refuses new keys (Claim and
	// Add return an error) and keeps the existing ones. Default 64 MiB.
	MaxBytes int64
	// Memory keeps the bucket in memory instead of on disk. Right for state
	// that is worthless after a NATS restart (nonces, rate limits).
	Memory bool
}

// Store is a key-value bucket with a time to live on JetStream.
type Store struct {
	kv   jetstream.KeyValue
	name string
	bus  *Bus
}

// Store creates or updates a bucket and returns it.
func (b *Bus) Store(ctx context.Context, bucket string, o StoreOptions) (*Store, error) {
	if o.TTL <= 0 {
		return nil, fmt.Errorf("bus: bucket %s: TTL is required", bucket)
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 64 << 20
	}
	storage := jetstream.FileStorage
	if o.Memory {
		storage = jetstream.MemoryStorage
	}
	name := b.StreamName(bucket)
	kv, err := b.js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{
		Bucket:      name,
		Description: "netpulse shared state, expires after " + o.TTL.String(),
		History:     1,
		TTL:         o.TTL,
		MaxBytes:    o.MaxBytes,
		Storage:     storage,
	})
	if err != nil {
		return nil, fmt.Errorf("bus: bucket %s: %w", name, err)
	}
	return &Store{kv: kv, name: name, bus: b}, nil
}

// DeleteStores removes all buckets of this prefix. Tests call it on cleanup.
func (b *Bus) DeleteStores(ctx context.Context) {
	for _, s := range allBuckets {
		_ = b.js.DeleteKeyValue(ctx, b.StreamName(s))
	}
}

// StoreKey turns arbitrary text into a valid key of fixed length: 128 bits of
// its SHA-256, base64url. Keys of a bucket must only be compared, never read
// back, so the hash loses nothing.
func StoreKey(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return base64.RawURLEncoding.EncodeToString(h[:16])
}

func (s *Store) available() error {
	if !s.bus.Connected() {
		return ErrUnavailable
	}
	return nil
}

// Claim stores value under key unless the key exists. won is true when this
// call stored it. Otherwise holder is the value stored by whoever came
// first. key must be a valid key (see StoreKey).
func (s *Store) Claim(ctx context.Context, key string, value []byte) (won bool, holder []byte, err error) {
	if err := s.available(); err != nil {
		return false, nil, err
	}
	_, err = s.kv.Create(ctx, key, value)
	if err == nil {
		return true, nil, nil
	}
	if !errors.Is(err, jetstream.ErrKeyExists) {
		return false, nil, fmt.Errorf("bus: claim in %s: %w", s.name, err)
	}
	e, err := s.kv.Get(ctx, key)
	switch {
	case errors.Is(err, jetstream.ErrKeyNotFound):
		// Expired between the two calls: the claim of the other side is
		// over, but it existed. Report it as taken.
		return false, nil, nil
	case err != nil:
		return false, nil, fmt.Errorf("bus: read claim in %s: %w", s.name, err)
	}
	return false, e.Value(), nil
}

// Delete removes key. A missing key is not an error.
func (s *Store) Delete(ctx context.Context, key string) error {
	if err := s.available(); err != nil {
		return err
	}
	if err := s.kv.Purge(ctx, key); err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return fmt.Errorf("bus: delete in %s: %w", s.name, err)
	}
	return nil
}

// StreamLimits holds rate limit counters (httpx.Limiter): one subject per
// caller and window below SubjectLimits, counted by the server.
const (
	StreamLimits  = "NP_LIMITS"
	SubjectLimits = "np.limits"
)

// Counters are atomic counters kept by the NATS server (a stream with
// message counters, NATS 2.12 or newer). Every increment is one publish
// whose acknowledgement carries the new total, so processes that count the
// same key at the same moment never retry.
type Counters struct {
	stream jetstream.Stream
	bus    *Bus
}

// Counters creates or updates the counter stream and returns it.
func (b *Bus) Counters(ctx context.Context, o StoreOptions) (*Counters, error) {
	if o.TTL <= 0 {
		return nil, errors.New("bus: counters: TTL is required")
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 64 << 20
	}
	storage := jetstream.FileStorage
	if o.Memory {
		storage = jetstream.MemoryStorage
	}
	st, err := b.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:              b.StreamName(StreamLimits),
		Description:       "rate limit counters shared by the API processes",
		Subjects:          []string{b.Subject(SubjectLimits + ".>")},
		Retention:         jetstream.LimitsPolicy,
		Storage:           storage,
		Discard:           jetstream.DiscardOld,
		MaxAge:            o.TTL,
		MaxBytes:          o.MaxBytes,
		MaxMsgsPerSubject: 1,
		AllowMsgCounter:   true,
	})
	if err != nil {
		return nil, fmt.Errorf("bus: counters: %w", err)
	}
	return &Counters{stream: st, bus: b}, nil
}

// subject maps any key to a subject: keys hold addresses with dots and
// colons, which are not valid subject tokens.
func (c *Counters) subject(key string) string {
	return c.bus.Subject(SubjectLimits + "." + StoreKey(key))
}

func (c *Counters) incr(ctx context.Context, key string, n int) (int, error) {
	ack, err := c.bus.js.PublishMsg(ctx, &nats.Msg{Subject: c.subject(key), Header: nats.Header{"Nats-Incr": []string{strconv.Itoa(n)}}})
	if err != nil {
		return 0, fmt.Errorf("bus: counter: %w", err)
	}
	v, err := strconv.Atoi(ack.Value)
	if err != nil {
		return 0, fmt.Errorf("bus: counter value %q: %w", ack.Value, err)
	}
	return v, nil
}

// Add adds n to the counter under key unless the sum would exceed limit. It
// returns the counter after the call and whether n was added. n = 0 reads
// the counter. key is any text. A counter expires TTL after its last change.
//
// A request that does not fit is counted and taken back at once. In between,
// a concurrent request of the same key can see the higher value and be
// refused although it would have fit: near the limit the shared counter is
// slightly stricter than the exact one.
func (c *Counters) Add(ctx context.Context, key string, n, limit int) (count int, added bool, err error) {
	if !c.bus.Connected() {
		return 0, false, ErrUnavailable
	}
	if n == 0 {
		cur, err := c.read(ctx, key)
		return cur, cur <= limit, err
	}
	if n > limit {
		cur, err := c.read(ctx, key)
		return cur, false, err
	}
	v, err := c.incr(ctx, key, n)
	if err != nil {
		return 0, false, err
	}
	if v <= limit {
		return v, true, nil
	}
	if _, err := c.incr(ctx, key, -n); err != nil {
		return v - n, false, err
	}
	return v - n, false, nil
}

func (c *Counters) read(ctx context.Context, key string) (int, error) {
	m, err := c.stream.GetLastMsgForSubject(ctx, c.subject(key))
	if errors.Is(err, jetstream.ErrMsgNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("bus: read counter: %w", err)
	}
	var body struct {
		Val string `json:"val"`
	}
	if err := json.Unmarshal(m.Data, &body); err != nil {
		return 0, fmt.Errorf("bus: read counter: %w", err)
	}
	v, _ := strconv.Atoi(body.Val)
	return v, nil
}

// Delete resets the counter under key.
func (c *Counters) Delete(ctx context.Context, key string) error {
	if !c.bus.Connected() {
		return ErrUnavailable
	}
	if err := c.stream.Purge(ctx, jetstream.WithPurgeSubject(c.subject(key))); err != nil {
		return fmt.Errorf("bus: reset counter: %w", err)
	}
	return nil
}
