package notify

import (
	"context"
	"fmt"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// overdueAfter is how long a due delivery may wait before the delivery loop
// counts as behind. Rounds run every PollInterval (15 s by default).
const overdueAfter = 10 * time.Minute

// deliveryCounts are the numbers Health judges.
type deliveryCounts struct {
	Pending, Overdue, Failed24h, Sent24h int
}

// Health reports the delivery queue from notification_deliveries, so it
// shows the work of every notify process.
func (e *Engine) Health(ctx context.Context) health.Status {
	now := e.clock.Now()
	var c deliveryCounts
	err := e.pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM notification_deliveries WHERE status = 'pending'),
			(SELECT count(*) FROM notification_deliveries WHERE status = 'pending' AND COALESCE(next_attempt_at, created_at) < $1),
			(SELECT count(*) FROM notification_deliveries WHERE status = 'failed' AND created_at > $2),
			(SELECT count(*) FROM notification_deliveries WHERE status = 'sent' AND created_at > $2)`,
		now.Add(-overdueAfter), now.Add(-24*time.Hour)).Scan(&c.Pending, &c.Overdue, &c.Failed24h, &c.Sent24h)
	if err != nil {
		return health.Status{State: health.StateUnknown, Detail: "deliveries not readable"}
	}
	return judgeDeliveries(c)
}

func judgeDeliveries(c deliveryCounts) health.Status {
	st := health.Status{State: health.StateOK, Metrics: map[string]float64{
		"pending": float64(c.Pending), "overdue": float64(c.Overdue), "failed_24h": float64(c.Failed24h), "sent_24h": float64(c.Sent24h),
	}}
	switch {
	case c.Overdue > 0:
		st.State, st.Detail = health.StateDegraded, fmt.Sprintf("%d deliveries wait longer than %d minutes", c.Overdue, int(overdueAfter.Minutes()))
	case c.Failed24h > 0 && c.Sent24h == 0:
		st.State, st.Detail = health.StateDegraded, "every delivery of the last 24 hours failed"
	}
	return st
}
