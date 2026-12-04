package engine_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/engine"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestRetiredControllerKeyIsDropped: when the controller retires a key, the
// signed key list names it with its end of validity. The agent takes that
// end for the pinned key, drops the key once it has passed, and refuses
// plans signed with it from then on.
func TestRetiredControllerKeyIsDropped(t *testing.T) {
	t.Parallel()
	ctl := testcontroller.New()
	defer ctl.Close()
	target := modtest.Listen(t, nil)
	a := startAgent(t, ctl, t.TempDir(), setup{knobs: func(k *engine.TestKnobs) { k.KeyRefreshEvery = 100 * time.Millisecond }})
	id := node(t, ctl)

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	next := protocol.ControllerKey{KeyID: "k2", PublicKey: protocol.EncodePublicKey(pub)}
	old := protocol.ControllerKey{KeyID: ctl.KeyID, PublicKey: ctl.PublicKey()}
	ctl.SetEnrollKeys([]protocol.ControllerKey{old, next})
	// The controller signs its answers with every valid key, the new one
	// included.
	ctl.AddResponseKey("k2", priv)
	waitFor(t, "the new key pinned", func() bool { return len(a.eng.Snapshot().ControllerKeys) == 2 })

	// The old key is deactivated. The list is still signed with it, the
	// agent's only other trusted key, as a server does while it is valid.
	ended := ctl.Now().Add(-time.Minute)
	retired := old
	retired.NotAfter = &ended
	ctl.SetEnrollKeys([]protocol.ControllerKey{next, retired})
	waitFor(t, "the retired key unpinned", func() bool {
		keys := a.eng.Snapshot().ControllerKeys
		return len(keys) == 1 && keys[0].PublicKey == next.PublicKey
	})

	ctl.SetPlan(id, protocol.Plan{Version: "v1", Tasks: []protocol.Task{tcpTask("a", target)}})
	waitHeartbeat(t, ctl, id, "the refusal", func(hb protocol.HeartbeatRequest) bool {
		return strings.Contains(hb.Metrics.LastError, "plan refused")
	})
	if n := target.Accepted.Load(); n != 0 {
		t.Errorf("%d measurements from a plan signed with the retired key", n)
	}
	now := ctl.Now()
	ctl.SetSignedPlan(id, "v2", testcontroller.SignWith(priv, "k2", protocol.Plan{
		Version: "v2", NodeID: id, IssuedAt: now, ExpiresAt: now.Add(time.Hour), Tasks: []protocol.Task{tcpTask("a", target)},
	}))
	waitHeartbeat(t, ctl, id, "the plan of the new key", func(hb protocol.HeartbeatRequest) bool { return hb.PlanVersion == "v2" })
}
