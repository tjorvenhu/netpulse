package adminapi

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/keysettest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// rowKey reads the sort key of a row of the JSON answer: string, float64,
// bool, time.Time or nil for "no value".
type rowKey func(row map[string]any) any

func str(field string) rowKey {
	return func(row map[string]any) any {
		if v, ok := row[field].(string); ok {
			return v
		}
		return nil
	}
}

func num(field string) rowKey {
	return func(row map[string]any) any {
		if v, ok := row[field].(float64); ok {
			return v
		}
		return nil
	}
}

func boolean(field string) rowKey {
	return func(row map[string]any) any { return row[field] }
}

func stamp(field string) rowKey {
	return func(row map[string]any) any {
		s, ok := row[field].(string)
		if !ok {
			return nil
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return nil
		}
		return t
	}
}

func nested(field, sub string) rowKey {
	return func(row map[string]any) any {
		if m, ok := row[field].(map[string]any); ok {
			if v, ok := m[sub].(string); ok {
				return v
			}
		}
		return nil
	}
}

func compareKeys(a, b any) int {
	switch x := a.(type) {
	case string:
		return strings.Compare(x, b.(string))
	case float64:
		y := b.(float64)
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	case bool:
		y := b.(bool)
		switch {
		case x == y:
			return 0
		case !x:
			return -1
		}
		return 1
	case time.Time:
		return x.Compare(b.(time.Time))
	}
	panic(fmt.Sprintf("unknown key type %T", a))
}

// expectedOrder sorts rows like the contract says: by the key, rows without
// a value last in both directions, ties by the ID in the same direction.
func expectedOrder(rows []map[string]any, key rowKey, id func(map[string]any) string, desc bool) []string {
	rows = append([]map[string]any(nil), rows...)
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := key(rows[i]), key(rows[j])
		if (a == nil) != (b == nil) {
			return b == nil
		}
		c := 0
		if a != nil {
			c = compareKeys(a, b)
		}
		if c == 0 {
			c = strings.Compare(id(rows[i]), id(rows[j]))
		}
		if desc {
			return c > 0
		}
		return c < 0
	})
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = id(r)
	}
	return out
}

type sortListCase struct {
	name  string
	path  string // may carry its own query
	sorts httpx.Sorts
	rows  int
	id    func(map[string]any) string
	keys  map[string]rowKey
}

func byField(field string) func(map[string]any) string {
	return func(row map[string]any) string {
		switch v := row[field].(type) {
		case string:
			return v
		case float64:
			// Numeric IDs (ASNs) compare as numbers: pad them.
			return fmt.Sprintf("%020.0f", v)
		}
		return ""
	}
}

// negatedASN orders like the tie-breaker of /networks, the negated number.
func negatedASN(row map[string]any) string {
	return fmt.Sprintf("%020.0f", 1e15-row["asn"].(float64))
}

func withQuery(path string, v url.Values) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + v.Encode()
}

func (e *env) listPage(path string, v url.Values) ([]map[string]any, string) {
	e.t.Helper()
	res := e.get(withQuery(path, v))
	var rows []map[string]any
	res.data(e.t, &rows)
	next, _ := res.page(e.t)
	return rows, next
}

// seedSortFixtures writes rows with equal keys and missing values for every
// list of this package that sorts.
func seedSortFixtures(e *env) (node uuid.UUID) {
	base := e.now.Add(-48 * time.Hour)
	at := func(h int) time.Time { return base.Add(time.Duration(h) * time.Hour) }

	// Nodes: countries with and without a location, networks with ties.
	nodes := []struct {
		country, region, city string
		asn                   *int64
		asName                string
		ipv6                  bool
	}{
		{"DE", "HE", "frankfurt", ptr(int64(3320)), "dtag", true},
		{"DE", "HE", "frankfurt", ptr(int64(3320)), "dtag", false},
		{"DE", "BY", "munich", ptr(int64(8881)), "versatel", true},
		{"AT", "9", "vienna", ptr(int64(8447)), "a1", false},
		{"AT", "9", "vienna", ptr(int64(1764)), "nextlayer", true},
		{"FR", "IDF", "paris", ptr(int64(3215)), "orange", false},
		{"", "", "", ptr(int64(1764)), "nextlayer", false},
		{"", "", "", nil, "", true},
	}
	var ids []uuid.UUID
	for i, n := range nodes {
		id := platform.NewID()
		ids = append(ids, id)
		var country *string
		if n.country != "" {
			country = &n.country
		}
		e.exec(`INSERT INTO nodes (id, name, public_id, status, country, region_code, city, asn, as_name, has_ipv6, network_type)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'RES')`,
			id, fmt.Sprintf("XX-TST-RES-%03d", i+1), fmt.Sprintf("pub%d", i), []string{"online", "offline"}[i%2], country, n.region, n.city, n.asn, n.asName, n.ipv6)
	}
	node = ids[0]

	// Enrollment tokens: equal labels, uses and creation times; expiry
	// missing on some; one of each state.
	for i := range 7 {
		var expires, revoked *time.Time
		if i%3 != 0 {
			t := at(100 + i%2)
			if i == 4 {
				t = at(-1) // expired
			}
			expires = &t
		}
		if i == 5 {
			t := at(1)
			revoked = &t
		}
		var maxUses *int
		if i == 6 {
			maxUses = ptr(0) // exhausted
		}
		e.exec(`INSERT INTO enrollment_tokens (id, token_hash, label, uses, max_uses, expires_at, revoked_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, platform.NewID(), []byte{byte(i + 1)}, []string{"alpha", "beta", "gamma"}[i%3], i%3, maxUses,
			expires, revoked, at(i%2))
	}

	// Groups: equal names, kinds, member and policy counts, creation times.
	var groups []uuid.UUID
	for i := range 6 {
		g := platform.NewID()
		groups = append(groups, g)
		kind, rules := "static", "{}"
		if i%2 == 1 {
			kind, rules = "dynamic", `{"field":"country","op":"eq","value":"DE"}`
		}
		e.exec(`INSERT INTO node_groups (id, slug, name, kind, rules, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			g, fmt.Sprintf("group-%d", i), []string{"core", "edge"}[i%2], kind, rules, at(i%3), at(i%2))
		for j := 0; j < i%3; j++ {
			e.exec(`INSERT INTO node_group_members (group_id, node_id) VALUES ($1, $2)`, g, ids[j])
		}
	}

	// Policies: equal priorities, names; with and without a group.
	for i := range 6 {
		var group *uuid.UUID
		if i%3 != 0 {
			group = &groups[i%2]
		}
		e.exec(`INSERT INTO node_policies (id, name, group_id, priority, enabled, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			platform.NewID(), []string{"limits", "types"}[i%2], group, []int{10, 20, 10}[i%3], i%2 == 0, at(i%2), at(i%3))
	}

	// Events of one node: equal times, kinds and severities.
	for i := range 7 {
		e.exec(`INSERT INTO node_events (id, node_id, at, kind, severity) VALUES ($1, $2, $3, $4, $5)`,
			platform.NewID(), node, at(i%3), []string{"status_change", "renamed"}[i%2], []string{"info", "warning", "critical"}[i%3])
	}

	// Assignments of the node: targets and plans with equal names, scores
	// and intervals, distance missing on some.
	plans := []uuid.UUID{platform.NewID(), platform.NewID()}
	for i, p := range plans {
		e.exec(`INSERT INTO measurement_plans (id, name, measurement_type) VALUES ($1, $2, 'ping')`, p, []string{"global", "regional"}[i])
	}
	for i := range 6 {
		target := platform.NewID()
		e.exec(`INSERT INTO targets (id, slug, name, category, host, status) VALUES ($1, $2, $3, 'dns_resolver', $4, 'approved')`,
			target, fmt.Sprintf("target-%d", i), []string{"quad", "resolver", "root"}[i%3], fmt.Sprintf("t%d.example", i))
		var distance *int
		if i%2 == 0 {
			distance = ptr(100 * (i % 3))
		}
		e.exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, interval_sec, timeout_ms, priority, bucket,
				score, distance_km, created_at) VALUES ($1, $2, $3, $4, $5, $6, 1000, $7, 'regional', $8, $9, $10)`,
			platform.NewID(), node, target, plans[i%2], []string{"ping", "dns"}[i%2], []int{60, 300}[i%2], []int{50, 60, 50}[i%3],
			[]float64{0.5, 0.25}[i%2], distance, at(i%2))
	}
	return node
}

func ptr[T any](v T) *T { return &v }

func TestRootListsSortAndPage(t *testing.T) {
	e := newEnv(t)
	node := seedSortFixtures(e)
	place := func(row map[string]any) string {
		country, _ := row["country"].(string)
		return country + "\x01" + row["region_code"].(string) + "\x01" + row["city"].(string)
	}
	severity := func(row map[string]any) any {
		return float64(map[string]int{"info": 0, "warning": 1, "critical": 2}[row["severity"].(string)])
	}
	nodePath := "/nodes/" + node.String()

	cases := []sortListCase{
		{name: "enrollment tokens", path: "/enrollment-tokens", sorts: enrollmentSorts, rows: 7, id: byField("id"),
			keys: map[string]rowKey{"created_at": str("id"), "label": str("label"), "state": str("state"), "uses": num("uses"), "expires_at": stamp("expires_at")}},
		{name: "node groups", path: "/node-groups", sorts: groupSorts, rows: 6, id: byField("id"),
			keys: map[string]rowKey{"slug": str("slug"), "name": str("name"), "kind": str("kind"), "members": num("members"), "policies": num("policies"),
				"created_at": stamp("created_at"), "updated_at": stamp("updated_at")}},
		{name: "policies", path: "/policies", sorts: policySorts, rows: 6, id: byField("id"),
			keys: map[string]rowKey{"priority": num("priority"), "name": str("name"), "group": nested("group", "name"), "enabled": boolean("enabled"),
				"created_at": stamp("created_at"), "updated_at": stamp("updated_at")}},
		{name: "regions by country", path: "/regions", sorts: regionSorts, rows: 4, id: place,
			keys: map[string]rowKey{"country": func(r map[string]any) any { s, _ := r["country"].(string); return s }, "nodes": num("nodes"), "asns": num("asns"), "ipv6_nodes": num("ipv6_nodes")}},
		{name: "regions by city", path: "/regions?level=city", sorts: regionSorts, rows: 5, id: place,
			keys: map[string]rowKey{"country": func(r map[string]any) any { s, _ := r["country"].(string); return s }, "nodes": num("nodes"), "asns": num("asns"), "ipv6_nodes": num("ipv6_nodes")}},
		{name: "networks", path: "/networks", sorts: networkSorts, rows: 5, id: negatedASN,
			keys: map[string]rowKey{"asn": num("asn"), "name": str("name"), "nodes": num("nodes"), "countries": num("countries"), "ipv6_nodes": num("ipv6_nodes")}},
		{name: "node events", path: nodePath + "/events", sorts: nodeEventSorts, rows: 7, id: byField("id"),
			keys: map[string]rowKey{"at": stamp("at"), "kind": str("kind"), "severity": severity}},
		{name: "node assignments", path: nodePath + "/assignments", sorts: nodeAssignmentSorts, rows: 6, id: byField("id"),
			keys: map[string]rowKey{"target": nested("target", "name"), "plan": nested("plan", "name"), "type": str("measurement_type"),
				"interval_sec": num("interval_sec"), "priority": num("priority"), "score": num("score"), "distance_km": num("distance_km"),
				"created_at": func(map[string]any) any { return nil }}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for field := range c.sorts.Fields {
				if c.keys[field] == nil {
					t.Fatalf("the test does not cover the sort field %q", field)
				}
			}
			all, next := e.listPage(c.path, url.Values{"limit": {"200"}})
			if len(all) != c.rows || next != "" {
				t.Fatalf("%d rows (next %q), want %d", len(all), next, c.rows)
			}
			for _, spec := range c.sorts.Values() {
				field, desc := strings.TrimPrefix(spec, "-"), strings.HasPrefix(spec, "-")
				got := keysettest.Pages(t, func(cursor string) ([]string, string) {
					v := url.Values{"sort": {spec}, "limit": {"2"}}
					if cursor != "" {
						v.Set("cursor", cursor)
					}
					rows, next := e.listPage(c.path, v)
					ids := make([]string, len(rows))
					for i, r := range rows {
						ids[i] = c.id(r)
					}
					return ids, next
				})
				if field == "created_at" && c.name == "node assignments" {
					// The answer has no creation time: only the walk is checked.
					full, _ := e.listPage(c.path, url.Values{"sort": {spec}, "limit": {"200"}})
					want := make([]string, len(full))
					for i, r := range full {
						want[i] = c.id(r)
					}
					keysettest.Equal(t, spec, got, want)
					continue
				}
				keysettest.Equal(t, spec, got, expectedOrder(all, c.keys[field], c.id, desc))
			}

			// Without ?sort= the default order.
			field, desc := strings.TrimPrefix(c.sorts.Default, "-"), strings.HasPrefix(c.sorts.Default, "-")
			ids := make([]string, len(all))
			for i, r := range all {
				ids[i] = c.id(r)
			}
			keysettest.Equal(t, "default", ids, expectedOrder(all, c.keys[field], c.id, desc))

			if res := e.do("GET", withQuery(c.path, url.Values{"sort": {"password_hash"}}), auth.RoleAnalyst, nil); res.status != 400 {
				t.Fatalf("unknown sort field: %d %s", res.status, res.raw)
			}
			values := c.sorts.Values()
			_, cursor := e.listPage(c.path, url.Values{"sort": {values[0]}, "limit": {"1"}})
			res := e.do("GET", withQuery(c.path, url.Values{"sort": {values[1]}, "limit": {"1"}, "cursor": {cursor}}), auth.RoleAnalyst, nil)
			if res.status != 400 {
				t.Fatalf("cursor of another order: %d %s", res.status, res.raw)
			}
		})
	}
}

// The levels of /regions do not share cursors.
func TestRegionCursorKeepsItsLevel(t *testing.T) {
	e := newEnv(t)
	seedSortFixtures(e)
	_, cursor := e.listPage("/regions", url.Values{"limit": {"1"}})
	res := e.do("GET", "/regions?level=city&limit=1&cursor="+url.QueryEscape(cursor), auth.RoleAnalyst, nil)
	if res.status != 400 {
		t.Fatalf("cursor of another level: %d %s", res.status, res.raw)
	}
}
