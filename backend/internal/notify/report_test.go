package notify

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func reportEvent(kind, target string) Event {
	id := uuid.MustParse("018f0000-0000-7000-8000-00000000cccc")
	return Event{ID: EventReportCreated + ":" + id.String(), Type: EventReportCreated, At: time.Date(2026, 12, 3, 12, 7, 0, 0, time.UTC),
		Report: &Report{ID: id, Kind: kind, Target: target}}
}

func TestReportMessage(t *testing.T) {
	noAdmin := testOptions()
	noAdmin.AdminURL = ""
	cases := []struct {
		name    string
		lang    string
		ev      Event
		opts    Options
		subject string
		has     []string
		hasNot  []string
	}{
		{"en opt-out", "en", reportEvent("opt_out", "203.0.113.0/24"), testOptions(),
			"[NetPulse] New report, opt-out: 203.0.113.0/24",
			[]string{"Kind: opt-out\n", "Target: 203.0.113.0/24\n", "Received: 2026-12-03 12:07 UTC\n",
				"Contact and message of the reporter are only shown in the operations center.", "Open reports: https://ops.netpulse.example/reports\n"}, nil},
		{"de abuse", "de", reportEvent("abuse", "scanner.example.org"), testOptions(),
			"[NetPulse] Neue Meldung, Missbrauch: scanner.example.org",
			[]string{"Art: Missbrauch\n", "Ziel: scanner.example.org\n", "Eingegangen: 2026-12-03 12:07 UTC\n",
				"Kontakt und Nachricht der meldenden Person stehen nur im Operations Center.", "Meldungen öffnen: https://ops.netpulse.example/reports\n"}, nil},
		{"de data removal without target", "de", reportEvent("data_removal", ""), testOptions(),
			"[NetPulse] Neue Meldung, Datenlöschung", []string{"Art: Datenlöschung\n"}, []string{"Ziel:"}},
		{"en without admin URL", "en", reportEvent("other", "node n-7f3a9c"), noAdmin,
			"[NetPulse] New report, other: node n-7f3a9c", []string{"Target: node n-7f3a9c\n"}, []string{"ops.netpulse", "Open reports"}},
		{"target cannot break the layout", "en", reportEvent("abuse", "a.example\r\nBcc: x@example.org <b>"), testOptions(),
			"[NetPulse] New report, abuse: a.example Bcc: x@example.org <b>", []string{"Target: a.example Bcc: x@example.org <b>\n"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := &Engine{o: c.opts}
			v := e.view(c.ev, AudiencePlatform)
			r := render(c.opts, Message{Version: 1, Kind: kindEvent, Audience: AudiencePlatform, Lang: c.lang, Event: &v})
			if r.Subject != c.subject {
				t.Errorf("subject = %q, want %q", r.Subject, c.subject)
			}
			for _, s := range c.has {
				if !strings.Contains(r.Text, s) {
					t.Errorf("text misses %q:\n%s", s, r.Text)
				}
			}
			for _, s := range c.hasNot {
				if strings.Contains(r.Text, s) {
					t.Errorf("text contains %q:\n%s", s, r.Text)
				}
			}
			if strings.Contains(r.HTML, "<b>") {
				t.Errorf("html is not escaped: %s", r.HTML)
			}
		})
	}
}

// A report is for platform channels only. The view of any other audience
// carries nothing of it, and the view of the platform has no place for the
// reporter's contact or message.
func TestReportViewIsPlatformOnly(t *testing.T) {
	e := viewEngine()
	ev := reportEvent("opt_out", "203.0.113.0/24")
	if v := e.view(ev, AudienceOwner); v.Report != nil || v.URL != "" {
		t.Errorf("owner view of a report: %+v", v)
	}
	raw, err := json.Marshal(e.view(ev, AudiencePlatform))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	report, _ := got["report"].(map[string]any)
	if len(report) != 3 || report["kind"] != "opt_out" || report["target"] != "203.0.113.0/24" || report["id"] != ev.Report.ID.String() {
		t.Errorf("platform view of a report: %s", raw)
	}
	if got["url"] != "https://ops.netpulse.example/reports" {
		t.Errorf("url = %v", got["url"])
	}
	if err := (Event{Type: EventReportCreated, Report: &Report{}}).validate(); err == nil {
		t.Error("a report without kind is valid")
	}
	if err := ev.validate(); err != nil {
		t.Errorf("validate: %v", err)
	}
}

// The poller turns every new row of abuse_reports into exactly one
// report.created, for platform channels only, without the contact or the
// message of the reporter, in the language of the platform.
func TestReportsReachPlatformChannelsOnly(t *testing.T) {
	const contact, message = "noc@reporter.example", "Please stop probing 203.0.113.9, call +49 30 1234567."
	cases := []struct {
		lang     string
		headline string
		link     string
	}{
		{"en", "New report, opt-out: 203.0.113.0/24", "Open reports: https://ops.netpulse.example/reports"},
		{"de", "Neue Meldung, Opt-out: 203.0.113.0/24", "Meldungen öffnen: https://ops.netpulse.example/reports"},
	}
	for _, c := range cases {
		t.Run(c.lang, func(t *testing.T) {
			pool := testdb.Postgres(t)
			clock := newClock()
			recvP, recvR, recvU := newReceiver(t), newReceiver(t), newReceiver(t)
			e := newEngine(t, pool, clock, func(o *Options) { o.PlatformLocale, o.AdminURL = c.lang, "https://ops.netpulse.example/" })
			user := addUser(t, pool, "alice@example.org", c.lang)
			chP := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recvP.URL})
			chR := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recvR.URL})
			chU := addChannel(t, e, &user, KindWebhook, ChannelConfig{URL: recvU.URL})
			addRule(t, e, nil, chP, "", 0, "")
			addRule(t, e, nil, chR, `{"events":["incident.created"]}`, 0, "")
			addRule(t, e, &user, chU, "", 0, "")
			addReport := func(kind, subject string) uuid.UUID {
				id := newID(t)
				mustExec(t, pool, `INSERT INTO abuse_reports (id, kind, contact, subject, message, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $6)`,
					id, kind, contact, subject, message, clock.Now())
				return id
			}

			// A report from before the first run is not announced.
			addReport("abuse", "old.example")
			clock.Advance(30 * time.Second)
			if st := round(t, e); st.Queued != 0 {
				t.Fatalf("first round announced something: %+v", st)
			}

			clock.Advance(time.Minute)
			first := addReport("opt_out", "203.0.113.0/24")
			clock.Advance(time.Second)
			second := addReport("data_removal", "")
			if st := round(t, e); st.Queued != 2 || st.Sent != 2 {
				t.Fatalf("round with two reports: %+v", st)
			}
			// Repeated rounds and a second process read the same rows again and add nothing.
			e2 := newEngine(t, pool, clock, func(o *Options) { o.PlatformLocale, o.AdminURL = c.lang, "https://ops.netpulse.example" })
			for _, eng := range []*Engine{e, e2, e} {
				if st := round(t, eng); st.Queued != 0 || st.Sent != 0 {
					t.Fatalf("repeated round: %+v", st)
				}
			}

			counts := []struct {
				name string
				ch   uuid.UUID
				want string
			}{
				{"platform channel without filter", chP, "report.created:sent report.created:sent"},
				{"platform channel with another event", chR, ""},
				{"channel of a user", chU, ""},
			}
			for _, w := range counts {
				if got := deliveries(t, pool, w.ch); got != w.want {
					t.Errorf("%s: deliveries = %q, want %q", w.name, got, w.want)
				}
			}
			for _, id := range []uuid.UUID{first, second} {
				if n := queryOne[int](t, pool, `SELECT count(*) FROM notification_deliveries WHERE dedup_key = $1`, EventReportCreated+":"+id.String()); n != 1 {
					t.Errorf("report %s has %d deliveries, want 1", id, n)
				}
			}

			stored := queryOne[string](t, pool, `SELECT string_agg(subject || ' ' || payload::text, ' ') FROM notification_deliveries`)
			for _, r := range recvP.requests() {
				stored += " " + string(r.Body)
			}
			for _, secret := range []string{contact, "reporter.example", message, "203.0.113.9", "1234567"} {
				if strings.Contains(stored, secret) {
					t.Errorf("a notification contains %q", secret)
				}
			}
			if recvU.count() != 0 || recvR.count() != 0 || recvP.count() != 2 {
				t.Errorf("requests: platform %d, filtered %d, user %d", recvP.count(), recvR.count(), recvU.count())
			}
			body := recvP.requests()[0].Body
			var got struct {
				Type  string `json:"type"`
				Text  string `json:"text"`
				Event struct {
					URL    string            `json:"url"`
					Report map[string]string `json:"report"`
				} `json:"event"`
			}
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if got.Type != EventReportCreated || got.Event.Report["id"] != first.String() || got.Event.Report["kind"] != "opt_out" ||
				got.Event.URL != "https://ops.netpulse.example/reports" || !strings.Contains(got.Text, c.headline) || !strings.Contains(got.Text, c.link) {
				t.Errorf("body = %s", body)
			}
		})
	}
}

// A state that was written before report.created existed has no cursor for
// reports. The upgrade starts it at now and does not announce the reports of
// the last day.
func TestReportCursorAfterUpgrade(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recv := newClock(), newReceiver(t)
	e := newEngine(t, pool, clock, nil)
	ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv.URL})
	addRule(t, e, nil, ch, `{"events":["report.created"]}`, 0, "")
	round(t, e)
	mustExec(t, pool, `UPDATE system_settings SET value = value - 'reports' WHERE key = $1`, stateKey)
	mustExec(t, pool, `INSERT INTO abuse_reports (id, kind, subject, created_at) VALUES ($1, 'abuse', 'before.example', $2)`, newID(t), clock.Now().Add(-time.Hour))

	clock.Advance(time.Minute)
	if st := round(t, e); st.Queued != 0 {
		t.Fatalf("the upgrade announced an old report: %+v", st)
	}
	clock.Advance(time.Minute)
	mustExec(t, pool, `INSERT INTO abuse_reports (id, kind, subject, created_at) VALUES ($1, 'abuse', 'after.example', $2)`, newID(t), clock.Now())
	if st := round(t, e); st.Queued != 1 || st.Sent != 1 {
		t.Fatalf("report after the upgrade: %+v", st)
	}
	if got := deliveries(t, pool, ch); got != "report.created:sent" {
		t.Errorf("deliveries = %q", got)
	}
}
