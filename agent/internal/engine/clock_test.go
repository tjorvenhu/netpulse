package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/protocol"
)

// usedUpMonth writes traffic counters that leave less than one measurement
// of room in a 1 MB monthly budget.
func usedUpMonth(t *testing.T, dir string) {
	t.Helper()
	now := time.Now().UTC()
	store, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveState(&state.State{Traffic: state.Traffic{
		MonthStart: time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC), MonthBytes: 1<<20 - 100,
	}}); err != nil {
		t.Fatal(err)
	}
}

// TestControllerCannotMoveTheAgentClock: a controller that states a false
// time, or a party on the path that rewrites server_time, moves the agent's
// clock by at most the bound. It can neither open a fresh traffic budget by
// claiming a new month nor keep an expired plan running by claiming an
// earlier time.
func TestControllerCannotMoveTheAgentClock(t *testing.T) {
	t.Parallel()
	bound := client.DefaultMaxOffset.Milliseconds()

	t.Run("a month ahead does not reopen the traffic budget", func(t *testing.T) {
		t.Parallel()
		ctl := testcontroller.New()
		defer ctl.Close()
		lie := 31 * 24 * time.Hour
		ctl.LieAboutTime(lie)
		target := modtest.Listen(t, nil)
		dir := t.TempDir()
		usedUpMonth(t, dir)
		a := startAgent(t, ctl, dir, setup{flags: map[string]string{"MAX_TRAFFIC_MB_MONTH": "1"}})
		id := node(t, ctl)
		// Signed in the time the controller claims, as a hostile
		// controller would.
		issued := ctl.Now().Add(lie)
		ctl.SetPlan(id, protocol.Plan{Version: "v1", IssuedAt: issued, ExpiresAt: issued.Add(time.Hour), Tasks: []protocol.Task{tcpTask("a", target)}})
		waitFor(t, "a plan fetch and more heartbeats", func() bool {
			n := ctl.Node(id)
			return n.PlanFetches >= 1 && len(n.Heartbeats) >= 15
		})
		hb := lastHeartbeat(ctl, id)
		if hb.Metrics.ClockOffsetMs == nil || *hb.Metrics.ClockOffsetMs > bound {
			t.Errorf("reported clock offset = %v, want at most %d ms", hb.Metrics.ClockOffsetMs, bound)
		}
		if n := target.Accepted.Load(); n != 0 {
			t.Errorf("%d measurements although the month is used up", n)
		}
		if hb.Metrics.TrafficBytesMonth < 1<<20-100 {
			t.Errorf("the month counter was reset to %d", hb.Metrics.TrafficBytesMonth)
		}
		if !strings.Contains(a.logs.String(), "MORE THAN THE ALLOWED OFFSET") {
			t.Error("the clamped offset was not logged")
		}
	})

	t.Run("an earlier time does not keep an expired plan alive", func(t *testing.T) {
		t.Parallel()
		ctl := testcontroller.New()
		defer ctl.Close()
		ctl.LieAboutTime(-2 * time.Hour)
		target := modtest.Listen(t, nil)
		a := startAgent(t, ctl, t.TempDir(), setup{})
		id := node(t, ctl)
		// A plan that expired an hour ago, as captured and replayed by a
		// party on the path.
		now := ctl.Now()
		ctl.SetPlan(id, protocol.Plan{Version: "v1", IssuedAt: now.Add(-3 * time.Hour), ExpiresAt: now.Add(-time.Hour), Tasks: []protocol.Task{tcpTask("a", target)}})
		waitFor(t, "a plan fetch and more heartbeats", func() bool {
			n := ctl.Node(id)
			return n.PlanFetches >= 1 && len(n.Heartbeats) >= 15
		})
		if n := target.Accepted.Load(); n != 0 {
			t.Errorf("%d measurements from an expired plan", n)
		}
		if hb := lastHeartbeat(ctl, id); hb.PlanVersion != "" {
			t.Errorf("heartbeat reports plan %q in effect", hb.PlanVersion)
		}
		if !strings.Contains(a.logs.String(), "plan: expired") {
			t.Error("the plan was not refused as expired")
		}
		if off := a.eng.Snapshot().ClockOffsetMs; off < -bound {
			t.Errorf("persisted offset = %d ms, beyond the bound", off)
		}
	})
}

// TestOperatorRaisesTheClockBound: a host whose clock is off by more than the
// default bound gets requests through only after its operator raised the
// bound. Without it the agent holds the offset at the bound and says why.
func TestOperatorRaisesTheClockBound(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		flags    map[string]string
		wantRuns bool
	}{
		{"default bound", nil, false},
		{"raised by the operator", map[string]string{"MAX_CLOCK_OFFSET": "30m"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctl := testcontroller.New()
			defer ctl.Close()
			ctl.ShiftClock(17 * time.Minute)
			target := modtest.Listen(t, nil)
			a := startAgent(t, ctl, t.TempDir(), setup{flags: tc.flags})
			if !tc.wantRuns {
				waitFor(t, "repeated clock_skew answers", func() bool { return ctl.Refused("clock_skew") >= 3 })
				if ids := ctl.NodeIDs(); len(ids) != 0 {
					t.Errorf("enrolled although the clocks are 17 minutes apart: %v", ids)
				}
				if !strings.Contains(a.logs.String(), "NETPULSE_MAX_CLOCK_OFFSET") {
					t.Error("the log does not name the way out")
				}
				return
			}
			id := node(t, ctl)
			ctl.SetPlan(id, protocol.Plan{Version: "v1", Tasks: []protocol.Task{tcpTask("a", target)}})
			waitFor(t, "a result", func() bool { return len(resultsOf(ctl, id, "a")) >= 1 })
			hb := lastHeartbeat(ctl, id)
			if hb.Metrics.ClockOffsetMs == nil || *hb.Metrics.ClockOffsetMs < 16*60*1000 {
				t.Errorf("reported clock offset = %v", hb.Metrics.ClockOffsetMs)
			}
		})
	}
}
