package community

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type measurementBatch struct {
	Node    string
	At      time.Time
	Rows    int // spread evenly over the targets
	OK      int // of Rows, also spread evenly
	Sent    uint32
	Recv    uint32
	Quality uint8
}

// insertMeasurements writes raw results. The materialized view of the schema
// turns them into the hourly rollup per node that the package reads.
func insertMeasurements(t testing.TB, ch driver.Conn, targets []uuid.UUID, batches []measurementBatch) {
	t.Helper()
	ctx := context.Background()
	b, err := ch.PrepareBatch(ctx, `INSERT INTO measurements (result_id, node_id, target_id, task_id, job_id, type,
		scheduled_at, started_at, received_at, duration_ms, success, ip_version, quality, bytes_sent, bytes_received)`)
	if err != nil {
		t.Fatalf("prepare measurements: %v", err)
	}
	zero := uuid.UUID{}
	for _, m := range batches {
		if m.Rows%len(targets) != 0 || m.OK%len(targets) != 0 {
			t.Fatalf("batch of %d rows (%d ok) does not divide by %d targets", m.Rows, m.OK, len(targets))
		}
		q := m.Quality
		if q == 0 {
			q = 100
		}
		perTarget, okPerTarget := m.Rows/len(targets), m.OK/len(targets)
		for ti, target := range targets {
			for i := 0; i < perTarget; i++ {
				success := uint8(0)
				if i < okPerTarget {
					success = 1
				}
				at := m.At.Add(time.Duration(ti*perTarget+i) * time.Second)
				if err := b.Append(uuid.New(), uuid.MustParse(m.Node), target, zero, zero, "ping", at, at, at,
					float32(12.5), success, uint8(4), q, m.Sent, m.Recv); err != nil {
					t.Fatalf("append measurement: %v", err)
				}
			}
		}
	}
	if err := b.Send(); err != nil {
		t.Fatalf("send measurements: %v", err)
	}
}

// insertHeartbeats writes one heartbeat per minute in [from, to), except
// inside [gapFrom, gapTo). Every lateEvery-th heartbeat reports a gap of
// 200 s; the first one after the hole reports the length of the hole.
func insertHeartbeats(t testing.TB, ch driver.Conn, node string, from, to, gapFrom, gapTo time.Time, lateEvery int) (count, late int) {
	t.Helper()
	b, err := ch.PrepareBatch(context.Background(), `INSERT INTO node_metrics (node_id, at, status, heartbeat_gap_ms)`)
	if err != nil {
		t.Fatalf("prepare heartbeats: %v", err)
	}
	id := uuid.MustParse(node)
	afterHole := false
	for at := from; at.Before(to); at = at.Add(time.Minute) {
		if !at.Before(gapFrom) && at.Before(gapTo) {
			afterHole = true
			continue
		}
		gap := uint32(60_000)
		switch {
		case afterHole:
			gap, afterHole = uint32(gapTo.Sub(gapFrom)/time.Millisecond)+60_000, false
			late++
		case lateEvery > 0 && count%lateEvery == lateEvery-1:
			gap = 200_000
			late++
		}
		if err := b.Append(id, at, "online", gap); err != nil {
			t.Fatalf("append heartbeat: %v", err)
		}
		count++
	}
	if err := b.Send(); err != nil {
		t.Fatalf("send heartbeats: %v", err)
	}
	return count, late
}

func TestDashboardNumbersMatchRollup(t *testing.T) {
	ch := testdb.ClickHouse(t)
	w := newWorld(t, func(d *Deps) { d.ClickHouse = ch })
	now := w.now()
	today := dayOf(now)

	alice, bob := w.user("alice", 400*day), w.user("bob", 400*day)
	a := w.node(nodeSpec{Owner: alice, Country: "MN", City: "Erdenet", NetworkType: "RES", ASN: 17882, IPv4: "203.0.113.10", Age: 10 * day})
	b := w.node(nodeSpec{Owner: alice, Country: "DE", City: "Falkenstein", ASN: 24940, IPv4: "198.51.100.10", Age: 10 * day})
	c := w.node(nodeSpec{Country: "FR", City: "Paris", ASN: 3215, Age: 10 * day})
	d := w.node(nodeSpec{Country: "FR", City: "Lyon", ASN: 3216, Age: 10 * day})
	silent := w.node(nodeSpec{Owner: bob, Country: "KG", City: "Osh", ASN: 8449, Age: 10 * day})

	// b reported in an hour before the 24 hour window (the rollup is hourly),
	// on yesterday's date where the time of day allows it, so its numbers
	// count for yesterday's history and not for the 24 hour figures.
	bAt := now.Add(-24 * time.Hour).Truncate(time.Hour).Add(-time.Hour)
	targets := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	batches := []measurementBatch{
		{Node: a, At: now.Add(-2 * time.Hour), Rows: 300, OK: 285, Sent: 100, Recv: 50},
		{Node: a, At: now.Add(-72 * time.Hour), Rows: 200, OK: 190, Sent: 10},
		{Node: b, At: bAt, Rows: 100, OK: 100, Sent: 1, Recv: 1},
		{Node: c, At: now.Add(-2 * time.Hour), Rows: 400, OK: 400, Sent: 7},
		{Node: d, At: now.Add(-2 * time.Hour), Rows: 100, OK: 100, Sent: 7},
	}
	insertMeasurements(t, ch, targets, batches)

	// Heartbeats since the start of the day before yesterday. Node a has a
	// hole of two hours yesterday, node b reports every tenth heartbeat late.
	start := today.AddDate(0, 0, -2)
	holeFrom, holeTo := today.AddDate(0, 0, -1).Add(10*time.Hour), today.AddDate(0, 0, -1).Add(12*time.Hour)
	never := time.Time{}
	hbA, lateA := insertHeartbeats(t, ch, a, start, now, holeFrom, holeTo, 0)
	hbB, lateB := insertHeartbeats(t, ch, b, start, now, never, never, 10)
	insertHeartbeats(t, ch, c, start, now, never, never, 0)
	insertHeartbeats(t, ch, d, start, now, never, never, 0)

	// A run of the day before left a row for yesterday. The recomputation
	// updates the measured columns of an existing row only, it does not
	// invent the node counts of a day it did not see.
	if _, err := w.pool.Exec(context.Background(), `INSERT INTO contributor_stats_daily (user_id, day) VALUES ($1::uuid, $2)`,
		alice, today.AddDate(0, 0, -1)); err != nil {
		t.Fatal(err)
	}

	w.recompute()
	if st := w.svc.Status(); !st.ClickHouse || st.LastError != "" {
		t.Fatalf("status: %+v", st)
	}

	// Expected by hand. Slots are five minutes long.
	slotsToday := int(now.Sub(today) / slot)
	expected := 2*288 + slotsToday
	uptimeA := float64(expected-24) / float64(expected) // 24 slots without a heartbeat
	const (
		m24, m30   = 300, 600
		ok30       = 285 + 190 + 100
		bytes30    = 300*150 + 200*10 + 100*2
		networkAll = 300 + 200 + 100 + 400 + 100
	)

	dash := w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	check := func(path string, want float64) {
		t.Helper()
		if got := num(t, dash, path); math.Abs(got-want) > 0.00006 {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}
	check("totals.measurements_24h", m24)
	check("totals.measurements_30d", m30)
	check("totals.measurements_total", m30)
	check("totals.success_rate_30d", round4(float64(ok30)/m30))
	check("totals.traffic_bytes_30d", bytes30)
	check("totals.network_share_30d", round4(float64(m30)/networkAll))
	check("totals.uptime_30d", round4((uptimeA+1)/2))
	check("totals.nodes_total", 2)
	check("totals.nodes_online", 2)

	nodes := map[string]any{}
	for _, n := range at(t, dash, "nodes").([]any) {
		nodes[str(t, n, "id")] = n
	}
	node := func(id, path string, want float64) {
		t.Helper()
		if got := num(t, nodes[id], path); math.Abs(got-want) > 0.00006 {
			t.Errorf("node %s %s = %v, want %v", id[len(id)-4:], path, got, want)
		}
	}
	node(a, "stats.measurements_24h", 300)
	node(a, "stats.measurements_30d", 500)
	node(a, "stats.success_rate_30d", 0.95)
	node(a, "stats.traffic_bytes_24h", 45000)
	node(a, "stats.traffic_bytes_30d", 47000)
	node(a, "stats.uptime_30d", round4(uptimeA))
	node(b, "stats.measurements_24h", 0)
	node(b, "stats.measurements_30d", 100)
	node(b, "stats.success_rate_30d", 1)
	node(b, "stats.traffic_bytes_24h", 0)
	node(b, "stats.traffic_bytes_30d", 200)
	node(b, "stats.uptime_30d", 1)

	// What the score read from the heartbeat history.
	type hist struct {
		Up30, Stability *float32
		Interruptions   *int32
		Days            *int32
		Agreement       *float32
		M30             int64
		SR              *float32
		Bytes           int64
	}
	read := func(id string) hist {
		var h hist
		err := w.pool.QueryRow(context.Background(), `SELECT uptime_30d, heartbeat_stability, interruptions_30d, uptime_days_90, agreement,
			measurements_30d, success_rate_30d, traffic_bytes_30d FROM node_contributions WHERE node_id = $1::uuid`, id).
			Scan(&h.Up30, &h.Stability, &h.Interruptions, &h.Days, &h.Agreement, &h.M30, &h.SR, &h.Bytes)
		if err != nil {
			t.Fatalf("read contribution: %v", err)
		}
		return h
	}
	closeTo := func(what string, got *float32, want float64) {
		t.Helper()
		if got == nil || math.Abs(float64(*got)-want) > 1e-4 {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}
	days := 3
	if slotsToday == 0 {
		days = 2
	}
	ha := read(a)
	closeTo("uptime of a", ha.Up30, uptimeA)
	closeTo("heartbeat stability of a", ha.Stability, 1-float64(lateA)/float64(hbA))
	if lateA != 1 || ha.Interruptions == nil || *ha.Interruptions != 1 || ha.Days == nil || int(*ha.Days) != days {
		t.Errorf("node a: late %d, interruptions %v, days %v (want 1, 1, %d)", lateA, ha.Interruptions, ha.Days, days)
	}
	if ha.M30 != 500 || ha.Bytes != 47000 {
		t.Errorf("node a: measurements %d, bytes %d", ha.M30, ha.Bytes)
	}
	closeTo("success rate of a", ha.SR, 0.95)
	// Agreement: a succeeds on 95 %, the three nodes together on
	// (285+400+100)/800 = 98.125 % of the same targets.
	// 1 - (0.98125 - 0.95 - 0.02) / 0.10 = 0.8875.
	closeTo("agreement of a", ha.Agreement, 0.8875)
	hb := read(b)
	closeTo("uptime of b", hb.Up30, 1)
	closeTo("heartbeat stability of b", hb.Stability, 1-float64(lateB)/float64(hbB))
	if hb.Interruptions == nil || *hb.Interruptions != 0 {
		t.Errorf("node b: interruptions %v", hb.Interruptions)
	}
	// b has no results inside the agreement window: unknown, not zero or one.
	if hb.Agreement != nil {
		t.Errorf("agreement of b = %v, want null", *hb.Agreement)
	}
	closeTo("agreement of c", read(c).Agreement, 1)

	// A node that never reported anything: heartbeat history says "down", and
	// the measurement numbers are unknown.
	dashBob := w.call("GET", "/api/v1/me/contributor", nil, asUser(bob)).want(200).obj()
	if v := at(t, dashBob, "nodes.0.stats.measurements_30d"); v != nil {
		t.Errorf("measurements of a node without results = %v, want null", v)
	}
	if v := at(t, dashBob, "totals.measurements_30d"); v != nil {
		t.Errorf("total of an operator without results = %v, want null", v)
	}
	if hs := read(silent); hs.Up30 == nil || *hs.Up30 != 0 || hs.Stability != nil || hs.SR != nil || hs.M30 != 0 {
		t.Errorf("silent node: %+v", hs)
	}

	// Daily history: today and yesterday come from the rollup.
	perDay := map[string]float64{}
	for _, m := range batches[:3] {
		perDay[dayOf(m.At).Format(dayFormat)] += float64(m.Rows)
	}
	for _, s := range at(t, dash, "history").([]any) {
		if str(t, s, "key") != "measurements" {
			continue
		}
		pts := at(t, s, "points").([]any)
		if len(pts) != 90 {
			t.Fatalf("%d points in the history", len(pts))
		}
		for _, p := range pts[88:] {
			dayKey := str(t, p, "t")[:10]
			got, _ := at(t, p, "v").(float64)
			if got != perDay[dayKey] {
				t.Errorf("history %s = %v, want %v", dayKey, at(t, p, "v"), perDay[dayKey])
			}
		}
		// Days before the first run are unknown.
		if at(t, pts[0], "v") != nil {
			t.Errorf("history of 89 days ago = %v, want null", at(t, pts[0], "v"))
		}
	}

	// Node detail with its own history, and the overview total.
	detail := w.call("GET", "/api/v1/me/contributor/nodes/"+a, nil, asUser(alice)).want(200).obj()
	if len(at(t, detail, "history").([]any)) < 2 {
		t.Errorf("node history: %v", at(t, detail, "history"))
	}
	overview := w.call("GET", "/api/v1/community", nil).want(200).obj()
	// The overview counts the measurements of community nodes only.
	if got := num(t, overview, "totals.measurements_30d"); got != m30 {
		t.Errorf("overview measurements_30d = %v, want %d", got, m30)
	}

	// A second run reads the same history and arrives at the same values.
	w.recompute()
	closeTo("uptime of a after the second run", read(a).Up30, uptimeA)
	closeTo("agreement of a after the second run", read(a).Agreement, 0.8875)
}
