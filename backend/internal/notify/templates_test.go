package notify

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testOptions() Options {
	return Options{BrandName: "NetPulse", SiteURL: "https://netpulse.example", IncidentURL: "https://netpulse.example/incidents/%s",
		AdminURL: "https://ops.netpulse.example", ManageURL: "https://netpulse.example/portal/notifications", MaxImmediatePerHour: 20}
}

func viewEngine() *Engine { return &Engine{o: testOptions()} }

// sampleMessages returns one message of every kind and event type, built
// from data that itself follows the wording rules, so every violation found
// comes from a template.
func sampleMessages(lang, audience string) map[string]Message {
	e := viewEngine()
	owner := uuid.MustParse("018f0000-0000-7000-8000-0000000000a1")
	resolvedAt := time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC)
	events := map[string]Event{
		EventIncidentCreated: incidentEvent(EventIncidentCreated, nil),
		EventIncidentUpdated: func() Event {
			ev := incidentEvent(EventIncidentUpdated, func(i *Incident) { i.Status, i.Severity = "confirmed", "major" })
			ev.Changes = []Change{{Field: "status", From: "investigating", To: "confirmed"}, {Field: "severity", From: "moderate", To: "major"}}
			return ev
		}(),
		"incident.reopened": func() Event {
			ev := incidentEvent(EventIncidentUpdated, nil)
			ev.Changes = []Change{{Field: "status", To: "investigating"}}
			return ev
		}(),
		EventIncidentResolved: incidentEvent(EventIncidentResolved, func(i *Incident) { i.Status, i.ResolvedAt = "resolved", &resolvedAt }),
		"incident.false":      incidentEvent(EventIncidentResolved, func(i *Incident) { i.Status = "false_positive" }),
		EventNodeOffline:      nodeEvent(EventNodeOffline, &owner, "community"),
		EventNodeOnline:       nodeEvent(EventNodeOnline, &owner, "community"),
		EventNodeQuarantined:  nodeEvent(EventNodeQuarantined, &owner, "community"),
		EventAgentRelease:     {ID: "agent.release:1.4.0", Type: EventAgentRelease, At: resolvedAt, Release: &Release{Version: "1.4.0", Channel: "stable"}},
	}
	if audience == AudiencePlatform {
		events[EventPlatformProblem] = Event{ID: "p1", Type: EventPlatformProblem, At: resolvedAt,
			Problem: &Problem{Title: "Ingest queue is growing", Detail: "The queue holds 120000 results.", Severity: "major"}}
		events[EventPlatformResolved] = Event{ID: "p1r", Type: EventPlatformResolved, At: resolvedAt,
			Problem: &Problem{Title: "Server component ingest works again", Detail: "Its health check reports ok.", Severity: "major"}}
		events[EventRoutingAnomaly] = Event{ID: "r1", Type: EventRoutingAnomaly, At: resolvedAt,
			Problem: &Problem{Title: "bgp_origin_change", Category: "bgp_origin_change", Detail: "prefix 192.0.2.0/24", Severity: "moderate", ASNs: []int64{64500}}}
		events[EventReportCreated] = reportEvent("opt_out", "203.0.113.0/24")
		events["report.untargeted"] = reportEvent("other", "")
	}
	out := map[string]Message{}
	var items []EventView
	for name, ev := range events {
		v := e.view(ev, audience)
		items = append(items, v)
		out[name] = Message{Version: 1, Kind: kindEvent, Audience: audience, Lang: lang, Rule: "Major incidents", Event: &v}
	}
	until := time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC)
	out["digest.hourly"] = Message{Version: 1, Kind: kindDigest, Audience: audience, Lang: lang, Rule: "Hourly", Period: DigestHourly, Until: &until, Items: items, Omitted: 3}
	out["digest.daily"] = Message{Version: 1, Kind: kindDigest, Audience: audience, Lang: lang, Rule: "Daily", Period: DigestDaily, Until: &until, Items: items}
	out["summary.burst"] = Message{Version: 1, Kind: kindSummary, Audience: audience, Lang: lang, Period: holdBurst, Until: &until, Items: items}
	out["test"] = Message{Version: 1, Kind: kindTest, Audience: audience, Lang: lang}
	return out
}

func TestTemplatesFollowTheWordingRules(t *testing.T) {
	forbidden := []string{"!", "\u2013", "\u2014", " - ", "  -", "%!", "%s", "%d", "<nil>", "{{"}
	for _, lang := range []string{"en", "de"} {
		for _, audience := range []string{AudiencePlatform, AudienceOwner} {
			for name, m := range sampleMessages(lang, audience) {
				r := render(testOptions(), m)
				if strings.TrimSpace(r.Subject) == "" || strings.TrimSpace(r.Text) == "" || !strings.HasPrefix(r.Subject, "[NetPulse] ") {
					t.Errorf("%s/%s/%s: empty subject or text: %q", lang, audience, name, r.Subject)
				}
				if strings.ContainsAny(r.Subject, "\r\n") {
					t.Errorf("%s/%s/%s: subject has a line break", lang, audience, name)
				}
				// The HTML part has the doctype, which is the one allowed "!".
				html := strings.TrimPrefix(r.HTML, "<!doctype html>")
				for _, bad := range forbidden {
					for part, text := range map[string]string{"subject": r.Subject, "text": r.Text, "html": html} {
						if strings.Contains(text, bad) {
							t.Errorf("%s/%s/%s: %s contains %q:\n%s", lang, audience, name, part, bad, text)
						}
					}
				}
			}
		}
	}
	v := renderVerification(testOptions(), "de", "12345678", "https://netpulse.example/verify?c=1")
	w := renderVerification(testOptions(), "en", "12345678", "")
	for _, r := range []Rendered{v, w} {
		for _, bad := range forbidden {
			if strings.Contains(r.Text, bad) || strings.Contains(r.Subject, bad) {
				t.Errorf("verification contains %q:\n%s", bad, r.Text)
			}
		}
		if !strings.Contains(r.Text, "12345678") {
			t.Errorf("verification without code:\n%s", r.Text)
		}
	}
}

func TestIncidentMessageContent(t *testing.T) {
	msgs := sampleMessages("en", AudienceOwner)
	r := render(testOptions(), msgs[EventIncidentCreated])
	if r.Subject != "[NetPulse] New incident NP-2026-000123: Packet loss towards example CDN" {
		t.Errorf("subject = %q", r.Subject)
	}
	want := "New incident NP-2026-000123: Packet loss towards example CDN\n" +
		"\n" +
		"Category: CDN degradation\n" +
		"Severity: moderate\n" +
		"Status: investigating\n" +
		"Impact: degraded service\n" +
		"Started: 2026-12-03 12:00 UTC\n" +
		"Countries: DE, NL\n" +
		"Networks: AS3320, AS1299\n" +
		"Providers: example-cdn\n" +
		"Coverage: 12 of 40 observing nodes affected, in 5 networks\n" +
		"\n" +
		"Details: https://netpulse.example/incidents/NP-2026-000123\n" +
		"\n" +
		"Sent by NetPulse because of the rule \"Major incidents\".\n" +
		"Change notifications: https://netpulse.example/portal/notifications\n"
	if r.Text != want {
		t.Errorf("text:\n%s\nwant:\n%s", r.Text, want)
	}
	if !strings.Contains(r.HTML, `<a href="https://netpulse.example/incidents/NP-2026-000123">Details</a>`) || !strings.Contains(r.HTML, "<td>Severity</td><td>moderate</td>") {
		t.Errorf("html = %s", r.HTML)
	}

	de := render(testOptions(), sampleMessages("de", AudienceOwner)[EventIncidentUpdated])
	for _, s := range []string{"Störung NP-2026-000123 aktualisiert: Packet loss towards example CDN", "Status geändert von in Untersuchung auf bestätigt.",
		"Schweregrad geändert von mittel auf hoch.", "Kategorie: CDN beeinträchtigt", "Beginn: 2026-12-03 12:00 UTC", "Gesendet von NetPulse wegen der Regel „Major incidents“."} {
		if !strings.Contains(de.Text, s) {
			t.Errorf("german text misses %q:\n%s", s, de.Text)
		}
	}
	if r := render(testOptions(), msgs["incident.false"]); !strings.Contains(r.Subject, "closed as false positive") {
		t.Errorf("false positive subject = %q", r.Subject)
	}
	if r := render(testOptions(), msgs["incident.reopened"]); !strings.Contains(r.Text, "Status is now investigating.") {
		t.Errorf("reopened text:\n%s", r.Text)
	}
	if r := render(testOptions(), msgs[EventIncidentResolved]); !strings.Contains(r.Text, "Resolved: 2026-12-03 13:00 UTC") {
		t.Errorf("resolved text:\n%s", r.Text)
	}
	d := render(testOptions(), msgs["digest.hourly"])
	if d.Subject != "[NetPulse] Hourly digest: 12 notifications" || !strings.Contains(d.Text, "Hourly digest until 2026-12-03 13:00 UTC") ||
		!strings.Contains(d.Text, "* 2026-12-03 12:05 UTC: New incident NP-2026-000123: Packet loss towards example CDN\n  https://netpulse.example/incidents/NP-2026-000123") ||
		!strings.Contains(d.Text, "and 3 more.") {
		t.Errorf("digest %q:\n%s", d.Subject, d.Text)
	}
}

// What a message may say about a node depends on who reads it. The internal
// name, the address in the reason, city, network and ownership are for the
// platform. The owner gets the name the owner chose.
func TestNodeMessagesKeepInternalDataInside(t *testing.T) {
	internal := []string{"DE-FRA-DC-001", "203.0.113.7", "no heartbeat", "Frankfurt", "3320", "DTAG", "community", "018f0000-0000-7000-8000-0000000000a1", "018f0000-0000-7000-8000-00000000bbbb"}
	for _, lang := range []string{"en", "de"} {
		for name, m := range sampleMessages(lang, AudienceOwner) {
			r := render(testOptions(), m)
			payload, _ := json.Marshal(m)
			for _, s := range internal {
				// AS3320 is also in the public incident summary. Node messages are what this test is about.
				if s == "3320" && !strings.HasPrefix(name, "node.") {
					continue
				}
				for part, text := range map[string]string{"subject": r.Subject, "text": r.Text, "html": r.HTML, "payload": string(payload)} {
					if strings.HasPrefix(name, "node.") && strings.Contains(text, s) {
						t.Errorf("%s/%s: %s of an owner message contains %q", lang, name, part, s)
					}
				}
			}
		}
	}
	owner := render(testOptions(), sampleMessages("en", AudienceOwner)[EventNodeOffline])
	want := "Node Rack 4 is offline\n\nSince: 2026-12-03 12:05 UTC\nPublic ID: n-7f3a9c\nCountry: DE\n\nSent by NetPulse because of the rule \"Major incidents\".\nChange notifications: https://netpulse.example/portal/notifications\n"
	if owner.Text != want {
		t.Errorf("owner text:\n%s\nwant:\n%s", owner.Text, want)
	}
	platform := render(testOptions(), sampleMessages("en", AudiencePlatform)[EventNodeOffline])
	for _, s := range []string{"Node DE-FRA-DC-001 is offline", "City: Frankfurt", "Network: AS3320 DTAG", "Ownership: community", "Reason: no heartbeat from 203.0.113.7 for 180 s"} {
		if !strings.Contains(platform.Text, s) {
			t.Errorf("platform text misses %q:\n%s", s, platform.Text)
		}
	}
	// Without a display name the owner sees the public id, not the internal name.
	ev := nodeEvent(EventNodeOnline, nil, "community")
	ev.Node.DisplayName = "  "
	v := viewEngine().view(ev, AudienceOwner)
	if v.Node.Label != "n-7f3a9c" || v.Node.Name != "" {
		t.Errorf("label %q, name %q", v.Node.Label, v.Node.Name)
	}
	// A platform problem has no view for the owner audience at all.
	if v := viewEngine().view(Event{Type: EventPlatformProblem, Problem: &Problem{Title: "secret"}}, AudienceOwner); v.Problem != nil {
		t.Error("problem view for an owner")
	}
}

func TestPlatformResolvedMessage(t *testing.T) {
	for lang, want := range map[string]string{
		"en": "Platform problem resolved: Server component ingest works again\n\nTime: 2026-12-03 13:00 UTC\nSeverity: major\n\nIts health check reports ok.\n",
		"de": "Plattformproblem behoben: Server component ingest works again\n\nZeit: 2026-12-03 13:00 UTC\nSchweregrad: hoch\n\nIts health check reports ok.\n",
	} {
		r := render(testOptions(), sampleMessages(lang, AudiencePlatform)[EventPlatformResolved])
		if !strings.HasPrefix(r.Text, want) {
			t.Errorf("%s text:\n%s\nwant prefix:\n%s", lang, r.Text, want)
		}
	}
	// The end of a platform problem has no view for the owner audience either.
	if v := viewEngine().view(Event{Type: EventPlatformResolved, Problem: &Problem{Title: "secret"}}, AudienceOwner); v.Problem != nil {
		t.Error("resolved problem view for an owner")
	}
	if polled(EventPlatformResolved) {
		t.Error("platform.problem.resolved has no table and must not be polled")
	}
	if err := (Event{Type: EventPlatformResolved}).validate(); err == nil {
		t.Error("a resolved platform problem without problem data passed validation")
	}
}

func TestInternalIncidentHasNoPublicLink(t *testing.T) {
	ev := incidentEvent(EventIncidentCreated, func(i *Incident) { i.Visibility = "internal" })
	if v := viewEngine().view(ev, AudiencePlatform); v.URL != "" {
		t.Errorf("internal incident links to %q", v.URL)
	}
}

func TestDataCannotBreakTheLayout(t *testing.T) {
	ev := incidentEvent(EventIncidentCreated, func(i *Incident) {
		i.Title = "Line one\r\nBcc: someone@example.org <script>alert(1)</script> " + strings.Repeat("x", 500)
	})
	v := viewEngine().view(ev, AudiencePlatform)
	r := render(testOptions(), Message{Kind: kindEvent, Lang: "en", Event: &v})
	if strings.ContainsAny(r.Subject, "\r\n") || len([]rune(r.Subject)) > 200 {
		t.Errorf("subject = %q", r.Subject)
	}
	if strings.Contains(r.HTML, "<script>") {
		t.Error("html is not escaped")
	}
	mail := string(buildMail(Options{SMTP: SMTPOptions{From: "alerts@netpulse.example", FromName: "NetPulse"}}, "user@example.org", uuid.Nil, r, time.Unix(0, 0)))
	head, _, _ := strings.Cut(mail, "\r\n\r\n")
	if strings.Contains(head, "\r\nBcc:") {
		t.Errorf("header injection:\n%s", head)
	}
}
