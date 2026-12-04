package notify

import (
	"context"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestJudgeDeliveries(t *testing.T) {
	cases := []struct {
		name   string
		c      deliveryCounts
		state  health.State
		detail string
	}{
		{"idle", deliveryCounts{}, health.StateOK, ""},
		{"working", deliveryCounts{Pending: 3, Failed24h: 2, Sent24h: 40}, health.StateOK, ""},
		{"behind", deliveryCounts{Pending: 3, Overdue: 2}, health.StateDegraded, "2 deliveries wait longer than 10 minutes"},
		{"nothing gets through", deliveryCounts{Failed24h: 5}, health.StateDegraded, "every delivery of the last 24 hours failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := judgeDeliveries(c.c); got.State != c.state || got.Detail != c.detail {
				t.Fatalf("got %s %q, want %s %q", got.State, got.Detail, c.state, c.detail)
			}
		})
	}
}

func TestNotifyHealth(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	e := newEngine(t, pool, clock, nil)
	ctx := context.Background()
	if got := e.Health(ctx); got.State != health.StateOK {
		t.Fatalf("empty queue: %+v", got)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO notification_channels (id, name, kind, config_enc) VALUES (gen_random_uuid(), 'ops', 'webhook', '\x00')`); err != nil {
		t.Fatal(err)
	}
	add := func(status string, age time.Duration) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO notification_deliveries (id, channel_id, event_type, dedup_key, status, created_at)
			SELECT gen_random_uuid(), id, 'incident.opened', gen_random_uuid()::text, $1, $2 FROM notification_channels`,
			status, clock.Now().Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	add("sent", time.Hour)
	add("pending", time.Minute)
	if got := e.Health(ctx); got.State != health.StateOK || got.Metrics["pending"] != 1 || got.Metrics["sent_24h"] != 1 {
		t.Fatalf("a fresh delivery: %+v", got)
	}
	add("pending", time.Hour)
	if got := e.Health(ctx); got.State != health.StateDegraded || got.Metrics["overdue"] != 1 {
		t.Fatalf("an overdue delivery: %+v", got)
	}
}
