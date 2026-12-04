package main

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// freeLoopbackAddr returns a loopback address with a port that was free a
// moment ago. run reports the address of the main listener only.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

// TestBuiltInNodeServer runs the server as the compose stack configures it
// for the built-in node: the token is stored at start, the internal listener
// serves the agent routes only, the node enrolls there with the token while
// signing for the public agent host, and gets the host's public address.
func TestBuiltInNodeServer(t *testing.T) {
	internalAddr := freeLoopbackAddr(t)
	token := strings.Repeat("7", 64)
	s := startServer(t, map[string]string{
		"NETPULSE_ROLES":                    "api,ingest",
		"NETPULSE_PUBLIC_ENROLLMENT":        "false",
		"NETPULSE_AGENT_INTERNAL_LISTEN":    internalAddr,
		"NETPULSE_AGENT_INTERNAL_PUBLIC_IP": "1.2.3.4",
		"NETPULSE_LOCAL_NODE_TOKEN":         token,
	})
	ctx := context.Background()
	internal := "http://" + internalAddr

	// Only the agent routes live on the internal listener.
	for _, path := range []string{"/healthz", "/metrics", "/install.sh", "/api/v1/meta"} {
		if status, _, _ := get(t, internal+path); status != http.StatusNotFound {
			t.Errorf("internal listener serves %s: %d", path, status)
		}
	}

	// The public listener does not take the token.
	if _, err := agenttest.New(s.base, s.cfg.AgentAudience()).Enroll(ctx, token); agenttest.Code(err) != "invalid" {
		t.Fatalf("token of the built-in node on the public listener: %v", err)
	}

	// A proof for the internal address is refused: the server has one
	// audience, the public agent host.
	if _, err := agenttest.New(internal, internalAddr).Enroll(ctx, token); agenttest.Code(err) != "bad_signature" {
		t.Fatalf("proof for the internal address: %v", err)
	}

	node := agenttest.New(internal, s.cfg.AgentAudience())
	resp, err := node.Enroll(ctx, token)
	if err != nil {
		t.Fatalf("enroll on the internal listener: %v\n%s", err, s.logs.String())
	}
	if resp.Status != protocol.NodeOnline {
		t.Errorf("status %q, want online", resp.Status)
	}
	if hb, err := node.Heartbeat(ctx, protocol.HeartbeatRequest{}); err != nil || hb.PlanVersion == "" {
		t.Fatalf("heartbeat: %+v (%v)", hb, err)
	}
	if _, err := node.Plan(ctx); err != nil {
		t.Fatalf("plan: %v", err)
	}

	pool, err := platform.OpenPostgres(ctx, s.cfg.DatabaseURL, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var ipv4, ownership, label string
	if err := pool.QueryRow(ctx, `SELECT host(n.ipv4), n.ownership, t.label FROM nodes n JOIN enrollment_tokens t ON t.id = n.enrollment_token_id
		WHERE n.id = $1`, resp.NodeID).Scan(&ipv4, &ownership, &label); err != nil {
		t.Fatal(err)
	}
	if ipv4 != "1.2.3.4" || ownership != "platform" || label != "Built-in node" {
		t.Errorf("node: ipv4 %s, ownership %s, token %q", ipv4, ownership, label)
	}
}
