package routing

import (
	"bytes"
	"compress/bzip2"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

// Two lines of the real directory listing of
// https://archive.routeviews.org/route-views2/bgpdata/2026.12/UPDATES/
// (2026-12-04), plus the navigation links Apache adds.
const listingLines = `<tr><td valign="top"><img src="/icons/unknown.gif" alt="[   ]"></td><td><a href="updates.20261204.0945.bz2">updates.20261204.094..&gt;</a></td><td align="right">2026-12-04 10:00  </td><td align="right">1.2M</td><td>&nbsp;</td></tr>
<tr><td valign="top"><img src="/icons/unknown.gif" alt="[   ]"></td><td><a href="updates.20261204.1000.bz2">updates.20261204.100..&gt;</a></td><td align="right">2026-12-04 10:15  </td><td align="right">1.2M</td><td>&nbsp;</td></tr>`

func listing(files ...string) []byte {
	var b strings.Builder
	b.WriteString(`<html><body><table><tr><th><a href="?C=N;O=D">Name</a></th></tr><tr><td><a href="/route-views2/bgpdata/2026.12/">Parent Directory</a></td></tr>`)
	for _, f := range files {
		b.WriteString(`<tr><td><a href="` + f + `">` + f + `</a></td></tr>`)
	}
	b.WriteString(`</table></body></html>`)
	return []byte(b.String())
}

func TestParseRouteViewsListing(t *testing.T) {
	got := parseRouteViewsListing([]byte(listingLines+`<a href="updates.20261130.2345.bz2">x</a><a href="rib.20261204.1000.bz2">x</a><a href="updates.20261204.1000.bz2">dup</a><a href="updates.20261299.9999.bz2">bad</a>`), "route-views2", "2026.12")
	var names []string
	for _, f := range got {
		names = append(names, f.name+"@"+f.start.Format(time.RFC3339))
	}
	want := "updates.20261204.0945.bz2@2026-12-04T09:45:00Z updates.20261204.1000.bz2@2026-12-04T10:00:00Z"
	if strings.Join(names, " ") != want {
		t.Errorf("files %v", names)
	}
	if u := got[1].url("https://archive.routeviews.org"); u != "https://archive.routeviews.org/route-views2/bgpdata/2026.12/UPDATES/updates.20261204.1000.bz2" {
		t.Errorf("url %s", u)
	}
}

// fakeArchive serves directory listings and files like archive.routeviews.org.
type fakeArchive struct {
	*httptest.Server
	mu       sync.Mutex
	files    map[string][]byte // path -> body
	hits     map[string]int
	agents   map[string]bool
	notFound int
}

func newFakeArchive(t *testing.T) *fakeArchive {
	a := &fakeArchive{files: map[string][]byte{}, hits: map[string]int{}, agents: map[string]bool{}}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.hits[r.URL.Path]++
		a.agents[r.Header.Get("User-Agent")] = true
		b, ok := a.files[r.URL.Path]
		if !ok {
			a.notFound++
		}
		a.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(a.Close)
	return a
}

func (a *fakeArchive) set(path string, body []byte) {
	a.mu.Lock()
	a.files[path] = body
	a.mu.Unlock()
}

func (a *fakeArchive) count(path string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hits[path]
}

const rvDir = "/route-views2/bgpdata/2026.12/UPDATES/"

func routeViewsOptions(base string) Options {
	opt := testOptions(nil)
	opt.RouteViewsURL = base
	opt.RouteViewsCollectors = []string{"route-views2"}
	opt.Warmup = 0
	return opt
}

// The excerpt holds 113 events; these two RIS beacon prefixes are among them.
var beaconWatch = []WatchEntry{manualWatch("84.205.66.0/24", 12654), manualWatch("84.205.67.0/24", 12654)}

func beaconEvents(t *testing.T) (n int) {
	recs, _, err := ParseMRT(readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt"), "x")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		for _, e := range r.Events {
			if e.Prefix.String() == "84.205.66.0/24" || e.Prefix.String() == "84.205.67.0/24" {
				n++
			}
		}
	}
	return n
}

func TestRouteViewsServiceReadsNewFiles(t *testing.T) {
	arch := newFakeArchive(t)
	file := readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt.bz2")
	arch.set(rvDir, listing("updates.20261204.0945.bz2", "updates.20261204.1000.bz2", "updates.20261204.1015.bz2"))
	arch.set(rvDir+"updates.20261204.0945.bz2", file)
	arch.set(rvDir+"updates.20261204.1000.bz2", file)
	arch.set(rvDir+"updates.20261204.1015.bz2", file)

	// 10:20: the 10:15 file is not complete yet (period plus settle time),
	// the 10:00 file is the newest complete one.
	clock := newFakeClock(time.Date(2026, 12, 4, 10, 20, 0, 0, time.UTC))
	s, err := New(Deps{Options: routeViewsOptions(arch.URL), Log: testLogger(), Clock: clock,
		FetchPolicy: safedial.Policy{AllowHTTP: true, AllowPrivate: true}})
	if err != nil {
		t.Fatal(err)
	}
	s.rv.interval = 50 * time.Millisecond
	var mu sync.Mutex
	var seen []Event
	s.tap = func(e *Event) { mu.Lock(); seen = append(seen, *e); mu.Unlock() }
	s.setWatch(context.Background(), beaconWatch)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	want := beaconEvents(t)
	waitUntil(t, 10*time.Second, "the newest complete file", func() bool { return s.Status().RouteViews.Files == 1 })
	waitUntil(t, 5*time.Second, "its watched events in the processor", func() bool { mu.Lock(); defer mu.Unlock(); return len(seen) == want })
	st := s.Status()
	rv := st.RouteViews
	if rv.State != "ok" || rv.LastFile != "route-views2/updates.20261204.1000.bz2" || rv.Records != 80 || rv.Events != uint64(want) ||
		rv.EventsDiscarded != uint64(113-want) || rv.Malformed != 0 || st.Events.Archived != uint64(want) || st.Events.Global != 0 {
		t.Fatalf("status %+v, events %+v", rv, st.Events)
	}
	if arch.count(rvDir+"updates.20261204.0945.bz2") != 0 || arch.count(rvDir+"updates.20261204.1015.bz2") != 0 {
		t.Error("after a start only the newest complete file is read")
	}
	if arch.count("/route-views2/bgpdata/2026.11/UPDATES/") == 0 {
		t.Error("the previous month was not looked at for the first file")
	}
	mu.Lock()
	for _, e := range seen {
		if e.Source != SourceRouteViews || e.Collector != "route-views2" || !e.Watched || e.Global || (e.Type == Announcement && e.RPKI == "") {
			t.Errorf("event %+v", e)
		}
	}
	mu.Unlock()
	arch.mu.Lock()
	if !arch.agents["netpulse-test"] || len(arch.agents) != 1 {
		t.Errorf("user agents %v", arch.agents)
	}
	arch.mu.Unlock()

	// Fifteen minutes later the 10:15 file is complete and read once.
	clock.advance(15 * time.Minute)
	waitUntil(t, 10*time.Second, "the next file", func() bool { return s.Status().RouteViews.Files == 2 })
	time.Sleep(200 * time.Millisecond) // several more polls
	if n := arch.count(rvDir + "updates.20261204.1015.bz2"); n != 1 {
		t.Errorf("10:15 file fetched %d times", n)
	}
	if n := arch.count(rvDir + "updates.20261204.1000.bz2"); n != 1 {
		t.Errorf("10:00 file fetched %d times", n)
	}
	if s.Status().RouteViews.LastFileTime != time.Date(2026, 12, 4, 10, 15, 0, 0, time.UTC) {
		t.Errorf("last file time %s", s.Status().RouteViews.LastFileTime)
	}
}

func TestRouteViewsBadFiles(t *testing.T) {
	arch := newFakeArchive(t)
	good := readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt.bz2")
	plain := readMRTFixture(t, "updates.route-views2.20261204.1000.head.mrt")
	arch.set(rvDir, listing("updates.20261204.1000.bz2"))
	arch.set(rvDir+"updates.20261204.1000.bz2", []byte("BZh9 this is not bzip2"))
	clock := newFakeClock(time.Date(2026, 12, 4, 10, 20, 0, 0, time.UTC))
	opt := routeViewsOptions(arch.URL)
	opt.RouteViewsMaxFileBytes = int64(len(good)) + 10
	s, err := New(Deps{Options: opt, Log: testLogger(), Clock: clock, FetchPolicy: safedial.Policy{AllowHTTP: true, AllowPrivate: true}})
	if err != nil {
		t.Fatal(err)
	}
	s.setWatch(context.Background(), beaconWatch)
	ingest := s.ingestArchived
	go func() {
		for range s.archiveCh {
		}
	}()
	ctx := context.Background()

	// A broken stream counts as a failed file and is not read again.
	s.rv.poll(ctx, ingest)
	rv := s.Status().RouteViews
	if rv.FilesFailed != 1 || rv.Files != 0 || rv.LastError == "" || rv.State != "failing" {
		t.Fatalf("broken file: %+v", rv)
	}
	s.rv.poll(ctx, ingest)
	if n := arch.count(rvDir + "updates.20261204.1000.bz2"); n != 1 {
		t.Errorf("broken file fetched %d times", n)
	}

	// Larger than the download limit: refused at once, never read.
	clock.advance(15 * time.Minute)
	arch.set(rvDir, listing("updates.20261204.1000.bz2", "updates.20261204.1015.bz2"))
	arch.set(rvDir+"updates.20261204.1015.bz2", append(bytes.Clone(good), make([]byte, 100)...))
	s.rv.poll(ctx, ingest)
	if rv := s.Status().RouteViews; rv.FilesFailed != 2 || !strings.Contains(rv.LastError, "size limit") {
		t.Fatalf("too large: %+v", rv)
	}

	// A server error is retried, then skipped after three attempts.
	clock.advance(15 * time.Minute)
	arch.set(rvDir, listing("updates.20261204.1030.bz2"))
	for i := 0; i < routeViewsMaxAttempts; i++ {
		s.rv.poll(ctx, ingest)
	}
	s.rv.poll(ctx, ingest)
	if n := arch.count(rvDir + "updates.20261204.1030.bz2"); n != routeViewsMaxAttempts {
		t.Errorf("missing file fetched %d times", n)
	}
	if rv := s.Status().RouteViews; rv.FilesFailed != 3 {
		t.Errorf("after retries: %+v", rv)
	}

	// The decompressed size is capped too: a valid file above the limit
	// ends with an error after the limit.
	cr := &capReader{r: bzip2.NewReader(bytes.NewReader(good)), left: int64(len(plain)) - 1}
	if _, err := io.ReadAll(cr); !errors.Is(err, errRouteViewsTooLarge) {
		t.Errorf("cap one byte below the size: %v", err)
	}
	cr = &capReader{r: bzip2.NewReader(bytes.NewReader(good)), left: int64(len(plain))}
	if b, err := io.ReadAll(cr); err != nil || len(b) != len(plain) {
		t.Errorf("cap at the size: %d bytes, %v", len(b), err)
	}

	// Catching up after a long pause: the backlog is cut to the catch-up
	// bound (six files here), the rest is read oldest first, four per poll.
	clock.advance(2 * time.Hour)
	s.rv.catchUp = 6
	var names []string
	start := time.Date(2026, 12, 4, 10, 45, 0, 0, time.UTC)
	for i := 0; i < 8; i++ {
		n := "updates." + start.Add(time.Duration(i)*15*time.Minute).Format("20060102.1504") + ".bz2"
		names = append(names, n)
		arch.set(rvDir+n, good)
	}
	arch.set(rvDir, listing(names...))
	if more := s.rv.poll(ctx, ingest); !more {
		t.Error("first catch-up poll: no more files reported")
	}
	rv = s.Status().RouteViews
	if rv.Files != 4 || rv.FilesSkipped != 2 || rv.State != "ok" {
		t.Errorf("catch up: %+v", rv)
	}
	if arch.count(rvDir+names[1]) != 0 || arch.count(rvDir+names[2]) != 1 || arch.count(rvDir+names[5]) != 1 || arch.count(rvDir+names[6]) != 0 {
		t.Errorf("first catch-up poll read the wrong files")
	}
	if more := s.rv.poll(ctx, ingest); more {
		t.Error("second catch-up poll: more files reported")
	}
	if rv := s.Status().RouteViews; rv.Files != 6 || rv.FilesSkipped != 2 || arch.count(rvDir+names[7]) != 1 || arch.count(rvDir+names[0]) != 0 {
		t.Errorf("second catch-up poll: %+v", rv)
	}
}

func TestSelectRouteViewsFiles(t *testing.T) {
	files := func(n int) []routeViewsFile {
		out := make([]routeViewsFile, n)
		start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
		for i := range out {
			at := start.Add(time.Duration(i) * routeViewsFilePeriod)
			out[i] = routeViewsFile{collector: "route-views2", name: "updates." + at.Format("20060102.1504") + ".bz2", start: at}
		}
		return out
	}
	names := func(list []routeViewsFile) []string {
		var out []string
		for _, f := range list {
			out = append(out, f.name[len("updates.20261204."):len("updates.20261204.")+4])
		}
		return out
	}
	for _, tc := range []struct {
		name                string
		n                   int
		hasPosition         bool
		maxPerPoll, catchUp int
		skipped, read       []string
		more                bool
	}{
		{"nothing new", 0, true, 4, 24, nil, nil, false},
		{"first start reads only the newest", 5, false, 4, 24, nil, []string{"0100"}, false},
		{"one new file", 1, true, 4, 24, nil, []string{"0000"}, false},
		{"backlog within one poll", 4, true, 4, 24, nil, []string{"0000", "0015", "0030", "0045"}, false},
		{"backlog over several polls, oldest first", 6, true, 4, 24, nil, []string{"0000", "0015", "0030", "0045"}, true},
		{"backlog longer than the bound", 8, true, 2, 5, []string{"0000", "0015", "0030"}, []string{"0045", "0100"}, true},
		{"bound below the poll size counts as the poll size", 6, true, 4, 1, []string{"0000", "0015"}, []string{"0030", "0045", "0100", "0115"}, false},
		{"zero poll size reads one", 3, true, 0, 0, []string{"0000", "0015"}, []string{"0030"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skipped, read, more := selectRouteViewsFiles(files(tc.n), tc.hasPosition, tc.maxPerPoll, tc.catchUp)
			if got := names(skipped); strings.Join(got, ",") != strings.Join(tc.skipped, ",") {
				t.Errorf("skipped %v, want %v", got, tc.skipped)
			}
			if got := names(read); strings.Join(got, ",") != strings.Join(tc.read, ",") {
				t.Errorf("read %v, want %v", got, tc.read)
			}
			if more != tc.more {
				t.Errorf("more %v, want %v", more, tc.more)
			}
		})
	}
}

// The production policy refuses the archive on a private address before a
// connection is made.
func TestRouteViewsGuard(t *testing.T) {
	arch := newFakeArchive(t)
	arch.set(rvDir, listing("updates.20261204.1000.bz2"))
	for _, base := range []string{arch.URL, strings.Replace(arch.URL, "http://", "https://", 1)} {
		s, err := New(Deps{Options: routeViewsOptions(base), Log: testLogger(), Clock: newFakeClock(time.Date(2026, 12, 4, 10, 20, 0, 0, time.UTC))})
		if err != nil {
			t.Fatal(err)
		}
		s.rv.poll(context.Background(), s.ingestArchived)
		if rv := s.Status().RouteViews; !strings.Contains(rv.LastError, "not allowed") {
			t.Errorf("%s: %+v", base, rv)
		}
	}
	arch.mu.Lock()
	defer arch.mu.Unlock()
	if len(arch.hits) != 0 {
		t.Errorf("archive reached through the guard: %v", arch.hits)
	}
}

func TestRouteViewsHealthRow(t *testing.T) {
	s, err := New(Deps{Options: testOptions(nil), Log: testLogger()})
	if err != nil {
		t.Fatal(err)
	}
	st := s.Status()
	if h := s.routeViewsHealth(&st); h.health != "disabled" || h.enabled || h.url != "" {
		t.Errorf("off: %+v", h)
	}
	s, err = New(Deps{Options: routeViewsOptions(DefaultRouteViewsURL), Log: testLogger()})
	if err != nil {
		t.Fatal(err)
	}
	st = s.Status()
	h := s.routeViewsHealth(&st)
	if h.health != "unknown" || !h.enabled || h.license != "CC BY 4.0" || !strings.Contains(h.attribution, "www.routeviews.org") || h.id != SourceRouteViews {
		t.Errorf("waiting: %+v", h)
	}
	for state, want := range map[string]string{"ok": "ok", "degraded": "degraded", "failing": "failing"} {
		st.RouteViews.State = state
		if got := s.routeViewsHealth(&st).health; got != want {
			t.Errorf("%s: %s", state, got)
		}
	}
	st.RouteViews.State, st.RouteViews.LastError = "failing", "GET x: status 503"
	if hs := judgeRouting(st); hs.State != "degraded" || !strings.Contains(hs.Detail, "RouteViews") {
		t.Errorf("health %+v", hs)
	}
}

// Archive events add vantage points to the origin check, but they do not
// enter the rules that count per minute of arrival, and they do not dilute
// the visibility share.
func TestArchivedEventsInTheDetectors(t *testing.T) {
	h := newHarness(t, nil, watch("192.0.2.0/24", 64496))
	rv := func(collector string, i int, typ EventType, prefix string, path ...uint32) {
		e := Event{Source: SourceRouteViews, Collector: collector, PeerASN: peerASN(i), PeerIP: netip.AddrFrom4([4]byte{100, 64, byte(len(collector)), byte(i)}),
			Type: typ, Prefix: netip.MustParsePrefix(prefix)}
		if typ == Announcement {
			e.Path = append([]uint32{peerASN(i)}, path...)
			e.OriginASN, e.PathLen = e.Path[len(e.Path)-1], len(e.Path)
		}
		h.feed(e)
	}
	// Twelve RIS peers carry the prefix with the expected origin.
	h.announceFrom([]string{"rrc00", "rrc01"}, 6, "192.0.2.0/24", 3356, 64496)

	// An unexpected origin seen only by RouteViews peers on two collectors.
	for i := 0; i < 3; i++ {
		rv("route-views2", i, Announcement, "192.0.2.0/24", 174, 64511)
		rv("route-views.linx", i, Announcement, "192.0.2.0/24", 174, 64511)
	}
	h.run(time.Minute, 10*time.Second)
	if got := h.takeKind(KindOriginChange); len(got) != 1 || !strings.Contains(strings.Join(got[0].Collectors, ","), "route-views2") {
		t.Fatalf("origin change from archive sightings: %+v", got)
	}

	// The archive peers do not count towards visibility.
	ps := h.g.table.prefixes[netip.MustParsePrefix("192.0.2.0/24")]
	if carrying, known, collectors := ps.visibility(); carrying != 12 || known != 12 || collectors != 2 {
		t.Errorf("visibility %d of %d on %d collectors", carrying, known, collectors)
	}

	// A burst of archived withdrawals of many prefixes from many peers is
	// not a mass withdrawal and not churn: it is fifteen minutes of history
	// arriving at once.
	h.global["route-views2"] = true
	for i := 0; i < 50; i++ {
		for p := 0; p < 40; p++ {
			prefix := netip.PrefixFrom(netip.AddrFrom4([4]byte{198, 51, byte(p), 0}), 24).String()
			rv("route-views2", i, Announcement, prefix, 3356, 64500)
			rv("route-views2", i, Withdrawal, prefix)
		}
		for k := 0; k < 10; k++ {
			rv("route-views2", i, Withdrawal, "192.0.2.0/24")
			rv("route-views2", i, Announcement, "192.0.2.0/24", 3356, 64496)
		}
	}
	h.run(30*time.Minute, 10*time.Second)
	for _, n := range h.take() {
		if n.Kind == KindMassWithdrawal || n.Kind == KindInstability {
			t.Errorf("finding from archived history: %s %s", n.Kind, n.Summary)
		}
	}
}
