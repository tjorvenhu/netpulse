package manage

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/keysettest"
)

// sortFixture fills every sortable list of this package with rows that share
// keys and lack values, so that tie-breaks and NULLS LAST are exercised.
func sortFixture(t *testing.T, e *env) {
	t.Helper()
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	base := time.Date(2026, 5, 1, 8, 0, 0, 0, time.UTC)
	at := func(i int) time.Time { return base.Add(time.Duration(i%3) * time.Hour) }
	words := []string{"beta", "alpha", "beta", "gamma", "alpha", "delta", "beta"}
	chID := uuid.Must(uuid.NewV7())
	exec(`INSERT INTO notification_channels (id, name, kind, config_enc) VALUES ($1, 'Ops', 'webhook', '\x00')`, chID)
	orgUser := uuid.Must(uuid.NewV7())
	exec(`INSERT INTO users (id, email, display_name) VALUES ($1, 'org-owner@example.org', 'Owner')`, orgUser)
	for i, w := range words {
		id := uuid.Must(uuid.NewV7())
		var login, used, sent any
		var country, asn any
		if i%2 == 0 {
			login, used, sent = at(i+1), at(i+2), at(i)
			country, asn = []string{"DE", "FR"}[i%4/2], int64(64500+i%3)
		}
		status := []string{"active", "disabled"}[i%2]
		exec(`INSERT INTO users (id, email, display_name, role, status, last_login_at, created_at, updated_at) VALUES ($1, $2, $3, 'analyst', $4, $5, $6, $6)`,
			id, fmt.Sprintf("%s%d@example.org", w, i), w, status, login, at(i))
		exec(`INSERT INTO api_keys (id, user_id, name, prefix, key_hash, rate_limit_per_min, last_used_at, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			uuid.Must(uuid.NewV7()), id, w, fmt.Sprintf("np_%s%d", w, i), []byte(fmt.Sprint("hash", i)), 60*(1+i%2), used, at(i))
		exec(`INSERT INTO audit_logs (id, at, actor_type, actor_label, action, entity_type, entity_id) VALUES ($1, $2, 'system', $3, $4, 'test', $5)`,
			uuid.Must(uuid.NewV7()), at(i), w, "test."+w, fmt.Sprint(i%2))
		exec(`INSERT INTO notification_deliveries (id, channel_id, event_type, dedup_key, subject, status, attempts, created_at, sent_at)
			VALUES ($1, $2, 'incident.created', $3, $4, $5, $6, $7, $8)`,
			uuid.Must(uuid.NewV7()), chID, fmt.Sprint("k", i), w, []string{"sent", "failed"}[i%2], i%3, at(i), sent)
		org := uuid.Must(uuid.NewV7())
		exec(`INSERT INTO organizations (id, slug, name, kind, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)`,
			org, fmt.Sprintf("%s-%d", w, i), w, []string{"community", "enterprise"}[i%2], at(i))
		if i%3 == 0 {
			exec(`INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, 'member')`, org, orgUser)
		}
		e.node(fmt.Sprintf("DE-BER-RES-%03d", i), map[string]any{"status": "pending", "ownership": "community", "registered_at": at(i),
			"country": country, "asn": asn, "agent_version": []string{"1.2.0", "1.3.0"}[i%2]})
		exec(`INSERT INTO abuse_reports (id, kind, status, subject, contact, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $6)`,
			uuid.Must(uuid.NewV7()), []string{"opt_out", "abuse"}[i%2], []string{"open", "resolved"}[i%3%2], w, w+"@example.net", at(i))
	}
}

// sortList is one list of this package with the query that gives the whole
// list in the order the contract describes.
type sortList struct {
	path  string
	sorts httpx.Sorts
	nodes bool   // the rows are data.nodes (registrations)
	from  string // FROM and WHERE of the expected order, the ID column is "id"
}

func TestListSortingAndCursor(t *testing.T) {
	e := newEnv(t)
	admin := e.signIn("root@example.org", auth.RoleSuperAdmin)
	sortFixture(t, e)

	lists := []sortList{
		{path: "/users", sorts: userSorts, from: `FROM users u WHERE u.deleted_at IS NULL`},
		{path: "/api-keys", sorts: keySorts, from: `FROM api_keys k LEFT JOIN users u ON u.id = k.user_id`},
		{path: "/audit-logs", sorts: auditSorts, from: `FROM audit_logs`},
		{path: "/notifications/deliveries", sorts: deliverySorts,
			from: `FROM notification_deliveries d JOIN notification_channels ch ON ch.id = d.channel_id WHERE ch.owner_user_id IS NULL`},
		{path: "/organizations", sorts: orgSorts, from: `FROM organizations o`},
		{path: "/registrations", sorts: registrationSorts, nodes: true, from: `FROM nodes n WHERE n.status = 'pending'`},
		{path: "/reports", sorts: reportSorts, from: `FROM abuse_reports a`},
	}
	for _, l := range lists {
		for _, spec := range l.sorts.Values() {
			t.Run(l.path+"?sort="+spec, func(t *testing.T) {
				want := e.expectedOrder(l, spec)
				if len(want) < 7 {
					t.Fatalf("fixture too small: %d rows", len(want))
				}
				for _, limit := range []int{2, 3, 200} {
					got := keysettest.Pages(t, func(cursor string) ([]string, string) {
						v := url.Values{"sort": {spec}, "limit": {fmt.Sprint(limit)}}
						if cursor != "" {
							v.Set("cursor", cursor)
						}
						return pageIDs(t, admin.must(200, "GET", l.path+"?"+v.Encode(), nil), l.nodes)
					})
					keysettest.Equal(t, fmt.Sprintf("%s?sort=%s&limit=%d", l.path, spec, limit), got, want)
				}
			})
		}
		t.Run(l.path+" default", func(t *testing.T) {
			got := keysettest.Pages(t, func(cursor string) ([]string, string) {
				return pageIDs(t, admin.must(200, "GET", l.path+"?limit=3&cursor="+url.QueryEscape(cursor), nil), l.nodes)
			})
			keysettest.Equal(t, l.path+" default", got, e.expectedOrder(l, l.sorts.Default))
		})
		t.Run(l.path+" refused", func(t *testing.T) {
			admin.must(400, "GET", l.path+"?sort=password_hash", nil)
			admin.must(400, "GET", l.path+"?sort="+url.QueryEscape("created_at; DROP TABLE users"), nil)
			first := admin.must(200, "GET", l.path+"?limit=1&sort="+l.sorts.Default, nil)
			_, next := pageIDs(t, first, l.nodes)
			other := strings.TrimPrefix(l.sorts.Default, "-")
			if other == l.sorts.Default {
				other = "-" + other
			}
			admin.must(400, "GET", l.path+"?limit=1&sort="+other+"&cursor="+url.QueryEscape(next), nil)
		})
	}
}

// expectedOrder reads the IDs in the order of spec straight from the
// database, written out here instead of taken from the Keyset.
func (e *env) expectedOrder(l sortList, spec string) []string {
	e.t.Helper()
	desc := strings.HasPrefix(spec, "-")
	f := l.sorts.Fields[strings.TrimPrefix(spec, "-")]
	dir := "ASC"
	if desc {
		dir = "DESC"
	}
	order := f.Expr + " " + dir
	if f.Nullable {
		order += " NULLS LAST"
	}
	order += ", " + l.sorts.ID + " " + dir
	rows, err := e.pool.Query(context.Background(), `SELECT `+l.sorts.ID+`::text `+l.from+` ORDER BY `+order)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func pageIDs(t *testing.T, body map[string]any, nodes bool) ([]string, string) {
	t.Helper()
	var rows []any
	if nodes {
		rows, _ = data(body)["nodes"].([]any)
	} else {
		rows = list(body)
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.(map[string]any)["id"].(string)
	}
	next := ""
	if page, ok := body["page"].(map[string]any); ok {
		if s, ok := page["next_cursor"].(string); ok {
			next = s
		}
	}
	return ids, next
}

func TestSavedViewSort(t *testing.T) {
	e := newEnv(t)
	admin := e.signIn("viewer@example.org", auth.RoleAnalyst)
	for _, v := range []struct{ scope, name string }{{"admin.users", "beta"}, {"admin.nodes", "Alpha"}, {"admin.nodes", "gamma"}, {"explore", "alpha"}} {
		admin.must(201, "POST", "/saved-views", map[string]any{"scope": v.scope, "name": v.name})
	}
	names := func(path string) string {
		var out []string
		for _, r := range list(admin.must(200, "GET", path, nil)) {
			out = append(out, r.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	cases := []struct{ query, want string }{
		{"", "Alpha,gamma,beta,alpha"},
		{"?sort=-scope", "alpha,beta,gamma,Alpha"},
		{"?sort=created_at", "beta,Alpha,gamma,alpha"},
		{"?sort=-created_at", "alpha,gamma,Alpha,beta"},
	}
	for _, c := range cases {
		if got := names("/saved-views" + c.query); got != c.want {
			t.Fatalf("%q: %s, want %s", c.query, got, c.want)
		}
	}
	// name: lower case, equal names by ID.
	if got := names("/saved-views?sort=name"); !strings.HasPrefix(got, "Alpha,alpha,") && !strings.HasPrefix(got, "alpha,Alpha,") {
		t.Fatalf("name: %s", got)
	}
	admin.must(400, "GET", "/saved-views?sort=query", nil)
}
