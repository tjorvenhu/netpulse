package main

import (
	"context"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestStackSmoke talks to a running server (for example the compose stack)
// like an agent: enrollment, heartbeat, signed plan, an empty upload, and the
// same key again after a restart of the agent. It needs public enrollment and
// NETPULSE_AGENT_URL equal to the URL given here. It creates one pending node.
//
//	NETPULSE_TEST_STACK_URL=http://localhost:18480 go test ./cmd/netpulse-server -run TestStackSmoke -count=1
func TestStackSmoke(t *testing.T) {
	base := os.Getenv("NETPULSE_TEST_STACK_URL")
	if base == "" {
		t.Skip("NETPULSE_TEST_STACK_URL is not set")
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	agent := agenttest.New(base, config.Audience(u))
	enrolled, err := agent.Enroll(ctx, "")
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	if !nodes.ValidName(enrolled.Name) || enrolled.Status != protocol.NodePending || enrolled.ClaimCode == "" {
		t.Fatalf("enrollment: %+v", enrolled)
	}
	hb, err := agent.Heartbeat(ctx, protocol.HeartbeatRequest{})
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if hb.NodeID != enrolled.NodeID || hb.PlanVersion == "" {
		t.Fatalf("heartbeat: %+v", hb)
	}
	plan, err := agent.Plan(ctx)
	if err != nil {
		t.Fatalf("plan (signature is verified against the key pinned at enrollment): %v", err)
	}
	if plan.Version != hb.PlanVersion || len(plan.Tasks) != 0 {
		t.Fatalf("plan: %+v", plan)
	}
	if _, err := agent.Upload(ctx, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	again, err := agent.Restart().Enroll(ctx, "")
	if err != nil || again.NodeID != enrolled.NodeID || again.Name != enrolled.Name {
		t.Fatalf("second enrollment with the same key: %+v (%v)", again, err)
	}
	t.Logf("node %s enrolled as %s, plan %s signed by a pinned controller key", enrolled.NodeID, enrolled.Name, plan.Version)
}
