package routing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

func TestParseRouteViewsCollectors(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
		err  string
	}{
		{in: "", want: []string{}},
		{in: "off", want: []string{}},
		{in: "route-views2", want: []string{"route-views2"}},
		{in: " Route-Views.LINX, route-views2  route-views2\nroute-views3", want: []string{"route-views.linx", "route-views2", "route-views3"}},
		{in: "rrc00", err: "not a RouteViews collector"},
		{in: "../etc", err: "not a RouteViews collector"},
		{in: "route_views2", err: "not a RouteViews collector"},
		{in: manyCollectors(MaxRouteViewsCollectors + 1), err: "at most"},
	} {
		got, err := ParseRouteViewsCollectors(tc.in)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q: error %v, want %q", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%q: %v %v, want %v", tc.in, got, err, tc.want)
		}
	}
}

// A list set in the operations center applies at the next poll: the
// reader exists even when no collector is configured at start, reads
// nothing while the list is empty, picks up a new list without a restart
// and keeps the last list when the source fails.
func TestRouteViewsCollectorsAtRunTime(t *testing.T) {
	arch := newFakeArchive(t)
	file := readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt.bz2")
	arch.set(rvDir, listing("updates.20261204.1000.bz2"))
	arch.set(rvDir+"updates.20261204.1000.bz2", file)
	arch.set("/route-views2/bgpdata/2026.11/UPDATES/", listing())

	var mu sync.Mutex
	current, fail := "off", false
	source := func(context.Context) ([]string, error) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return nil, errors.New("database down")
		}
		return ParseRouteViewsCollectors(current)
	}
	set := func(v string, f bool) { mu.Lock(); current, fail = v, f; mu.Unlock() }

	opt := routeViewsOptions(arch.URL)
	opt.RouteViewsCollectors = nil
	clock := newFakeClock(time.Date(2026, 12, 4, 10, 20, 0, 0, time.UTC))
	s, err := New(Deps{Options: opt, Log: testLogger(), Clock: clock, RouteViewsCollectors: source,
		FetchPolicy: safedial.Policy{AllowHTTP: true, AllowPrivate: true}})
	if err != nil {
		t.Fatal(err)
	}
	if s.rv == nil {
		t.Fatal("no reader although the collector list can be set at run time")
	}
	ingest := func(context.Context, *MRTRecord) error { return nil }
	ctx := context.Background()

	s.rv.poll(ctx, ingest)
	if st := s.Status().RouteViews; st.State != "disabled" || len(st.Collectors) != 0 || arch.count(rvDir) != 0 {
		t.Fatalf("empty list: status %+v, listing fetched %d times", st, arch.count(rvDir))
	}
	if h := s.routeViewsHealth(ptr(s.Status())); h.enabled {
		t.Error("source row enabled without collectors")
	}

	set("route-views2", false)
	s.rv.poll(ctx, ingest)
	st := s.Status().RouteViews
	if !slices.Equal(st.Collectors, []string{"route-views2"}) || st.Files != 1 || st.State != "ok" {
		t.Fatalf("after setting a collector: %+v", st)
	}
	if h := s.routeViewsHealth(ptr(s.Status())); !h.enabled {
		t.Error("source row disabled with a collector")
	}

	set("", true)
	s.rv.poll(ctx, ingest)
	if st := s.Status().RouteViews; !slices.Equal(st.Collectors, []string{"route-views2"}) {
		t.Fatalf("a failing source must keep the previous list, got %v", st.Collectors)
	}

	set("off", false)
	s.rv.poll(ctx, ingest)
	if st := s.Status().RouteViews; st.State != "disabled" || len(st.Collectors) != 0 {
		t.Fatalf("switched off again: %+v", st)
	}
}

func ptr[T any](v T) *T { return &v }

func manyCollectors(n int) string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("route-views%d", i)
	}
	return strings.Join(names, ",")
}
