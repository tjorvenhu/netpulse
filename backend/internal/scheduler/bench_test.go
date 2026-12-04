package scheduler

import (
	"runtime"
	"testing"
	"time"
)

var largeWorld = worldSpec{Nodes: 10000, Countries: 45, ASNs: 800, Targets: 2000, Seed: 7}

// BenchmarkPlanLargeFirstRun plans 10,000 nodes against 2,000 targets from an
// empty state: every assignment is new.
func BenchmarkPlanLargeFirstRun(b *testing.B) {
	in := makeWorld(b, largeWorld)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out := Plan(in)
		b.ReportMetric(float64(out.Stats.Assignments), "assignments")
	}
}

// BenchmarkPlanLargeSteadyState is the usual run: the world has not changed
// and the plan must come out the same.
func BenchmarkPlanLargeSteadyState(b *testing.B) {
	in := makeWorld(b, largeWorld)
	in.Current = withIDs(Plan(in).Assignments)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out := Plan(in)
		if n := len(out.Diff.Added) + len(out.Diff.Removed) + len(out.Diff.Changed); n != 0 {
			b.Fatalf("steady state changed %d assignments", n)
		}
	}
}

func BenchmarkPlanStandardWorld(b *testing.B) {
	in := makeWorld(b, standardWorld)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Plan(in)
	}
}

// TestLargeWorld checks the invariants at scale and reports time and memory
// of one run. It is skipped with -short.
func TestLargeWorld(t *testing.T) {
	if testing.Short() {
		t.Skip("large world skipped with -short")
	}
	in := makeWorld(t, largeWorld)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	out := Plan(in)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	checkInvariants(t, &in, &out)
	t.Logf("10,000 nodes x 2,000 targets: %d pairs, %d assignments in %s, %.0f MiB allocated",
		out.Stats.Pairs, out.Stats.Assignments, elapsed.Round(time.Millisecond), float64(after.TotalAlloc-before.TotalAlloc)/(1<<20))
	if out.Stats.Assignments < 30000 {
		t.Fatalf("expected a large plan, got %d assignments", out.Stats.Assignments)
	}

	in.Current = withIDs(out.Assignments)
	start = time.Now()
	again := Plan(in)
	t.Logf("second run on its own result: %s", time.Since(start).Round(time.Millisecond))
	if d := again.Diff; len(d.Added)+len(d.Removed)+len(d.Changed) != 0 {
		t.Fatalf("second run is not stable: +%d -%d ~%d", len(d.Added), len(d.Removed), len(d.Changed))
	}
}
