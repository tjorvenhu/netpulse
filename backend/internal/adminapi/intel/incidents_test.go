package intel

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
)

func (e *env) incident(title string) testworld.Incident {
	e.t.Helper()
	for _, i := range e.world.Incidents {
		if strings.Contains(i.Title, title) {
			return i
		}
	}
	e.t.Fatalf("no fixture incident %q", title)
	return testworld.Incident{}
}

func (e *env) updatedAt(id string) time.Time {
	e.t.Helper()
	var at time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT updated_at FROM incidents WHERE id = $1`, id).Scan(&at); err != nil {
		e.t.Fatal(err)
	}
	return at
}

func (e *env) events(id, kind string) int {
	return e.count(`SELECT count(*) FROM incident_events WHERE incident_id = $1 AND ($2 = '' OR kind = $2)`, id, kind)
}

func TestIncidentsRead(t *testing.T) {
	e := newEnv(t, withWorld())
	c := e.analyst

	for _, tc := range []struct {
		query string
		want  int
	}{
		{"", 5},
		{"?status=investigating", 2},
		{"?status=investigating,false_positive", 3},
		{"?public=false", 1},
		{"?public=true", 4},
		{"?severity=major", 1},
		{"?category=cloud_region_outage", 1},
		{"?country=de", 1},
		{"?asn=AS3215", 1},
		{"?asn=16509&country=DE", 0},
		{"?origin=manual", 0},
		{"?q=quad9", 1},
		{"?q=" + url.QueryEscape("100%"), 0},
		{"?q=" + e.incident("AWS").PublicID, 1},
		{"?from=" + e.now.Add(-10*time.Minute).Format(time.RFC3339), 3},
		{"?to=" + e.now.Add(-40*time.Hour).Format(time.RFC3339), 1},
	} {
		got := list(c.must(200, "GET", "/incidents"+tc.query, nil))
		if len(got) != tc.want {
			t.Errorf("GET /incidents%s: %d incidents, want %d", tc.query, len(got), tc.want)
		}
	}
	for _, bad := range []string{"?status=open", "?severity=huge", "?public=maybe", "?asn=0", "?from=yesterday", "?cursor=nonsense", "?limit=0"} {
		if status, _, raw := c.do("GET", "/incidents"+bad, nil); status != 400 {
			t.Errorf("GET /incidents%s: %d, want 400: %s", bad, status, raw)
		}
	}

	internal := list(c.must(200, "GET", "/incidents?public=false", nil))[0].(map[string]any)
	if !strings.Contains(internal["title"].(string), testworld.InternalIncidentMarker) || internal["visibility"] != "internal" || internal["public"] != false ||
		internal["origin"] != "automatic" || !strings.HasPrefix(internal["correlation_key"].(string), "seed-") || internal["detected_at"] == nil {
		t.Fatalf("internal incident in the list: %v", internal)
	}

	// Keyset pagination walks all incidents once, newest start first.
	var seen []string
	cursor := ""
	for page := 0; page < 5; page++ {
		res := c.must(200, "GET", "/incidents?limit=2&cursor="+cursor, nil)
		for _, i := range list(res) {
			seen = append(seen, obj(i)["started_at"].(string)+" "+obj(i)["id"].(string))
		}
		if cursor = nextCursor(res); cursor == "" {
			break
		}
	}
	if len(seen) != 5 {
		t.Fatalf("pages returned %d incidents: %v", len(seen), seen)
	}
	for i := 1; i < len(seen); i++ {
		if seen[i] >= seen[i-1] {
			t.Fatalf("not in descending order or repeated: %v", seen)
		}
	}

	// Detail by UUID.
	main := e.incident("Quad9")
	d := data(c.must(200, "GET", "/incidents/"+main.ID.String(), nil))
	if d["public_id"] != main.PublicID || d["summary"] == "" || d["visibility"] != "public" || d["confirmed_at"] == nil {
		t.Fatalf("detail: %v", d)
	}
	timeline := d["timeline"].([]any)
	if len(timeline) != 2 || obj(timeline[0])["kind"] != "detected" || obj(timeline[1])["public"] != false ||
		!strings.Contains(obj(timeline[1])["message"].(string), "team only") {
		t.Fatalf("timeline with the internal note: %v", timeline)
	}
	evidence := d["evidence"].([]any)
	if len(evidence) != 1 || obj(obj(evidence[0])["data"])["success_rate"] != 0.31 || obj(evidence[0])["weight"] != 1.0 {
		t.Fatalf("evidence: %v", evidence)
	}
	if entities := d["entities"].([]any); len(entities) != 2 {
		t.Fatalf("entities: %v", entities)
	}
	if obs := obj(d["analysis"])["observations"].([]any); len(obs) != 1 {
		t.Fatalf("analysis: %v", d["analysis"])
	}
	if ext := d["external_status"].([]any); len(ext) != 1 || obj(ext[0])["provider"] != "Quad9" {
		t.Fatalf("external status: %v", d["external_status"])
	}
	if sig, ok := d["external_signals"].([]any); !ok || len(sig) != 0 {
		t.Fatalf("external signals without any: %v", d["external_signals"])
	}
	// A signal of a source that is switched off is listed for operators,
	// marked as not public.
	sigID := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO external_sources (id, name, kind, license, attribution, enabled)
		VALUES ('cloudflare_radar', 'Cloudflare Radar', 'outage', 'CC BY-NC 4.0', 'Source: Cloudflare Radar (CC BY-NC 4.0)', false)`)
	e.exec(`INSERT INTO external_signals (id, source_id, external_id, signal_type, scope_type, asn, started_at, license, attribution)
		VALUES ($1, 'cloudflare_radar', 'r-1', 'outage', 'asn', 64500, now() - interval '1 hour', 'CC BY-NC 4.0', 'Source: Cloudflare Radar (CC BY-NC 4.0)')`, sigID)
	e.exec(`INSERT INTO incident_evidence (id, incident_id, kind, classification, summary, data)
		VALUES ($1, $2, 'external_status', 'observation', 'Cloudflare Radar reports an outage for AS64500.',
			jsonb_build_object('anomaly_kind', 'external_signal', 'signal_id', $3::text))`, uuid.Must(uuid.NewV7()), main.ID, sigID.String())
	withSignal := data(c.must(200, "GET", "/incidents/"+main.ID.String(), nil))
	if sig := withSignal["external_signals"].([]any); len(sig) != 1 || obj(sig[0])["public"] != false || obj(sig[0])["source"] != "Cloudflare Radar" ||
		obj(sig[0])["attribution"] != "Source: Cloudflare Radar (CC BY-NC 4.0)" || obj(sig[0])["asn"] != 64500.0 {
		t.Fatalf("external signals: %v", withSignal["external_signals"])
	}
	e.exec(`DELETE FROM incident_evidence WHERE data ? 'signal_id'`)
	e.exec(`DELETE FROM external_sources WHERE id = 'cloudflare_radar'`)
	if targets := d["affected_targets"].([]any); len(targets) != 1 || targets[0] != e.world.Target("quad9-dns").ID.String() {
		t.Fatalf("affected targets: %v", d["affected_targets"])
	}
	charts := d["charts"].([]any)
	if d["charts_available"] != true || len(charts) != 3 || obj(charts[0])["key"] != "availability" {
		t.Fatalf("charts: available %v, %d series", d["charts_available"], len(charts))
	}
	measured := 0
	for _, p := range obj(charts[0])["points"].([]any) {
		if obj(p)["v"] != nil {
			measured++
		}
	}
	if measured == 0 {
		t.Fatal("the availability chart has no measured point")
	}

	// Detail by public ID, also of the internal incident.
	hidden := e.incident(testworld.InternalIncidentMarker)
	d = data(c.must(200, "GET", "/incidents/"+hidden.PublicID, nil))
	if d["id"] != hidden.ID.String() || d["visibility"] != "internal" {
		t.Fatalf("internal incident by public ID: %v", d)
	}
	if len(d["charts"].([]any)) != 0 || d["charts_available"] != true {
		t.Fatalf("an incident without scope has no charts: %v", d["charts"])
	}
	c.must(404, "GET", "/incidents/NP-1999-000001", nil)
	c.must(404, "GET", "/incidents/"+uuid.NewString(), nil)
}

var publicIDForm = regexp.MustCompile(`^NP-\d{4}-\d{6}$`)

func TestIncidentsWrite(t *testing.T) {
	e := newEnv(t, withWorld())
	c := e.operator
	quad9 := e.world.Target("quad9-dns").ID.String()

	// Manual incident.
	for name, body := range map[string]map[string]any{
		"category":           {"title": "Manual incident", "category": "weather", "severity": "minor", "status": "investigating"},
		"status":             {"title": "Manual incident", "category": "isp_outage", "severity": "minor", "status": "resolved"},
		"severity,title":     {"title": "x", "category": "isp_outage", "severity": "", "status": "investigating"},
		"affected_providers": {"title": "Manual incident", "category": "isp_outage", "severity": "minor", "status": "investigating", "affected_providers": []string{"nobody"}},
		"affected_targets":   {"title": "Manual incident", "category": "isp_outage", "severity": "minor", "status": "investigating", "affected_targets": []string{uuid.NewString()}},
		"affected_asns":      {"title": "Manual incident", "category": "isp_outage", "severity": "minor", "status": "investigating", "affected_asns": []int64{0}},
		"affected_countries": {"title": "Manual incident", "category": "isp_outage", "severity": "minor", "status": "investigating", "affected_countries": []string{"Germany"}},
		"started_at":         {"title": "Manual incident", "category": "isp_outage", "severity": "minor", "status": "investigating", "started_at": e.now.Add(time.Hour)},
		"confidence":         {"title": "Manual incident", "category": "isp_outage", "severity": "minor", "status": "investigating", "confidence": 1.5},
	} {
		status, out, raw := c.do("POST", "/incidents", body)
		if status != 400 {
			t.Fatalf("create with invalid %s: %d: %s", name, status, raw)
		}
		got := strings.Split(problemFields(out), ",")
		for _, f := range strings.Split(name, ",") {
			found := false
			for _, g := range got {
				found = found || g == f
			}
			if !found {
				t.Errorf("create with invalid %s: fields %v", name, got)
			}
		}
	}
	if n := e.count(`SELECT count(*) FROM incidents`); n != 5 {
		t.Fatalf("%d incidents after refused creates", n)
	}

	created := data(c.must(201, "POST", "/incidents", map[string]any{
		"title": "DNS failures at a manual provider", "summary": "Seen by the on-call operator.", "category": "dns_resolver_outage",
		"severity": "moderate", "status": "investigating", "started_at": e.now.Add(-30 * time.Minute),
		"affected_countries": []string{"de", "FR", "DE"}, "affected_asns": []int64{3320, 64999}, "affected_providers": []string{"Quad9"},
		"affected_targets": []string{quad9}}))
	id := created["id"].(string)
	publicID := created["public_id"].(string)
	if !publicIDForm.MatchString(publicID) {
		t.Fatalf("public ID %q", publicID)
	}
	for _, i := range e.world.Incidents {
		if i.PublicID == publicID {
			t.Fatalf("public ID %s is taken by a fixture incident", publicID)
		}
	}
	if created["origin"] != "manual" || created["visibility"] != "internal" || created["public"] != false || created["impact"] != "unknown" ||
		created["created_by"] != c.id.String() || created["status"] != "investigating" || created["confirmed_at"] != nil ||
		len(created["affected_countries"].([]any)) != 2 || created["affected_providers"].([]any)[0] != "quad9" {
		t.Fatalf("created incident: %v", created)
	}
	if n := e.count(`SELECT count(*) FROM incident_entities WHERE incident_id = $1`, id); n != 6 {
		t.Fatalf("%d entities, want 2 countries, 2 networks, 1 provider, 1 target", n)
	}
	if n := e.count(`SELECT count(*) FROM incident_entities WHERE incident_id = $1 AND entity_type = 'asn' AND label IN ('AS64999') `, id); n != 1 {
		t.Fatal("an unknown network is labelled with its number")
	}
	if e.events(id, "detected") != 1 || e.audits("incident.create", id) != 1 {
		t.Fatalf("create: %d detected events, %d audit rows", e.events(id, "detected"), e.audits("incident.create", id))
	}
	// The public ID is found again.
	if got := data(c.must(200, "GET", "/incidents/"+publicID, nil)); got["id"] != id || len(got["timeline"].([]any)) != 1 {
		t.Fatalf("created incident by public ID: %v", got)
	}
	second := data(c.must(201, "POST", "/incidents", map[string]any{"title": "Second manual incident", "category": "packet_loss", "severity": "minor",
		"status": "confirmed", "public": true}))
	if second["public_id"] == publicID || second["confirmed_at"] == nil || second["visibility"] != "public" {
		t.Fatalf("second incident: %v", second)
	}

	// Edit. Every mutation moves updated_at forward although the clock of the
	// test stands still.
	last := e.updatedAt(id)
	moved := func(step string) {
		t.Helper()
		at := e.updatedAt(id)
		if !at.After(last) {
			t.Fatalf("%s: updated_at did not move (%s)", step, at)
		}
		last = at
	}
	// Generated texts carry keys. An edit drops the keys of the texts it
	// changes, so a client does not show the old sentence in another language.
	e.exec(`UPDATE incidents SET analysis = analysis || '{"title_text":{"key":"incident.title.elevated","params":{"label":"Quad9"}},
		"summary_text":{"key":"incident.state.resolved","params":{}},"observations_text":[],"hypotheses_text":[]}'::jsonb WHERE id = $1`, id)
	last = e.updatedAt(id)
	edited := data(c.must(200, "PATCH", "/incidents/"+id, map[string]any{"title": "DNS failures at Quad9", "severity": "major",
		"affected_countries": []string{"DE"}, "affected_targets": []string{},
		"analysis": map[string]any{"observations": []string{"Timeouts from German nodes."}, "hypotheses": []string{}, "confirmed_cause": nil, "explanation": []string{}}}))
	if edited["title"] != "DNS failures at Quad9" || edited["severity"] != "major" || len(edited["affected_countries"].([]any)) != 1 ||
		len(edited["affected_targets"].([]any)) != 0 {
		t.Fatalf("edited incident: %v", edited)
	}
	moved("edit")
	if e.events(id, "severity_change") != 1 || e.events(id, "status_change") != 0 || e.audits("incident.update", id) != 1 {
		t.Fatalf("edit: %d severity events, %d audit rows", e.events(id, "severity_change"), e.audits("incident.update", id))
	}
	if n := e.count(`SELECT count(*) FROM incident_entities WHERE incident_id = $1`, id); n != 4 {
		t.Fatalf("%d entities after the scope was narrowed, want 4", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'incident.update' AND entity_id = $1
		AND details->'severity'->>'from' = 'moderate' AND details->'severity'->>'to' = 'major' AND details ? 'analysis' AND NOT details ? 'status'`, id); n != 1 {
		t.Fatal("the audit row holds the diff of the edit")
	}
	if got := data(c.must(200, "GET", "/incidents/"+id, nil)); len(obj(got["analysis"])["observations"].([]any)) != 1 {
		t.Fatalf("analysis after edit: %v", got["analysis"])
	}
	if n := e.count(`SELECT count(*) FROM incidents WHERE id = $1 AND NOT analysis ? 'title_text' AND NOT analysis ? 'observations_text'
		AND analysis ? 'summary_text' AND analysis ? 'hypotheses_text'`, id); n != 1 {
		t.Fatal("the edit keeps the keys of a changed title or changed observations, or drops keys of texts it did not change")
	}
	// The same values again change nothing and write nothing.
	c.must(200, "PATCH", "/incidents/"+id, map[string]any{"severity": "major"})
	if e.audits("incident.update", id) != 1 || !e.updatedAt(id).Equal(last) {
		t.Fatal("a PATCH without a difference wrote something")
	}

	// Status changes.
	status, out, raw := c.do("PATCH", "/incidents/"+id, map[string]any{"status": "closed"})
	if status != 400 || problemFields(out) != "status" {
		t.Fatalf("invalid status: %d %s", status, raw)
	}
	if e.events(id, "") != 2 {
		t.Fatal("a refused status change wrote a timeline entry")
	}
	step := func(to, kind string, check func(i map[string]any) bool) {
		t.Helper()
		before := e.events(id, kind)
		i := data(c.must(200, "PATCH", "/incidents/"+id, map[string]any{"status": to, "message": "Moved to " + to + "."}))
		if i["status"] != to || !check(i) {
			t.Fatalf("status %s: %v", to, i)
		}
		if e.events(id, kind) != before+1 {
			t.Fatalf("status %s: no %s entry in the timeline", to, kind)
		}
		if n := e.count(`SELECT count(*) FROM incident_events WHERE incident_id = $1 AND kind = $2 AND to_value = $3 AND message = $4
			AND actor_user_id = $5 AND NOT public`, id, kind, to, "Moved to "+to+".", c.id); n != 1 {
			t.Fatalf("status %s: the timeline entry is not as expected", to)
		}
		moved("status " + to)
	}
	step("confirmed", "status_change", func(i map[string]any) bool { return i["confirmed_at"] != nil && i["resolved_at"] == nil })
	step("monitoring", "recovery_started", func(i map[string]any) bool { return i["recovering_since"] != nil })
	step("resolved", "resolved", func(i map[string]any) bool { return i["resolved_at"] != nil && i["recovering_since"] != nil })
	step("investigating", "reopened", func(i map[string]any) bool {
		return i["resolved_at"] == nil && i["recovering_since"] == nil && i["confirmed_at"] != nil
	})
	if e.audits("incident.update", id) != 5 {
		t.Fatalf("%d audit rows after four status changes and one edit", e.audits("incident.update", id))
	}

	// False positive, on a public fixture incident addressed by its public ID.
	france := e.incident("France")
	fp := data(c.must(200, "PATCH", "/incidents/"+france.PublicID, map[string]any{"status": "false_positive"}))
	if fp["status"] != "false_positive" || fp["resolved_at"] == nil {
		t.Fatalf("false positive: %v", fp)
	}
	if n := e.count(`SELECT count(*) FROM incident_events WHERE incident_id = $1 AND kind = 'status_change' AND from_value = 'investigating'
		AND to_value = 'false_positive' AND public`, france.ID); n != 1 {
		t.Fatal("false positive: no public status change in the timeline")
	}
	if e.audits("incident.update", france.ID.String()) != 1 {
		t.Fatal("false positive: no audit row")
	}

	// Notes and status changes as timeline entries.
	note := data(c.must(201, "POST", "/incidents/"+id+"/events", map[string]any{"message": "Called the provider.\nNo answer yet."}))
	if note["kind"] != "note" || note["public"] != false || note["actor_email"] != c.email || !strings.Contains(note["message"].(string), "\n") {
		t.Fatalf("note: %v", note)
	}
	moved("note")
	if e.audits("incident.note", id) != 1 {
		t.Fatal("note: no audit row")
	}
	publicNote := data(c.must(201, "POST", "/incidents/"+id+"/events", map[string]any{"kind": "note", "message": "We are investigating.", "public": true}))
	if publicNote["public"] != true {
		t.Fatalf("public note: %v", publicNote)
	}
	change := data(c.must(201, "POST", "/incidents/"+id+"/events", map[string]any{"kind": "status_change", "status": "resolved", "message": "Fixed."}))
	if change["kind"] != "resolved" || change["from_value"] != "investigating" || change["to_value"] != "resolved" {
		t.Fatalf("status change entry: %v", change)
	}
	moved("status entry")
	if e.audits("incident.status", id) != 1 || e.count(`SELECT count(*) FROM incidents WHERE id = $1 AND status = 'resolved' AND resolved_at IS NOT NULL`, id) != 1 {
		t.Fatal("status entry: incident or audit row not written")
	}
	c.must(409, "POST", "/incidents/"+id+"/events", map[string]any{"kind": "status_change", "status": "resolved"})
	for name, body := range map[string]map[string]any{
		"message": {"kind": "note", "message": "  "},
		"kind":    {"kind": "merged", "message": "x"},
		"status":  {"kind": "status_change", "status": "gone"},
	} {
		if status, out, raw := c.do("POST", "/incidents/"+id+"/events", body); status != 400 || problemFields(out) != name {
			t.Errorf("invalid entry (%s): %d %s", name, status, raw)
		}
	}
	c.must(404, "POST", "/incidents/"+uuid.NewString()+"/events", map[string]any{"message": "x"})
	c.must(404, "PATCH", "/incidents/NP-1999-000009", map[string]any{"title": "Nothing here"})

	// Publishing is an edit like any other.
	pub := data(c.must(200, "PATCH", "/incidents/"+id, map[string]any{"public": true}))
	if pub["visibility"] != "public" || pub["public"] != true {
		t.Fatalf("published incident: %v", pub)
	}
	moved("publish")

	// The timeline of the detail shows every entry with its author.
	d := data(e.analyst.must(200, "GET", "/incidents/"+id, nil))
	if n := len(d["timeline"].([]any)); n != e.events(id, "") || n != 9 {
		t.Fatalf("timeline has %d entries, the table %d", n, e.events(id, ""))
	}
}
