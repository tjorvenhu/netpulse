package routing

import (
	"context"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// Two processes with role routing: the second stands by until the first
// gives up the lock, then it observes.
func TestRunWaitsForLeaderLock(t *testing.T) {
	pg := testdb.Postgres(t)
	old := leaderCheckInterval
	leaderCheckInterval = 20 * time.Millisecond
	t.Cleanup(func() { leaderCheckInterval = old })

	first := startService(t, Deps{Postgres: pg})
	waitUntil(t, 5*time.Second, "the first process observes", func() bool { return first.running.Load() })

	second := startService(t, Deps{Postgres: pg})
	time.Sleep(200 * time.Millisecond)
	if second.running.Load() {
		t.Fatal("the second process observes while the first holds the lock")
	}

	first.stop()
	waitUntil(t, 5*time.Second, "the second process takes over", func() bool { return second.running.Load() })

	var held bool
	if err := pg.QueryRow(context.Background(), `SELECT pg_try_advisory_lock(hashtext('netpulse.routing.observatory'))`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held {
		t.Error("the lock was free while the second process observes")
	}
}
