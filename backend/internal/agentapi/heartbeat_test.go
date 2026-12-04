package agentapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestCommandsUntilAcked: a command stays in every heartbeat response until
// the agent lists it as applied.
func TestCommandsUntilAcked(t *testing.T) {
	e := newEnv(t, envOpts{})
	agent := e.onlineAgent(ipFrankfurt)
	e.exec(`UPDATE nodes SET pending_commands = '[{"id":"cmd-1","type":"pause","reason":"maintenance window"},{"id":"cmd-2","type":"refresh_plan"}]' WHERE id = $1`, agent.NodeID)

	for range 2 {
		hb := mustHeartbeat(t, agent, protocol.HeartbeatRequest{})
		if len(hb.Commands) != 2 || hb.Commands[0].ID != "cmd-1" || hb.Commands[0].Type != protocol.CmdPause || hb.Commands[0].Reason != "maintenance window" {
			t.Fatalf("commands = %+v, want cmd-1 and cmd-2", hb.Commands)
		}
	}
	hb := mustHeartbeat(t, agent, protocol.HeartbeatRequest{AckedCommands: []string{"cmd-1", "unknown"}})
	if len(hb.Commands) != 1 || hb.Commands[0].ID != "cmd-2" {
		t.Fatalf("after acking cmd-1: %+v", hb.Commands)
	}
	hb = mustHeartbeat(t, agent, protocol.HeartbeatRequest{AckedCommands: []string{"cmd-2"}})
	if len(hb.Commands) != 0 {
		t.Fatalf("after acking everything: %+v", hb.Commands)
	}
	if raw := e.scanString(`SELECT pending_commands::text FROM nodes WHERE id = $1`, agent.NodeID); raw != "[]" {
		t.Fatalf("pending_commands = %s, want []", raw)
	}
}

func TestHeartbeatState(t *testing.T) {
	clock := platform.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	e := newEnv(t, envOpts{clock: clock})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)

	// The controller has no capabilities on file under this hash and asks for
	// them. The request needs no acknowledgement and stops by itself.
	hb := mustHeartbeat(t, agent, protocol.HeartbeatRequest{CapabilitiesHash: "hash-1"})
	if len(hb.Commands) != 1 || hb.Commands[0].Type != protocol.CmdReportCaps {
		t.Fatalf("commands = %+v, want report_capabilities", hb.Commands)
	}
	caps := agenttest.Capabilities()
	limits := protocol.LocalLimits{MaxConcurrent: 3, PublicVisibility: "hidden"}
	clock.Advance(30 * time.Second)
	hb = mustHeartbeat(t, agent, protocol.HeartbeatRequest{
		CapabilitiesHash: "hash-1", Capabilities: &caps, LocalLimits: &limits, State: "limited",
		Metrics: protocol.NodeMetrics{CPUPercent: 2.5, QueueResults: 7},
	})
	if len(hb.Commands) != 0 {
		t.Fatalf("commands after the capability report: %+v", hb.Commands)
	}
	var (
		hash, visibility, state, reported string
		queue                             int
		lastHeartbeat                     time.Time
	)
	e.scan(`SELECT capabilities_hash, public_visibility, agent_state, plan_version_reported, (last_metrics->>'queue_results')::int, last_heartbeat_at
	        FROM nodes WHERE id = $1`, []any{agent.NodeID}, &hash, &visibility, &state, &reported, &queue, &lastHeartbeat)
	if hash != "hash-1" || visibility != "hidden" || state != "limited" || queue != 7 || !lastHeartbeat.Equal(clock.Now()) {
		t.Fatalf("node row: hash=%s visibility=%s state=%s queue=%d last_heartbeat=%s", hash, visibility, state, queue, lastHeartbeat)
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind = 'capabilities_change'`, agent.NodeID); n != 0 {
		t.Fatalf("the first capability report is not a change, got %d events", n)
	}
	caps.IPv6 = true
	mustHeartbeat(t, agent, protocol.HeartbeatRequest{CapabilitiesHash: "hash-2", Capabilities: &caps})
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind = 'capabilities_change'`, agent.NodeID); n != 1 {
		t.Fatalf("capabilities_change events = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND has_ipv6`, agent.NodeID); n != 1 {
		t.Fatal("has_ipv6 not set from the capabilities")
	}

	// Plan sync: plan_stale_since marks since when the agent runs another
	// version than the controller wants.
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND plan_stale_since IS NOT NULL`, agent.NodeID); n != 1 {
		t.Fatal("plan_stale_since not set while the agent has no plan")
	}
	if _, err := agent.Plan(ctx); err != nil {
		t.Fatal(err)
	}
	mustHeartbeat(t, agent, protocol.HeartbeatRequest{CapabilitiesHash: "hash-2"})
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND plan_stale_since IS NULL AND plan_version_reported = plan_version`, agent.NodeID); n != 1 {
		t.Fatal("plan_stale_since not cleared after the agent took the plan")
	}

	// An offline node comes back with its next heartbeat.
	e.exec(`UPDATE nodes SET status = 'offline', status_reason = 'no heartbeat', online_since = NULL WHERE id = $1`, agent.NodeID)
	clock.Advance(time.Minute)
	hb = mustHeartbeat(t, agent, protocol.HeartbeatRequest{CapabilitiesHash: "hash-2"})
	if hb.Status != protocol.NodeOnline {
		t.Fatalf("status = %s, want online", hb.Status)
	}
	var reason string
	var onlineSince, changedAt time.Time
	e.scan(`SELECT status_reason, online_since, status_changed_at FROM nodes WHERE id = $1`, []any{agent.NodeID}, &reason, &onlineSince, &changedAt)
	if reason != "" || !onlineSince.Equal(clock.Now()) || !changedAt.Equal(clock.Now()) {
		t.Fatalf("after coming back: reason=%q online_since=%s status_changed_at=%s", reason, onlineSince, changedAt)
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind = 'status_change' AND details->>'from' = 'offline' AND details->>'to' = 'online'`, agent.NodeID); n != 1 {
		t.Fatalf("status_change events = %d, want 1", n)
	}
	eventually(t, 5*time.Second, "status event on the bus", func() bool { return len(e.eventsOf(bus.NodeEventStatus)) == 1 })
	var ev nodes.Event
	if err := e.eventsOf(bus.NodeEventStatus)[0].Decode(&ev); err != nil || ev.NodeID.String() != agent.NodeID || ev.Details["to"] != "online" {
		t.Fatalf("status event: %+v (%v)", ev, err)
	}

	// Maintenance is an operator decision: a heartbeat does not end it.
	e.exec(`UPDATE nodes SET status = 'maintenance' WHERE id = $1`, agent.NodeID)
	if hb := mustHeartbeat(t, agent, protocol.HeartbeatRequest{CapabilitiesHash: "hash-2"}); hb.Status != protocol.NodeMaintenance {
		t.Fatalf("status = %s, want maintenance", hb.Status)
	}

	// The clock offset is what the controller observes: agent minus controller.
	agent.Now = func() time.Time { return clock.Now().Add(42 * time.Second) }
	mustHeartbeat(t, agent, protocol.HeartbeatRequest{CapabilitiesHash: "hash-2"})
	if off := e.count(`SELECT clock_offset_ms FROM nodes WHERE id = $1`, agent.NodeID); off != 42000 {
		t.Fatalf("clock_offset_ms = %d, want 42000", off)
	}
	agent.Now = func() time.Time { return clock.Now().Add(-5 * time.Minute) }
	_, err := agent.Heartbeat(ctx, protocol.HeartbeatRequest{})
	f := wantCode(t, err, http.StatusUnauthorized, agentapi.CodeClockSkew)
	if !f.Body.ServerTime.Equal(clock.Now()) {
		t.Fatalf("server_time = %s, want %s", f.Body.ServerTime, clock.Now())
	}
}

// TestRenameDebounce: a node that moves keeps its ID and gets a new name only
// after the new place was stable for the debounce time. A node that flaps
// between two places is not renamed at all.
func TestRenameDebounce(t *testing.T) {
	clock := platform.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	e := newEnv(t, envOpts{clock: clock, debounce: 6 * time.Hour})
	agent := e.onlineAgent(ipFrankfurt)
	if agent.Name != "DE-FRA-DC-001" {
		t.Fatalf("name = %s", agent.Name)
	}
	planVersion := e.scanString(`SELECT plan_version FROM nodes WHERE id = $1`, agent.NodeID)
	beat := func(ip string) *protocol.HeartbeatResponse {
		t.Helper()
		agent.ForwardedFor = ip
		return mustHeartbeat(t, agent, protocol.HeartbeatRequest{})
	}
	pending := func() string {
		t.Helper()
		return e.scanString(`SELECT pending_name_key FROM nodes WHERE id = $1`, agent.NodeID)
	}

	// Same network, other address: nothing but the address changes.
	clock.Advance(time.Minute)
	if hb := beat(ipFrankfurt2); hb.Name != "DE-FRA-DC-001" || hb.PlanVersion != planVersion || pending() != "" {
		t.Fatalf("address change inside the network: name=%s pending=%q", hb.Name, pending())
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind IN ('network_change', 'location_change')`, agent.NodeID); n != 0 {
		t.Fatalf("events for a mere address change: %d", n)
	}

	// Seen in Amsterdam: network and location change at once, the name waits.
	clock.Advance(time.Minute)
	hb := beat(ipAmsterdam)
	if hb.Name != "DE-FRA-DC-001" || pending() != "NL-AMS-DC" {
		t.Fatalf("first sighting elsewhere: name=%s pending=%q", hb.Name, pending())
	}
	if hb.PlanVersion == planVersion {
		t.Fatal("a network change must bump the plan version")
	}
	var country, city string
	var asn int64
	e.scan(`SELECT country, city, asn FROM nodes WHERE id = $1`, []any{agent.NodeID}, &country, &city, &asn)
	if country != "NL" || city != "Amsterdam" || asn != 64501 {
		t.Fatalf("node row after the move: %s %s AS%d", country, city, asn)
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind IN ('network_change', 'location_change')`, agent.NodeID); n != 2 {
		t.Fatalf("network and location events = %d, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM node_networks WHERE node_id = $1`, agent.NodeID); n != 2 {
		t.Fatalf("network history rows = %d, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM node_locations WHERE node_id = $1`, agent.NodeID); n != 2 {
		t.Fatalf("location history rows = %d, want 2", n)
	}

	// Back in Frankfurt after 5 hours: the candidate is dropped.
	clock.Advance(5 * time.Hour)
	if hb := beat(ipFrankfurt); hb.Name != "DE-FRA-DC-001" || pending() != "" {
		t.Fatalf("back home: name=%s pending=%q", hb.Name, pending())
	}
	// Amsterdam again: the wait starts over.
	clock.Advance(2 * time.Hour)
	beat(ipAmsterdam)
	clock.Advance(6*time.Hour - time.Minute)
	if hb := beat(ipAmsterdam); hb.Name != "DE-FRA-DC-001" || pending() != "NL-AMS-DC" {
		t.Fatalf("one minute before the debounce time: name=%s pending=%q", hb.Name, pending())
	}
	// An address GeoIP does not know says nothing about the place.
	if hb := beat(ipUnknown); hb.Name != "DE-FRA-DC-001" || pending() != "NL-AMS-DC" {
		t.Fatalf("unknown address: name=%s pending=%q", hb.Name, pending())
	}
	clock.Advance(time.Minute)
	hb = beat(ipAmsterdam)
	if hb.Name != "NL-AMS-DC-001" || hb.NodeID != agent.NodeID || pending() != "" {
		t.Fatalf("after the debounce time: name=%s node=%s pending=%q", hb.Name, hb.NodeID, pending())
	}

	var name, locationCode string
	e.scan(`SELECT name, location_code FROM nodes WHERE id = $1`, []any{agent.NodeID}, &name, &locationCode)
	if name != "NL-AMS-DC-001" || locationCode != "AMS" {
		t.Fatalf("node row: name=%s location_code=%s", name, locationCode)
	}
	if n := e.count(`SELECT count(*) FROM nodes`); n != 1 {
		t.Fatalf("nodes = %d, want 1", n)
	}
	rows, err := e.pool.Query(e.ctx, `SELECT name, reason, valid_to IS NULL FROM node_name_history WHERE node_id = $1 ORDER BY valid_from`, agent.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type entry struct {
		name, reason string
		open         bool
	}
	var history []entry
	for rows.Next() {
		var h entry
		if err := rows.Scan(&h.name, &h.reason, &h.open); err != nil {
			t.Fatal(err)
		}
		history = append(history, h)
	}
	want := []entry{{"DE-FRA-DC-001", "registered", false}, {"NL-AMS-DC-001", "location_change", true}}
	if len(history) != 2 || history[0] != want[0] || history[1] != want[1] {
		t.Fatalf("name history = %+v, want %+v", history, want)
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind = 'renamed' AND details->>'from' = 'DE-FRA-DC-001' AND details->>'to' = 'NL-AMS-DC-001'`, agent.NodeID); n != 1 {
		t.Fatalf("renamed events = %d, want 1", n)
	}
	eventually(t, 5*time.Second, "renamed event on the bus", func() bool { return len(e.eventsOf(bus.NodeEventRenamed)) == 1 })

	// The old name is not reused: the next node in Frankfurt is 002.
	if next := e.onlineAgent(ipFrankfurt); next.Name != "DE-FRA-DC-002" {
		t.Fatalf("next node in Frankfurt = %s, want DE-FRA-DC-002", next.Name)
	}
}
