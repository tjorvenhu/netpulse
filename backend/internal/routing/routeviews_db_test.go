package routing

import (
	"context"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// The read position survives a restart: a new reader continues after the
// last file instead of reading only the newest one, oldest first and within
// the catch-up bound, and the stored position never moves back.
func TestRouteViewsPositionSurvivesRestart(t *testing.T) {
	pg := testdb.Postgres(t)
	ctx := context.Background()
	arch := newFakeArchive(t)
	file := readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt.bz2")
	var names []string
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 12; i++ {
		n := "updates." + start.Add(time.Duration(i)*routeViewsFilePeriod).Format("20060102.1504") + ".bz2"
		names = append(names, n)
		arch.set(rvDir+n, file)
	}
	arch.set("/route-views2/bgpdata/2026.11/UPDATES/", listing())
	clock := newFakeClock(time.Date(2026, 12, 4, 10, 20, 0, 0, time.UTC))
	ingest := func(context.Context, *MRTRecord) error { return nil }
	reader := func() *routeViews {
		opt := routeViewsOptions(arch.URL)
		opt.RouteViewsMaxFilesPerPoll = 3
		opt.RouteViewsCatchUpFiles = 7
		return newRouteViews(opt, safedial.Policy{AllowHTTP: true, AllowPrivate: true}, pgRouteViewsPositions{pool: pg},
			"netpulse-test", testLogger(), clock)
	}
	stored := func() (name string, at time.Time) {
		t.Helper()
		if err := pg.QueryRow(ctx, `SELECT last_file, file_start FROM routing_archive_positions WHERE source = 'routeviews' AND collector = 'route-views2'`).
			Scan(&name, &at); err != nil {
			t.Fatal(err)
		}
		return name, at.UTC()
	}

	// First start: no position, only the newest complete file (10:00).
	arch.set(rvDir, listing(names...))
	first := reader()
	first.poll(ctx, ingest)
	if name, at := stored(); name != names[0] || !at.Equal(start) {
		t.Fatalf("after the first file: %s %s", name, at)
	}

	// The process stops. Two hours later a new process starts: eight files
	// are complete (10:15 to 12:00), the bound is seven, so 10:15 is skipped
	// and 10:30 to 12:00 are read oldest first, three per poll.
	clock.advance(2 * time.Hour)
	second := reader()
	if more := second.poll(ctx, ingest); !more {
		t.Error("first poll after the restart reported no backlog")
	}
	if n := second.filesSkipped.Load(); n != 1 {
		t.Errorf("skipped %d files, want 1", n)
	}
	if arch.count(rvDir+names[1]) != 0 || arch.count(rvDir+names[2]) != 1 || arch.count(rvDir+names[4]) != 1 || arch.count(rvDir+names[5]) != 0 {
		t.Error("first poll after the restart read the wrong files")
	}
	if name, _ := stored(); name != names[4] {
		t.Errorf("position after the first catch-up poll: %s, want %s", name, names[4])
	}
	second.poll(ctx, ingest)
	if more := second.poll(ctx, ingest); more {
		t.Error("backlog still reported after three polls")
	}
	for i := 2; i <= 8; i++ {
		if n := arch.count(rvDir + names[i]); n != 1 {
			t.Errorf("%s fetched %d times", names[i], n)
		}
	}
	if name, _ := stored(); name != names[8] {
		t.Errorf("position after catching up: %s, want %s", name, names[8])
	}

	// A stale leader that still holds an old position cannot move the
	// stored one back.
	if err := (pgRouteViewsPositions{pool: pg}).save(ctx, routeViewsFile{collector: "route-views2", name: names[3], start: start}, clock.Now()); err != nil {
		t.Fatal(err)
	}
	if name, _ := stored(); name != names[8] {
		t.Errorf("position moved back to %s", name)
	}

	// A second run of the same reader (leadership regained) loads the
	// position again and takes the newer one.
	if _, err := pg.Exec(ctx, `UPDATE routing_archive_positions SET last_file = $1`, names[10]); err != nil {
		t.Fatal(err)
	}
	clock.advance(45 * time.Minute)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); second.run(runCtx, ingest) }()
	waitUntil(t, 10*time.Second, "the file after the stored position", func() bool { return arch.count(rvDir+names[11]) == 1 })
	cancel()
	<-done
	if n := arch.count(rvDir + names[9]); n != 0 {
		t.Errorf("%s was read although the stored position is past it", names[9])
	}
}
