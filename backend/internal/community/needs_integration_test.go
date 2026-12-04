package community

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type fakeGaps struct {
	hints []GapHint
	err   error
	calls int
}

func (f *fakeGaps) Gaps(context.Context) ([]GapHint, error) {
	f.calls++
	return f.hints, f.err
}

func TestNeedsAndPledgesEndToEnd(t *testing.T) {
	gaps := &fakeGaps{}
	w := newWorld(t, func(d *Deps) { d.CoverageGaps = gaps; d.Options.ProfileWritesPerMinute = 1000 })
	alice, bob := w.user("alice", 400*day), w.user("bob", 400*day)
	w.node(nodeSpec{Owner: alice, Country: "DE", City: "Berlin", ASN: 3320, Since: 100 * day, UptimeDays: 90})
	w.recompute()

	const pledges = "/api/v1/me/contributor/pledges"
	needID := func(key string) string {
		return one[string](w, `SELECT id::text FROM coverage_needs WHERE scope_key = $1`, key)
	}
	status := func(key string) string {
		return one[string](w, `SELECT status FROM coverage_needs WHERE scope_key = $1`, key)
	}
	pledgeStatus := func(user, key string) string {
		return one[string](w, `SELECT p.status FROM coverage_pledges p JOIN coverage_needs n ON n.id = p.need_id WHERE p.user_id = $1::uuid AND n.scope_key = $2`, user, key)
	}
	public := func(key string) response { return w.call("GET", "/api/v1/community/needs/"+needID(key), nil) }
	kg, tj := needID("country:KG"), needID("country:TJ")

	// A fresh network needs a node everywhere except where it has one.
	if n := one[int](w, `SELECT count(*) FROM coverage_needs WHERE reason_code = 'no_nodes' AND status = 'open'`); n != len(countryTable)-1 {
		t.Errorf("%d countries without nodes, want %d", n, len(countryTable)-1)
	}
	for _, key := range []string{"country:DE:density", "access_type:DE:RES", "access_type:DE:MOB", "ipv6:DE"} {
		if status(key) != "open" {
			t.Errorf("need %s is %s", key, status(key))
		}
	}
	k := public("country:KG").want(200).obj()
	if str(t, k, "id") != kg || str(t, k, "scope_type") != "country" || str(t, k, "country") != "KG" || str(t, k, "reason_code") != "no_nodes" ||
		num(t, k, "nodes_current") != 0 || num(t, k, "nodes_wanted") != 4 || num(t, k, "pledges") != 0 || at(t, k, "lat") == nil || at(t, k, "asn") != nil {
		t.Errorf("public need: %v", k)
	}

	// Pledging.
	p := w.call("POST", pledges, map[string]string{"need_id": kg}, asUser(alice)).want(201).obj()
	if str(t, p, "status") != "open" || str(t, p, "need.id") != kg || at(t, p, "need.pledged_by_me") != true || num(t, p, "need.pledges") != 1 {
		t.Errorf("pledge: %v", p)
	}
	created := str(t, p, "created_at")
	w.clock.Advance(time.Minute)
	// Pledging twice is one pledge, made at the first time.
	p = w.call("POST", pledges, map[string]string{"need_id": kg}, asUser(alice)).want(201).obj()
	if str(t, p, "created_at") != created || num(t, p, "need.pledges") != 1 {
		t.Errorf("second pledge for the same need: %v", p)
	}
	w.call("POST", pledges, map[string]string{"need_id": kg}, asUser(bob)).want(201)
	if n := num(t, public("country:KG").want(200).obj(), "pledges"); n != 2 {
		t.Errorf("public pledge count = %v", n)
	}
	// Withdrawing.
	w.call("DELETE", pledges+"/"+kg, nil, asUser(bob)).want(204)
	w.call("DELETE", pledges+"/"+kg, nil, asUser(bob)).problem(404, "not_found")
	w.call("DELETE", pledges+"/"+tj, nil, asUser(bob)).problem(404, "not_found")
	w.call("DELETE", pledges+"/nope", nil, asUser(bob)).problem(404, "not_found")
	if n := num(t, public("country:KG").want(200).obj(), "pledges"); n != 1 {
		t.Errorf("public pledge count after the withdrawal = %v", n)
	}
	if pledgeStatus(bob, "country:KG") != "withdrawn" {
		t.Errorf("bob's pledge is %s", pledgeStatus(bob, "country:KG"))
	}
	w.call("POST", pledges, map[string]string{"need_id": kg}, asUser(bob)).want(201) // and again
	// Bad pledges.
	for _, body := range []any{map[string]string{"need_id": newID()}, map[string]string{"need_id": "x"}, map[string]string{}, `{"need_id":1}`, map[string]any{"need_id": kg, "user_id": alice}} {
		w.call("POST", pledges, body, asUser(bob)).problem(400, "validation")
	}
	// The dashboard lists the own pledges, and only those.
	d := w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	if l := at(t, d, "pledges").([]any); len(l) != 1 || str(t, l[0], "need.id") != kg || str(t, l[0], "status") != "open" {
		t.Errorf("pledges on the dashboard: %v", d["pledges"])
	}
	// At most twenty open pledges per account.
	carol := w.user("carol", 400*day)
	rows, err := w.pool.Query(context.Background(), `SELECT id::text FROM coverage_needs WHERE status = 'open' ORDER BY priority DESC, scope_key LIMIT 21`)
	if err != nil {
		t.Fatal(err)
	}
	var top []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		top = append(top, id)
	}
	rows.Close()
	for i, id := range top {
		r := w.call("POST", pledges, map[string]string{"need_id": id}, asUser(carol))
		if i < maxOpenPledges {
			r.want(201)
		} else {
			r.problem(409, "conflict")
		}
	}
	w.call("POST", pledges, map[string]string{"need_id": top[0]}, asUser(carol)).want(201) // an existing one is not a new one

	// Alice brings a node to Kyrgyzstan.
	w.clock.Advance(time.Hour)
	node := w.node(nodeSpec{Owner: alice, Country: "KG", City: "Osh", NetworkType: "RES", ASN: 8449, HasIPv6: true, IPv6: "2001:db8:77::1", UptimeDays: 30})
	w.touch()
	w.recompute()
	if status("country:KG") != "open" || pledgeStatus(bob, "country:KG") != "open" {
		t.Fatalf("the need closed without waiting: %s", status("country:KG"))
	}
	// The pledger's own node arrived in the scope: fulfilled at once.
	if pledgeStatus(alice, "country:KG") != "fulfilled" {
		t.Errorf("alice's pledge is %s", pledgeStatus(alice, "country:KG"))
	}
	if got := one[string](w, `SELECT fulfilled_node_id::text FROM coverage_pledges WHERE user_id = $1::uuid`, alice); got != node {
		t.Errorf("fulfilled by %s, want %s", got, node)
	}
	// While the hysteresis runs the need stays public, with the node counted.
	if n := one[int](w, `SELECT count(*) FROM coverage_needs WHERE scope_key = 'country:KG' AND cleared_since = $1 AND cleared_by_node_id = $2::uuid`, w.now(), node); n != 1 {
		t.Errorf("the need is not marked as cleared by the new node")
	}
	w.clock.Advance(23 * time.Hour)
	w.touch()
	w.recompute()
	if status("country:KG") != "open" {
		t.Fatalf("closed after 23 hours")
	}
	w.clock.Advance(time.Hour)
	w.touch()
	w.recompute()
	if status("country:KG") != "closed" {
		t.Fatalf("still open after 24 hours")
	}
	if got := one[string](w, `SELECT closed_by_node_id::text FROM coverage_needs WHERE scope_key = 'country:KG'`); got != node {
		t.Errorf("closed by %s, want %s", got, node)
	}
	if needID("country:KG") != kg {
		t.Errorf("the need changed its id")
	}
	// Somebody else closed it: bob's pledge expires.
	if pledgeStatus(bob, "country:KG") != "expired" {
		t.Errorf("bob's pledge is %s", pledgeStatus(bob, "country:KG"))
	}
	public("country:KG").problem(404, "not_found")
	w.call("POST", pledges, map[string]string{"need_id": kg}, asUser(w.user("dave", 30*day))).problem(400, "validation")
	// The node closed the country need. With a node in the country, the finer needs open.
	closedBy := one[int](w, `SELECT count(*) FROM coverage_needs WHERE status = 'closed' AND closed_by_node_id = $1::uuid`, node)
	if closedBy != 1 || status("country:KG:density") != "open" || status("access_type:KG:MOB") != "open" {
		t.Errorf("%d needs closed by the node; density %s", closedBy, status("country:KG:density"))
	}
	// Credit: distinction, impact, score bonus, event.
	d = w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	if got := awardKeys(t, at(t, d, "achievements")); got["gap_closer"] != 1 {
		t.Errorf("distinctions: %v", got)
	}
	if l := at(t, d, "impact.needs_closed").([]any); len(l) != 1 || str(t, l[0], "id") != kg {
		t.Errorf("impact: %v", at(t, d, "impact"))
	}
	// The score bonus for a closed need enters with the run after the closing.
	coverageBefore := one[float64](w, `SELECT (components->'coverage'->>'points')::float8 FROM contributor_scores WHERE user_id = $1::uuid`, alice)
	w.recompute()
	if got := one[float64](w, `SELECT (components->'coverage'->>'points')::float8 FROM contributor_scores WHERE user_id = $1::uuid`, alice); got <= coverageBefore {
		t.Errorf("coverage points %v after the bonus, %v before", got, coverageBefore)
	}
	d = w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	if ids := one[string](w, `SELECT closes_need_ids::text FROM node_contributions WHERE node_id = $1::uuid`, node); ids != "{"+kg+"}" {
		t.Errorf("closes_need_ids = %s", ids)
	}
	var reasons string
	for _, n := range at(t, d, "nodes").([]any) {
		if str(t, n, "id") == node {
			reasons = fmt.Sprint(at(t, n, "contribution.rarity_reasons"))
		}
	}
	for _, code := range []string{"only_node_in_country", "closed_need", "residential_access"} {
		if !strings.Contains(reasons, "code:"+code) {
			t.Errorf("rarity reasons of the node lack %s: %s", code, reasons)
		}
	}
	var ev struct {
		Kind, Key string
		Country   string
	}
	if err := w.pool.QueryRow(context.Background(), `SELECT kind, message_key, params->>'country' FROM community_events WHERE kind = 'need_closed'`).Scan(&ev.Kind, &ev.Key, &ev.Country); err != nil ||
		ev.Key != "community.event.need_closed" || ev.Country != "KG" {
		t.Errorf("event: %+v (%v)", ev, err)
	}
	// The node that closed the need is the only one in KG and its owner
	// shows no countries: without a name the event would describe a group
	// below the minimum (package privacy), so the feed leaves it out.
	feed := at(t, w.call("GET", "/api/v1/community", nil).want(200).obj(), "feed").([]any)
	for _, e := range feed {
		if str(t, e, "kind") == "need_closed" {
			t.Errorf("the feed shows the closed need of a group of one: %v", e)
		}
	}

	// The node goes away. After a week without a heartbeat the need is back,
	// under its old id. What was earned stays.
	w.exec(`UPDATE nodes SET status = 'offline' WHERE id = $1::uuid`, node)
	w.clock.Advance(8 * day)
	w.touch()
	w.recompute()
	if status("country:KG") != "open" || needID("country:KG") != kg {
		t.Errorf("after the node left: %s, id %s", status("country:KG"), needID("country:KG"))
	}
	if n := one[int](w, `SELECT count(*) FROM coverage_needs WHERE scope_key = 'country:KG' AND closed_at IS NULL AND closed_by_node_id IS NULL AND opened_at = $1`, w.now()); n != 1 {
		t.Errorf("the reopened need keeps traces of its closing")
	}
	public("country:KG").want(200)
	d = w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	if got := awardKeys(t, at(t, d, "achievements")); got["gap_closer"] != 1 {
		t.Errorf("gap closer was taken away: %v", got)
	}
	if pledgeStatus(alice, "country:KG") != "fulfilled" {
		t.Errorf("alice's pledge is %s after the need reopened", pledgeStatus(alice, "country:KG"))
	}

	// A pledge expires after 90 days.
	w.call("POST", pledges, map[string]string{"need_id": tj}, asUser(bob)).want(201)
	w.clock.Advance(89 * day)
	w.touch()
	w.recompute()
	if pledgeStatus(bob, "country:TJ") != "open" {
		t.Errorf("pledge after 89 days: %s", pledgeStatus(bob, "country:TJ"))
	}
	w.clock.Advance(day)
	w.touch()
	w.recompute()
	if pledgeStatus(bob, "country:TJ") != "expired" || status("country:TJ") != "open" {
		t.Errorf("pledge after 90 days: %s", pledgeStatus(bob, "country:TJ"))
	}

	// Hints of the coverage engine.
	if gaps.calls == 0 {
		t.Fatal("the coverage engine was never asked")
	}
	gaps.hints = []GapHint{
		{ScopeType: "country", ScopeKey: "country:TJ", Country: "TJ", ReasonCode: "no_nodes", Priority: 97},
		{ScopeType: "access_type", ScopeKey: "access_type:FR:EDU", Country: "FR", NetworkType: "EDU", ReasonCode: "too_few_nodes", Priority: 41, NodesWanted: 2},
		{ScopeType: "region", ScopeKey: "region:DE-BY", Country: "DE", RegionCode: "BY", RegionName: "Bavaria", ReasonCode: "no_nodes", Priority: 80},
	}
	w.touch()
	w.recompute()
	if p := one[int](w, `SELECT priority FROM coverage_needs WHERE scope_key = 'country:TJ'`); p != 97 || needID("country:TJ") != tj {
		t.Errorf("raised need: priority %d", p)
	}
	if o := one[string](w, `SELECT origin || ':' || level || ':' || nodes_wanted FROM coverage_needs WHERE scope_key = 'access_type:FR:EDU'`); o != "coverage_engine:medium:2" {
		t.Errorf("added need: %s", o)
	}
	if n := one[int](w, `SELECT count(*) FROM coverage_needs WHERE scope_key = 'region:DE-BY'`); n != 0 {
		t.Errorf("a region hint for a country with one node was accepted")
	}
	// A failing coverage engine does not stop the run; its needs fall away like any other.
	gaps.err, gaps.hints = errors.New("down"), nil
	w.touch()
	w.recompute()
	if w.svc.Status().LastError != "" || status("access_type:FR:EDU") != "open" {
		t.Errorf("after a failing coverage engine: %+v", w.svc.Status())
	}
	if p := one[int](w, `SELECT priority FROM coverage_needs WHERE scope_key = 'country:TJ'`); p == 97 {
		t.Errorf("the raised priority stayed without the hint")
	}
}
