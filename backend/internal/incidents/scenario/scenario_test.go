package scenario

import (
	"context"
	"math"
	"net/netip"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestWorldComposition(t *testing.T) {
	w := NewWorld(1)
	if len(w.Nodes) != 40 {
		t.Fatalf("nodes = %d, want 40", len(w.Nodes))
	}
	if got := len(ASNs(w.AllNodes())); got != 12 {
		t.Errorf("ASNs = %d, want 12", got)
	}
	if got := len(Countries(w.AllNodes())); got != 8 {
		t.Errorf("countries = %d, want 8", got)
	}
	if got := len(w.NodesInASN(3320)); got != 5 {
		t.Errorf("AS3320 nodes = %d, want 5", got)
	}
	if got := len(ASNs(w.NodesInCountry("DE"))); got < 3 {
		t.Errorf("ASNs in DE = %d, want at least 3", got)
	}
	for _, asn := range ASNs(w.AllNodes()) {
		if n := len(w.NodesInASN(asn)); n < 2 || n > 5 {
			t.Errorf("AS%d has %d nodes, want 2 to 5", asn, n)
		}
	}
	if got := len(w.NodesWithIPv6()); got != 28 {
		t.Errorf("IPv6 nodes = %d, want 28", got)
	}
	names, publicIDs, ids := map[string]bool{}, map[string]bool{}, map[uuid.UUID]bool{}
	prefixes := map[netip.Prefix]bool{}
	for _, n := range w.Nodes {
		names[n.Name], publicIDs[n.PublicID], ids[n.ID] = true, true, true
		prefixes[netip.PrefixFrom(n.IPv4, 24).Masked()] = true
		if n.Trust != "trusted" || n.Status != "online" || n.Quality != 100 {
			t.Errorf("node %s: unexpected defaults %+v", n.Name, n)
		}
	}
	if len(names) != 40 || len(publicIDs) != 40 || len(ids) != 40 || len(prefixes) != 40 {
		t.Errorf("not unique: names %d, public ids %d, ids %d, /24s %d", len(names), len(publicIDs), len(ids), len(prefixes))
	}

	if len(w.Targets) != 10 {
		t.Fatalf("targets = %d, want 10", len(w.Targets))
	}
	targetASNs := map[uint32]bool{}
	categories := map[string]int{}
	for _, tg := range w.Targets {
		targetASNs[tg.ASN] = true
		categories[tg.Category]++
		if tg.ProviderSlug != "" && w.Provider(tg.ProviderSlug) == nil {
			t.Errorf("target %s: unknown provider %s", tg.Slug, tg.ProviderSlug)
		}
	}
	if len(targetASNs) < 6 {
		t.Errorf("target ASNs = %d, want at least 6", len(targetASNs))
	}
	if categories["dns_resolver"] != 3 || categories["cloud"] != 3 || categories["cdn"] != 1 || categories["service"] != 2 || categories["reference"] != 1 {
		t.Errorf("categories = %v", categories)
	}
	if q := w.Target("quad9-dns"); q == nil || q.Priority != 80 || !q.IPv6 || q.Name != "Quad9" {
		t.Errorf("quad9-dns = %+v", q)
	}

	other := NewWorld(1)
	if other.Nodes[7].ID != w.Nodes[7].ID || other.Targets[3].ID != w.Targets[3].ID {
		t.Error("same seed gives different IDs")
	}
	if NewWorld(2).Nodes[7].ID == w.Nodes[7].ID {
		t.Error("different seeds give the same IDs")
	}
}

func TestPickNodes(t *testing.T) {
	w := NewWorld(1)
	tests := []struct {
		share   float64
		minASNs int
		want    int
		asns    int
	}{
		{0.7, 6, 28, 12},
		{0.5, 3, 20, 10},
		{0.1, 4, 4, 4},
		{1, 1, 40, 12},
		{0.025, 1, 1, 1},
	}
	for _, tc := range tests {
		got := w.PickNodes(tc.share, tc.minASNs)
		if len(got) != tc.want {
			t.Errorf("PickNodes(%v, %d) = %d nodes, want %d", tc.share, tc.minASNs, len(got), tc.want)
		}
		if n := len(ASNs(got)); n < tc.minASNs || n < tc.asns {
			t.Errorf("PickNodes(%v, %d) covers %d ASNs, want at least %d", tc.share, tc.minASNs, n, tc.asns)
		}
		again := w.PickNodes(tc.share, tc.minASNs)
		for i := range got {
			if got[i] != again[i] {
				t.Errorf("PickNodes(%v, %d) is not deterministic", tc.share, tc.minASNs)
				break
			}
		}
	}
	if got := w.PickNodes(0, 3); got != nil {
		t.Errorf("PickNodes(0) = %d nodes", len(got))
	}
}

func scalar[T any](t *testing.T, conn driver.Conn, query string, args ...any) T {
	t.Helper()
	var v T
	if err := conn.QueryRow(context.Background(), query, args...).Scan(&v); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return v
}

func TestSeedAndWrite(t *testing.T) {
	pool := testdb.Postgres(t)
	conn := testdb.ClickHouse(t)
	ctx := context.Background()
	if err := FreezeTTL(ctx, conn); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	w := NewWorld(42)
	if err := w.Seed(ctx, pool, now); err != nil {
		t.Fatal(err)
	}

	var nodes, asns, countries, telekom, ipv6, targets, providers, systems int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT asn), count(DISTINCT country),
			count(*) FILTER (WHERE asn = 3320), count(*) FILTER (WHERE has_ipv6),
			(SELECT count(*) FROM targets WHERE status = 'approved' AND enabled),
			(SELECT count(*) FROM providers), (SELECT count(*) FROM autonomous_systems)
		FROM nodes WHERE status = 'online' AND trust_level = 'trusted' AND approved_at IS NOT NULL
			AND masklen(prefix_v4) = 24 AND ipv4 << prefix_v4`).Scan(&nodes, &asns, &countries, &telekom, &ipv6, &targets, &providers, &systems); err != nil {
		t.Fatal(err)
	}
	if nodes != 40 || asns != 12 || countries != 8 || telekom != 5 || ipv6 != 28 || targets != 10 || providers != 7 {
		t.Fatalf("postgres: nodes %d, asns %d, countries %d, AS3320 %d, ipv6 %d, targets %d, providers %d",
			nodes, asns, countries, telekom, ipv6, targets, providers)
	}
	if want := 12 + 10 + len(TransitASNs); systems != want {
		t.Errorf("autonomous_systems = %d, want %d", systems, want)
	}
	if got := w.Nodes[0].RegisteredAt; !got.Equal(now.Add(-defaultAge)) {
		t.Errorf("RegisteredAt = %s", got)
	}

	from, to := now.Add(-2*time.Hour), now
	quad9 := w.Target("quad9-dns")
	failing := w.PickNodes(0.7, 6)
	failFrom, failTo := now.Add(-40*time.Minute), now.Add(-10*time.Minute)
	dropFrom := now.Add(-20 * time.Minute)
	games := w.Target("example-games")
	opts := Options{Effects: []Effect{
		{Selector: Selector{Targets: []uuid.UUID{quad9.ID}, Nodes: w.NodeIDs(failing), From: failFrom, To: failTo},
			FailProbability: 1, ErrorClass: "dns_servfail"},
		{Selector: Selector{ASNs: []uint32{3320}, From: dropFrom}, Drop: true},
		{Selector: Selector{Targets: []uuid.UUID{games.ID}, From: failFrom, To: failTo}, LatencyFactor: 1.8},
	}}

	started := time.Now()
	rows, err := w.Write(ctx, conn, from, to, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %d rows in %s", rows, time.Since(started))

	// 28 nodes with 16 series, 12 nodes with 12 series, 120 minutes, minus
	// the dropped rows of AS3320 (4 nodes with IPv6, 1 without, 20 minutes).
	if want := (28*16+12*12)*120 - (4*16+12)*20; rows != want {
		t.Errorf("rows = %d, want %d", rows, want)
	}
	if got := scalar[uint64](t, conn, `SELECT count() FROM measurements`); got != uint64(rows) {
		t.Errorf("measurements = %d, want %d", got, rows)
	}
	okRaw := scalar[uint64](t, conn, `SELECT countIf(success = 1) FROM measurements`)
	var aggTotal, aggOK uint64
	if err := conn.QueryRow(ctx, `SELECT countMerge(total), countIfMerge(ok) FROM agg_1m`).Scan(&aggTotal, &aggOK); err != nil {
		t.Fatal(err)
	}
	if aggTotal != uint64(rows) || aggOK != okRaw {
		t.Errorf("agg_1m: total %d ok %d, want %d and %d", aggTotal, aggOK, rows, okRaw)
	}
	var perTotal, perOK uint64
	if err := conn.QueryRow(ctx, `SELECT sum(total), sum(ok) FROM agg_perspective_1m`).Scan(&perTotal, &perOK); err != nil {
		t.Fatal(err)
	}
	if perTotal != uint64(rows) || perOK != okRaw {
		t.Errorf("agg_perspective_1m: total %d ok %d, want %d and %d", perTotal, perOK, rows, okRaw)
	}
	if got := scalar[uint64](t, conn, `SELECT countMerge(total) FROM agg_1h`); got != uint64(rows) {
		t.Errorf("agg_1h total = %d, want %d", got, rows)
	}

	// The failure effect hits exactly the selected rows.
	failingIDs := w.NodeIDs(failing)
	servfail := scalar[uint64](t, conn, `SELECT count() FROM measurements WHERE error_class = 'dns_servfail'`)
	inScope := scalar[uint64](t, conn, `SELECT count() FROM measurements
		WHERE target_id = ? AND node_id IN (?) AND started_at >= ? AND started_at < ?`, quad9.ID, failingIDs, failFrom, failTo)
	inScopeFailed := scalar[uint64](t, conn, `SELECT count() FROM measurements
		WHERE target_id = ? AND node_id IN (?) AND started_at >= ? AND started_at < ?
			AND success = 0 AND error_class = 'dns_servfail' AND isNull(latency_ms) AND dns_rcode = 'SERVFAIL'`,
		quad9.ID, failingIDs, failFrom, failTo)
	if servfail == 0 || servfail != inScope || inScopeFailed != inScope {
		t.Errorf("dns_servfail rows %d, rows in scope %d, failed in scope %d", servfail, inScope, inScopeFailed)
	}

	// Outside the effect there is only noise.
	var otherTotal, otherFailed, otherClasses uint64
	if err := conn.QueryRow(ctx, `SELECT count(), countIf(success = 0),
			countIf(success = 0 AND error_class NOT IN ('timeout', 'dns_timeout'))
		FROM measurements WHERE error_class != 'dns_servfail'`).Scan(&otherTotal, &otherFailed, &otherClasses); err != nil {
		t.Fatal(err)
	}
	if rate := float64(otherFailed) / float64(otherTotal); rate < 0.003 || rate > 0.008 || otherClasses != 0 {
		t.Errorf("noise: %d of %d failed (%.4f), %d with an unexpected class", otherFailed, otherTotal, rate, otherClasses)
	}

	// The drop effect removes the rows of AS3320 from its start on.
	if got := scalar[uint64](t, conn, `SELECT count() FROM measurements WHERE node_asn = 3320 AND started_at >= ?`, dropFrom); got != 0 {
		t.Errorf("AS3320 rows after the drop = %d", got)
	}
	if got := scalar[uint64](t, conn, `SELECT count() FROM measurements WHERE node_asn = 3320 AND started_at < ?`, dropFrom); got != (4*16+12)*100 {
		t.Errorf("AS3320 rows before the drop = %d, want %d", got, (4*16+12)*100)
	}

	// Latency: +80 % inside the window, unchanged outside.
	var inside, outside float64
	if err := conn.QueryRow(ctx, `SELECT avgIf(latency_ms, started_at >= ? AND started_at < ?),
			avgIf(latency_ms, started_at < ? OR started_at >= ?)
		FROM measurements WHERE target_id = ? AND node_country = 'DE'`, failFrom, failTo, failFrom, failTo, games.ID).Scan(&inside, &outside); err != nil {
		t.Fatal(err)
	}
	if ratio := inside / outside; math.Abs(ratio-1.8) > 0.05 {
		t.Errorf("latency ratio = %.3f (inside %.1f ms, outside %.1f ms), want 1.8", ratio, inside, outside)
	}
	if outside < 30 || outside > 42 {
		t.Errorf("baseline latency of example-games from DE = %.1f ms", outside)
	}

	// Column basics.
	var badTimes, badQuality, pingNoLoss, nonPingLoss, zeroJobs uint64
	if err := conn.QueryRow(ctx, `SELECT
			countIf(received_at < started_at + INTERVAL 5 SECOND OR received_at > started_at + INTERVAL 20 SECOND OR scheduled_at != started_at),
			countIf(quality != 100 OR node_trust != 'trusted' OR node_ownership != 'platform'),
			countIf(type = 'ping' AND isNull(loss_pct)),
			countIf(type != 'ping' AND isNotNull(loss_pct)),
			countIf(job_id = toUUID('00000000-0000-0000-0000-000000000000'))
		FROM measurements`).Scan(&badTimes, &badQuality, &pingNoLoss, &nonPingLoss, &zeroJobs); err != nil {
		t.Fatal(err)
	}
	if badTimes != 0 || badQuality != 0 || pingNoLoss != 0 || nonPingLoss != 0 || zeroJobs != uint64(rows) {
		t.Errorf("columns: bad times %d, bad quality %d, pings without loss %d, loss on other types %d, rows without job %d",
			badTimes, badQuality, pingNoLoss, nonPingLoss, zeroJobs)
	}
	if got := scalar[uint64](t, conn, `SELECT uniqExact(node_id, target_id, type, ip_version) FROM measurements`); got != 28*16+12*12 {
		t.Errorf("series = %d, want %d", got, 28*16+12*12)
	}

	// Determinism: the same call writes the same rows again, and two
	// adjacent calls write what one call over the whole range writes.
	failedBefore := scalar[uint64](t, conn, `SELECT countIf(success = 0) FROM measurements`)
	if again, err := w.Write(ctx, conn, from, to, opts); err != nil || again != rows {
		t.Fatalf("second write: %d rows, %v", again, err)
	}
	mid := from.Add(47*time.Minute + 13*time.Second)
	first, err := w.Write(ctx, conn, from, mid, opts)
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.Write(ctx, conn, mid, to, opts)
	if err != nil {
		t.Fatal(err)
	}
	if first+second != rows {
		t.Errorf("split write: %d + %d rows, want %d", first, second, rows)
	}
	var count, distinct, failedAfter uint64
	if err := conn.QueryRow(ctx, `SELECT count(), uniqExact(result_id), countIf(success = 0) FROM measurements`).Scan(&count, &distinct, &failedAfter); err != nil {
		t.Fatal(err)
	}
	if count != 3*uint64(rows) || distinct != uint64(rows) || failedAfter != 3*failedBefore {
		t.Errorf("after three writes: %d rows, %d distinct results, %d failures, want %d, %d, %d",
			count, distinct, failedAfter, 3*rows, rows, 3*failedBefore)
	}

	// Diagnostic job results carry the job ID and stay out of the
	// perspective rollup.
	jobID := uuid.MustParse("018f0000-0000-7000-8000-000000000001")
	three := w.NodesInASN(24940)[:3]
	jobRows, err := w.Write(ctx, conn, now.Add(-5*time.Minute), now, Options{
		JobID: jobID,
		Only:  &Selector{Nodes: w.NodeIDs(three), Targets: []uuid.UUID{quad9.ID}, IPVersion: 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	if jobRows != 3*5 {
		t.Errorf("job rows = %d, want 15", jobRows)
	}
	if got := scalar[uint64](t, conn, `SELECT count() FROM measurements WHERE job_id = ?`, jobID); got != uint64(jobRows) {
		t.Errorf("rows with job id = %d, want %d", got, jobRows)
	}
	if got := scalar[uint64](t, conn, `SELECT sum(total) FROM agg_perspective_1m`); got != 3*uint64(rows) {
		t.Errorf("agg_perspective_1m after job results = %d, want %d", got, 3*rows)
	}
	if got := scalar[uint64](t, conn, `SELECT uniqExact(result_id) FROM measurements`); got != uint64(rows+jobRows) {
		t.Errorf("job results reuse result ids: %d distinct, want %d", got, rows+jobRows)
	}
}

func TestQualityAndTrust(t *testing.T) {
	conn := testdb.ClickHouse(t)
	ctx := context.Background()
	if err := FreezeTTL(ctx, conn); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	w := NewWorld(7)
	low := w.NodesInASN(1136)
	for _, n := range low {
		n.Trust = "reduced"
		n.Quality = 40
	}
	zero := uint8(0)
	rows, err := w.Write(ctx, conn, now.Add(-10*time.Minute), now, Options{
		NoiseFailRate: -1,
		Effects:       []Effect{{Selector: Selector{ASNs: []uint32{1221}}, Quality: &zero}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var reduced, q40, q0, failed uint64
	if err := conn.QueryRow(ctx, `SELECT countIf(node_trust = 'reduced'), countIf(quality = 40), countIf(quality = 0), countIf(success = 0)
		FROM measurements`).Scan(&reduced, &q40, &q0, &failed); err != nil {
		t.Fatal(err)
	}
	perNode := func(nodes []*Node) uint64 {
		var n uint64
		for _, node := range nodes {
			if node.HasIPv6 {
				n += 16 * 10
			} else {
				n += 12 * 10
			}
		}
		return n
	}
	if reduced != perNode(low) || q40 != perNode(low) || q0 != perNode(w.NodesInASN(1221)) || failed != 0 {
		t.Errorf("reduced %d, quality 40 %d (want %d), quality 0 %d (want %d), failed %d",
			reduced, q40, perNode(low), q0, perNode(w.NodesInASN(1221)), failed)
	}
	// Rows below quality 50 stay out of agg_1m and go to the lq counters of
	// the perspective rollup.
	lowRows := q40 + q0
	if got := scalar[uint64](t, conn, `SELECT countMerge(total) FROM agg_1m`); got != uint64(rows)-lowRows {
		t.Errorf("agg_1m total = %d, want %d", got, uint64(rows)-lowRows)
	}
	var total, lq uint64
	if err := conn.QueryRow(ctx, `SELECT sum(total), sum(lq_total) FROM agg_perspective_1m`).Scan(&total, &lq); err != nil {
		t.Fatal(err)
	}
	if total != uint64(rows)-lowRows || lq != lowRows {
		t.Errorf("agg_perspective_1m: total %d, lq_total %d, want %d and %d", total, lq, uint64(rows)-lowRows, lowRows)
	}
}

func TestTraceroutes(t *testing.T) {
	conn := testdb.ClickHouse(t)
	ctx := context.Background()
	if err := FreezeTTL(ctx, conn); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	w := NewWorld(42)
	quad9 := w.Target("quad9-dns")
	changeAt := now.Add(-30 * time.Minute)
	detour := func(n *Node, tg *Target, _ uint8, at time.Time) []uint32 {
		if tg.ID == quad9.ID && n.Country == "DE" && !at.Before(changeAt) {
			return []uint32{n.ASN, 6939, tg.ASN}
		}
		return nil
	}
	rows, err := w.WriteTraceroutes(ctx, conn, now.Add(-2*time.Hour), now, 15*time.Minute, uuid.Nil, detour)
	if err != nil {
		t.Fatal(err)
	}
	// 10 targets over IPv4 from 40 nodes, 4 of them also over IPv6 from 28 nodes.
	pairs := 40*10 + 28*4
	if rows != pairs*8 {
		t.Errorf("rows = %d, want %d", rows, pairs*8)
	}
	var count, pairCount, maxHashes, changedPairs uint64
	if err := conn.QueryRow(ctx, `SELECT sum(c), count(), max(h), countIf(h > 1) FROM (
			SELECT count() AS c, uniqExact(as_path_hash) AS h FROM traceroutes GROUP BY node_id, target_id, ip_version)`).
		Scan(&count, &pairCount, &maxHashes, &changedPairs); err != nil {
		t.Fatal(err)
	}
	de := w.NodesInCountry("DE")
	wantChanged := len(de)
	for _, n := range de {
		if n.HasIPv6 {
			wantChanged++
		}
	}
	if count != uint64(rows) || pairCount != uint64(pairs) || maxHashes != 2 || changedPairs != uint64(wantChanged) {
		t.Errorf("traceroutes: %d rows, %d pairs, max %d hashes per pair, %d changed pairs (want %d)",
			count, pairCount, maxHashes, changedPairs, wantChanged)
	}

	n := w.Node("DE-FRA-RES-001")
	var before, after string
	var asPath []uint32
	if err := conn.QueryRow(ctx, `SELECT anyIf(as_path_hash, started_at < ?), anyIf(as_path_hash, started_at >= ?), argMax(as_path, started_at)
		FROM traceroutes WHERE node_id = ? AND target_id = ? AND ip_version = 4`, changeAt, changeAt, n.ID, quad9.ID).Scan(&before, &after, &asPath); err != nil {
		t.Fatal(err)
	}
	if before != ASPathHash(w.DefaultPath(n, quad9, 4)) || after != ASPathHash([]uint32{3320, 6939, 19281}) {
		t.Errorf("hashes before %s after %s", before, after)
	}
	if len(asPath) != 3 || asPath[0] != 3320 || asPath[1] != 6939 || asPath[2] != 19281 {
		t.Errorf("as_path = %v", asPath)
	}

	jobID := uuid.MustParse("018f0000-0000-7000-8000-000000000002")
	jobRows, err := w.WriteTraceroutes(ctx, conn, now.Add(-15*time.Minute), now, 15*time.Minute, jobID, nil,
		Selector{Targets: []uuid.UUID{quad9.ID}, ASNs: []uint32{3320}, IPVersion: 4})
	if err != nil {
		t.Fatal(err)
	}
	if jobRows != 5 {
		t.Errorf("job traceroutes = %d, want 5", jobRows)
	}
	if got := scalar[uint64](t, conn, `SELECT count() FROM traceroutes WHERE job_id = ?`, jobID); got != 5 {
		t.Errorf("traceroutes with job id = %d, want 5", got)
	}
}

func TestHistorySpeedAndOldRows(t *testing.T) {
	if testing.Short() {
		t.Skip("writes three weeks of history")
	}
	conn := testdb.ClickHouse(t)
	ctx := context.Background()
	if err := FreezeTTL(ctx, conn); err != nil {
		t.Fatal(err)
	}
	// Far older than every TTL of the schema: the rows must survive a
	// forced merge because TTL merges are stopped.
	now := time.Date(2025, 3, 3, 12, 0, 0, 0, time.UTC)
	w := NewWorld(42)
	started := time.Now()
	rows, err := w.Write(ctx, conn, now.Add(-21*24*time.Hour), now, Options{Interval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(started)
	t.Logf("history: %d rows in %s (%.0f rows/s)", rows, took, float64(rows)/took.Seconds())
	if want := (28*16 + 12*12) * 21 * 24; rows != want {
		t.Errorf("rows = %d, want %d", rows, want)
	}
	for _, table := range []string{"measurements", "agg_perspective_1m", "agg_1m"} {
		if err := conn.Exec(ctx, "OPTIMIZE TABLE "+table+" FINAL"); err != nil {
			t.Fatalf("optimize %s: %v", table, err)
		}
	}
	if got := scalar[uint64](t, conn, `SELECT count() FROM measurements`); got != uint64(rows) {
		t.Errorf("measurements after merge = %d, want %d", got, rows)
	}
	if got := scalar[uint64](t, conn, `SELECT sum(total) FROM agg_perspective_1m`); got != uint64(rows) {
		t.Errorf("agg_perspective_1m after merge = %d, want %d", got, rows)
	}
	var total uint64
	var buckets uint64
	if err := conn.QueryRow(ctx, `SELECT countMerge(total), uniqExact(bucket) FROM agg_1h`).Scan(&total, &buckets); err != nil {
		t.Fatal(err)
	}
	if total != uint64(rows) || buckets != 21*24 {
		t.Errorf("agg_1h: total %d in %d buckets, want %d in %d", total, buckets, rows, 21*24)
	}
}
