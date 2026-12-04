package agentapi_test

import (
	"slices"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// A quarantined node keeps measuring reference targets, so that its recovery
// stays measurable (docs/trust.md); everything else and its one-off jobs are
// left out. The emergency stop still stops it.
func TestPlanQuarantinedNode(t *testing.T) {
	e := newEnv(t, envOpts{})
	agent := e.onlineAgent(ipFrankfurt)
	resolver := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")
	reference := e.seedTarget("ref-a", "reference", "192.0.2.2")
	anchor := e.seedTarget("anchor-a", "anchor", "192.0.2.3")

	regional := e.assign(agent.NodeID, resolver, "dns", 60, `{}`)
	globalRef := e.assign(agent.NodeID, resolver, "ping", 60, `{}`)
	e.exec(`UPDATE measurement_assignments SET bucket = 'global_reference' WHERE id = $1`, globalRef)
	byCategory := e.assign(agent.NodeID, reference, "http", 60, `{}`)
	toAnchor := e.assign(agent.NodeID, anchor, "ping", 60, `{}`)
	e.seedJob(agent.NodeID, resolver, "ping", time.Now().Add(time.Hour))

	all := []string{regional.String(), globalRef.String(), byCategory.String(), toAnchor.String()}
	refOnly := []string{globalRef.String(), byCategory.String(), toAnchor.String()}
	slices.Sort(all)
	slices.Sort(refOnly)
	sorted := func(ids []string) []string { slices.Sort(ids); return ids }

	if plan := mustPlan(t, agent); plan.Paused || !slices.Equal(sorted(taskIDs(plan)), all) || len(plan.Jobs) != 1 {
		t.Fatalf("plan of a trusted node: paused=%v tasks=%v jobs=%d", plan.Paused, taskIDs(plan), len(plan.Jobs))
	}

	const restore = `UPDATE nodes SET status = 'online', trust_level = 'trusted' WHERE id = $1`
	for _, c := range []struct{ name, sql string }{
		{"status quarantined", `UPDATE nodes SET status = 'quarantined', trust_level = 'quarantined' WHERE id = $1`},
		{"trust quarantined", `UPDATE nodes SET trust_level = 'quarantined' WHERE id = $1`},
		{"status only", `UPDATE nodes SET status = 'quarantined' WHERE id = $1`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e.exec(c.sql, agent.NodeID)
			defer e.exec(restore, agent.NodeID)
			plan := mustPlan(t, agent)
			if plan.Paused || !slices.Equal(sorted(taskIDs(plan)), refOnly) || len(plan.Jobs) != 0 {
				t.Fatalf("plan of a quarantined node: paused=%v tasks=%v jobs=%d, want the reference tasks %v and no jobs",
					plan.Paused, taskIDs(plan), len(plan.Jobs), refOnly)
			}
		})
	}

	e.exec(`UPDATE nodes SET status = 'quarantined', trust_level = 'quarantined' WHERE id = $1`, agent.NodeID)
	e.exec(`INSERT INTO system_settings (key, value) VALUES ($1, 'true'::jsonb)
	        ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, platform.SettingEmergencyStop)
	if plan := mustPlan(t, agent); !plan.Paused || len(plan.Tasks) != 0 {
		t.Fatalf("quarantined node during the emergency stop: paused=%v tasks=%d", plan.Paused, len(plan.Tasks))
	}
}
