package community

import (
	"math"
	"sort"
	"testing"
	"time"
)

// seedLargeWorld creates operators and nodes in bulk: every operator has at
// least one node, a fifth of the operators hold most of the rest. Nodes are
// spread over many countries, networks and cities, with 90 days of heartbeat
// history each.
func seedLargeWorld(w *world, operators, nodes int) {
	w.t.Helper()
	now := w.now()
	byPopulation := append([]Country(nil), countryTable...)
	sort.Slice(byPopulation, func(i, j int) bool { return byPopulation[i].Population > byPopulation[j].Population })
	codes := make([]string, 180)
	for i := range codes {
		codes[i] = byPopulation[i].Code
	}
	w.exec(`INSERT INTO users (id, email, created_at)
		SELECT gen_random_uuid(), 'bench' || i || '@bench.example', $2::timestamptz - (30 + i % 600) * interval '1 day'
		FROM generate_series(1, $1::int) i`, operators, now)
	// Four in ten operators publish a profile and join the rankings.
	w.exec(`INSERT INTO contributor_profiles (user_id, handle, is_public, on_leaderboard, show_countries, show_networks)
		SELECT u.id, 'bench-' || i, true, true, i % 2 = 0, i % 3 = 0
		FROM generate_series(1, $1::int) i JOIN users u ON u.email = 'bench' || i || '@bench.example' WHERE i % 10 < 4`, operators)
	w.exec(`INSERT INTO nodes (id, name, public_id, status, ownership, owner_user_id, trust_level, trust_score, public_visibility,
			country, region_code, city, network_type, asn, as_name, ipv4, prefix_v4, has_ipv4, has_ipv6, capabilities_hash,
			clock_offset_ms, registered_at, approved_at, last_heartbeat_at)
		SELECT gen_random_uuid(), 'BN-' || i, 'bn-' || i,
			CASE WHEN i % 50 = 0 THEN 'quarantined' WHEN i % 41 = 0 THEN 'pending' ELSE 'online' END, 'community', u.id,
			CASE WHEN i % 50 = 0 THEN 'quarantined' WHEN i % 41 = 0 THEN 'pending' WHEN i % 10 = 0 THEN 'reduced' ELSE 'trusted' END,
			60 + i % 40, CASE WHEN i % 12 = 0 THEN 'hidden' ELSE 'aggregate' END,
			CASE WHEN i % 10 < 7 THEN ($4::text[])[1 + (i * 7) % 30] ELSE ($4::text[])[31 + (i * 13) % 150] END,
			'R' || i % 9, 'city' || (i * 17) % 2500,
			(ARRAY['RES','RES','RES','RES','DC','DC','DC','MOB','ENT','EDU'])[1 + i % 10],
			64512 + (i * 31) % 3000, 'AS ' || (i * 31) % 3000,
			('10.' || (i / 65536) % 256 || '.' || (i / 256) % 256 || '.' || i % 256)::inet,
			('10.' || (i / 65536) % 256 || '.' || (i / 256) % 256 || '.0/24')::cidr,
			true, i % 10 < 3, 'caps' || i % 40, i % 300,
			$3::timestamptz - (8 + (i * 3) % 700) * interval '1 day', $3::timestamptz - (8 + (i * 3) % 700) * interval '1 day',
			$3::timestamptz - interval '1 minute'
		FROM generate_series(1, $2::int) i
		JOIN users u ON u.email = 'bench' || (CASE WHEN i <= $1::int THEN i ELSE 1 + (i * 7919) % ($1::int / 5) END) || '@bench.example'`,
		operators, nodes, now, codes)
	w.exec(`INSERT INTO node_uptime_daily (node_id, day, slots_expected, slots_up, heartbeats, heartbeats_late, interruptions)
		SELECT n.id, d::date, 288, 288 - (hashtext(n.id::text || d::text) & 3), 1440, hashtext(n.id::text) & 7, 0
		FROM nodes n CROSS JOIN generate_series($1::date - 89, $1::date, interval '1 day') d`, dayOf(now))
	w.exec(`ANALYZE`)
}

// BenchmarkRecompute measures a full recomputation for 5,000 contributors
// with 20,000 nodes, without ClickHouse. The first run, which awards every
// distinction and opens every need, is logged separately; the measured
// iterations are runs in the steady state, 15 minutes apart.
//
//	go test ./internal/community/ -run '^$' -bench Recompute -benchtime 5x
func BenchmarkRecompute(b *testing.B) {
	w := newWorld(b)
	seedStart := time.Now()
	seedLargeWorld(w, 5000, 20000)
	b.Logf("world seeded in %v: %d operators, %d nodes, %d rows of heartbeat history", time.Since(seedStart).Round(time.Millisecond),
		one[int](w, `SELECT count(*) FROM users`), one[int](w, `SELECT count(*) FROM nodes`), one[int](w, `SELECT count(*) FROM node_uptime_daily`))

	start := time.Now()
	w.recompute()
	first := time.Since(start)
	st := w.svc.Status()
	b.Logf("first run: %v (contributors %d, nodes %d, counted %d, distinctions awarded %d, needs open %d)",
		first.Round(time.Millisecond), st.Contributors, st.Nodes, st.NodesCounted, st.AwardsGranted, st.NeedsOpen)
	if st.Contributors != 5000 || st.Nodes != 20000 || st.NodesCounted < 15000 {
		b.Fatalf("the world is not the one to measure: %+v", st)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		w.clock.Advance(15 * time.Minute)
		w.touch()
		b.StartTimer()
		w.recompute()
	}
	b.StopTimer()
	b.ReportMetric(float64(first.Milliseconds()), "first-run-ms")
	b.Logf("steady state: %d listed contributors, %d score rows, %d node rows, %d distinctions, %d events",
		one[int](w, `SELECT count(*) FROM contributor_scores WHERE listed`), one[int](w, `SELECT count(*) FROM contributor_scores`),
		one[int](w, `SELECT count(*) FROM node_contributions`), one[int](w, `SELECT count(*) FROM contributor_achievements`),
		one[int](w, `SELECT count(*) FROM community_events`))
}

// A smaller world in the normal test run, so that the batch statements are
// exercised with more than a handful of rows.
func TestRecomputeAtModerateScale(t *testing.T) {
	if testing.Short() {
		t.Skip("skipped with -short")
	}
	w := newWorld(t)
	seedLargeWorld(w, 400, 1600)
	w.recompute()
	st := w.svc.Status()
	if st.Contributors != 400 || st.Nodes != 1600 || st.NodesCounted == 0 || st.AwardsGranted == 0 || st.LastError != "" {
		t.Fatalf("status: %+v", st)
	}
	// Every operator has a score row and, with a validated node, a member number.
	if n := one[int](w, `SELECT count(*) FROM contributor_scores`); n != 400 {
		t.Errorf("%d score rows", n)
	}
	if n := one[int](w, `SELECT count(*) FROM node_contributions`); n != 1600 {
		t.Errorf("%d node rows", n)
	}
	if a, m := one[int](w, `SELECT count(*) FROM contributor_accounts`), one[int](w, `SELECT count(DISTINCT member_number) FROM contributor_accounts`); a != m || a == 0 {
		t.Errorf("%d accounts, %d distinct member numbers", a, m)
	}
	if lo, hi := one[int](w, `SELECT min(member_number) FROM contributor_accounts`), one[int](w, `SELECT max(member_number) FROM contributor_accounts`); lo != 1 || hi != one[int](w, `SELECT count(*) FROM contributor_accounts`) {
		t.Errorf("member numbers run from %d to %d", lo, hi)
	}
	// Ranks are 1..n without gaps among the listed.
	listed := one[int](w, `SELECT count(*) FROM contributor_scores WHERE listed`)
	for _, col := range []string{"rank_overall", "rank_reliability", "rank_coverage"} {
		if n, hi := one[int](w, `SELECT count(DISTINCT `+col+`) FROM contributor_scores WHERE listed`), one[int](w, `SELECT max(`+col+`) FROM contributor_scores WHERE listed`); n != listed || hi != listed || listed == 0 {
			t.Errorf("%s: %d distinct values up to %d for %d listed", col, n, hi, listed)
		}
	}
	if n := one[int](w, `SELECT count(*) FROM contributor_scores WHERE NOT listed AND rank_overall IS NOT NULL`); n != 0 {
		t.Errorf("%d unlisted contributors have a rank", n)
	}
	// Scores stay in range and quarantined or pending nodes count nowhere.
	if lo, hi := one[float64](w, `SELECT min(score)::float8 FROM contributor_scores`), one[float64](w, `SELECT max(score)::float8 FROM contributor_scores`); lo < 0 || hi > 1000 || hi < 300 {
		t.Errorf("scores from %v to %v", lo, hi)
	}
	if n := one[int](w, `SELECT count(*) FROM node_contributions c JOIN nodes n ON n.id = c.node_id WHERE c.counted AND (n.status IN ('quarantined','pending') OR n.trust_level IN ('quarantined','pending'))`); n != 0 {
		t.Errorf("%d quarantined or pending nodes count", n)
	}
	if n := one[int](w, `SELECT count(*) FROM node_contributions c JOIN nodes n ON n.id = c.node_id WHERE NOT c.counted AND c.not_counted_reason = ''`); n != 0 {
		t.Errorf("%d nodes do not count without a reason", n)
	}
	// The stored score of every operator equals the pure function on the
	// stored facts. The run computes from exact uptime ratios, the stored
	// facts hold them as float32. That can move a component across a rounding
	// boundary, and it can swap two perspectives that are worth almost the
	// same, which shifts points between components but not their sum. So the
	// sum is compared, with room for the rounding of five components.
	loaded, err := w.svc.loadNodes(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	facts := make([]NodeFacts, len(loaded))
	byOwner := map[string][]NodeFacts{}
	for i, n := range loaded {
		facts[i] = n.NodeFacts
		byOwner[n.OwnerID] = append(byOwner[n.OwnerID], n.NodeFacts)
	}
	pop := BuildPopulation(facts, w.now())
	rows, err := w.pool.Query(t.Context(), `SELECT user_id::text, score::float8, components FROM contributor_scores`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	checked, exact := 0, 0
	for rows.Next() {
		var id string
		var stored float64
		var raw []byte
		if err := rows.Scan(&id, &stored, &raw); err != nil {
			t.Fatal(err)
		}
		got := parseComponents(raw)
		want := ScoreOperator(byOwner[id], pop, w.now(), ScoreParams{MinNodeAgeDays: 7})
		if len(got) != len(want.Components) {
			t.Fatalf("operator %s: %d stored components", id, len(got))
		}
		var sum float64
		same := true
		for k, c := range want.Components {
			sum += got[k].Points
			if got[k].Key != c.Key || got[k].MaxPoints != c.MaxPoints || got[k].Points < 0 || got[k].Points > c.MaxPoints {
				t.Errorf("operator %s: stored component %+v", id, got[k])
			}
			same = same && math.Abs(got[k].Points-c.Points) < 1e-6
		}
		if same {
			exact++
		}
		if math.Abs(stored-sum) > 0.06 {
			t.Errorf("operator %s: stored score %v, stored components add up to %v", id, stored, sum)
		}
		if math.Abs(stored-want.Score) > 0.3 {
			t.Errorf("operator %s: stored score %v, computed %v", id, stored, want.Score)
		}
		checked++
	}
	if checked != 400 {
		t.Errorf("%d scores checked", checked)
	}
	// Nearly all operators must match in every component.
	if exact < checked*95/100 {
		t.Errorf("only %d of %d operators match in every component", exact, checked)
	}
	t.Logf("%d scores checked, %d equal in every component", checked, exact)
	// A second run is quiet.
	awards, events := one[int](w, `SELECT count(*) FROM contributor_achievements`), one[int](w, `SELECT count(*) FROM community_events`)
	w.recompute()
	if a, e := one[int](w, `SELECT count(*) FROM contributor_achievements`), one[int](w, `SELECT count(*) FROM community_events`); a != awards || e != events {
		t.Errorf("second run: %d distinctions (was %d), %d events (was %d)", a, awards, e, events)
	}
}
