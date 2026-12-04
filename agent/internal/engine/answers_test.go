package engine_test

import (
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestForgedAnswersAreIgnored covers threat B2-7 end to end: whoever sits on
// the path can drop answers, but an answer that is not signed by a pinned
// controller key for this very request changes nothing. A forged or replayed
// "revoked" does not stop the node, a forged emergency stop does not stop
// it, and the agent retries with backoff until genuine answers come back.
// Only a validly signed revocation stops it for good.
func TestForgedAnswersAreIgnored(t *testing.T) {
	t.Parallel()
	for name, forgery := range map[string]testcontroller.Forgery{
		"unsigned":                    testcontroller.ForgeUnsigned,
		"signed by a foreign key":     testcontroller.ForgeForeignKey,
		"replayed from another nonce": testcontroller.ForgeOtherNonce,
		"signed for another node":     testcontroller.ForgeOtherNode,
		"body changed":                testcontroller.ForgeTampered,
		"signed for another status":   testcontroller.ForgeStatus,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctl := testcontroller.New()
			defer ctl.Close()
			target := modtest.Listen(t, nil)
			a := startAgent(t, ctl, t.TempDir(), setup{})
			id := node(t, ctl)
			ctl.SetPlan(id, protocol.Plan{Version: "v1", Tasks: []protocol.Task{tcpTask("a", target)}})
			waitFor(t, "a result", func() bool { return len(resultsOf(ctl, id, "a")) >= 1 })

			// Forged answers: revoked on every request, and an
			// emergency stop in the heartbeat answer.
			ctl.SetForgery(forgery)
			ctl.Revoke(id)
			before := ctl.Requests(protocol.PathHeartbeat)
			waitFor(t, "heartbeats answered with a forged revocation", func() bool {
				return ctl.Requests(protocol.PathHeartbeat) >= before+3
			})
			ctl.Unrevoke(id)
			ctl.Command(id, protocol.CmdEmergencyStop, "forged")
			before = ctl.Requests(protocol.PathHeartbeat)
			waitFor(t, "heartbeats answered with a forged emergency stop", func() bool {
				return ctl.Requests(protocol.PathHeartbeat) >= before+3
			})
			st := a.eng.Snapshot()
			if st.Revoked || st.Mode != state.ModeRunning {
				t.Fatalf("the agent acted on a forged answer: revoked %v, mode %q", st.Revoked, st.Mode)
			}
			if !strings.Contains(a.logs.String(), "not signed by a pinned controller key") {
				t.Error("the log does not name the refused answers")
			}

			// Genuine answers again: the queued command is the
			// controller's own and is applied, results flow.
			ctl.SetForgery(testcontroller.ForgeNone)
			waitFor(t, "the genuine emergency stop", func() bool { return a.eng.Snapshot().Mode == state.ModeStopped })
			if a.eng.Snapshot().Revoked {
				t.Fatal("revoked after genuine answers")
			}
		})
	}

	t.Run("a signed revocation stops the node", func(t *testing.T) {
		t.Parallel()
		ctl := testcontroller.New()
		defer ctl.Close()
		a := startAgent(t, ctl, t.TempDir(), setup{})
		id := node(t, ctl)
		waitFor(t, "a heartbeat", func() bool { return len(ctl.Node(id).Heartbeats) >= 1 })
		ctl.Revoke(id)
		waitFor(t, "the revocation", func() bool { return a.eng.Snapshot().Revoked })
		time.Sleep(200 * time.Millisecond)
		n := ctl.Requests(protocol.PathHeartbeat)
		time.Sleep(300 * time.Millisecond)
		if got := ctl.Requests(protocol.PathHeartbeat); got != n {
			t.Errorf("%d heartbeats after the revocation", got-n)
		}
	})
}
