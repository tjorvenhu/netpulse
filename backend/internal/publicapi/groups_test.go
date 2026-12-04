package publicapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// smallGroup is a group of the fixture below the minimum group of the test
// API (2): its community nodes belong to one operator.
type smallGroup struct {
	name string
	// nodes selects the members of the group in the fixture.
	nodes func(n testworld.Node) bool
	// ties reports whether a JSON object describes the group.
	ties func(obj map[string]any) bool
	// scoped are substrings of a request that asks for the group alone:
	// everything such a response says is about the group.
	scoped []string
	// csv is the value that names the group in a CSV export.
	csv string
}

// groupNumbers are the fields of a public answer that are derived from the
// nodes of a group. An object about a withheld group must not carry any of
// them with a value: absent, null, 0, false or empty is fine.
var groupNumbers = []string{"nodes", "nodes_online", "nodes_total", "nodes_reporting", "asns", "asns_reporting", "online", "ipv6",
	"median_latency_ms", "p95_latency_ms", "loss_pct", "success_rate", "ipv6_node_share", "measurements", "samples", "values", "v",
	"network_types", "last_result_age_sec", "networks"}

func isString(v any, want string) bool { s, ok := v.(string); return ok && s == want }

func isNumber(v any, want float64) bool { f, ok := v.(float64); return ok && f == want }

func smallGroups() []smallGroup {
	return []smallGroup{
		{
			name:  "country BR (one node of one operator)",
			nodes: func(n testworld.Node) bool { return n.Country == "BR" && n.Status != "pending" },
			ties: func(o map[string]any) bool {
				if from, ok := o["from"].(map[string]any); ok && isString(from["label"], "Brazil") {
					return true
				}
				return isString(o["country"], "BR") || isString(o["code"], "BR") || isString(o["id"], countryCellID("BR")) ||
					isString(o["cell_id"], countryCellID("BR"))
			},
			scoped: []string{"country=BR", "/countries/BR"},
			csv:    "BR",
		},
		{
			name:  "continent SA (the same node)",
			nodes: func(n testworld.Node) bool { return n.Country == "BR" && n.Status != "pending" },
			ties:  func(o map[string]any) bool { return isString(o["from"], "SA") },
		},
		{
			name:   "network AS28573 (the same node)",
			nodes:  func(n testworld.Node) bool { return n.ASN == 28573 && n.Status != "pending" },
			ties:   func(o map[string]any) bool { return isNumber(o["asn"], 28573) },
			scoped: []string{"asn=28573", "/networks/28573"},
			csv:    "28573",
		},
		{
			name:   "network AS7922 (two nodes of one operator)",
			nodes:  func(n testworld.Node) bool { return n.ASN == 7922 },
			ties:   func(o map[string]any) bool { return isNumber(o["asn"], 7922) },
			scoped: []string{"asn=7922", "/networks/7922"},
			csv:    "7922",
		},
	}
}

// groupQueries are the requests that ask for the small groups by name, on
// top of the variants of the privacy scan.
func groupQueries(route httpx.Route) []string {
	switch strings.TrimPrefix(route.Path, Prefix) {
	case "/measurements":
		return []string{"group_by=country&metric=measurements,nodes,success_rate", "group_by=asn&metric=measurements,nodes,latency_p50",
			"group_by=country,asn,ip_version", "group_by=time&country=BR&range=1h", "group_by=asn&asn=28573,7922",
			"group_by=country&target=quad9-dns&range=7d", "group_by=time,target&asn=7922&range=1h", "group_by=type&country=BR"}
	case "/timeseries/{metric}":
		return []string{"country=BR", "asn=28573", "asn=7922", "country=BR&target=quad9-dns&range=1h", "asn=7922&type=dns&range=7d"}
	case "/incidents":
		return []string{"country=BR"}
	case "/networks":
		return []string{"q=claro", "q=AS7922", "q=comcast"}
	case "/latency-matrix":
		return []string{"range=7d"}
	}
	return nil
}

// groupLeaks walks a JSON value and lists where it describes a small group
// with numbers. tied is true inside an object about the group.
func groupLeaks(g smallGroup, v any, path string, tied bool) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		tied = tied || g.ties(x)
		if tied {
			for _, k := range groupNumbers {
				if hasNumber(x[k]) {
					out = append(out, fmt.Sprintf("%s.%s = %v", path, k, x[k]))
				}
			}
		}
		for k, child := range x {
			out = append(out, groupLeaks(g, child, path+"."+k, tied)...)
		}
	case []any:
		for i, child := range x {
			out = append(out, groupLeaks(g, child, fmt.Sprintf("%s[%d]", path, i), tied)...)
		}
	}
	return out
}

func hasNumber(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case float64:
		return x != 0
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		for _, c := range x {
			if hasNumber(c) {
				return true
			}
		}
		return false
	case map[string]any:
		for _, c := range x {
			if hasNumber(c) {
				return true
			}
		}
		return false
	}
	return true
}

// checkGroups checks one response against every small group and lists
// what it reveals.
func checkGroups(groups []smallGroup, target, contentType, body string) []string {
	var out []string
	if strings.HasPrefix(contentType, "text/csv") {
		records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
		if err != nil {
			return []string{fmt.Sprintf("CSV does not parse: %v", err)}
		}
		for _, g := range groups {
			for _, r := range records[min(1, len(records)):] {
				for _, field := range r {
					if g.csv != "" && field == g.csv {
						out = append(out, fmt.Sprintf("CSV names the withheld %s: %v", g.name, r))
					}
				}
			}
		}
		return out
	}
	var parsed any
	if !strings.HasPrefix(contentType, "application/json") || json.Unmarshal([]byte(body), &parsed) != nil {
		return nil
	}
	doc, _ := parsed.(map[string]any)
	for _, g := range groups {
		scoped := false
		for _, s := range g.scoped {
			if strings.Contains(target, s) {
				scoped = true
			}
		}
		// An answer about the group alone holds only data about the group.
		// Its meta says so; the data must be empty.
		for _, l := range groupLeaks(g, doc["data"], "data", scoped) {
			out = append(out, g.name+": "+l)
		}
		if scoped && doc["data"] != nil {
			for _, l := range groupLeaks(g, doc["meta"], "meta", true) {
				out = append(out, g.name+": "+l)
			}
		}
	}
	return out
}

// testSmallGroups walks every GET route of the API with the queries of the
// privacy scan and with queries that name small groups, and asserts that no
// answer describes a group below the minimum with a number (threat B8-1).
func testSmallGroups(t *testing.T, e *env) {
	groups := smallGroups()
	// The fixture must hold the groups as described, or the walk proves
	// nothing.
	for _, g := range groups {
		operators := map[string]bool{}
		members := 0
		for _, n := range e.world.Nodes {
			if g.nodes(n) {
				members++
				if n.Owner == nil {
					t.Fatalf("%s: holds a platform node", g.name)
				}
				operators[n.Owner.Email] = true
			}
		}
		if members == 0 || len(operators) != 1 {
			t.Fatalf("%s: %d nodes of %d operators in the fixture, want one operator", g.name, members, len(operators))
		}
	}
	// The walk must be able to fail.
	for _, probe := range []struct {
		group int
		body  string
	}{
		{0, `{"data":[{"code":"BR","nodes_online":1}]}`},
		{0, `{"data":{"cells":[{"id":"cc-BR","nodes":1}]}}`},
		{0, `{"data":{"links":[{"from":{"label":"Brazil"},"samples":12}]}}`},
		{1, `{"data":{"cells":[{"from":"SA","to":"EU","median_latency_ms":180.5}]}}`},
		{3, `{"data":{"rows":[{"asn":7922,"values":{"measurements":4}}]}}`},
		{0, `{"data":{"series":[{"points":[{"v":0.98}]}]},"meta":{}}`},
	} {
		target := ""
		if probe.group == 0 && strings.Contains(probe.body, "series") {
			target = "/timeseries/availability?country=BR"
		}
		if len(checkGroups(groups[probe.group:probe.group+1], target, "application/json", probe.body)) == 0 {
			t.Fatalf("the walk does not notice %s", probe.body)
		}
	}

	user, err := e.auth.CreateUser(context.Background(), e.pool, auth.CreateUserInput{Email: "groups@example.com", Password: "a good password",
		Role: auth.RoleContributor, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	key, err := e.auth.CreateAPIKey(context.Background(), e.pool, auth.CreateAPIKeyInput{UserID: &user, Name: "groups",
		Scopes: []string{auth.KeyScopeRead, auth.KeyScopeExplore}, RateLimitPerMin: 6000})
	if err != nil {
		t.Fatal(err)
	}
	a, h := e.api(t, func(d *Deps) { d.Auth = e.auth; d.Coverage = fakeScorer{} })

	// Germany passes the gate. The same walk finds it with numbers, so it
	// does look where the data is.
	control := []smallGroup{{name: "country DE", ties: func(o map[string]any) bool {
		return isString(o["country"], "DE") || isString(o["code"], "DE")
	}, csv: "DE"}}
	requests, withheld, seen := 0, 0, 0
	for _, route := range a.Routes() {
		if route.Method != http.MethodGet || route.Produces == "text/event-stream" {
			continue
		}
		targets := e.scanTargets(t, route)
		for _, q := range groupQueries(route) {
			for _, p := range e.scanTargets(t, httpx.Route{Method: route.Method, Path: route.Path}) {
				if !strings.Contains(p, "?") {
					targets = append(targets, p+"?"+q)
				}
			}
		}
		for _, target := range targets {
			variants := [][]string{{"Authorization", "Bearer " + key.Key}}
			if strings.HasSuffix(route.Path, "/measurements") {
				variants = append(variants, []string{"Accept", "text/csv", "Authorization", "Bearer " + key.Key})
			}
			for _, headers := range variants {
				rec := request(h, target, headers...)
				if rec.Code != http.StatusOK {
					continue
				}
				requests++
				body := rec.Body.String()
				if strings.Contains(body, `"privacy":{`) {
					withheld++
				}
				if len(checkGroups(control, target, rec.Header().Get("Content-Type"), body)) > 0 {
					seen++
				}
				for _, l := range checkGroups(groups, target, rec.Header().Get("Content-Type"), body) {
					t.Errorf("GET %s %v: %s", target, headers[:1], l)
				}
			}
		}
	}
	if requests < 150 || withheld < 50 || seen < 20 {
		t.Errorf("the walk saw %d answers, %d of them with meta.privacy, %d with numbers of Germany: too few to prove anything", requests, withheld, seen)
	}
	t.Logf("small groups: %d answers, %d withhold groups, %d describe Germany", requests, withheld, seen)

	// The stream derives its events from the same view.
	for _, p := range a.pollers(e.now.Add(-72 * time.Hour)) {
		list, err := p.fn(context.Background())
		if err != nil {
			t.Fatalf("poller %s: %v", p.name, err)
		}
		for _, ev := range list {
			for _, l := range checkGroups(groups, "", "application/json", `{"data":`+string(ev.Data)+`}`) {
				t.Errorf("stream event %s: %s", ev.Type, l)
			}
		}
	}
}
