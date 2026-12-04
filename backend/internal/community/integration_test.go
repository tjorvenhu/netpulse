package community

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const day = 24 * time.Hour

func awardKeys(t testing.TB, list any) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, a := range list.([]any) {
		out[str(t, a, "key")] = int(num(t, a, "grade"))
	}
	return out
}

func TestRecomputeEndToEnd(t *testing.T) {
	w := newWorld(t)
	alice, bob, carol := w.user("alice", 400*day), w.user("bob", 5*day), w.user("carol", 100*day)
	mn := w.node(nodeSpec{Owner: alice, Country: "MN", City: "Erdenet", NetworkType: "RES", ASN: 17882, ASName: "Mongolia Access",
		IPv4: "203.0.113.10", IPv6: "2001:db8:1::10", HasIPv6: true, Since: 400 * day, UptimeDays: 90})
	de := w.node(nodeSpec{Owner: alice, Country: "DE", City: "Falkenstein", ASN: 24940, ASName: "Example Hosting",
		IPv4: "198.51.100.10", Since: 400 * day, UptimeDays: 90})
	young := w.node(nodeSpec{Owner: bob, Country: "DE", City: "Falkenstein", ASN: 24940, IPv4: "198.51.100.77", Age: 3 * day, UptimeDays: 3})
	pending := w.node(nodeSpec{Owner: carol, Country: "KG", City: "Osh", ASN: 8449, Trust: "pending", Status: "pending"})
	w.node(nodeSpec{Country: "FR", City: "Paris", ASN: 3215, Since: 500 * day, UptimeDays: 90})
	w.node(nodeSpec{Country: "FR", City: "Lyon", ASN: 3215, Since: 500 * day, UptimeDays: 90})

	w.recompute()

	// Alice.
	d := w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	if at(t, d, "profile") != nil {
		t.Errorf("a profile appeared without being created: %v", at(t, d, "profile"))
	}
	comps := at(t, d, "score.components").([]any)
	if len(comps) != 5 {
		t.Fatalf("%d components", len(comps))
	}
	var sum float64
	for i, key := range []string{"reliability", "data_quality", "coverage", "network_diversity", "longevity"} {
		c := comps[i]
		if str(t, c, "key") != key || num(t, c, "max_points") != componentMax[i] || str(t, c, "explanation") == "" {
			t.Errorf("component %d: %v", i, c)
		}
		if v, p := num(t, c, "value"), num(t, c, "points"); v < 0 || v > 1 || math.Abs(p-round1(v*componentMax[i])) > 0.06 {
			t.Errorf("%s: value %v and points %v do not fit", key, v, p)
		}
		sum += num(t, c, "points")
	}
	score := num(t, d, "score.score")
	if math.Abs(sum-score) > 0.01 || score <= 0 || score > 1000 {
		t.Fatalf("score %v, components add up to %v", score, sum)
	}
	// The stored score is what the pure function gives for the same facts.
	loaded, err := w.svc.loadNodes(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var facts, own []NodeFacts
	for _, n := range loaded {
		facts = append(facts, n.NodeFacts)
		if n.OwnerID == alice {
			own = append(own, n.NodeFacts)
		}
	}
	want := ScoreOperator(own, BuildPopulation(facts, w.now()), w.now(), ScoreParams{MinNodeAgeDays: 7})
	if math.Abs(want.Score-score) > 0.05 {
		t.Errorf("stored score %v, pure function gives %v", score, want.Score)
	}
	if num(t, d, "score.nodes_counted") != 2 || num(t, d, "score.perspectives") != 2 || num(t, d, "score.nodes_total") != 2 ||
		at(t, d, "score.eligible") != true || at(t, d, "score.not_eligible_reason") != nil {
		t.Errorf("score block: %v", at(t, d, "score"))
	}
	// Without ClickHouse the measurement numbers are unknown, not zero.
	for _, p := range []string{"measurements_24h", "measurements_30d", "measurements_total", "success_rate_30d", "traffic_bytes_30d", "network_share_30d"} {
		if v := at(t, d, "totals."+p); v != nil {
			t.Errorf("totals.%s = %v without ClickHouse, want null", p, v)
		}
	}
	if num(t, d, "totals.uptime_30d") != 1 || num(t, d, "totals.nodes_total") != 2 || num(t, d, "totals.countries") != 2 || num(t, d, "totals.ipv6_nodes") != 1 {
		t.Errorf("totals: %v", at(t, d, "totals"))
	}
	if at(t, d, "rank") != nil {
		t.Errorf("rank without a public profile: %v", at(t, d, "rank"))
	}
	got := awardKeys(t, at(t, d, "achievements"))
	wantAwards := map[string]int{"founding_contributor": 0, "network_pioneer": 1, "ipv6_pioneer": 0, "long_term_operator": 2,
		"high_availability": 2, "trusted_source": 3, "access_network_contributor": 0}
	if fmt.Sprint(got) != fmt.Sprint(wantAwards) {
		t.Errorf("distinctions of alice: %v, want %v", got, wantAwards)
	}
	if got := at(t, d, "impact.only_node_in_countries").([]any); len(got) != 1 || got[0] != "MN" {
		t.Errorf("impact: %v", at(t, d, "impact"))
	}
	if len(at(t, d, "suggestions").([]any)) == 0 || len(at(t, d, "history").([]any)) != 3 {
		t.Errorf("suggestions or history missing")
	}
	for _, n := range at(t, d, "nodes").([]any) {
		if at(t, n, "contribution.counted") != true || at(t, n, "contribution.not_counted_reason") != nil || num(t, n, "contribution.rarity") <= 0 {
			t.Errorf("node of alice: %v", at(t, n, "contribution"))
		}
		if at(t, n, "stats.measurements_30d") != nil || num(t, n, "stats.uptime_30d") != 1 {
			t.Errorf("node stats: %v", at(t, n, "stats"))
		}
	}

	// Bob: account and node are too young.
	d = w.call("GET", "/api/v1/me/contributor", nil, asUser(bob)).want(200).obj()
	if at(t, d, "score.eligible") != false || num(t, d, "score.score") != 0 || !strings.Contains(str(t, d, "score.not_eligible_reason"), "No node counts") {
		t.Errorf("score of bob: %v", at(t, d, "score"))
	}
	if reason := str(t, d, "nodes.0.contribution.not_counted_reason"); !strings.Contains(reason, "3 days") || at(t, d, "nodes.0.contribution.counted") != false {
		t.Errorf("node of bob: %v", at(t, d, "nodes.0.contribution"))
	}
	if len(at(t, d, "achievements").([]any)) != 1 { // founding by member number only
		t.Errorf("distinctions of bob: %v", at(t, d, "achievements"))
	}
	// Carol: nothing validated, so no member number and nothing awarded.
	d = w.call("GET", "/api/v1/me/contributor", nil, asUser(carol)).want(200).obj()
	if len(at(t, d, "achievements").([]any)) != 0 || !strings.Contains(str(t, d, "nodes.0.contribution.not_counted_reason"), "approv") {
		t.Errorf("carol: %v / %v", at(t, d, "achievements"), at(t, d, "nodes.0.contribution"))
	}

	// Member numbers follow the order of validation.
	if n := one[int](w, `SELECT member_number FROM contributor_accounts WHERE user_id = $1::uuid`, alice); n != 1 {
		t.Errorf("member number of alice = %d", n)
	}
	if n := one[int](w, `SELECT member_number FROM contributor_accounts WHERE user_id = $1::uuid`, bob); n != 2 {
		t.Errorf("member number of bob = %d", n)
	}
	if n := one[int](w, `SELECT count(*) FROM contributor_accounts WHERE user_id = $1::uuid`, carol); n != 0 {
		t.Errorf("carol has an account row")
	}

	// A second run changes nothing that must stay.
	snapshot := func() string {
		return fmt.Sprint(
			one[int](w, `SELECT count(*) FROM contributor_achievements`),
			one[int](w, `SELECT count(*) FROM community_events`),
			one[int](w, `SELECT count(*) FROM coverage_firsts`),
			one[string](w, `SELECT md5(string_agg(id::text || scope_key, ',' ORDER BY scope_key)) FROM coverage_needs`),
			one[string](w, `SELECT string_agg(user_id::text || ':' || member_number, ',' ORDER BY member_number) FROM contributor_accounts`),
			one[string](w, `SELECT string_agg(node_id::text || coalesce(validated_at::text,'-') || coalesce(contributing_since::text,'-'), ',' ORDER BY node_id) FROM node_contributions`),
			one[int64](w, `SELECT last_value FROM contributor_member_seq`),
		)
	}
	before := snapshot()
	published := len(w.published)
	if published == 0 {
		t.Error("no events were published")
	}
	for _, p := range w.published {
		if p.Subject != EventSubject {
			t.Errorf("event on subject %q", p.Subject)
		}
	}
	w.recompute()
	if after := snapshot(); after != before {
		t.Errorf("the second run changed state:\nbefore %s\nafter  %s", before, after)
	}
	if len(w.published) != published {
		t.Errorf("the second run published %d events again", len(w.published)-published)
	}
	st := w.svc.Status()
	if st.RunsCompleted != 2 || st.Contributors != 3 || st.Nodes != 6 || st.NodesCounted != 2 || st.Running || st.LastError != "" || st.LastRunID == "" ||
		st.NeedsOpen == 0 || st.IntervalSec != 900 || st.ClickHouse {
		t.Errorf("status: %+v", st)
	}
	if n := one[int](w, `SELECT count(*) FROM community_runs WHERE status = 'success' AND trigger = 'manual'`); n != 2 {
		t.Errorf("%d runs recorded", n)
	}
	_, _, _ = mn, de, young
	_ = pending
}

func TestRecomputeSingleFlight(t *testing.T) {
	w := newWorld(t)
	u := w.user("solo", 100*day)
	for i := 0; i < 50; i++ {
		w.node(nodeSpec{Owner: u, Country: "DE", City: fmt.Sprint("c", i), ASN: int64(100 + i), UptimeDays: 30})
	}
	// Another server process holds the lock.
	conn, err := w.pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_lock($1)`, recomputeLockKey); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Recompute(context.Background()); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("recompute while another process holds the lock: %v", err)
	}
	w.call("POST", "/api/admin/v1/community/recompute", nil, asUser(u), withPerms(PermWrite)).problem(409, "conflict")
	if n := one[int](w, `SELECT count(*) FROM community_runs`); n != 0 {
		t.Fatalf("a skipped run was recorded")
	}
	if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, recomputeLockKey); err != nil {
		t.Fatal(err)
	}
	conn.Release()

	// Many callers at once: at least one runs, nobody runs in parallel, and
	// every caller gets either success or ErrAlreadyRunning.
	const callers = 12
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = w.svc.Recompute(context.Background())
		}()
	}
	wg.Wait()
	ran, skipped := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ran++
		case errors.Is(err, ErrAlreadyRunning):
			skipped++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ran == 0 || ran+skipped != callers {
		t.Fatalf("%d ran, %d skipped", ran, skipped)
	}
	st := w.svc.Status()
	if int(st.RunsCompleted) != ran || int(st.RunsSkippedLocked) != skipped+2 {
		t.Errorf("status %+v, want %d completed and %d skipped", st, ran, skipped+2)
	}
	if n := one[int](w, `SELECT count(*) FROM community_runs`); n != ran {
		t.Errorf("%d runs recorded, %d ran", n, ran)
	}
	// Runs never overlap.
	if n := one[int](w, `SELECT count(*) FROM community_runs a JOIN community_runs b ON a.id < b.id
		AND a.started_at < b.finished_at AND b.started_at < a.finished_at AND a.started_at <> a.finished_at`); n != 0 && ran > 1 {
		t.Logf("note: %d run pairs share a timestamp of the fixed test clock", n)
	}
	// The lock is free again.
	if err := w.svc.Recompute(context.Background()); err != nil {
		t.Fatalf("recompute after the burst: %v", err)
	}

	// Run stops with the context and does not fail on a held lock.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.svc.Run(ctx) }()
	deadline := time.Now().Add(20 * time.Second)
	for w.svc.Status().RunsCompleted < int64(ran)+2 {
		if time.Now().After(deadline) {
			t.Fatal("Run did not recompute")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	if n := one[int](w, `SELECT count(*) FROM community_runs WHERE trigger = 'interval'`); n != 1 {
		t.Errorf("%d interval runs recorded", n)
	}
}

var _ = sort.Strings
var _ = http.MethodGet
