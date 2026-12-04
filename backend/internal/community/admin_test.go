package community

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const adminBase = "/api/admin/v1/community"

// adminWorld is a small community with something to moderate.
func adminWorld(t *testing.T) (w *world, admin, alice, bob, carol string) {
	w = newWorld(t)
	admin = w.user("admin", 900*day)
	alice, bob, carol = w.user("alice", 400*day), w.user("bob", 400*day), w.user("carol", 400*day)
	w.node(nodeSpec{Owner: alice, Country: "MN", City: "Erdenet", NetworkType: "RES", ASN: 17882, IPv4: "203.0.113.10", Since: 400 * day, UptimeDays: 90})
	w.node(nodeSpec{Owner: alice, Country: "DE", City: "Falkenstein", ASN: 24940, IPv4: "198.51.100.10", Since: 400 * day, UptimeDays: 90})
	w.profile(alice, profileSpec{Handle: "alice-ops", DisplayName: "Alice", Public: true, Leaderboard: true, ShowCountries: true, ShowNetworks: true, ShowSince: true})
	// Bob enrolled five identical nodes in one /24 within minutes.
	for i := 0; i < 5; i++ {
		w.node(nodeSpec{Owner: bob, Country: "FR", City: "Paris", ASN: 3215, IPv4: fmt.Sprintf("192.0.2.%d", 10+i), CapHash: "same-image",
			Age: 30*day + time.Duration(i)*time.Minute, Since: 20 * day, UptimeDays: 20})
	}
	w.profile(bob, profileSpec{Handle: "bob-farm", Public: true, Leaderboard: true})
	w.profile(carol, profileSpec{Handle: "carol-idle"})
	w.recompute()
	return
}

func TestAdminPermissions(t *testing.T) {
	w, admin, alice, _, _ := adminWorld(t)
	routes := []struct {
		method, path, perm string
		body               any
		ok                 int
	}{
		{"GET", "/contributors", PermRead, nil, 200},
		{"GET", "/contributors/" + alice, PermRead, nil, 200},
		{"POST", "/contributors/" + alice + "/achievements", PermWrite, map[string]any{"action": "award", "key": "anchor_host", "grade": 0, "note": "runs our anchor"}, 200},
		{"POST", "/contributors/" + alice + "/moderation", PermWrite, map[string]any{"action": "exclude_from_leaderboard", "reason": "test"}, 200},
		{"GET", "/achievements", PermRead, nil, 200},
		{"GET", "/settings", PermRead, nil, 200},
		{"PATCH", "/settings", PermSettings, map[string]any{"min_node_age_days": 7}, 200},
		{"GET", "/needs", PermRead, nil, 200},
		{"POST", "/recompute", PermWrite, nil, 200},
		{"GET", "/stats", PermRead, nil, 200},
		{"GET", "/runs", PermRead, nil, 200},
	}
	all := []string{PermRead, PermWrite, PermSettings}
	before := one[string](w, `SELECT md5(string_agg(t, '|')) FROM (
		SELECT a::text AS t FROM contributor_achievements a UNION ALL SELECT a::text FROM contributor_accounts a
		UNION ALL SELECT s::text FROM system_settings s UNION ALL SELECT r.id::text FROM community_runs r ORDER BY 1) x`)
	for _, r := range routes {
		path := adminBase + r.path
		// Not signed in.
		w.call(r.method, path, r.body).problem(401, "unauthenticated")
		// Signed in without any permission.
		w.call(r.method, path, r.body, asUser(admin)).problem(403, "forbidden")
		// A contributor is not an administrator.
		w.call(r.method, path, r.body, asUser(alice)).problem(403, "forbidden")
		// Every permission except the right one.
		var others []string
		for _, p := range all {
			if p != r.perm {
				others = append(others, p)
			}
		}
		w.call(r.method, path, r.body, asUser(admin), withPerms(others...)).problem(403, "forbidden")
		if r.method != "GET" {
			w.call(r.method, path, r.body, asUser(admin), withPerms(r.perm), noCSRF()).problem(403, "forbidden")
		}
	}
	after := one[string](w, `SELECT md5(string_agg(t, '|')) FROM (
		SELECT a::text AS t FROM contributor_achievements a UNION ALL SELECT a::text FROM contributor_accounts a
		UNION ALL SELECT s::text FROM system_settings s UNION ALL SELECT r.id::text FROM community_runs r ORDER BY 1) x`)
	if before != after {
		t.Fatal("a refused admin request changed data")
	}
	if n := len(w.audits); n != 0 {
		t.Fatalf("%d audit entries from refused requests", n)
	}
	// With the right permission every route answers, and answers are private.
	for _, r := range routes {
		res := w.call(r.method, adminBase+r.path, r.body, asUser(admin), withPerms(r.perm)).want(r.ok)
		if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Errorf("%s %s: Cache-Control %q", r.method, r.path, cc)
		}
	}
	// Each mutation was audited once, with the administrator as the actor.
	for action, entity := range map[string]string{
		"community.achievement.award": alice, "community.moderation.exclude_from_leaderboard": alice,
		"community.settings.update": "community", "community.recompute": "",
	} {
		calls := w.auditsFor(action)
		if len(calls) != 1 || calls[0].Actor != admin || (entity != "" && calls[0].EntityID != entity) {
			t.Errorf("audit %s: %+v", action, calls)
		}
	}
	if a := w.auditsFor("community.recompute"); len(a) == 1 && (a[0].EntityType != "community" || a[0].EntityID != w.svc.Status().LastRunID) {
		t.Errorf("recompute audit: %+v, last run %s", a[0], w.svc.Status().LastRunID)
	}

	// Without an injected permission check nothing is allowed.
	bare := newWorld(t, func(d *Deps) { d.RequirePermission = nil })
	u := bare.user("someone", 10*day)
	for _, r := range routes {
		path := strings.ReplaceAll(adminBase+r.path, alice, u)
		bare.call(r.method, path, r.body, asUser(u), withPerms(all...)).problem(403, "forbidden")
	}
}

func TestAdminContributorsAndFlags(t *testing.T) {
	w, admin, alice, bob, carol := adminWorld(t)
	get := func(q string) response {
		return w.call("GET", adminBase+"/contributors"+q, nil, asUser(admin), withPerms(PermRead))
	}
	ids := func(r response) []string {
		var out []string
		for _, c := range r.want(200).list() {
			out = append(out, str(t, c, "user_id"))
		}
		return out
	}
	// Everybody with a node or a profile, best score first.
	if got := ids(get("")); len(got) != 3 || got[0] != alice || got[2] != carol {
		t.Fatalf("contributors: %v (alice %s, bob %s, carol %s)", got, alice, bob, carol)
	}
	var page struct {
		Page struct {
			NextCursor *string `json:"next_cursor"`
			Total      *int    `json:"total"`
			Limit      int     `json:"limit"`
		} `json:"page"`
	}
	r := get("?limit=2")
	if err := json.Unmarshal(r.Body, &page); err != nil || page.Page.NextCursor == nil || page.Page.Total == nil || *page.Page.Total != 3 || page.Page.Limit != 2 || len(ids(r)) != 2 {
		t.Fatalf("first page: %s", r.Body)
	}
	if rest := ids(get("?limit=2&cursor=" + *page.Page.NextCursor)); len(rest) != 1 || rest[0] != carol {
		t.Errorf("second page: %v", rest)
	}
	// The administrator sees the account behind a handle.
	first := get("").list()[0]
	if str(t, first, "email") != "alice@operators.example" || str(t, first, "handle") != "alice-ops" || num(t, first, "nodes_total") != 2 ||
		num(t, first, "member_number") != 1 || num(t, first, "rank_overall") != 1 || num(t, first, "score") <= 0 || len(at(t, first, "achievements").([]any)) == 0 {
		t.Errorf("row of alice: %v", first)
	}
	// Search by handle and by email.
	for q, want := range map[string]string{"?q=bob-farm": bob, "?q=carol%40operators": carol, "?q=ALICE": alice} {
		if got := ids(get(q)); len(got) != 1 || got[0] != want {
			t.Errorf("search %s: %v", q, got)
		}
	}
	if got := ids(get("?q=nobody-here")); len(got) != 0 {
		t.Errorf("search without a match: %v", got)
	}
	// Flags are shown to administrators and never change the score.
	for _, q := range []string{"?flag=any", "?flag=prefix_cluster", "?flag=enrollment_burst", "?flag=identical_capabilities"} {
		if got := ids(get(q)); len(got) != 1 || got[0] != bob {
			t.Errorf("filter %s: %v", q, got)
		}
	}
	if got := ids(get("?flag=score_jump")); len(got) != 0 {
		t.Errorf("score_jump: %v", got)
	}
	detail := w.call("GET", adminBase+"/contributors/"+bob, nil, asUser(admin), withPerms(PermRead)).want(200).obj()
	codes := map[string]bool{}
	for _, f := range at(t, detail, "flags").([]any) {
		codes[str(t, f, "code")] = true
		if txt := str(t, f, "text"); txt == "" || strings.ContainsAny(txt, "!–—") {
			t.Errorf("flag text: %q", txt)
		}
	}
	if !codes["prefix_cluster"] || !codes["enrollment_burst"] || !codes["identical_capabilities"] || len(codes) != 3 {
		t.Errorf("flags of bob: %v", codes)
	}
	// Five nodes at one vantage point count as one perspective. The flags did
	// not take anything away on top of that.
	if len(at(t, detail, "nodes").([]any)) != 5 || len(at(t, detail, "components").([]any)) != 5 || at(t, detail, "eligible") != true {
		t.Errorf("detail of bob: %v", detail)
	}
	bobScore := one[float64](w, `SELECT score::float8 FROM contributor_scores WHERE user_id = $1::uuid`, bob)
	if p := one[int](w, `SELECT perspectives FROM contributor_scores WHERE user_id = $1::uuid`, bob); p != 1 {
		t.Errorf("bob has %d perspectives", p)
	}
	w.exec(`UPDATE nodes SET capabilities_hash = id::text, registered_at = registered_at - (random() * interval '200 days') WHERE owner_user_id = $1::uuid`, bob)
	w.recompute()
	if got := one[float64](w, `SELECT score::float8 FROM contributor_scores WHERE user_id = $1::uuid`, bob); got != bobScore {
		t.Errorf("the score of bob changed from %v to %v when two flags went away", bobScore, got)
	}
	if f := one[string](w, `SELECT flags::text FROM contributor_scores WHERE user_id = $1::uuid`, bob); strings.Contains(f, "enrollment_burst") || !strings.Contains(f, "prefix_cluster") {
		t.Errorf("flags after the change: %s", f)
	}

	// Sorting and bad parameters.
	if got := ids(get("?sort=handle")); got[0] != alice || got[1] != bob {
		t.Errorf("sort by handle: %v", got)
	}
	if got := ids(get("?sort=-nodes")); got[0] != bob {
		t.Errorf("sort by nodes: %v", got)
	}
	for _, q := range []string{"?sort=email", "?flag=nonsense", "?limit=0", "?cursor=abc", "?q=" + strings.Repeat("x", 300)} {
		get(q).problem(400, "validation")
	}
	w.call("GET", adminBase+"/contributors/"+newID(), nil, asUser(admin), withPerms(PermRead)).problem(404, "not_found")
	w.call("GET", adminBase+"/contributors/nope", nil, asUser(admin), withPerms(PermRead)).problem(404, "not_found")
}

func TestAdminAwardRevokeAndNoAutomaticRemoval(t *testing.T) {
	w, admin, alice, _, carol := adminWorld(t)
	post := func(user string, body map[string]any) response {
		return w.call("POST", adminBase+"/contributors/"+user+"/achievements", body, asUser(admin), withPerms(PermWrite))
	}
	held := func(user string) map[string]int {
		return awardKeys(t, at(t, w.call("GET", "/api/v1/me/contributor", nil, asUser(user)).want(200).obj(), "achievements"))
	}
	start := held(alice)
	if _, ok := start["trusted_source"]; !ok || start["long_term_operator"] != 2 {
		t.Fatalf("alice starts with %v", start)
	}

	// Manual award.
	list := post(carol, map[string]any{"action": "award", "key": "anchor_host", "grade": 0, "note": "Hosts the anchor of the university"}).want(200).list()
	if len(list) != 1 || str(t, list[0], "origin") != "manual" || str(t, list[0], "note") != "Hosts the anchor of the university" || at(t, list[0], "revoked_at") != nil {
		t.Fatalf("after the award: %v", list)
	}
	post(carol, map[string]any{"action": "award", "key": "anchor_host", "grade": 0}).problem(409, "conflict")
	if a := w.auditsFor("community.achievement.award"); len(a) != 1 || a[0].Details["key"] != "anchor_host" || a[0].EntityID != carol || a[0].Actor != admin {
		t.Errorf("audit: %+v", a)
	}
	if by := one[string](w, `SELECT awarded_by::text FROM contributor_achievements WHERE user_id = $1::uuid`, carol); by != admin {
		t.Errorf("awarded_by = %s", by)
	}
	// Invalid requests.
	for name, body := range map[string]map[string]any{
		"unknown key":            {"action": "award", "key": "best_person", "grade": 0},
		"grade on single":        {"action": "award", "key": "anchor_host", "grade": 1},
		"grade zero on graded":   {"action": "award", "key": "trusted_source", "grade": 0},
		"grade too high":         {"action": "award", "key": "high_availability", "grade": 3},
		"unknown action":         {"action": "delete", "key": "anchor_host", "grade": 0},
		"revoke without reason":  {"action": "revoke", "key": "anchor_host", "grade": 0},
		"revoke blank reason":    {"action": "revoke", "key": "anchor_host", "grade": 0, "reason": "   "},
		"markup in note":         {"action": "award", "key": "ipv6_pioneer", "grade": 0, "note": "<b>x</b>"},
		"unknown field":          {"action": "award", "key": "ipv6_pioneer", "grade": 0, "user_id": alice},
		"reason longer than 500": {"action": "revoke", "key": "anchor_host", "grade": 0, "reason": strings.Repeat("r", 501)},
	} {
		if r := post(carol, body); r.Status != 400 {
			t.Errorf("%s: status %d: %s", name, r.Status, r.Body)
		}
	}
	post(newID(), map[string]any{"action": "award", "key": "anchor_host", "grade": 0}).problem(404, "not_found")
	post("x", map[string]any{"action": "award", "key": "anchor_host", "grade": 0}).problem(404, "not_found")

	// Revoke an automatic distinction of alice, with a reason.
	list = post(alice, map[string]any{"action": "revoke", "key": "trusted_source", "grade": 3, "reason": "Trust history was reset after an audit"}).want(200).list()
	found := false
	for _, a := range list {
		if str(t, a, "key") == "trusted_source" && num(t, a, "grade") == 3 {
			found = true
			if at(t, a, "revoked_at") == nil || str(t, a, "revoked_reason") != "Trust history was reset after an audit" || str(t, a, "origin") != "automatic" {
				t.Errorf("revoked row: %v", a)
			}
		}
	}
	if !found {
		t.Fatalf("revoked row missing in %v", list)
	}
	if a := w.auditsFor("community.achievement.revoke"); len(a) != 1 || a[0].Details["reason"] != "Trust history was reset after an audit" || a[0].Details["grade"] != 3 {
		t.Errorf("audit: %+v", a)
	}
	post(alice, map[string]any{"action": "revoke", "key": "trusted_source", "grade": 3, "reason": "again"}).problem(404, "not_found")
	// The owner now holds the next lower grade, and the public profile agrees.
	if got := held(alice); got["trusted_source"] != 2 {
		t.Errorf("alice after the revocation: %v", got)
	}
	pub := awardKeys(t, at(t, w.call("GET", "/api/v1/community/contributors/alice-ops", nil).want(200).obj(), "achievements"))
	if pub["trusted_source"] != 2 {
		t.Errorf("public profile after the revocation: %v", pub)
	}
	// The recomputation does not hand it out again, although the facts still justify it.
	w.touch()
	w.recompute()
	if got := held(alice); got["trusted_source"] != 2 {
		t.Errorf("a revoked distinction came back: %v", got)
	}
	if n := one[int](w, `SELECT count(*) FROM contributor_achievements WHERE user_id = $1::uuid AND achievement_key = 'trusted_source' AND grade = 3 AND revoked_at IS NOT NULL`, alice); n != 1 {
		t.Errorf("revoked row is gone")
	}
	// An administrator can give it back.
	post(alice, map[string]any{"action": "award", "key": "trusted_source", "grade": 3, "note": "Audit finished"}).want(200)
	if got := held(alice); got["trusted_source"] != 3 {
		t.Errorf("after the manual return: %v", got)
	}

	// No automatic removal: all nodes of alice are quarantined, then retired.
	before := held(alice)
	rows := one[int](w, `SELECT count(*) FROM contributor_achievements WHERE user_id = $1::uuid AND revoked_at IS NULL`, alice)
	w.exec(`UPDATE nodes SET status = 'quarantined', trust_level = 'quarantined' WHERE owner_user_id = $1::uuid`, alice)
	w.recompute()
	d := w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	if num(t, d, "score.score") != 0 || num(t, d, "score.nodes_counted") != 0 {
		t.Errorf("quarantined nodes still score: %v", d["score"])
	}
	for _, n := range at(t, d, "nodes").([]any) {
		if !strings.Contains(str(t, n, "contribution.not_counted_reason"), "quarantine") {
			t.Errorf("reason for a quarantined node: %v", at(t, n, "contribution"))
		}
	}
	w.exec(`UPDATE nodes SET status = 'retired', retired_at = now() WHERE owner_user_id = $1::uuid`, alice)
	w.clock.Advance(40 * day)
	w.touch()
	w.recompute()
	after := held(alice)
	if fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("distinctions changed after the nodes left:\nbefore %v\nafter  %v", before, after)
	}
	if n := one[int](w, `SELECT count(*) FROM contributor_achievements WHERE user_id = $1::uuid AND revoked_at IS NULL`, alice); n != rows {
		t.Errorf("%d rows in force, %d before", n, rows)
	}
}

func TestAdminModeration(t *testing.T) {
	w, admin, alice, bob, carol := adminWorld(t)
	mod := func(user string, body map[string]any) response {
		return w.call("POST", adminBase+"/contributors/"+user+"/moderation", body, asUser(admin), withPerms(PermWrite))
	}
	boardHandles := func() string {
		var out []string
		for _, e := range at(t, w.call("GET", "/api/v1/community/leaderboard", nil).want(200).obj(), "entries").([]any) {
			out = append(out, str(t, e, "handle"))
		}
		return strings.Join(out, ",")
	}
	if got := boardHandles(); got != "alice-ops,bob-farm" {
		t.Fatalf("leaderboard at the start: %s", got)
	}
	unknownBody := w.call("GET", "/api/v1/community/contributors/no-such-handle", nil).problem(404, "not_found").Body

	// Hide.
	mod(alice, map[string]any{"action": "hide"}).problem(400, "validation")
	c := mod(alice, map[string]any{"action": "hide", "reason": "Impersonates a provider"}).want(200).obj()
	if at(t, c, "hidden_by_admin") != true || str(t, c, "moderation_reason") != "Impersonates a provider" {
		t.Errorf("after hiding: %v", c)
	}
	if r := w.call("GET", "/api/v1/community/contributors/alice-ops", nil).problem(404, "not_found"); !bytes.Equal(r.Body, unknownBody) {
		t.Errorf("a hidden profile answers differently from an unknown one:\n%s\n%s", r.Body, unknownBody)
	}
	if got := boardHandles(); got != "bob-farm" {
		t.Errorf("leaderboard after hiding, before the next run: %s", got)
	}
	for _, path := range []string{"/api/v1/community", "/api/v1/community/leaderboard", "/api/v1/community/leaderboard?board=coverage&period=30d"} {
		if body := w.call("GET", path, nil).want(200).Body; bytes.Contains(body, []byte("alice-ops")) || bytes.Contains(body, []byte(`"Alice"`)) {
			t.Errorf("%s still names the hidden contributor", path)
		}
	}
	// The owner is told, and keeps the dashboard.
	d := w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	if at(t, d, "profile.hidden_by_admin") != true || at(t, d, "rank") != nil {
		t.Errorf("dashboard of a hidden contributor: profile %v rank %v", d["profile"], d["rank"])
	}
	w.recompute()
	d = w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200).obj()
	if at(t, d, "score.eligible") != false || !strings.Contains(str(t, d, "score.not_eligible_reason"), "administrator") || num(t, d, "score.score") <= 0 {
		t.Errorf("score block of a hidden contributor: %v", d["score"])
	}
	if got := boardHandles(); got != "bob-farm" {
		t.Errorf("leaderboard after hiding and a run: %s", got)
	}
	// Hiding also works for an account without a profile, and survives a profile created later.
	dave := w.user("dave", 300*day)
	mod(dave, map[string]any{"action": "hide", "reason": "Spam"}).want(200)
	w.call("PUT", "/api/v1/me/contributor/profile", map[string]any{"handle": "dave-node", "is_public": true}, asUser(dave)).want(201)
	w.call("GET", "/api/v1/community/contributors/dave-node", nil).problem(404, "not_found")

	// Unhide.
	mod(alice, map[string]any{"action": "unhide"}).want(200)
	w.call("GET", "/api/v1/community/contributors/alice-ops", nil).want(200)
	w.recompute()
	if got := boardHandles(); got != "alice-ops,bob-farm" {
		t.Errorf("leaderboard after unhiding: %s", got)
	}

	// Out of the rankings, profile stays public.
	mod(bob, map[string]any{"action": "exclude_from_leaderboard"}).problem(400, "validation")
	c = mod(bob, map[string]any{"action": "exclude_from_leaderboard", "reason": "Score manipulation under review"}).want(200).obj()
	if at(t, c, "leaderboard_excluded") != true {
		t.Errorf("after excluding: %v", c)
	}
	if got := boardHandles(); got != "alice-ops" {
		t.Errorf("leaderboard after excluding bob: %s", got)
	}
	w.call("GET", "/api/v1/community/contributors/bob-farm", nil).want(200)
	w.recompute()
	if got := boardHandles(); got != "alice-ops" {
		t.Errorf("leaderboard after excluding bob and a run: %s", got)
	}
	mod(bob, map[string]any{"action": "include"}).want(200)
	w.recompute()
	if got := boardHandles(); got != "alice-ops,bob-farm" {
		t.Errorf("leaderboard after including bob: %s", got)
	}

	// Reset a handle.
	mod(bob, map[string]any{"action": "reset_handle"}).problem(400, "validation")
	c = mod(bob, map[string]any{"action": "reset_handle", "reason": "Offensive handle"}).want(200).obj()
	neutral := str(t, c, "handle")
	if !regexp.MustCompile(`^contributor-[0-9a-f]{12}$`).MatchString(neutral) || !handlePattern.MatchString(neutral) {
		t.Errorf("neutral handle %q", neutral)
	}
	w.call("GET", "/api/v1/community/contributors/bob-farm", nil).problem(404, "not_found")
	w.call("GET", "/api/v1/community/contributors/"+neutral, nil).want(200)
	// Nobody gets the old handle, its former owner included.
	w.call("PUT", "/api/v1/me/contributor/profile", map[string]any{"handle": "bob-farm"}, asUser(bob)).problem(400, "validation") // inside the change interval
	w.clock.Advance(31 * day)
	w.call("PUT", "/api/v1/me/contributor/profile", map[string]any{"handle": "bob-farm"}, asUser(bob)).problem(409, "conflict")
	w.call("PUT", "/api/v1/me/contributor/profile", map[string]any{"handle": "bob-farm"}, asUser(w.user("erin", 50*day))).problem(409, "conflict")
	if a := w.auditsFor("community.moderation.reset_handle"); len(a) != 1 || a[0].Details["old_handle"] != "bob-farm" || a[0].Details["new_handle"] != neutral || a[0].Details["reason"] != "Offensive handle" {
		t.Errorf("audit: %+v", a)
	}
	// No profile, no handle to reset.
	mod(w.user("frank", 50*day), map[string]any{"action": "reset_handle", "reason": "x"}).problem(404, "not_found")

	// Bad requests.
	mod(carol, map[string]any{"action": "ban", "reason": "x"}).problem(400, "validation")
	mod(carol, map[string]any{"action": "hide", "reason": "<script>"}).problem(400, "validation")
	mod(newID(), map[string]any{"action": "hide", "reason": "x"}).problem(404, "not_found")
	for _, action := range []string{"hide", "unhide", "exclude_from_leaderboard", "include", "reset_handle"} {
		for _, a := range w.auditsFor("community.moderation." + action) {
			if a.Actor != admin || a.EntityType != "user" || a.Details["action"] != action {
				t.Errorf("audit entry: %+v", a)
			}
		}
	}
	if n := len(w.auditsFor("community.moderation.hide")); n != 2 {
		t.Errorf("%d hide entries", n)
	}
}

func TestAdminSettingsNeedsStats(t *testing.T) {
	w, admin, alice, bob, _ := adminWorld(t)
	patch := func(body any) response {
		return w.call("PATCH", adminBase+"/settings", body, asUser(admin), withPerms(PermSettings))
	}
	st := w.call("GET", adminBase+"/settings", nil, asUser(admin), withPerms(PermRead)).want(200).obj()
	want := map[string]any{"leaderboard_enabled": true, "public_profiles_enabled": true, "founding_until": nil, "founding_max_number": 100.0,
		"early_adopter_until": nil, "min_node_age_days": 7.0, "min_account_age_days": 14.0, "handle_change_interval_days": 30.0, "recompute_interval_sec": 900.0}
	for k, v := range want {
		if at(t, st, k) != v {
			t.Errorf("default %s = %v, want %v", k, st[k], v)
		}
	}
	if len(st) != len(want) {
		t.Errorf("settings: %v", st)
	}
	for name, body := range map[string]any{
		"unknown key":       map[string]any{"score_bonus": 100},
		"negative age":      map[string]any{"min_node_age_days": -1},
		"age too large":     map[string]any{"min_account_age_days": 366},
		"interval too low":  map[string]any{"recompute_interval_sec": 5},
		"date not RFC 3339": map[string]any{"founding_until": "tomorrow"},
		"wrong type":        map[string]any{"leaderboard_enabled": "yes"},
		"null for a switch": map[string]any{"public_profiles_enabled": nil},
		"zero founders":     map[string]any{"founding_max_number": 0},
		"empty":             map[string]any{},
		"one bad, one good": map[string]any{"min_node_age_days": 3, "handle_change_interval_days": 9999},
	} {
		patch(body).problem(400, "validation")
		if n := one[int](w, `SELECT count(*) FROM system_settings WHERE key LIKE 'community.%'`); n != 0 {
			t.Fatalf("%s: a refused change was stored", name)
		}
	}
	early := w.now().Add(-100 * day).Truncate(time.Second)
	got := patch(map[string]any{"early_adopter_until": early.Format(time.RFC3339), "founding_max_number": nil, "min_account_age_days": 0,
		"recompute_interval_sec": 60, "handle_change_interval_days": 0}).want(200).obj()
	if at(t, got, "founding_max_number") != nil || num(t, got, "min_account_age_days") != 0 || num(t, got, "recompute_interval_sec") != 60 ||
		str(t, got, "early_adopter_until") != early.Format(time.RFC3339) {
		t.Errorf("after the change: %v", got)
	}
	again := w.call("GET", adminBase+"/settings", nil, asUser(admin), withPerms(PermRead)).want(200).obj()
	if fmt.Sprint(again) != fmt.Sprint(got) {
		t.Errorf("stored settings differ from the answer:\n%v\n%v", again, got)
	}
	if a := w.auditsFor("community.settings.update"); len(a) != 1 || len(a[0].Details) != 5 || a[0].Actor != admin {
		t.Errorf("audit: %+v", a)
	}
	// The settings take effect: the catalog states the cutoff, the early
	// distinction is awarded to those whose first node is older, and a young
	// account is ranked once the minimum age is zero.
	young := w.user("young", 2*day)
	w.node(nodeSpec{Owner: young, Country: "KG", City: "Osh", ASN: 8449, Since: 150 * day, UptimeDays: 30})
	w.touch()
	w.recompute()
	cat := w.call("GET", "/api/v1/community/achievements", nil).want(200).list()
	for _, d := range cat {
		if str(t, d, "key") == "early_adopter" && !strings.Contains(str(t, d, "criteria"), early.Format("2 January 2006")) {
			t.Errorf("early adopter criteria: %s", str(t, d, "criteria"))
		}
		if _, has := d.(map[string]any)["holders"]; has {
			t.Error("the public catalog shows the number of holders")
		}
		if at(t, d, "held_by_share") != nil {
			t.Errorf("held_by_share with four contributors: %v", at(t, d, "held_by_share"))
		}
	}
	holders := map[string]float64{}
	for _, d := range w.call("GET", adminBase+"/achievements", nil, asUser(admin), withPerms(PermRead)).want(200).list() {
		holders[str(t, d, "key")] = num(t, d, "holders")
	}
	// alice (400 days) and young (150 days) joined before the cutoff, bob (20 days) after it.
	if holders["early_adopter"] != 2 || holders["founding_contributor"] != 2 || holders["network_pioneer"] != 3 {
		t.Errorf("holders: %v", holders)
	}
	if e := one[bool](w, `SELECT eligible FROM contributor_scores WHERE user_id = $1::uuid`, young); !e {
		t.Error("a young account is not eligible although the minimum age is zero")
	}
	if w.svc.Status().IntervalSec != 60 {
		t.Errorf("interval in the status: %d", w.svc.Status().IntervalSec)
	}

	// Needs.
	needs := func(q string) response {
		return w.call("GET", adminBase+"/needs"+q, nil, asUser(admin), withPerms(PermRead))
	}
	open := one[int](w, `SELECT count(*) FROM coverage_needs WHERE status = 'open'`)
	var page struct {
		Page struct {
			Total *int `json:"total"`
		} `json:"page"`
	}
	r := needs("?status=open&limit=5").want(200)
	if err := json.Unmarshal(r.Body, &page); err != nil || page.Page.Total == nil || *page.Page.Total != open || len(r.list()) != 5 {
		t.Errorf("open needs: total %v, want %d", page.Page.Total, open)
	}
	n0 := r.list()[0]
	if str(t, n0, "scope_key") == "" || str(t, n0, "status") != "open" || str(t, n0, "origin") != "computed" || str(t, n0, "opened_at") == "" || at(t, n0, "closed_by_node_id") != nil {
		t.Errorf("admin need: %v", n0)
	}
	if l := needs("?status=closed").want(200).list(); len(l) != 0 {
		t.Errorf("closed needs: %v", l)
	}
	needs("?status=stale").problem(400, "validation")

	// Stats.
	stats := w.call("GET", adminBase+"/stats", nil, asUser(admin), withPerms(PermRead)).want(200).obj()
	for path, want := range map[string]float64{
		"totals.contributors": 3, "totals.eligible": 3, "totals.profiles": 3, "totals.public_profiles": 2, "totals.listed": 2, "totals.hidden": 0,
		"totals.flagged": 1, "totals.community_nodes": 8, "totals.nodes_counted": 8, "totals.needs_open": float64(open), "totals.pledges_open": 0,
	} {
		if got := num(t, stats, path); got != want {
			t.Errorf("stats %s = %v, want %v", path, got, want)
		}
	}
	if got, want := num(t, stats, "totals.awards_active"), float64(one[int](w, `SELECT count(*) FROM contributor_achievements WHERE revoked_at IS NULL`)); got != want {
		t.Errorf("awards_active = %v, want %v", got, want)
	}
	weeks := at(t, stats, "growth_per_week").([]any)
	if len(weeks) != 26 {
		t.Fatalf("%d weeks of growth", len(weeks))
	}
	// Mondays in UTC, ending with the current week. Of the three first nodes,
	// two were validated inside the 26 weeks (bob 20 days ago, young 150 days
	// ago); of the eight nodes, bob's five were registered inside them.
	newContributors, newNodes := 0.0, 0.0
	for i, wk := range weeks {
		start, err := time.Parse(dayFormat, str(t, wk, "week"))
		if err != nil || start.Weekday() != time.Monday {
			t.Errorf("week %d starts on %v", i, str(t, wk, "week"))
		}
		if i == len(weeks)-1 && (start.After(w.now()) || w.now().Sub(start) >= 7*day) {
			t.Errorf("the last week %v does not contain today", start)
		}
		newContributors += num(t, wk, "contributors")
		newNodes += num(t, wk, "nodes")
	}
	if newContributors != 2 || newNodes != 5 {
		t.Errorf("growth: %v contributors and %v nodes, want 2 and 5", newContributors, newNodes)
	}
	inBuckets := 0.0
	buckets := at(t, stats, "score_distribution").([]any)
	for _, b := range buckets {
		inBuckets += num(t, b, "count")
	}
	if len(buckets) != 10 || inBuckets != 3 {
		t.Errorf("score distribution: %v", buckets)
	}
	if num(t, stats, "recompute.runs_completed") != 2 || at(t, stats, "recompute.running") != false || str(t, stats, "recompute.last_run_id") == "" {
		t.Errorf("recompute status: %v", stats["recompute"])
	}
	_, _ = alice, bob

	// Recompute by hand.
	run := w.call("POST", adminBase+"/recompute", nil, asUser(admin), withPerms(PermWrite)).want(200).obj()
	if str(t, run, "run_id") != w.svc.Status().LastRunID || str(t, run, "status.last_run_id") != str(t, run, "run_id") || num(t, run, "status.runs_completed") != 3 {
		t.Errorf("recompute answer: %v", run)
	}
	if n := one[int](w, `SELECT count(*) FROM community_runs WHERE id = $1::uuid AND status = 'success' AND trigger = 'manual'`, str(t, run, "run_id")); n != 1 {
		t.Errorf("the run is not on record")
	}

	// The run id of the answer leads to the run, and the list has it first.
	gotRun := w.call("GET", adminBase+"/runs/"+str(t, run, "run_id"), nil, asUser(admin), withPerms(PermRead)).want(200).obj()
	if str(t, gotRun, "status") != "success" || str(t, gotRun, "trigger") != "manual" || gotRun["stats"] == nil || str(t, gotRun, "finished_at") == "" {
		t.Errorf("run: %v", gotRun)
	}
	runs := w.call("GET", adminBase+"/runs?limit=2", nil, asUser(admin), withPerms(PermRead)).want(200)
	if list := runs.list(); len(list) != 2 || str(t, list[0].(map[string]any), "id") != str(t, run, "run_id") {
		t.Errorf("runs: %v", list)
	}
	w.call("GET", adminBase+"/runs/"+uuid.NewString(), nil, asUser(admin), withPerms(PermRead)).problem(404, "not_found")
	w.call("GET", adminBase+"/runs/x", nil, asUser(admin), withPerms(PermRead)).problem(404, "not_found")
	w.call("GET", adminBase+"/runs?limit=0", nil, asUser(admin), withPerms(PermRead)).problem(400, "validation")
	w.call("GET", adminBase+"/runs", nil, asUser(admin)).problem(403, "forbidden")
}

func TestHeldByShareNeedsTwentyContributors(t *testing.T) {
	w := newWorld(t)
	add := func(i int) {
		u := w.user(fmt.Sprintf("op%02d", i), 300*day)
		role := "probe"
		if i < 5 {
			role = "anchor"
		}
		w.node(nodeSpec{Owner: u, Role: role, Country: "DE", City: fmt.Sprintf("city-%02d", i), ASN: int64(64500 + i), Since: 100 * day, UptimeDays: 30})
	}
	for i := 0; i < 19; i++ {
		add(i)
	}
	w.recompute()
	share := func() map[string]any {
		out := map[string]any{}
		for _, d := range w.call("GET", "/api/v1/community/achievements", nil).want(200).list() {
			out[str(t, d, "key")] = at(t, d, "held_by_share")
		}
		return out
	}
	for k, v := range share() {
		if v != nil {
			t.Errorf("%s: held_by_share = %v with 19 eligible contributors", k, v)
		}
	}
	add(19)
	w.recompute()
	got := share()
	if got["anchor_host"] != 0.25 || got["trusted_source"] != 1.0 || got["gap_closer"] != 0.0 || got["founding_contributor"] != 1.0 {
		t.Errorf("shares with 20 eligible contributors: %v", got)
	}
}
