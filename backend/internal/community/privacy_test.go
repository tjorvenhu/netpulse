package community

// The privacy test. It builds a world of operators and nodes whose private
// facts are all distinctive strings, calls every public route and fails when
// any of those facts shows up in a response body.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// Members that must never be part of a public response of this package.
var forbiddenKeys = map[string]bool{
	"email": true, "user_id": true, "owner_user_id": true, "node_id": true, "node_ids": true, "ip": true, "ipv4": true,
	"prefix": true, "prefix_v4": true, "prefix_v6": true, "city": true, "latitude": true, "longitude": true,
	"region_code": true, "public_id": true, "closed_by_node_id": true, "cleared_by_node_id": true, "fulfilled_node_id": true,
	"node_name": true, "nodes_list": true, "awarded_by": true, "revoked_by": true, "note": true, "password_hash": true,
}

// jsonMembers collects the JSON member names a type can produce.
func jsonMembers(t reflect.Type, seen map[reflect.Type]bool, out map[string]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] || t == timeType {
		return
	}
	seen[t] = true
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "-" {
			continue
		}
		if name == "" && !f.Anonymous {
			name = f.Name
		}
		if name != "" {
			out[name] = true
		}
		jsonMembers(f.Type, seen, out)
	}
}

// Runs without a database: the types of the public responses have no member
// for anything that identifies a person, a node or a place below a country.
func TestPublicResponseTypesHaveNoPrivateMembers(t *testing.T) {
	members := map[string]bool{}
	for _, v := range []any{overviewJSON{}, leaderboardJSON{}, publicContributorJSON{}, []achievementDefJSON{}, coverageMapJSON{}, []needJSON{}, eventJSON{}, recentAwardJSON{}} {
		jsonMembers(reflect.TypeOf(v), map[reflect.Type]bool{}, members)
	}
	if len(members) < 60 {
		t.Fatalf("only %d members found, the walk is broken", len(members))
	}
	for m := range members {
		if forbiddenKeys[m] || strings.Contains(m, "email") || strings.HasSuffix(m, "_id") && m != "need_id" {
			t.Errorf("public response types have a member %q", m)
		}
	}
	// The same members with their only allowed exceptions spelled out: a need
	// and an event have an id of their own, a need has the centre of its
	// country or region.
	for _, m := range []string{"id", "lat", "lon", "handle", "country", "asn"} {
		if !members[m] {
			t.Errorf("expected member %q is missing: the list of types is out of date", m)
		}
	}
}

type privNode struct {
	id, name, display, ipv4, ipv6, city, region, asName, country string
	asn                                                          int64
	lat, lon                                                     float64
	hidden                                                       bool
}

type privOp struct {
	i                        int
	id, kind, handle         string
	spec                     profileSpec
	nodes                    []privNode
	showCountries, showASNs  bool
	visibleNew, hiddenNew    string // countries of the nodes added in the second phase
	display, bio, site, mail string
}

var (
	uuidPattern       = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	dottedQuadPattern = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)
	cidrPattern       = regexp.MustCompile(`[0-9a-f:.]\/\d{1,3}\b`)
)

func TestPublicResponsesLeakNothing(t *testing.T) {
	w := newWorld(t)
	now := w.now()
	_ = now

	// Reference data: access networks, so that network needs exist.
	w.exec(`INSERT INTO autonomous_systems (asn, name, country, network_type, prefixes_v4, prefixes_v6) VALUES
		(7922, 'Bigcable US', 'US', 'RES', 900, 100), (21928, 'Cellco US', 'US', 'MOB', 500, 50), (3320, 'Telekom DE', 'DE', 'RES', 700, 90)`)

	// Forty countries for the nodes of the second phase.
	var fresh []string
	for _, c := range countryTable {
		if c.Code != "US" && c.Code != "DE" && len(fresh) < 40 {
			fresh = append(fresh, c.Code)
		}
	}

	ops := make([]*privOp, 20)
	for i := range ops {
		o := &privOp{i: i, mail: fmt.Sprintf("op%02d@secret-mail.example", i)}
		o.id = newID()
		w.exec(`INSERT INTO users (id, email, display_name, created_at) VALUES ($1::uuid, $2, $3, $4)`, o.id, o.mail, fmt.Sprintf("Realname Person%02d", i), w.now().Add(-400*day))
		w.emails[o.id] = o.mail
		switch {
		case i < 8:
			o.kind, o.handle = "public", fmt.Sprintf("pubhandle-%02d", i)
			o.display, o.bio, o.site = fmt.Sprintf("Pubdisplay%02d", i), fmt.Sprintf("pubbio%02d", i), fmt.Sprintf("https://pub-site-%02d.example", i)
			o.spec = profileSpec{Handle: o.handle, DisplayName: o.display, Bio: o.bio, Website: o.site, Public: true,
				Leaderboard: i%4 != 2, ShowCountries: i%4 == 0 || i%4 == 1, ShowNetworks: i%4 == 0 || i%4 == 2, ShowSince: i%2 == 0}
		case i < 14:
			o.kind, o.handle = "private", fmt.Sprintf("privhandle-%02d", i)
			o.display, o.bio, o.site = fmt.Sprintf("Privdisplay%02d", i), fmt.Sprintf("privbio%02d", i), fmt.Sprintf("https://priv-site-%02d.example", i)
			o.spec = profileSpec{Handle: o.handle, DisplayName: o.display, Bio: o.bio, Website: o.site, ShowCountries: true, ShowNetworks: true, ShowSince: true}
		case i < 17:
			o.kind, o.handle = "hidden", fmt.Sprintf("hidhandle-%02d", i)
			o.display, o.bio, o.site = fmt.Sprintf("Hiddisplay%02d", i), fmt.Sprintf("hidbio%02d", i), fmt.Sprintf("https://hid-site-%02d.example", i)
			o.spec = profileSpec{Handle: o.handle, DisplayName: o.display, Bio: o.bio, Website: o.site, Public: true, Leaderboard: true,
				ShowCountries: true, ShowNetworks: true, ShowSince: true, Hid: true}
		default:
			o.kind = "none"
		}
		if o.kind != "none" {
			w.profile(o.id, o.spec)
		}
		o.showCountries = o.kind == "public" && o.spec.ShowCountries
		o.showASNs = o.kind == "public" && o.spec.ShowNetworks
		o.visibleNew, o.hiddenNew = fresh[2*i], fresh[2*i+1]
		ops[i] = o
	}
	addNode := func(o *privOp, j int) {
		n := privNode{
			name:    fmt.Sprintf("ZQX-%02d-%d-NODE", o.i, j),
			display: fmt.Sprintf("garagebox-%02d-%d", o.i, j),
			ipv4:    fmt.Sprintf("203.%d.%d.10", o.i, j),
			city:    fmt.Sprintf("Zyxcity%02d%d", o.i, j),
			region:  fmt.Sprintf("Zyxregion%02d%d", o.i, j),
			lat:     40 + float64(o.i) + 0.13579 + float64(j)*0.01,
			lon:     100 + float64(o.i) + 0.24683 + float64(j)*0.01,
			hidden:  j == 3,
		}
		if o.showASNs {
			n.asn, n.asName = int64(64600+o.i*10+j), fmt.Sprintf("Opennet-%02d-%d", o.i, j)
		} else {
			n.asn, n.asName = int64(4200000000+o.i*10+j), fmt.Sprintf("Shynet-%02d-%d", o.i, j)
		}
		spec := nodeSpec{Owner: o.id, Name: n.name, DisplayName: n.display, City: n.city, RegionName: n.region, Lat: &n.lat, Lon: &n.lon,
			NetworkType: []string{"RES", "DC", "MOB", "RES"}[j], ASN: n.asn, ASName: n.asName, IPv4: n.ipv4, Hidden: n.hidden, UptimeDays: 90}
		switch j {
		case 0:
			n.country, spec.Region, spec.Since = "US", "CA", 300*day
		case 1:
			n.country, spec.Region, spec.Since = "DE", fmt.Sprintf("R%02d", o.i), 300*day
		case 2:
			n.country = o.visibleNew
		case 3:
			n.country = o.hiddenNew
			n.ipv6 = fmt.Sprintf("2001:db8:%x:%x::1", o.i+1, j)
			spec.IPv6, spec.HasIPv6 = n.ipv6, true
		}
		spec.Country = n.country
		n.id = w.node(spec)
		o.nodes = append(o.nodes, n)
	}
	// Phase 1: two nodes per operator, and five platform nodes.
	for _, o := range ops {
		addNode(o, 0)
		addNode(o, 1)
	}
	var platform []string
	for k := 0; k < 5; k++ {
		lat, lon := 30.97531+float64(k), 90.86421+float64(k)
		platform = append(platform, w.node(nodeSpec{Name: fmt.Sprintf("PLT-%d-NODE", k), DisplayName: fmt.Sprintf("platbox-%d", k), Country: "US", Region: "CA",
			City: fmt.Sprintf("Platcity%d", k), RegionName: fmt.Sprintf("Platregion%d", k), Lat: &lat, Lon: &lon, ASN: int64(4200900000 + k),
			ASName: fmt.Sprintf("Platnet-%d", k), IPv4: fmt.Sprintf("198.51.%d.20", k), Since: 500 * day, UptimeDays: 90}))
	}
	w.recompute()

	// Pledges are private. One will be fulfilled, one will expire, one stays open.
	needOf := func(key string) string {
		return one[string](w, `SELECT id::text FROM coverage_needs WHERE scope_key = $1`, key)
	}
	pledge := func(o *privOp, key string) {
		w.call("POST", "/api/v1/me/contributor/pledges", map[string]string{"need_id": needOf(key)}, asUser(o.id)).want(201)
	}
	pledge(ops[9], "country:"+ops[9].visibleNew)
	pledge(ops[0], "country:"+ops[9].visibleNew)
	pledge(ops[15], "country:"+ops[3].hiddenNew)
	stayOpen := ""
	for _, c := range countryTable {
		used := c.Code == "US" || c.Code == "DE"
		for _, f := range fresh {
			used = used || f == c.Code
		}
		if !used {
			stayOpen = "country:" + c.Code
			break
		}
	}
	pledge(ops[18], stayOpen)
	pledge(ops[1], stayOpen)

	// Phase 2: one visible and one hidden node per operator, each the first in its country.
	w.clock.Advance(time.Hour)
	for _, o := range ops {
		addNode(o, 2)
		addNode(o, 3)
	}
	w.touch()
	w.recompute()
	// Phase 3: the hysteresis has passed, needs close, distinctions follow.
	w.clock.Advance(25 * time.Hour)
	w.touch()
	w.recompute()

	if n := one[int](w, `SELECT count(*) FROM nodes WHERE owner_user_id IS NOT NULL`); n != 80 {
		t.Fatalf("%d community nodes in the world, want 80", n)
	}
	if n := one[int](w, `SELECT count(*) FROM community_events WHERE kind = 'need_closed'`); n < 40 {
		t.Fatalf("only %d need_closed events: the world does not exercise the feed", n)
	}
	if n := one[int](w, `SELECT count(*) FROM community_events WHERE kind = 'country_first'`); n < 40 {
		t.Fatalf("only %d country_first events", n)
	}
	if n := one[int](w, `SELECT count(*) FROM contributor_achievements WHERE achievement_key = 'gap_closer'`); n < 20 {
		t.Fatalf("only %d gap closers", n)
	}
	if got := one[string](w, `SELECT string_agg(status, ',' ORDER BY status) FROM coverage_pledges`); got != "expired,expired,fulfilled,open,open" {
		t.Fatalf("pledges: %s", got)
	}

	// --- What may never appear -------------------------------------------------
	type secret struct{ value, what string }
	var secrets []secret
	add := func(what string, values ...string) {
		for _, v := range values {
			if v != "" {
				secrets = append(secrets, secret{v, what})
			}
		}
	}
	add("email address", "@", "secret-mail", "operators.example")
	add("account name", "Realname", "Person")
	add("node name", "ZQX-", "PLT-", "garagebox", "platbox", "XX-TST")
	add("node address", "2001:db8", "203.0.", "198.51.")
	add("city", "Zyxcity", "Platcity")
	add("region of a node", "Zyxregion", "Platregion")
	add("network of somebody who does not show networks", "Shynet", "Platnet", "42000", "42009")
	add("private or hidden profile", "privhandle", "Privdisplay", "privbio", "priv-site", "hidhandle", "Hiddisplay", "hidbio", "hid-site")
	add("public id of a node", "pub-0")
	coords := func(v float64) []string {
		full := strconv.FormatFloat(v, 'f', 5, 64)
		return []string{full, strconv.FormatFloat(v, 'f', 4, 64), strconv.FormatFloat(v, 'f', 3, 64), full[:len(full)-1], full[:len(full)-2]}
	}
	for _, o := range ops {
		add("user id", o.id)
		for _, n := range o.nodes {
			add("node id", n.id)
			add("node address", n.ipv4, n.ipv6)
			add("coordinate of a node", coords(n.lat)...)
			add("coordinate of a node", coords(n.lon)...)
		}
	}
	for k, id := range platform {
		add("node id", id)
		add("coordinate of a node", coords(30.97531+float64(k))...)
		add("coordinate of a node", coords(90.86421+float64(k))...)
	}
	// UUIDs that may appear: needs and events have ids of their own.
	allowedIDs := map[string]bool{}
	rows, err := w.pool.Query(t.Context(), `SELECT id::text FROM coverage_needs UNION ALL SELECT id::text FROM community_events`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		allowedIDs[id] = true
	}
	rows.Close()
	// Coordinates that may appear: the centre of a country or of a region in the table.
	centroids := map[string]bool{}
	for _, c := range countryTable {
		centroids[fmt.Sprint(c.Lat, ",", c.Lon)] = true
	}
	for _, s := range subdivisionTable {
		centroids[fmt.Sprint(s.Lat, ",", s.Lon)] = true
	}

	leaks := 0
	var walk func(path string, v any, visit func(path, key string, m map[string]any))
	walk = func(path string, v any, visit func(path, key string, m map[string]any)) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				visit(path, k, x)
				walk(path+"."+k, c, visit)
			}
		case []any:
			for _, c := range x {
				walk(path, c, visit)
			}
		}
	}
	// find returns what a body gives away.
	find := func(body []byte) []string {
		var found []string
		report := func(format string, args ...any) { found = append(found, fmt.Sprintf(format, args...)) }
		// The ids of needs and events are random: one of them can contain a
		// number from the list above. They are checked below, not here.
		masked := uuidPattern.ReplaceAllFunc(body, func(id []byte) []byte {
			if allowedIDs[strings.ToLower(string(id))] {
				return []byte("allowed-id")
			}
			return id
		})
		for _, s := range secrets {
			if bytes.Contains(masked, []byte(s.value)) {
				report("contains %s %q", s.what, s.value)
			}
		}
		for _, id := range uuidPattern.FindAll(body, -1) {
			if !allowedIDs[strings.ToLower(string(id))] {
				report("contains the id %s, which is neither a need nor an event", id)
			}
		}
		if m := dottedQuadPattern.Find(body); m != nil {
			report("contains something that looks like an IPv4 address: %s", m)
		}
		if m := cidrPattern.Find(body); m != nil {
			report("contains something that looks like a prefix: %s", m)
		}
		var doc any
		if err := json.Unmarshal(body, &doc); err != nil {
			report("is not JSON: %v", err)
			return found
		}
		walk("", doc, func(path, key string, m map[string]any) {
			if forbiddenKeys[key] {
				report("has a member %s.%s", path, key)
			}
			if key == "lat" && m["lat"] != nil {
				if !centroids[fmt.Sprint(m["lat"], ",", m["lon"])] {
					report("has a coordinate %v,%v at %s that is not the centre of a country or region", m["lat"], m["lon"], path)
				}
			}
		})
		return found
	}
	scan := func(what string, body []byte) {
		t.Helper()
		for _, f := range find(body) {
			leaks++
			if leaks <= 40 {
				t.Errorf("%s: %s", what, f)
			}
		}
	}

	// The scanner must be able to see. Each of these bodies holds private
	// facts for a legitimate reader, and each fact class must be found.
	admin := w.user("scanner-admin", 900*day)
	for what, c := range map[string]struct {
		body []byte
		want []string
	}{
		"the dashboard of an operator": {w.call("GET", "/api/v1/me/contributor", nil, asUser(ops[9].id)).want(200).Body,
			[]string{"node name", "city", "the id", "private or hidden profile", "network of somebody", "has a member"}},
		"the export of an operator": {w.call("GET", "/api/v1/me/contributor/export", nil, asUser(ops[0].id)).want(200).Body,
			[]string{"node address", "coordinate of a node", "IPv4 address", "user id", "node id", "has a member"}},
		"the admin list": {w.call("GET", adminBase+"/contributors?limit=200", nil, asUser(admin), withPerms(PermRead)).want(200).Body,
			[]string{"email address", "user id", "private or hidden profile", "has a member"}},
		"a made-up need with a node position": {[]byte(fmt.Sprintf(`{"data":{"lat":%v,"lon":%v}}`, ops[2].nodes[0].lat, ops[2].nodes[0].lon)),
			[]string{"coordinate of a node", "not the centre"}},
		"a made-up prefix": {[]byte(`{"data":{"text":"2001:db8:5::/48 and 10.1.2.0/24"}}`), []string{"looks like a prefix", "IPv4 address", "node address"}},
	} {
		found := strings.Join(find(c.body), "\n")
		for _, class := range c.want {
			if !strings.Contains(found, class) {
				t.Fatalf("the scanner does not find %q in %s; it found:\n%s", class, what, found)
			}
		}
	}
	w.exec(`DELETE FROM users WHERE id = $1::uuid`, admin)

	// --- Every public route ----------------------------------------------------
	get := func(path string, opts ...reqOpt) response {
		t.Helper()
		r := w.call("GET", path, nil, opts...)
		scan("GET "+path, r.Body)
		return r
	}
	const base = "/api/v1/community"
	anonymous := []reqOpt{}
	signedIn := []reqOpt{asUser(ops[18].id)} // an operator without a profile, with an open pledge
	needIDs := func() []string {
		var ids []string
		rows, err := w.pool.Query(t.Context(), `SELECT id::text FROM coverage_needs ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			ids = append(ids, id)
		}
		return ids
	}()
	requests := 0
	for _, who := range [][]reqOpt{anonymous, signedIn} {
		get(base, who...).want(200)
		get(base+"/achievements", who...).want(200)
		get(base+"/coverage-map", who...).want(200)
		for _, board := range []string{"", "overall", "reliability", "coverage", "newcomers"} {
			for _, period := range []string{"", "all", "30d"} {
				get(base+"/leaderboard?board="+board+"&period="+period+"&limit=200", who...).want(200)
				requests++
			}
		}
		for _, o := range ops {
			if o.handle != "" {
				get(base+"/contributors/"+o.handle, who...)
				get(base+"/contributors/"+strings.ToUpper(o.handle), who...)
			}
		}
		for _, h := range []string{"no-such-handle", "x", "%27", o0(ops).id, "admin"} {
			get(base+"/contributors/"+h, who...)
		}
		// All needs, page by page, and with every filter.
		cursor := ""
		for page := 0; page < 50; page++ {
			r := get(base+"/needs?limit=50"+cursor, who...).want(200)
			var env struct {
				Page struct {
					NextCursor *string `json:"next_cursor"`
				} `json:"page"`
			}
			_ = json.Unmarshal(r.Body, &env)
			if env.Page.NextCursor == nil {
				break
			}
			cursor = "&cursor=" + *env.Page.NextCursor
		}
		for _, q := range []string{"?scope_type=country", "?scope_type=region", "?scope_type=asn", "?scope_type=access_type", "?scope_type=ipv6",
			"?level=low", "?level=medium", "?level=high", "?level=critical", "?country=US", "?country=de", "?country=" + ops[3].hiddenNew,
			"?country=" + ops[9].visibleNew + "&scope_type=access_type", "?country=ZZ", "?level=urgent", "?scope_type=city", "?limit=9999", "?cursor=-1"} {
			get(base+"/needs"+q, who...)
		}
		for _, id := range needIDs {
			get(base+"/needs/"+id, who...)
			requests++
		}
		for _, n := range ops[0].nodes {
			get(base+"/needs/"+n.id, who...) // a node id is not a need
		}
		for _, q := range []string{"/leaderboard?board=x", "/leaderboard?limit=abc", "/needs/not-an-id"} {
			get(base+q, who...)
		}
	}
	if leaks > 0 {
		t.Fatalf("%d leaks in public responses", leaks)
	}
	if requests < 500 {
		t.Fatalf("only %d requests were scanned", requests)
	}

	// --- The scan saw real content ----------------------------------------------
	overview := w.call("GET", base, nil).want(200).obj()
	kinds, named, anonymousEvents := map[string]int{}, 0, 0
	for _, e := range at(t, overview, "feed").([]any) {
		kinds[str(t, e, "kind")]++
		if at(t, e, "handle") != nil {
			named++
			if !strings.HasPrefix(str(t, e, "handle"), "pubhandle-") {
				t.Errorf("feed names %v", at(t, e, "handle"))
			}
		} else {
			anonymousEvents++
		}
		if _, has := at(t, e, "params").(map[string]any)["need_id"]; has {
			t.Errorf("feed event carries a need id: %v", e)
		}
	}
	// Every unnamed event of this world is about a country with one node, a
	// group below the minimum (package privacy): none of them is shown.
	if len(at(t, overview, "feed").([]any)) == 0 || named == 0 || anonymousEvents != 0 {
		t.Errorf("feed: %v, %d named, %d anonymous", kinds, named, anonymousEvents)
	}
	if recent := at(t, overview, "recent_achievements").([]any); len(recent) != recentAwards {
		t.Errorf("%d recent achievements", len(recent))
	}
	if num(t, overview, "totals.contributors") != 20 || num(t, overview, "totals.public_profiles") != 8 || num(t, overview, "totals.community_nodes_online") != 80 ||
		num(t, overview, "totals.countries") != 42 || at(t, overview, "totals.measurements_30d") != nil {
		t.Errorf("overview totals: %v", overview["totals"])
	}

	// The whole feed, not just its newest page: every event is filtered the
	// same way whatever its age.
	gate, err := w.svc.gate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	events, err := w.svc.feed(t.Context(), defaultSettings(), 1000, gate)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(utc(events))
	scan("the complete feed", raw)
	for _, e := range events {
		if cc, _ := e.Params["country"].(string); e.Handle == nil && cc != "" && !gate.Allows(privacy.Country(cc)) {
			t.Errorf("the feed tells without a name about %s, a group below the minimum: %+v", cc, e)
		}
	}
	byHandle := map[string]map[string]bool{}
	for _, e := range events {
		if e.Handle == nil {
			continue
		}
		if byHandle[*e.Handle] == nil {
			byHandle[*e.Handle] = map[string]bool{}
		}
		byHandle[*e.Handle][e.Kind+":"+fmt.Sprint(e.Params["country"])] = true
	}
	for _, o := range ops {
		got := byHandle[o.handle]
		switch {
		case o.kind != "public":
			if o.handle != "" && got != nil {
				t.Errorf("the feed names %s (%s)", o.handle, o.kind)
			}
		case o.showCountries:
			// The first node in the visible country is news with a name, the one in the hidden node's country is not.
			if !got["country_first:"+o.visibleNew] || got["country_first:"+o.hiddenNew] || got["need_closed:"+o.hiddenNew] {
				t.Errorf("feed of %s: %v (visible %s, hidden %s)", o.handle, got, o.visibleNew, o.hiddenNew)
			}
		default:
			for k := range got {
				if !strings.HasPrefix(k, "achievement:") || !strings.HasSuffix(k, ":<nil>") {
					t.Errorf("feed names %s, who does not show countries, with %s", o.handle, k)
				}
			}
		}
	}

	// Profiles.
	unknown := w.call("GET", base+"/contributors/no-such-handle", nil).problem(404, "not_found")
	for _, o := range ops {
		if o.handle == "" {
			continue
		}
		r := w.call("GET", base+"/contributors/"+o.handle, nil)
		if o.kind != "public" {
			r.problem(404, "not_found")
			if !bytes.Equal(r.Body, unknown.Body) || r.Header.Get("Cache-Control") != unknown.Header.Get("Cache-Control") {
				t.Errorf("%s profile %s answers differently from an unknown handle", o.kind, o.handle)
			}
			continue
		}
		p := r.want(200).obj()
		if num(t, p, "nodes") != 4 || num(t, p, "countries_count") != 4 || num(t, p, "networks_count") != 4 || at(t, p, "ipv6") != true {
			t.Errorf("%s: counts %v %v %v", o.handle, p["nodes"], p["countries_count"], p["networks_count"])
		}
		if o.showCountries {
			var got []string
			for _, c := range at(t, p, "countries").([]any) {
				got = append(got, c.(string))
			}
			want := []string{"DE", "US", o.visibleNew}
			sort.Strings(want)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("%s: countries %v, want %v (the hidden node is in %s)", o.handle, got, want, o.hiddenNew)
			}
		} else if at(t, p, "countries") != nil {
			t.Errorf("%s does not show countries, the profile lists %v", o.handle, p["countries"])
		}
		if o.showASNs {
			nets := at(t, p, "networks").([]any)
			if len(nets) != 3 || str(t, nets[0], "name") != o.nodes[0].asName {
				t.Errorf("%s: networks %v", o.handle, nets)
			}
			for _, n := range nets {
				if str(t, n, "name") == o.nodes[3].asName {
					t.Errorf("%s: the network of the hidden node is listed", o.handle)
				}
			}
		} else if at(t, p, "networks") != nil {
			t.Errorf("%s does not show networks, the profile lists %v", o.handle, p["networks"])
		}
		if (at(t, p, "contributing_since") != nil) != o.spec.ShowSince {
			t.Errorf("%s: contributing_since %v with show_since %v", o.handle, p["contributing_since"], o.spec.ShowSince)
		}
		if (at(t, p, "score") != nil) != o.spec.Leaderboard || (at(t, p, "rank_overall") != nil) != o.spec.Leaderboard {
			t.Errorf("%s: score %v, rank %v, on the leaderboard %v", o.handle, p["score"], p["rank_overall"], o.spec.Leaderboard)
		}
		for _, a := range at(t, p, "achievements").([]any) {
			ctx := at(t, a, "context").(map[string]any)
			if _, has := ctx["country"]; has && !o.showCountries {
				t.Errorf("%s: distinction %v names a country", o.handle, a)
			}
			if c, has := ctx["country"]; has && c == o.hiddenNew {
				t.Errorf("%s: distinction %v names the country of the hidden node", o.handle, a)
			}
			if _, has := ctx["asn"]; has && !o.showASNs {
				t.Errorf("%s: distinction %v names a network", o.handle, a)
			}
		}
		if len(at(t, p, "achievements").([]any)) < 4 {
			t.Errorf("%s: %d distinctions", o.handle, len(at(t, p, "achievements").([]any)))
		}
	}
	// Another profile's network names appear only on that profile.
	for _, o := range ops {
		if !o.showASNs {
			continue
		}
		for _, path := range []string{base, base + "/leaderboard", base + "/coverage-map", base + "/needs?limit=200", base + "/contributors/" + ops[1].handle} {
			if body := w.call("GET", path, nil).Body; bytes.Contains(body, []byte("Opennet-")) {
				t.Errorf("GET %s names a network of %s", path, o.handle)
			}
		}
		break
	}

	// Leaderboard: exactly the public profiles that opted in.
	var listed []string
	for _, e := range at(t, w.call("GET", base+"/leaderboard?limit=200", nil).want(200).obj(), "entries").([]any) {
		listed = append(listed, str(t, e, "handle"))
	}
	sort.Strings(listed)
	if got := strings.Join(listed, ","); got != "pubhandle-00,pubhandle-01,pubhandle-03,pubhandle-04,pubhandle-05,pubhandle-07" {
		t.Errorf("leaderboard: %s", got)
	}

	// Coverage map: hidden nodes count, but only as a number per country.
	cm := w.call("GET", base+"/coverage-map", nil).want(200).obj()
	byCode := map[string]any{}
	for _, c := range at(t, cm, "countries").([]any) {
		byCode[str(t, c, "code")] = c
	}
	// A country with the one node of one operator is a group below the
	// minimum: the map says so instead of counting it.
	small := byCode[ops[5].hiddenNew]
	if num(t, byCode["US"], "nodes_online") != 25 || num(t, byCode["DE"], "nodes_online") != 20 || at(t, small, "suppressed") != true ||
		num(t, small, "nodes_online") != 0 || num(t, small, "ipv6_nodes") != 0 || num(t, cm, "summary.countries_with_nodes") != 42 {
		t.Errorf("coverage map counts: US %v, DE %v, %s %v", byCode["US"], byCode["DE"], ops[5].hiddenNew, byCode[ops[5].hiddenNew])
	}
	scopes := map[string]int{}
	for _, n := range at(t, cm, "needs").([]any) {
		scopes[str(t, n, "scope_type")]++
	}
	if scopes["country"] == 0 || scopes["region"] != 3 || scopes["asn"] == 0 || scopes["access_type"] == 0 || scopes["ipv6"] == 0 {
		t.Errorf("need scopes on the map: %v", scopes)
	}
	// Pledges are a number, and "pledged by me" only exists for the caller.
	open := w.call("GET", base+"/needs/"+needOf(stayOpen), nil).want(200).obj()
	if num(t, open, "pledges") != 2 {
		t.Errorf("pledges on the open need: %v", open["pledges"])
	}
	if _, has := open["pledged_by_me"]; has {
		t.Errorf("an anonymous caller gets pledged_by_me")
	}
	mine := false
	for _, n := range at(t, w.call("GET", base+"/coverage-map", nil, asUser(ops[18].id)).want(200).obj(), "needs").([]any) {
		if str(t, n, "id") == needOf(stayOpen) {
			mine = at(t, n, "pledged_by_me") == true
		}
	}
	if !mine {
		t.Errorf("the signed-in pledger does not see the pledge on the map")
	}
	// A closed need is gone from public view.
	closed := one[string](w, `SELECT id::text FROM coverage_needs WHERE status = 'closed' LIMIT 1`)
	if r := w.call("GET", base+"/needs/"+closed, nil).problem(404, "not_found"); !bytes.Equal(r.Body, unknown.Body) {
		t.Errorf("a closed need answers differently from an unknown one")
	}

	// Timing: the three kinds of "no profile here" take the same path. This
	// is a coarse check that none of them is an order of magnitude apart.
	median := func(handle string) time.Duration {
		d := make([]time.Duration, 41)
		for i := range d {
			start := time.Now()
			w.call("GET", base+"/contributors/"+handle, nil)
			d[i] = time.Since(start)
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[len(d)/2]
	}
	tu, tp, th := median("no-such-handle"), median(ops[9].handle), median(ops[15].handle)
	t.Logf("median time for 404: unknown %v, private %v, hidden %v", tu, tp, th)
	lo, hi := min(tu, tp, th), max(tu, tp, th)
	if hi > 10*lo+5*time.Millisecond {
		t.Errorf("404 timings differ too much: unknown %v, private %v, hidden %v", tu, tp, th)
	}
}

func o0(ops []*privOp) *privOp { return ops[0] }
