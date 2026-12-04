package e2e

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestScenarios brings the stack up like TestEndToEnd (steps 1 to 6) and then
// runs the failure and lifecycle scenarios of README.md, "Scenarios": claim,
// blocklist propagation, revocation (signed and forged), a mass offline that
// reaches a webhook as platform.problem, and a controller outage.
func TestScenarios(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_E2E") != "1" {
		t.Skip("end-to-end scenarios: set NETPULSE_TEST_E2E=1 (needs Docker, takes about 25 minutes)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Minute)
	defer cancel()

	s := newStack(t)
	// Contributor accounts for the claim; a mass offline of 3 of the 5 nodes
	// counts (the server default of 5 needs a larger stack).
	s.setEnv("E2E_PUBLIC_REGISTRATION", "true")
	s.setEnv("E2E_MASS_OFFLINE_MINIMUM", "3")
	r := &run{s: s, ctx: ctx, nodes: map[string]nodeInfo{}}
	r.report.Project, r.report.StartedAt = s.project, s.start.UTC()
	r.report.Scenarios = map[string]any{}
	s.logf("compose project %s (scenarios)", s.project)

	r.cleanupAtEnd(t)
	r.runSteps(t, []step{
		{"1_stack_starts", r.stepStack},
		{"2_admin_signs_in", r.stepAdmin},
		{"3_targets_and_plans", r.stepConfigure},
		{"4_agents_enroll", r.stepEnroll},
		{"5_scheduler_assigns", r.stepSchedule},
		{"6_measurements_stored", r.stepMeasurements},
		{"7_scenario_setup", r.scenarioSetup},
		{"8_claim", r.scenarioClaim},
		{"9_blocklist", r.scenarioBlocklist},
		{"10_revocation", r.scenarioRevocation},
		{"11_platform_failure", r.scenarioPlatformFailure},
		{"12_controller_outage", r.scenarioControllerOutage},
	})
	s.logf("all scenarios passed in %s", time.Since(s.start).Round(time.Second))
}

// scenarioState is what the scenarios share.
type scenarioState struct {
	hookSecret string
	channelID  string
	nodeF      nodeInfo // agent-f, behind the mitm
}

const (
	hooksURL = "https://" + hooksHost + "/netpulse"
	// Heartbeat jitter of the agent: plus or minus 10 % (engine.jittered).
	heartbeatJitter = 0.1
	// requestAllowance covers one heartbeat and one plan fetch on the local
	// network, both answered from PostgreSQL. It is generous: measured
	// values are below one second.
	requestAllowance = 5 * time.Second
)

func (r *run) scenario(name string) map[string]any {
	m, ok := r.report.Scenarios[name].(map[string]any)
	if !ok {
		m = map[string]any{}
		r.report.Scenarios[name] = m
	}
	return m
}

// ---------------------------------------------------------------------------
// 7. Setup: webhook receiver, channel and rule, agent-f behind the mitm
// ---------------------------------------------------------------------------

func (r *run) scenarioSetup(t *testing.T) {
	ctx, a := r.ctx, r.admin
	rep := r.scenario("setup")
	r.s.mustCompose(ctx, "up", "-d", "--no-build", "hooks", "mitm")

	secret := make([]byte, 24)
	_, _ = rand.Read(secret)
	r.sc.hookSecret = hex.EncodeToString(secret)
	var ch map[string]any
	if err := a.post(ctx, adminPrefix+"/notifications/channels", map[string]any{
		"name": "E2E webhook", "kind": "webhook", "enabled": true,
		"config": map[string]any{"url": hooksURL, "secret": r.sc.hookSecret},
	}, &ch); err != nil {
		t.Fatal(err)
	}
	r.sc.channelID = str(ch, "id")
	// A platform channel sends only once verified; a successful test
	// message verifies it. The receiver may need a moment to listen.
	var test map[string]any
	err := eventually(ctx, time.Minute, 3*time.Second, func() error {
		if err := a.post(ctx, adminPrefix+"/notifications/channels/"+r.sc.channelID+"/test", nil, &test); err != nil {
			return err
		}
		if test["sent"] != true {
			return fmt.Errorf("test message not sent: %v", test["error"])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	hooks, err := r.hooksReceived()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range hooks {
		if h.event() == "test" {
			found = true
			if err := h.verify(r.sc.hookSecret); err != nil {
				t.Errorf("test webhook: %v", err)
			}
		}
	}
	if !found {
		t.Fatalf("the receiver got no test message: %d requests", len(hooks))
	}
	var rule map[string]any
	if err := a.post(ctx, adminPrefix+"/notifications/rules", map[string]any{
		"channel_id": r.sc.channelID, "name": "E2E platform problems", "enabled": true, "digest": "immediate",
		"filter": map[string]any{"events": []string{"platform.problem"}},
	}, &rule); err != nil {
		t.Fatal(err)
	}
	rep["channel_id"], rep["rule_id"] = r.sc.channelID, str(rule, "id")
	r.s.logf("webhook channel verified by a signed test message to %s, rule for platform.problem", hooksURL)

	// agent-f enrolls through the mitm with the same token as the others.
	r.s.mustCompose(ctx, "up", "-d", "--no-build", "agent-f")
	var node map[string]any
	err = eventually(ctx, 3*time.Minute, 3*time.Second, func() error {
		var list []map[string]any
		if err := a.get(ctx, adminPrefix+"/nodes?limit=200", &list); err != nil {
			return err
		}
		for _, n := range list {
			if int64(num(n, "asn")) == 65006 {
				node = n
				if str(n, "status") != "online" {
					return fmt.Errorf("agent-f is %s", str(n, "status"))
				}
				return nil
			}
		}
		return errors.New("agent-f has not enrolled")
	})
	if err != nil {
		t.Fatal(err)
	}
	r.sc.nodeF = nodeInfo{ID: str(node, "id"), Name: str(node, "name"), PublicID: str(node, "public_id")}
	st, err := r.mitmStats()
	if err != nil {
		t.Fatal(err)
	}
	// The mitm checks every real answer with its own copy of the response
	// message format. All must verify, or the forgeries below would prove
	// nothing.
	if st.RealVerified == 0 || st.RealUnverified != 0 || st.KeysLearned == 0 {
		t.Fatalf("mitm: %d real answers verified, %d did not, %d keys learned", st.RealVerified, st.RealUnverified, st.KeysLearned)
	}
	rep["agent_f"] = map[string]any{"id": r.sc.nodeF.ID, "name": r.sc.nodeF.Name, "trust_level": str(node, "trust_level")}
	rep["mitm_real_answers_verified"] = st.RealVerified
	r.s.logf("agent-f %s online through the mitm, %d real answers verified by the mitm", r.sc.nodeF.Name, st.RealVerified)
}

// ---------------------------------------------------------------------------
// 8. Claim
// ---------------------------------------------------------------------------

var tokenRe = regexp.MustCompile(`[?&]token=([A-Za-z0-9_\-]+)`)

func (r *run) scenarioClaim(t *testing.T) {
	ctx, a := r.ctx, r.admin
	rep := r.scenario("claim")
	if err := a.call(ctx, http.MethodPatch, adminPrefix+"/settings", map[string]any{"enrollment.public_enabled": true}, nil); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := a.call(ctx, http.MethodPatch, adminPrefix+"/settings", map[string]any{"enrollment.public_enabled": false}, nil); err != nil {
			t.Errorf("public enrollment off again: %v", err)
		}
	}()
	r.s.mustCompose(ctx, "up", "-d", "--no-build", "agent-claim")
	var st map[string]any
	err := eventually(ctx, 3*time.Minute, 3*time.Second, func() error {
		out, err := r.s.compose(ctx, "exec", "-T", "agent-claim", "/netpulse-agent", "status", "--json")
		if err != nil {
			return err
		}
		if i := strings.Index(out, "{"); i >= 0 {
			st = nil
			if err := json.Unmarshal([]byte(out[i:]), &st); err != nil {
				return err
			}
		}
		if str(st, "node_id") == "" || str(st, "claim_code") == "" {
			return fmt.Errorf("not enrolled with a claim code yet (mode %s)", str(st, "mode"))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeID, code := str(st, "node_id"), str(st, "claim_code")
	var before map[string]any
	if err := a.get(ctx, adminPrefix+"/nodes/"+nodeID, &before); err != nil {
		t.Fatal(err)
	}
	r.s.logf("agent-claim enrolled without a token as %s (%s), claim code issued", str(before, "name"), str(before, "status"))

	// A contributor account: register, confirm the address with the link
	// the server logs (no SMTP in the test), sign in on the website.
	user := newAPI(a.base)
	user.origin = webOrigin
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	email := "contributor-" + hex.EncodeToString(suffix) + "@e2e.netpulse.example"
	password := "e2e-contributor-" + hex.EncodeToString(suffix) + "-password"
	if err := user.post(ctx, "/api/v1/auth/register", map[string]any{"email": email, "password": password, "display_name": "E2E contributor", "locale": "en"}, nil); err != nil {
		t.Fatal(err)
	}
	var token string
	err = eventually(ctx, time.Minute, 2*time.Second, func() error {
		lines, err := r.s.serverLogLines(ctx)
		if err != nil {
			return err
		}
		for _, l := range lines {
			if l["to"] == email {
				if m := tokenRe.FindStringSubmatch(str(l, "text")); m != nil {
					token = m[1]
				}
			}
		}
		if token == "" {
			return errors.New("no verification mail in the server log")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := user.post(ctx, "/api/v1/auth/verify-email", map[string]any{"token": token}, nil); err != nil {
		t.Fatal(err)
	}
	if err := user.post(ctx, "/api/v1/auth/login", map[string]any{"email": email, "password": password}, nil); err != nil {
		t.Fatal(err)
	}
	var mine []map[string]any
	if err := user.get(ctx, "/api/v1/me/contributor/nodes", &mine); err != nil {
		t.Fatal(err)
	}
	if len(mine) != 0 {
		t.Fatalf("a fresh account owns %d nodes", len(mine))
	}

	// Typed as a person would: lower case, spaces instead of dashes.
	typed := strings.ToLower(strings.ReplaceAll(code, "-", " "))
	var claimed map[string]any
	if err := user.post(ctx, "/api/v1/me/contributor/nodes/claim", map[string]any{"code": typed}, &claimed); err != nil {
		t.Fatal(err)
	}
	if str(claimed, "id") != nodeID {
		t.Errorf("claim returned node %s, want %s", str(claimed, "id"), nodeID)
	}
	if err := user.get(ctx, "/api/v1/me/contributor/nodes", &mine); err != nil {
		t.Fatal(err)
	}
	if len(mine) != 1 || str(mine[0], "id") != nodeID {
		t.Errorf("account nodes after the claim: %v", mine)
	}
	// The code is spent: a second claim, by the same or another account,
	// is refused with the one answer for every invalid code.
	err = user.post(ctx, "/api/v1/me/contributor/nodes/claim", map[string]any{"code": code}, nil)
	var ae *apiError
	if !errors.As(err, &ae) || ae.Status/100 != 4 {
		t.Errorf("second claim with the same code: %v, want a 4xx refusal", err)
	}
	var after map[string]any
	if err := a.get(ctx, adminPrefix+"/nodes/"+nodeID, &after); err != nil {
		t.Fatal(err)
	}
	if str(after, "ownership") != "community" {
		t.Errorf("admin view after the claim: ownership %q, want community", str(after, "ownership"))
	}
	rep["node_id"], rep["node_name"], rep["status_before"] = nodeID, str(before, "name"), str(before, "status")
	rep["ownership_after"], rep["account_nodes_after"] = str(after, "ownership"), len(mine)
	rep["second_claim_refused"] = ae != nil
	r.s.logf("claim: node %s now in the account %s, ownership %s, a second use of the code refused", str(before, "name"), email, str(after, "ownership"))

	// The node leaves the stack: it would only add a pending node to the
	// counts of the later scenarios.
	r.s.mustCompose(ctx, "stop", "--timeout", "5", "agent-claim")
}

// ---------------------------------------------------------------------------
// 9. Blocklist propagation
// ---------------------------------------------------------------------------

// blocklistBound is the documented upper bound from a blocklist entry to the
// last agent that stops measuring the blocked target:
//
//	creating the entry bumps the plan version of every node in the same
//	transaction (adminapi/ops/blocklist.go, nodectl.BumpAllPlans);
//	the next heartbeat of an agent comes at most one interval plus 10 %
//	jitter later (agent engine.jittered) and announces the new version;
//	the agent then fetches, verifies and applies the plan before it returns
//	to its heartbeat loop (engine.maybeFetchPlan): one plan request.
//
// So: 1.1 x heartbeat interval + one heartbeat and one plan request. A
// measurement that started before the new plan took effect may still finish
// and be uploaded; none may start later.
func blocklistBound() time.Duration {
	return time.Duration(float64(heartbeatSec)*(1+heartbeatJitter)*float64(time.Second)) + requestAllowance
}

func (r *run) scenarioBlocklist(t *testing.T) {
	ctx := r.ctx
	rep := r.scenario("blocklist")
	bound := blocklistBound()
	services := r.agentServices()

	// Who measures the target now.
	measuring := map[string]bool{}
	rows, err := r.s.clickhouse(ctx, fmt.Sprintf(`SELECT toString(node_id) FROM measurements WHERE target_id = toUUID('%s')
AND started_at > now64(3) - INTERVAL 120 SECOND AND %s GROUP BY node_id`, r.targetID, scheduledOnly))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		measuring[row[0]] = true
	}
	if len(measuring) < len(agentSpecs) {
		t.Fatalf("only %d nodes measured the target in the last 2 minutes", len(measuring))
	}

	t0 := time.Now().UTC()
	var res map[string]any
	if err := r.admin.post(ctx, adminPrefix+"/blocklist", map[string]any{
		"kind": "cidr", "value": "203.0.113.10/32", "reason": "End-to-end test of blocklist propagation",
	}, &res); err != nil {
		t.Fatal(err)
	}
	answered := time.Since(t0)
	effect := obj(res, "effect")
	r.s.logf("blocklist entry %s created in %s, effect %v; bound %s", str(res, "value"), answered.Round(time.Millisecond), effect, bound)
	if int(num(effect, "targets_disabled")) != 1 || int(num(effect, "nodes_bumped")) < len(measuring) {
		t.Errorf("effect %v: want 1 target disabled and every measuring node bumped", effect)
	}

	// Wait until every node uploaded control results that started well
	// after the bound. Uploads keep the order of the queue, so every result
	// of the blocked target that started earlier has arrived by then.
	after := t0.Add(bound + 5*time.Second)
	err = eventually(ctx, 3*time.Minute, 5*time.Second, func() error {
		rows, err := r.s.clickhouse(ctx, fmt.Sprintf(`SELECT toString(node_id) FROM measurements WHERE target_id = toUUID('%s')
AND started_at > %s GROUP BY node_id`, r.controlID, chTime(after)))
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for _, row := range rows {
			have[row[0]] = true
		}
		for id := range measuring {
			if !have[id] {
				return fmt.Errorf("node %s has no control result after %s yet", id, after.Format(time.RFC3339))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// When did each agent apply the new plan (its log), and when did it
	// start its last measurement of the blocked target (ClickHouse)?
	lastStart := map[string]time.Time{}
	rows, err = r.s.clickhouse(ctx, fmt.Sprintf(`SELECT toString(node_id), toUnixTimestamp64Milli(max(started_at)) FROM measurements
WHERE target_id = toUUID('%s') AND started_at > %s GROUP BY node_id`, r.targetID, chTime(t0.Add(-10*time.Minute))))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		lastStart[row[0]] = time.UnixMilli(int64(atoi(row[1]))).UTC()
	}
	var worst time.Duration
	perNode := []map[string]any{}
	for _, svc := range services {
		id := r.serviceNode(svc).ID
		if !measuring[id] {
			continue
		}
		applied, err := r.planAppliedAfter(svc, t0)
		if err != nil {
			t.Errorf("%s: %v", svc, err)
			continue
		}
		lag := applied.Sub(t0)
		last := lastStart[id]
		rec := map[string]any{"service": svc, "node": r.serviceNode(svc).Name, "plan_applied_after_ms": lag.Milliseconds(),
			"last_target_start_after_ms": last.Sub(t0).Milliseconds()}
		perNode = append(perNode, rec)
		worst = max(worst, lag)
		if lag > bound {
			t.Errorf("%s applied the plan with the blocklist %s after the entry, bound %s", svc, lag.Round(time.Millisecond), bound)
		}
		// started_at comes from the agent clock; all containers share the
		// host clock, a small tolerance covers rounding.
		if last.After(applied.Add(500 * time.Millisecond)) {
			t.Errorf("%s started a measurement of the blocked target at %s, after it applied the new plan at %s", svc, last, applied)
		}
		r.s.logf("blocklist: %-8s plan applied %6.2fs after the entry, last start of the target %6.2fs after it", svc, lag.Seconds(), last.Sub(t0).Seconds())
	}
	rows, err = r.s.clickhouse(ctx, fmt.Sprintf(`SELECT count() FROM measurements WHERE target_id = toUUID('%s') AND started_at > %s`,
		r.targetID, chTime(t0.Add(bound))))
	if err != nil {
		t.Fatal(err)
	}
	if n := atoi(cell(rows, 0, 0)); n != 0 {
		t.Errorf("%d measurements of the blocked target started later than %s after the entry", n, bound)
	}
	rep["entry"] = str(res, "id")
	rep["effect"] = effect
	rep["bound_ms"] = bound.Milliseconds()
	rep["last_agent_applied_after_ms"] = worst.Milliseconds()
	rep["nodes"] = perNode
	r.s.logf("blocklist: the last of %d agents applied the plan %s after the entry (bound %s)", len(perNode), worst.Round(time.Millisecond), bound)
}

// agentServices lists the agent containers that run at this point.
func (r *run) agentServices() []string {
	out := make([]string, 0, len(agentSpecs)+1)
	for _, sp := range agentSpecs {
		out = append(out, sp.service)
	}
	if r.sc.nodeF.ID != "" {
		out = append(out, "agent-f")
	}
	return out
}

func (r *run) serviceNode(svc string) nodeInfo {
	if svc == "agent-f" {
		return r.sc.nodeF
	}
	return r.nodes[svc]
}

// agentLog returns the JSON log lines of an agent container.
func (r *run) agentLog(svc string) ([]map[string]any, error) {
	out, err := r.s.compose(r.ctx, "logs", "--no-color", "--no-log-prefix", svc)
	if err != nil {
		return nil, err
	}
	var lines []map[string]any
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			lines = append(lines, m)
		}
	}
	return lines, nil
}

// planAppliedAfter returns when the agent logged "plan in effect" for the
// first time after t.
func (r *run) planAppliedAfter(svc string, t time.Time) (time.Time, error) {
	lines, err := r.agentLog(svc)
	if err != nil {
		return time.Time{}, err
	}
	for _, l := range lines {
		if l["msg"] != "plan in effect" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, str(l, "time"))
		if err == nil && at.After(t) {
			return at, nil
		}
	}
	return time.Time{}, errors.New("no \"plan in effect\" in the agent log after the blocklist entry")
}

func chTime(t time.Time) string {
	return fmt.Sprintf("toDateTime64('%s', 3, 'UTC')", t.UTC().Format("2006-01-02 15:04:05.000"))
}

// ---------------------------------------------------------------------------
// 10. Revocation
// ---------------------------------------------------------------------------

type mitmStats struct {
	Mode           string         `json:"mode"`
	Requests       int            `json:"requests"`
	Forwarded      int            `json:"forwarded"`
	Forged         map[string]int `json:"forged"`
	RealVerified   int            `json:"real_verified"`
	RealUnverified int            `json:"real_unverified"`
	KeysLearned    int            `json:"keys_learned"`
	LastStatus     int            `json:"last_status"`
	RealStatuses   map[string]int `json:"real_statuses"`
}

func (r *run) mitmCtl(method, path string) ([]byte, error) {
	out, err := r.s.compose(r.ctx, "exec", "-T", "mitm", "/target", "ctl", method, "http://127.0.0.1:8081"+path)
	if err != nil {
		return nil, err
	}
	return []byte(out), nil
}

func (r *run) mitmStats() (mitmStats, error) {
	var st mitmStats
	raw, err := r.mitmCtl(http.MethodGet, "/stats")
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(raw, &st)
}

func (r *run) mitmMode(mode string) error {
	_, err := r.mitmCtl(http.MethodPost, "/mode?m="+mode)
	return err
}

func (r *run) scenarioRevocation(t *testing.T) {
	ctx := r.ctx
	rep := r.scenario("revocation")
	n := r.sc.nodeF

	// Forged answers: each mode until the agent got several, then real
	// answers again. The agent must keep running and stay online.
	forged := map[string]int{}
	for _, mode := range []string{"unsigned", "wrongkey", "replay", "command"} {
		base, err := r.mitmStats()
		if err != nil {
			t.Fatal(err)
		}
		if err := r.mitmMode(mode); err != nil {
			t.Fatal(err)
		}
		err = eventually(ctx, 90*time.Second, 2*time.Second, func() error {
			st, err := r.mitmStats()
			if err != nil {
				return err
			}
			if got := st.Forged[mode] - base.Forged[mode]; got < 3 {
				return fmt.Errorf("%d forged answers delivered", got)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
		st := r.agentStatus(t, "agent-f")
		if m := str(st, "mode"); m != "running" {
			t.Fatalf("after forged answers (%s) agent-f is in mode %q (%s)", mode, m, str(st, "revoked_reason"))
		}
		if err := r.mitmMode("passthrough"); err != nil {
			t.Fatal(err)
		}
		end, _ := r.mitmStats()
		forged[mode] = end.Forged[mode] - base.Forged[mode]
		// Real answers reach the agent again: a forwarded heartbeat.
		err = eventually(ctx, 3*time.Minute, 2*time.Second, func() error {
			now, err := r.mitmStats()
			if err != nil {
				return err
			}
			if now.Forwarded <= end.Forwarded {
				return errors.New("no request forwarded since the forgery stopped")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("after %s: %v", mode, err)
		}
		r.s.logf("revocation: %d forged answers (%s) ignored by agent-f, real answers flow again", forged[mode], mode)
	}
	var d map[string]any
	err := eventually(ctx, 2*time.Minute, 3*time.Second, func() error {
		if err := r.admin.get(ctx, adminPrefix+"/nodes/"+n.ID, &d); err != nil {
			return err
		}
		if hb, err := time.Parse(time.RFC3339Nano, str(d, "last_heartbeat_at")); err != nil || time.Since(hb) > 2*heartbeatSec*time.Second {
			return fmt.Errorf("last heartbeat %s", str(d, "last_heartbeat_at"))
		}
		if str(d, "status") != "online" {
			return fmt.Errorf("status %s", str(d, "status"))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("agent-f after the forgeries: %v", err)
	}
	st, err := r.mitmStats()
	if err != nil {
		t.Fatal(err)
	}
	if st.RealUnverified != 0 {
		t.Errorf("mitm: %d real answers did not verify with its message format", st.RealUnverified)
	}

	// The real revocation: a signed answer stops the agent for good.
	revokedAt := time.Now()
	if err := r.admin.post(ctx, adminPrefix+"/nodes/"+n.ID+"/actions", map[string]any{"action": "revoke", "reason": "End-to-end test of the revocation"}, nil); err != nil {
		t.Fatal(err)
	}
	var stopped map[string]any
	err = eventually(ctx, 2*time.Minute, time.Second, func() error {
		stopped = r.agentStatus(t, "agent-f")
		if str(stopped, "mode") != "revoked" {
			return fmt.Errorf("mode %q", str(stopped, "mode"))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	lag := time.Since(revokedAt)
	if lag > blocklistBound() {
		// The same path as a plan change: the next heartbeat carries it.
		t.Errorf("agent-f took %s to stop after the revocation, bound %s", lag.Round(time.Second), blocklistBound())
	}
	time.Sleep(3 * time.Second)
	quiet, err := r.mitmStats()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Second)
	later, err := r.mitmStats()
	if err != nil {
		t.Fatal(err)
	}
	if later.Requests != quiet.Requests {
		t.Errorf("the revoked agent sent %d requests in 30 s", later.Requests-quiet.Requests)
	}
	if err := r.admin.get(ctx, adminPrefix+"/nodes/"+n.ID, &d); err != nil {
		t.Fatal(err)
	}
	if str(d, "status") != "revoked" {
		t.Errorf("node status %s after the revocation", str(d, "status"))
	}
	rep["forged_answers"] = forged
	rep["mitm_real_answers_verified"] = later.RealVerified
	rep["real_statuses_seen_by_mitm"] = later.RealStatuses
	rep["revoked_reason"] = str(stopped, "revoked_reason")
	rep["revoke_to_agent_stopped_ms"] = lag.Milliseconds()
	rep["requests_after_revocation_30s"] = later.Requests - quiet.Requests
	r.s.logf("revocation: agent-f stopped %s after the admin action (%s), no request in 30 s since", lag.Round(100*time.Millisecond), str(stopped, "revoked_reason"))
}

// ---------------------------------------------------------------------------
// 11. Platform failure: mass offline -> platform.problem -> webhook
// ---------------------------------------------------------------------------

type hookRequest struct {
	ReceivedAt time.Time           `json:"received_at"`
	Header     map[string][]string `json:"header"`
	Body       string              `json:"body"`
}

func (h hookRequest) header(suffix string) string {
	for k, v := range h.Header {
		if strings.HasSuffix(strings.ToLower(k), strings.ToLower(suffix)) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

func (h hookRequest) event() string {
	var b struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal([]byte(h.Body), &b)
	return b.Type
}

// verify checks the signature header as backend/internal/notify.Sign
// computes it: "sha256=" + hex HMAC-SHA256 of timestamp "." body.
func (h hookRequest) verify(secret string) error {
	ts, sig := h.header("-Timestamp"), h.header("-Signature")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "." + h.Body))
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); ts == "" || !hmac.Equal([]byte(want), []byte(sig)) {
		return fmt.Errorf("signature %q does not verify (timestamp %q)", sig, ts)
	}
	return nil
}

func (r *run) hooksReceived() ([]hookRequest, error) {
	out, err := r.s.compose(r.ctx, "exec", "-T", "hooks", "/target", "ctl", http.MethodGet, "http://127.0.0.1:8081/received")
	if err != nil {
		return nil, err
	}
	var hooks []hookRequest
	return hooks, json.Unmarshal([]byte(out), &hooks)
}

func (r *run) platformProblems(since time.Time) ([]hookRequest, error) {
	all, err := r.hooksReceived()
	if err != nil {
		return nil, err
	}
	var out []hookRequest
	for _, h := range all {
		if h.event() == "platform.problem" && h.ReceivedAt.After(since) {
			out = append(out, h)
		}
	}
	return out, nil
}

func (r *run) scenarioPlatformFailure(t *testing.T) {
	ctx := r.ctx
	rep := r.scenario("platform_failure")
	stop := []string{"agent-a", "agent-b", "agent-c"}
	offlineAfter := time.Duration(3*heartbeatSec+offlineGraceSec) * time.Second
	stoppedAt := time.Now().UTC()
	r.s.mustCompose(ctx, append([]string{"stop", "--timeout", "2"}, stop...)...)
	r.s.logf("platform failure: %v stopped (3 of 5 online nodes); offline after %s, then mass offline", stop, offlineAfter)

	var hook hookRequest
	err := eventually(ctx, 4*time.Minute, 2*time.Second, func() error {
		got, err := r.platformProblems(stoppedAt)
		if err != nil {
			return err
		}
		for _, h := range got {
			if strings.Contains(h.Body, "offline") {
				hook = h
				return nil
			}
		}
		return fmt.Errorf("%d platform.problem webhooks, none about the mass offline", len(got))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := hook.verify(r.sc.hookSecret); err != nil {
		t.Error(err)
	}
	var body struct {
		Event struct {
			ID      string         `json:"id"`
			Type    string         `json:"type"`
			Problem map[string]any `json:"problem"`
		} `json:"event"`
		Subject string `json:"subject"`
	}
	if err := json.Unmarshal([]byte(hook.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Event.Type != "platform.problem" {
		t.Errorf("webhook event type %q", body.Event.Type)
	}
	rows, err := r.s.psql(ctx, `SELECT to_char(at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'), details::text FROM audit_logs
WHERE action = 'platform.mass_offline' ORDER BY at DESC LIMIT 1`)
	if err != nil {
		t.Fatal(err)
	}
	detected, _ := time.Parse(time.RFC3339Nano, cell(rows, 0, 0))
	rep["stopped"] = stop
	rep["webhook_event_id"] = body.Event.ID
	rep["webhook_subject"] = body.Subject
	rep["problem"] = body.Event.Problem
	rep["mass_offline_audit"] = cell(rows, 0, 1)
	rep["stop_to_mass_offline_ms"] = detected.Sub(stoppedAt).Milliseconds()
	rep["mass_offline_to_webhook_ms"] = hook.ReceivedAt.Sub(detected).Milliseconds()
	rep["stop_to_webhook_ms"] = hook.ReceivedAt.Sub(stoppedAt).Milliseconds()
	r.s.logf("platform failure: mass offline detected %s after the stop, webhook %s later (%q)",
		detected.Sub(stoppedAt).Round(time.Second), hook.ReceivedAt.Sub(detected).Round(time.Millisecond), body.Subject)

	r.s.mustCompose(ctx, append([]string{"start"}, stop...)...)
	err = eventually(ctx, 3*time.Minute, 3*time.Second, func() error {
		for _, svc := range stop {
			var d map[string]any
			if err := r.admin.get(ctx, adminPrefix+"/nodes/"+r.nodes[svc].ID, &d); err != nil {
				return err
			}
			if str(d, "status") != "online" {
				return fmt.Errorf("%s is %s", svc, str(d, "status"))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.s.logf("platform failure: the three agents are online again")
}

// ---------------------------------------------------------------------------
// 12. Controller outage
// ---------------------------------------------------------------------------

const outageLength = 3 * time.Minute

// rebase reads the published port of the server again: a restarted
// container may get another one.
func (r *run) rebase(t *testing.T) {
	out := strings.TrimSpace(r.s.mustCompose(r.ctx, "port", "server", "8080"))
	if out == "" {
		t.Fatal("server has no published port")
	}
	base := "http://" + strings.Fields(out)[0]
	r.admin.base, r.public.base = base, base
}

func (r *run) scenarioControllerOutage(t *testing.T) {
	ctx := r.ctx
	rep := r.scenario("controller_outage")
	rows, err := r.s.clickhouse(ctx, `SELECT count(), uniqExact(result_id) FROM measurements`)
	if err != nil {
		t.Fatal(err)
	}
	rep["rows_before"], rep["unique_before"] = atoi(cell(rows, 0, 0)), atoi(cell(rows, 0, 1))

	// What every node is assigned on the control target when the server
	// goes away. The layout is the scheduler's (agent-f took a share while
	// it was there, and its share went to some of the others); each node is
	// judged by its own plan.
	assigned := map[string]map[string]bool{}
	all, err := r.assignments()
	if err != nil {
		t.Fatal(err)
	}
	for _, as := range all {
		if str(obj(as, "target"), "id") != r.controlID {
			continue
		}
		id := str(obj(as, "node"), "id")
		if assigned[id] == nil {
			assigned[id] = map[string]bool{}
		}
		assigned[id][str(as, "measurement_type")] = true
	}
	layout := map[string]int{}
	for svc, n := range r.nodes {
		layout[svc] = len(assigned[n.ID])
		if len(assigned[n.ID]) == 0 {
			t.Fatalf("%s has no assignment on the control target", svc)
		}
	}
	rep["control_types_assigned"] = layout

	stoppedAt := time.Now().UTC()
	r.s.mustCompose(ctx, "stop", "--timeout", "10", "server")
	r.s.logf("controller outage: server stopped for %s", outageLength)

	// The agents keep their plan and measure; results queue up.
	maxQueued := map[string]int{}
	for time.Since(stoppedAt) < outageLength {
		time.Sleep(30 * time.Second)
		for _, sp := range agentSpecs {
			st := r.agentStatus(t, sp.service)
			if str(st, "mode") != "running" {
				t.Errorf("%s in mode %q during the outage", sp.service, str(st, "mode"))
			}
			if plan := obj(st, "plan"); plan == nil || num(plan, "tasks") == 0 {
				t.Errorf("%s has no plan during the outage: %v", sp.service, st["plan"])
			}
			q := int(num(obj(st, "queue_on_disk"), "results"))
			maxQueued[sp.service] = max(maxQueued[sp.service], q)
		}
	}
	startedAt := time.Now().UTC()
	r.s.mustCompose(ctx, "start", "server")
	r.rebase(t)
	err = eventually(ctx, 3*time.Minute, 2*time.Second, func() error {
		_, err := r.public.do(ctx, http.MethodGet, "/readyz", nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	r.s.logf("controller outage: server back after %s, queued on disk at most %v", startedAt.Sub(stoppedAt).Round(time.Second), maxQueued)
	for svc, q := range maxQueued {
		// The balanced profile buffers at most 20,000 results
		// (agent/internal/limits); a few minutes are far below.
		if q == 0 || q > 20000 {
			t.Errorf("%s queued %d results on disk during the outage, want more than 0 and at most 20000", svc, q)
		}
	}

	// Delivery: every node has results that started inside the outage, and
	// results that started a minute after the restart (the queue drains in
	// order, so the outage results are in by then).
	inside := fmt.Sprintf("started_at > %s AND started_at < %s", chTime(stoppedAt.Add(5*time.Second)), chTime(startedAt.Add(-5*time.Second)))
	drained := startedAt.Add(time.Minute)
	var counts [][]string
	err = eventually(ctx, 10*time.Minute, 10*time.Second, func() error {
		var err error
		counts, err = r.s.clickhouse(ctx, fmt.Sprintf(`SELECT toString(node_id), countIf(%s), countIf(started_at > %s),
toUnixTimestamp64Milli(maxIf(received_at, %s)), uniqExactIf(type, %s) FROM measurements WHERE target_id = toUUID('%s') GROUP BY node_id`,
			inside, chTime(drained), inside, inside, r.controlID))
		if err != nil {
			return err
		}
		ready := 0
		for _, row := range counts {
			if atoi(row[1]) > 0 && atoi(row[2]) > 0 {
				ready++
			}
		}
		if ready < len(agentSpecs) {
			return fmt.Errorf("%d of %d nodes delivered their outage results", ready, len(agentSpecs))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Every assigned type of a node runs every 30 s on the control target
	// (the target is blocked): about types * outage / 30 s results. The
	// check asks for half of that and for every assigned type: the agents
	// kept measuring, which a stricter count would only make flaky (tasks
	// run with jitter).
	perType := (startedAt.Sub(stoppedAt) - 10*time.Second).Seconds() / planIntervalSec
	perNode := []map[string]any{}
	byID := map[string]string{}
	for svc, n := range r.nodes {
		byID[n.ID] = svc
	}
	var lastDelivery time.Time
	for _, row := range counts {
		svc, ok := byID[row[0]]
		if !ok {
			continue
		}
		got := atoi(row[1])
		delivered := time.UnixMilli(int64(atoi(row[3]))).UTC()
		lastDelivery = later(lastDelivery, delivered)
		types, want := atoi(row[4]), len(assigned[row[0]])
		expected := int(float64(want) * perType)
		perNode = append(perNode, map[string]any{"service": svc, "results_started_in_outage": got, "types_in_outage": types,
			"types_assigned": want, "expected": expected,
			"max_queued_on_disk": maxQueued[svc], "delivered_after_restart_ms": delivered.Sub(startedAt).Milliseconds()})
		if got < expected/2 || types != want {
			t.Errorf("%s: %d results of %d types started during the outage, expected about %d of %d types", svc, got, types, expected, want)
		}
	}
	sort.Slice(perNode, func(i, j int) bool { return str(perNode[i], "service") < str(perNode[j], "service") })

	rows, err = r.s.clickhouse(ctx, `SELECT count(), uniqExact(result_id) FROM measurements`)
	if err != nil {
		t.Fatal(err)
	}
	total, unique := atoi(cell(rows, 0, 0)), atoi(cell(rows, 0, 1))
	if total != unique {
		t.Errorf("%d rows in measurements but %d result IDs: %d duplicates", total, unique, total-unique)
	}
	// Nothing was dropped from the agents' queues.
	ids := make([]string, 0, len(r.nodes))
	for _, n := range r.nodes {
		ids = append(ids, "'"+n.ID+"'")
	}
	dropped, err := r.s.psql(ctx, `SELECT name, coalesce(last_metrics->>'queue_dropped', 'missing') FROM nodes WHERE id IN (`+strings.Join(ids, ",")+`) ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != len(r.nodes) {
		t.Errorf("queue metrics of %d nodes, want %d", len(dropped), len(r.nodes))
	}
	for _, row := range dropped {
		if row[1] != "0" {
			t.Errorf("node %s dropped %s results from its queue", row[0], row[1])
		}
	}
	problems, _ := r.platformProblems(startedAt.Add(-time.Second))
	rep["outage_ms"] = startedAt.Sub(stoppedAt).Milliseconds()
	rep["nodes"] = perNode
	rep["rows_after"], rep["unique_after"], rep["duplicates"] = total, unique, total-unique
	rep["queue_dropped"] = dropped
	rep["last_outage_result_delivered_after_restart_ms"] = lastDelivery.Sub(startedAt).Milliseconds()
	rep["platform_problem_webhooks_after_restart"] = len(problems)
	r.s.logf("controller outage: %v; %d rows, %d unique result IDs; last outage result stored %s after the restart; %d platform.problem webhooks after it",
		perNode, total, unique, lastDelivery.Sub(startedAt).Round(time.Second), len(problems))
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
