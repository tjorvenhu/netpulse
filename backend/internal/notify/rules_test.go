package notify

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func incidentEvent(typ string, mod func(*Incident)) Event {
	in := &Incident{ID: uuid.MustParse("018f0000-0000-7000-8000-00000000aaaa"), PublicID: "NP-2026-000123", Title: "Packet loss towards example CDN",
		Category: "cdn_degradation", Status: "investigating", Severity: "moderate", Impact: "degraded", Visibility: "public",
		StartedAt: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 3, 12, 5, 0, 0, time.UTC),
		Countries: []string{"DE", "NL"}, ASNs: []int64{3320, 1299}, Providers: []string{"example-cdn"},
		NodesAffected: 12, NodesObserving: 40, ASNsAffected: 5}
	if mod != nil {
		mod(in)
	}
	return Event{ID: typ + ":x", Type: typ, At: in.UpdatedAt, Incident: in}
}

func nodeEvent(typ string, owner *uuid.UUID, ownership string) Event {
	return Event{ID: typ + ":n", Type: typ, At: time.Date(2026, 12, 3, 12, 5, 0, 0, time.UTC), Node: &Node{
		ID: uuid.MustParse("018f0000-0000-7000-8000-00000000bbbb"), Name: "DE-FRA-DC-001", DisplayName: "Rack 4", PublicID: "n-7f3a9c",
		From: "online", To: "offline", Reason: "no heartbeat from 203.0.113.7 for 180 s", Country: "DE", City: "Frankfurt",
		ASN: 3320, ASName: "DTAG", Ownership: ownership, OwnerUserID: owner}}
}

func TestFilterMatchingMatrix(t *testing.T) {
	created := incidentEvent(EventIncidentCreated, nil)
	minor := incidentEvent(EventIncidentCreated, func(i *Incident) { i.Severity = "minor" })
	nowhere := incidentEvent(EventIncidentCreated, func(i *Incident) { i.Countries, i.ASNs, i.Providers = nil, nil, nil })
	node := nodeEvent(EventNodeOffline, nil, "community")
	release := Event{Type: EventAgentRelease, Release: &Release{Version: "1.4.0", Channel: "stable"}}
	problem := Event{Type: EventPlatformProblem, Problem: &Problem{Title: "Ingest queue is growing", Severity: "major"}}
	resolved := Event{Type: EventPlatformResolved, Problem: &Problem{Title: "Ingest queue is normal again", Severity: "major"}}
	routing := Event{Type: EventRoutingAnomaly, Problem: &Problem{Title: "bgp_origin_change", Category: "bgp_origin_change", Severity: "moderate", ASNs: []int64{64500}}}

	cases := []struct {
		name   string
		filter string
		ev     Event
		want   bool
	}{
		{"empty filter matches an incident", `{}`, created, true},
		{"empty filter matches a node event", `{}`, node, true},
		{"empty lists do not restrict", `{"events":[],"categories":[],"countries":[],"asns":[],"providers":[]}`, created, true},
		{"event listed", `{"events":["incident.created","incident.resolved"]}`, created, true},
		{"event not listed", `{"events":["incident.resolved"]}`, created, false},
		{"node event not listed", `{"events":["incident.created"]}`, node, false},
		{"severity at the threshold", `{"min_severity":"moderate"}`, created, true},
		{"severity above the threshold", `{"min_severity":"minor"}`, created, true},
		{"severity below the threshold", `{"min_severity":"moderate"}`, minor, false},
		{"severity critical only", `{"min_severity":"critical"}`, created, false},
		{"severity does not restrict node events", `{"min_severity":"critical"}`, node, true},
		{"severity does not restrict releases", `{"min_severity":"critical"}`, release, true},
		{"severity restricts platform problems", `{"min_severity":"critical"}`, problem, false},
		{"severity lets a major platform problem through", `{"min_severity":"major"}`, problem, true},
		{"the end of a problem is its own event", `{"events":["platform.problem"]}`, resolved, false},
		{"the end of a problem chosen", `{"events":["platform.problem","platform.problem.resolved"]}`, resolved, true},
		{"severity applies to the end of a problem", `{"min_severity":"critical"}`, resolved, false},
		{"category match", `{"categories":["cdn_degradation","isp_outage"]}`, created, true},
		{"category mismatch", `{"categories":["isp_outage"]}`, created, false},
		{"category does not restrict node events", `{"categories":["isp_outage"]}`, node, true},
		{"category of a routing anomaly", `{"categories":["bgp_origin_change"]}`, routing, true},
		{"category mismatch of a routing anomaly", `{"categories":["rpki_invalid"]}`, routing, false},
		{"country match", `{"countries":["NL"]}`, created, true},
		{"country is case insensitive", `{"countries":["nl"]}`, created, true},
		{"country mismatch", `{"countries":["FR"]}`, created, false},
		{"country filter and an incident without countries", `{"countries":["DE"]}`, nowhere, false},
		{"country of a node", `{"countries":["DE"]}`, node, true},
		{"country mismatch of a node", `{"countries":["FR"]}`, node, false},
		{"country does not restrict releases", `{"countries":["FR"]}`, release, true},
		{"asn match", `{"asns":[1299]}`, created, true},
		{"asn mismatch", `{"asns":[64500]}`, created, false},
		{"asn of a node", `{"asns":[3320]}`, node, true},
		{"asn of a routing anomaly", `{"asns":[64500]}`, routing, true},
		{"provider match", `{"providers":["example-cdn"]}`, created, true},
		{"provider mismatch", `{"providers":["other"]}`, created, false},
		{"provider does not restrict node events", `{"providers":["other"]}`, node, true},
		{"node ownership match", `{"node_ownership":["community"]}`, node, true},
		{"node ownership mismatch", `{"node_ownership":["platform"]}`, node, false},
		{"node ownership does not restrict incidents", `{"node_ownership":["platform"]}`, created, true},
		{"report listed", `{"events":["report.created"]}`, reportEvent("opt_out", "x.example"), true},
		{"report not listed", `{"events":["platform.problem"]}`, reportEvent("opt_out", "x.example"), false},
		{"severity does not restrict reports", `{"min_severity":"critical"}`, reportEvent("abuse", ""), true},
		{"countries do not restrict reports", `{"countries":["FR"],"asns":[64500],"categories":["isp_outage"]}`, reportEvent("abuse", ""), true},
		{"all dimensions must match", `{"events":["incident.created"],"min_severity":"minor","categories":["cdn_degradation"],"countries":["DE"],"asns":[3320],"providers":["example-cdn"]}`, created, true},
		{"one failing dimension is enough", `{"events":["incident.created"],"min_severity":"minor","categories":["cdn_degradation"],"countries":["DE"],"asns":[3320],"providers":["other"]}`, created, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := ParseFilter([]byte(c.filter))
			if err != nil {
				t.Fatal(err)
			}
			if got := f.Matches(c.ev); got != c.want {
				t.Errorf("Matches = %v, want %v", got, c.want)
			}
		})
	}
}

func TestParseFilterRefusesTypos(t *testing.T) {
	for _, raw := range []string{`{"events":["incident.create"]}`, `{"min_severity":"high"}`, `{"node_ownership":["mine"]}`, `{"asns":["AS1"]}`, `[`} {
		if _, err := ParseFilter([]byte(raw)); err == nil {
			t.Errorf("ParseFilter(%s) accepted", raw)
		}
	}
	if f, err := ParseFilter(nil); err != nil || !f.Matches(incidentEvent(EventIncidentCreated, nil)) {
		t.Errorf("empty filter: %v", err)
	}
}

func TestOwnershipBoundary(t *testing.T) {
	alice, bob := uuid.MustParse("018f0000-0000-7000-8000-0000000000a1"), uuid.MustParse("018f0000-0000-7000-8000-0000000000b0")
	public := incidentEvent(EventIncidentCreated, nil)
	internal := incidentEvent(EventIncidentCreated, func(i *Incident) { i.Visibility = "internal" })
	cases := []struct {
		name  string
		ev    Event
		owner *uuid.UUID
		want  bool
	}{
		{"platform sees a public incident", public, nil, true},
		{"platform sees an internal incident", internal, nil, true},
		{"user sees a public incident", public, &alice, true},
		{"user does not see an internal incident", internal, &alice, false},
		{"platform sees every node", nodeEvent(EventNodeOffline, &alice, "community"), nil, true},
		{"owner sees the own node", nodeEvent(EventNodeOffline, &alice, "community"), &alice, true},
		{"user does not see the node of another user", nodeEvent(EventNodeOffline, &alice, "community"), &bob, false},
		{"user does not see a platform node", nodeEvent(EventNodeOffline, nil, "platform"), &bob, false},
		{"user does not see platform problems", Event{Type: EventPlatformProblem, Problem: &Problem{Title: "x"}}, &alice, false},
		{"user does not see the end of platform problems", Event{Type: EventPlatformResolved, Problem: &Problem{Title: "x"}}, &alice, false},
		{"platform sees the end of platform problems", Event{Type: EventPlatformResolved, Problem: &Problem{Title: "x"}}, nil, true},
		{"user does not see routing anomalies", Event{Type: EventRoutingAnomaly, Problem: &Problem{Title: "x"}}, &alice, false},
		{"platform sees routing anomalies", Event{Type: EventRoutingAnomaly, Problem: &Problem{Title: "x"}}, nil, true},
		{"user sees a stable release", Event{Type: EventAgentRelease, Release: &Release{Version: "1", Channel: "stable"}}, &alice, true},
		{"user does not see a canary release", Event{Type: EventAgentRelease, Release: &Release{Version: "1", Channel: "canary"}}, &alice, false},
		{"platform sees a canary release", Event{Type: EventAgentRelease, Release: &Release{Version: "1", Channel: "canary"}}, nil, true},
		{"platform sees a report", reportEvent("opt_out", "203.0.113.0/24"), nil, true},
		{"user does not see a report", reportEvent("opt_out", "203.0.113.0/24"), &alice, false},
		{"user does not see a report naming a node", reportEvent("abuse", "n-7f3a9c"), &bob, false},
	}
	for _, c := range cases {
		if got := visible(c.ev, c.owner); got != c.want {
			t.Errorf("%s: visible = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMatchRulesPicksOneRulePerChannel(t *testing.T) {
	alice, bob := uuid.MustParse("018f0000-0000-7000-8000-0000000000a1"), uuid.MustParse("018f0000-0000-7000-8000-0000000000b0")
	ch := func(n byte) uuid.UUID { return uuid.UUID{15: n} }
	rules := []rule{
		{ID: ch(101), ChannelID: ch(1), Digest: DigestDaily},
		{ID: ch(102), ChannelID: ch(1), Digest: DigestImmediate},
		{ID: ch(103), ChannelID: ch(1), Digest: DigestHourly},
		{ID: ch(104), ChannelID: ch(2), Digest: DigestHourly, Filter: Filter{Events: []string{EventIncidentResolved}}},
		{ID: ch(105), Owner: &alice, ChanOwner: &alice, ChannelID: ch(3)},
		// A rule of one user on the channel of another user never fires, whatever is in the table.
		{ID: ch(106), Owner: &bob, ChanOwner: &alice, ChannelID: ch(3)},
		{ID: ch(107), Owner: nil, ChanOwner: &bob, ChannelID: ch(4)},
		{ID: ch(108), Owner: &bob, ChanOwner: nil, ChannelID: ch(5)},
	}
	got := matchRules(nodeEvent(EventNodeOffline, &alice, "community"), rules)
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ID.String()[34:])
	}
	// 0x66 is rule 102 (immediate wins on channel 1), 0x69 is rule 105 (the owner's own channel).
	if strings.Join(ids, ",") != "66,69" {
		t.Errorf("matched rules %v", ids)
	}
	got = matchRules(nodeEvent(EventNodeOffline, &bob, "community"), rules)
	if len(got) != 1 || got[0].ChannelID != ch(1) {
		t.Errorf("node of bob reached %d channels, want the platform channel only", len(got))
	}
}

func TestSealer(t *testing.T) {
	s := testSealer(t)
	plain := []byte(`{"url":"https://hooks.example.org/secret-path"}`)
	a, b := s.Seal(plain), s.Seal(plain)
	if bytes.Equal(a, b) {
		t.Error("two seals of the same text are equal: the nonce is not random")
	}
	if bytes.Contains(a, []byte("secret-path")) {
		t.Error("sealed data contains the plain text")
	}
	got, err := s.Open(a)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
	tampered := append([]byte(nil), a...)
	tampered[len(tampered)-1] ^= 1
	for name, data := range map[string][]byte{"tampered": tampered, "truncated": a[:10], "empty": nil, "other version": append([]byte{2}, a[1:]...)} {
		if _, err := s.Open(data); !errors.Is(err, ErrSealed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other, _ := NewAESGCMSealer(bytes.Repeat([]byte{8}, 32))
	if _, err := other.Open(a); !errors.Is(err, ErrSealed) {
		t.Errorf("other key: %v", err)
	}
	for _, n := range []int{0, 16, 31, 33} {
		if _, err := NewAESGCMSealer(make([]byte, n)); err == nil {
			t.Errorf("key of %d bytes accepted", n)
		}
	}
}

func TestSignature(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	body := []byte(`{"id":"1"}`)
	sig := Sign("secret-key-0123456789", "1796299200", body)
	if !strings.HasPrefix(sig, "sha256=") || len(sig) != 7+64 {
		t.Fatalf("signature %q", sig)
	}
	ts := "1796299200" // 2026-12-03T12:00:00Z
	if !VerifySignature("secret-key-0123456789", ts, body, sig, now, 5*time.Minute) {
		t.Error("valid signature refused")
	}
	bad := []struct {
		name, secret, ts string
		body             []byte
		sig              string
		now              time.Time
	}{
		{"other secret", "other", ts, body, sig, now},
		{"changed body", "secret-key-0123456789", ts, []byte(`{"id":"2"}`), sig, now},
		{"changed timestamp", "secret-key-0123456789", "1796299201", body, sig, now},
		{"replayed later", "secret-key-0123456789", ts, body, sig, now.Add(6 * time.Minute)},
		{"from the future", "secret-key-0123456789", ts, body, sig, now.Add(-6 * time.Minute)},
		{"no timestamp", "secret-key-0123456789", "", body, sig, now},
		{"empty signature", "secret-key-0123456789", ts, body, "", now},
	}
	for _, c := range bad {
		if VerifySignature(c.secret, c.ts, c.body, c.sig, c.now, 5*time.Minute) {
			t.Errorf("%s: accepted", c.name)
		}
	}
}

func TestIncidentEventsFromStateChanges(t *testing.T) {
	started := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	now := started.Add(time.Hour)
	in := incidentEvent("", nil).Incident
	in.UpdatedAt = now
	types := func(evs []Event) string {
		var s []string
		for _, e := range evs {
			s = append(s, e.Type)
		}
		return strings.Join(s, ",")
	}
	with := func(status, severity string) Incident {
		c := *in
		c.Status, c.Severity = status, severity
		if status == "resolved" {
			c.ResolvedAt = &now
		}
		return c
	}
	cases := []struct {
		name     string
		in       Incident
		detected time.Time
		prev     *incidentState
		want     string
	}{
		{"new incident", with("investigating", "moderate"), now, nil, EventIncidentCreated},
		{"new and already resolved", with("resolved", "moderate"), now, nil, EventIncidentCreated + "," + EventIncidentResolved},
		{"new false positive is never announced", with("false_positive", "moderate"), now, nil, ""},
		{"older than the engine and closed", with("resolved", "moderate"), started.Add(-time.Hour), nil, ""},
		{"older than the engine and open again", with("investigating", "moderate"), started.Add(-time.Hour), nil, EventIncidentUpdated},
		{"nothing changed", with("investigating", "moderate"), now, &incidentState{Status: "investigating", Severity: "moderate"}, ""},
		{"status changed", with("confirmed", "moderate"), now, &incidentState{Status: "investigating", Severity: "moderate"}, EventIncidentUpdated},
		{"severity changed", with("investigating", "major"), now, &incidentState{Status: "investigating", Severity: "moderate"}, EventIncidentUpdated},
		{"resolved", with("resolved", "moderate"), now, &incidentState{Status: "monitoring", Severity: "moderate"}, EventIncidentResolved},
		{"closed as false positive", with("false_positive", "moderate"), now, &incidentState{Status: "suspected", Severity: "moderate"}, EventIncidentResolved},
		{"reopened", with("investigating", "moderate"), now, &incidentState{Status: "resolved", Severity: "moderate"}, EventIncidentUpdated},
	}
	for _, c := range cases {
		var prev incidentState
		if c.prev != nil {
			prev = *c.prev
		}
		evs := incidentEvents(c.in, c.detected, prev, c.prev != nil, started, now, 24*time.Hour)
		if got := types(evs); got != c.want {
			t.Errorf("%s: events %q, want %q", c.name, got, c.want)
		}
		for _, e := range evs {
			if e.ID == "" || e.validate() != nil {
				t.Errorf("%s: invalid event %+v", c.name, e)
			}
		}
	}
	// The same state read twice gives the same ID: that is what makes a repeated poll harmless.
	a := incidentEvents(with("confirmed", "major"), now, incidentState{Status: "investigating", Severity: "moderate"}, true, started, now, time.Hour)
	b := incidentEvents(with("confirmed", "major"), now, incidentState{Status: "investigating", Severity: "moderate"}, true, started, now, time.Hour)
	if a[0].ID != b[0].ID || len(a[0].Changes) != 2 {
		t.Errorf("ids %q and %q, changes %v", a[0].ID, b[0].ID, a[0].Changes)
	}
}
