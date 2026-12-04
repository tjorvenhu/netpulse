package bus

import (
	"context"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
)

// TicksTTL is how long a claim on BucketTicks lasts. It only has to outlive
// the interval it names.
const TicksTTL = 5 * time.Minute

// Live is the bus as the live streams use it (sse.Bus): plain NATS fan-out,
// so that every API process receives every message, and claims on
// BucketTicks, so that one process per interval produces a shared event.
type Live struct {
	b     *Bus
	ticks *Store
}

// Live creates the claim bucket and returns the adapter.
func (b *Bus) Live(ctx context.Context) (*Live, error) {
	ticks, err := b.Store(ctx, BucketTicks, StoreOptions{TTL: TicksTTL, Memory: true, MaxBytes: 8 << 20})
	if err != nil {
		return nil, err
	}
	return &Live{b: b, ticks: ticks}, nil
}

// Subscribe delivers every message on subject from now on. Messages that
// arrive while NATS is disconnected are lost: the streams reconcile by
// polling.
func (l *Live) Subscribe(_ context.Context, subject string, fn func(subject string, data []byte)) (func(), error) {
	sub, err := l.b.nc.Subscribe(l.b.Subject(subject), func(m *nats.Msg) {
		fn(l.b.unprefixed(m.Subject), m.Data)
	})
	if err != nil {
		return nil, fmt.Errorf("bus: subscribe %s: %w", subject, err)
	}
	// A burst (mass offline) must not cut the subscription.
	_ = sub.SetPendingLimits(65536, 64<<20)
	return func() { _ = sub.Unsubscribe() }, nil
}

// Publish sends data on subject without storing it. Use it only for subjects
// outside the streams (SubjectLive).
func (l *Live) Publish(_ context.Context, subject string, data []byte) error {
	if !l.b.Connected() {
		return ErrUnavailable
	}
	if err := l.b.nc.Publish(l.b.Subject(subject), data); err != nil {
		return fmt.Errorf("bus: publish %s: %w", subject, err)
	}
	return nil
}

// Claim reports whether this process is the first to claim key.
func (l *Live) Claim(ctx context.Context, key string) (bool, error) {
	won, _, err := l.ticks.Claim(ctx, StoreKey(key), nil)
	return won, err
}

// Connected reports whether NATS is connected.
func (l *Live) Connected() bool { return l.b.Connected() }
