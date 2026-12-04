package account

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/keysettest"
)

func viewBody(name string, query any) map[string]any {
	return map[string]any{"scope": "explore", "name": name, "query": query}
}

func TestSavedViewLifecycle(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")

	created := data(a.must(201, "POST", "/me/saved-views", viewBody("  Germany latency ", map[string]any{
		"view": "groups", "country": "DE", "group_by": []string{"asn", "type"}, "range": "7d"})))
	id := created["id"].(string)
	if created["name"] != "Germany latency" || created["scope"] != "explore" || created["created_at"] != created["updated_at"] {
		t.Fatalf("created: %v", created)
	}
	q := created["query"].(map[string]any)
	if q["country"] != "DE" || fmt.Sprint(q["group_by"]) != "[asn type]" || q["view"] != "groups" {
		t.Fatalf("query: %v", q)
	}

	if l := list(a.must(200, "GET", "/me/saved-views?scope=explore", nil)); len(l) != 1 || l[0].(map[string]any)["id"] != id {
		t.Fatalf("list: %v", l)
	}

	e.clock.Add(time.Minute)
	renamed := data(a.must(200, "PATCH", "/me/saved-views/"+id, map[string]any{"name": "DE networks"}))
	if renamed["name"] != "DE networks" || renamed["query"].(map[string]any)["country"] != "DE" || renamed["updated_at"] == renamed["created_at"] {
		t.Fatalf("renamed: %v", renamed)
	}
	replaced := data(a.must(200, "PATCH", "/me/saved-views/"+id, map[string]any{"query": map[string]any{"view": "series", "metric": "latency"}}))
	if rq := replaced["query"].(map[string]any); rq["metric"] != "latency" || rq["country"] != nil || replaced["name"] != "DE networks" {
		t.Fatalf("replaced: %v", replaced)
	}

	// The same name again, without regard to case, is a conflict.
	if rec, body := a.do("POST", "/me/saved-views", viewBody("de NETWORKS", map[string]any{})); rec.Code != 409 || problemFields(body) != "name" {
		t.Fatalf("duplicate name: %d %v", rec.Code, body)
	}
	other := data(a.must(201, "POST", "/me/saved-views", viewBody("Other", map[string]any{})))
	if rec, body := a.do("PATCH", "/me/saved-views/"+other["id"].(string), map[string]any{"name": "De Networks"}); rec.Code != 409 || problemFields(body) != "name" {
		t.Fatalf("rename onto a used name: %d %v", rec.Code, body)
	}

	a.must(204, "DELETE", "/me/saved-views/"+id, nil)
	a.must(404, "DELETE", "/me/saved-views/"+id, nil)
	if l := list(a.must(200, "GET", "/me/saved-views", nil)); len(l) != 1 {
		t.Fatalf("after delete: %v", l)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action LIKE 'user_saved_view.%'`); n != 5 {
		t.Fatalf("audit rows: %d", n)
	}
}

func TestSavedViewValidation(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")

	cases := []struct {
		name  string
		body  any
		field string
	}{
		{"no name", viewBody("   ", map[string]any{}), "name"},
		{"long name", viewBody(strings.Repeat("x", 81), map[string]any{}), "name"},
		{"name on two lines", viewBody("a\nb", map[string]any{}), "name"},
		{"unknown scope", map[string]any{"scope": "admin.nodes", "name": "x", "query": map[string]any{}}, "scope"},
		{"query not an object", viewBody("x", []string{"a"}), "query"},
		{"query missing", map[string]any{"scope": "explore", "name": "x"}, "query"},
		{"unknown key", viewBody("x", map[string]any{"password": "x"}), "query.password"},
		{"two bad keys", viewBody("x", map[string]any{"b": "x", "a": "y"}), "query.a,query.b"},
		{"number value", viewBody("x", map[string]any{"asn": 3320}), "query.asn"},
		{"nested value", viewBody("x", map[string]any{"country": map[string]any{"x": 1}}), "query.country"},
		{"mixed list", viewBody("x", map[string]any{"group_by": []any{"asn", 1}}), "query.group_by"},
		{"long value", viewBody("x", map[string]any{"target": strings.Repeat("t", 201)}), "query.target"},
		{"control character", viewBody("x", map[string]any{"target": "a\tb"}), "query.target"},
		{"too many values", viewBody("x", map[string]any{"country": strings.Split(strings.Repeat("DE,", 101), ",")[:101]}), "query.country"},
		{"too large", viewBody("x", map[string]any{"target": strings.Repeat("t", 200), "group_by": strings.Split(strings.Repeat(strings.Repeat("g", 199)+",", 60), ",")[:60]}), "query"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec, body := a.do("POST", "/me/saved-views", c.body)
			if rec.Code != 400 || problemCode(body) != "validation" || problemFields(body) != c.field {
				t.Fatalf("%d %v", rec.Code, body)
			}
		})
	}
	if n := e.count(`SELECT count(*) FROM user_saved_views`); n != 0 {
		t.Fatalf("refused requests stored %d views", n)
	}

	id := data(a.must(201, "POST", "/me/saved-views", viewBody("ok", map[string]any{"range": "24h"})))["id"].(string)
	for name, body := range map[string]any{
		"bad name":  map[string]any{"name": ""},
		"bad query": map[string]any{"query": map[string]any{"drop": "x"}},
	} {
		if rec, _ := a.do("PATCH", "/me/saved-views/"+id, body); rec.Code != 400 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if rec, _ := a.do("GET", "/me/saved-views?sort=query", nil); rec.Code != 400 {
		t.Errorf("unknown sort: %d", rec.Code)
	}
	if rec, _ := a.do("GET", "/me/saved-views?scope=admin.nodes", nil); rec.Code != 400 {
		t.Errorf("unknown scope filter: %d", rec.Code)
	}
}

func TestSavedViewCapAndSort(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")
	var byCreation []string
	for i := 0; i < MaxSavedViews; i++ {
		// Names in reverse creation order, so that name and time orders differ.
		v := data(a.must(201, "POST", "/me/saved-views", viewBody(fmt.Sprintf("View %02d", MaxSavedViews-i), map[string]any{})))
		byCreation = append(byCreation, v["id"].(string))
		e.clock.Add(time.Second)
	}
	if rec, body := a.do("POST", "/me/saved-views", viewBody("one too many", map[string]any{})); rec.Code != 409 || problemCode(body) != "conflict" {
		t.Fatalf("view over the cap: %d %v", rec.Code, body)
	}

	reversed := make([]string, len(byCreation))
	for i, id := range byCreation {
		reversed[len(byCreation)-1-i] = id
	}
	cases := []struct {
		sort string
		want []string
	}{
		{"", reversed},
		{"name", reversed},
		{"-name", byCreation},
		{"created_at", byCreation},
		{"-created_at", reversed},
		{"-updated_at", reversed},
	}
	for _, c := range cases {
		t.Run(c.sort, func(t *testing.T) {
			got := keysettest.Pages(t, func(cursor string) ([]string, string) {
				path := "/me/saved-views?limit=7&sort=" + c.sort
				if cursor != "" {
					path += "&cursor=" + cursor
				}
				body := a.must(200, "GET", path, nil)
				var ids []string
				for _, v := range list(body) {
					ids = append(ids, v.(map[string]any)["id"].(string))
				}
				next, _ := body["page"].(map[string]any)["next_cursor"].(string)
				return ids, next
			})
			keysettest.Equal(t, c.sort, got, c.want)
		})
	}
	// A cursor of one order does not continue another.
	page := a.must(200, "GET", "/me/saved-views?limit=2&sort=name", nil)
	next := page["page"].(map[string]any)["next_cursor"].(string)
	if rec, _ := a.do("GET", "/me/saved-views?limit=2&sort=-name&cursor="+next, nil); rec.Code != 400 {
		t.Fatalf("cursor of another order: %d", rec.Code)
	}
}

func TestSavedViewsOfAnotherUser(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	e.user("bob@example.org", "contributor")
	a, b := e.login("alice@example.org"), e.login("bob@example.org")
	id := data(a.must(201, "POST", "/me/saved-views", viewBody("Mine", map[string]any{"country": "DE"})))["id"].(string)
	// Bob may use the same name: names are unique per account.
	b.must(201, "POST", "/me/saved-views", viewBody("mine", map[string]any{}))

	if l := list(b.must(200, "GET", "/me/saved-views", nil)); len(l) != 1 || l[0].(map[string]any)["id"] == id {
		t.Fatalf("bob sees: %v", l)
	}
	b.must(404, "PATCH", "/me/saved-views/"+id, map[string]any{"name": "taken over"})
	b.must(404, "DELETE", "/me/saved-views/"+id, nil)
	b.must(404, "DELETE", "/me/saved-views/not-a-uuid", nil)
	if strings.Contains(b.seen.String(), `"DE"`) {
		t.Fatal("bob saw the query of alice's view")
	}
	if rec, _ := e.anonymous().do("GET", "/me/saved-views", nil); rec.Code != 401 {
		t.Fatalf("anonymous list: %d", rec.Code)
	}
	if n := e.count(`SELECT count(*) FROM user_saved_views WHERE id = $1 AND name = 'Mine'`, id); n != 1 {
		t.Fatal("alice's view changed")
	}
}

func TestSavedViewsInExportAndDeletion(t *testing.T) {
	e := newEnv(t, nil)
	aliceID := e.user("alice@example.org", "contributor")
	e.user("bob@example.org", "contributor")
	a, b := e.login("alice@example.org"), e.login("bob@example.org")
	a.must(201, "POST", "/me/saved-views", viewBody("Alice view", map[string]any{"country": "DE"}))
	b.must(201, "POST", "/me/saved-views", viewBody("Bob view", map[string]any{}))

	export := data(a.must(200, "GET", "/me/export", nil))
	views, _ := export["website_saved_views"].([]any)
	if len(views) != 1 || views[0].(map[string]any)["name"] != "Alice view" {
		t.Fatalf("export: %v", export["website_saved_views"])
	}

	a.must(200, "DELETE", "/me", map[string]any{"password": testPassword, "immediately": true})
	if n := e.count(`SELECT count(*) FROM user_saved_views WHERE user_id = $1`, aliceID); n != 0 {
		t.Fatalf("views of the deleted account: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM user_saved_views`); n != 1 {
		t.Fatalf("bob's view went too: %d left", n)
	}
}
