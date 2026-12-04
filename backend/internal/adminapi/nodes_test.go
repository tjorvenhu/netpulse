package adminapi

import (
	"encoding/csv"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

func (e *env) listNodes(query string) ([]contract.AdminNode, response) {
	e.t.Helper()
	res := e.get("/nodes?" + query)
	var nodes []contract.AdminNode
	res.data(e.t, &nodes)
	return nodes, res
}

func nodeNames(nodes []contract.AdminNode) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.Name
	}
	return out
}

func TestNodeListFilters(t *testing.T) {
	e := newEnv(t, withWorld())
	w := e.world
	count := func(pred func(n testworld.Node) bool) int {
		c := 0
		for _, n := range w.Nodes {
			if pred(n) {
				c++
			}
		}
		return c
	}
	first := w.Nodes[0]
	cases := []struct {
		query string
		want  int
	}{
		{"", 24},
		{"status=online", count(func(n testworld.Node) bool { return n.Status == "online" })},
		{"status=offline,quarantined", 2},
		{"status=offline&status=pending", 2},
		{"health=ok", 21},
		{"health=unknown", 3},
		{"country=de", count(func(n testworld.Node) bool { return n.Country == "DE" })},
		{"country=JP,BR", 4},
		{"asn=3320", count(func(n testworld.Node) bool { return n.ASN == 3320 })},
		{"asn=AS3320,6805", count(func(n testworld.Node) bool { return n.ASN == 3320 || n.ASN == 6805 })},
		{"network_type=MOB", count(func(n testworld.Node) bool { return n.NetworkType == "MOB" })},
		{"ownership=platform", 2},
		{"role=anchor", 2},
		{"trust_level=quarantined,pending", 2},
		{"tag=v4only", count(func(n testworld.Node) bool { return !n.HasIPv6 })},
		{"tag=v4only,ipv6", 24},
		{"version=1.3.0", 6},
		{"group=" + w.GroupStatic.String(), 2},
		{"ipv6=true", count(func(n testworld.Node) bool { return n.HasIPv6 })},
		{"ipv6=false", count(func(n testworld.Node) bool { return !n.HasIPv6 })},
		{"q=Telekom", count(func(n testworld.Node) bool { return n.ASN == 3320 })},
		{"q=" + url.QueryEscape("Sao Paulo"), 1},
		{"q=" + first.Name, 1},
		{"q=" + url.QueryEscape(first.DisplayName), 1},
		{"q=" + first.PublicID, 1},
		{"q=" + first.ID.String(), 1},
		{"q=" + first.IPv4, 1},
		{"q=" + url.QueryEscape("100%"), 0},
		{"country=DE&network_type=RES&ipv6=true", count(func(n testworld.Node) bool { return n.Country == "DE" && n.NetworkType == "RES" && n.HasIPv6 })},
		{"country=FR&status=offline", 0},
	}
	for _, tc := range cases {
		nodes, res := e.listNodes(tc.query + "&limit=200")
		if len(nodes) != tc.want {
			t.Errorf("%q: %d nodes, want %d", tc.query, len(nodes), tc.want)
		}
		if _, total := res.page(t); total == nil || int(*total) != tc.want {
			t.Errorf("%q: total %v, want %d", tc.query, total, tc.want)
		}
	}
	for _, bad := range []string{"status=sleeping", "country=Germany", "asn=x", "group=7", "ipv6=maybe", "sort=password", "limit=0", "limit=201", "cursor=%25%25"} {
		if res := e.do("GET", "/nodes?"+bad, auth.RoleAnalyst, nil); res.status != 400 || res.code() != "validation" {
			t.Errorf("%q: %d %s", bad, res.status, res.raw)
		}
	}
}

func TestNodeListSortingAndCursor(t *testing.T) {
	e := newEnv(t, withWorld())
	// Ties and missing values in every sort key: two nodes without a
	// country and ASN, equal trust scores come with the fixture.
	e.exec(`UPDATE nodes SET country = NULL, asn = NULL WHERE name IN ($1, $2)`, e.world.Nodes[3].Name, e.world.Nodes[14].Name)

	type key struct {
		null bool
		s    string
		f    float64
	}
	keyOf := map[string]func(n contract.AdminNode) key{
		"registered_at": func(n contract.AdminNode) key { return key{f: float64(n.RegisteredAt.UnixMicro())} },
		"name":          func(n contract.AdminNode) key { return key{s: n.Name} },
		"last_heartbeat_at": func(n contract.AdminNode) key {
			if n.LastHeartbeatAt == nil {
				return key{null: true}
			}
			return key{f: float64(n.LastHeartbeatAt.UnixMicro())}
		},
		"status": func(n contract.AdminNode) key { return key{s: n.Status} },
		"country": func(n contract.AdminNode) key {
			if n.Country == nil {
				return key{null: true}
			}
			return key{s: *n.Country}
		},
		"asn": func(n contract.AdminNode) key {
			if n.ASN == nil {
				return key{null: true}
			}
			return key{f: float64(*n.ASN)}
		},
		"trust_score": func(n contract.AdminNode) key { return key{f: n.TrustScore} },
	}
	for field, kf := range keyOf {
		for _, desc := range []bool{false, true} {
			spec := field
			if desc {
				spec = "-" + field
			}
			all, _ := e.listNodes("limit=200&sort=" + spec)
			if len(all) != 24 {
				t.Fatalf("sort %s: %d nodes", spec, len(all))
			}
			for i := 1; i < len(all); i++ {
				a, b := kf(all[i-1]), kf(all[i])
				ok := true
				switch {
				case a.null && !b.null:
					ok = false // rows without a value come last in both directions
				case a.null || b.null:
				case desc:
					ok = a.s >= b.s && a.f >= b.f
				default:
					ok = a.s <= b.s && a.f <= b.f
				}
				if !ok {
					t.Errorf("sort %s: %s (%+v) before %s (%+v)", spec, all[i-1].Name, a, all[i].Name, b)
				}
			}
			// Walking the pages gives every node exactly once, in the same order.
			for _, size := range []int{5, 7} {
				var walked []string
				cursor := ""
				for page := 0; ; page++ {
					if page > 10 {
						t.Fatalf("sort %s size %d: pagination does not end", spec, size)
					}
					nodes, res := e.listNodes(fmt.Sprintf("limit=%d&sort=%s&cursor=%s", size, spec, cursor))
					walked = append(walked, nodeNames(nodes)...)
					next, total := res.page(t)
					if page > 0 && total != nil {
						t.Errorf("sort %s: total is only counted on the first page", spec)
					}
					if next == "" {
						break
					}
					if len(nodes) != size {
						t.Errorf("sort %s size %d: page with %d nodes has a next cursor", spec, size, len(nodes))
					}
					cursor = next
				}
				if got, want := strings.Join(walked, " "), strings.Join(nodeNames(all), " "); got != want {
					t.Errorf("sort %s size %d:\n got %s\nwant %s", spec, size, got, want)
				}
			}
		}
	}

	// A cursor of one sort order is refused for another.
	_, res := e.listNodes("limit=5&sort=name")
	next, _ := res.page(t)
	if res := e.do("GET", "/nodes?limit=5&sort=-name&cursor="+next, auth.RoleAnalyst, nil); res.status != 400 {
		t.Errorf("cursor of another sort: %d", res.status)
	}
	// Filters and cursor combine.
	var walked []string
	for cursor, page := "", 0; page < 10; page++ {
		nodes, res := e.listNodes("country=DE&limit=4&cursor=" + cursor)
		walked = append(walked, nodeNames(nodes)...)
		if cursor, _ = res.page(t); cursor == "" {
			break
		}
	}
	sorted := append([]string(nil), walked...)
	sort.Strings(sorted)
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1] {
			t.Errorf("node %s listed twice", sorted[i])
		}
	}
	if len(walked) != 9 {
		t.Errorf("filtered walk: %d nodes, want 9", len(walked))
	}
}

func TestNodeLiveFieldsAndDetail(t *testing.T) {
	e := newEnv(t, withWorld())
	w := e.world
	nodes, _ := e.listNodes("limit=200")
	byName := map[string]contract.AdminNode{}
	for _, n := range nodes {
		byName[n.Name] = n
	}
	online, offline, pending := byName[w.Nodes[0].Name], byName[w.Nodes[8].Name], byName[w.Nodes[21].Name]
	if online.Live.UptimeSec == nil || *online.Live.UptimeSec != 259200 || online.Live.CPUPercent == nil || online.Live.MemoryRSSMB == nil ||
		online.Live.TrafficBytesDay == nil || online.Live.QueueResults == nil || online.Live.ClockOffsetMs == nil {
		t.Errorf("online node: heartbeat metrics missing: %+v", online.Live)
	}
	if online.Live.Assignments != 5 {
		t.Errorf("online node: %d assignments, want 5", online.Live.Assignments)
	}
	if online.Live.MeasurementsPerMin == nil || *online.Live.MeasurementsPerMin <= 0 || online.Live.ErrorRate == nil || *online.Live.ErrorRate < 0 || *online.Live.ErrorRate > 1 {
		t.Errorf("online node: rates from the rollup missing: %+v", online.Live)
	}
	// A heartbeat from nine hours ago says nothing about now.
	if offline.Live.UptimeSec != nil || offline.Live.CPUPercent != nil || offline.Live.ClockOffsetMs != nil || offline.Live.MeasurementsPerMin != nil {
		t.Errorf("offline node shows live values: %+v", offline.Live)
	}
	if pending.LastHeartbeatAt != nil || pending.Live.UptimeSec != nil || pending.Live.Assignments != 0 {
		t.Errorf("pending node: %+v", pending)
	}
	if online.Owner == nil || online.Owner.ID != w.Owners[0].ID.String() || online.Owner.Label == "" {
		t.Errorf("owner: %+v", online.Owner)
	}
	if anchor := byName[w.Nodes[22].Name]; anchor.Owner != nil || anchor.Ownership != "platform" || anchor.Role != "anchor" {
		t.Errorf("anchor: %+v", anchor)
	}
	if online.IPv4 == nil || *online.IPv4 != w.Nodes[0].IPv4 || online.IPv6 == nil || *online.IPv6 != w.Nodes[0].IPv6 {
		t.Errorf("addresses: %v %v", online.IPv4, online.IPv6)
	}
	if !online.PlanInSync || byName[w.Nodes[5].Name].PlanInSync {
		t.Error("plan_in_sync does not follow the reported plan version")
	}

	var d contract.AdminNodeDetail
	res := e.get("/nodes/" + w.Nodes[0].ID.String())
	res.data(t, &d)
	if d.ID != w.Nodes[0].ID.String() || d.Name != w.Nodes[0].Name || d.Live.Assignments != 5 {
		t.Errorf("detail head: %+v", d.AdminNode)
	}
	if !strings.Contains(string(d.Capabilities), `"types"`) || !strings.Contains(string(d.LocalLimits), `"max_concurrent"`) {
		t.Errorf("capabilities or limits missing: %s %s", d.Capabilities, d.LocalLimits)
	}
	if d.MissingCapabilities["icmp_raw"] == "" {
		t.Errorf("missing capabilities: %v", d.MissingCapabilities)
	}
	if d.PrefixV4 == nil || *d.PrefixV4 != w.Nodes[0].PrefixV4 || d.PrefixV6 != nil || d.Timezone != "UTC" || d.GeoAccuracyKm == nil {
		t.Errorf("network and location detail: %+v", d)
	}
	if d.PlanVersion == "" || d.PlanVersion != d.PlanVersionReported {
		t.Errorf("plan versions: %q %q", d.PlanVersion, d.PlanVersionReported)
	}
	if len(d.Identities) != 1 || !strings.HasPrefix(d.Identities[0].Fingerprint, "SHA256:") || d.Identities[0].RevokedAt != nil {
		t.Errorf("identities: %+v", d.Identities)
	}
	if len(d.NameHistory) != 1 || d.NameHistory[0].Name != d.Name || d.NameHistory[0].Reason != "registered" {
		t.Errorf("name history: %+v", d.NameHistory)
	}
	if len(d.Groups) != 1 || d.Groups[0].ID != w.GroupStatic.String() || d.Groups[0].Source != "static" {
		t.Errorf("groups: %+v", d.Groups)
	}
	if d.Trust.Level != "trusted" || d.Trust.Score != 82.5 || d.Trust.ComputedAt == nil || d.Trust.Components["uptime"] != 0.9 {
		t.Errorf("trust: %+v", d.Trust)
	}
	// Node 0 runs 1.3.0, the fixture release is 1.4.2 on its channel.
	if d.Update.Installed != "1.3.0" || d.Update.Available == nil || *d.Update.Available != "1.4.2" || d.Update.Channel != "stable" {
		t.Errorf("update: %+v", d.Update)
	}
	// Node 0 is a canary: the group policy wins where it sets a value.
	trace := map[string]contract.PolicyTraceItem{}
	for _, item := range d.PolicyTrace {
		trace[item.Setting] = item
	}
	if len(trace) != 3 || trace["update_channel"].PolicyName != "Canary channel" || trace["update_channel"].Priority != 50 ||
		fmt.Sprint(trace["update_channel"].Value) != "canary" || trace["max_traffic_mb_day"].PolicyName != "Default limits" ||
		trace["max_traffic_mb_day"].PolicyID == nil {
		t.Errorf("policy trace: %+v", d.PolicyTrace)
	}
	// The operator allows 500 MB a day, the policy 200: the smaller one counts.
	if d.EffectiveLimits["max_traffic_mb_day"] != float64(200) || d.EffectiveLimits["max_concurrent"] != float64(8) || d.EffectiveLimits["max_requests_per_min"] != float64(90) {
		t.Errorf("effective limits: %v", d.EffectiveLimits)
	}
	var up contract.AdminNodeDetail
	e.get("/nodes/"+w.Nodes[1].ID.String()).data(t, &up)
	if up.Update.Available != nil || len(up.Groups) != 0 || len(up.PolicyTrace) != 3 {
		t.Errorf("node without update and groups: %+v %+v %+v", up.Update, up.Groups, up.PolicyTrace)
	}
	// Arrays of the contract are never null.
	for _, key := range []string{`"identities":[`, `"name_history":[`, `"groups":[`, `"policy_trace":[`, `"tags":[`} {
		if !strings.Contains(string(res.raw), key) {
			t.Errorf("detail lacks %s", key)
		}
	}

	if res := e.do("GET", "/nodes/"+uuid.NewString(), auth.RoleAnalyst, nil); res.status != 404 || res.code() != "not_found" {
		t.Errorf("unknown node: %d", res.status)
	}
	if res := e.do("GET", "/nodes/not-a-uuid", auth.RoleAnalyst, nil); res.status != 404 {
		t.Errorf("malformed id: %d", res.status)
	}
}

func TestNodeExportCSV(t *testing.T) {
	e := newEnv(t, withWorld())
	w := e.world
	e.exec(`UPDATE nodes SET display_name = '=HYPERLINK("http://evil.example","x")', as_name = '+1+1', isp = '-2', city = '@SUM(A1)', status_reason = 'a,b "c"' WHERE id = $1`, w.Nodes[20].ID)

	res := e.do("GET", "/nodes/export.csv", auth.RoleAnalyst, nil)
	if res.status != 200 || !strings.HasPrefix(res.header.Get("Content-Type"), "text/csv") || !strings.Contains(res.header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("export: %d %v", res.status, res.header)
	}
	records, err := csv.NewReader(strings.NewReader(string(res.raw))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 25 {
		t.Fatalf("%d lines, want header and 24 nodes", len(records))
	}
	if strings.Join(records[0], ",") != strings.Join(exportHeader, ",") {
		t.Fatalf("header: %v", records[0])
	}
	col := map[string]int{}
	for i, h := range records[0] {
		col[h] = i
	}
	seen := map[string]bool{}
	for _, rec := range records[1:] {
		seen[rec[col["id"]]] = true
		for name, i := range col {
			if name == "latitude" || name == "longitude" {
				continue
			}
			if rec[i] != "" && strings.ContainsRune("=+-@", rune(rec[i][0])) {
				t.Errorf("cell %s of %s starts a formula: %q", name, rec[col["name"]], rec[i])
			}
		}
		if rec[col["id"]] != w.Nodes[20].ID.String() {
			continue
		}
		if rec[col["display_name"]] != `'=HYPERLINK("http://evil.example","x")` || rec[col["as_name"]] != "'+1+1" || rec[col["isp"]] != "'-2" ||
			rec[col["city"]] != "'@SUM(A1)" || rec[col["status_reason"]] != `a,b "c"` {
			t.Errorf("escaping: %v", rec)
		}
		// Sao Paulo lies south and west: the coordinates stay numbers.
		if rec[col["latitude"]] != "-23.5505" || rec[col["longitude"]] != "-46.6333" || rec[col["tags"]] != "fixture;v4only" || rec[col["asn"]] != "28573" {
			t.Errorf("values: %v", rec)
		}
	}
	if len(seen) != 24 {
		t.Errorf("%d distinct nodes", len(seen))
	}

	// The filters of the list apply, and a page boundary inside the export loses nothing.
	res = e.do("GET", "/nodes/export.csv?country=FR&sort=name", auth.RoleAnalyst, nil)
	records, _ = csv.NewReader(strings.NewReader(string(res.raw))).ReadAll()
	if len(records) != 5 || !sort.SliceIsSorted(records[1:], func(i, j int) bool { return records[1+i][1] < records[1+j][1] }) {
		t.Errorf("filtered export: %d lines", len(records))
	}
	if res := e.do("GET", "/nodes/export.csv?status=nope", auth.RoleAnalyst, nil); res.status != 400 {
		t.Errorf("invalid filter: %d", res.status)
	}
}
