package agentapi_test

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

func mustPlan(t *testing.T, c *agenttest.Client) *protocol.Plan {
	t.Helper()
	plan, err := c.Plan(context.Background())
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	return plan
}

func taskIDs(plan *protocol.Plan) []string {
	ids := []string{}
	for _, task := range plan.Tasks {
		ids = append(ids, task.ID)
	}
	return ids
}

// TestEmergencyStop: the global stop empties every plan at once. It is written
// to the database without refreshing the settings cache, because a plan must
// not be built from a cached "not stopped".
func TestEmergencyStop(t *testing.T) {
	e := newEnv(t, envOpts{})
	agent := e.onlineAgent(ipFrankfurt)
	target := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")
	task := e.assign(agent.NodeID, target, "ping", 60, `{}`)
	e.seedJob(agent.NodeID, target, "ping", time.Now().Add(time.Hour))

	plan := mustPlan(t, agent)
	if plan.Paused || len(plan.Tasks) != 1 || plan.Tasks[0].ID != task.String() || len(plan.Jobs) != 1 {
		t.Fatalf("plan before the stop: paused=%v tasks=%d jobs=%d", plan.Paused, len(plan.Tasks), len(plan.Jobs))
	}

	e.exec(`INSERT INTO system_settings (key, value) VALUES ($1, 'true'::jsonb)
	        ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, platform.SettingEmergencyStop)
	stopped := mustPlan(t, agent)
	if !stopped.Paused || len(stopped.Tasks) != 0 || len(stopped.Jobs) != 0 {
		t.Fatalf("plan during the emergency stop: paused=%v tasks=%d jobs=%d", stopped.Paused, len(stopped.Tasks), len(stopped.Jobs))
	}
	if stopped.Tasks == nil {
		t.Fatal("tasks must be an empty list, not null")
	}

	e.exec(`UPDATE system_settings SET value = 'false'::jsonb WHERE key = $1`, platform.SettingEmergencyStop)
	if resumed := mustPlan(t, agent); resumed.Paused || len(resumed.Tasks) != 1 {
		t.Fatalf("plan after the stop was lifted: paused=%v tasks=%d", resumed.Paused, len(resumed.Tasks))
	}
}

func TestPlanPausedNode(t *testing.T) {
	e := newEnv(t, envOpts{})
	agent := e.onlineAgent(ipFrankfurt)
	target := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")
	e.assign(agent.NodeID, target, "ping", 60, `{}`)

	const restore = `UPDATE nodes SET paused = false, status = 'online', trust_level = 'trusted' WHERE id = $1`
	for name, sql := range map[string]string{
		"paused":        `UPDATE nodes SET paused = true WHERE id = $1`,
		"trust revoked": `UPDATE nodes SET trust_level = 'revoked' WHERE id = $1`,
	} {
		e.exec(sql, agent.NodeID)
		if plan := mustPlan(t, agent); !plan.Paused || len(plan.Tasks) != 0 {
			t.Fatalf("%s node: paused=%v tasks=%d", name, plan.Paused, len(plan.Tasks))
		}
		e.exec(restore, agent.NodeID)
		if plan := mustPlan(t, agent); plan.Paused || len(plan.Tasks) != 1 {
			t.Fatalf("node restored after %s: paused=%v tasks=%d", name, plan.Paused, len(plan.Tasks))
		}
	}
}

func TestPlanContent(t *testing.T) {
	e := newEnv(t, envOpts{})
	agent := e.onlineAgent(ipFrankfurt)

	open := e.seedTarget("open", "dns_resolver", "open.example.org")
	bySuffix := e.seedTarget("by-suffix", "service", "www.blocked.example.net")
	byCIDR := e.seedTarget("by-cidr", "service", "192.0.2.77")
	byASN := e.seedTarget("by-asn", "service", "asn.example.org")
	disabled := e.seedTarget("disabled", "service", "disabled.example.org")
	unapproved := e.seedTarget("unapproved", "service", "unapproved.example.org")
	e.exec(`UPDATE targets SET asn = 64999 WHERE id = $1`, byASN)
	e.exec(`UPDATE targets SET enabled = false WHERE id = $1`, disabled)
	e.exec(`UPDATE targets SET status = 'pending_review' WHERE id = $1`, unapproved)

	low := e.assign(agent.NodeID, open, "ping", 300, `{}`)
	high := e.assign(agent.NodeID, open, "tls", 5, `{}`)
	inactive := e.assign(agent.NodeID, open, "http", 60, `{}`)
	e.exec(`UPDATE measurement_assignments SET priority = 10 WHERE id = $1`, low)
	e.exec(`UPDATE measurement_assignments SET priority = 90 WHERE id = $1`, high)
	e.exec(`UPDATE measurement_assignments SET active = false WHERE id = $1`, inactive)
	// No AS number on record, but inside a prefix of the blocked AS.
	byASNPrefix := e.seedTarget("by-asn-prefix", "service", "198.51.100.7")
	for _, target := range []uuid.UUID{bySuffix, byCIDR, byASN, byASNPrefix, disabled, unapproved} {
		e.assign(agent.NodeID, target, "ping", 60, `{}`)
	}
	// A resolver asked for a name below a blocked suffix would query the
	// name servers of whoever opted out.
	byQName := e.assign(agent.NodeID, open, "dns", 60, `{"qname":"www.Blocked.Example.NET."}`)
	e.exec(`UPDATE measurement_assignments SET priority = 99 WHERE id = $1`, byQName)
	// The AS is expanded into the prefixes the controller knows for it: the
	// routing watchlist and announcements seen by RIS Live. A prefix shorter
	// than /8 is not taken.
	e.exec(`INSERT INTO routing_watchlist (id, prefix, expected_origins) VALUES ($1, '198.51.100.0/24', '{64999, 65001}'), ($2, '10.0.0.0/8', '{65001}')`,
		platform.NewID(), platform.NewID())
	if err := e.ch.Exec(e.ctx, `INSERT INTO routing_events (at, type, prefix, origin_asn) VALUES (?, 'announcement', '203.0.113.0/24', 64999), (?, 'announcement', '0.0.0.0/4', 64999), (?, 'withdrawal', '192.0.2.128/25', 64999)`,
		time.Now(), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	for kind, value := range map[string]string{"domain_suffix": "blocked.example.net", "cidr": "192.0.2.64/26", "asn": "AS64999", "hostname": "Other.Example.COM."} {
		e.exec(`INSERT INTO target_blocklist (id, kind, value) VALUES ($1, $2, $3)`, platform.NewID(), kind, value)
	}
	e.exec(`INSERT INTO target_blocklist (id, kind, value, expires_at) VALUES ($1, 'hostname', 'open.example.org', now() - interval '1 hour')`, platform.NewID())

	plan := mustPlan(t, agent)
	if got, want := taskIDs(plan), []string{high.String(), low.String()}; !slices.Equal(got, want) {
		t.Fatalf("tasks = %v, want %v (blocked, disabled, unapproved and inactive ones left out, highest priority first)", got, want)
	}
	// Intervals below the protocol minimum are raised, TLS gets the target's
	// first port that the type may use.
	if task := plan.Tasks[0]; task.IntervalSec != protocol.MinTaskIntervalSec || task.Target.Port != 443 || task.Priority != 90 {
		t.Fatalf("tls task: %+v", task)
	}
	// The port the scheduler chose wins over the target's first port, unless
	// the type may not use it.
	dns := e.assign(agent.NodeID, open, "dns", 60, `{}`)
	e.exec(`UPDATE measurement_assignments SET port = 53 WHERE id = $1`, dns)
	tls := e.assign(agent.NodeID, open, "tls", 60, `{}`)
	e.exec(`UPDATE measurement_assignments SET port = 53 WHERE id = $1`, tls)
	ports := map[string]int{}
	for _, task := range mustPlan(t, agent).Tasks {
		ports[task.ID] = task.Target.Port
	}
	if ports[dns.String()] != 53 || ports[tls.String()] != 443 {
		t.Fatalf("ports: dns %d (want 53), tls %d (want 443, 53 is not a TLS port)", ports[dns.String()], ports[tls.String()])
	}
	e.exec(`UPDATE measurement_assignments SET active = false WHERE id IN ($1, $2)`, dns, tls)

	// Suffixes go out with a leading dot, the agent's guard blocks the name
	// and everything below it. The prefixes of the blocked AS follow.
	if want := []string{"192.0.2.64/26", ".blocked.example.net", "other.example.com", "198.51.100.0/24", "203.0.113.0/24"}; !slices.Equal(plan.Blocklist, want) {
		t.Fatalf("blocklist = %v, want %v", plan.Blocklist, want)
	}

	// Limits: profile defaults, then policies, then the operator's own limits,
	// which can only lower a value.
	if plan.Limits != (protocol.PlanLimits{MaxConcurrent: 8, MaxRequestsPerSec: 5, MaxTrafficMBHour: 200, MaxTrafficMBDay: 2000}) {
		t.Fatalf("default limits: %+v", plan.Limits)
	}
	e.exec(`INSERT INTO node_policies (id, name, priority, settings) VALUES ($1, 'all nodes', 10, '{"limits": {"max_concurrent": 16, "max_traffic_mb_hour": 100}}')`, platform.NewID())
	e.exec(`UPDATE nodes SET local_limits = '{"max_concurrent": 4, "max_traffic_mb_day": 9000}' WHERE id = $1`, agent.NodeID)
	if got, want := mustPlan(t, agent).Limits, (protocol.PlanLimits{MaxConcurrent: 4, MaxRequestsPerSec: 5, MaxTrafficMBHour: 100, MaxTrafficMBDay: 2000}); got != want {
		t.Fatalf("limits = %+v, want %+v", got, want)
	}

	// Validity follows the setting, bounded by the protocol.
	e.setSetting(platform.SettingPlanValiditySec, "600")
	if p := mustPlan(t, agent); p.ExpiresAt.Sub(p.IssuedAt) != 10*time.Minute {
		t.Fatalf("validity = %s, want 10m", p.ExpiresAt.Sub(p.IssuedAt))
	}
	e.setSetting(platform.SettingPlanValiditySec, "999999")
	if p := mustPlan(t, agent); p.ExpiresAt.Sub(p.IssuedAt) != protocol.MaxPlanValidity {
		t.Fatalf("validity = %s, want the protocol maximum %s", p.ExpiresAt.Sub(p.IssuedAt), protocol.MaxPlanValidity)
	}
}

// TestPlanThroughputGrant: the plan lists the throughput endpoints its
// throughput work measures, with a token for the node that lives as long as
// the plan, and the network type of the node.
func TestPlanThroughputGrant(t *testing.T) {
	key := bytes.Repeat([]byte{5}, 32)
	e := newEnv(t, envOpts{throughputKey: key})
	agent := e.onlineAgent(ipFrankfurt)
	e.exec(`UPDATE nodes SET network_type = 'RES' WHERE id = $1`, agent.NodeID)

	speed := e.seedTarget("speed-fra", "throughput", "speed-fra.netpulse.example")
	speedJob := e.seedTarget("speed-ams", "throughput", "speed-ams.netpulse.example")
	notAnchor := e.seedTarget("speed-x", "throughput", "speed-x.netpulse.example")
	otherAnchor := e.seedTarget("anchor-a", "anchor", "anchor-a.netpulse.example")
	e.exec(`UPDATE targets SET is_anchor = true WHERE id IN ($1, $2, $3)`, speed, speedJob, otherAnchor)
	e.assign(agent.NodeID, speed, "throughput", 21600, `{"direction":"download"}`)
	e.assign(agent.NodeID, notAnchor, "throughput", 21600, `{}`)
	e.assign(agent.NodeID, otherAnchor, "throughput", 21600, `{}`)
	e.assign(agent.NodeID, speed, "ping", 60, `{}`)
	e.seedJob(agent.NodeID, speedJob, "throughput", time.Now().Add(time.Hour))

	plan := mustPlan(t, agent)
	if plan.NetworkType != protocol.NetResidential {
		t.Errorf("network type = %q", plan.NetworkType)
	}
	g := plan.Throughput
	if g == nil || !slices.Equal(g.Hosts, []string{"speed-ams.netpulse.example", "speed-fra.netpulse.example"}) || !g.ExpiresAt.Equal(plan.ExpiresAt) {
		t.Fatalf("grant = %+v", g)
	}
	node, expires, err := protocol.VerifyThroughputToken(key, g.Token, plan.IssuedAt)
	if err != nil || node != agent.NodeID || !expires.Equal(plan.ExpiresAt.Truncate(time.Second)) {
		t.Fatalf("token: node %s expires %s, %v", node, expires, err)
	}

	// Without throughput work there is no grant.
	e.exec(`UPDATE measurement_assignments SET active = false WHERE node_id = $1 AND measurement_type = 'throughput'`, agent.NodeID)
	e.exec(`UPDATE measurement_jobs SET status = 'expired' WHERE node_id = $1`, agent.NodeID)
	if plan := mustPlan(t, agent); plan.Throughput != nil {
		t.Fatalf("grant without throughput work: %+v", plan.Throughput)
	}

	// Without a token key the controller grants nothing.
	plain := newEnv(t, envOpts{})
	a2 := plain.onlineAgent(ipFrankfurt)
	s2 := plain.seedTarget("speed-fra", "throughput", "speed-fra.netpulse.example")
	plain.exec(`UPDATE targets SET is_anchor = true WHERE id = $1`, s2)
	plain.assign(a2.NodeID, s2, "throughput", 21600, `{}`)
	if plan := mustPlan(t, a2); plan.Throughput != nil {
		t.Fatalf("grant without a token key: %+v", plan.Throughput)
	}
}

func (e *env) seedJob(nodeID string, target uuid.UUID, mtype string, notAfter time.Time) uuid.UUID {
	e.t.Helper()
	id := platform.NewID()
	e.exec(`INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, params, not_before, not_after)
	        VALUES ($1, $2, $3, $4, '{}', $5, $6)`, id, nodeID, target, mtype, time.Now().Add(-time.Minute), notAfter)
	return id
}

func TestJobLeaseAndResults(t *testing.T) {
	e := newEnv(t, envOpts{})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)
	other := e.onlineAgent(ipAmsterdam)
	target := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")

	job := e.seedJob(agent.NodeID, target, "ping", time.Now().Add(time.Hour))
	expired := e.seedJob(agent.NodeID, target, "ping", time.Now().Add(-time.Second))
	foreign := e.seedJob(other.NodeID, target, "ping", time.Now().Add(time.Hour))
	notFetched := e.seedJob(agent.NodeID, target, "ping", time.Now().Add(time.Hour))

	jobResult := func(id uuid.UUID) protocol.Result {
		r := pingResult("", target.String(), time.Now().Add(-time.Second), 10, 4)
		r.JobID = id.String()
		return r
	}

	// A job the node never received in a plan cannot have results.
	ack, err := agent.Upload(ctx, []protocol.Result{jobResult(notFetched)})
	if err != nil {
		t.Fatal(err)
	}
	if ack.Accepted != 0 || len(ack.Rejected) != 1 || ack.Rejected[0].Reason != agentapi.RejectNotAssigned {
		t.Fatalf("result for a queued job: %+v", ack)
	}
	e.exec(`DELETE FROM measurement_jobs WHERE id = $1`, notFetched)

	plan := mustPlan(t, agent)
	if len(plan.Jobs) != 1 || plan.Jobs[0].ID != job.String() || plan.Jobs[0].Target.ID != target.String() {
		t.Fatalf("jobs in the plan: %+v", plan.Jobs)
	}
	if s := e.scanString(`SELECT status FROM measurement_jobs WHERE id = $1`, job); s != "leased" {
		t.Fatalf("job status = %s, want leased", s)
	}
	if s := e.scanString(`SELECT status FROM measurement_jobs WHERE id = $1`, expired); s != "expired" {
		t.Fatalf("overdue job status = %s, want expired", s)
	}
	// A leased job is delivered again until it completes: a lost plan response
	// does not lose the job.
	if again := mustPlan(t, agent); len(again.Jobs) != 1 {
		t.Fatalf("leased job not delivered again: %+v", again.Jobs)
	}
	if j := plan.Jobs[0]; j.Repeat != 1 || j.RepeatGapSec != 0 {
		t.Fatalf("single run job: repeat %d gap %d", j.Repeat, j.RepeatGapSec)
	}
	// Repeated runs are as far apart as a task's, and a row beyond the
	// protocol bounds goes out clamped instead of being refused by the agent.
	e.exec(`UPDATE measurement_jobs SET repeat = 9, max_retries = 7 WHERE id = $1`, job)
	if j := mustPlan(t, agent).Jobs[0]; j.Repeat != protocol.MaxJobRepeat || j.MaxRetries != protocol.MaxJobRetries || j.RepeatGapSec != protocol.MinTaskIntervalSec {
		t.Fatalf("repeated job: repeat %d retries %d gap %d", j.Repeat, j.MaxRetries, j.RepeatGapSec)
	}

	results := []protocol.Result{jobResult(job), jobResult(expired), jobResult(foreign)}
	ack, err = agent.Upload(ctx, results)
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[string]string{}
	for _, r := range ack.Rejected {
		reasons[r.ID] = r.Reason
	}
	if ack.Accepted != 1 || reasons[results[1].ID] != agentapi.RejectExpired || reasons[results[2].ID] != agentapi.RejectUnknownTask {
		t.Fatalf("job results: %+v", ack)
	}
	var status string
	var received int
	e.scan(`SELECT status, results_received FROM measurement_jobs WHERE id = $1`, []any{job}, &status, &received)
	if status != "leased" || received != 1 {
		t.Fatalf("job after its first of 5 runs: status=%s results=%d", status, received)
	}
	// The job completes with the runs the plan asked for, not the 9 of its row.
	more := []protocol.Result{jobResult(job), jobResult(job), jobResult(job), jobResult(job)}
	if ack, err := agent.Upload(ctx, more); err != nil || ack.Accepted != 4 {
		t.Fatalf("further runs: %+v, %v", ack, err)
	}
	e.scan(`SELECT status, results_received FROM measurement_jobs WHERE id = $1`, []any{job}, &status, &received)
	if status != "completed" || received != 5 {
		t.Fatalf("job after its results: status=%s results=%d", status, received)
	}
	if after := mustPlan(t, agent); len(after.Jobs) != 0 {
		t.Fatalf("completed job still in the plan: %+v", after.Jobs)
	}
}
