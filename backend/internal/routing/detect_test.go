package routing

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// The detector tests replay sequences of events with explicit times. Nothing
// sleeps and nothing touches a database.

var t0 = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

type testOrgs map[uint32]string

func (o testOrgs) OrgName(asn uint32) string { return o[asn] }

type harness struct {
	t       *testing.T
	g       *engine
	vrps    *VRPTable
	now     time.Time
	global  map[string]bool
	notable []Notable
}

func newHarness(t *testing.T, tune func(*DetectorOptions), entries ...WatchEntry) *harness {
	t.Helper()
	opt := DefaultDetectorOptions()
	if tune != nil {
		tune(&opt)
	}
	h := &harness{t: t, now: t0, global: map[string]bool{"rrc00": true}}
	validate := func(_ time.Time, p netip.Prefix, origin uint32) Validation {
		if h.vrps == nil {
			return Validation{Status: RPKIUnknown}
		}
		return h.vrps.Validate(p, origin)
	}
	h.g = newEngine(opt, newStateTable(10_000, 1_000_000), testOrgs{
		64496: "Example Networks GmbH",
		64497: "Example Networks, Inc.",
		64500: "Unrelated Carrier Ltd",
	}, validate)
	h.g.SetWatch(h.now, newWatchSet(entries))
	return h
}

func watch(prefix string, expected ...uint32) WatchEntry {
	return WatchEntry{ID: prefix, Prefix: netip.MustParsePrefix(prefix), ExpectedOrigins: expected, Origin: "manual"}
}

// peerIP gives every (collector, index) pair its own address.
func peerIP(collector string, i int) netip.Addr {
	n := 0
	fmt.Sscanf(collector, "rrc%d", &n)
	return netip.AddrFrom4([4]byte{10, byte(n), byte(i >> 8), byte(i)})
}

// peerASN gives every index its own network, the same on all collectors.
func peerASN(i int) uint32 { return uint32(65000 + i) }

func (h *harness) advance(d time.Duration) { h.now = h.now.Add(d) }

func (h *harness) feed(e Event) {
	e.At = h.now
	if entry, ok := h.g.watch.Lookup(e.Prefix); ok {
		e.Watched, e.Watch = true, entry.Prefix
	}
	e.Global = h.global[e.Collector]
	if e.Type == Announcement {
		e.RPKI = h.g.validate(h.now, e.Prefix, e.OriginASN).Status
	}
	h.notable = append(h.notable, h.g.Observe(h.now, &e)...)
}

// announce sends an announcement of prefix from peer i of collector. The
// path is the peer's ASN followed by path; the last element is the origin.
func (h *harness) announce(collector string, i int, prefix string, path ...uint32) {
	full := append([]uint32{peerASN(i)}, path...)
	h.feed(Event{
		Collector: collector, PeerASN: peerASN(i), PeerIP: peerIP(collector, i), Type: Announcement,
		Prefix: netip.MustParsePrefix(prefix), OriginASN: full[len(full)-1], Path: full, PathLen: len(full), NextHop: "192.0.2.1",
	})
}

func (h *harness) withdraw(collector string, i int, prefix string) {
	h.feed(Event{Collector: collector, PeerASN: peerASN(i), PeerIP: peerIP(collector, i), Type: Withdrawal, Prefix: netip.MustParsePrefix(prefix)})
}

// announceFrom sends the announcement from n peers on each collector.
func (h *harness) announceFrom(collectors []string, n int, prefix string, path ...uint32) {
	for ci, c := range collectors {
		for i := 0; i < n; i++ {
			h.announce(c, ci*1000+i, prefix, path...)
		}
	}
}

func (h *harness) tick() { h.notable = append(h.notable, h.g.Tick(h.now)...) }

// run advances the clock in steps and ticks, like the processor does.
func (h *harness) run(total, step time.Duration) {
	for d := time.Duration(0); d < total; d += step {
		h.advance(step)
		h.tick()
	}
}

func (h *harness) take() []Notable {
	out := h.notable
	h.notable = nil
	return out
}

func (h *harness) takeKind(kind string) []Notable {
	var out, rest []Notable
	for _, n := range h.notable {
		if n.Kind == kind {
			out = append(out, n)
		} else {
			rest = append(rest, n)
		}
	}
	h.notable = rest
	return out
}

func (h *harness) expectNone(what string) {
	h.t.Helper()
	if len(h.notable) != 0 {
		h.t.Fatalf("%s: unexpected findings: %s", what, summaries(h.notable))
	}
}

func (h *harness) expectOne(kind string) Notable {
	h.t.Helper()
	got := h.takeKind(kind)
	if len(got) != 1 {
		h.t.Fatalf("want exactly one %s, got %d: %s (others: %s)", kind, len(got), summaries(got), summaries(h.notable))
	}
	checkNotable(h.t, got[0])
	return got[0]
}

func summaries(ns []Notable) string {
	var parts []string
	for _, n := range ns {
		parts = append(parts, fmt.Sprintf("[%s %s resolved=%v] %s", n.Kind, n.Severity, n.Resolved, n.Summary))
	}
	return strings.Join(parts, " | ")
}

// checkNotable asserts what every finding must have: a fingerprint, a
// severity of the anomalies scale, one sentence, and details that say it is
// a suspicion and can be stored as JSON.
func checkNotable(t *testing.T, n Notable) {
	t.Helper()
	if n.Fingerprint == "" || !strings.HasPrefix(n.Fingerprint, n.AnomalyKind+"|") {
		t.Errorf("fingerprint %q for kind %q", n.Fingerprint, n.AnomalyKind)
	}
	if n.Severity.rank() == 0 && n.Severity != SeverityInformational {
		t.Errorf("severity %q", n.Severity)
	}
	if n.Summary == "" || strings.Contains(n.Summary, "\n") || strings.Contains(strings.TrimSuffix(n.Summary, "."), ". ") {
		t.Errorf("summary is not one sentence: %q", n.Summary)
	}
	if n.ScopeType == "" || n.ScopeID == "" {
		t.Errorf("scope missing: %+v", n)
	}
	if _, err := json.Marshal(n.Details); err != nil {
		t.Errorf("details are not JSON: %v", err)
	}
	collectText(t, n)
	if !n.Resolved {
		if n.Details["suspected"] != true || n.Details["note"] == nil || n.Details["confidence"] == nil {
			t.Errorf("a finding must be labelled as a suspicion: %v", n.Details)
		}
		if !n.Record {
			t.Error("a detection must be recorded")
		}
	}
}

var threeCollectors = []string{"rrc00", "rrc01", "rrc03"}

// ---------------------------------------------------------------------------
// Origin change
// ---------------------------------------------------------------------------

func TestOriginChangeHijackLikeSeenByManyPeers(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.vrps = NewVRPTable([]VRP{vrp("203.0.113.0/24", 24, 64496)})

	// The legitimate state: 30 peers on three collectors carry AS64496.
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
	h.expectNone("expected origin")

	// 14 peers on three collectors switch to AS64500 within a minute.
	h.advance(time.Minute)
	for i := 0; i < 14; i++ {
		c := threeCollectors[i%3]
		h.announce(c, (i%3)*1000+i/3, "203.0.113.0/24", 174, 64500)
		h.advance(2 * time.Second)
	}
	n := h.expectOne(KindOriginChange)
	h.expectNone("one finding per origin change")

	// Reported once, when the thresholds (5 peers, 2 collectors, 3 peer
	// networks) were first met.
	if n.PeersSeen != 5 || len(n.Collectors) != 3 || n.PeerASNs < 3 {
		t.Errorf("peers %d, collectors %v, peer networks %d", n.PeersSeen, n.Collectors, n.PeerASNs)
	}
	if n.OriginASN != 64500 || n.PreviousOriginASN != 64496 || n.Prefix.String() != "203.0.113.0/24" {
		t.Errorf("origin %d, previous %d, prefix %s", n.OriginASN, n.PreviousOriginASN, n.Prefix)
	}
	if n.RPKI != RPKIInvalid || n.Severity != SeverityMajor {
		t.Errorf("rpki %s, severity %s: an unrelated, RPKI-invalid origin is major", n.RPKI, n.Severity)
	}
	want := "AS64500 started originating 203.0.113.0/24, previously AS64496; seen by 5 peers on 3 collectors; RPKI: invalid (origin not authorised by the covering ROA)"
	if n.Summary != want {
		t.Errorf("summary\n got %q\nwant %q", n.Summary, want)
	}
	if n.AnomalyKind != AnomalyOriginChange || n.Fingerprint != "bgp_origin_change|203.0.113.0/24|64500" || n.ScopeType != "prefix" {
		t.Errorf("anomaly fields: %s %s %s", n.AnomalyKind, n.Fingerprint, n.ScopeType)
	}
	if n.Details["relation"] != "" || n.Details["more_specific"] != false || n.Details["confidence"] != "medium" {
		t.Errorf("details %v", n.Details)
	}
	rpki := n.Details["rpki"].(map[string]any)
	if rpki["reason"] != RPKIReasonASN || rpki["covering_vrp_count"] != 1 {
		t.Errorf("rpki evidence %v", rpki)
	}
	if string(mustJSON(n.Path)) != "[65001,174,64500]" && len(n.Path) != 3 {
		t.Errorf("sample path %v", n.Path)
	}
}

func TestOriginChangeSeverity(t *testing.T) {
	tests := []struct {
		name     string
		vrps     []VRP
		prefix   string // announced prefix
		origin   uint32
		siblings string
		want     Severity
		relation string
		rpki     RPKIStatus
	}{
		{"unrelated origin, no ROA", nil, "203.0.113.0/24", 64500, "", SeverityModerate, "", RPKIUnknown},
		{"unrelated origin, not found", []VRP{vrp("198.51.100.0/24", 24, 1)}, "203.0.113.0/24", 64500, "", SeverityModerate, "", RPKINotFound},
		{"unrelated origin, RPKI invalid", []VRP{vrp("203.0.113.0/24", 24, 64496)}, "203.0.113.0/24", 64500, "", SeverityMajor, "", RPKIInvalid},
		{"unrelated origin, RPKI valid", []VRP{vrp("203.0.113.0/24", 24, 64500)}, "203.0.113.0/24", 64500, "", SeverityMinor, "", RPKIValid},
		{"more specific, no ROA", nil, "203.0.113.128/25", 64500, "", SeverityMajor, "", RPKIUnknown},
		{"more specific, RPKI invalid", []VRP{vrp("203.0.113.0/24", 24, 64496)}, "203.0.113.128/25", 64500, "", SeverityCritical, "", RPKIInvalid},
		// AS64497 "Example Networks, Inc." and AS64496 "Example Networks
		// GmbH" are the same organisation once legal forms are ignored.
		{"same organisation", nil, "203.0.113.0/24", 64497, "", SeverityMinor, "same_org", RPKIUnknown},
		{"same organisation, more specific and invalid", []VRP{vrp("203.0.113.0/24", 24, 64496)}, "203.0.113.128/25", 64497, "", SeverityMinor, "same_org", RPKIInvalid},
		{"configured sibling", nil, "203.0.113.0/24", 64500, "64496+64500", SeverityMinor, "sibling", RPKIUnknown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(o *DetectorOptions) { o.Siblings = tc.siblings }, watch("203.0.113.0/24", 64496))
			if tc.vrps != nil {
				h.vrps = NewVRPTable(tc.vrps)
			}
			h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
			h.take() // a ROA for someone else makes the expected origin invalid: not what is tested here
			h.advance(time.Minute)
			h.announceFrom(threeCollectors, 4, tc.prefix, 174, tc.origin)
			n := h.expectOne(KindOriginChange)
			if n.Severity != tc.want || n.Details["relation"] != tc.relation || n.RPKI != tc.rpki {
				t.Errorf("severity %s relation %q rpki %s, want %s %q %s\n%s", n.Severity, n.Details["relation"], n.RPKI, tc.want, tc.relation, tc.rpki, n.Summary)
			}
			moreSpecific := tc.prefix != "203.0.113.0/24"
			if n.Details["more_specific"] != moreSpecific || strings.Contains(n.Summary, "a more specific of watched 203.0.113.0/24") != moreSpecific {
				t.Errorf("more specific flag: %v, %q", n.Details["more_specific"], n.Summary)
			}
			if n.PreviousOriginASN != 64496 {
				t.Errorf("previous origin %d", n.PreviousOriginASN)
			}
			if tc.relation == "same_org" && !strings.Contains(n.Summary, "both ASes belong to Example Networks, Inc.") {
				t.Errorf("summary does not name the organisation: %q", n.Summary)
			}
		})
	}
}

func TestOriginChangeSingleNoisyPeerDoesNotAlarm(t *testing.T) {
	tests := []struct {
		name string
		feed func(h *harness)
	}{
		{"one peer, many updates", func(h *harness) {
			for i := 0; i < 500; i++ {
				h.announce("rrc00", 1, "203.0.113.0/24", 174, 64500)
				h.advance(time.Second)
			}
		}},
		{"four peers on three collectors", func(h *harness) {
			// One below the peer threshold.
			h.announce("rrc00", 1, "203.0.113.0/24", 174, 64500)
			h.announce("rrc00", 2, "203.0.113.0/24", 174, 64500)
			h.announce("rrc01", 3, "203.0.113.0/24", 174, 64500)
			h.announce("rrc03", 4, "203.0.113.0/24", 174, 64500)
		}},
		{"many peers, one collector", func(h *harness) {
			for i := 0; i < 40; i++ {
				h.announce("rrc00", i, "203.0.113.0/24", 174, 64500)
			}
		}},
		{"one confused network with sessions on many collectors", func(h *harness) {
			// Twelve sessions on three collectors, all of the same peer AS:
			// twelve peers, but one perspective.
			for ci, c := range threeCollectors {
				for i := 0; i < 4; i++ {
					h.feed(Event{
						Collector: c, PeerASN: 6939, PeerIP: peerIP(c, 200+ci*10+i), Type: Announcement,
						Prefix: netip.MustParsePrefix("203.0.113.0/24"), OriginASN: 64500, Path: []uint32{6939, 64500}, PathLen: 2,
					})
				}
			}
		}},
		{"sightings spread over hours", func(h *harness) {
			// Enough peers in total, but never five within the window of 15
			// minutes.
			for i := 0; i < 12; i++ {
				h.announce(threeCollectors[i%3], i, "203.0.113.0/24", 174, 64500)
				h.advance(10 * time.Minute)
				h.tick()
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
			h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
			tc.feed(h)
			h.tick()
			h.expectNone(tc.name)
		})
	}
}

func TestOriginChangeThresholdsAreConfigurable(t *testing.T) {
	h := newHarness(t, func(o *DetectorOptions) {
		o.OriginMinPeers, o.OriginMinCollectors, o.OriginMinPeerASNs = 2, 1, 1
	}, watch("203.0.113.0/24", 64496))
	h.announce("rrc00", 1, "203.0.113.0/24", 174, 64500)
	h.expectNone("one peer")
	h.announce("rrc00", 2, "203.0.113.0/24", 174, 64500)
	if n := h.expectOne(KindOriginChange); n.PeersSeen != 2 {
		t.Errorf("peers %d", n.PeersSeen)
	}
}

func TestOriginChangeLearnsBaselineWithoutExpectedOrigins(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24"))
	// Nobody said which origin is expected: the first one is the baseline.
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
	h.expectNone("first origin")
	h.run(time.Hour, time.Minute)
	h.expectNone("quiet hour")
	// A second origin later is a change.
	h.announceFrom(threeCollectors, 4, "203.0.113.0/24", 174, 64500)
	n := h.expectOne(KindOriginChange)
	if n.PreviousOriginASN != 64496 || !strings.Contains(n.Summary, "previously AS64496") {
		t.Errorf("previous origin %d: %q", n.PreviousOriginASN, n.Summary)
	}
}

func TestOriginChangeWarmupLearnsInsteadOfReporting(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24"), watch("198.51.100.0/24", 64496))
	h.g.extendWarmup(t0.Add(10 * time.Minute))

	// A multi-origin (anycast) prefix without expected origins: both
	// origins show up while the state is being rebuilt after a restart.
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
	h.advance(time.Minute)
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 174, 64500)
	h.tick()
	h.expectNone("origins seen during warm-up are the baseline")

	// With expected origins the operator stated what is right. That holds
	// during warm-up too.
	h.announceFrom(threeCollectors, 4, "198.51.100.0/24", 174, 64500)
	h.expectOne(KindOriginChange)

	// After the warm-up a third origin of the first prefix is a change.
	h.advance(15 * time.Minute)
	h.announceFrom(threeCollectors, 4, "203.0.113.0/24", 1299, 64511)
	if n := h.expectOne(KindOriginChange); n.OriginASN != 64511 {
		t.Errorf("origin %d", n.OriginASN)
	}
}

func TestOriginChangeClosesWhenTheOriginIsGone(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
	h.announceFrom(threeCollectors, 4, "203.0.113.0/24", 174, 64500)
	h.expectOne(KindOriginChange)

	// More sightings of the same change do not produce more findings.
	h.advance(time.Minute)
	h.announceFrom(threeCollectors, 8, "203.0.113.0/24", 174, 64500)
	h.run(2*time.Hour, time.Minute)
	h.expectNone("the change is still in place and was reported")

	// The peers go back to the expected origin.
	h.announceFrom(threeCollectors, 8, "203.0.113.0/24", 3356, 64496)
	h.run(20*time.Minute, time.Minute)
	h.expectNone("not yet closed: OriginClearAfter is 30 minutes")
	h.run(15*time.Minute, time.Minute)
	got := h.take()
	if len(got) != 1 || !got[0].Resolved || got[0].Record || got[0].Fingerprint != "bgp_origin_change|203.0.113.0/24|64500" {
		t.Fatalf("want one resolution, got %s", summaries(got))
	}

	// The same origin again later is a new finding.
	h.announceFrom(threeCollectors, 4, "203.0.113.0/24", 174, 64500)
	h.expectOne(KindOriginChange)
}

func TestOriginChangeFromRIBSeed(t *testing.T) {
	// An unexpected origin that was already in place when the process
	// started sends no updates. The RIB snapshot shows it.
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	var routes []SeedRoute
	for ci, c := range threeCollectors {
		for i := 0; i < 5; i++ {
			routes = append(routes, SeedRoute{
				Prefix: netip.MustParsePrefix("203.0.113.0/24"), Collector: c, PeerIP: peerIP(c, ci*1000+i),
				PeerASN: peerASN(ci*1000 + i), OriginASN: 64500, Path: []uint32{peerASN(ci*1000 + i), 174, 64500},
			})
		}
	}
	h.notable = h.g.Seed(h.now, netip.MustParsePrefix("203.0.113.0/24"), routes)
	n := h.expectOne(KindOriginChange)
	if n.Details["from_rib_seed"] != true || n.OriginASN != 64500 {
		t.Errorf("details %v", n.Details)
	}
	if h.g.counters.SeededRoutes != 15 {
		t.Errorf("seeded routes %d", h.g.counters.SeededRoutes)
	}
}

func TestOriginChangeIgnoresASSetOrigin(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	for ci, c := range threeCollectors {
		for i := 0; i < 5; i++ {
			e := Event{
				Collector: c, PeerASN: peerASN(ci*1000 + i), PeerIP: peerIP(c, ci*1000+i), Type: Announcement,
				Prefix: netip.MustParsePrefix("203.0.113.0/24"), Path: []uint32{peerASN(ci*1000 + i), 174, 64500, 64501},
				PathLen: 3, PathHasSet: true, OriginIsSet: true,
			}
			h.feed(e)
		}
	}
	h.expectNone("an AS_SET has no single origin to compare")
	if h.g.counters.OriginUnknown != 15 {
		t.Errorf("counter %d", h.g.counters.OriginUnknown)
	}
}

// ---------------------------------------------------------------------------
// RPKI-invalid announcements by an expected origin
// ---------------------------------------------------------------------------

func TestRPKIInvalidByExpectedOrigin(t *testing.T) {
	tests := []struct {
		name     string
		vrps     []VRP
		prefix   string
		severity Severity
		reason   string
		text     string
	}{
		{"ROA for another AS", []VRP{vrp("203.0.113.0/24", 24, 64999)}, "203.0.113.0/24", SeverityMinor, RPKIReasonASN, "the covering ROA names AS64999"},
		{"more specific than the ROA allows", []VRP{vrp("203.0.113.0/24", 24, 64496)}, "203.0.113.128/25", SeverityInformational, RPKIReasonLength, "the prefix is more specific than the ROA allows"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
			h.vrps = NewVRPTable(tc.vrps)
			h.announce("rrc00", 1, tc.prefix, 3356, 64496)
			h.announce("rrc00", 2, tc.prefix, 3356, 64496)
			h.expectNone("below RPKIInvalidMinPeers")
			h.announce("rrc01", 3, tc.prefix, 3356, 64496)
			n := h.expectOne(KindRPKIInvalid)
			if n.Severity != tc.severity || n.RPKI != RPKIInvalid || n.AnomalyKind != AnomalyRPKIInvalid {
				t.Errorf("severity %s rpki %s kind %s", n.Severity, n.RPKI, n.AnomalyKind)
			}
			if n.Severity.rank() > SeverityModerate.rank() {
				t.Error("RPKI-invalid alone is never more than moderate")
			}
			if !strings.Contains(n.Summary, tc.text) || !strings.HasSuffix(n.Summary, "; not necessarily an attack") {
				t.Errorf("summary %q", n.Summary)
			}
			if n.Details["note"] != rpkiInvalidNote || !strings.Contains(rpkiInvalidNote, "is not necessarily an attack") {
				t.Errorf("note %v", n.Details["note"])
			}
			if n.Details["rpki"].(map[string]any)["reason"] != tc.reason {
				t.Errorf("reason %v", n.Details["rpki"])
			}
			// No origin change: the origin is the expected one.
			h.announceFrom(threeCollectors, 10, tc.prefix, 3356, 64496)
			h.expectNone("reported once")

			// The ROA is fixed: the finding closes at the next tick.
			h.vrps = NewVRPTable([]VRP{vrp("203.0.113.0/24", 25, 64496)})
			h.advance(time.Minute)
			h.tick()
			got := h.take()
			if len(got) != 1 || !got[0].Resolved || !strings.Contains(got[0].Summary, "no longer RPKI-invalid") {
				t.Errorf("want a resolution, got %s", summaries(got))
			}
		})
	}
}

func TestRPKIUnknownIsNotReported(t *testing.T) {
	// No VRP data: the status is unknown, and unknown is not invalid.
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
	h.expectNone("no VRPs")
}

// ---------------------------------------------------------------------------
// Loss of visibility
// ---------------------------------------------------------------------------

// seedPrefix makes n peers on each collector carry the prefix, as a RIB
// snapshot would.
func (h *harness) seedPrefix(prefix string, collectors []string, n int, origin uint32) {
	var routes []SeedRoute
	p := netip.MustParsePrefix(prefix)
	for ci, c := range collectors {
		for i := 0; i < n; i++ {
			idx := ci*1000 + i
			routes = append(routes, SeedRoute{Prefix: p, Collector: c, PeerIP: peerIP(c, idx), PeerASN: peerASN(idx), OriginASN: origin, Path: []uint32{peerASN(idx), 3356, origin}})
		}
	}
	h.notable = append(h.notable, h.g.Seed(h.now, p, routes)...)
}

func (h *harness) withdrawFrom(collectors []string, from, to int, prefix string) {
	for ci, c := range collectors {
		for i := from; i < to; i++ {
			h.withdraw(c, ci*1000+i, prefix)
		}
	}
}

func TestVisibilityLossAndRecoveryWithHysteresis(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.seedPrefix("203.0.113.0/24", threeCollectors, 10, 64496) // 30 peers
	h.run(10*time.Minute, 10*time.Second)
	h.expectNone("fully visible")

	// 12 of 30 peers withdraw: 60 % still carry it, above the 50 % line.
	h.withdrawFrom(threeCollectors, 0, 4, "203.0.113.0/24")
	h.run(10*time.Minute, 10*time.Second)
	h.expectNone("60 % visible is above the loss threshold")

	// 9 more: 9 of 30 = 30 %.
	h.withdrawFrom(threeCollectors, 4, 7, "203.0.113.0/24")
	h.run(2*time.Minute+50*time.Second, 10*time.Second)
	h.expectNone("below the threshold, but not yet for VisibilityLossAfter (3 minutes)")
	h.run(20*time.Second, 10*time.Second)
	n := h.expectOne(KindVisibilityLoss)
	if n.Resolved || n.Severity != SeverityMinor || n.PeersSeen != 9 || n.OriginASN != 64496 {
		t.Errorf("loss: resolved %v severity %s peers %d origin %d", n.Resolved, n.Severity, n.PeersSeen, n.OriginASN)
	}
	if want := "203.0.113.0/24 is visible at 9 of 30 known peers (30%), below 50% for 3 minutes"; n.Summary != want {
		t.Errorf("summary\n got %q\nwant %q", n.Summary, want)
	}
	if n.Details["baseline"] != "rib_snapshot" || n.Details["known_peers"] != 30 || n.Details["carrying_peers"] != 9 {
		t.Errorf("details %v", n.Details)
	}
	if n.Fingerprint != "bgp_visibility_loss|203.0.113.0/24" || n.AnomalyKind != AnomalyVisibilityLoss {
		t.Errorf("fingerprint %q", n.Fingerprint)
	}
	h.run(30*time.Minute, 10*time.Second)
	h.expectNone("reported once while it lasts")

	// Partial recovery to 70 %: above the loss threshold, below the
	// recovery threshold of 80 %. The finding stays open.
	for ci, c := range threeCollectors {
		for i := 0; i < 4; i++ {
			h.announce(c, ci*1000+i, "203.0.113.0/24", 3356, 64496)
		}
	}
	h.run(30*time.Minute, 10*time.Second)
	h.expectNone("70 % is not a recovery: hysteresis")

	// Back to 90 %, but only for two minutes, then down to 70 % again.
	for ci, c := range threeCollectors {
		h.announce(c, ci*1000+4, "203.0.113.0/24", 3356, 64496)
		h.announce(c, ci*1000+5, "203.0.113.0/24", 3356, 64496)
	}
	h.run(2*time.Minute, 10*time.Second)
	h.withdrawFrom(threeCollectors, 4, 6, "203.0.113.0/24")
	h.run(10*time.Minute, 10*time.Second)
	h.expectNone("a short recovery does not close the finding")

	// A lasting recovery.
	for ci, c := range threeCollectors {
		for i := 4; i < 10; i++ {
			h.announce(c, ci*1000+i, "203.0.113.0/24", 3356, 64496)
		}
	}
	h.run(4*time.Minute+50*time.Second, 10*time.Second)
	h.expectNone("recovered, but not yet for VisibilityRecoverAfter (5 minutes)")
	h.run(20*time.Second, 10*time.Second)
	got := h.take()
	if len(got) != 1 || !got[0].Resolved || !got[0].Record || got[0].Kind != KindVisibilityLoss {
		t.Fatalf("want a recorded recovery, got %s", summaries(got))
	}
	if !strings.HasPrefix(got[0].Summary, "203.0.113.0/24 is visible again at 30 of 30 known peers (100%) after ") {
		t.Errorf("recovery summary %q", got[0].Summary)
	}
	collectText(t, got[0])
	if got[0].Details["phase"] != "recovered" || got[0].Fingerprint != n.Fingerprint {
		t.Errorf("recovery %v", got[0].Details)
	}

	// And it can be lost again.
	h.withdrawFrom(threeCollectors, 0, 10, "203.0.113.0/24")
	h.run(4*time.Minute, 10*time.Second)
	if n := h.expectOne(KindVisibilityLoss); n.Severity != SeverityMajor || n.PeersSeen != 0 {
		t.Errorf("total loss: severity %s, peers %d", n.Severity, n.PeersSeen)
	}
}

func TestVisibilityShortDipDoesNotAlarm(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.seedPrefix("203.0.113.0/24", threeCollectors, 10, 64496)
	// A flap: everybody withdraws and announces again two minutes later.
	h.withdrawFrom(threeCollectors, 0, 10, "203.0.113.0/24")
	h.run(2*time.Minute, 10*time.Second)
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
	h.run(30*time.Minute, 10*time.Second)
	h.expectNone("shorter than VisibilityLossAfter")
}

func TestVisibilitySuppressedDuringWarmup(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.g.extendWarmup(t0.Add(10 * time.Minute))
	// Right after a start the stream delivers withdrawals for a prefix
	// whose announcements were never seen: 0 of 30 known peers.
	h.withdrawFrom(threeCollectors, 0, 10, "203.0.113.0/24")
	h.run(9*time.Minute, 10*time.Second)
	h.expectNone("no conclusion while the state is being rebuilt")

	// The warm-up ends. The clock for VisibilityLossAfter starts now, not
	// in the past.
	h.run(time.Minute+30*time.Second, 10*time.Second)
	h.expectNone("the loss timer starts after the warm-up")
	h.run(3*time.Minute, 10*time.Second)
	n := h.expectOne(KindVisibilityLoss)
	// The baseline comes from the stream only, which is said in the text
	// and caps the severity.
	if n.Details["baseline"] != "stream" || n.Severity != SeverityModerate || !strings.Contains(n.Summary, "known peers are only those seen in the live stream") {
		t.Errorf("severity %s, details %v, summary %q", n.Severity, n.Details, n.Summary)
	}
}

func TestVisibilityReconnectRestartsTheTimer(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.seedPrefix("203.0.113.0/24", threeCollectors, 10, 64496)
	h.withdrawFrom(threeCollectors, 0, 10, "203.0.113.0/24")
	h.run(2*time.Minute, 10*time.Second)
	// The stream drops and comes back: announcements may have been missed.
	h.g.Reconnected(h.now, 30*time.Second, h.now.Add(2*time.Minute))
	h.run(2*time.Minute, 10*time.Second)
	h.expectNone("warm-up after a reconnect")
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
	h.run(10*time.Minute, 10*time.Second)
	h.expectNone("the prefix was there all along")
}

func TestVisibilityNeedsEnoughKnownPeers(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	// Without a snapshot: nine peers withdraw. Nine is below
	// VisibilityMinPeers, so nothing can be said.
	h.withdrawFrom([]string{"rrc00"}, 0, 9, "203.0.113.0/24")
	h.run(20*time.Minute, 10*time.Second)
	h.expectNone("9 known peers")
	// Twelve peers, but all on one collector: without a snapshot that is
	// one vantage point.
	h.withdrawFrom([]string{"rrc00"}, 9, 12, "203.0.113.0/24")
	h.run(20*time.Minute, 10*time.Second)
	h.expectNone("one collector")
}

func TestVisibilityPeerSessionResetIsNotALoss(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.seedPrefix("203.0.113.0/24", threeCollectors, 10, 64496)
	// rrc01 and rrc03 lose all their sessions (a collector restart): 20 of
	// 30 peers are gone. RIS reports the sessions as down.
	for ci, c := range threeCollectors[1:] {
		for i := 0; i < 10; i++ {
			idx := (ci+1)*1000 + i
			h.g.PeerState(h.now, &PeerState{Collector: c, PeerIP: peerIP(c, idx), PeerASN: peerASN(idx), State: "down"})
		}
	}
	h.run(30*time.Minute, 10*time.Second)
	h.expectNone("sessions that are down are not peers that lost the prefix")
	ps := h.g.table.prefixes[netip.MustParsePrefix("203.0.113.0/24")]
	if carrying, known, _ := ps.visibility(); carrying != 10 || known != 10 {
		t.Errorf("carrying %d of %d known", carrying, known)
	}
	if h.g.counters.PeerResets != 20 {
		t.Errorf("peer resets %d", h.g.counters.PeerResets)
	}
	// A rejected second connection does not touch the routes of the first.
	h.g.PeerState(h.now, &PeerState{Collector: "rrc00", PeerIP: peerIP("rrc00", 0), PeerASN: peerASN(0), State: PeerNotification, Code: 6, Subcode: 5})
	if carrying, _, _ := ps.visibility(); carrying != 10 {
		t.Errorf("carrying %d after a connection-rejected notification", carrying)
	}
}

// ---------------------------------------------------------------------------
// Mass withdrawal
// ---------------------------------------------------------------------------

func asPrefix(asIdx, i int) string { return fmt.Sprintf("10.%d.%d.0/24", asIdx, i) }

func TestMassWithdrawalByOrigin(t *testing.T) {
	h := newHarness(t, nil)
	h.global = map[string]bool{"rrc00": true, "rrc01": true}
	cols := []string{"rrc00", "rrc01"}
	// AS64500 announces 40 prefixes, AS64501 announces 40 others. Six peer
	// networks per collector carry them.
	for i := 0; i < 40; i++ {
		h.announceFrom(cols, 6, asPrefix(1, i), 3356, 64500)
		h.announceFrom(cols, 6, asPrefix(2, i), 3356, 64501)
	}
	h.run(30*time.Minute, 10*time.Second)
	h.expectNone("announcements only")

	// AS64500 disappears: 34 of its 40 prefixes are withdrawn by all peers.
	for i := 0; i < 34; i++ {
		h.withdrawFrom(cols, 0, 6, asPrefix(1, i))
	}
	h.advance(10 * time.Second)
	h.tick()
	n := h.expectOne(KindMassWithdrawal)
	if n.OriginASN != 64500 || n.ScopeType != "asn" || n.ScopeID != "64500" || n.Fingerprint != "bgp_mass_withdrawal|asn|64500" {
		t.Errorf("finding %+v", n)
	}
	if n.Details["rule"] != "origin" || n.Details["withdrawn_prefixes"] != 34 || n.Details["known_prefixes"] != 40 {
		t.Errorf("details %v", n.Details)
	}
	want := "34 prefixes originated by AS64500 were withdrawn within 5 minutes (85% of the 40 prefixes seen from this AS), each confirmed by at least 3 peer networks; seen on 2 collectors"
	if n.Summary != want {
		t.Errorf("summary\n got %q\nwant %q", n.Summary, want)
	}
	if n.Severity != SeverityModerate || n.PeerASNs != 12 || n.Prefix.IsValid() {
		t.Errorf("severity %s, peer networks %d, prefix %v", n.Severity, n.PeerASNs, n.Prefix)
	}
	h.run(20*time.Minute, 10*time.Second)
	h.expectNone("reported once")

	// The prefixes come back: the finding closes.
	for i := 0; i < 34; i++ {
		h.announceFrom(cols, 6, asPrefix(1, i), 3356, 64500)
	}
	h.advance(10 * time.Second)
	h.tick()
	got := h.take()
	if len(got) != 1 || !got[0].Resolved || !strings.Contains(got[0].Summary, "34 of 34 withdrawn prefixes were announced again") {
		t.Fatalf("want a resolution, got %s", summaries(got))
	}
}

func TestMassWithdrawalSmallShareOfLargeASIsNotReported(t *testing.T) {
	h := newHarness(t, nil)
	h.global = map[string]bool{"rrc00": true, "rrc01": true}
	cols := []string{"rrc00", "rrc01"}
	for i := 0; i < 200; i++ {
		h.announceFrom(cols, 4, asPrefix(1+i/250, i%250), 3356, 64500)
	}
	// 30 of 200 prefixes: more than WithdrawalMinPrefixes, but 15 % of the
	// AS. Ordinary churn of a large network.
	for i := 0; i < 30; i++ {
		h.withdrawFrom(cols, 0, 4, asPrefix(1, i))
	}
	h.run(10*time.Minute, 10*time.Second)
	h.expectNone("15 % of the prefixes of an AS")
}

func TestMassWithdrawalSinglePeerSessionResetIsNotReported(t *testing.T) {
	h := newHarness(t, func(o *DetectorOptions) { o.WithdrawalResetMin = 500 })
	h.global = map[string]bool{"rrc00": true, "rrc01": true}
	cols := []string{"rrc00", "rrc01"}
	// A baseline of ordinary minutes: a few corroborated withdrawals each.
	for i := 0; i < 100; i++ {
		h.announceFrom(cols, 6, asPrefix(1+i/250, i%250), 3356, 64500)
	}
	for m := 0; m < 40; m++ {
		h.withdrawFrom([]string{"rrc00"}, 0, 6, asPrefix(1, m%100))
		h.announceFrom([]string{"rrc00"}, 6, asPrefix(1, m%100), 3356, 64500)
		h.run(time.Minute, 10*time.Second)
	}
	h.take()

	// One peer of rrc00 drops its whole table: 2000 prefixes withdrawn by
	// that one session, including all 100 prefixes of AS64500.
	for i := 0; i < 2000; i++ {
		h.withdraw("rrc00", 0, asPrefix(1+i/250, i%250))
	}
	h.run(3*time.Minute, 10*time.Second)
	h.expectNone("one session withdrawing everything is a session event, not an Internet event")
	if h.g.counters.PeerResetsRecognised != 1 {
		t.Errorf("recognised resets %d, want 1", h.g.counters.PeerResetsRecognised)
	}
	// And the same when it announces everything again.
	for i := 0; i < 2000; i++ {
		h.announce("rrc00", 0, asPrefix(1+i/250, i%250), 3356, 64500)
	}
	h.run(3*time.Minute, 10*time.Second)
	h.expectNone("re-announcement by one session")
}

func TestMassWithdrawalRateAboveCollectorBaseline(t *testing.T) {
	h := newHarness(t, func(o *DetectorOptions) { o.WithdrawalMinPrefixes = 100_000 }) // rate rule only
	// 30 ordinary minutes at rrc00: between 20 and 29 prefixes withdrawn by
	// four peer networks each.
	for m := 0; m < 30; m++ {
		for i := 0; i < 20+m%10; i++ {
			h.withdrawFrom([]string{"rrc00"}, 0, 4, asPrefix(m, i))
		}
		h.run(time.Minute, 10*time.Second)
	}
	h.expectNone("ordinary minutes")

	// A busy minute, but below WithdrawalRateMin (200): no finding even
	// though it is far above the baseline.
	for i := 0; i < 150; i++ {
		h.withdrawFrom([]string{"rrc00"}, 0, 4, asPrefix(100, i))
	}
	h.run(time.Minute, 10*time.Second)
	h.expectNone("150 corroborated prefixes is below the minimum")

	// 1500 prefixes withdrawn by four peer networks within one minute.
	for i := 0; i < 1500; i++ {
		h.withdrawFrom([]string{"rrc00"}, 0, 4, asPrefix(101+i/250, i%250))
	}
	h.run(time.Minute, 10*time.Second)
	n := h.expectOne(KindMassWithdrawal)
	if n.Details["rule"] != "rate" || n.ScopeType != "global" || n.ScopeID != "rrc00" || n.Fingerprint != "bgp_mass_withdrawal|collector|rrc00" {
		t.Errorf("finding %+v", n)
	}
	if n.Details["corroborated_prefixes"] != 1500 || n.Details["withdrawals"] != 6000 || n.Details["withdrawing_peers"] != 4 {
		t.Errorf("details %v", n.Details)
	}
	if *n.Observed != 1500 || *n.Baseline < 20 || *n.Baseline > 30 || *n.Deviation < 8 {
		t.Errorf("observed %v baseline %v deviation %v", *n.Observed, *n.Baseline, *n.Deviation)
	}
	if !strings.HasPrefix(n.Summary, "rrc00 saw 1500 prefixes withdrawn by at least 3 peer networks each within one minute, baseline 2") {
		t.Errorf("summary %q", n.Summary)
	}

	// It goes on for two minutes: no second finding.
	for m := 0; m < 2; m++ {
		for i := 0; i < 1000; i++ {
			h.withdrawFrom([]string{"rrc00"}, 0, 4, asPrefix(120+m*5+i/250, i%250))
		}
		h.run(time.Minute, 10*time.Second)
	}
	h.expectNone("reported once")

	// Five quiet minutes close it.
	h.run(4*time.Minute, 10*time.Second)
	h.expectNone("not yet five quiet minutes")
	h.run(2*time.Minute, 10*time.Second)
	got := h.take()
	if len(got) != 1 || !got[0].Resolved || got[0].Fingerprint != n.Fingerprint {
		t.Fatalf("want a resolution, got %s", summaries(got))
	}
}

func TestMassWithdrawalRateNeedsBaseline(t *testing.T) {
	h := newHarness(t, func(o *DetectorOptions) { o.WithdrawalMinPrefixes = 100_000 })
	// Ten minutes of history are fewer than WithdrawalBaselineMin (20).
	for m := 0; m < 10; m++ {
		h.withdrawFrom([]string{"rrc00"}, 0, 4, asPrefix(m, 0))
		h.run(time.Minute, 10*time.Second)
	}
	for i := 0; i < 1500; i++ {
		h.withdrawFrom([]string{"rrc00"}, 0, 4, asPrefix(101+i/250, i%250))
	}
	h.run(2*time.Minute, 10*time.Second)
	h.expectNone("no baseline yet")
}

// ---------------------------------------------------------------------------
// Instability
// ---------------------------------------------------------------------------

func TestChurnFarAboveBaseline(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.tick() // the churn windows start here
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
	// Seven quiet windows of ten minutes with two updates each.
	for w := 0; w < 7; w++ {
		h.announce("rrc00", 1, "203.0.113.0/24", 3356, 64496)
		h.announce("rrc00", 2, "203.0.113.0/24", 1299, 64496)
		h.run(10*time.Minute, 10*time.Second)
	}
	h.expectNone("baseline windows")

	// The prefix flaps at 20 peers: 600 updates in one window.
	for round := 0; round < 15; round++ {
		for i := 0; i < 20; i++ {
			c := threeCollectors[i%3]
			h.withdraw(c, (i%3)*1000+i/3, "203.0.113.0/24")
			h.announce(c, (i%3)*1000+i/3, "203.0.113.0/24", 3356, 64496)
		}
		h.run(30*time.Second, 10*time.Second)
	}
	h.run(3*time.Minute, 10*time.Second)
	n := h.expectOne(KindInstability)
	if n.AnomalyKind != AnomalyInstability || n.Fingerprint != "bgp_instability|203.0.113.0/24" || n.Severity != SeverityModerate {
		t.Errorf("finding %s %s %s", n.AnomalyKind, n.Fingerprint, n.Severity)
	}
	if n.Details["updates"] != 600 || n.Details["peers"] != 20 || *n.Baseline != 2 {
		t.Errorf("details %v baseline %v", n.Details, *n.Baseline)
	}
	if want := "203.0.113.0/24 had 600 updates from 20 peers in 10 minutes, baseline 2 per window"; n.Summary != want {
		t.Errorf("summary\n got %q\nwant %q", n.Summary, want)
	}

	// A calm window closes it.
	h.run(10*time.Minute, 10*time.Second)
	got := h.take()
	if len(got) != 1 || !got[0].Resolved || got[0].Fingerprint != n.Fingerprint {
		t.Fatalf("want a resolution, got %s", summaries(got))
	}
	// The unstable window did not become part of the baseline.
	ps := h.g.table.prefixes[netip.MustParsePrefix("203.0.113.0/24")]
	for _, v := range ps.churnHistory {
		if v > 100 {
			t.Errorf("history holds %d", v)
		}
	}
}

func TestChurnNotReportedWithoutCause(t *testing.T) {
	tests := []struct {
		name     string
		baseline int // quiet windows before the burst
		peers    int // peers taking part in the burst
		updates  int
	}{
		{"no baseline yet", 3, 20, 600},
		{"one noisy peer", 7, 1, 600},
		{"two noisy peers", 7, 2, 600},
		{"below the minimum", 7, 20, 180},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
			h.tick()
			h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)
			for w := 0; w < tc.baseline; w++ {
				h.announce("rrc00", 1, "203.0.113.0/24", 3356, 64496)
				h.run(10*time.Minute, 10*time.Second)
			}
			for i := 0; i < tc.updates; i++ {
				p := i % tc.peers
				h.announce(threeCollectors[p%3], (p%3)*1000+p/3, "203.0.113.0/24", uint32(1000+i), 64496)
			}
			h.run(11*time.Minute, 10*time.Second)
			h.expectNone(tc.name)
		})
	}
}

func TestChurnWarmupWindowIsIgnored(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.tick()
	for w := 0; w < 7; w++ {
		h.announce("rrc00", 1, "203.0.113.0/24", 3356, 64496)
		h.run(10*time.Minute, 10*time.Second)
	}
	// A reconnect: every peer sends the prefix again.
	h.g.Reconnected(h.now, time.Minute, h.now.Add(2*time.Minute))
	for round := 0; round < 20; round++ {
		h.announceFrom(threeCollectors, 10, "203.0.113.0/24", uint32(3000+round), 64496)
	}
	h.run(11*time.Minute, 10*time.Second)
	h.expectNone("the burst after a reconnect is not instability")
	ps := h.g.table.prefixes[netip.MustParsePrefix("203.0.113.0/24")]
	if len(ps.churnHistory) != 7 {
		t.Errorf("history has %d windows, the warm-up window must not be remembered", len(ps.churnHistory))
	}
}

// ---------------------------------------------------------------------------
// Route leak suspicion
// ---------------------------------------------------------------------------

func TestLeakPattern(t *testing.T) {
	g := newEngine(DefaultDetectorOptions(), newStateTable(10, 10), nil, nil)
	tests := []struct {
		name string
		path []uint32
		want [3]uint32
		ok   bool
	}{
		{"tier 1, small AS, tier 1", []uint32{65001, 1299, 64500, 3356, 64496}, [3]uint32{1299, 64500, 3356}, true},
		{"with prepending", []uint32{65001, 1299, 1299, 64500, 64500, 64500, 3356, 64496}, [3]uint32{1299, 64500, 3356}, true},
		{"ordinary path", []uint32{65001, 1299, 3356, 64496}, [3]uint32{}, false},
		{"customer of one tier 1", []uint32{65001, 1299, 64500, 64496}, [3]uint32{}, false},
		{"large transit network in the middle", []uint32{65001, 1299, 6939, 3356, 64496}, [3]uint32{}, false},
		{"same tier 1 on both sides", []uint32{65001, 1299, 64500, 1299, 64496}, [3]uint32{}, false},
		{"sibling ASNs of one operator", []uint32{65001, 701, 702, 3356, 64496}, [3]uint32{}, false},
		{"tier 1 in the middle", []uint32{65001, 1299, 2914, 3356, 64496}, [3]uint32{}, false},
		{"too short", []uint32{1299, 64500}, [3]uint32{}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := g.findLeakPattern(tc.path)
			if ok != tc.ok || got != tc.want {
				t.Errorf("got %v %v, want %v %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestLeakSuspected(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.announceFrom(threeCollectors, 10, "203.0.113.0/24", 3356, 64496)

	// Two peer networks see the prefix behind AS1299 AS64500 AS3356.
	h.announce("rrc00", 0, "203.0.113.0/24", 1299, 64500, 3356, 64496)
	h.announce("rrc01", 1000, "203.0.113.0/24", 1299, 64500, 3356, 64496)
	h.expectNone("two peer networks are below LeakMinPeerASNs")
	h.announce("rrc03", 2000, "203.0.113.0/24", 1299, 64500, 3356, 64496)
	n := h.expectOne(KindLeakSuspected)
	if n.Severity != SeverityMinor || n.Details["confidence"] != "low" || n.Details["heuristic"] != "tier1_valley" {
		t.Errorf("severity %s details %v", n.Severity, n.Details)
	}
	if n.Details["suspected_leaker"] != uint32(64500) || n.Fingerprint != "bgp_leak_suspected|203.0.113.0/24|64500" {
		t.Errorf("leaker %v, fingerprint %s", n.Details["suspected_leaker"], n.Fingerprint)
	}
	want := "Possible route leak for 203.0.113.0/24: AS64500 appears between AS1299 and AS3356 in paths from 3 peer networks on 3 collectors; low confidence"
	if n.Summary != want {
		t.Errorf("summary\n got %q\nwant %q", n.Summary, want)
	}
	if !strings.Contains(n.Details["note"].(string), "Wikipedia") {
		t.Errorf("the note must name the source of the tier 1 list: %v", n.Details["note"])
	}
	// The origin did not change, so there is no origin finding.
	h.expectNone("leak only")

	// The paths go back to normal; 30 minutes later the finding closes.
	h.announce("rrc00", 0, "203.0.113.0/24", 3356, 64496)
	h.announce("rrc01", 1000, "203.0.113.0/24", 3356, 64496)
	h.announce("rrc03", 2000, "203.0.113.0/24", 3356, 64496)
	h.run(29*time.Minute, time.Minute)
	h.expectNone("LeakClearAfter not reached")
	h.run(3*time.Minute, time.Minute)
	got := h.take()
	if len(got) != 1 || !got[0].Resolved {
		t.Fatalf("want a resolution, got %s", summaries(got))
	}
}

func TestLeakDisabled(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.g.opt.LeakEnabled = false
	for i := 0; i < 10; i++ {
		h.announce(threeCollectors[i%3], (i%3)*1000+i, "203.0.113.0/24", 1299, 64500, 3356, 64496)
	}
	h.expectNone("leak heuristic switched off")
}

// ---------------------------------------------------------------------------
// Watchlist changes and restarts
// ---------------------------------------------------------------------------

func TestFindingsCloseWhenPrefixLeavesWatchlist(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496), watch("198.51.100.0/24", 64496))
	h.announceFrom(threeCollectors, 4, "203.0.113.0/24", 174, 64500)
	h.expectOne(KindOriginChange)
	h.seedPrefix("198.51.100.0/24", threeCollectors, 10, 64496)
	h.withdrawFrom(threeCollectors, 0, 10, "198.51.100.0/24")
	h.run(4*time.Minute, 10*time.Second)
	h.expectOne(KindVisibilityLoss)

	h.notable = h.g.SetWatch(h.now, newWatchSet(nil))
	got := h.take()
	if len(got) != 2 || !got[0].Resolved || !got[1].Resolved {
		t.Fatalf("want two resolutions, got %s", summaries(got))
	}
	if len(h.g.table.prefixes) != 0 || h.g.table.routes != 0 {
		t.Errorf("state not dropped: %d prefixes, %d routes", len(h.g.table.prefixes), h.g.table.routes)
	}
}

func TestOriginFindingClosesWhenOriginBecomesExpected(t *testing.T) {
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496))
	h.announceFrom(threeCollectors, 4, "203.0.113.0/24", 174, 64500)
	h.expectOne(KindOriginChange)
	// The operator adds AS64500 to the expected origins.
	h.g.SetWatch(h.now, newWatchSet([]WatchEntry{watch("203.0.113.0/24", 64496, 64500)}))
	h.advance(10 * time.Second)
	h.tick()
	got := h.take()
	if len(got) != 1 || !got[0].Resolved || !strings.Contains(got[0].Summary, "AS64500 is now an expected origin") {
		t.Fatalf("got %s", summaries(got))
	}
}

func TestAdoptOpenFindingsAfterRestart(t *testing.T) {
	// A new process finds open anomalies in PostgreSQL. It has no memory
	// of them, but must be able to close them.
	h := newHarness(t, nil, watch("203.0.113.0/24", 64496), watch("198.51.100.0/24", 64496))
	open := []OpenFinding{
		{Fingerprint: "bgp_origin_change|203.0.113.0/24|64500", DetectedAt: t0.Add(-time.Hour)},
		{Fingerprint: "bgp_visibility_loss|198.51.100.0/24", DetectedAt: t0.Add(-time.Hour)},
		{Fingerprint: "bgp_origin_change|192.0.2.0/24|64500", DetectedAt: t0.Add(-time.Hour)}, // no longer watched
		{Fingerprint: "bgp_mass_withdrawal|asn|64500", DetectedAt: t0.Add(-7 * time.Hour)},
		{Fingerprint: "bgp_mass_withdrawal|collector|rrc00", DetectedAt: t0.Add(-time.Hour)},
		{Fingerprint: "garbage"},
	}
	h.notable = h.g.Adopt(h.now, open)
	got := h.take()
	if len(got) != 1 || got[0].Fingerprint != "bgp_origin_change|192.0.2.0/24|64500" || !got[0].Resolved {
		t.Fatalf("the unwatched prefix closes at once, got %s", summaries(got))
	}

	// The hijack-like origin is still carried, the lost prefix still gone.
	h.seedPrefix("203.0.113.0/24", threeCollectors, 5, 64500)
	h.expectNone("the adopted finding is not reported a second time")
	h.advance(10 * time.Second)
	h.tick()
	// The mass withdrawal of AS64500 is older than WithdrawalMaxAge.
	got = h.take()
	if len(got) != 1 || got[0].Fingerprint != "bgp_mass_withdrawal|asn|64500" || !got[0].Resolved {
		t.Fatalf("got %s", summaries(got))
	}
	h.run(time.Hour, 10*time.Second)
	// rrc00 has been quiet for five minutes.
	got = h.take()
	if len(got) != 1 || got[0].Fingerprint != "bgp_mass_withdrawal|collector|rrc00" {
		t.Fatalf("got %s", summaries(got))
	}

	// The origin goes away, the lost prefix comes back.
	h.announceFrom(threeCollectors, 5, "203.0.113.0/24", 3356, 64496)
	h.announceFrom(threeCollectors, 10, "198.51.100.0/24", 3356, 64496)
	h.run(40*time.Minute, 10*time.Second)
	got = h.take()
	fps := map[string]bool{}
	for _, n := range got {
		if !n.Resolved {
			t.Errorf("unexpected detection %s", n.Summary)
		}
		fps[n.Fingerprint] = true
	}
	if len(got) != 2 || !fps["bgp_origin_change|203.0.113.0/24|64500"] || !fps["bgp_visibility_loss|198.51.100.0/24"] {
		t.Fatalf("want both adopted findings closed, got %s", summaries(got))
	}
}

// ---------------------------------------------------------------------------
// State table
// ---------------------------------------------------------------------------

func TestStateTableBounds(t *testing.T) {
	table := newStateTable(3, 5)
	watchP := netip.MustParsePrefix("203.0.113.0/24")
	ev := func(prefix string, i int, typ EventType) *Event {
		return &Event{Collector: "rrc00", PeerASN: peerASN(i), PeerIP: peerIP("rrc00", i), Type: typ, Prefix: netip.MustParsePrefix(prefix), Watched: true, Watch: watchP, OriginASN: 64496}
	}
	now := t0
	table.apply(now, ev("203.0.113.0/24", 1, Announcement))
	table.apply(now, ev("203.0.113.0/25", 1, Announcement))
	table.apply(now, ev("203.0.113.128/25", 1, Announcement))
	// The table is full of prefixes that are carried: a fourth is refused.
	if ap := table.apply(now, ev("203.0.113.0/26", 1, Announcement)); ap.ps != nil || table.rejectedPrefixes != 1 {
		t.Errorf("fourth prefix accepted, rejected=%d", table.rejectedPrefixes)
	}
	// Once a more specific is withdrawn everywhere it makes room.
	table.apply(now, ev("203.0.113.0/25", 1, Withdrawal))
	now = now.Add(time.Minute)
	if ap := table.apply(now, ev("203.0.113.0/26", 1, Announcement)); ap.ps == nil || table.evictedPrefixes != 1 {
		t.Errorf("no room made: evicted=%d", table.evictedPrefixes)
	}
	if _, ok := table.prefixes[watchP]; !ok {
		t.Error("the watchlist entry itself was evicted")
	}
	// Routes are bounded too.
	for i := 2; i < 10; i++ {
		table.apply(now, ev("203.0.113.0/24", i, Announcement))
	}
	if table.routes != 5 || table.rejectedRoutes == 0 {
		t.Errorf("routes %d, rejected %d", table.routes, table.rejectedRoutes)
	}
	// Bookkeeping stays consistent.
	n := 0
	for _, ps := range table.prefixes {
		n += len(ps.routes)
		carrying := 0
		for _, r := range ps.routes {
			if r.present {
				carrying++
			}
		}
		if carrying != ps.carrying {
			t.Errorf("%s: carrying %d, counted %d", ps.prefix, ps.carrying, carrying)
		}
	}
	if n != table.routes {
		t.Errorf("routes %d, counted %d", table.routes, n)
	}
}

func TestStateTableSeedDoesNotOverrideStream(t *testing.T) {
	table := newStateTable(10, 100)
	p := netip.MustParsePrefix("203.0.113.0/24")
	e := &Event{Collector: "rrc00", PeerASN: 65001, PeerIP: peerIP("rrc00", 1), Type: Withdrawal, Prefix: p, Watched: true, Watch: p}
	table.apply(t0, e)
	// The snapshot is older than the withdrawal the stream just delivered.
	ps := table.seed(t0, p, SeedRoute{Prefix: p, Collector: "rrc00", PeerIP: peerIP("rrc00", 1), PeerASN: 65001, OriginASN: 64496})
	table.seed(t0, p, SeedRoute{Prefix: p, Collector: "rrc00", PeerIP: peerIP("rrc00", 2), PeerASN: 65002, OriginASN: 64496})
	if carrying, known, _ := ps.visibility(); carrying != 1 || known != 2 || !ps.seeded {
		t.Errorf("carrying %d, known %d, seeded %v", carrying, known, ps.seeded)
	}
}

func TestWatchSet(t *testing.T) {
	ws := newWatchSet([]WatchEntry{
		watch("203.0.113.0/24", 64496),
		watch("203.0.113.128/25", 64497),
		watch("10.0.0.0/8"),
		watch("2001:db8::/32", 64496),
		watch("2001:db8:1::/48", 64496),
	})
	tests := []struct {
		prefix string
		want   string // covering entry, "" if none
	}{
		{"203.0.113.0/24", "203.0.113.0/24"},
		{"203.0.113.0/25", "203.0.113.0/24"},
		{"203.0.113.128/25", "203.0.113.128/25"},
		{"203.0.113.192/26", "203.0.113.128/25"}, // the most specific entry wins
		{"203.0.112.0/23", ""},                   // less specific than the entry: not watched
		{"10.20.30.0/24", "10.0.0.0/8"},
		{"11.0.0.0/8", ""},
		{"2001:db8:1:2::/64", "2001:db8:1::/48"},
		{"2001:db8:2::/48", "2001:db8::/32"},
		{"2001:db9::/32", ""},
	}
	for _, tc := range tests {
		entry, ok := ws.Lookup(netip.MustParsePrefix(tc.prefix))
		got := ""
		if ok {
			got = entry.Prefix.String()
		}
		if got != tc.want {
			t.Errorf("Lookup(%s) = %q, want %q", tc.prefix, got, tc.want)
		}
	}
	// Only prefixes that no other entry covers need a subscription.
	var roots []string
	for _, p := range ws.Roots() {
		roots = append(roots, p.String())
	}
	if got := strings.Join(roots, " "); got != "10.0.0.0/8 203.0.113.0/24 2001:db8::/32" {
		t.Errorf("roots %q", got)
	}
	var empty *watchSet
	if _, ok := empty.Lookup(netip.MustParsePrefix("10.0.0.0/8")); ok || empty.Len() != 0 || len(empty.Roots()) != 0 {
		t.Error("nil watch set matched")
	}
}

func TestRobustZ(t *testing.T) {
	tests := []struct {
		name   string
		x      float64
		sample []float64
		min    float64
		wantZ  float64
		wantM  float64
	}{
		{"flat history uses the minimum scale", 10, []float64{2, 2, 2, 2, 2}, 1, 8, 2},
		{"median and MAD", 30, []float64{10, 12, 8, 11, 9, 10, 100}, 1, 20 / 1.4826, 10},
		{"empty", 5, nil, 1, 0, 0},
	}
	for _, tc := range tests {
		z, med := robustZ(tc.x, tc.sample, tc.min)
		if diff := z - tc.wantZ; diff > 1e-9 || diff < -1e-9 || med != tc.wantM {
			t.Errorf("%s: z %v median %v, want %v %v", tc.name, z, med, tc.wantZ, tc.wantM)
		}
	}
}
