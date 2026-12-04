package mcp_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Strings planted in free-text fields. None of them may leave the server.
const (
	leakIPv4     = "203.0.113.47"
	leakIPv6     = "2001:db8:77::15"
	leakEmail    = "night-shift@ops.example.org"
	leakHostPort = "db-primary.internal:5432"
	leakInstance = "netpulse-prod-7f9c2d:1"
	leakURL      = "https://user:secret@feeds.example.net/v2?key=abc"
)

var planted = []string{leakIPv4, leakIPv6, leakEmail, "db-primary.internal", "netpulse-prod-7f9c2d", "user:secret", "feeds.example.net"}

type healthStub struct{}

func (healthStub) Components(context.Context) ([]contract.HealthComponent, error) {
	return []contract.HealthComponent{{ID: "nats", Name: "NATS", State: contract.StateDegraded,
		Detail:  "reconnecting to " + leakIPv4 + ":4222 after " + leakHostPort + " refused, page " + leakEmail,
		Metrics: map[string]any{"server": "[" + leakIPv6 + "]:4222", "pending": 3}}}, nil
}

type instancesStub struct{ now time.Time }

func (s instancesStub) Instances(context.Context) ([]contract.ServerInstance, error) {
	since := contract.T(s.now.Add(-10 * time.Minute))
	last := contract.T(s.now.Add(-20 * time.Minute))
	return []contract.ServerInstance{
		{Instance: leakInstance, State: "silent", Components: []string{"ingest"}, LastReportAt: &last, SilentSince: &since},
		{Instance: "netpulse-prod-a1b2c3:7", Self: true, State: "reporting", Components: []string{"api"}, LastReportAt: &last},
	}, nil
}

func (instancesStub) Retire(context.Context, string, func(context.Context, pgx.Tx, map[string]any) error) (contract.ServerInstance, error) {
	return contract.ServerInstance{}, nil
}

// TestToolsRedaction runs every tool against the seeded world with free-text
// fields that carry addresses, emails, URLs and host names, and proves that
// none of them, nor any private field of a node, reaches the answer.
func TestToolsRedaction(t *testing.T) {
	var e *env
	e = newEnv(t, withWorld(), withDeps(func(d *adminapi.Deps) {
		d.Health = healthStub{}
		d.Instances = instancesStub{now: time.Now().UTC()}
	}))
	ctx := context.Background()
	now := e.clock()

	// Free text with secrets in a source, a sync run and a scheduler run.
	e.exec(`INSERT INTO external_sources (id, name, kind, url, enabled, health, last_sync_at, last_error, config)
		VALUES ('test_feed', 'Test feed', 'status', $1, true, 'failing', $2, $3, '{"token":"s3cret"}')`,
		leakURL, now, "GET "+leakURL+" from "+leakIPv4+" failed, mail "+leakEmail)
	e.exec(`INSERT INTO source_sync_runs (id, source_id, started_at, finished_at, status, error)
		VALUES ($1, 'test_feed', $2, $2, 'failed', $3)`, uuid.Must(uuid.NewV7()), now, "resolver "+leakIPv6+" timed out")
	e.exec(`INSERT INTO scheduler_runs (id, started_at, finished_at, status, error) VALUES ($1, $2, $2, 'failed', $3)`,
		uuid.Must(uuid.NewV7()), now, "lost connection to "+leakHostPort+" ("+leakIPv4+"), told "+leakEmail)
	e.exec(`UPDATE nodes SET status_reason = $1 WHERE id = $2`, "quarantined after report by "+leakEmail+" from "+leakIPv4, e.world.Nodes[0].ID)
	// An audit row whose details hold an address and an email.
	if err := auth.WriteAudit(ctx, e.pool, auth.AuditEntry{ActorType: auth.ActorUser, ActorID: ptr(e.users[auth.RoleOperator]),
		ActorLabel: "operator@example.org", Action: "node.quarantine", EntityType: "node", EntityID: e.world.Nodes[0].ID.String(),
		Details: map[string]any{"reason": "abuse from " + leakIPv4, "reporter": leakEmail}}); err != nil {
		t.Fatal(err)
	}

	community := e.world.Nodes[0]
	for _, n := range e.world.Nodes {
		if n.Ownership == "community" {
			community = n
			break
		}
	}
	calls := []struct {
		tool string
		args map[string]any
	}{
		{"get_overview", nil},
		{"get_health", nil},
		{"list_sources", map[string]any{"runs": 10}},
		{"list_nodes", map[string]any{"limit": 200}},
		{"list_nodes", map[string]any{"status": []string{"online"}, "limit": 5}},
		{"get_node", map[string]any{"id": community.ID.String()}},
		{"get_node", map[string]any{"id": e.world.Nodes[0].ID.String()}},
		{"list_incidents", map[string]any{"open": false, "limit": 100}},
		{"get_incident", map[string]any{"id": e.world.Incidents[0].ID.String()}},
		{"get_incident", map[string]any{"id": e.world.Incidents[0].PublicID}},
		{"get_scheduler", nil},
		{"get_pipeline", nil},
		{"list_audit", map[string]any{"limit": 100}},
		{"get_settings", nil},
		{"list_targets", map[string]any{"limit": 200}},
		{"list_targets", map[string]any{"pending": true}},
	}
	secrets := e.world.Secrets()
	answers := map[string]map[string]any{}
	for _, c := range calls {
		out, raw := e.mustCall(auth.RoleAnalyst, c.tool, c.args)
		if _, ok := answers[c.tool]; !ok {
			answers[c.tool] = out
		}
		for _, s := range planted {
			if strings.Contains(raw, s) {
				t.Errorf("%s %v: the answer contains %q", c.tool, c.args, s)
			}
		}
		for _, s := range secrets {
			switch s.Kind {
			case "node UUID", "internal incident":
				continue // nodes are named by ID here; staff may read internal incidents
			}
			if strings.Contains(raw, s.Value) {
				t.Errorf("%s %v: the answer contains the %s %q", c.tool, c.args, s.Kind, s.Value)
			}
		}
		// Fields that must not exist. ipv4 and ipv6 are also capability
		// flags (true/false): only as strings would they be addresses.
		for _, field := range []string{`"ipv4":"`, `"ipv6":"`, `"latitude":`, `"longitude":`, `"owner":`, `"display_name":`, `"host":`,
			`"actor_label":`, `"ip":`, `"actor_email":`, `"city":`, `"prefix_v4":`, `"local_limits":`, `"config":`, `"url":`} {
			if strings.Contains(raw, field) {
				t.Errorf("%s: the answer has the field %s", c.tool, field)
			}
		}
	}

	// The planted texts are still there, masked.
	sources := answers["list_sources"]["sources"].([]any)
	found := false
	for _, x := range sources {
		src := x.(map[string]any)
		if src["id"] != "test_feed" {
			continue
		}
		found = true
		msg := src["last_error"].(string)
		for _, mark := range []string{"[redacted:url]", "[redacted:ip]", "[redacted:email]"} {
			if !strings.Contains(msg, mark) {
				t.Errorf("last_error %q lacks %s", msg, mark)
			}
		}
	}
	if !found {
		t.Error("list_sources does not list the planted source")
	}
	runs := answers["get_scheduler"]["last_runs"].([]any)
	if len(runs) == 0 || !strings.Contains(runs[0].(map[string]any)["error"].(string), "[redacted:host]") {
		t.Errorf("scheduler run error not reported or not masked: %v", runs)
	}
	health := answers["get_health"]
	instances := health["instances"].([]any)
	if len(instances) != 2 || instances[0].(map[string]any)["label"] != "process-1" {
		t.Errorf("instances %v", instances)
	}
	alerts := answers["get_overview"]["alerts"].([]any)
	silent := false
	for _, a := range alerts {
		if a.(map[string]any)["code"] == "instance_silent" {
			silent = true
		}
	}
	if !silent {
		t.Error("the overview does not report the silent process")
	}
	nodes := answers["list_nodes"]
	if total, _ := nodes["total"].(float64); int(total) != len(e.world.Nodes) {
		t.Errorf("list_nodes total %v, want %d", nodes["total"], len(e.world.Nodes))
	}
	counts := nodes["counts_in_page"].(map[string]any)["by_status"].(map[string]any)
	sum := 0.0
	for _, v := range counts {
		sum += v.(float64)
	}
	if int(sum) != len(e.world.Nodes) {
		t.Errorf("counts by status sum to %v", sum)
	}
	audit := answers["list_audit"]["entries"].([]any)
	if len(audit) == 0 {
		t.Fatal("list_audit is empty")
	}
	keys := audit[0].(map[string]any)["detail_keys"].([]any)
	if len(keys) != 2 || keys[0] != "reason" || keys[1] != "reporter" {
		t.Errorf("detail_keys %v", keys)
	}
}

// TestToolErrors: problems of the admin API come back as tool errors the
// assistant can read, not as protocol errors.
func TestToolErrors(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"get_node", map[string]any{"id": uuid.NewString()}, "not found"},
		{"get_node", map[string]any{}, "id is required"},
		{"get_incident", map[string]any{"id": "INC-0000-NOPE"}, "not found"},
		{"list_nodes", map[string]any{"status": []string{"sleeping"}}, "status"},
		{"list_audit", map[string]any{"from": "yesterday"}, "from"},
		{"list_targets", map[string]any{"pending": true, "status": []string{"active"}}, "pending"},
		{"get_overview", map[string]any{"verbose": true}, "unknown field"},
	}
	for _, c := range cases {
		r, _ := e.call(auth.RoleAnalyst, c.tool, c.args)
		if !r.IsError || !strings.Contains(strings.ToLower(r.Content[0].Text), c.want) {
			t.Errorf("%s %v: isError %v %q, want an error about %q", c.tool, c.args, r.IsError, r.Content[0].Text, c.want)
		}
	}
	// Without ClickHouse the pipeline is reported as missing, not invented.
	out, _ := e.mustCall(auth.RoleAnalyst, "get_pipeline", nil)
	if out["pipeline"] != nil || out["pipeline_error"] == nil || out["queues_error"] == nil {
		t.Errorf("get_pipeline without ClickHouse and bus: %v", out)
	}
}

func ptr[T any](v T) *T { return &v }
