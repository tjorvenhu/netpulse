package routing

import (
	"context"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// Health reports the RIS Live connection and the writer of this process.
// Only the process of the routing role has this state; it reaches the
// operations center of other processes through the shared health reports.
func (s *Service) Health(context.Context) health.Status {
	return judgeRouting(s.Status())
}

func judgeRouting(st Status) health.Status {
	out := health.Status{State: health.StateOK, Metrics: map[string]float64{
		"messages_per_sec": st.MessagesPerSec, "events_per_sec": st.EventsPerSec, "watched_prefixes": float64(st.WatchedPrefixes),
		"reconnects": float64(st.Disconnects), "writer_errors": float64(st.Writer.Errors),
	}}
	switch rv := st.RouteViews; rv.State {
	case "failing", "degraded":
		out.State, out.Detail = health.StateDegraded, "RouteViews archive: "+rv.LastError
	}
	switch risState(st.Connection) {
	case risDisabled:
		if out.Detail == "" {
			out.Detail = "RIS Live is switched off"
		}
		return out
	case risIdle:
		out.Detail = "no prefix to subscribe to"
		return out
	case risConnecting, risReconnecting:
		out.State, out.Detail = health.StateDegraded, "not connected to RIS Live"
		if st.LastError != "" {
			out.Detail += ": " + st.LastError
		}
	case risStopped:
		out.State, out.Detail = health.StateDegraded, "the RIS Live client stopped"
	}
	if w := st.Writer; !w.LastErrorAt.IsZero() && w.LastErrorAt.After(w.LastSuccessAt) {
		out.State, out.Detail = health.StateFailing, "routing events are not written: "+w.LastError
	}
	return out
}
