package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/catalog"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type testEnv struct {
	t    *testing.T
	s    *Service
	pool *pgxpool.Pool

	mu      sync.Mutex
	now     time.Time
	changes []string
}

func (e *testEnv) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Every reading is a little later, so review rows have an order.
	e.now = e.now.Add(time.Second)
	return e.now
}

func newEnv(t *testing.T, resolver HostResolver) *testEnv {
	t.Helper()
	e := &testEnv{t: t, pool: testdb.Postgres(t), now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	e.s = New(Deps{Pool: e.pool, Now: e.clock, Resolver: resolver, OnPlanChange: func(reason string) {
		e.mu.Lock()
		e.changes = append(e.changes, reason)
		e.mu.Unlock()
	}})
	return e
}

func (e *testEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatalf("exec: %v\n%s", err, sql)
	}
}

func (e *testEnv) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("count: %v\n%s", err, sql)
	}
	return n
}

func (e *testEnv) text(sql string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		e.t.Fatalf("text: %v\n%s", err, sql)
	}
	return s
}

// nodes inserts n nodes and returns their IDs.
func (e *testEnv) nodes(n int) []string {
	e.t.Helper()
	ids := make([]string, n)
	for i := range ids {
		ids[i] = newID()
		e.exec(`INSERT INTO nodes (id, name, public_id, status, plan_version) VALUES ($1::uuid, $2, $3, 'online', 'v0')`,
			ids[i], fmt.Sprintf("XX-TST-DC-%03d", i+1), fmt.Sprintf("pub-%03d", i+1))
	}
	return ids
}

func (e *testEnv) planVersions() map[string]string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `SELECT id::text, plan_version FROM nodes`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			e.t.Fatal(err)
		}
		out[id] = v
	}
	return out
}

// plan inserts a measurement plan and returns its ID.
func (e *testEnv) plan() string {
	e.t.Helper()
	id := newID()
	e.exec(`INSERT INTO measurement_plans (id, name, status, measurement_type, bucket) VALUES ($1::uuid, 'Test plan', 'active', 'ping', 'global_reference')`, id)
	return id
}

func (e *testEnv) assign(nodeID, targetID, planID string) {
	e.t.Helper()
	e.exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, interval_sec, timeout_ms, bucket)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'ping', 60, 5000, 'global_reference')`, newID(), nodeID, targetID, planID)
}

func (e *testEnv) active(targetID string) int {
	return e.count(`SELECT count(*) FROM measurement_assignments WHERE target_id = $1::uuid AND active`, targetID)
}

func input(slug, host string, ipVersion int) TargetInput {
	in := validInput()
	in.Slug, in.Name, in.Host, in.IPVersion = slug, "Target "+slug, host, ipVersion
	return in
}

// approved creates a target and approves it.
func (e *testEnv) approved(slug, host string, ipVersion int) Target {
	e.t.Helper()
	ctx := context.Background()
	t, err := e.s.CreateTarget(ctx, input(slug, host, ipVersion), OriginAdmin, Actor{})
	if err != nil {
		e.t.Fatalf("create %s: %v", slug, err)
	}
	t, err = e.s.Approve(ctx, t.ID, Actor{}, "", "")
	if err != nil {
		e.t.Fatalf("approve %s: %v", slug, err)
	}
	return t
}

func hasCode(err error, field, code string) bool {
	var ve *ValidationError
	if !errors.As(err, &ve) {
		return false
	}
	for _, f := range ve.Fields {
		if f.Field == field && f.Code == code {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Catalog
// ---------------------------------------------------------------------------

func TestEmbeddedCatalogLoadIsIdempotent(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	cat, err := catalog.Embedded()
	if err != nil {
		t.Fatal(err)
	}

	first, err := e.s.LoadEmbeddedCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.Providers.Created != len(cat.Providers) || first.Entities.Created != len(cat.Entities) ||
		first.Targets.Created != len(cat.Targets) || first.Plans.Created != len(cat.Plans) {
		t.Fatalf("first load did not create everything: %+v (catalog: %d providers, %d entities, %d targets, %d plans)",
			first, len(cat.Providers), len(cat.Entities), len(cat.Targets), len(cat.Plans))
	}
	if len(first.Notes) != 0 {
		t.Errorf("first load has notes: %v", first.Notes)
	}
	t.Logf("catalog: %d providers, %d entities, %d targets, %d plans, %d documented exclusions",
		len(cat.Providers), len(cat.Entities), len(cat.Targets), len(cat.Plans), len(cat.Excluded))

	if n := e.count(`SELECT count(*) FROM targets WHERE status <> 'approved' OR NOT enabled OR approval_basis NOT IN ('public_service','operator_documented')
	     OR approval_note = '' OR source_url = '' OR source_id <> $1 OR source_ref NOT LIKE 'sha256:%'`, CatalogSourceID); n != 0 {
		t.Errorf("%d catalog targets are not approved with a documented basis and source", n)
	}
	if n := e.count(`SELECT count(*) FROM targets t WHERE NOT EXISTS (SELECT 1 FROM target_reviews r WHERE r.target_id = t.id AND r.action = 'approved')`); n != 0 {
		t.Errorf("%d catalog targets have no approval in their history", n)
	}
	if n := e.count(`SELECT count(*) FROM measurement_plans WHERE NOT built_in`); n != 0 {
		t.Errorf("%d plans are not marked built_in", n)
	}
	if n := e.count(`SELECT count(*) FROM targets WHERE is_anchor OR 'throughput' = ANY(protocols)`); n != 0 {
		t.Errorf("%d catalog targets are anchors or allow throughput", n)
	}
	if n := e.count(`SELECT count(*) FROM infrastructure_entities e WHERE e.kind IN ('cloud_region') AND e.parent_id IS NULL`); n != 0 {
		t.Errorf("%d cloud regions have no parent entity", n)
	}

	snapshot := func() string {
		return fmt.Sprintf("%d/%d/%d/%d/%d/%s/%s",
			e.count(`SELECT count(*) FROM providers`), e.count(`SELECT count(*) FROM infrastructure_entities`),
			e.count(`SELECT count(*) FROM targets`), e.count(`SELECT count(*) FROM measurement_plans`),
			e.count(`SELECT count(*) FROM target_reviews`),
			e.text(`SELECT coalesce(max(updated_at)::text, '') FROM targets`),
			e.text(`SELECT coalesce(max(updated_at)::text, '') || '/' || sum(config_version)::text FROM measurement_plans`))
	}
	before := snapshot()
	e.changes = nil

	second, err := e.s.LoadEmbeddedCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]LoadCounts{"providers": second.Providers, "entities": second.Entities, "targets": second.Targets, "plans": second.Plans} {
		if c.Created+c.Updated+c.Skipped+c.Removed+c.FieldsKept != 0 {
			t.Errorf("second load changed %s: %+v", name, c)
		}
	}
	if second.Targets.Unchanged != len(cat.Targets) || second.Plans.Unchanged != len(cat.Plans) {
		t.Errorf("second load: %+v", second)
	}
	if after := snapshot(); after != before {
		t.Errorf("second load wrote to the database:\n before %s\n after  %s", before, after)
	}
	if len(e.changes) != 0 {
		t.Errorf("second load triggered the scheduler: %v", e.changes)
	}
}

const catalogV1 = `
defaults:
  category: dns_resolver
  scope: global
  anycast: true
  protocols: [dns]
  ports: [53]
  priority: 50
  max_requests_per_min: 20
  max_nodes: 20
  min_nodes: 3
  approval_basis: public_service
  tags: [resolver]
providers:
  - {slug: quad9, name: Quad9, kind: dns, website: "https://www.quad9.net"}
entities:
  - {kind: dns_resolver, slug: quad9, name: Quad9 resolver, provider: quad9}
targets:
  - slug: quad9-v4
    name: Quad9 (IPv4)
    provider: quad9
    entity: dns_resolver/quad9
    host: 9.9.9.9
    ip_version: 4
    approval_note: The operator publishes this resolver for public use.
    source_url: https://www.quad9.net/service/service-addresses-and-features
  - slug: quad9-secondary-v4
    name: Quad9 secondary (IPv4)
    provider: quad9
    entity: dns_resolver/quad9
    host: 149.112.112.112
    ip_version: 4
    approval_note: The operator publishes this resolver for public use.
    source_url: https://www.quad9.net/service/service-addresses-and-features
  - slug: quad9-v6
    name: Quad9 (IPv6)
    provider: quad9
    entity: dns_resolver/quad9
    host: 2620:fe::fe
    ip_version: 6
    approval_note: The operator publishes this resolver for public use.
    source_url: https://www.quad9.net/service/service-addresses-and-features
plans:
  - slug: dns-udp
    name: DNS over UDP
    measurement_type: dns
    params: {qname: example.com}
    interval_sec: 120
    timeout_ms: 5000
    priority: 50
    bucket: global_reference
    target_selector: {categories: [dns_resolver]}
    nodes_per_target: 5
`

func parseCatalog(t *testing.T, content string) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Parse(fstest.MapFS{"cat/a.yaml": {Data: []byte(content)}}, "cat")
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func TestCatalogLoadRespectsManualEdits(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	if _, err := e.s.LoadCatalog(ctx, parseCatalog(t, catalogV1)); err != nil {
		t.Fatal(err)
	}
	primary, err := e.s.GetTargetBySlug(ctx, "quad9-v4")
	if err != nil {
		t.Fatal(err)
	}
	if primary.Status != StatusApproved || primary.Provider == nil || primary.Provider.Name != "Quad9" || primary.Entity == nil || primary.Entity.Kind != "dns_resolver" {
		t.Fatalf("catalog target not linked or not approved: %+v", primary)
	}

	// The administrator lowers the budget and renames the first target,
	// disables the second and pauses the plan.
	edit := primary.TargetInput
	edit.MaxRequestsPerMin, edit.Name = 5, "Quad9 primary"
	if _, err := e.s.UpdateTarget(ctx, primary.ID, edit, Actor{}, "Operator asked for less."); err != nil {
		t.Fatal(err)
	}
	secondary, _ := e.s.GetTargetBySlug(ctx, "quad9-secondary-v4")
	if _, err := e.s.Disable(ctx, secondary.ID, Actor{}, "Not needed."); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE measurement_plans SET status = 'paused', nodes_per_target = 9`)
	provider, _ := e.s.ListProviders(ctx, ProviderFilter{})
	renamed := provider.Items[0].ProviderInput
	renamed.Name = "Quad9 Foundation"
	if _, err := e.s.UpdateProvider(ctx, provider.Items[0].ID, renamed); err != nil {
		t.Fatal(err)
	}

	// The next catalog version raises the budget and the priority of every
	// target, changes the plan interval and the provider website, and no
	// longer contains the IPv6 target.
	v2 := catalogV1
	for _, r := range [][2]string{
		{"max_requests_per_min: 20", "max_requests_per_min: 40"},
		{"priority: 50\n  max_requests", "priority: 70\n  max_requests"},
		{"interval_sec: 120", "interval_sec: 300"},
		{"nodes_per_target: 5", "nodes_per_target: 6"},
		{"https://www.quad9.net\"", "https://quad9.net\""},
	} {
		if !strings.Contains(v2, r[0]) {
			t.Fatalf("catalog fixture has no %q", r[0])
		}
		v2 = strings.ReplaceAll(v2, r[0], r[1])
	}
	cut := strings.Index(v2, "  - slug: quad9-v6")
	end := strings.Index(v2, "plans:")
	v2 = v2[:cut] + v2[end:]
	ipv6, _ := e.s.GetTargetBySlug(ctx, "quad9-v6")
	nodes := e.nodes(2)
	plan := e.text(`SELECT id::text FROM measurement_plans`)
	e.assign(nodes[0], ipv6.ID, plan)

	report, err := e.s.LoadCatalog(ctx, parseCatalog(t, v2))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("report: %+v", report)

	primary, _ = e.s.GetTarget(ctx, primary.ID)
	if primary.MaxRequestsPerMin != 5 || primary.Name != "Quad9 primary" {
		t.Errorf("manual edits were overwritten: budget %d, name %q", primary.MaxRequestsPerMin, primary.Name)
	}
	if primary.Priority != 70 {
		t.Errorf("an untouched field was not updated: priority %d, want 70", primary.Priority)
	}
	if primary.Status != StatusApproved {
		t.Errorf("status changed to %s", primary.Status)
	}
	secondary, _ = e.s.GetTarget(ctx, secondary.ID)
	if secondary.Status != StatusDisabled || secondary.Enabled {
		t.Errorf("a disabled target was enabled again: %s", secondary.Status)
	}
	if secondary.MaxRequestsPerMin != 40 || secondary.Priority != 70 {
		t.Errorf("the disabled target did not get the catalog update: %d %d", secondary.MaxRequestsPerMin, secondary.Priority)
	}
	if report.Targets.Updated != 2 || report.Targets.FieldsKept != 1 || report.Targets.Removed != 1 {
		t.Errorf("target counts: %+v", report.Targets)
	}

	ipv6, _ = e.s.GetTarget(ctx, ipv6.ID)
	if ipv6.Status != StatusDisabled || e.active(ipv6.ID) != 0 {
		t.Errorf("a target that left the catalog must be disabled and unassigned: %s, %d active", ipv6.Status, e.active(ipv6.ID))
	}
	versions := e.planVersions()
	if versions[nodes[0]] == "v0" || versions[nodes[1]] != "v0" {
		t.Errorf("plan versions after the removal: %v", versions)
	}

	var status string
	var interval, perTarget int
	if err := e.pool.QueryRow(ctx, `SELECT status, interval_sec, nodes_per_target FROM measurement_plans`).Scan(&status, &interval, &perTarget); err != nil {
		t.Fatal(err)
	}
	if status != "paused" || perTarget != 9 || interval != 300 {
		t.Errorf("plan: status %s nodes_per_target %d interval %d, want paused 9 300", status, perTarget, interval)
	}
	if report.Plans.Updated != 1 || report.Plans.FieldsKept != 1 {
		t.Errorf("plan counts: %+v", report.Plans)
	}
	p, _ := e.s.GetProvider(ctx, provider.Items[0].ID)
	if p.Name != "Quad9 Foundation" || p.Website != "https://quad9.net" {
		t.Errorf("provider: %q %q", p.Name, p.Website)
	}

	// The same version again changes nothing, and the manual values stay.
	again, err := e.s.LoadCatalog(ctx, parseCatalog(t, v2))
	if err != nil {
		t.Fatal(err)
	}
	if c := again.Targets; c.Updated+c.Created+c.Removed != 0 || again.Plans.Updated != 0 {
		t.Errorf("third load changed something: %+v", again)
	}

	// The review history shows the edit with its difference.
	reviews, err := e.s.ListReviews(ctx, primary.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, r := range reviews {
		actions = append(actions, r.Action)
	}
	if !slices.Equal(actions, []string{"edited", "edited", "approved"}) {
		t.Errorf("review actions %v", actions)
	}
	var diff map[string]struct{ From, To json.RawMessage }
	if err := json.Unmarshal(reviews[1].Changes, &diff); err != nil {
		t.Fatal(err)
	}
	if string(diff["max_requests_per_min"].From) != "20" || string(diff["max_requests_per_min"].To) != "5" || len(diff) != 2 {
		t.Errorf("diff of the manual edit: %s", reviews[1].Changes)
	}
}

func TestCatalogLoadSkipsBlockedAndConflictingTargets(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	if _, err := e.s.AddBlocklistEntry(ctx, BlocklistInput{Kind: "cidr", Value: "149.112.112.0/24", Reason: "Operator opted out."}, Actor{}); err != nil {
		t.Fatal(err)
	}
	manual := input("my-quad9", "2620:fe::fe", 6)
	if _, err := e.s.CreateTarget(ctx, manual, OriginAdmin, Actor{}); err != nil {
		t.Fatal(err)
	}
	report, err := e.s.LoadCatalog(ctx, parseCatalog(t, catalogV1))
	if err != nil {
		t.Fatal(err)
	}
	if report.Targets.Created != 1 || report.Targets.Skipped != 2 || len(report.Notes) != 2 {
		t.Fatalf("report: %+v", report)
	}
	if n := e.count(`SELECT count(*) FROM targets WHERE slug IN ('quad9-secondary-v4', 'quad9-v6')`); n != 0 {
		t.Errorf("%d skipped targets were written", n)
	}
	if got := e.text(`SELECT status FROM targets WHERE slug = 'my-quad9'`); got != StatusPendingReview {
		t.Errorf("the manual target was changed: %s", got)
	}
	if _, err := e.s.LoadCatalog(ctx, parseCatalog(t, strings.Replace(catalogV1, "priority: 50\n  max_requests", "priority: 0\n  max_requests", 1))); err == nil {
		t.Error("a catalog that fails the check must not be loaded")
	}
}

// ---------------------------------------------------------------------------
// Blocklist
// ---------------------------------------------------------------------------

func TestBlocklistRemovesAssignmentsAtOnce(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	blocked := e.approved("blocked-a", "probe.blocked-operator.org", 0)
	blockedToo := e.approved("blocked-b", "a.b.blocked-operator.org", 0)
	other := e.approved("other", "probe.other-operator.org", 0)
	pending, err := e.s.CreateTarget(ctx, input("blocked-pending", "new.blocked-operator.org", 0), OriginDiscovery, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	nodes := e.nodes(4)
	e.exec(`UPDATE nodes SET status = 'retired' WHERE id = $1::uuid`, nodes[3])
	plan := e.plan()
	e.assign(nodes[0], blocked.ID, plan)
	e.assign(nodes[1], blocked.ID, plan)
	e.assign(nodes[1], blockedToo.ID, plan)
	e.assign(nodes[0], other.ID, plan)
	e.assign(nodes[2], other.ID, plan)
	jobID := newID()
	e.exec(`INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, not_after) VALUES ($1::uuid, $2::uuid, $3::uuid, 'traceroute', now() + interval '1 hour')`,
		jobID, nodes[2], blockedToo.ID)
	e.changes = nil

	result, err := e.s.AddBlocklistEntry(ctx, BlocklistInput{Kind: "domain_suffix", Value: "*.Blocked-Operator.org.", Reason: "Operator asked not to be measured.", RequestedBy: "noc@blocked-operator.org", Origin: "opt_out"}, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Entry.Value != "blocked-operator.org" || result.Entry.Origin != "opt_out" {
		t.Errorf("entry: %+v", result.Entry)
	}
	wantTargets := []string{blocked.ID, blockedToo.ID, pending.ID}
	slices.Sort(wantTargets)
	gotTargets := slices.Clone(result.DisabledTargets)
	slices.Sort(gotTargets)
	if !slices.Equal(gotTargets, wantTargets) {
		t.Errorf("disabled targets %v, want %v", gotTargets, wantTargets)
	}
	wantNodes := []string{nodes[0], nodes[1], nodes[2]}
	slices.Sort(wantNodes)
	if !slices.Equal(result.NodesWithRemovedWork, wantNodes) {
		t.Errorf("nodes with removed work %v, want %v", result.NodesWithRemovedWork, wantNodes)
	}

	// The call has returned: nothing is planned against the operator any more.
	if e.active(blocked.ID)+e.active(blockedToo.ID) != 0 {
		t.Error("assignments of blocked targets are still active")
	}
	if e.active(other.ID) != 2 {
		t.Errorf("assignments of another target were touched: %d active", e.active(other.ID))
	}
	if got := e.text(`SELECT status FROM measurement_jobs WHERE id = $1::uuid`, jobID); got != "cancelled" {
		t.Errorf("open job is %s, want cancelled", got)
	}
	for _, id := range []string{blocked.ID, blockedToo.ID} {
		got, _ := e.s.GetTarget(ctx, id)
		if got.Status != StatusDisabled || got.Enabled || got.Measurable() {
			t.Errorf("blocked target: status %s enabled %v", got.Status, got.Enabled)
		}
		reviews, _ := e.s.ListReviews(ctx, id, 1)
		if len(reviews) != 1 || reviews[0].Action != ActionDisabled || !strings.Contains(reviews[0].Note, "domain_suffix blocked-operator.org") {
			t.Errorf("review of the blocked target: %+v", reviews)
		}
	}
	if got, _ := e.s.GetTarget(ctx, pending.ID); got.Status != StatusPendingReview || got.Enabled {
		t.Errorf("pending target: status %s enabled %v, want pending_review and not enabled", got.Status, got.Enabled)
	}
	if got, _ := e.s.GetTarget(ctx, other.ID); !got.Measurable() {
		t.Error("an unrelated target was disabled")
	}

	// Every node that can still get a plan has a new plan version, because
	// the blocklist is part of every plan. The retired node has not.
	versions := e.planVersions()
	seen := map[string]bool{}
	for i, id := range nodes[:3] {
		if versions[id] == "v0" || seen[versions[id]] {
			t.Errorf("node %d: plan version %q not fresh", i, versions[id])
		}
		seen[versions[id]] = true
	}
	if versions[nodes[3]] != "v0" || result.PlanVersionsBumped != 3 {
		t.Errorf("retired node bumped or wrong count: %q, %d", versions[nodes[3]], result.PlanVersionsBumped)
	}
	if !slices.Equal(e.changes, []string{ChangeTarget}) {
		t.Errorf("scheduler notifications: %v", e.changes)
	}

	// Nothing under the suffix can be created, approved or enabled.
	if _, err := e.s.CreateTarget(ctx, input("sneaky", "x.blocked-operator.org", 0), OriginAdmin, Actor{}); !hasCode(err, "host", "blocklisted") {
		t.Errorf("create under a blocked suffix: %v", err)
	}
	if _, err := e.s.Enable(ctx, blocked.ID, Actor{Admin: true}, ""); !hasCode(err, "host", "blocklisted") {
		t.Errorf("enable a blocked target: %v", err)
	}
	if _, err := e.s.Approve(ctx, pending.ID, Actor{Admin: true}, "public_service", "Public endpoint of the operator."); !hasCode(err, "host", "blocklisted") {
		t.Errorf("approve a blocked target: %v", err)
	}
	edit := other.TargetInput
	edit.Host = "moved.blocked-operator.org"
	if _, err := e.s.UpdateTarget(ctx, other.ID, edit, Actor{Admin: true}, ""); !hasCode(err, "host", "blocklisted") {
		t.Errorf("move a target under a blocked suffix: %v", err)
	}

	// Adding the entry again is not an error and changes no target.
	reviewsBefore := e.count(`SELECT count(*) FROM target_reviews`)
	if _, err := e.s.AddBlocklistEntry(ctx, BlocklistInput{Kind: "domain_suffix", Value: "blocked-operator.org", Reason: "Second request."}, Actor{}); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM target_blocklist`) != 1 || e.count(`SELECT count(*) FROM target_reviews`) != reviewsBefore {
		t.Error("adding an existing entry must update it without touching targets")
	}

	// Removing the entry does not bring the targets back by itself.
	if err := e.s.RemoveBlocklistEntry(ctx, result.Entry.ID, Actor{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.GetTarget(ctx, blocked.ID); got.Status != StatusDisabled {
		t.Errorf("target came back by itself: %s", got.Status)
	}
	if got, err := e.s.Enable(ctx, blocked.ID, Actor{}, "Operator agreed again."); err != nil || !got.Measurable() {
		t.Errorf("enable after the entry is gone: %v", err)
	}
	if err := e.s.RemoveBlocklistEntry(ctx, result.Entry.ID, Actor{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing twice: %v", err)
	}
}

func TestBlocklistKinds(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	literal := e.approved("literal", "9.9.9.9", 4)
	in := input("by-asn", "probe.asn-operator.org", 0)
	asn := int64(64500)
	in.ASN = &asn
	byASN, err := e.s.CreateTarget(ctx, in, OriginAdmin, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	exact := e.approved("exact", "one.exact-operator.org", 0)
	sibling := e.approved("sibling", "two.exact-operator.org", 0)

	cases := []struct {
		kind, value string
		want        []string
	}{
		{"cidr", "9.9.9.0/24", []string{literal.ID}},
		{"asn", "AS64500", []string{byASN.ID}},
		{"hostname", "one.exact-operator.org", []string{exact.ID}},
	}
	for _, tc := range cases {
		result, err := e.s.AddBlocklistEntry(ctx, BlocklistInput{Kind: tc.kind, Value: tc.value}, Actor{})
		if err != nil {
			t.Fatalf("%s %s: %v", tc.kind, tc.value, err)
		}
		if !slices.Equal(result.DisabledTargets, tc.want) {
			t.Errorf("%s %s: disabled %v, want %v", tc.kind, tc.value, result.DisabledTargets, tc.want)
		}
	}
	if got, _ := e.s.GetTarget(ctx, sibling.ID); !got.Measurable() {
		t.Error("a hostname entry must not cover a sibling host")
	}

	for _, bad := range []BlocklistInput{
		{Kind: "cidr", Value: "not an address"},
		{Kind: "domain_suffix", Value: "org"},
		{Kind: "hostname", Value: "9.9.9.9"},
		{Kind: "asn", Value: "0"},
		{Kind: "regex", Value: ".*"},
		{Kind: "hostname", Value: "x.example.org", Origin: "nobody"},
	} {
		if _, err := e.s.AddBlocklistEntry(ctx, bad, Actor{}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: want ErrInvalid, got %v", bad, err)
		}
	}

	// An entry with an expiry stops blocking when it has passed, and Prune
	// removes it.
	expires := e.clock().Add(time.Hour)
	if _, err := e.s.AddBlocklistEntry(ctx, BlocklistInput{Kind: "hostname", Value: "temp.example.org", ExpiresAt: &expires}, Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateTarget(ctx, input("temp", "temp.example.org", 0), OriginAdmin, Actor{}); !hasCode(err, "host", "blocklisted") {
		t.Errorf("create under a temporary entry: %v", err)
	}
	e.mu.Lock()
	e.now = e.now.Add(2 * time.Hour)
	e.mu.Unlock()
	if _, err := e.s.CreateTarget(ctx, input("temp", "temp.example.org", 0), OriginAdmin, Actor{}); err != nil {
		t.Errorf("create after the entry expired: %v", err)
	}
	if n, err := e.s.PruneBlocklist(ctx); err != nil || n != 1 {
		t.Errorf("prune: %d, %v", n, err)
	}
	list, err := e.s.ListBlocklist(ctx)
	if err != nil || len(list) != 3 {
		t.Errorf("list: %d entries, %v", len(list), err)
	}
	inForce, err := e.s.BlocklistFor(ctx)
	if err != nil || len(inForce) != 3 {
		t.Errorf("in force: %d entries, %v", len(inForce), err)
	}
}

// ---------------------------------------------------------------------------
// Workflow
// ---------------------------------------------------------------------------

func TestReviewWorkflow(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	nodes := e.nodes(2)
	plan := e.plan()
	reviewer, admin := Actor{}, Actor{Admin: true}

	in := input("workflow", "probe.workflow-operator.org", 0)
	in.ApprovalBasis, in.ApprovalNote = "", ""
	target, err := e.s.CreateTarget(ctx, in, OriginAdmin, reviewer)
	if err != nil {
		t.Fatal(err)
	}
	if target.Status != StatusPendingReview || target.Measurable() || target.ValidationStatus != "ok" {
		t.Fatalf("new target: %+v", target)
	}
	id := target.ID

	type step struct {
		name string
		do   func() (Target, error)
		// want is the status afterwards, or an error to match.
		want    string
		wantErr error
	}
	steps := []step{
		{"approve without a basis", func() (Target, error) { return e.s.Approve(ctx, id, reviewer, "", "") }, "", ErrInvalid},
		{"approve with the community basis", func() (Target, error) {
			return e.s.Approve(ctx, id, reviewer, "community_submitted", "Somebody suggested it.")
		}, "", ErrInvalid},
		{"disable while pending", func() (Target, error) { return e.s.Disable(ctx, id, reviewer, "") }, "", ErrTransition},
		{"enable while pending", func() (Target, error) { return e.s.Enable(ctx, id, reviewer, "") }, "", ErrTransition},
		{"approve", func() (Target, error) {
			return e.s.Approve(ctx, id, reviewer, "operator_documented", "The operator documents the endpoint for monitoring.")
		}, StatusApproved, nil},
		{"approve twice", func() (Target, error) { return e.s.Approve(ctx, id, reviewer, "", "") }, "", ErrTransition},
		{"reject an approved target", func() (Target, error) { return e.s.Reject(ctx, id, reviewer, "") }, "", ErrTransition},
		{"disable", func() (Target, error) { return e.s.Disable(ctx, id, reviewer, "Maintenance.") }, StatusDisabled, nil},
		{"disable twice", func() (Target, error) { return e.s.Disable(ctx, id, reviewer, "") }, "", ErrTransition},
		{"enable", func() (Target, error) { return e.s.Enable(ctx, id, reviewer, "") }, StatusApproved, nil},
		{"opt out", func() (Target, error) {
			return e.s.OptOut(ctx, id, reviewer, OptOutInput{Note: "Operator wrote to us.", RequestedBy: "noc@workflow-operator.org"})
		}, StatusOptedOut, nil},
		{"enable after opt-out", func() (Target, error) { return e.s.Enable(ctx, id, admin, "") }, "", ErrTransition},
		{"approve after opt-out", func() (Target, error) { return e.s.Approve(ctx, id, admin, "", "") }, "", ErrTransition},
		{"opt out twice", func() (Target, error) { return e.s.OptOut(ctx, id, reviewer, OptOutInput{}) }, "", ErrTransition},
		{"reopen an opt-out without being administrator", func() (Target, error) { return e.s.Reopen(ctx, id, reviewer, "") }, "", ErrForbidden},
		{"reopen an opt-out as administrator", func() (Target, error) { return e.s.Reopen(ctx, id, admin, "Operator agreed in writing.") }, StatusPendingReview, nil},
		{"reject", func() (Target, error) { return e.s.Reject(ctx, id, reviewer, "Not public after all.") }, StatusRejected, nil},
		{"approve a rejected target", func() (Target, error) { return e.s.Approve(ctx, id, reviewer, "", "") }, "", ErrTransition},
		{"reopen a rejected target", func() (Target, error) { return e.s.Reopen(ctx, id, reviewer, "") }, StatusPendingReview, nil},
		{"approve again", func() (Target, error) { return e.s.Approve(ctx, id, reviewer, "", "") }, StatusApproved, nil},
	}
	for _, st := range steps {
		got, err := st.do()
		if st.wantErr != nil {
			if !errors.Is(err, st.wantErr) {
				t.Fatalf("%s: want %v, got %v", st.name, st.wantErr, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if got.Status != st.want || got.Measurable() != (st.want == StatusApproved) {
			t.Fatalf("%s: status %s enabled %v", st.name, got.Status, got.Enabled)
		}
	}

	reviews, err := e.s.ListReviews(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for i := len(reviews) - 1; i >= 0; i-- {
		actions = append(actions, reviews[i].Action)
	}
	want := []string{"submitted", "approved", "disabled", "enabled", "opted_out", "submitted", "rejected", "submitted", "approved"}
	if !slices.Equal(actions, want) {
		t.Errorf("review history %v, want %v", actions, want)
	}
	var first map[string]struct{ From, To json.RawMessage }
	_ = json.Unmarshal(reviews[len(reviews)-2].Changes, &first)
	if string(first["status"].From) != `"pending_review"` || string(first["status"].To) != `"approved"` || string(first["approval_basis"].To) != `"operator_documented"` {
		t.Errorf("diff of the approval: %s", reviews[len(reviews)-2].Changes)
	}

	// Leaving the measurable state removes the assignments in the same call
	// and bumps exactly the nodes that had one.
	e.assign(nodes[0], id, plan)
	if _, err := e.s.Disable(ctx, id, reviewer, ""); err != nil {
		t.Fatal(err)
	}
	versions := e.planVersions()
	if e.active(id) != 0 || versions[nodes[0]] == "v0" || versions[nodes[1]] != "v0" {
		t.Errorf("after disable: %d active, versions %v", e.active(id), versions)
	}

	// An opt-out with Block puts the host on the blocklist.
	if _, err := e.s.Enable(ctx, id, reviewer, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.OptOut(ctx, id, reviewer, OptOutInput{Note: "Do not measure us.", RequestedBy: "noc@workflow-operator.org", Block: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.text(`SELECT kind || ' ' || value || ' ' || origin FROM target_blocklist`); got != "hostname probe.workflow-operator.org opt_out" {
		t.Errorf("blocklist entry of the opt-out: %s", got)
	}
	if got, _ := e.s.GetTarget(ctx, id); got.Status != StatusOptedOut {
		t.Errorf("status after the opt-out: %s", got.Status)
	}
	reviews, _ = e.s.ListReviews(ctx, id, 1)
	if reviews[0].Action != ActionOptedOut {
		t.Errorf("last review %s, want opted_out", reviews[0].Action)
	}
}

func TestOriginsAndEdits(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	community, err := e.s.CreateTarget(ctx, input("community", "probe.community-operator.org", 0), OriginCommunity, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if community.Status != StatusPendingReview || community.ApprovalBasis != "community_submitted" {
		t.Errorf("community target: %s %s", community.Status, community.ApprovalBasis)
	}
	if _, err := e.s.Approve(ctx, community.ID, Actor{}, "", ""); !hasCode(err, "approval_basis", "basis_required") {
		t.Errorf("a community suggestion must not be approved on its own basis: %v", err)
	}
	discovered, err := e.s.CreateTarget(ctx, input("discovered", "probe.discovered-operator.org", 0), OriginDiscovery, Actor{})
	if err != nil || discovered.Status != StatusPendingReview {
		t.Errorf("discovered target: %v %s", err, discovered.Status)
	}
	in := input("catalog-like", "probe.catalog-operator.org", 0)
	in.ApprovalBasis = ""
	if _, err := e.s.CreateTarget(ctx, in, OriginCatalog, Actor{}); !hasCode(err, "approval_basis", "basis_required") {
		t.Errorf("a catalog target without a basis: %v", err)
	}
	if _, err := e.s.CreateTarget(ctx, input("x", "probe.x-operator.org", 0), "import", Actor{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown origin: %v", err)
	}

	// Duplicates: same slug, same host and family.
	if _, err := e.s.CreateTarget(ctx, input("community", "probe.another-operator.org", 0), OriginAdmin, Actor{}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate slug: %v", err)
	}
	var conflict *ConflictError
	if _, err := e.s.CreateTarget(ctx, input("community-2", "PROBE.community-operator.org.", 0), OriginAdmin, Actor{}); !errors.As(err, &conflict) || conflict.What != "host" || conflict.ExistingID != community.ID {
		t.Errorf("duplicate host: %v", err)
	}
	if _, err := e.s.CreateTarget(ctx, input("community-v4", "probe.community-operator.org", 4), OriginAdmin, Actor{}); err != nil {
		t.Errorf("same host with another address family is a different target: %v", err)
	}
	if _, err := e.s.CreateTarget(ctx, input("private", "192.168.1.1", 4), OriginAdmin, Actor{Admin: true}); !hasCode(err, "host", "address_not_public") {
		t.Errorf("private address: %v", err)
	}

	// An edit of an approved target: a budget change keeps the approval, a
	// new host needs a new review unless an administrator made the edit.
	target := e.approved("edit-me", "probe.edit-operator.org", 0)
	edit := target.TargetInput
	edit.MaxRequestsPerMin = 10
	got, err := e.s.UpdateTarget(ctx, target.ID, edit, Actor{}, "Lower budget.")
	if err != nil || got.Status != StatusApproved || got.MaxRequestsPerMin != 10 {
		t.Fatalf("budget edit: %v %+v", err, got.Status)
	}
	reviewsBefore := e.count(`SELECT count(*) FROM target_reviews WHERE target_id = $1::uuid`, target.ID)
	if _, err := e.s.UpdateTarget(ctx, target.ID, edit, Actor{}, ""); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM target_reviews WHERE target_id = $1::uuid`, target.ID); n != reviewsBefore {
		t.Error("an edit without a difference must not write a review row")
	}
	edit.Host = "probe.community-operator.org"
	if _, err := e.s.UpdateTarget(ctx, target.ID, edit, Actor{}, ""); !errors.Is(err, ErrConflict) {
		t.Errorf("edit onto an existing host: %v", err)
	}
	edit.Host = "new.edit-operator.org"
	got, err = e.s.UpdateTarget(ctx, target.ID, edit, Actor{}, "Operator moved the endpoint.")
	if err != nil || got.Status != StatusPendingReview || got.Host != "new.edit-operator.org" {
		t.Fatalf("host edit by a reviewer: %v status %s", err, got.Status)
	}
	if _, err := e.s.Approve(ctx, target.ID, Actor{}, "", ""); err != nil {
		t.Fatal(err)
	}
	edit.Host = "newer.edit-operator.org"
	got, err = e.s.UpdateTarget(ctx, target.ID, edit, Actor{Admin: true}, "")
	if err != nil || got.Status != StatusApproved {
		t.Fatalf("host edit by an administrator: %v status %s", err, got.Status)
	}
	edit.Ports = []int{53, 22}
	if _, err := e.s.UpdateTarget(ctx, target.ID, edit, Actor{Admin: true}, ""); !hasCode(err, "ports", "port_not_allowed") {
		t.Errorf("edit with a forbidden port: %v", err)
	}
	edit.Ports = []int{53}
	if _, err := e.s.UpdateTarget(ctx, newID(), edit, Actor{}, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("edit of a missing target: %v", err)
	}
	if _, err := e.s.GetTarget(ctx, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get with a broken ID: %v", err)
	}
}

func TestMergeTargets(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	keep := e.approved("keep", "probe.merge-operator.org", 0)
	dup := e.approved("dup", "probe.merge-operator.org", 4)
	nodes := e.nodes(2)
	plan := e.plan()
	e.assign(nodes[0], dup.ID, plan)
	e.assign(nodes[1], keep.ID, plan)

	got, err := e.s.MergeTargets(ctx, dup.ID, keep.ID, Actor{}, "Same endpoint.")
	if err != nil || got.ID != keep.ID || !got.Measurable() {
		t.Fatalf("merge: %v", err)
	}
	merged, _ := e.s.GetTarget(ctx, dup.ID)
	if merged.MergedInto != keep.ID || merged.Enabled || merged.Measurable() || merged.Status != StatusDisabled {
		t.Errorf("duplicate after the merge: %+v", merged)
	}
	versions := e.planVersions()
	if e.active(dup.ID) != 0 || e.active(keep.ID) != 1 || versions[nodes[0]] == "v0" || versions[nodes[1]] != "v0" {
		t.Errorf("assignments after the merge: %d %d %v", e.active(dup.ID), e.active(keep.ID), versions)
	}
	page, _ := e.s.ListTargets(ctx, TargetFilter{})
	if len(page.Items) != 1 || page.Items[0].ID != keep.ID {
		t.Errorf("a merged target must leave the list: %d items", len(page.Items))
	}
	page, _ = e.s.ListTargets(ctx, TargetFilter{IncludeMerged: true})
	if len(page.Items) != 2 {
		t.Errorf("IncludeMerged: %d items", len(page.Items))
	}
	for id, wantNote := range map[string]string{dup.ID: "merged_into", keep.ID: "absorbed"} {
		reviews, _ := e.s.ListReviews(ctx, id, 1)
		if len(reviews) != 1 || reviews[0].Action != ActionMerged || !strings.Contains(string(reviews[0].Changes), wantNote) {
			t.Errorf("merge review: %+v", reviews)
		}
	}
	// The host is free again for a new target, the merged row cannot be changed.
	if _, err := e.s.CreateTarget(ctx, input("fresh", "probe.merge-operator.org", 4), OriginAdmin, Actor{}); err != nil {
		t.Errorf("host of a merged target: %v", err)
	}
	for name, err := range map[string]error{
		"merge twice":     second(e.s.MergeTargets(ctx, dup.ID, keep.ID, Actor{}, "")),
		"merge into dup":  second(e.s.MergeTargets(ctx, keep.ID, dup.ID, Actor{}, "")),
		"enable merged":   second(e.s.Enable(ctx, dup.ID, Actor{}, "")),
		"edit merged":     second(e.s.UpdateTarget(ctx, dup.ID, dup.TargetInput, Actor{}, "")),
		"merge into self": second(e.s.MergeTargets(ctx, keep.ID, keep.ID, Actor{}, "")),
		"merge missing":   second(e.s.MergeTargets(ctx, newID(), keep.ID, Actor{}, "")),
	} {
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func second[T any](_ T, err error) error { return err }

// ---------------------------------------------------------------------------
// Lists
// ---------------------------------------------------------------------------

func TestListTargets(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	de := "DE"
	for i := 0; i < 7; i++ {
		in := input(fmt.Sprintf("resolver-%d", i), fmt.Sprintf("r%d.list-operator.org", i), 0)
		in.Name = fmt.Sprintf("Resolver %d", 6-i)
		if i%2 == 0 {
			in.Category, in.Tags = "cloud", []string{"cloud", "eu"}
			in.Country = &de
		}
		if _, err := e.s.CreateTarget(ctx, in, OriginAdmin, Actor{}); err != nil {
			t.Fatal(err)
		}
	}
	// Two targets share a name: the ID breaks the tie.
	e.exec(`UPDATE targets SET name = 'Resolver 3' WHERE name = 'Resolver 4'`)
	e.exec(`UPDATE targets SET name = '100% of_it' WHERE slug = 'resolver-6'`)

	var names []string
	filter := TargetFilter{Limit: 3}
	pages := 0
	seen := map[string]bool{}
	for {
		page, err := e.s.ListTargets(ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, item := range page.Items {
			if seen[item.ID] {
				t.Fatalf("target %s returned twice", item.Slug)
			}
			seen[item.ID] = true
			names = append(names, item.Name)
		}
		if page.NextCursor == "" {
			break
		}
		filter.Cursor = page.NextCursor
	}
	if pages != 3 || len(names) != 7 || !slices.IsSorted(names) {
		t.Errorf("paging: %d pages, names %v", pages, names)
	}

	yes := true
	cases := []struct {
		name   string
		filter TargetFilter
		want   int
	}{
		{"search by name", TargetFilter{Search: "resolver 3"}, 2},
		{"search by host", TargetFilter{Search: "R5.LIST"}, 1},
		{"search is literal: percent", TargetFilter{Search: "100%"}, 1},
		{"search is literal: underscore", TargetFilter{Search: "of_it"}, 1},
		{"search is literal: no wildcard", TargetFilter{Search: "r_.list"}, 0},
		{"category", TargetFilter{Categories: []string{"cloud"}}, 4},
		{"two categories", TargetFilter{Categories: []string{"cloud", "dns_resolver"}}, 7},
		{"country", TargetFilter{Country: "de"}, 4},
		{"tag", TargetFilter{Tag: "eu"}, 4},
		{"status", TargetFilter{Statuses: []string{StatusApproved}}, 0},
		{"enabled", TargetFilter{Enabled: &yes}, 7},
		{"validation", TargetFilter{Validation: "failing"}, 0},
		{"combined", TargetFilter{Categories: []string{"cloud"}, Search: "r0."}, 1},
		{"unknown provider", TargetFilter{ProviderID: newID()}, 0},
		{"broken provider ID", TargetFilter{ProviderID: "x"}, 0},
	}
	for _, tc := range cases {
		page, err := e.s.ListTargets(ctx, tc.filter)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if len(page.Items) != tc.want {
			t.Errorf("%s: %d items, want %d", tc.name, len(page.Items), tc.want)
		}
	}
	if _, err := e.s.ListTargets(ctx, TargetFilter{Cursor: "garbage"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("broken cursor: %v", err)
	}
}

func TestProvidersAndEntities(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	provider, err := e.s.CreateProvider(ctx, ProviderInput{Slug: "Example-Cloud", Name: "Example Cloud", Kind: "cloud", Website: "https://cloud.example.org"})
	if err != nil || provider.Slug != "example-cloud" || provider.Source != "admin" {
		t.Fatalf("create provider: %v %+v", err, provider)
	}
	if _, err := e.s.CreateProvider(ctx, ProviderInput{Slug: "example-cloud", Name: "Again"}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate provider slug: %v", err)
	}
	if _, err := e.s.CreateProvider(ctx, ProviderInput{Slug: "bad", Name: "Bad", Kind: "bank", Website: "ftp://x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("invalid provider: %v", err)
	}

	lat, lon := 50.11, 8.68
	region, err := e.s.CreateEntity(ctx, EntityInput{Kind: "cloud_provider", Slug: "example-cloud", Name: "Example Cloud", ProviderID: provider.ID, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := e.s.CreateEntity(ctx, EntityInput{Kind: "cloud_region", Slug: "eu-central", Name: "Example Cloud eu-central", ProviderID: provider.ID, ParentID: region.ID,
		Latitude: &lat, Longitude: &lon, Attributes: json.RawMessage(`{"code":"eu-central"}`), Tags: []string{"EU"}, Active: true})
	if err != nil || zone.ParentID != region.ID || !slices.Equal(zone.Tags, []string{"eu"}) || string(zone.ExternalIDs) != "{}" {
		t.Fatalf("create entity: %v %+v", err, zone)
	}
	if _, err := e.s.CreateEntity(ctx, EntityInput{Kind: "cloud_region", Slug: "eu-central", Name: "Again"}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate entity: %v", err)
	}
	if _, err := e.s.CreateEntity(ctx, EntityInput{Kind: "cloud_region", Slug: "x", Name: "X", ParentID: newID()}); !errors.Is(err, ErrInvalid) {
		t.Errorf("entity with a missing parent: %v", err)
	}
	if _, err := e.s.CreateEntity(ctx, EntityInput{Kind: "cloud_region", Slug: "y", Name: "Y", Attributes: json.RawMessage(`[]`)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("entity with attributes that are not an object: %v", err)
	}

	// An entity is not a target: creating one makes nothing measurable.
	if n := e.count(`SELECT count(*) FROM targets`); n != 0 {
		t.Errorf("%d targets exist after creating entities", n)
	}

	update := zone.EntityInput
	update.Name = "Example Cloud Frankfurt"
	if got, err := e.s.UpdateEntity(ctx, zone.ID, update); err != nil || got.Name != "Example Cloud Frankfurt" {
		t.Errorf("update entity: %v", err)
	}
	update.ParentID = zone.ID
	if _, err := e.s.UpdateEntity(ctx, zone.ID, update); !errors.Is(err, ErrInvalid) {
		t.Errorf("entity as its own parent: %v", err)
	}
	page, err := e.s.ListEntities(ctx, EntityFilter{Kinds: []string{"cloud_region"}, Search: "frankfurt", ProviderID: provider.ID})
	if err != nil || len(page.Items) != 1 {
		t.Errorf("list entities: %v %d", err, len(page.Items))
	}
	providers, err := e.s.ListProviders(ctx, ProviderFilter{Search: "example", Kinds: []string{"cloud"}})
	if err != nil || len(providers.Items) != 1 {
		t.Errorf("list providers: %v %d", err, len(providers.Items))
	}

	target := input("example-region", "eu-central.cloud-operator.org", 0)
	target.ProviderID, target.EntityID = provider.ID, zone.ID
	created, err := e.s.CreateTarget(ctx, target, OriginAdmin, Actor{})
	if err != nil || created.Entity == nil || created.Entity.Name != "Example Cloud Frankfurt" || created.Provider.ID != provider.ID {
		t.Fatalf("target with entity: %v", err)
	}
	if err := e.s.DeleteEntity(ctx, zone.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DeleteProvider(ctx, provider.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.GetTarget(ctx, created.ID); got.Entity != nil || got.Provider != nil {
		t.Error("a target must survive its entity and provider")
	}
	if _, err := e.s.GetEntity(ctx, zone.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted entity: %v", err)
	}
	if err := e.s.DeleteProvider(ctx, provider.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Validation
// ---------------------------------------------------------------------------

type fakeResolver map[string]struct {
	addrs []string
	err   error
}

func (f fakeResolver) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	entry, ok := f[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	if entry.err != nil {
		return nil, entry.err
	}
	var out []netip.Addr
	for _, a := range entry.addrs {
		addr := netip.MustParseAddr(a)
		if (network == "ip4") == addr.Is4() {
			out = append(out, addr)
		}
	}
	if len(out) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return out, nil
}

func TestRevalidate(t *testing.T) {
	resolver := fakeResolver{
		"public.validate-operator.org":   {addrs: []string{"9.9.9.9", "2620:fe::fe"}},
		"rebound.validate-operator.org":  {addrs: []string{"9.9.9.9"}},
		"flaky.validate-operator.org":    {err: errors.New("timeout")},
		"metadata.validate-operator.org": {addrs: []string{"9.9.9.9", "169.254.169.254"}},
		"v6only.validate-operator.org":   {addrs: []string{"2620:fe::fe"}},
	}
	e := newEnv(t, resolver)
	ctx := context.Background()
	nodes := e.nodes(1)
	plan := e.plan()

	cases := []struct {
		slug, host string
		ipVersion  int
		want       string
		detail     string
	}{
		{"public", "public.validate-operator.org", 0, "ok", ""},
		{"literal", "149.112.112.112", 4, "ok", ""},
		{"v6only", "v6only.validate-operator.org", 0, "ok", ""},
		{"flaky", "flaky.validate-operator.org", 0, "unknown", "lookup failed"},
		{"missing", "missing.validate-operator.org", 0, "unknown", "no address"},
		{"metadata", "metadata.validate-operator.org", 0, "failing", "cloud_metadata"},
	}
	ids := map[string]string{}
	for _, tc := range cases {
		target, err := e.s.CreateTarget(ctx, input(tc.slug, tc.host, tc.ipVersion), OriginAdmin, Actor{})
		if err != nil {
			t.Fatalf("%s: %v", tc.slug, err)
		}
		ids[tc.slug] = target.ID
		wantInitial := "unknown"
		if tc.slug == "literal" {
			wantInitial = "ok"
		}
		if target.ValidationStatus != wantInitial {
			t.Errorf("%s: initial validation %s, want %s", tc.slug, target.ValidationStatus, wantInitial)
		}
		got, err := e.s.Revalidate(ctx, target.ID)
		if err != nil {
			t.Fatalf("%s: %v", tc.slug, err)
		}
		if got.ValidationStatus != tc.want || !strings.Contains(got.ValidationDetail, tc.detail) || got.LastValidatedAt == nil {
			t.Errorf("%s: validation %s (%q), want %s (%q)", tc.slug, got.ValidationStatus, got.ValidationDetail, tc.want, tc.detail)
		}
	}
	if _, err := e.s.Approve(ctx, ids["metadata"], Actor{Admin: true}, "", ""); !hasCode(err, "validation_status", "failing") {
		t.Errorf("approving a failing target: %v", err)
	}
	if _, err := e.s.Approve(ctx, ids["flaky"], Actor{}, "", ""); err != nil {
		t.Errorf("a target whose name does not resolve right now can be approved: %v", err)
	}

	// A name that starts resolving to a private address after approval (DNS
	// rebinding) fails validation and loses its assignments at once.
	rebound := e.approved("rebound", "rebound.validate-operator.org", 0)
	if got, _ := e.s.Revalidate(ctx, rebound.ID); got.ValidationStatus != "ok" {
		t.Fatalf("rebound target before: %s", got.ValidationStatus)
	}
	e.assign(nodes[0], rebound.ID, plan)
	resolver["rebound.validate-operator.org"] = struct {
		addrs []string
		err   error
	}{addrs: []string{"10.0.0.5"}}
	e.changes = nil
	report, err := e.s.RevalidateAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := e.s.GetTarget(ctx, rebound.ID)
	if got.ValidationStatus != "failing" || got.Measurable() || e.active(rebound.ID) != 0 || e.planVersions()[nodes[0]] == "v0" {
		t.Errorf("rebound target after: %s, %d active", got.ValidationStatus, e.active(rebound.ID))
	}
	if report.Checked != 7 || report.Failing != 2 || report.Changed != 1 || !slices.Contains(e.changes, ChangeTarget) {
		t.Errorf("report %+v, changes %v", report, e.changes)
	}
	reviews, _ := e.s.ListReviews(ctx, rebound.ID, 1)
	if reviews[0].Action != ActionValidated || !strings.Contains(reviews[0].Note, "private") {
		t.Errorf("validation review: %+v", reviews[0])
	}

	// Fixed again: the next revalidation brings it back.
	resolver["rebound.validate-operator.org"] = struct {
		addrs []string
		err   error
	}{addrs: []string{"9.9.9.9"}}
	if got, _ := e.s.Revalidate(ctx, rebound.ID); got.ValidationStatus != "ok" || !got.Measurable() {
		t.Errorf("rebound target fixed: %s", got.ValidationStatus)
	}
}
