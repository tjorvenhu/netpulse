package ops

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// mutate is must for a mutating request: a successful one writes exactly one
// audit row, a refused one writes none.
func (c *client) mutate(want int, method, path string, body any) map[string]any {
	c.e.t.Helper()
	before := c.e.auditTotal()
	out := c.must(want, method, path, body)
	delta := 0
	if want < 300 {
		delta = 1
	}
	if got := c.e.auditTotal() - before; got != delta {
		c.e.t.Fatalf("%s %s (%d): %d audit rows, want %d", method, path, want, got, delta)
	}
	return out
}

func with(base map[string]any, kv ...any) map[string]any {
	out := make(map[string]any, len(base)+len(kv)/2)
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func TestTargetValidation(t *testing.T) {
	e := newEnv(t)
	op := e.signIn(auth.RoleOperator)
	e.exec(`INSERT INTO target_blocklist (id, kind, value) VALUES ($1, 'domain_suffix', 'optout.example'), ($2, 'cidr', '203.0.113.0/24'), ($3, 'asn', '64500')`,
		core.NewID(), core.NewID(), core.NewID())
	base := map[string]any{"name": "Example CDN edge", "category": "cdn", "host": "edge.example.com", "protocols": []string{"http", "tls"}, "ports": []int{443}}
	for _, tc := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"port outside the allowed list", with(base, "ports", []int{443, 22}), "ports"},
		{"port of another protocol", with(base, "ports", []int{443, 123}), "ports"},
		{"protocol without a port", with(base, "ports", []int{}), "ports"},
		{"port number", with(base, "ports", []int{443, 70000}), "ports"},
		{"blocklisted suffix", with(base, "host", "www.optout.example"), "host"},
		{"blocklisted suffix itself", with(base, "host", "optout.example"), "host"},
		{"blocklisted prefix", with(base, "host", "203.0.113.9"), "host"},
		{"blocklisted network", with(base, "asn", 64500), "host"},
		{"private address", with(base, "host", "10.1.2.3"), "host"},
		{"loopback", with(base, "host", "127.0.0.1"), "host"},
		{"url instead of host", with(base, "host", "https://edge.example.com/"), "host"},
		{"single label", with(base, "host", "intranet"), "host"},
		{"local name", with(base, "host", "printer.local"), "host"},
		{"address family", with(base, "host", "192.0.2.10", "ip_version", 6), "ip_version"},
		{"unknown protocol", with(base, "protocols", []string{"http", "gopher"}), "protocols"},
		{"no protocol", with(base, "protocols", []string{}, "ports", []int{}), "protocols"},
		{"throughput on another category", with(base, "protocols", []string{"http", "throughput"}), "protocols"},
		{"throughput on an anchor", with(base, "category", "anchor", "is_anchor", true, "approval_basis", "own_infrastructure", "protocols", []string{"throughput"}), "protocols"},
		{"throughput endpoint not an anchor", with(base, "category", "throughput", "protocols", []string{"throughput"}), "is_anchor,ports"},
		{"throughput endpoint by address", with(base, "category", "throughput", "is_anchor", true, "approval_basis", "own_infrastructure",
			"host", "192.0.2.10", "protocols", []string{"throughput"}), "host"},
		{"throughput endpoint without the protocol", with(base, "category", "throughput", "is_anchor", true, "approval_basis", "own_infrastructure",
			"protocols", []string{"tls"}), "protocols"},
		{"throughput endpoint without port 443", with(base, "category", "throughput", "is_anchor", true, "approval_basis", "own_infrastructure",
			"protocols", []string{"throughput"}, "ports", []int{8443}), "ports"},
		{"anchor without basis", with(base, "is_anchor", true), "is_anchor"},
		{"category", with(base, "category", "website"), "category"},
		{"config for a foreign protocol", with(base, "measurement_config", map[string]any{"dns": map[string]any{"interval_sec": 120}}), "measurement_config"},
		{"config interval", with(base, "measurement_config", map[string]any{"http": map[string]any{"interval_sec": 5}}), "measurement_config"},
		{"config params", with(base, "measurement_config", map[string]any{"http": map[string]any{"params": map[string]any{"method": "POST"}}}), "measurement_config"},
		{"config unknown param", with(base, "measurement_config", map[string]any{"http": map[string]any{"params": map[string]any{"body": "x"}}}), "measurement_config"},
		{"budget", with(base, "max_requests_per_min", 0, "max_nodes", 5000), "max_requests_per_min,max_nodes"},
		{"min above max", with(base, "max_nodes", 5, "min_nodes", 6), "min_nodes"},
		{"priority", with(base, "priority", 101), "priority"},
		{"position", with(base, "latitude", 50.1), "latitude"},
		{"country", with(base, "country", "Germany"), "country"},
		{"provider", with(base, "provider_id", uuid.NewString()), "provider_id"},
		{"tags", with(base, "tags", []string{"Has Space"}), "tags"},
		{"wrong type", with(base, "ports", "443"), "ports"},
	} {
		status, out, raw := op.do("POST", "/targets", tc.body)
		if status != 400 || out["code"] != "validation" {
			t.Errorf("%s: status %d: %s", tc.name, status, raw)
			continue
		}
		if got := problemFields(out); got != tc.field {
			t.Errorf("%s: fields %q, want %q: %s", tc.name, got, tc.field, raw)
		}
	}
	if n := e.count(`SELECT count(*) FROM targets`); n != 0 {
		t.Fatalf("%d targets were created by invalid requests", n)
	}
	if n := e.auditTotal(); n != 0 {
		t.Fatalf("%d audit rows for refused requests", n)
	}
}

func TestTargets(t *testing.T) {
	e := newEnv(t, withWorld())
	op := e.signIn(auth.RoleOperator)
	base := map[string]any{"name": "Example CDN edge", "category": "cdn", "host": "Edge.Example.COM.", "protocols": []string{"http", "tls", "http"}, "ports": []int{443},
		"measurement_config": map[string]any{"http": map[string]any{"interval_sec": 600, "params": map[string]any{"path": "/health", "method": "HEAD"}}}}

	// The fixture blocklist holds the suffix optout.example.
	out := op.mutate(400, "POST", "/targets", with(base, "host", "www.optout.example"))
	if problemFields(out) != "host" {
		t.Fatalf("blocklisted host: %v", out)
	}
	out = op.mutate(400, "POST", "/targets", with(base, "ports", []int{443, 25}))
	if problemFields(out) != "ports" {
		t.Fatalf("port outside the allowed list: %v", out)
	}

	d := data(op.mutate(201, "POST", "/targets", base))
	id := d["id"].(string)
	if d["status"] != "pending_review" || d["slug"] != "example-cdn-edge" || d["host"] != "edge.example.com" || d["enabled"] != true ||
		len(d["protocols"].([]any)) != 2 || d["max_nodes"] != float64(50) || d["approval_basis"] != "" {
		t.Fatalf("created target: %v", d)
	}
	if live := d["live"].(map[string]any); live["nodes_assigned"] != float64(0) || live["success_rate_1h"] != nil || live["median_latency_ms"] != nil {
		t.Fatalf("live of a new target: %v", live)
	}
	if e.audits("target.create", id) != 1 || e.count(`SELECT count(*) FROM target_reviews WHERE target_id = $1 AND action = 'submitted' AND reviewer_id = $2`, id, op.id) != 1 {
		t.Fatal("create left no audit row or no review row")
	}
	op.mutate(409, "POST", "/targets", base)

	// Review.
	op.mutate(400, "POST", "/targets/"+id+"/review", map[string]any{"action": "approve"})
	op.mutate(400, "POST", "/targets/"+id+"/review", map[string]any{"action": "bless"})
	op.mutate(400, "POST", "/targets/"+id+"/review", map[string]any{"action": "reject"})
	d = data(op.mutate(200, "POST", "/targets/"+id+"/review", map[string]any{"action": "approve", "note": "Public CDN, documented.", "approval_basis": "public_service"}))
	if d["status"] != "approved" || d["approval_basis"] != "public_service" {
		t.Fatalf("approved target: %v", d)
	}
	if e.count(`SELECT count(*) FROM target_reviews WHERE target_id = $1 AND action = 'approved' AND note = 'Public CDN, documented.'`, id) != 1 || e.audits("target.approve", id) != 1 {
		t.Fatal("approval left no review row or no audit row")
	}
	op.mutate(409, "POST", "/targets/"+id+"/review", map[string]any{"action": "approve"})
	op.mutate(409, "POST", "/targets/"+id+"/review", map[string]any{"action": "reject", "note": "too late"})
	op.mutate(404, "POST", "/targets/"+uuid.NewString()+"/review", map[string]any{"action": "approve"})

	// Edit, disable and approve bump exactly the nodes that measure the target.
	cf := e.world.Target("cloudflare-dns").ID.String()
	assigned := e.ids(`SELECT DISTINCT node_id FROM measurement_assignments WHERE target_id = $1 AND active`, cf)
	if len(assigned) != 21 || len(e.planVersions()) != 24 {
		t.Fatalf("fixture: %d assigned nodes of %d", len(assigned), len(e.planVersions()))
	}
	versions := e.planVersions()
	d = data(op.mutate(200, "PATCH", "/targets/"+cf, map[string]any{"priority": 70, "max_nodes": 40, "tags": []string{"Resolver", "fixture"}}))
	if d["priority"] != float64(70) || d["max_nodes"] != float64(40) || d["host"] != "1.1.1.1" || d["status"] != "approved" || len(d["tags"].([]any)) != 2 {
		t.Fatalf("edited target: %v", d)
	}
	versions = e.bumped("edit", versions, assigned)
	if e.count(`SELECT count(*) FROM target_reviews WHERE target_id = $1 AND action = 'edited' AND changes->'priority'->>'to' = '70'`, cf) != 1 {
		t.Fatal("edit left no review row with the change")
	}
	// Nothing changes: no audit row, no bump.
	n := e.auditTotal()
	op.must(200, "PATCH", "/targets/"+cf, map[string]any{"priority": 70})
	if e.auditTotal() != n {
		t.Fatal("an edit without a change wrote an audit row")
	}
	for id, v := range e.planVersions() {
		if v != versions[id] {
			t.Fatal("an edit without a change bumped a plan version")
		}
	}
	op.mutate(200, "PATCH", "/targets/"+cf, map[string]any{"enabled": false})
	versions = e.bumped("switch off", versions, assigned)
	op.mutate(200, "PATCH", "/targets/"+cf, map[string]any{"enabled": true})
	versions = e.bumped("switch on", versions, assigned)
	d = data(op.mutate(200, "POST", "/targets/"+cf+"/review", map[string]any{"action": "disable", "note": "Operator maintenance"}))
	if d["status"] != "disabled" {
		t.Fatalf("disabled target: %v", d)
	}
	versions = e.bumped("disable", versions, assigned)
	d = data(op.mutate(200, "POST", "/targets/"+cf+"/review", map[string]any{"action": "approve"}))
	if d["status"] != "approved" {
		t.Fatalf("approved again: %v", d)
	}
	versions = e.bumped("approve", versions, assigned)

	// A new host sends an approved target back to review. A blocklisted one is refused.
	op.mutate(400, "PATCH", "/targets/"+cf, map[string]any{"host": "dns.optout.example"})
	d = data(op.mutate(200, "PATCH", "/targets/"+cf, map[string]any{"host": "1.0.0.1"}))
	if d["status"] != "pending_review" || d["host"] != "1.0.0.1" {
		t.Fatalf("target with a new host: %v", d)
	}
	versions = e.bumped("new host", versions, assigned)
	op.mutate(200, "POST", "/targets/"+cf+"/review", map[string]any{"action": "approve"})
	versions = e.bumped("approve the new host", versions, assigned)

	// Opt-out is final here.
	quad9 := e.world.Target("quad9-dns").ID.String()
	op.mutate(200, "POST", "/targets/"+quad9+"/review", map[string]any{"action": "opt_out", "note": "Operator asked by mail"})
	versions = e.bumped("opt out", versions, assigned)
	op.mutate(409, "POST", "/targets/"+quad9+"/review", map[string]any{"action": "approve"})

	// History: reviews and audit entries, newest first, paged.
	var actions []string
	cursor := ""
	for {
		page := op.must(200, "GET", "/targets/"+cf+"/history?limit=5&cursor="+cursor, nil)
		for _, row := range list(page) {
			h := row.(map[string]any)
			actions = append(actions, h["source"].(string)+":"+h["action"].(string))
			if h["source"] == "audit" && h["actor"].(map[string]any)["label"] != op.email {
				t.Fatalf("history actor: %v", h)
			}
		}
		if cursor = nextCursor(page); cursor == "" {
			break
		}
	}
	joined := strings.Join(actions, " ")
	for _, want := range []string{"review:submitted", "review:edited", "audit:target.update", "review:disabled", "audit:target.disable", "review:approved", "audit:target.approve"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("history lacks %s: %s", want, joined)
		}
	}
	if len(actions) != e.count(`SELECT (SELECT count(*) FROM target_reviews WHERE target_id = $1) + (SELECT count(*) FROM audit_logs WHERE entity_type = 'target' AND entity_id = $2)`, cf, cf) {
		t.Fatalf("history has %d entries: %s", len(actions), joined)
	}
	if actions[len(actions)-1] != "review:submitted" {
		t.Fatalf("history is not newest first: %s", joined)
	}
	op.must(404, "GET", "/targets/"+uuid.NewString()+"/history", nil)

	// Review queue.
	pending := list(op.must(200, "GET", "/targets/pending", nil))
	if len(pending) != 1 || pending[0].(map[string]any)["slug"] != "pending-target" {
		t.Fatalf("review queue: %v", pending)
	}

	// Nodes of a target.
	seen := map[string]bool{}
	cursor = ""
	for {
		page := op.must(200, "GET", "/targets/"+cf+"/nodes?limit=8&cursor="+cursor, nil)
		for _, row := range list(page) {
			n := row.(map[string]any)
			nodeID := n["node"].(map[string]any)["id"].(string)
			if seen[nodeID] || !assigned[uuid.MustParse(nodeID)] || n["measurement_type"] != "dns" || n["plan"].(map[string]any)["name"] != "Public resolvers" {
				t.Fatalf("target node: %v", n)
			}
			seen[nodeID] = true
		}
		if cursor = nextCursor(page); cursor == "" {
			break
		}
	}
	if len(seen) != 21 {
		t.Fatalf("%d nodes of the target, want 21", len(seen))
	}

	// Delete.
	op.mutate(204, "DELETE", "/targets/"+id, nil)
	op.must(404, "GET", "/targets/"+id, nil)
	op.mutate(404, "DELETE", "/targets/"+id, nil)
	google := e.world.Target("google-dns").ID.String()
	op.mutate(204, "DELETE", "/targets/"+google, nil)
	e.bumped("delete", versions, assigned)
	if e.count(`SELECT count(*) FROM measurement_assignments WHERE target_id = $1`, google) != 0 {
		t.Fatal("assignments of a deleted target remain")
	}
}

func TestTargetList(t *testing.T) {
	e := newEnv(t, withWorld())
	analyst := e.signIn(auth.RoleAnalyst)

	// Every target once, across pages, in every order.
	for _, sort := range []string{"", "name", "-name", "-created_at", "priority", "-updated_at", "host", "slug"} {
		seen := map[string]bool{}
		cursor := ""
		for pages := 0; ; pages++ {
			page := analyst.must(200, "GET", "/targets?limit=4&sort="+sort+"&cursor="+cursor, nil)
			if pages == 0 && page["page"].(map[string]any)["total"] != float64(9) {
				t.Fatalf("sort %q: total %v", sort, page["page"])
			}
			for _, row := range list(page) {
				slug := row.(map[string]any)["slug"].(string)
				if seen[slug] {
					t.Fatalf("sort %q: %s twice", sort, slug)
				}
				seen[slug] = true
			}
			if cursor = nextCursor(page); cursor == "" {
				break
			}
		}
		if len(seen) != 9 {
			t.Fatalf("sort %q: %d targets", sort, len(seen))
		}
	}
	first := list(analyst.must(200, "GET", "/targets?sort=-name&limit=1", nil))[0].(map[string]any)
	if first["slug"] != "pending-target" { // "Submitted Resolver"
		t.Fatalf("sort -name starts with %v", first["name"])
	}
	page := analyst.must(200, "GET", "/targets?limit=2&sort=name", nil)
	analyst.must(400, "GET", "/targets?limit=2&sort=-name&cursor="+nextCursor(page), nil)
	analyst.must(400, "GET", "/targets?cursor=bm9wZQ", nil)
	analyst.must(400, "GET", "/targets?sort=password", nil)
	analyst.must(400, "GET", "/targets?status=gone", nil)
	analyst.must(400, "GET", "/targets?limit=500", nil)

	for query, want := range map[string]int{
		"category=dns_resolver": 4, "category=dns_resolver,dns_root&status=approved": 4, "status=pending_review": 1, "q=quad": 1, "q=EXAMPLE.org": 2,
		"protocol=tls": 3, "country=us": 3, "enabled=false": 1, "asn=AS16509": 2, "tag=fixture": 9, "tag=none": 0, "scope=global": 4, "anchor=true": 0,
		"q=100%25": 0,
	} {
		if got := len(list(analyst.must(200, "GET", "/targets?"+query, nil))); got != want {
			t.Errorf("filter %s: %d targets, want %d", query, got, want)
		}
	}
	provider := e.text(`SELECT id::text FROM providers WHERE slug = 'aws'`)
	if got := len(list(analyst.must(200, "GET", "/targets?provider="+provider, nil))); got != 2 {
		t.Fatalf("filter provider: %d", got)
	}

	// Live figures: planned load from the assignments, results from ClickHouse.
	cf := data(analyst.must(200, "GET", "/targets/"+e.world.Target("cloudflare-dns").ID.String(), nil))
	live := cf["live"].(map[string]any)
	if live["nodes_assigned"] != float64(21) || live["requests_per_min"] != 4.2 {
		t.Fatalf("live: %v", live)
	}
	rate, ok := live["success_rate_1h"].(float64)
	if !ok || rate <= 0.5 || rate > 1 || live["median_latency_ms"] == nil {
		t.Fatalf("live results: %v", live)
	}
	if cf["provider"].(map[string]any)["name"] != "Cloudflare" || cf["source"] != nil || cf["entity"] != nil || cf["country"] != nil {
		t.Fatalf("references: %v", cf)
	}
	// A target nobody measures has no results: null, not zero.
	idle := data(analyst.must(200, "GET", "/targets/"+e.world.Target("example-service").ID.String(), nil))["live"].(map[string]any)
	if idle["nodes_assigned"] != float64(0) || idle["success_rate_1h"] != nil || idle["median_latency_ms"] != nil {
		t.Fatalf("live of an idle target: %v", idle)
	}
	analyst.must(404, "GET", "/targets/not-a-uuid", nil)
}

func TestTargetMerge(t *testing.T) {
	e := newEnv(t, withWorld())
	op := e.signIn(auth.RoleOperator)
	source, survivor := e.world.Target("aws-us-east-1").ID, e.world.Target("example-service").ID
	assigned := e.ids(`SELECT DISTINCT node_id FROM measurement_assignments WHERE target_id = $1 AND active`, source)
	e.exec(`INSERT INTO measurement_campaigns (id, name, measurement_type, target_ids, ends_at) VALUES ($1, 'c', 'http', $2, now() + interval '1 hour')`,
		core.NewID(), []uuid.UUID{source, survivor})
	e.exec(`UPDATE measurement_plans SET target_selector = jsonb_build_object('target_ids', jsonb_build_array($1::text)) WHERE id = $2`, source.String(), e.world.Plans[1])
	versions := e.planVersions()

	op.mutate(400, "POST", "/targets/merge", map[string]any{"source_id": source, "target_id": source})
	op.mutate(400, "POST", "/targets/merge", map[string]any{"source_id": source, "target_id": uuid.NewString()})
	op.mutate(400, "POST", "/targets/merge", map[string]any{"source_id": "x", "target_id": survivor})
	d := data(op.mutate(200, "POST", "/targets/merge", map[string]any{"source_id": source, "target_id": survivor}))
	if d["id"] != survivor.String() || d["live"].(map[string]any)["nodes_assigned"] != float64(21) {
		t.Fatalf("surviving target: %v", d)
	}
	versions = e.bumped("merge", versions, assigned)
	if e.count(`SELECT count(*) FROM measurement_assignments WHERE target_id = $1 AND active`, survivor) != 21 ||
		e.count(`SELECT count(*) FROM measurement_assignments WHERE target_id = $1`, source) != 0 {
		t.Fatal("assignments were not moved")
	}
	if e.count(`SELECT count(*) FROM targets WHERE id = $1 AND merged_into = $2 AND status = 'disabled' AND NOT enabled`, source, survivor) != 1 {
		t.Fatal("source is not marked as merged")
	}
	if e.count(`SELECT count(*) FROM measurement_campaigns WHERE target_ids = ARRAY[$1::uuid]`, survivor) != 1 ||
		e.count(`SELECT count(*) FROM measurement_plans WHERE target_selector->'target_ids' = jsonb_build_array($1::text)`, survivor.String()) != 1 {
		t.Fatal("references were not moved")
	}
	if e.count(`SELECT count(*) FROM target_reviews WHERE action = 'merged' AND target_id = ANY($1)`, []uuid.UUID{source, survivor}) != 2 || e.audits("target.merge", survivor.String()) != 1 {
		t.Fatal("merge left no review rows or no audit row")
	}
	op.mutate(409, "POST", "/targets/merge", map[string]any{"source_id": source, "target_id": e.world.Target("aws-eu-central-1").ID})
	op.mutate(409, "POST", "/targets/"+source.String()+"/review", map[string]any{"action": "approve"})

	// Both targets are measured by the same nodes with the same plan: nothing
	// can move, the source's assignments stop.
	google, cf := e.world.Target("google-dns").ID, e.world.Target("cloudflare-dns").ID
	op.mutate(200, "POST", "/targets/merge", map[string]any{"source_id": google, "target_id": cf})
	e.bumped("merge of duplicates", versions, assigned)
	if e.count(`SELECT count(*) FROM measurement_assignments WHERE target_id = $1 AND active`, google) != 0 ||
		e.count(`SELECT count(*) FROM measurement_assignments WHERE target_id = $1 AND active`, cf) != 21 {
		t.Fatal("assignments of duplicates")
	}
}

type fakeValidator struct {
	res core.TargetValidation
	got uuid.UUID
}

func (f *fakeValidator) Validate(_ context.Context, id uuid.UUID) (core.TargetValidation, error) {
	f.got = id
	return f.res, nil
}

func TestTargetValidate(t *testing.T) {
	body := map[string]any{"name": "NTP pool", "category": "ntp", "host": "pool.ntp.example.org", "protocols": []string{"ntp"}, "ports": []int{123}}
	e := newEnv(t)
	op := e.signIn(auth.RoleOperator)
	id := data(op.mutate(201, "POST", "/targets", body))["id"].(string)
	out := op.mutate(503, "POST", "/targets/"+id+"/validate", nil)
	if out["code"] != "unavailable" || !strings.Contains(out["detail"].(string), "Validator") {
		t.Fatalf("without validator: %v", out)
	}

	fake := &fakeValidator{res: core.TargetValidation{Status: "failing", Detail: "no address", CheckedAt: contract.T(e.now)}}
	e = newEnv(t, withDeps(func(d *core.Deps) { d.Validator = fake }))
	op = e.signIn(auth.RoleOperator)
	id = data(op.mutate(201, "POST", "/targets", body))["id"].(string)
	d := data(op.mutate(200, "POST", "/targets/"+id+"/validate", nil))
	if d["status"] != "failing" || d["detail"] != "no address" || fake.got.String() != id {
		t.Fatalf("validation: %v (asked for %s)", d, fake.got)
	}
	if e.count(`SELECT count(*) FROM target_reviews WHERE target_id = $1 AND action = 'validated'`, id) != 1 {
		t.Fatal("validation left no review row")
	}
	op.mutate(404, "POST", "/targets/"+uuid.NewString()+"/validate", nil)
}

func TestProvidersAndEntities(t *testing.T) {
	e := newEnv(t)
	op := e.signIn(auth.RoleOperator)
	for _, bad := range []map[string]any{
		{"name": ""},
		{"name": "X", "kind": "bank"},
		{"name": "Example", "website": "ftp://example.org"},
		{"name": "Example", "status_api_url": "https://status.example.org/api"},
		{"name": "Example", "country": "DEU"},
		{"name": "Example", "slug": "Has Space"},
	} {
		op.mutate(400, "POST", "/providers", bad)
	}
	p := data(op.mutate(201, "POST", "/providers", map[string]any{"name": "Example Cloud", "kind": "cloud", "website": "https://cloud.example.org", "country": "de",
		"status_api_url": "https://status.example.org/api/v2", "status_api_kind": "statuspage_io"}))
	id := p["id"].(string)
	if p["slug"] != "example-cloud" || p["country"] != "DE" || p["source"] != "admin" || p["targets"] != float64(0) {
		t.Fatalf("provider: %v", p)
	}
	op.mutate(409, "POST", "/providers", map[string]any{"name": "Example Cloud"})
	op.mutate(201, "POST", "/providers", map[string]any{"name": "Another DNS", "kind": "dns"})
	p = data(op.mutate(200, "PATCH", "/providers/"+id, map[string]any{"name": "Example Cloud Inc.", "country": nil}))
	if p["name"] != "Example Cloud Inc." || p["country"] != nil || p["slug"] != "example-cloud" || p["kind"] != "cloud" {
		t.Fatalf("patched provider: %v", p)
	}
	if e.count(`SELECT count(*) FROM audit_logs WHERE action = 'provider.update' AND details->'name'->>'to' = 'Example Cloud Inc.' AND details ? 'country' AND NOT details ? 'kind'`) != 1 {
		t.Fatal("audit row of the change does not hold the diff")
	}
	op.mutate(409, "PATCH", "/providers/"+id, map[string]any{"slug": "another-dns"})
	op.mutate(404, "PATCH", "/providers/"+uuid.NewString(), map[string]any{"name": "x"})
	if got := list(op.must(200, "GET", "/providers?kind=cloud", nil)); len(got) != 1 {
		t.Fatalf("provider filter: %v", got)
	}
	page := op.must(200, "GET", "/providers?limit=1", nil)
	second := list(op.must(200, "GET", "/providers?limit=1&cursor="+nextCursor(page), nil))
	if list(page)[0].(map[string]any)["slug"] != "another-dns" || len(second) != 1 || second[0].(map[string]any)["slug"] != "example-cloud" {
		t.Fatalf("provider pages: %v then %v", list(page), second)
	}

	// A provider with targets stays.
	target := data(op.mutate(201, "POST", "/targets", map[string]any{"name": "Example Cloud API", "category": "cloud", "host": "api.cloud.example.org",
		"protocols": []string{"http"}, "ports": []int{443}, "provider_id": id}))
	if target["provider"].(map[string]any)["name"] != "Example Cloud Inc." {
		t.Fatalf("target provider: %v", target)
	}
	if data(op.must(200, "GET", "/providers/"+id, nil))["targets"] != float64(1) {
		t.Fatal("provider does not count its target")
	}
	op.mutate(409, "DELETE", "/providers/"+id, nil)
	op.mutate(200, "PATCH", "/targets/"+target["id"].(string), map[string]any{"provider_id": nil})
	op.mutate(204, "DELETE", "/providers/"+id, nil)
	op.must(404, "GET", "/providers/"+id, nil)

	// Entities.
	e.exec(`INSERT INTO infrastructure_entities (id, kind, slug, name, country, asn, external_ids, tags) VALUES
		($1, 'ixp', 'de-cix-frankfurt', 'DE-CIX Frankfurt', 'DE', 6695, '{"peeringdb_ix": 31}', '{ixp}'),
		($2, 'ixp', 'ams-ix', 'AMS-IX', 'NL', 1200, '{}', '{}'),
		($3, 'datacenter', 'fra1', 'Example FRA1', 'DE', NULL, '{}', '{}')`, core.NewID(), core.NewID(), core.NewID())
	for query, want := range map[string]int{"": 3, "kind=ixp": 2, "kind=ixp&country=de": 1, "q=fra": 2, "active=false": 0} {
		if got := len(list(op.must(200, "GET", "/entities?"+query, nil))); got != want {
			t.Errorf("entities %q: %d, want %d", query, got, want)
		}
	}
	op.must(400, "GET", "/entities?kind=castle", nil)
	page = op.must(200, "GET", "/entities?limit=2", nil)
	rest := list(op.must(200, "GET", "/entities?limit=2&cursor="+nextCursor(page), nil))
	first := list(page)[0].(map[string]any)
	if first["name"] != "AMS-IX" || len(rest) != 1 || rest[0].(map[string]any)["name"] != "Example FRA1" {
		t.Fatalf("entity pages: %v then %v", list(page), rest)
	}
	if ix := list(page)[1].(map[string]any); ix["external_ids"].(map[string]any)["peeringdb_ix"] != float64(31) || ix["provider"] != nil || ix["targets"] != float64(0) {
		t.Fatalf("entity: %v", ix)
	}
}
