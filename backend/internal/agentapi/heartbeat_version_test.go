package agentapi_test

import (
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestHeartbeatVersionChange: a new agent version is announced on the bus,
// so that dynamic node groups that select by version are rewritten soon.
func TestHeartbeatVersionChange(t *testing.T) {
	e := newEnv(t, envOpts{})
	agent := e.onlineAgent(ipFrankfurt)

	steps := []struct {
		version    string
		wantEvents int
	}{
		{"", 0},           // the client sends the version it enrolled with
		{"0.1.0-test", 0}, // same version
		{"0.2.0", 1},
		{"0.2.0", 1},
		{"0.3.0", 2},
	}
	for i, s := range steps {
		mustHeartbeat(t, agent, protocol.HeartbeatRequest{Agent: protocol.AgentInfo{Version: s.version}})
		if s.wantEvents > 0 {
			eventually(t, 5*time.Second, "version event", func() bool { return len(e.eventsOf(bus.NodeEventVersion)) >= s.wantEvents })
		}
		time.Sleep(50 * time.Millisecond)
		if n := len(e.eventsOf(bus.NodeEventVersion)); n != s.wantEvents {
			t.Fatalf("step %d (%q): %d version events, want %d", i, s.version, n, s.wantEvents)
		}
	}
	var ev struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := e.eventsOf(bus.NodeEventVersion)[1].Decode(&ev); err != nil || ev.From != "0.2.0" || ev.To != "0.3.0" {
		t.Fatalf("event: %+v (%v)", ev, err)
	}
}
