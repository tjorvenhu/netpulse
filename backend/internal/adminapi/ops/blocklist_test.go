package ops

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

func TestBlockEntryMatches(t *testing.T) {
	asn := func(n int64) *int64 { return &n }
	for _, tc := range []struct {
		kind, value, host string
		asn               *int64
		want              bool
	}{
		{"cidr", "203.0.113.0/24", "203.0.113.77", nil, true},
		{"cidr", "203.0.113.0/24", "203.0.114.1", nil, false},
		{"cidr", "203.0.113.0/24", "host.example.org", nil, false},
		{"cidr", "2001:db8::/32", "2001:db8:1::5", nil, true},
		{"cidr", "198.51.100.7", "198.51.100.7", nil, true},
		{"hostname", "www.example.org", "WWW.example.org", nil, true},
		{"hostname", "example.org", "www.example.org", nil, false},
		{"domain_suffix", "example.org", "www.example.org", nil, true},
		{"domain_suffix", ".example.org", "example.org", nil, true},
		{"domain_suffix", "example.org", "badexample.org", nil, false},
		{"domain_suffix", "example.org", "example.org.evil.net", nil, false},
		{"domain_suffix", "", "example.org", nil, false},
		{"asn", "64500", "192.0.2.1", asn(64500), true},
		{"asn", "AS64500", "192.0.2.1", asn(64500), true},
		{"asn", "64500", "192.0.2.1", asn(64501), false},
		{"asn", "64500", "192.0.2.1", nil, false},
		{"other", "example.org", "example.org", nil, false},
	} {
		if got := (blockEntry{Kind: tc.kind, Value: tc.value}).matches(tc.host, tc.asn); got != tc.want {
			t.Errorf("%s %q against %q: %v, want %v", tc.kind, tc.value, tc.host, got, tc.want)
		}
	}
	for _, tc := range []struct{ kind, value, want string }{
		{"cidr", "203.0.113.77/24", "203.0.113.0/24"}, {"cidr", "198.51.100.7", "198.51.100.7/32"}, {"cidr", "2001:DB8::1", "2001:db8::1/128"},
		{"cidr", "0.0.0.0/0", ""}, {"cidr", "10.0.0.0/7", ""}, {"cidr", "2001::/8", ""}, {"cidr", "example.org", ""},
		{"hostname", "WWW.Example.org.", "www.example.org"}, {"hostname", "192.0.2.1", ""}, {"hostname", "org", ""},
		{"domain_suffix", "*.Example.org", "example.org"}, {"domain_suffix", ".example.org", "example.org"}, {"domain_suffix", "com", ""},
		{"asn", "AS64500", "64500"}, {"asn", "0", ""}, {"asn", "4294967296", ""}, {"asn", "sixty", ""},
	} {
		got, msg := normalizeBlockValue(tc.kind, tc.value)
		if got != tc.want || (msg == "") != (tc.want != "") {
			t.Errorf("normalize %s %q: %q (%s), want %q", tc.kind, tc.value, got, msg, tc.want)
		}
	}
}

func TestBlocklist(t *testing.T) {
	e := newEnv(t, withWorld())
	op := e.signIn(auth.RoleOperator)
	cf := e.world.Target("cloudflare-dns").ID
	assigned := e.ids(`SELECT DISTINCT node_id FROM measurement_assignments WHERE target_id = $1 AND active`, cf)
	// A revoked node cannot fetch a plan: it is the one that is not bumped.
	revoked := e.world.Node("BR-RIO-RES-001").ID
	e.exec(`UPDATE nodes SET status = 'revoked' WHERE id = $1`, revoked)
	reachable := e.ids(`SELECT id FROM nodes WHERE status <> 'revoked'`)
	job := core.NewID()
	e.exec(`INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, not_after) VALUES ($1, $2, $3, 'dns', now() + interval '10 minutes')`,
		job, e.world.Nodes[0].ID, cf)

	for _, bad := range []map[string]any{
		{"kind": "country", "value": "DE", "reason": "nope"},
		{"kind": "cidr", "value": "0.0.0.0/0", "reason": "everything"},
		{"kind": "domain_suffix", "value": "com", "reason": "everything"},
		{"kind": "hostname", "value": "192.0.2.1", "reason": "an address"},
		{"kind": "asn", "value": "abc", "reason": "not a number"},
		{"kind": "cidr", "value": "192.0.2.0/24"},
		{"kind": "cidr", "value": "192.0.2.0/24", "reason": "expired", "expires_at": e.now.Add(-time.Minute)},
		{"kind": "cidr", "value": "192.0.2.0/24", "reason": "origin", "origin": "system"},
	} {
		op.mutate(400, "POST", "/blocklist", bad)
	}

	versions := e.planVersions()
	d := data(op.mutate(201, "POST", "/blocklist", map[string]any{"kind": "cidr", "value": "1.1.1.1", "reason": "Abuse report 4711", "origin": "abuse_report"}))
	entry := d["id"].(string)
	effect := d["effect"].(map[string]any)
	if d["value"] != "1.1.1.1/32" || d["in_force"] != true || d["created_by"] != op.id.String() || effect["targets_disabled"] != float64(1) ||
		effect["assignments_deactivated"] != float64(21) || effect["jobs_cancelled"] != float64(1) || effect["nodes_bumped"] != float64(23) {
		t.Fatalf("blocklist entry: %v", d)
	}
	for id := range assigned {
		if !reachable[id] {
			t.Fatal("fixture: an assigned node is revoked")
		}
	}
	versions = e.bumped("block", versions, reachable)
	if e.count(`SELECT count(*) FROM measurement_assignments WHERE target_id = $1 AND active`, cf) != 0 ||
		e.count(`SELECT count(*) FROM measurement_assignments WHERE active`) != 4*21 {
		t.Fatal("assignments of the blocked target are still active, or others were stopped")
	}
	if e.text(`SELECT status FROM targets WHERE id = $1`, cf) != "disabled" || e.text(`SELECT status FROM measurement_jobs WHERE id = $1`, job) != "cancelled" {
		t.Fatal("blocked target is not disabled or its job is not cancelled")
	}
	if e.count(`SELECT count(*) FROM target_reviews WHERE target_id = $1 AND action = 'disabled' AND changes->>'blocklist_id' = $2`, cf, entry) != 1 ||
		e.count(`SELECT count(*) FROM audit_logs WHERE action = 'blocklist.create' AND entity_id = $1 AND details->'effect'->>'targets_disabled' = '1'`, entry) != 1 {
		t.Fatal("block left no review row or no audit row with the effect")
	}
	op.mutate(409, "POST", "/blocklist", map[string]any{"kind": "cidr", "value": "1.1.1.1/32", "reason": "again"})
	// The target cannot come back while the entry is in force.
	op.mutate(409, "POST", "/targets/"+cf.String()+"/review", map[string]any{"action": "approve"})

	// An opt-out for a domain: both AWS targets.
	d = data(op.mutate(201, "POST", "/blocklist", map[string]any{"kind": "domain_suffix", "value": "*.AmazonAWS.com", "reason": "Operator opted out",
		"origin": "opt_out", "requested_by": "noc@example.com"}))
	if d["value"] != "amazonaws.com" || d["effect"].(map[string]any)["targets_disabled"] != float64(2) || d["effect"].(map[string]any)["assignments_deactivated"] != float64(42) {
		t.Fatalf("opt-out entry: %v", d)
	}
	if e.count(`SELECT count(*) FROM targets WHERE status = 'opted_out' AND host LIKE '%.amazonaws.com'`) != 2 {
		t.Fatal("opted-out targets")
	}
	versions = e.bumped("opt-out", versions, reachable)
	// A network, and one host name that leaves its sibling alone.
	op.mutate(201, "POST", "/blocklist", map[string]any{"kind": "asn", "value": "AS15169", "reason": "Network asked"})
	op.mutate(201, "POST", "/blocklist", map[string]any{"kind": "hostname", "value": "www.example.org", "reason": "Single host"})
	versions = e.planVersions()
	if e.text(`SELECT status FROM targets WHERE slug = 'google-dns'`) != "disabled" || e.text(`SELECT status FROM targets WHERE slug = 'example-service'`) != "disabled" ||
		e.text(`SELECT status FROM targets WHERE slug = 'quad9-dns'`) != "approved" {
		t.Fatal("asn or hostname entry matched the wrong targets")
	}

	// Changing the reason does not touch the plans, a new expiry does.
	d = data(op.mutate(200, "PATCH", "/blocklist/"+entry, map[string]any{"reason": "Abuse report 4711, confirmed"}))
	if d["reason"] != "Abuse report 4711, confirmed" || d["effect"].(map[string]any)["nodes_bumped"] != float64(0) {
		t.Fatalf("patched entry: %v", d)
	}
	for id, v := range e.planVersions() {
		if v != versions[id] {
			t.Fatal("a new reason bumped a plan version")
		}
	}
	op.mutate(400, "PATCH", "/blocklist/"+entry, map[string]any{"kind": "hostname"})
	op.mutate(400, "PATCH", "/blocklist/"+entry, map[string]any{"value": "1.1.1.0/24"})
	op.mutate(400, "PATCH", "/blocklist/"+entry, map[string]any{"expires_at": e.now.Add(-time.Hour)})
	d = data(op.mutate(200, "PATCH", "/blocklist/"+entry, map[string]any{"expires_at": e.now.Add(48 * time.Hour), "value": "1.1.1.1/32"}))
	if d["expires_at"] == nil || d["in_force"] != true {
		t.Fatalf("entry with expiry: %v", d)
	}
	versions = e.bumped("new expiry", versions, reachable)
	op.mutate(404, "PATCH", "/blocklist/"+uuid.NewString(), map[string]any{"reason": "nothing"})

	// List.
	e.exec(`UPDATE target_blocklist SET expires_at = now() - interval '1 day' WHERE kind = 'asn'`)
	for query, want := range map[string]int{"": 5, "kind=cidr": 1, "origin=opt_out": 2, "in_force=true": 4, "in_force=false": 1, "q=amazon": 1, "q=4711": 1} {
		if got := len(list(op.must(200, "GET", "/blocklist?"+query, nil))); got != want {
			t.Errorf("blocklist %q: %d entries, want %d", query, got, want)
		}
	}
	seen := map[string]bool{}
	cursor := ""
	for {
		page := op.must(200, "GET", "/blocklist?limit=2&cursor="+cursor, nil)
		for _, row := range list(page) {
			seen[row.(map[string]any)["id"].(string)] = true
		}
		if cursor = nextCursor(page); cursor == "" {
			break
		}
	}
	if len(seen) != 5 {
		t.Fatalf("paged blocklist: %d entries", len(seen))
	}

	// Removing the entry reaches every plan. The target stays off.
	op.mutate(204, "DELETE", "/blocklist/"+entry, nil)
	e.bumped("unblock", versions, reachable)
	if e.text(`SELECT status FROM targets WHERE id = $1`, cf) != "disabled" {
		t.Fatal("a removed entry switched its target on again")
	}
	op.mutate(404, "DELETE", "/blocklist/"+entry, nil)
	op.mutate(200, "POST", "/targets/"+cf.String()+"/review", map[string]any{"action": "approve"})
}

type fakeDiscovery struct {
	run uuid.UUID
	got string
}

func (f *fakeDiscovery) Sync(context.Context, uuid.UUID) (uuid.UUID, error) {
	return uuid.Nil, errors.New("a source has no UUID")
}

func (f *fakeDiscovery) SyncSource(_ context.Context, id string) (uuid.UUID, error) {
	f.got = id
	return f.run, nil
}

type uuidOnlyDiscovery struct{}

func (uuidOnlyDiscovery) Sync(context.Context, uuid.UUID) (uuid.UUID, error) { return uuid.Nil, nil }

func seedSources(e *env) {
	e.exec(`INSERT INTO external_sources (id, name, kind, url, license, attribution, enabled, health, config) VALUES
		('dbip', 'DB-IP Lite', 'geoip', 'https://db-ip.com', 'CC BY 4.0', 'IP Geolocation by DB-IP', false, 'disabled', '{}'),
		('peeringdb', 'PeeringDB', 'registry', 'https://www.peeringdb.com', 'PeeringDB AUP', 'PeeringDB', true, 'degraded', '{"page_size": 500}')`)
	e.exec(`INSERT INTO source_sync_runs (id, source_id, started_at, finished_at, status, items_seen, items_created, items_updated, error) VALUES
		($1, 'peeringdb', $3, $3, 'success', 1200, 12, 40, ''), ($2, 'peeringdb', $4, $4, 'failed', 0, 0, 0, 'upstream timeout')`,
		core.NewID(), core.NewID(), e.now.Add(-26*time.Hour), e.now.Add(-time.Hour))
}

func TestDiscovery(t *testing.T) {
	e := newEnv(t)
	seedSources(e)
	op := e.signIn(auth.RoleOperator)
	sources := list(op.must(200, "GET", "/discovery/sources", nil))
	if len(sources) != 2 {
		t.Fatalf("sources: %v", sources)
	}
	dbip, pdb := sources[0].(map[string]any), sources[1].(map[string]any)
	if dbip["id"] != "dbip" || dbip["last_run"] != nil || dbip["enabled"] != false || dbip["last_sync_at"] != nil {
		t.Fatalf("source without runs: %v", dbip)
	}
	run := pdb["last_run"].(map[string]any)
	if pdb["license"] != "PeeringDB AUP" || pdb["config"].(map[string]any)["page_size"] != float64(500) || run["status"] != "failed" || run["error"] != "upstream timeout" {
		t.Fatalf("source with runs: %v", pdb)
	}
	for query, want := range map[string]int{"": 2, "status=success": 1, "source=dbip": 0, "source=peeringdb&status=failed,partial": 1} {
		if got := len(list(op.must(200, "GET", "/discovery/runs?"+query, nil))); got != want {
			t.Errorf("runs %q: %d, want %d", query, got, want)
		}
	}
	page := op.must(200, "GET", "/discovery/runs?limit=1", nil)
	older := list(op.must(200, "GET", "/discovery/runs?limit=1&cursor="+nextCursor(page), nil))
	if list(page)[0].(map[string]any)["status"] != "failed" || len(older) != 1 || older[0].(map[string]any)["status"] != "success" {
		t.Fatalf("run pages: %v then %v", list(page), older)
	}
	op.must(400, "GET", "/discovery/runs?status=done", nil)

	out := op.mutate(503, "POST", "/discovery/sources/peeringdb/sync", nil)
	if out["code"] != "unavailable" || !strings.Contains(out["detail"].(string), "Discovery") {
		t.Fatalf("sync without connectors: %v", out)
	}

	// Connectors that only take a UUID cannot be told which source to sync.
	e = newEnv(t, withDeps(func(d *core.Deps) { d.Discovery = uuidOnlyDiscovery{} }))
	seedSources(e)
	op = e.signIn(auth.RoleOperator)
	if out := op.mutate(503, "POST", "/discovery/sources/peeringdb/sync", nil); !strings.Contains(out["detail"].(string), "SyncSource") {
		t.Fatalf("sync with a UUID-only connector: %v", out)
	}

	fake := &fakeDiscovery{run: core.NewID()}
	e = newEnv(t, withDeps(func(d *core.Deps) { d.Discovery = fake }))
	seedSources(e)
	op = e.signIn(auth.RoleOperator)
	d := data(op.mutate(200, "POST", "/discovery/sources/peeringdb/sync", nil))
	if d["run_id"] != fake.run.String() || d["source_id"] != "peeringdb" || fake.got != "peeringdb" {
		t.Fatalf("sync: %v (asked for %q)", d, fake.got)
	}
	if e.audits("discovery.sync", "peeringdb") != 1 {
		t.Fatal("sync left no audit row")
	}
	op.mutate(404, "POST", "/discovery/sources/ripestat/sync", nil)
	op.mutate(404, "POST", "/discovery/sources/Not%20A%20Source/sync", nil)
	op.mutate(409, "POST", "/discovery/sources/dbip/sync", nil)
}
