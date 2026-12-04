package releases

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

var testTime = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

type published struct {
	mu   sync.Mutex
	msgs map[string][]any
}

func (p *published) Publish(_ context.Context, subject string, v any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.msgs[subject] = append(p.msgs[subject], v)
	return nil
}

func (p *published) count(subject string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.msgs[subject])
}

type fixture struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	svc  *Service
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
	bus  *published
}

func newFixture(t *testing.T) *fixture {
	pool := testdb.Postgres(t)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	f := &fixture{t: t, ctx: context.Background(), pool: pool, pub: pub, priv: priv, bus: &published{msgs: map[string][]any{}}}
	f.svc = New(Deps{Keys: []ed25519.PublicKey{pub}, Events: f.bus, Clock: platform.NewFakeClock(testTime), CacheTTL: -1,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return f
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) node(i int, version string) Node {
	f.t.Helper()
	id := uuid.Must(uuid.NewV7())
	name := fmt.Sprintf("np-test-%d", i)
	f.exec(`INSERT INTO nodes (id, name, public_id, plan_version, agent_version, agent_os, agent_arch) VALUES ($1, $2, $2, 'v0', $3, 'linux', 'amd64')`, id, name, version)
	return Node{ID: id, Version: version, OS: "linux", Arch: "amd64", Channel: "stable", Status: "online"}
}

// release stores a release with the given artifacts and returns its ID.
func (f *fixture) release(version, channel string, arts ...protocol.ReleaseArtifact) uuid.UUID {
	f.t.Helper()
	id := uuid.Must(uuid.NewV7())
	manifest, _ := json.Marshal(map[string]any{"artifacts": arts})
	f.exec(`INSERT INTO agent_releases (id, version, channel, manifest) VALUES ($1, $2, $3, $4)`, id, version, channel, manifest)
	return id
}

func (f *fixture) rollout(release uuid.UUID, percent, maxFailure int, group *uuid.UUID) uuid.UUID {
	f.t.Helper()
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO agent_rollouts (id, release_id, group_id, group_scoped, status, percent, max_failure_pct, started_at)
		VALUES ($1, $2, $3, $4, 'running', $5, $6, now())`, id, release, group, group != nil, percent, maxFailure)
	return id
}

func (f *fixture) offer(n Node) string {
	f.t.Helper()
	o, err := f.svc.Offer(f.ctx, f.pool, n)
	if err != nil {
		f.t.Fatal(err)
	}
	if o == nil {
		return ""
	}
	return o.Version
}

func TestOffer(t *testing.T) {
	f := newFixture(t)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	n := f.node(1, "1.4.0")

	if got := f.offer(n); got != "" {
		t.Fatalf("offered %q without any rollout", got)
	}
	// A release signed by a foreign key is never offered.
	foreign := f.release("1.9.0", "stable", signed(t, "1.9.0", "linux", "amd64", stranger))
	f.rollout(foreign, 100, 10, nil)
	// A draft or a rollout of a withdrawn release neither.
	draft := f.release("1.8.0", "stable", signed(t, "1.8.0", "linux", "amd64", f.priv))
	f.exec(`INSERT INTO agent_rollouts (id, release_id, status, percent) VALUES ($1, $2, 'draft', 100)`, uuid.Must(uuid.NewV7()), draft)
	withdrawn := f.release("1.7.0", "stable", signed(t, "1.7.0", "linux", "amd64", f.priv))
	f.rollout(withdrawn, 100, 10, nil)
	f.exec(`UPDATE agent_releases SET status = 'withdrawn' WHERE id = $1`, withdrawn)
	if got := f.offer(n); got != "" {
		t.Fatalf("offered %q: foreign signature, draft and withdrawn release must not be offered", got)
	}

	good := f.release("1.5.0", "stable", signed(t, "1.5.0", "linux", "amd64", f.priv), signed(t, "1.5.0", "linux", "arm64", stranger))
	ro := f.rollout(good, 100, 10, nil)
	o, err := f.svc.Offer(f.ctx, f.pool, n)
	if err != nil || o == nil || o.Version != "1.5.0" || o.RolloutID != ro {
		t.Fatalf("offer = %+v, %v", o, err)
	}
	if len(o.Release.Artifacts) != 1 || o.Release.Artifacts[0].Arch != "amd64" || o.Summary().Artifacts != nil {
		t.Fatalf("artifacts = %+v; the summary must not carry any", o.Release.Artifacts)
	}
	if _, err := protocol.VerifyReleaseArtifact("1.5.0", o.Release.Artifacts[0], []ed25519.PublicKey{f.pub}); err != nil {
		t.Fatalf("the offered artifact does not verify: %v", err)
	}
	arm := n
	arm.Arch = "arm64"
	if got := f.offer(arm); got != "" {
		t.Fatalf("arm64 got %q, its artifact is signed by a foreign key", got)
	}

	// A group rollout reaches the members only, and nobody once the group
	// is deleted.
	group := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO node_groups (id, slug, name) VALUES ($1, 'early', 'Early')`, group)
	member := f.node(2, "1.4.0")
	f.exec(`INSERT INTO node_group_members (group_id, node_id) VALUES ($1, $2)`, group, member.ID)
	newer := f.release("1.6.0", "stable", signed(t, "1.6.0", "linux", "amd64", f.priv))
	f.rollout(newer, 100, 10, &group)
	if got, other := f.offer(member), f.offer(n); got != "1.6.0" || other != "1.5.0" {
		t.Fatalf("member got %q, other node %q", got, other)
	}
	f.exec(`DELETE FROM node_groups WHERE id = $1`, group)
	if got := f.offer(member); got != "1.5.0" {
		t.Fatalf("after the group was deleted the member got %q, want the general rollout 1.5.0", got)
	}

	// The cache keeps the list until it expires or is dropped.
	cached := New(Deps{Keys: []ed25519.PublicKey{f.pub}, Clock: platform.NewFakeClock(testTime), CacheTTL: time.Minute})
	if o, _ := cached.Offer(f.ctx, f.pool, n); o == nil {
		t.Fatal("no offer")
	}
	f.exec(`UPDATE agent_rollouts SET status = 'paused' WHERE id = $1`, ro)
	if o, _ := cached.Offer(f.ctx, f.pool, n); o == nil {
		t.Fatal("the cached list was not used")
	}
	cached.Invalidate()
	if o, _ := cached.Offer(f.ctx, f.pool, n); o != nil {
		t.Fatalf("a paused rollout is offered: %+v", o)
	}
	if o, _ := New(Deps{Clock: platform.NewFakeClock(testTime)}).Offer(f.ctx, f.pool, n); o != nil {
		t.Fatal("without a release key nothing may be offered")
	}
}

func (f *fixture) report(n Node, version, state, class string) []Change {
	f.t.Helper()
	var out nodes.Outbox
	ch, err := f.svc.Record(f.ctx, f.pool, &out, n.ID, "np-test", &protocol.UpdateReport{Version: version, State: state, Error: class, At: testTime}, testTime)
	if err != nil {
		f.t.Fatal(err)
	}
	out.Flush(f.ctx, f.bus, nil)
	if err := f.svc.Evaluate(f.ctx, f.pool, ch); err != nil {
		f.t.Fatal(err)
	}
	return ch
}

func (f *fixture) status(id uuid.UUID) (string, map[string]any) {
	f.t.Helper()
	var status string
	var stats map[string]any
	if err := f.pool.QueryRow(f.ctx, `SELECT status, stats FROM agent_rollouts WHERE id = $1`, id).Scan(&status, &stats); err != nil {
		f.t.Fatal(err)
	}
	return status, stats
}

func TestRecordAndAutoPause(t *testing.T) {
	f := newFixture(t)
	rel := f.release("1.5.0", "stable", signed(t, "1.5.0", "linux", "amd64", f.priv))
	ro := f.rollout(rel, 100, 20, nil)
	var fleet []Node
	for i := range 6 {
		n := f.node(i, "1.4.0")
		fleet = append(fleet, n)
		if err := f.svc.Fetched(f.ctx, f.pool, ro, n.ID, testTime); err != nil {
			t.Fatal(err)
		}
	}
	// Fetching twice keeps the state.
	if err := f.svc.Fetched(f.ctx, f.pool, ro, fleet[0].ID, testTime); err != nil {
		t.Fatal(err)
	}

	if ch := f.report(fleet[0], "1.5.0", protocol.UpdateStaged, ""); len(ch) != 1 || ch[0].State != "staged" {
		t.Fatalf("changes = %+v", ch)
	}
	f.report(fleet[0], "1.5.0", protocol.UpdateUpdated, "")
	// The agent repeats its last report with every heartbeat: no change.
	if ch := f.report(fleet[0], "1.5.0", protocol.UpdateUpdated, ""); len(ch) != 0 {
		t.Fatalf("a repeated report changed %+v", ch)
	}
	// A report about a release the node never fetched changes nothing.
	if ch := f.report(fleet[1], "1.6.0", protocol.UpdateFailed, "sha256"); len(ch) != 0 {
		t.Fatalf("changes = %+v", ch)
	}

	// 1 of 2 finished failed (50 % > 20 %), but 4 nodes are still at work:
	// if they all succeed the share ends at 1/6. Not yet.
	f.report(fleet[1], "1.5.0", protocol.UpdateFailed, "signature")
	if st, stats := f.status(ro); st != "running" || stats["failed"] != float64(1) || stats["updated"] != float64(1) || stats["fetched"] != float64(4) {
		t.Fatalf("after one failure: %s %v", st, stats)
	}
	// 2 of 6 can no longer get below 20 %: paused.
	f.report(fleet[2], "1.5.0", protocol.UpdateRolledBack, "start")
	st, stats := f.status(ro)
	if st != "paused" {
		t.Fatalf("status %s, stats %v", st, stats)
	}
	auto, _ := stats["auto_paused"].(map[string]any)
	if auto == nil || auto["failed"] != float64(2) || auto["max_failure_pct"] != float64(20) {
		t.Fatalf("auto_paused = %v", stats["auto_paused"])
	}
	if errs := stats["errors"].(map[string]any); errs["signature"] != float64(1) || errs["start"] != float64(1) {
		t.Fatalf("errors = %v", errs)
	}
	var audits int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM audit_logs WHERE action = 'rollout.auto_pause' AND entity_id = $1 AND actor_type = 'system'`,
		ro.String()).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit rows = %d, %v", audits, err)
	}
	if f.bus.count("np.events.rollout.paused") != 1 {
		t.Fatalf("events: %v", f.bus.msgs)
	}
	var events int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM node_events WHERE kind = 'update'`).Scan(&events); err != nil || events != 4 {
		t.Fatalf("node events = %d, %v", events, err)
	}
	if f.bus.count("np.events.node.update") != 4 {
		t.Fatalf("node update events: %d", f.bus.count("np.events.node.update"))
	}
	if got := f.offer(fleet[3]); got != "" {
		t.Fatalf("a paused rollout offered %q", got)
	}

	// Resumed by an operator: further reports count, a success does not
	// pause it, the next failure does.
	f.exec(`UPDATE agent_rollouts SET status = 'running' WHERE id = $1`, ro)
	f.report(fleet[3], "1.5.0", protocol.UpdateUpdated, "")
	if st, _ := f.status(ro); st != "running" {
		t.Fatalf("a success paused the rollout: %s", st)
	}
	f.report(fleet[4], "1.5.0", protocol.UpdateFailed, "download")
	if st, _ := f.status(ro); st != "paused" {
		t.Fatalf("status %s after another failure", st)
	}
}
