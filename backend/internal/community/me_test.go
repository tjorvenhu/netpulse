package community

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
)

// A code as the controller issues it at enrollment (nodes.NewClaimCode),
// typed the way people type it.
func TestClaimCodeFromTheIssuer(t *testing.T) {
	w := newWorld(t, func(d *Deps) { d.Options.ClaimsPerMinute = 1000 })
	bob := w.user("bob", 100*day)
	const route = "/api/v1/me/contributor/nodes/claim"
	for name, typed := range map[string]func(string) string{
		"as issued":     func(c string) string { return c },
		"lower case":    strings.ToLower,
		"no separators": func(c string) string { return strings.ReplaceAll(c, "-", "") },
		"spaces, lower": func(c string) string { return " " + strings.ToLower(strings.ReplaceAll(c, "-", " ")) + " " },
	} {
		node := w.node(nodeSpec{Country: "DE", City: "Berlin", ASN: 3320})
		code := nodes.NewClaimCode()
		w.claimCode(node, code, time.Hour)
		got := w.call("POST", route, map[string]string{"code": typed(code)}, asUser(bob)).want(201).obj()
		if got["id"] != node {
			t.Errorf("%s: claimed %v, want %s", name, got["id"], node)
		}
	}
}

func TestClaimFlow(t *testing.T) {
	w := newWorld(t, func(d *Deps) { d.Options.ClaimsPerMinute = 1000 })
	alice, bob, carol := w.user("alice", 100*day), w.user("bob", 100*day), w.user("carol", 100*day)
	const route = "/api/v1/me/contributor/nodes/claim"

	free := w.node(nodeSpec{Country: "DE", City: "Berlin", ASN: 3320})
	w.claimCode(free, "AB12-CD34-EF56", time.Hour)
	expired := w.node(nodeSpec{Country: "DE", City: "Bonn", ASN: 3320})
	w.claimCode(expired, "EXPIRED-CODE-0001", -time.Minute)
	used := w.node(nodeSpec{Country: "DE", City: "Kiel", ASN: 3320})
	w.claimCode(used, "USED-CODE-0002", time.Hour)
	w.exec(`UPDATE node_claims SET claimed_at = $2, claimed_by = $3::uuid WHERE node_id = $1::uuid`, used, w.now(), carol)
	owned := w.node(nodeSpec{Owner: alice, Country: "DE", City: "Ulm", ASN: 3320})
	w.claimCode(owned, "OWNED-CODE-0003", time.Hour)
	retired := w.node(nodeSpec{Country: "DE", City: "Jena", ASN: 3320, Status: "retired"})
	w.claimCode(retired, "RETIRED-CODE-0004", time.Hour)

	// Not signed in, and without the CSRF header.
	w.call("POST", route, map[string]string{"code": "AB12-CD34-EF56"}).problem(401, "unauthenticated")
	w.call("POST", route, map[string]string{"code": "AB12-CD34-EF56"}, asUser(bob), noCSRF()).problem(403, "forbidden")

	// Every failure looks the same.
	var first []byte
	for name, code := range map[string]string{
		"wrong code": "ZZ99-ZZ99-ZZ99", "expired code": "EXPIRED-CODE-0001", "used code": "USED-CODE-0002",
		"node with an owner": "OWNED-CODE-0003", "retired node": "RETIRED-CODE-0004", "too short": "ab", "empty": "",
		"only separators": "- - -", "very long": strings.Repeat("A1", 80),
	} {
		r := w.call("POST", route, map[string]string{"code": code}, asUser(bob)).problem(400, "validation")
		if first == nil {
			first = r.Body
		}
		if !bytes.Equal(r.Body, first) {
			t.Errorf("%s answers differently:\n%s\n%s", name, r.Body, first)
		}
	}
	if !strings.Contains(string(first), "The code is not valid or has expired.") {
		t.Errorf("refusal text: %s", first)
	}
	// Nothing changed hands.
	if got := one[string](w, `SELECT owner_user_id::text FROM nodes WHERE id = $1::uuid`, owned); got != alice {
		t.Fatalf("the owned node now belongs to %s", got)
	}
	for _, id := range []string{free, expired, used, retired} {
		if n := one[int](w, `SELECT count(*) FROM nodes WHERE id = $1::uuid AND owner_user_id IS NULL`, id); n != 1 {
			t.Fatalf("node %s got an owner from a refused claim", id)
		}
	}
	if n := one[int](w, `SELECT count(*) FROM node_events WHERE kind = 'claim'`); n != 0 {
		t.Fatalf("%d claim events after refused claims", n)
	}
	if len(w.auditsFor("community.node.claim")) != 0 {
		t.Fatal("refused claims were audited as claims")
	}

	// The code as a person types it: lower case, no separators, spaces around.
	n := w.call("POST", route, map[string]string{"code": "  ab12cd34ef56 "}, asUser(bob)).want(201).obj()
	if str(t, n, "id") != free {
		t.Fatalf("claimed node %v, want %s", n["id"], free)
	}
	var owner, ownership, claimedBy string
	var claimedAt *time.Time
	if err := w.pool.QueryRow(context.Background(), `SELECT n.owner_user_id::text, n.ownership, c.claimed_by::text, c.claimed_at
		FROM nodes n JOIN node_claims c ON c.node_id = n.id WHERE n.id = $1::uuid`, free).Scan(&owner, &ownership, &claimedBy, &claimedAt); err != nil {
		t.Fatal(err)
	}
	if owner != bob || ownership != "community" || claimedBy != bob || claimedAt == nil || !claimedAt.Equal(w.now()) {
		t.Errorf("after the claim: owner %s, ownership %s, claimed by %s at %v", owner, ownership, claimedBy, claimedAt)
	}
	if n := one[int](w, `SELECT count(*) FROM node_events WHERE node_id = $1::uuid AND kind = 'claim' AND actor_user_id = $2::uuid`, free, bob); n != 1 {
		t.Errorf("%d claim events", n)
	}
	if a := w.auditsFor("community.node.claim"); len(a) != 1 || a[0].EntityID != free || a[0].EntityType != "node" || a[0].Actor != bob {
		t.Errorf("audit: %+v", a)
	}
	// The code is spent, for everybody, with the same answer as before.
	for _, u := range []string{bob, alice} {
		if r := w.call("POST", route, map[string]string{"code": "AB12-CD34-EF56"}, asUser(u)).problem(400, "validation"); !bytes.Equal(r.Body, first) {
			t.Errorf("a spent code answers differently: %s", r.Body)
		}
	}
	if got := one[string](w, `SELECT owner_user_id::text FROM nodes WHERE id = $1::uuid`, free); got != bob {
		t.Fatalf("the node changed hands on a spent code: %s", got)
	}
	// It shows up under the new owner only.
	if l := w.call("GET", "/api/v1/me/contributor/nodes", nil, asUser(bob)).want(200).list(); len(l) != 1 || str(t, l[0], "id") != free {
		t.Errorf("nodes of bob: %v", l)
	}
	if l := w.call("GET", "/api/v1/me/contributor/nodes", nil, asUser(carol)).want(200).list(); len(l) != 0 {
		t.Errorf("nodes of carol: %v", l)
	}

	// Two accounts race for one code: exactly one wins.
	raced := w.node(nodeSpec{Country: "DE", City: "Hamm", ASN: 3320})
	w.claimCode(raced, "RACE-CODE-0005", time.Hour)
	racers := []string{alice, carol, bob, w.user("dave", 100*day), w.user("erin", 100*day), w.user("frank", 100*day)}
	codes := make([]int, len(racers))
	var wg sync.WaitGroup
	for i, u := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = w.call("POST", route, map[string]string{"code": "RACE-CODE-0005"}, asUser(u)).Status
		}()
	}
	wg.Wait()
	won := 0
	for _, c := range codes {
		switch c {
		case 201:
			won++
		case 400:
		default:
			t.Errorf("racer got status %d", c)
		}
	}
	if won != 1 {
		t.Fatalf("%d racers won the claim: %v", won, codes)
	}

	// Malformed bodies.
	w.call("POST", route, `{"code":"x","node_id":"`+owned+`"}`, asUser(bob)).problem(400, "validation")
	w.call("POST", route, `not json`, asUser(bob)).problem(400, "validation")
}

func TestClaimRateLimit(t *testing.T) {
	w := newWorld(t, func(d *Deps) { d.Options.ClaimsPerMinute = 3 })
	alice, bob := w.user("alice", 100*day), w.user("bob", 100*day)
	const route = "/api/v1/me/contributor/nodes/claim"
	node := w.node(nodeSpec{Country: "DE", City: "Berlin", ASN: 3320})
	w.claimCode(node, "GOOD-CODE-0001", time.Hour)
	for i := 0; i < 3; i++ {
		w.call("POST", route, map[string]string{"code": "WRONG-CODE-000" + string(rune('0'+i))}, asUser(alice)).problem(400, "validation")
	}
	// The fourth attempt inside a minute is refused, even with the right code.
	r := w.call("POST", route, map[string]string{"code": "GOOD-CODE-0001"}, asUser(alice)).problem(429, "rate_limited")
	if r.Header.Get("Retry-After") == "" {
		t.Error("no Retry-After header")
	}
	if n := one[int](w, `SELECT count(*) FROM nodes WHERE id = $1::uuid AND owner_user_id IS NULL`, node); n != 1 {
		t.Fatal("a rate-limited claim went through")
	}
	// The limit is per account.
	w.call("POST", route, map[string]string{"code": "WRONG-CODE-0009"}, asUser(bob)).problem(400, "validation")
	// After the minute the account can try again.
	w.clock.Advance(61 * time.Second)
	w.call("POST", route, map[string]string{"code": "GOOD-CODE-0001"}, asUser(alice)).want(201)

	// An injected limiter replaces the built-in one and gets the key and the limit.
	limits := map[string]int{}
	var calls int
	w2 := newWorld(t, func(d *Deps) {
		d.Options.ClaimsPerMinute = 7
		d.RateLimit = func(key string, perMinute int, next http.Handler) http.Handler {
			limits[key] = perMinute
			return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				calls++
				writeProblem(rw, http.StatusTooManyRequests, "rate_limited", "Too many attempts. Try again later.")
			})
		}
	})
	u := w2.user("zed", 100*day)
	w2.call("POST", route, map[string]string{"code": "ANY-CODE-0001"}, asUser(u)).problem(429, "rate_limited")
	if limits["community.claim"] != 7 || limits["community.profile"] != 20 || calls != 1 {
		t.Errorf("injected limiter: limits %v, calls %d", limits, calls)
	}
}

func TestProfileWriteRateLimit(t *testing.T) {
	w := newWorld(t, func(d *Deps) { d.Options.ProfileWritesPerMinute = 2 })
	alice, bob := w.user("alice", 100*day), w.user("bob", 100*day)
	const route = "/api/v1/me/contributor/profile"
	w.call("DELETE", route, nil, asUser(alice))
	w.call("DELETE", route, nil, asUser(alice))
	r := w.call("DELETE", route, nil, asUser(alice)).problem(429, "rate_limited")
	if r.Header.Get("Retry-After") == "" {
		t.Error("no Retry-After header")
	}
	// Per account, and the window ends.
	if r := w.call("DELETE", route, nil, asUser(bob)); r.Status == http.StatusTooManyRequests {
		t.Error("bob was limited by alice's writes")
	}
	w.clock.Advance(61 * time.Second)
	if r := w.call("DELETE", route, nil, asUser(alice)); r.Status == http.StatusTooManyRequests {
		t.Error("still limited after the minute")
	}
}

// rowHash is a fingerprint of everything stored about a node.
func rowHash(w *world, nodeID string) string {
	return one[string](w, `SELECT md5(n::text) || ':' ||
		(SELECT count(*) FROM node_events e WHERE e.node_id = n.id) || ':' ||
		(SELECT count(*) FROM node_locations l WHERE l.node_id = n.id) || ':' ||
		(SELECT count(*) FROM node_identities i WHERE i.node_id = n.id AND i.revoked_at IS NULL)
		FROM nodes n WHERE n.id = $1::uuid`, nodeID)
}

func (w *world) identity(nodeID string) {
	w.t.Helper()
	key := uuid.New()
	w.exec(`INSERT INTO node_identities (id, node_id, public_key, fingerprint) VALUES ($1::uuid, $2::uuid, $3, $4)`,
		newID(), nodeID, append(key[:], key[:]...), "fp-"+key.String()[:8])
}

func TestOwnershipIsolation(t *testing.T) {
	w := newWorld(t)
	alice, bob := w.user("alice", 400*day), w.user("bob", 400*day)
	lat, lon := 47.91234, 106.91234
	a1 := w.node(nodeSpec{Owner: alice, Name: "MN-ULN-RES-0001", DisplayName: "attic-router", Country: "MN", City: "Ulaanbaatar",
		NetworkType: "RES", ASN: 17882, ASName: "Mongolia Access", IPv4: "203.0.113.10", IPv6: "2001:db8:aaaa::10", HasIPv6: true,
		Lat: &lat, Lon: &lon, Since: 200 * day, UptimeDays: 90})
	a2 := w.node(nodeSpec{Owner: alice, Name: "DE-FKS-DC-0002", DisplayName: "rack-seven", Country: "DE", City: "Falkenstein",
		ASN: 24940, IPv4: "198.51.100.10", Hidden: true, Since: 200 * day, UptimeDays: 90})
	b1 := w.node(nodeSpec{Owner: bob, Name: "FR-PAR-DC-0003", Country: "FR", City: "Paris", ASN: 3215, IPv4: "192.0.2.33", Since: 200 * day, UptimeDays: 90})
	w.identity(a1)
	w.identity(a2)
	w.profile(alice, profileSpec{Handle: "alice-ops", Public: true, Leaderboard: true, ShowCountries: true})
	w.recompute()

	needID := one[string](w, `SELECT id::text FROM coverage_needs WHERE scope_key = 'country:KG'`)
	w.call("POST", "/api/v1/me/contributor/pledges", map[string]string{"need_id": needID}, asUser(alice)).want(201)

	const base = "/api/v1/me/contributor"
	unknown := newID()
	hashes := map[string]string{a1: rowHash(w, a1), a2: rowHash(w, a2)}
	notFoundBody := w.call("GET", base+"/nodes/"+unknown, nil, asUser(bob)).problem(404, "not_found").Body

	// Bob tries every route that takes a node id with Alice's nodes.
	for _, id := range []string{a1, a2} {
		attempts := []struct {
			method, path string
			body         any
		}{
			{"GET", base + "/nodes/" + id, nil},
			{"PATCH", base + "/nodes/" + id, map[string]any{"display_name": "mine now"}},
			{"PATCH", base + "/nodes/" + id, map[string]any{"paused": true}},
			{"PATCH", base + "/nodes/" + id, map[string]any{"public_visibility": "hidden"}},
			{"PATCH", base + "/nodes/" + id, map[string]any{"location": map[string]string{"country": "FR", "city": "Paris"}}},
			{"PATCH", base + "/nodes/" + id, `{"location":null}`},
			{"DELETE", base + "/nodes/" + id, nil},
		}
		for _, a := range attempts {
			r := w.call(a.method, a.path, a.body, asUser(bob)).problem(404, "not_found")
			if !bytes.Equal(r.Body, notFoundBody) {
				t.Errorf("%s %s: the answer for a foreign node differs from the answer for an unknown node:\n%s\n%s", a.method, a.path, r.Body, notFoundBody)
			}
		}
		if got := rowHash(w, id); got != hashes[id] {
			t.Fatalf("node %s changed after foreign requests", id)
		}
	}
	// Malformed ids are the same 404.
	for _, id := range []string{"not-a-uuid", "1", a1 + "x", "%27%20OR%201=1"} {
		w.call("GET", base+"/nodes/"+id, nil, asUser(bob)).problem(404, "not_found")
		w.call("DELETE", base+"/nodes/"+id, nil, asUser(bob)).problem(404, "not_found")
	}

	// Claim-steal: a code for a node that already has an owner does nothing.
	w.claimCode(a1, "STEAL-CODE-0001", time.Hour)
	w.call("POST", base+"/nodes/claim", map[string]string{"code": "STEAL-CODE-0001"}, asUser(bob)).problem(400, "validation")
	if got := rowHash(w, a1); got != hashes[a1] {
		t.Fatal("a claim on an owned node changed it")
	}

	// Pledges and profile of somebody else.
	w.call("DELETE", base+"/pledges/"+needID, nil, asUser(bob)).problem(404, "not_found")
	if s := one[string](w, `SELECT status FROM coverage_pledges WHERE user_id = $1::uuid`, alice); s != "open" {
		t.Fatalf("alice's pledge is %s after bob's request", s)
	}
	w.call("PUT", base+"/profile", map[string]any{"handle": "alice-ops"}, asUser(bob)).problem(409, "conflict")
	w.call("PUT", base+"/profile", map[string]any{"handle": "ALICE-OPS"}, asUser(bob)).problem(409, "conflict")
	w.call("DELETE", base+"/profile", nil, asUser(bob)).problem(404, "not_found")
	if h := one[string](w, `SELECT handle::text FROM contributor_profiles WHERE user_id = $1::uuid`, alice); h != "alice-ops" {
		t.Fatalf("alice's profile is gone or changed: %q", h)
	}

	// What Bob reads never contains anything of Alice.
	secrets := []string{a1, a2, alice, "MN-ULN-RES-0001", "DE-FKS-DC-0002", "attic-router", "rack-seven", "203.0.113.10", "2001:db8:aaaa",
		"198.51.100.10", "alice@operators.example", "Ulaanbaatar", "Falkenstein", "47.91", "106.91"}
	for _, path := range []string{base, base + "/nodes", base + "/nodes/" + b1, base + "/export"} {
		r := w.call("GET", path, nil, asUser(bob)).want(200)
		for _, s := range secrets {
			if bytes.Contains(r.Body, []byte(s)) {
				t.Errorf("GET %s as bob contains %q", path, s)
			}
		}
		if !bytes.Contains(r.Body, []byte(b1)) {
			t.Errorf("GET %s as bob does not contain bob's own node", path)
		}
	}
	// And Alice sees her own data, with addresses only in the export.
	own := w.call("GET", base, nil, asUser(alice)).want(200)
	for _, s := range []string{a1, a2, "MN-ULN-RES-0001", "attic-router", "Ulaanbaatar"} {
		if !bytes.Contains(own.Body, []byte(s)) {
			t.Errorf("alice's dashboard lacks %q", s)
		}
	}
	if bytes.Contains(own.Body, []byte(b1)) || bytes.Contains(own.Body, []byte("192.0.2.33")) {
		t.Error("alice's dashboard contains bob's node")
	}
	export := w.call("GET", base+"/export", nil, asUser(alice)).want(200)
	if cd := export.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Errorf("export without attachment header: %q", cd)
	}
	for _, s := range []string{"203.0.113.10", "2001:db8:aaaa::10", "alice-ops", a1, a2, needID, "47.91234"} {
		if !bytes.Contains(export.Body, []byte(s)) {
			t.Errorf("alice's export lacks %q", s)
		}
	}
	ex := export.obj()
	for _, k := range []string{"profile", "nodes", "account", "score", "node_addresses", "node_contributions", "node_uptime_daily", "stats_daily",
		"achievements", "firsts", "pledges", "events", "released_handles", "exported_at", "user_id"} {
		if _, ok := ex[k]; !ok {
			t.Errorf("export lacks %q", k)
		}
	}
	if n := len(w.auditsFor("community.export")); n != 2 { // one by bob, one by alice
		t.Errorf("%d export audit entries, want 2", n)
	}

	// Every route under /me needs a signed-in user.
	routes := []struct {
		method, path string
		body         any
	}{
		{"GET", base, nil}, {"PUT", base + "/profile", map[string]any{"handle": "x-y-z"}}, {"DELETE", base + "/profile", nil},
		{"GET", base + "/nodes", nil}, {"POST", base + "/nodes/claim", map[string]any{"code": "ABCDEFGH"}},
		{"GET", base + "/nodes/" + a1, nil}, {"PATCH", base + "/nodes/" + a1, map[string]any{"paused": true}},
		{"DELETE", base + "/nodes/" + a1, nil}, {"POST", base + "/pledges", map[string]any{"need_id": needID}},
		{"DELETE", base + "/pledges/" + needID, nil}, {"GET", base + "/export", nil},
	}
	for _, r := range routes {
		w.call(r.method, r.path, r.body).problem(401, "unauthenticated")
		// An id that is not a UUID is not a session.
		w.call(r.method, r.path, r.body, asUser("1 OR 1=1")).problem(401, "unauthenticated")
		if r.method != "GET" {
			w.call(r.method, r.path, r.body, asUser(alice), noCSRF()).problem(403, "forbidden")
			w.call(r.method, r.path, r.body, asUser(alice), header("X-NP-CSRF", "0")).problem(403, "forbidden")
		}
	}
	if got := rowHash(w, a1); got != hashes[a1] {
		t.Fatal("node changed by requests without session or CSRF header")
	}
	if n := one[int](w, `SELECT count(*) FROM contributor_profiles`); n != 1 {
		t.Fatalf("%d profiles after refused requests", n)
	}
	// Answers under /me are never cached by a proxy.
	if cc := w.call("GET", base, nil, asUser(alice)).Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("Cache-Control of /me: %q", cc)
	}
}

func TestNodeControl(t *testing.T) {
	w := newWorld(t)
	alice := w.user("alice", 400*day)
	id := w.node(nodeSpec{Owner: alice, Country: "MN", Region: "1", RegionName: "Ulaanbaatar", City: "Ulaanbaatar", NetworkType: "RES", ASN: 17882, IPv4: "203.0.113.10"})
	w.identity(id)
	w.identity(id)
	path := "/api/v1/me/contributor/nodes/" + id
	type state struct {
		DisplayName, Visibility, Country, RegionCode, RegionName, City, GeoSource, PlanVersion, PausedReason, Status string
		Paused, Override                                                                                             bool
		Commands                                                                                                     []byte
		RetiredAt                                                                                                    *time.Time
	}
	read := func() state {
		var s state
		if err := w.pool.QueryRow(context.Background(), `SELECT display_name, public_visibility, country::text, region_code, region_name, city,
			geo_source, plan_version, paused_reason, status, paused, location_override, pending_commands, retired_at FROM nodes WHERE id = $1::uuid`, id).
			Scan(&s.DisplayName, &s.Visibility, &s.Country, &s.RegionCode, &s.RegionName, &s.City, &s.GeoSource, &s.PlanVersion,
				&s.PausedReason, &s.Status, &s.Paused, &s.Override, &s.Commands, &s.RetiredAt); err != nil {
			t.Fatal(err)
		}
		return s
	}
	events := func(kind string) int {
		return one[int](w, `SELECT count(*) FROM node_events WHERE node_id = $1::uuid AND kind = $2 AND actor_user_id = $3::uuid`, id, kind, alice)
	}
	isV7 := func(v string) bool {
		u, err := uuid.Parse(v)
		return err == nil && u.Version() == 7
	}

	// A name is not a plan change.
	n := w.call("PATCH", path, map[string]any{"display_name": "  attic\trouter "}, asUser(alice)).want(200).obj()
	if s := read(); s.DisplayName != "attic router" || s.PlanVersion != "" || str(t, n, "display_name") != "attic router" || events("config_change") != 1 {
		t.Errorf("after renaming: %+v", s)
	}
	// Pausing is one.
	n = w.call("PATCH", path, map[string]any{"paused": true}, asUser(alice)).want(200).obj()
	s := read()
	if !s.Paused || s.PausedReason == "" || !isV7(s.PlanVersion) || at(t, n, "paused") != true || events("config_change") != 2 {
		t.Errorf("after pausing: %+v", s)
	}
	v1 := s.PlanVersion
	w.call("PATCH", path, map[string]any{"paused": false}, asUser(alice)).want(200)
	if s = read(); s.Paused || s.PausedReason != "" || !isV7(s.PlanVersion) || s.PlanVersion == v1 {
		t.Errorf("after resuming: %+v", s)
	}
	v2 := s.PlanVersion
	// Hiding is not a plan change.
	n = w.call("PATCH", path, map[string]any{"public_visibility": "hidden"}, asUser(alice)).want(200).obj()
	if s = read(); s.Visibility != "hidden" || s.PlanVersion != v2 || str(t, n, "public_visibility") != "hidden" {
		t.Errorf("after hiding: %+v", s)
	}
	// A corrected location is.
	n = w.call("PATCH", path, map[string]any{"location": map[string]string{"country": "fr", "region_name": "Bretagne", "city": "Rennes"}}, asUser(alice)).want(200).obj()
	s = read()
	if s.Country != "FR" || s.RegionName != "Bretagne" || s.RegionCode != "" || s.City != "Rennes" || !s.Override || s.GeoSource != "operator" ||
		s.PlanVersion == v2 || !isV7(s.PlanVersion) || at(t, n, "location_override") != true || str(t, n, "country") != "FR" {
		t.Errorf("after the location correction: %+v", s)
	}
	if c := one[int](w, `SELECT count(*) FROM node_locations WHERE node_id = $1::uuid AND source = 'operator' AND country = 'FR' AND city = 'Rennes'`, id); c != 1 || events("location_change") != 1 {
		t.Errorf("location history: %d rows, %d events", c, events("location_change"))
	}
	v3 := s.PlanVersion
	w.call("PATCH", path, `{"location":null}`, asUser(alice)).want(200)
	if s = read(); s.Override || s.PlanVersion == v3 || s.Country != "FR" {
		t.Errorf("after removing the correction: %+v", s)
	}
	if got := len(w.auditsFor("community.node.update")); got != 6 {
		t.Errorf("%d audit entries for six changes", got)
	}

	// Refused changes.
	before := rowHash(w, id)
	for name, body := range map[string]any{
		"nothing":           map[string]any{},
		"markup":            map[string]any{"display_name": "<script>alert(1)</script>"},
		"long name":         map[string]any{"display_name": strings.Repeat("x", 61)},
		"bad visibility":    map[string]any{"public_visibility": "public"},
		"unknown country":   map[string]any{"location": map[string]string{"country": "XX", "city": "Nowhere"}},
		"markup in city":    map[string]any{"location": map[string]string{"country": "FR", "city": "<b>Paris</b>"}},
		"location no json":  `{"location":"Paris"}`,
		"unknown field":     map[string]any{"owner_user_id": newID()},
		"status is not set": map[string]any{"status": "online", "trust_level": "trusted"},
		"not json":          `{"paused":`,
		"two objects":       `{"paused":true}{"paused":false}`,
	} {
		w.call("PATCH", path, body, asUser(alice)).problem(400, "validation")
		if rowHash(w, id) != before {
			t.Fatalf("%s: the node changed on a refused request", name)
		}
	}
	big := `{"display_name":"` + strings.Repeat("a", 70_000) + `"}`
	if r := w.call("PATCH", path, big, asUser(alice)); r.Status != 413 && r.Status != 400 {
		t.Errorf("oversized body: status %d", r.Status)
	}

	// Retiring. An open claim code dies with the node.
	vBefore := read().PlanVersion
	w.claimCode(id, "OPEN-CODE-0005", time.Hour)
	// History, work and personal fields that the deletion removes.
	target, plan := newID(), newID()
	w.exec(`UPDATE nodes SET latitude = 48.11, longitude = -1.68, geo_accuracy_km = 20, prefix_v4 = '203.0.113.0/24', ipv6 = '2001:db8::10',
		tags = '{attic}', last_metrics = '{"cpu_percent":1}', capabilities = '{"ipv6":true}', local_limits = '{"max_concurrent":2}' WHERE id = $1::uuid`, id)
	w.exec(`INSERT INTO node_networks (id, node_id, ip_version, ip, prefix, asn) VALUES ($1::uuid, $2::uuid, 4, '203.0.113.10', '203.0.113.0/24', 17882)`, newID(), id)
	w.exec(`INSERT INTO targets (id, slug, name, category, host, status) VALUES ($1::uuid, 'example', 'Example', 'dns_resolver', 'example.com', 'approved')`, target)
	w.exec(`INSERT INTO measurement_plans (id, name, measurement_type) VALUES ($1::uuid, 'p', 'ping')`, plan)
	w.exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, interval_sec, timeout_ms, bucket)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'ping', 60, 5000, 'regional')`, newID(), id, target, plan)
	w.exec(`INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, not_after) VALUES ($1::uuid, $2::uuid, $3::uuid, 'ping', now() + interval '1 hour')`,
		newID(), id, target)
	w.exec(`INSERT INTO node_contributions (node_id, owner_user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT (node_id) DO NOTHING`, id, alice)
	w.exec(`INSERT INTO node_trust_state (node_id, evaluated_at, score) VALUES ($1::uuid, now(), 0.8) ON CONFLICT (node_id) DO NOTHING`, id)
	w.exec(`INSERT INTO node_trust_scores (id, node_id, score, level) VALUES ($1::uuid, $2::uuid, 0.8, 'trusted')`, newID(), id)
	w.exec(`INSERT INTO node_uptime_daily (node_id, day, slots_expected, slots_up, heartbeats, heartbeats_late, interruptions)
		VALUES ($1::uuid, current_date, 288, 280, 280, 0, 1) ON CONFLICT DO NOTHING`, id)
	w.exec(`INSERT INTO node_agent_starts (node_id, started_at) VALUES ($1::uuid, now())`, id)
	w.call("DELETE", path, nil, asUser(alice)).want(204)
	for what, sql := range map[string]string{
		"personal fields": `SELECT count(*) FROM nodes WHERE id = $1::uuid AND (ipv4 IS NOT NULL OR ipv6 IS NOT NULL OR prefix_v4 IS NOT NULL
			OR latitude IS NOT NULL OR longitude IS NOT NULL OR geo_accuracy_km IS NOT NULL OR city <> '' OR region_name <> '' OR display_name <> ''
			OR tags <> '{}' OR last_metrics <> '{}' OR capabilities <> '{}' OR local_limits <> '{}')`,
		"address history":     `SELECT count(*) FROM node_networks WHERE node_id = $1::uuid`,
		"location history":    `SELECT count(*) FROM node_locations WHERE node_id = $1::uuid`,
		"contributions":       `SELECT count(*) FROM node_contributions WHERE node_id = $1::uuid`,
		"claims":              `SELECT count(*) FROM node_claims WHERE node_id = $1::uuid`,
		"trust state":         `SELECT count(*) FROM node_trust_state WHERE node_id = $1::uuid`,
		"trust history":       `SELECT count(*) FROM node_trust_scores WHERE node_id = $1::uuid`,
		"daily uptime":        `SELECT count(*) FROM node_uptime_daily WHERE node_id = $1::uuid`,
		"agent starts":        `SELECT count(*) FROM node_agent_starts WHERE node_id = $1::uuid`,
		"active assignments":  `SELECT count(*) FROM measurement_assignments WHERE node_id = $1::uuid AND active`,
		"open jobs":           `SELECT count(*) FROM measurement_jobs WHERE node_id = $1::uuid AND status IN ('queued', 'leased')`,
		"events but the last": `SELECT count(*) FROM node_events WHERE node_id = $1::uuid AND NOT (kind = 'status_change' AND details->>'to' = 'retired')`,
	} {
		if c := one[int](w, sql, id); c != 0 {
			t.Errorf("%s left after deleting the node: %d", what, c)
		}
	}
	if c := one[int](w, `SELECT count(*) FROM nodes WHERE id = $1::uuid AND country = 'FR' AND asn = 17882 AND network_type = 'RES' AND name <> ''`, id); c != 1 {
		t.Error("country, network and name must stay to read old measurements")
	}
	if c := one[int](w, `SELECT count(*) FROM node_claims WHERE node_id = $1::uuid AND claimed_at IS NULL`, id); c != 0 {
		t.Errorf("%d open claim codes after retiring", c)
	}
	s = read()
	if s.Status != "retired" || s.RetiredAt == nil || !s.RetiredAt.Equal(w.now()) || s.PlanVersion == vBefore || !isV7(s.PlanVersion) {
		t.Errorf("after retiring: %+v", s)
	}
	var cmds []map[string]string
	if err := json.Unmarshal(s.Commands, &cmds); err != nil || len(cmds) != 1 || cmds[0]["type"] != "revoked" || cmds[0]["reason"] == "" || !isV7(cmds[0]["id"]) {
		t.Errorf("pending commands: %s", s.Commands)
	}
	if c := one[int](w, `SELECT count(*) FROM node_identities WHERE node_id = $1::uuid AND revoked_at IS NOT NULL AND revoked_reason <> ''`, id); c != 2 {
		t.Errorf("%d identities revoked, want 2", c)
	}
	if events("status_change") != 1 || len(w.auditsFor("community.node.retire")) != 1 {
		t.Errorf("retire: %d events, %d audit entries", events("status_change"), len(w.auditsFor("community.node.retire")))
	}
	// A retired node is gone for the owner, and cannot be retired twice.
	w.call("DELETE", path, nil, asUser(alice)).problem(404, "not_found")
	w.call("GET", path, nil, asUser(alice)).problem(404, "not_found")
	w.call("PATCH", path, map[string]any{"paused": true}, asUser(alice)).problem(404, "not_found")
	if l := w.call("GET", "/api/v1/me/contributor/nodes", nil, asUser(alice)).want(200).list(); len(l) != 0 {
		t.Errorf("retired node still listed: %v", l)
	}
	if cmdsAfter := read().Commands; !bytes.Equal(cmdsAfter, s.Commands) {
		t.Error("a second retire queued another command")
	}
}

func TestProfileLifecycleAndHandleRules(t *testing.T) {
	w := newWorld(t, func(d *Deps) { d.Options.ProfileWritesPerMinute = 1000 })
	alice, bob := w.user("alice", 400*day), w.user("bob", 400*day)
	const route = "/api/v1/me/contributor/profile"
	put := func(user string, body map[string]any) response { return w.call("PUT", route, body, asUser(user)) }
	fieldOf := func(r response) string {
		var p struct {
			Errors []struct{ Field, Message string }
		}
		_ = json.Unmarshal(r.Body, &p)
		if len(p.Errors) == 0 {
			return ""
		}
		if p.Errors[0].Message == "" || strings.ContainsAny(p.Errors[0].Message, "!–—") {
			t.Errorf("field message breaks the writing rules: %q", p.Errors[0].Message)
		}
		return p.Errors[0].Field
	}

	if d := w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj(); at(t, d, "profile") != nil {
		t.Fatalf("profile before creation: %v", d["profile"])
	}
	if f := fieldOf(put(alice, map[string]any{"display_name": "No Handle"}).problem(400, "validation")); f != "handle" {
		t.Errorf("missing handle reported on %q", f)
	}
	for _, h := range []string{
		"ab", "-abc", "abc-", "a--b", "has space", "über-node", "under_score", "dot.dot", strings.Repeat("a", 31), "",
		"netpulse", "netpulse-fan", "net-pulse-team", "examplenet", "example-net-x", // the platform name
		"admin", "the-admin", "admin-berlin", "support-team", "moderator1", "official-node", "x-staff", "root", "security-guy", // official roles
		"nazi-x", "fuckthis", // abuse list
		"leaderboard", "settings", "api", "me", "null", "anonymous", // reserved words
	} {
		r := put(alice, map[string]any{"handle": h})
		if r.Status != 400 || fieldOf(r) != "handle" {
			t.Errorf("handle %q: status %d, body %s", h, r.Status, r.Body)
		}
	}
	if n := one[int](w, `SELECT count(*) FROM contributor_profiles`); n != 0 {
		t.Fatalf("a refused handle created a profile")
	}

	// Creation. Everything starts private.
	p := put(alice, map[string]any{"handle": " Night-Owl "}).want(201).obj()
	if str(t, p, "handle") != "night-owl" || at(t, p, "is_public") != false || at(t, p, "on_leaderboard") != false ||
		at(t, p, "show_countries") != false || at(t, p, "show_networks") != false || at(t, p, "show_since") != true ||
		at(t, p, "member_number") != nil || at(t, p, "hidden_by_admin") != false || at(t, p, "handle_change_allowed_at") != nil {
		t.Errorf("new profile: %v", p)
	}
	w.call("GET", "/api/v1/community/contributors/night-owl", nil).problem(404, "not_found")

	// The rankings need a public profile.
	if f := fieldOf(put(alice, map[string]any{"on_leaderboard": true}).problem(400, "validation")); f != "on_leaderboard" {
		t.Errorf("leaderboard without public profile reported on %q", f)
	}
	p = put(alice, map[string]any{"is_public": true, "on_leaderboard": true, "display_name": "Night​ Owl\x07", "bio": "Line one\nLine two",
		"website": "https://example.org/owl"}).want(200).obj()
	if at(t, p, "is_public") != true || str(t, p, "display_name") != "Night Owl" || str(t, p, "bio") != "Line one\nLine two" || str(t, p, "website") != "https://example.org/owl" {
		t.Errorf("updated profile: %v", p)
	}
	pub := w.call("GET", "/api/v1/community/contributors/night-owl", nil).want(200).obj()
	if str(t, pub, "handle") != "night-owl" || str(t, pub, "display_name") != "Night Owl" {
		t.Errorf("public profile: %v", pub)
	}
	w.call("GET", "/api/v1/community/contributors/NIGHT-OWL", nil).want(200)
	// Switching the profile to private takes it off the rankings in the same request, or is refused.
	if f := fieldOf(put(alice, map[string]any{"is_public": false}).problem(400, "validation")); f != "on_leaderboard" {
		t.Errorf("going private while listed reported on %q", f)
	}

	// Field rules.
	for field, v := range map[string]any{
		"bio":          "<img src=x onerror=alert(1)>",
		"display_name": "Official Support",
		"website":      "http://example.org",
	} {
		if f := fieldOf(put(alice, map[string]any{field: v}).problem(400, "validation")); f != field {
			t.Errorf("%s = %v reported on %q", field, v, f)
		}
	}
	for field, v := range map[string]string{
		"bio": strings.Repeat("b", 281), "display_name": strings.Repeat("d", 51), "website": "javascript:alert(1)",
	} {
		put(alice, map[string]any{field: v}).problem(400, "validation")
	}
	for _, site := range []string{"https://user:pw@example.org", "https://localhost", "//example.org", "https://exa mple.org", "ftp://example.org", `https://example.org/"onmouseover="x`} {
		put(alice, map[string]any{"website": site}).problem(400, "validation")
	}
	put(alice, map[string]any{"display_name": "Example Net Team"}).problem(400, "validation")
	put(alice, map[string]any{"handle": "night-owl", "unknown_field": 1}).problem(400, "validation")
	// Read-only fields are accepted and ignored.
	p = put(alice, map[string]any{"member_number": 1, "hidden_by_admin": true, "handle_change_allowed_at": nil}).want(200).obj()
	if at(t, p, "member_number") != nil || at(t, p, "hidden_by_admin") != false {
		t.Errorf("read-only fields were written: %v", p)
	}

	// Handles are unique without regard to case.
	put(bob, map[string]any{"handle": "night-owl"}).problem(409, "conflict")
	put(bob, map[string]any{"handle": "NIGHT-OWL"}).problem(409, "conflict")

	// One change is free, then the interval applies. The old handle stays blocked for others.
	t1 := w.now()
	p = put(alice, map[string]any{"handle": "day-owl"}).want(200).obj()
	allowed, err := time.Parse(time.RFC3339, str(t, p, "handle_change_allowed_at"))
	if err != nil || !allowed.Equal(t1.Add(30*day)) {
		t.Errorf("handle_change_allowed_at = %v, want %v", p["handle_change_allowed_at"], t1.Add(30*day))
	}
	w.call("GET", "/api/v1/community/contributors/night-owl", nil).problem(404, "not_found")
	w.call("GET", "/api/v1/community/contributors/day-owl", nil).want(200)
	put(bob, map[string]any{"handle": "night-owl"}).problem(409, "conflict")
	if f := fieldOf(put(alice, map[string]any{"handle": "third-owl"}).problem(400, "validation")); f != "handle" {
		t.Errorf("change inside the interval reported on %q", f)
	}
	// Sending the current handle again is not a change.
	put(alice, map[string]any{"handle": "day-owl", "bio": "same handle"}).want(200)
	w.clock.Advance(29 * day)
	put(alice, map[string]any{"handle": "third-owl"}).problem(400, "validation")
	w.clock.Advance(2 * day)
	// After the interval the owner may take back the handle they released.
	put(alice, map[string]any{"handle": "night-owl"}).want(200)
	put(bob, map[string]any{"handle": "day-owl"}).problem(409, "conflict") // released 31 days in, blocked for 90 days
	w.clock.Advance(89 * day)
	put(bob, map[string]any{"handle": "day-owl"}).problem(409, "conflict")
	w.clock.Advance(2 * day)
	put(bob, map[string]any{"handle": "day-owl"}).want(201)

	// Deleting.
	w.call("DELETE", route, nil, asUser(alice)).want(204)
	w.call("GET", "/api/v1/community/contributors/night-owl", nil).problem(404, "not_found")
	if d := w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj(); at(t, d, "profile") != nil {
		t.Errorf("profile after deletion: %v", d["profile"])
	}
	w.call("DELETE", route, nil, asUser(alice)).problem(404, "not_found")
	w.call("DELETE", route, nil, asUser(bob)).want(204)
	put(bob, map[string]any{"handle": "night-owl"}).problem(409, "conflict")
	put(alice, map[string]any{"handle": "night-owl"}).want(201)

	if c, u, d := len(w.auditsFor("community.profile.create")), len(w.auditsFor("community.profile.update")), len(w.auditsFor("community.profile.delete")); c != 3 || u != 5 || d != 2 {
		t.Errorf("audit entries: %d create, %d update, %d delete", c, u, d)
	}
	for _, a := range w.auditsFor("community.profile.update") {
		if a.EntityType != "contributor_profile" || a.EntityID != alice || a.Details["handle"] == nil {
			t.Errorf("audit entry: %+v", a)
		}
	}
}

func TestLeaderboardOptIn(t *testing.T) {
	w := newWorld(t)
	mk := func(name string, cities int, p *profileSpec) string {
		u := w.user(name, 400*day)
		for i := 0; i < cities; i++ {
			w.node(nodeSpec{Owner: u, Country: "DE", City: name + "-city-" + string(rune('a'+i)), ASN: int64(64500 + len(name)*10 + i), Since: 300 * day, UptimeDays: 90})
		}
		if p != nil {
			w.profile(u, *p)
		}
		return u
	}
	listed := mk("listed", 3, &profileSpec{Handle: "listed-op", Public: true, Leaderboard: true})
	mk("second", 2, &profileSpec{Handle: "second-op", Public: true, Leaderboard: true})
	mk("publiconly", 4, &profileSpec{Handle: "public-only", Public: true})
	mk("private", 4, &profileSpec{Handle: "private-op"})
	mk("noprofile", 4, nil)
	mk("hidden", 4, &profileSpec{Handle: "hidden-op", Public: true, Leaderboard: true, Hid: true})
	young := w.user("young", 3*day)
	w.node(nodeSpec{Owner: young, Country: "DE", City: "young-city", ASN: 64999, Since: 300 * day, UptimeDays: 90})
	w.profile(young, profileSpec{Handle: "young-op", Public: true, Leaderboard: true})
	w.recompute()

	board := func(q string) map[string]any {
		return w.call("GET", "/api/v1/community/leaderboard"+q, nil).want(200).obj()
	}
	handles := func(b map[string]any) []string {
		var out []string
		for _, e := range at(t, b, "entries").([]any) {
			out = append(out, str(t, e, "handle"))
		}
		return out
	}
	b := board("")
	if got := strings.Join(handles(b), ","); got != "listed-op,second-op" {
		t.Fatalf("leaderboard: %s", got)
	}
	if num(t, b, "contributors_listed") != 2 || num(t, b, "contributors_unlisted") != 5 || str(t, b, "board") != "overall" || str(t, b, "period") != "all" || str(t, b, "basis") == "" {
		t.Errorf("leaderboard head: %v", b)
	}
	e0 := at(t, b, "entries.0")
	if num(t, e0, "rank") != 1 || num(t, e0, "score") <= num(t, b, "entries.1.score") || num(t, e0, "perspectives") != 3 || num(t, e0, "countries_count") != 1 || num(t, e0, "networks_count") != 3 {
		t.Errorf("first entry: %v", e0)
	}
	for _, q := range []string{"?board=reliability", "?board=coverage", "?board=newcomers", "?period=30d", "?board=coverage&period=30d", "?limit=1"} {
		for _, h := range handles(board(q)) {
			if h != "listed-op" && h != "second-op" {
				t.Errorf("leaderboard%s lists %s", q, h)
			}
		}
	}
	if got := handles(board("?limit=1")); len(got) != 1 {
		t.Errorf("limit=1 returned %v", got)
	}
	for _, q := range []string{"?board=volume", "?period=7d", "?limit=0", "?limit=-3", "?limit=x"} {
		w.call("GET", "/api/v1/community/leaderboard"+q, nil).problem(400, "validation")
	}
	board("?limit=500") // accepted, capped at 200

	// The dashboard shows a rank only to listed contributors.
	d := w.call("GET", "/api/v1/me/contributor", nil, asUser(listed)).want(200).obj()
	if num(t, d, "rank.overall") != 1 || num(t, d, "rank.of") != 2 {
		t.Errorf("rank of the listed operator: %v", d["rank"])
	}
	// The public profile shows the rank of a listed contributor and none otherwise.
	if p := w.call("GET", "/api/v1/community/contributors/listed-op", nil).want(200).obj(); num(t, p, "rank_overall") != 1 || at(t, p, "score") == nil {
		t.Errorf("public profile of a listed operator: %v", p)
	}
	if p := w.call("GET", "/api/v1/community/contributors/public-only", nil).want(200).obj(); at(t, p, "rank_overall") != nil {
		t.Errorf("public profile of an unlisted operator has a rank: %v", p["rank_overall"])
	}

	// Leaving the rankings takes effect at once, without waiting for the next run.
	w.call("PUT", "/api/v1/me/contributor/profile", map[string]any{"on_leaderboard": false}, asUser(listed)).want(200)
	if got := strings.Join(handles(board("")), ","); got != "second-op" {
		t.Errorf("after opting out: %s", got)
	}
	// Opting in again is visible after the next run at the latest.
	w.call("PUT", "/api/v1/me/contributor/profile", map[string]any{"on_leaderboard": true}, asUser(listed)).want(200)
	w.recompute()
	if got := strings.Join(handles(board("")), ","); got != "listed-op,second-op" {
		t.Errorf("after opting in again: %s", got)
	}

	// The switch for all rankings.
	admin := w.user("admin", 400*day)
	w.call("PATCH", "/api/admin/v1/community/settings", map[string]any{"leaderboard_enabled": false}, asUser(admin), withPerms(PermSettings)).want(200)
	w.call("GET", "/api/v1/community/leaderboard", nil).problem(404, "disabled")
	if p := w.call("GET", "/api/v1/community/contributors/listed-op", nil).want(200).obj(); at(t, p, "rank_overall") != nil {
		t.Errorf("rank shown while rankings are off: %v", p["rank_overall"])
	}
	w.call("PATCH", "/api/admin/v1/community/settings", map[string]any{"leaderboard_enabled": true, "public_profiles_enabled": false}, asUser(admin), withPerms(PermSettings)).want(200)
	w.call("GET", "/api/v1/community/contributors/listed-op", nil).problem(404, "not_found")
	if got := handles(board("")); len(got) != 0 {
		t.Errorf("rankings list %v while public profiles are off", got)
	}
}
