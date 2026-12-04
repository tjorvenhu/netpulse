package nodectl

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

func TestNodeControl(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Postgres(t)
	ids := make([]uuid.UUID, 3)
	for i := range ids {
		ids[i] = uuid.Must(uuid.NewV7())
		if _, err := pool.Exec(ctx, `INSERT INTO nodes (id, name, public_id, status, plan_version) VALUES ($1, $2, $3, 'online', 'v0')`,
			ids[i], fmt.Sprintf("DE-FRA-DC-%03d", i+1), fmt.Sprintf("np-%d", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO node_identities (id, node_id, public_key, fingerprint) VALUES ($1, $2, $3, 'fp')`,
			uuid.Must(uuid.NewV7()), ids[i], []byte(fmt.Sprintf("%032d", i))); err != nil {
			t.Fatal(err)
		}
	}
	type state struct {
		version, status, reason string
		paused                  bool
		commands                []protocol.Command
		revoked                 int
	}
	load := func(id uuid.UUID) state {
		var s state
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT plan_version, status, paused_reason, paused, pending_commands,
			(SELECT count(*) FROM node_identities WHERE node_id = n.id AND revoked_at IS NOT NULL) FROM nodes n WHERE id = $1`, id).
			Scan(&s.version, &s.status, &s.reason, &s.paused, &raw, &s.revoked); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s.commands); err != nil {
			t.Fatal(err)
		}
		return s
	}

	// Pause one node: flag, reason, command, new plan version. Others untouched.
	if err := Pause(ctx, pool, true, "maintenance window", ids[0]); err != nil {
		t.Fatal(err)
	}
	a, b := load(ids[0]), load(ids[1])
	if !a.paused || a.reason != "maintenance window" || a.version == "v0" || len(a.commands) != 1 || a.commands[0].Type != protocol.CmdPause || a.commands[0].Reason != "maintenance window" {
		t.Fatalf("paused node: %+v", a)
	}
	if _, err := uuid.Parse(a.version); err != nil {
		t.Fatalf("plan version is not a UUID: %q", a.version)
	}
	if _, err := uuid.Parse(a.commands[0].ID); err != nil {
		t.Fatalf("command id is not a UUID: %q", a.commands[0].ID)
	}
	if b.version != "v0" || b.paused || len(b.commands) != 0 {
		t.Fatalf("untouched node changed: %+v", b)
	}
	if err := Pause(ctx, pool, false, "", ids[0]); err != nil {
		t.Fatal(err)
	}
	if r := load(ids[0]); r.paused || r.reason != "" || r.version == a.version || len(r.commands) != 2 || r.commands[1].Type != protocol.CmdResume {
		t.Fatalf("resumed node: %+v", r)
	}

	// Revoke: status, identities, command, version.
	if err := SetStatus(ctx, pool, protocol.NodeRevoked, "key compromised", ids[1]); err != nil {
		t.Fatal(err)
	}
	if r := load(ids[1]); r.status != "revoked" || r.revoked != 1 || r.version == "v0" || len(r.commands) != 1 || r.commands[0].Type != protocol.CmdRevoked {
		t.Fatalf("revoked node: %+v", r)
	}
	if err := SetStatus(ctx, pool, protocol.NodeQuarantined, "inconsistent results", ids[2]); err != nil {
		t.Fatal(err)
	}
	if r := load(ids[2]); r.status != "quarantined" || r.revoked != 0 || r.version == "v0" {
		t.Fatalf("quarantined node: %+v", r)
	}

	// Emergency stop reaches every node that is not revoked or retired.
	before := load(ids[1]).version
	if _, n, err := QueueCommandAll(ctx, pool, protocol.CmdEmergencyStop, "emergency stop"); err != nil || n != 2 {
		t.Fatalf("emergency stop: %d nodes, %v", n, err)
	}
	if n, err := BumpAllPlans(ctx, pool); err != nil || n != 2 {
		t.Fatalf("bump all: %d %v", n, err)
	}
	if load(ids[1]).version != before {
		t.Fatal("a revoked node must not get a new plan version")
	}
	if c := load(ids[0]).commands; c[len(c)-1].Type != protocol.CmdEmergencyStop {
		t.Fatalf("commands: %+v", c)
	}

	// Closed vocabulary and bounded queue.
	if _, err := QueueCommand(ctx, pool, protocol.CommandType("run_shell"), "x", ids[0]); err == nil {
		t.Fatal("an unknown command type must be refused")
	}
	for i := 0; i < 40; i++ {
		if _, err := QueueCommand(ctx, pool, protocol.CmdRefreshPlan, fmt.Sprint(i), ids[0]); err != nil {
			t.Fatal(err)
		}
	}
	if c := load(ids[0]).commands; len(c) != maxPendingCommands || c[len(c)-1].Reason != "39" || c[0].Reason != "8" {
		t.Fatalf("queue must keep the newest %d commands in order, got %d (%s..%s)", maxPendingCommands, len(c), c[0].Reason, c[len(c)-1].Reason)
	}
	if err := Event(ctx, pool, ids[0], "admin_action", "warning", "Paused by operator", map[string]any{"reason": "x"}, nil); err != nil {
		t.Fatal(err)
	}
}
