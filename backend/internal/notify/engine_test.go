package notify

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func problem(title string) Event {
	return Event{Type: EventPlatformProblem, Problem: &Problem{Title: title, Detail: "Detail of " + title + ".", Severity: "major"}}
}

func publish(t testing.TB, e *Engine, ev Event) {
	t.Helper()
	if err := e.Publish(context.Background(), ev); err != nil {
		t.Fatalf("publish: %v", err)
	}
}

func TestIncidentLifecycleAndRestartWithoutDuplicates(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recv := newClock(), newReceiver(t)
	e := newEngine(t, pool, clock, nil)
	ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv.URL + "/hook"})
	addRule(t, e, nil, ch, "", 0, "")

	// An incident that is open when the engine runs for the first time is not announced.
	old := addIncident(t, pool, clock, incidentRow{Title: "Open before the first run"})
	if st := round(t, e); st.Queued != 0 || recv.count() != 0 {
		t.Fatalf("first round announced something: %+v", st)
	}

	clock.Advance(time.Minute)
	inc := addIncident(t, pool, clock, incidentRow{})
	if st := round(t, e); st.Queued != 1 || st.Sent != 1 {
		t.Fatalf("created: %+v", st)
	}
	body := recv.last(t)
	event := body["event"].(map[string]any)
	incident := event["incident"].(map[string]any)
	publicID := queryOne[string](t, pool, `SELECT public_id FROM incidents WHERE id = $1`, inc)
	if body["type"] != EventIncidentCreated || incident["public_id"] != publicID || event["url"] != "https://netpulse.example/incidents/"+publicID ||
		!strings.Contains(body["text"].(string), "New incident "+publicID) {
		t.Errorf("body = %v", body)
	}
	if id := queryOne[string](t, pool, `SELECT id::text FROM notification_deliveries WHERE channel_id = $1`, ch); body["id"] != id {
		t.Errorf("body id %v is not the delivery id %s", body["id"], id)
	}
	// The next rounds read the same rows again (overlap) and send nothing.
	for i := 0; i < 2; i++ {
		if st := round(t, e); st.Queued != 0 || st.Sent != 0 {
			t.Fatalf("repeated round: %+v", st)
		}
	}

	clock.Advance(time.Minute)
	setIncident(t, pool, clock, inc, "severity", "major")
	round(t, e)
	changes := recv.last(t)["event"].(map[string]any)["changes"].([]any)
	if c := changes[0].(map[string]any); len(changes) != 1 || c["field"] != "severity" || c["from"] != "moderate" || c["to"] != "major" {
		t.Errorf("changes = %v", changes)
	}

	// The incident from before the first run was taken as known. Its change is an update.
	clock.Advance(time.Minute)
	setIncident(t, pool, clock, old, "status", "confirmed")
	round(t, e)
	if got := deliveries(t, pool, ch); got != "incident.created:sent incident.updated:sent incident.updated:sent" {
		t.Fatalf("deliveries = %s", got)
	}

	// Restart: a new engine on the same database continues behind the cursor.
	e2 := newEngine(t, pool, clock, nil)
	for i := 0; i < 2; i++ {
		if st := round(t, e2); st.Queued != 0 || st.Sent != 0 {
			t.Fatalf("round after restart: %+v", st)
		}
	}
	clock.Advance(time.Minute)
	setIncident(t, pool, clock, inc, "status", "resolved")
	if st := round(t, e2); st.Queued != 1 || st.Sent != 1 {
		t.Fatalf("resolved: %+v", st)
	}
	if body := recv.last(t); body["type"] != EventIncidentResolved || !strings.Contains(body["subject"].(string), "resolved") {
		t.Errorf("resolved body = %v", body)
	}
	// The first engine still runs (two processes) and has an older view in memory.
	round(t, e)
	round(t, e2)
	if recv.count() != 4 {
		t.Errorf("%d requests, want 4", recv.count())
	}
	if n := queryOne[int](t, pool, `SELECT count(*) - count(DISTINCT dedup_key) FROM notification_deliveries`); n != 0 {
		t.Errorf("%d duplicate dedup keys", n)
	}
	// A timeline note without a change of status or severity announces nothing.
	clock.Advance(time.Minute)
	mustExec(t, pool, `INSERT INTO incident_events (id, incident_id, at, kind, message) VALUES ($1, $2, $3, 'note', 'Still looking.')`, newID(t), old, clock.Now())
	if st := round(t, e2); st.Queued != 0 {
		t.Errorf("a note was announced: %+v", st)
	}
}

func TestOwnershipIsolationInDeliveries(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	recvP, recvA, recvB := newReceiver(t), newReceiver(t), newReceiver(t)
	e := newEngine(t, pool, clock, nil)
	alice, bob := addUser(t, pool, "alice@example.org", "de"), addUser(t, pool, "bob@example.org", "en")
	chP := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recvP.URL})
	chA := addChannel(t, e, &alice, KindWebhook, ChannelConfig{URL: recvA.URL})
	chB := addChannel(t, e, &bob, KindWebhook, ChannelConfig{URL: recvB.URL})
	addRule(t, e, nil, chP, "", 0, "")
	addRule(t, e, &alice, chA, "", 0, "")
	addRule(t, e, &bob, chB, "", 0, "")
	// A rule of bob that points at the channel of alice must never fire.
	addRule(t, e, &bob, chA, "", 0, "")
	nodeA := addNode(t, pool, "DE-FRA-DC-001", "Rack 4", &alice, "community")
	nodeP := addNode(t, pool, "DE-FRA-DC-002", "", nil, "platform")
	round(t, e)

	clock.Advance(time.Minute)
	nodeStatus(t, pool, clock, nodeA, "online", "offline", "no heartbeat from 203.0.113.7 for 180 s")
	nodeStatus(t, pool, clock, nodeP, "online", "offline", "no heartbeat")
	addIncident(t, pool, clock, incidentRow{Title: "Internal only", Visibility: "internal"})
	addIncident(t, pool, clock, incidentRow{Title: "Public one"})
	mustExec(t, pool, `INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, scope_type, scope_id, severity, fingerprint)
		VALUES ($1, $2, $2, $2, 'bgp_origin_change', 'asn', '64500', 'moderate', 'f1'), ($3, $2, $2, $2, 'latency_shift', 'target', 'x', 'moderate', 'f2')`,
		newID(t), clock.Now(), newID(t))
	mustExec(t, pool, `INSERT INTO agent_releases (id, version, channel, created_at) VALUES ($1, '1.4.0', 'stable', $3), ($2, '1.5.0-rc1', 'canary', $3)`,
		newID(t), newID(t), clock.Now())
	round(t, e)

	count := func(ch uuid.UUID, typ string) int {
		return queryOne[int](t, pool, `SELECT count(*) FROM notification_deliveries WHERE channel_id = $1 AND event_type = $2`, ch, typ)
	}
	want := []struct {
		name    string
		ch      uuid.UUID
		typ     string
		n       int
		because string
	}{
		{"platform", chP, EventNodeOffline, 2, "every node"},
		{"platform", chP, EventIncidentCreated, 2, "internal and public incidents"},
		{"platform", chP, EventRoutingAnomaly, 1, "the BGP anomaly, not the latency anomaly"},
		{"platform", chP, EventAgentRelease, 2, "every release channel"},
		{"alice", chA, EventNodeOffline, 1, "her own node only"},
		{"alice", chA, EventIncidentCreated, 1, "the public incident only"},
		{"alice", chA, EventRoutingAnomaly, 0, "anomalies are internal"},
		{"alice", chA, EventAgentRelease, 1, "the stable release only"},
		{"bob", chB, EventNodeOffline, 0, "he owns no node"},
		{"bob", chB, EventIncidentCreated, 1, "the public incident only"},
		{"bob", chB, EventAgentRelease, 1, "the stable release only"},
	}
	for _, w := range want {
		if got := count(w.ch, w.typ); got != w.n {
			t.Errorf("%s got %d %s, want %d (%s)", w.name, got, w.typ, w.n, w.because)
		}
	}
	// Nothing internal in what is stored for or sent to a user: not in the
	// payload column, not in the subject, not in the request.
	internal := []string{"DE-FRA-DC", "203.0.113.7", "heartbeat", "Frankfurt", "DTAG", "Internal only", alice.String(), bob.String(), nodeA.String()}
	stored := queryOne[string](t, pool, `SELECT string_agg(subject || ' ' || payload::text, ' ') FROM notification_deliveries WHERE channel_id IN ($1, $2)`, chA, chB)
	for _, r := range append(recvA.requests(), recvB.requests()...) {
		stored += " " + string(r.Body)
	}
	for _, s := range internal {
		if i := strings.Index(stored, s); i >= 0 {
			t.Errorf("data for a user contains %q: ...%s...", s, stored[max(0, i-80):min(len(stored), i+len(s)+40)])
		}
	}
	if !strings.Contains(stored, "Rack 4") || !strings.Contains(stored, "Node Rack 4 ist offline") {
		t.Errorf("alice does not get her node by its display name, in German: %s", stored)
	}
	platform := queryOne[string](t, pool, `SELECT string_agg(payload::text, ' ') FROM notification_deliveries WHERE channel_id = $1`, chP)
	if !strings.Contains(platform, "DE-FRA-DC-001") || !strings.Contains(platform, "203.0.113.7") {
		t.Error("the platform channel does not get the internal name and reason")
	}

	// degraded to online is not a recovery from offline. offline to online is.
	clock.Advance(time.Minute)
	nodeStatus(t, pool, clock, nodeA, "degraded", "online", "")
	round(t, e)
	if n := count(chA, EventNodeOnline); n != 0 {
		t.Errorf("%d node.online for degraded to online", n)
	}
	clock.Advance(time.Minute)
	nodeStatus(t, pool, clock, nodeA, "offline", "online", "")
	nodeStatus(t, pool, clock, nodeP, "online", "quarantined", "results deviate")
	round(t, e)
	if count(chA, EventNodeOnline) != 1 || count(chP, EventNodeOnline) != 1 || count(chB, EventNodeOnline) != 0 ||
		count(chP, EventNodeQuarantined) != 1 || count(chA, EventNodeQuarantined) != 0 {
		t.Error("node.online or node.quarantined went to the wrong channels")
	}

	// A disabled account gets nothing more.
	mustExec(t, pool, `UPDATE users SET status = 'disabled' WHERE id = $1`, bob)
	clock.Advance(time.Minute)
	addIncident(t, pool, clock, incidentRow{Title: "Second public one"})
	round(t, e)
	if count(chB, EventIncidentCreated) != 1 || count(chA, EventIncidentCreated) != 2 {
		t.Error("a disabled account still receives notifications")
	}
}

func TestCooldownAndDedup(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recv, recv2 := newClock(), newReceiver(t), newReceiver(t)
	e := newEngine(t, pool, clock, nil)
	ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv.URL})
	ch2 := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv2.URL})
	addRule(t, e, nil, ch, "", 900, "")
	clock.Advance(time.Second)
	addRule(t, e, nil, ch, `{"min_severity":"minor"}`, 0, "") // a second rule on the same channel
	addRule(t, e, nil, ch2, `{"events":["incident.created"]}`, 0, "")
	round(t, e)

	clock.Advance(time.Minute)
	a := addIncident(t, pool, clock, incidentRow{Title: "A"})
	round(t, e)
	clock.Advance(time.Minute)
	setIncident(t, pool, clock, a, "severity", "major") // other event type than "created": sent
	round(t, e)
	clock.Advance(time.Minute)
	setIncident(t, pool, clock, a, "severity", "critical") // second update within 15 minutes: suppressed
	b := addIncident(t, pool, clock, incidentRow{Title: "B"})
	round(t, e)
	clock.Advance(time.Minute)
	setIncident(t, pool, clock, b, "severity", "major")  // update of another incident: sent
	setIncident(t, pool, clock, a, "status", "resolved") // the resolution is never held back by an update
	round(t, e)
	clock.Advance(20 * time.Minute)
	setIncident(t, pool, clock, a, "status", "investigating") // reopened after the cooldown: sent
	round(t, e)

	got := queryOne[string](t, pool, `SELECT string_agg(event_type || ':' || status || ':' || (payload->'event'->'incident'->>'title'), ' ' ORDER BY created_at, event_type, id)
		FROM notification_deliveries WHERE channel_id = $1`, ch)
	want := "incident.created:sent:A incident.updated:sent:A incident.created:sent:B incident.updated:suppressed:A incident.resolved:sent:A incident.updated:sent:B incident.updated:sent:A"
	if got != want {
		t.Errorf("deliveries\n got  %s\n want %s", got, want)
	}
	if recv.count() != 6 {
		t.Errorf("%d requests, want 6", recv.count())
	}
	if reason := queryOne[string](t, pool, `SELECT error FROM notification_deliveries WHERE status = 'suppressed'`); reason != "cooldown" {
		t.Errorf("suppressed because of %q", reason)
	}
	// Two matching rules on one channel give one delivery per event. The other channel has its own.
	if n := queryOne[int](t, pool, `SELECT count(*) FROM (SELECT 1 FROM notification_deliveries GROUP BY channel_id, dedup_key HAVING count(*) > 1) d`); n != 0 {
		t.Errorf("%d events delivered twice to one channel", n)
	}
	if got := deliveries(t, pool, ch2); got != "incident.created:sent incident.created:sent" || recv2.count() != 2 {
		t.Errorf("second channel: %s, %d requests", got, recv2.count())
	}

	// Publishing the same occurrence again changes nothing, with and without an explicit id.
	before := queryOne[int](t, pool, `SELECT count(*) FROM notification_deliveries`)
	for i := 0; i < 3; i++ {
		ev := problem("Ingest queue is growing")
		ev.ID = "platform.problem:ingest-1"
		publish(t, e, ev)
		publish(t, e, problem("Database is slow"))
	}
	e3 := newEngine(t, pool, clock, nil) // no memory of what the first engine saw
	publish(t, e3, problem("Database is slow"))
	if n := queryOne[int](t, pool, `SELECT count(*) FROM notification_deliveries`) - before; n != 2 {
		t.Errorf("%d deliveries for two problems published several times, want 2", n)
	}
	if err := e.Publish(context.Background(), Event{Type: "incident.deleted"}); err == nil {
		t.Error("unknown event type accepted")
	}
	if err := e.Publish(context.Background(), Event{Type: EventPlatformProblem}); err == nil {
		t.Error("event without data accepted")
	}
}

func TestDigestAssembly(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recvH, recvD := newClock(), newReceiver(t), newReceiver(t)
	e := newEngine(t, pool, clock, nil)
	chH := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recvH.URL})
	chD := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recvD.URL})
	ruleH := addRule(t, e, nil, chH, "", 0, DigestHourly)
	addRule(t, e, nil, chD, "", 0, DigestDaily)
	round(t, e)

	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	at := func(d time.Duration) { clock.Set(day.Add(d)) }
	at(12*time.Hour + 11*time.Minute)
	addIncident(t, pool, clock, incidentRow{Title: "First"})
	round(t, e)
	at(12*time.Hour + 40*time.Minute)
	addIncident(t, pool, clock, incidentRow{Title: "Second"})
	round(t, e)
	at(12*time.Hour + 59*time.Minute + 30*time.Second)
	if st := round(t, e); st.Assembled != 0 || recvH.count() != 0 || recvD.count() != 0 {
		t.Fatalf("something was sent before the boundary: %+v", st)
	}
	if got := deliveries(t, pool, chH); got != "incident.created:pending incident.created:pending" {
		t.Fatalf("held = %s", got)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM notification_deliveries WHERE status = 'pending' AND next_attempt_at IS NOT NULL`); n != 0 {
		t.Fatalf("%d held deliveries are due", n)
	}

	at(13*time.Hour + 5*time.Second)
	if st := round(t, e); st.Assembled != 1 || st.Sent != 1 {
		t.Fatalf("hourly boundary: %+v", st)
	}
	if got := deliveries(t, pool, chH); got != "incident.created:digested incident.created:digested digest.hourly:sent" {
		t.Errorf("hourly channel = %s", got)
	}
	body := recvH.last(t)
	text := body["text"].(string)
	if body["type"] != "digest.hourly" || len(body["items"].([]any)) != 2 || body["subject"] != "[NetPulse] Hourly digest: 2 notifications" ||
		!strings.Contains(text, "Hourly digest until 2026-12-03 13:00 UTC") || strings.Index(text, "First") > strings.Index(text, "Second") || !strings.Contains(text, "First") {
		t.Errorf("digest body = %v", body)
	}
	if got := deliveries(t, pool, chD); got != "incident.created:pending incident.created:pending" {
		t.Errorf("daily channel before its boundary = %s", got)
	}

	// A restart at the boundary does not build the digest again. An hour without events has no digest.
	e2 := newEngine(t, pool, clock, nil)
	round(t, e2)
	at(14*time.Hour + 5*time.Second)
	if st := round(t, e2); st.Assembled != 0 || recvH.count() != 1 {
		t.Errorf("empty digest sent: %+v, %d requests", st, recvH.count())
	}

	// Daily digests go out at 06:00 UTC.
	at(24*time.Hour + 5*time.Hour + 59*time.Minute)
	if st := round(t, e2); st.Assembled != 0 {
		t.Errorf("daily digest before 06:00: %+v", st)
	}
	at(24*time.Hour + 6*time.Hour + 10*time.Second)
	if st := round(t, e2); st.Assembled != 1 || st.Sent != 1 {
		t.Fatalf("daily boundary: %+v", st)
	}
	if body := recvD.last(t); body["type"] != "digest.daily" || len(body["items"].([]any)) != 2 || !strings.Contains(body["text"].(string), "Daily digest until 2026-12-04 06:00 UTC") {
		t.Errorf("daily body = %v", body)
	}
	if got := deliveries(t, pool, chD); got != "incident.created:digested incident.created:digested digest.daily:sent" {
		t.Errorf("daily channel = %s", got)
	}

	// Items of a rule that was switched off are dropped, not sent later.
	at(24*time.Hour + 6*time.Hour + 20*time.Minute)
	addIncident(t, pool, clock, incidentRow{Title: "Third"})
	round(t, e2)
	mustExec(t, pool, `UPDATE notification_rules SET enabled = false WHERE id = $1`, ruleH)
	at(24*time.Hour + 7*time.Hour + time.Second)
	st := round(t, e2)
	if st.Assembled != 0 || recvH.count() != 1 || !strings.HasSuffix(deliveries(t, pool, chH), "incident.created:suppressed") {
		t.Errorf("disabled rule: %+v, %s", st, deliveries(t, pool, chH))
	}
}

func TestBurstGuard(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recv := newClock(), newReceiver(t)
	e := newEngine(t, pool, clock, func(o *Options) { o.MaxImmediatePerHour = 3 })
	ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv.URL})
	addRule(t, e, nil, ch, "", 0, "")
	round(t, e)

	for i := 1; i <= 5; i++ {
		clock.Advance(time.Minute)
		publish(t, e, problem(fmt.Sprintf("Problem %d", i)))
		round(t, e)
	}
	if got := deliveries(t, pool, ch); got != "platform.problem:sent platform.problem:sent platform.problem:sent platform.problem:pending platform.problem:pending" || recv.count() != 3 {
		t.Fatalf("within the hour: %s, %d requests", got, recv.count())
	}
	clock.Set(time.Date(2026, 12, 3, 13, 0, 10, 0, time.UTC))
	if st := round(t, e); st.Assembled != 1 || st.Sent != 1 {
		t.Fatalf("end of the hour: %+v", st)
	}
	body := recv.last(t)
	text := body["text"].(string)
	if body["type"] != "summary.burst" || len(body["items"].([]any)) != 2 || !strings.Contains(text, "2 further notifications in the last hour") ||
		!strings.Contains(text, "More than 3 notifications were due") || !strings.Contains(text, "Platform problem: Problem 4") || !strings.Contains(text, "Problem 5") {
		t.Errorf("summary = %v", body)
	}
	if got := deliveries(t, pool, ch); !strings.HasSuffix(got, "platform.problem:digested platform.problem:digested summary.burst:sent") {
		t.Errorf("after the summary: %s", got)
	}
	// The new hour has its own allowance, and the summary does not count against it.
	for i := 6; i <= 8; i++ {
		clock.Advance(time.Minute)
		publish(t, e, problem(fmt.Sprintf("Problem %d", i)))
	}
	if st := round(t, e); st.Sent != 3 || recv.count() != 7 {
		t.Errorf("new hour: %+v, %d requests", st, recv.count())
	}
}

func TestRetryBackoffAndTerminalFailure(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recv, other := newClock(), newReceiver(t), newReceiver(t)
	e := newEngine(t, pool, clock, func(o *Options) { o.MaxAttempts, o.BaseBackoff = 3, 30*time.Second })
	ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv.URL + "/hook/tok3n-secret-path", Secret: "s3cr3t-signing-key-0001"})
	addRule(t, e, nil, ch, "", 0, "")
	round(t, e)
	state := func(title string) string {
		return queryOne[string](t, pool, `SELECT status || '|' || attempts || '|' || coalesce(to_char(next_attempt_at AT TIME ZONE 'UTC', 'HH24:MI:SS'), 'none') || '|' || error
			FROM notification_deliveries WHERE payload->'event'->'problem'->>'title' = $1`, title)
	}

	recv.answer(500, nil)
	publish(t, e, problem("P1")) // at 12:10:00
	if st := round(t, e); st.Retried != 1 || st.Failed != 0 || recv.count() != 1 {
		t.Fatalf("first attempt: %+v", st)
	}
	if got := state("P1"); got != "pending|1|12:10:30|http status 500" {
		t.Errorf("after attempt 1: %s", got)
	}
	round(t, e)
	clock.Advance(29 * time.Second)
	round(t, e)
	if recv.count() != 1 {
		t.Fatalf("%d requests before the backoff is over", recv.count())
	}
	clock.Advance(time.Second)
	round(t, e)
	if got := state("P1"); got != "pending|2|12:11:30|http status 500" || recv.count() != 2 {
		t.Errorf("after attempt 2: %s, %d requests", got, recv.count())
	}
	clock.Advance(time.Minute)
	if st := round(t, e); st.Failed != 1 {
		t.Fatalf("third attempt: %+v", st)
	}
	if got := state("P1"); got != "failed|3|none|http status 500" || recv.count() != 3 {
		t.Errorf("after attempt 3: %s, %d requests", got, recv.count())
	}
	if got := queryOne[string](t, pool, `SELECT last_error || '|' || (last_success_at IS NULL) FROM notification_channels WHERE id = $1`, ch); got != "http status 500|true" {
		t.Errorf("channel health = %s", got)
	}
	clock.Advance(time.Hour)
	round(t, e)
	if recv.count() != 3 {
		t.Error("a failed delivery was tried again")
	}

	// One failed attempt ends the round for this channel: a broken endpoint gets one request, not a queue of them.
	publish(t, e, problem("P2"))
	publish(t, e, problem("P3"))
	if st := round(t, e); st.Retried != 1 || recv.count() != 4 {
		t.Errorf("two due deliveries on a failing channel: %+v, %d requests", st, recv.count())
	}
	// The endpoint works again: everything that is due goes out in order, and the health fields say so.
	recv.answer(204, nil)
	clock.Advance(time.Minute)
	if st := round(t, e); st.Sent != 2 {
		t.Errorf("recovery: %+v", st)
	}
	if got := queryOne[string](t, pool, `SELECT last_error || '|' || (last_success_at = $2) FROM notification_channels WHERE id = $1`, ch, clock.Now()); got != "|true" {
		t.Errorf("channel health after recovery = %s", got)
	}

	// Answers that a retry cannot change fail at once.
	recv.answer(404, nil)
	publish(t, e, problem("P4"))
	round(t, e)
	if got := state("P4"); got != "failed|1|none|http status 404" {
		t.Errorf("404: %s", got)
	}
	// Redirects are not followed.
	recv.answer(302, map[string][]string{"Location": {other.URL + "/elsewhere"}})
	publish(t, e, problem("P5"))
	round(t, e)
	if got := state("P5"); got != "failed|1|none|http status 302: redirects are not followed" || other.count() != 0 {
		t.Errorf("redirect: %s, %d requests at the redirect target", got, other.count())
	}
	// 429 with Retry-After is honored when it is longer than the backoff.
	recv.answer(429, map[string][]string{"Retry-After": {"120"}})
	publish(t, e, problem("P6"))
	round(t, e)
	if got := state("P6"); !strings.HasPrefix(got, "pending|1|") || !strings.HasSuffix(got, "|http status 429") ||
		queryOne[int](t, pool, `SELECT extract(epoch FROM next_attempt_at - $1)::int FROM notification_deliveries WHERE payload->'event'->'problem'->>'title' = 'P6'`, clock.Now()) != 120 {
		t.Errorf("429: %s", got)
	}

	// An endpoint that is gone. The error is recorded without the URL, whose path is the secret.
	recv.Close()
	clock.Advance(3 * time.Minute)
	round(t, e)
	if got := state("P6"); !strings.HasPrefix(got, "pending|2|") || !strings.Contains(got, "request failed") {
		t.Errorf("unreachable: %s", got)
	}
	leaks := queryOne[int](t, pool, `SELECT (SELECT count(*) FROM notification_deliveries WHERE error LIKE '%tok3n%' OR error LIKE '%s3cr3t%' OR error LIKE '%/hook%' OR payload::text LIKE '%tok3n%' OR payload::text LIKE '%s3cr3t%')
		+ (SELECT count(*) FROM notification_channels WHERE last_error LIKE '%tok3n%' OR last_error LIKE '%s3cr3t%' OR last_error LIKE '%/hook%' OR position('tok3n' in encode(config_enc, 'escape')) > 0)`)
	if leaks != 0 {
		t.Errorf("%d rows leak the webhook path or secret", leaks)
	}
	for _, r := range recv.requests() {
		if strings.Contains(string(r.Body), "tok3n") || strings.Contains(string(r.Body), "s3cr3t") {
			t.Error("the request body contains the channel secret")
		}
	}
}

func TestChannelStateAndConcurrentProcesses(t *testing.T) {
	pool := testdb.Postgres(t)
	clock, recv := newClock(), newReceiver(t)
	e := newEngine(t, pool, clock, nil)
	ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv.URL})
	unverified, err := e.CreateChannel(context.Background(), ChannelInput{Name: "new", Kind: KindWebhook, Config: ChannelConfig{URL: recv.URL + "/unverified"}})
	if err != nil {
		t.Fatal(err)
	}
	addRule(t, e, nil, ch, "", 0, "")
	addRule(t, e, nil, unverified.ID, "", 0, "")
	round(t, e)
	ctx := context.Background()

	// While another process holds the poll lock, this one does not poll. It catches up afterwards.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, pollLockKey); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	addIncident(t, pool, clock, incidentRow{})
	if st := round(t, e); st.Events != 0 || st.Queued != 0 {
		t.Errorf("polled while another process holds the lock: %+v", st)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, pollLockKey); err != nil {
		t.Fatal(err)
	}
	// The same for a channel: its deliveries wait while another process serves it.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, channelLockKey(ch)); err != nil {
		t.Fatal(err)
	}
	if st := round(t, e); st.Queued != 1 || st.Sent != 0 || recv.count() != 0 {
		t.Errorf("delivered while another process serves the channel: %+v", st)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, channelLockKey(ch)); err != nil {
		t.Fatal(err)
	}
	conn.Release()
	if st := round(t, e); st.Sent != 1 || recv.count() != 1 {
		t.Errorf("after the lock was released: %+v", st)
	}
	// The channel that was never verified got nothing, not even a queued row.
	if got := deliveries(t, pool, unverified.ID); got != "" {
		t.Errorf("unverified channel: %s", got)
	}

	// A channel that is switched off after a delivery was queued: the delivery is closed, not sent.
	recv.answer(500, nil)
	publish(t, e, problem("Queued before the switch"))
	round(t, e)
	mustExec(t, pool, `UPDATE notification_channels SET enabled = false WHERE id = $1`, ch)
	clock.Advance(time.Hour)
	before := recv.count()
	if st := round(t, e); st.Suppressed != 1 || recv.count() != before {
		t.Errorf("disabled channel: %+v", st)
	}
	if got := queryOne[string](t, pool, `SELECT status || '|' || error FROM notification_deliveries WHERE event_type = 'platform.problem'`); got != "suppressed|channel disabled or not verified" {
		t.Errorf("delivery of the disabled channel: %s", got)
	}

	// Events that are too old when they are first seen (a long downtime) are skipped, and the cursor moves on.
	mustExec(t, pool, `UPDATE notification_channels SET enabled = true WHERE id = $1`, ch)
	recv.answer(204, nil)
	node := addNode(t, pool, "DE-FRA-DC-009", "", nil, "platform")
	nodeStatus(t, pool, clock, node, "online", "offline", "")
	clock.Advance(25 * time.Hour)
	if st := round(t, e); st.Events != 1 || st.Queued != 0 {
		t.Errorf("event from before a long downtime: %+v", st)
	}
	nodeStatus(t, pool, clock, node, "offline", "online", "")
	if st := round(t, e); st.Queued != 1 || st.Sent != 1 {
		t.Errorf("event after the downtime: %+v", st)
	}

	// A configuration that cannot be opened (other key) fails the delivery with a clear error.
	mustExec(t, pool, `UPDATE notification_channels SET config_enc = $2 WHERE id = $1`, ch, []byte("not sealed"))
	publish(t, e, problem("After the key was lost"))
	if st := round(t, e); st.Failed != 1 {
		t.Errorf("unreadable configuration: %+v", st)
	}
	if got := queryOne[string](t, pool, `SELECT error FROM notification_deliveries WHERE payload->'event'->'problem'->>'title' = 'After the key was lost'`); got != "channel configuration cannot be read" {
		t.Errorf("error = %q", got)
	}
}

type fakeSource struct {
	ch       chan Event
	subjects chan []string
}

func (f *fakeSource) Subscribe(_ context.Context, subjects ...string) (<-chan Event, error) {
	f.subjects <- subjects
	return f.ch, nil
}

func TestRunWithEventSource(t *testing.T) {
	pool := testdb.Postgres(t)
	recv := newReceiver(t)
	src := &fakeSource{ch: make(chan Event, 4), subjects: make(chan []string, 1)}
	// The real clock: Run waits on real timers. The poll interval is long, so
	// everything that happens in this test was triggered by the event source.
	o := Options{AllowHTTP: true, AllowPrivateAddresses: true, PollInterval: time.Hour, SiteURL: "https://netpulse.example"}
	e, err := New(Deps{Pool: pool, Logger: quietLogger(), Sealer: testSealer(t), Events: src}, o)
	if err != nil {
		t.Fatal(err)
	}
	ch := addChannel(t, e, nil, KindWebhook, ChannelConfig{URL: recv.URL})
	addRule(t, e, nil, ch, "", 0, "")
	round(t, e) // first run: seeds the cursors

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	wait := func(what string) {
		t.Helper()
		select {
		case <-recv.got:
		case <-time.After(20 * time.Second):
			t.Fatalf("no request for %s", what)
		}
	}
	select {
	case s := <-src.subjects:
		if len(s) != len(EventTypes()) {
			t.Errorf("subscribed to %v", s)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no subscription")
	}

	// An event without a table is delivered as it arrives.
	src.ch <- problem("Ingest queue is growing")
	wait("the platform problem")
	if body := recv.last(t); body["type"] != EventPlatformProblem {
		t.Errorf("body = %v", body)
	}
	// An event with a table is only a signal: the data comes from the database.
	node := addNode(t, pool, "DE-FRA-DC-001", "", nil, "platform")
	nodeStatus(t, pool, systemClock{}, node, "online", "offline", "")
	src.ch <- Event{Type: EventNodeOffline}
	wait("the node event")
	if body := recv.last(t); body["type"] != EventNodeOffline || body["event"].(map[string]any)["node"].(map[string]any)["name"] != "DE-FRA-DC-001" {
		t.Errorf("body = %v", body)
	}
	// A signal without a change in the database sends nothing, and a bus message that is repeated does not repeat the delivery.
	src.ch <- Event{Type: EventNodeOffline}
	src.ch <- Event{Type: EventIncidentCreated}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Errorf("Run returned %v", err)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM notification_deliveries`); n != 2 || recv.count() != 2 {
		t.Errorf("%d deliveries, %d requests, want 2 and 2", n, recv.count())
	}
}
