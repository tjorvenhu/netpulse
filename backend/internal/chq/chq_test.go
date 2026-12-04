package chq_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestPickResolution(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		span time.Duration
		ago  time.Duration // how long ago the window ended
		want chq.Resolution
	}{
		{time.Hour, 0, chq.Res1m},
		{6 * time.Hour, 0, chq.Res1m},
		{24 * time.Hour, 0, chq.Res5m},
		{7 * 24 * time.Hour, 0, chq.Res1h},
		{30 * 24 * time.Hour, 0, chq.Res1d},
		{90 * 24 * time.Hour, 0, chq.Res1d},
		{time.Hour, 45 * 24 * time.Hour, chq.Res5m},  // older than the 1 m retention
		{time.Hour, 200 * 24 * time.Hour, chq.Res1h}, // older than the 5 m retention
	}
	for _, tc := range cases {
		to := now.Add(-tc.ago)
		got := chq.Pick(to.Add(-tc.span), to, now, chq.MaxPoints)
		if got != tc.want {
			t.Errorf("span %s ending %s ago: got %s, want %s", tc.span, tc.ago, got, tc.want)
		}
		if n := int(tc.span / got.Step()); n > chq.MaxPoints {
			t.Errorf("span %s at %s gives %d points", tc.span, got, n)
		}
	}
}

func TestHonestyThresholds(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	states := []struct {
		name        string
		total       uint64
		rate, loss  *float64
		nodes, asns int
		want        string
	}{
		{"no measurements", 0, nil, nil, 0, 0, contract.StateUnknown},
		{"two nodes", 500, f(1), nil, 2, 2, contract.StateInsufficient},
		{"one network", 500, f(0.2), nil, 9, 1, contract.StateInsufficient},
		{"healthy", 500, f(0.99), f(0.1), 12, 6, contract.StateOperational},
		{"degraded by success", 500, f(0.9), nil, 12, 6, contract.StateDegraded},
		{"degraded by loss", 500, f(0.99), f(12), 12, 6, contract.StateDegraded},
		{"outage", 500, f(0.31), nil, 12, 6, contract.StateOutage},
	}
	for _, s := range states {
		if got := chq.StateOf(s.total, s.rate, s.loss, s.nodes, s.asns); got != s.want {
			t.Errorf("%s: got %s, want %s", s.name, got, s.want)
		}
	}
	for _, c := range []struct {
		nodes, asns int
		want        string
	}{{0, 0, "insufficient"}, {2, 2, "insufficient"}, {5, 1, "insufficient"}, {3, 2, "limited"}, {9, 9, "limited"}, {10, 4, "limited"}, {10, 5, "enough"}} {
		if got := chq.CoverageOf(c.nodes, c.asns, 1).Level; got != c.want {
			t.Errorf("coverage %d nodes %d asns: got %s, want %s", c.nodes, c.asns, got, c.want)
		}
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		age  time.Duration
		want string
	}{{30 * time.Second, "live"}, {5 * time.Minute, "delayed"}, {time.Hour, "stale"}} {
		at := now.Add(-c.age)
		if got := chq.FreshnessOf(now, &at); got.State != c.want || got.LagSec == nil || *got.LagSec != int64(c.age.Seconds()) {
			t.Errorf("freshness at %s: %+v", c.age, got)
		}
	}
	if got := chq.FreshnessOf(now, nil); got.State != "no_data" || got.LagSec != nil || got.NewestDataAt != nil {
		t.Errorf("no data: %+v", got)
	}
}

func TestFill(t *testing.T) {
	from := time.Date(2026, 6, 1, 12, 0, 30, 0, time.UTC)
	v := 5.0
	pts := chq.Fill(from, from.Add(5*time.Minute), chq.Res1m, map[int64]*float64{from.Truncate(time.Minute).Add(2 * time.Minute).Unix(): &v})
	if len(pts) != 6 {
		t.Fatalf("%d points", len(pts))
	}
	for i, p := range pts {
		if (p.V != nil) != (i == 2) {
			t.Fatalf("point %d: %v (a bucket without data must be null, never 0)", i, p.V)
		}
	}
}

func TestNotConnected(t *testing.T) {
	c := chq.New(nil, chq.PublicLimits)
	_, err := c.Aggregate(context.Background(), chq.Query{Res: chq.Res1m, From: time.Now().Add(-time.Hour), To: time.Now()})
	var he *httpx.Error
	if !errors.As(err, &he) || he.Code != "unavailable" {
		t.Fatalf("want 503 unavailable, got %v", err)
	}
}

func TestRollupQueries(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Postgres(t)
	conn := testdb.ClickHouse(t)
	now := time.Now().UTC().Truncate(time.Second)
	w := testworld.Seed(t, pool, conn, now)
	c := chq.New(conn, chq.PublicLimits)
	from := now.Add(-time.Hour)

	if w.Measurements < 3000 {
		t.Fatalf("fixture has only %d measurements", w.Measurements)
	}
	// Whole platform, last hour.
	all, err := c.One(ctx, chq.Res1m, from, now, chq.Filter{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if all.Total == 0 || all.OK >= all.Total || all.P50 == nil || all.P95 == nil || *all.P50 > *all.P95 || all.Nodes < 15 || all.ASNs < 8 || all.Countries != 5 {
		t.Fatalf("platform aggregate: %+v", all)
	}
	if all.Errors["timeout"] == 0 || all.Errors[""] != 0 {
		t.Fatalf("error classes: %v", all.Errors)
	}
	if all.Coverage().Level != contract.CoverageEnough {
		t.Fatalf("coverage: %+v", all.Coverage())
	}

	// Quad9 from Germany is failing, from France it is not.
	quad9 := w.Target("quad9-dns").ID
	de, err := c.One(ctx, chq.Res1m, from, now, chq.Filter{Targets: []uuid.UUID{quad9}, Countries: []string{"DE"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	fr, err := c.One(ctx, chq.Res1m, from, now, chq.Filter{Targets: []uuid.UUID{quad9}, Countries: []string{"FR"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if de.State() != contract.StateOutage || *de.SuccessRate() > 0.5 || de.LossPct == nil || *de.LossPct < 50 {
		t.Fatalf("Quad9 from DE: %+v state %s", de, de.State())
	}
	if fr.State() != contract.StateOperational {
		t.Fatalf("Quad9 from FR: %+v state %s", fr, fr.State())
	}
	// One node in Brazil: numbers exist, the state is insufficient_data.
	br, err := c.One(ctx, chq.Res1m, from, now, chq.Filter{Countries: []string{"BR"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if br.Total == 0 || br.Nodes != 1 || br.State() != contract.StateInsufficient || br.Coverage().Level != contract.CoverageInsufficient {
		t.Fatalf("BR: %+v state %s", br, br.State())
	}
	// A country without nodes: one all-zero row, state unknown, latency null.
	xx, err := c.One(ctx, chq.Res1m, from, now, chq.Filter{Countries: []string{"ZZ"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if xx.Total != 0 || xx.P50 != nil || xx.LossPct != nil || xx.SuccessRate() != nil || xx.State() != contract.StateUnknown {
		t.Fatalf("empty aggregate must be unknown with null values: %+v", xx)
	}

	// Grouping, ordering, filters on every dimension.
	byCountry, err := c.Aggregate(ctx, chq.Query{Res: chq.Res1m, From: from, To: now, GroupBy: []chq.Dim{chq.DimCountry}, Order: chq.OrderNodesDesc})
	if err != nil {
		t.Fatal(err)
	}
	if len(byCountry) != 5 || byCountry[0].Country != "DE" || byCountry[0].Nodes < byCountry[4].Nodes {
		t.Fatalf("by country: %+v", byCountry)
	}
	series, err := c.Aggregate(ctx, chq.Query{Res: chq.Res5m, From: from, To: now, GroupBy: []chq.Dim{chq.DimTime, chq.DimType},
		Filter: chq.Filter{Types: []string{"dns"}, ASNs: []uint32{3320, 3215}, IPVersion: 4}})
	if err != nil {
		t.Fatal(err)
	}
	// The fixture measures every 5 minutes from now-30s backwards, every
	// third sample of a dual-stack node over IPv6, and all nodes of AS3320
	// and AS3215 are dual-stack. Whether the oldest bucket of the hour
	// still starts after from depends on the second the test runs.
	want := 0
	for i := 0; i < 36; i++ {
		b := now.Add(-30*time.Second - time.Duration(i)*5*time.Minute).Truncate(5 * time.Minute)
		if i%3 != 0 && !b.Before(from) && b.Before(now) {
			want++
		}
	}
	if len(series) != want {
		t.Fatalf("time series has %d points, want %d", len(series), want)
	}
	for i, r := range series {
		if r.Type != "dns" || r.Time.IsZero() || (i > 0 && r.Time.Before(series[i-1].Time)) || r.Time.Before(from.Add(-5*time.Minute)) {
			t.Fatalf("series row %d: %+v", i, r)
		}
	}
	limited, err := c.Aggregate(ctx, chq.Query{Res: chq.Res1m, From: from, To: now, GroupBy: []chq.Dim{chq.DimTarget, chq.DimASN}, Limit: 7})
	if err != nil || len(limited) != 7 {
		t.Fatalf("limit: %d rows, %v", len(limited), err)
	}
	if _, err := c.Aggregate(ctx, chq.Query{Res: chq.Res1m, From: from, To: now, GroupBy: []chq.Dim{"node_id; DROP TABLE measurements"}}); err == nil {
		t.Fatal("an unknown dimension must be refused before any SQL is built")
	}
	// A filter value is data, not SQL.
	inj, err := c.One(ctx, chq.Res1m, from, now, chq.Filter{Countries: []string{"DE') OR 1=1 --"}}, false)
	if err != nil || inj.Total != 0 {
		t.Fatalf("injection attempt: %+v %v", inj, err)
	}

	// The daily rollup sees yesterday's slice as well.
	day, err := c.One(ctx, chq.Res1d, now.Add(-72*time.Hour), now.Add(time.Hour), chq.Filter{}, false)
	if err != nil || day.Total != uint64(w.Measurements) {
		t.Fatalf("daily rollup: %d of %d, %v", day.Total, w.Measurements, err)
	}

	// Throughput and freshness.
	g, err := c.Global(ctx, now.Add(-5*time.Minute), now.Add(time.Minute))
	if err != nil || g.Total == 0 || g.Nodes < 15 || g.Targets != 5 {
		t.Fatalf("global: %+v %v", g, err)
	}
	gs, err := c.GlobalSeries(ctx, from, now.Add(time.Minute), 5*time.Minute)
	if err != nil || len(gs) < 10 {
		t.Fatalf("global series: %d %v", len(gs), err)
	}
	fresh, err := c.Freshness(ctx, now)
	if err != nil || fresh.State != contract.FreshLive || fresh.LagSec == nil || *fresh.LagSec > 120 {
		t.Fatalf("freshness: %+v %v", fresh, err)
	}
	if stale, _ := c.Freshness(ctx, now.Add(30*time.Minute)); stale.State != contract.FreshStale {
		t.Fatalf("freshness half an hour later: %+v", stale)
	}

	// Caps: a client that may read only a handful of rows gets a validation
	// problem instead of an answer.
	tiny := c.With(chq.Limits{MaxExecutionTime: 5 * time.Second, MaxMemoryBytes: 1 << 30, MaxRowsToRead: 10, MaxResultRows: 10})
	_, err = tiny.Aggregate(ctx, chq.Query{Res: chq.Res1m, From: from, To: now, GroupBy: []chq.Dim{chq.DimTarget}})
	var he *httpx.Error
	if !errors.As(err, &he) || he.Code != "validation" {
		t.Fatalf("query over the row cap: want validation problem, got %v", err)
	}
}
