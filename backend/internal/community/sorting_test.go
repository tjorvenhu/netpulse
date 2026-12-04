package community

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/keysettest"
)

func TestNeedListSorting(t *testing.T) {
	w := newWorld(t)
	admin := w.user("admin", 900*day)
	alice := w.user("alice", 400*day)
	w.node(nodeSpec{Owner: alice, Country: "DE", City: "Berlin", ASN: 3320, Since: 100 * day, UptimeDays: 90})
	w.recompute()
	// A few closed needs, so that closed_at has values and NULLs.
	if _, err := w.pool.Exec(t.Context(), `UPDATE coverage_needs SET status = 'closed', closed_at = now() - (random() * interval '9 days')
		WHERE id IN (SELECT id FROM coverage_needs ORDER BY scope_key LIMIT 7)`); err != nil {
		t.Fatal(err)
	}

	lists := []struct {
		name, path, where string
		sorts             map[string]sortField
		opts              []reqOpt
	}{
		{"public", "/api/v1/community/needs", "status = 'open'", publicNeedSorts, nil},
		{"admin", adminBase + "/needs", "true", adminNeedSorts, []reqOpt{asUser(admin), withPerms(PermRead)}},
	}
	for _, l := range lists {
		var specs []string
		for k := range l.sorts {
			specs = append(specs, k, "-"+k)
		}
		sort.Strings(specs)
		for _, spec := range specs {
			t.Run(l.name+" "+spec, func(t *testing.T) {
				order, ok := orderBy(spec, l.sorts, "scope_key")
				if !ok {
					t.Fatal("whitelisted field refused")
				}
				var want []string
				rows, err := w.pool.Query(t.Context(), `SELECT id::text FROM coverage_needs WHERE `+l.where+` ORDER BY `+order)
				if err != nil {
					t.Fatal(err)
				}
				for rows.Next() {
					var id string
					if err := rows.Scan(&id); err != nil {
						t.Fatal(err)
					}
					want = append(want, id)
				}
				rows.Close()
				if len(want) < 10 {
					t.Fatalf("only %d needs in the fixture", len(want))
				}
				got := keysettest.Pages(t, func(cursor string) ([]string, string) {
					target := l.path + "?limit=37&sort=" + url.QueryEscape(spec)
					if cursor != "" {
						target += "&cursor=" + cursor
					}
					var env struct {
						Data []struct {
							ID string `json:"id"`
						} `json:"data"`
						Page struct {
							NextCursor *string `json:"next_cursor"`
						} `json:"page"`
					}
					r := w.call("GET", target, nil, l.opts...).want(200)
					if err := json.Unmarshal(r.Body, &env); err != nil {
						t.Fatal(err)
					}
					ids := make([]string, len(env.Data))
					for i, d := range env.Data {
						ids[i] = d.ID
					}
					next := ""
					if env.Page.NextCursor != nil {
						next = *env.Page.NextCursor
					}
					return ids, next
				})
				keysettest.Equal(t, l.name+" "+spec, got, want)
			})
		}
		t.Run(l.name+" refuses", func(t *testing.T) {
			for _, bad := range []string{"id", "nodes_current; DROP TABLE coverage_needs", "--priority"} {
				if l.name == "admin" && bad == "id" {
					continue
				}
				r := w.call("GET", l.path+"?sort="+url.QueryEscape(bad), nil, l.opts...).problem(400, "validation")
				if !strings.Contains(string(r.Body), `"sort"`) {
					t.Errorf("sort %q: %s", bad, r.Body)
				}
			}
		})
	}
	// The public list cannot be ordered by the withheld node count.
	w.call("GET", "/api/v1/community/needs?sort=nodes_current", nil).problem(400, "validation")
}
