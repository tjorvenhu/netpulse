package ops

import (
	"context"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/keysettest"
)

// seedSortRows adds rows with equal keys and missing values to the fixture
// world, so that every order has ties the ID has to break and NULLs that
// must come last.
func seedSortRows(e *env) {
	at := e.now.Add(-time.Hour)
	later := e.now.Add(48 * time.Hour)
	for i := 0; i < 6; i++ {
		var expires *time.Time
		if i%2 == 0 {
			expires = &later
		}
		e.exec(`INSERT INTO target_blocklist (id, kind, value, reason, origin, created_at, expires_at) VALUES ($1, $2, $3, 'sort test', $4, $5, $6)`,
			core.NewID(), []string{"hostname", "domain_suffix"}[i%2], "sort-"+strconv.Itoa(i%3)+".example", []string{"admin", "opt_out", "system"}[i%3], at, expires)
	}
	targets := []uuid.UUID{e.world.Targets[0].ID, e.world.Targets[1].ID}
	var campaigns []uuid.UUID
	for i := 0; i < 5; i++ {
		id := core.NewID()
		campaigns = append(campaigns, id)
		e.exec(`INSERT INTO measurement_campaigns (id, name, kind, status, measurement_type, target_ids, starts_at, ends_at, max_jobs, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'dns', $5, $6, $7, $8, $6, $6)`,
			id, "campaign "+strconv.Itoa(i%2), []string{"manual", "diagnostic"}[i%2], []string{"scheduled", "running", "completed"}[i%3], targets, at, later, 100+i%2)
	}
	for i := 0; i < 7; i++ {
		var completed *time.Time
		if i%3 == 0 {
			completed = &at
		}
		e.exec(`INSERT INTO measurement_jobs (id, campaign_id, node_id, target_id, measurement_type, priority, status, not_before, not_after, completed_at, results_received, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $8)`,
			core.NewID(), campaigns[i%2], e.world.Nodes[i%3].ID, targets[i%2], []string{"dns", "icmp"}[i%2], 70+i%2,
			[]string{"queued", "completed"}[i%2], at, later, completed, i%3)
	}
	for i := 0; i < 3; i++ {
		e.exec(`INSERT INTO measurement_plans (id, name, measurement_type, status, priority, created_at, updated_at) VALUES ($1, 'Sort plan', 'dns', 'draft', 50, $2, $2)`,
			core.NewID(), at)
	}
	for i := 0; i < 4; i++ {
		var country *string
		if i%2 == 0 {
			de := "DE"
			country = &de
		}
		e.exec(`INSERT INTO providers (id, slug, name, kind, country, created_at, updated_at) VALUES ($1, $2, 'Sort provider', 'isp', $3, $4, $4)`,
			core.NewID(), "sort-provider-"+strconv.Itoa(i), country, at)
	}
	for i := 0; i < 5; i++ {
		var asn *int64
		if i%2 == 1 {
			n := int64(64500 + i%2)
			asn = &n
		}
		e.exec(`INSERT INTO infrastructure_entities (id, kind, slug, name, asn, active, created_at, updated_at) VALUES ($1, 'ixp', $2, 'Sort entity', $3, $4, $5, $5)`,
			core.NewID(), "sort-entity-"+strconv.Itoa(i), asn, i%2 == 0, at)
	}
	source := e.text(`SELECT id FROM external_sources ORDER BY id LIMIT 1`)
	for i := 0; i < 4; i++ {
		var finished *time.Time
		if i%2 == 0 {
			finished = &at
		}
		e.exec(`INSERT INTO source_sync_runs (id, source_id, started_at, finished_at, status, items_seen) VALUES ($1, $2, $3, $4, $5, $6)`,
			core.NewID(), source, at, finished, []string{"running", "success"}[i%2], i%2)
	}
	// Three targets wait for review, two of them created at the same time.
	e.exec(`UPDATE targets SET status = 'pending_review', created_at = $1 WHERE id = ANY($2)`, at, targets)
	e.exec(`UPDATE targets SET status = 'pending_review' WHERE id = $1`, e.world.Targets[2].ID)
}

// expectedIDs is the order the database gives for the whole list.
func (e *env) expectedIDs(sorts httpx.Sorts, spec, from, where string, args ...any) []string {
	e.t.Helper()
	k := httpx.QueryOf(url.Values{"sort": {spec}}).Keyset(sorts)
	if where != "" {
		where = " WHERE " + where
	}
	rows, err := e.pool.Query(context.Background(), `SELECT (`+sorts.ID+`)::text`+from+where+` ORDER BY `+k.OrderBy(), args...)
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

// Every sortable list of this package, in every order and both directions:
// walking the pages gives each row once and in the order of the whole list.
func TestListSortingAndCursor(t *testing.T) {
	e := newEnv(t, withWorld())
	seedSortRows(e)
	analyst := e.signIn(auth.RoleAnalyst)
	cf := e.world.Target("cloudflare-dns").ID

	lists := []struct {
		path, idField string
		sorts         httpx.Sorts
		from, where   string
		args          []any
	}{
		{"/blocklist", "id", blockSorts, blockFrom, "", nil},
		{"/campaigns", "id", campaignSorts, campaignFrom, "", nil},
		{"/jobs", "id", jobSorts, jobFrom, "", nil},
		{"/plans", "id", planSorts, planFrom, "", nil},
		{"/providers", "id", providerSorts, providerFrom, "", nil},
		{"/entities", "id", entitySorts, entityFrom, "", nil},
		{"/discovery/runs", "id", runSorts, " FROM source_sync_runs r", "", nil},
		{"/targets", "id", targetSorts, targetFrom, "", nil},
		{"/targets/pending", "id", pendingSorts, targetFrom, "t.status = 'pending_review'", nil},
		{"/assignments", "id", assignmentSorts,
			" FROM measurement_assignments a JOIN nodes n ON n.id = a.node_id JOIN targets t ON t.id = a.target_id JOIN measurement_plans p ON p.id = a.plan_id",
			"a.active", nil},
		{"/targets/" + cf.String() + "/nodes", "assignment_id", targetNodeSorts,
			" FROM measurement_assignments a JOIN nodes n ON n.id = a.node_id JOIN measurement_plans p ON p.id = a.plan_id",
			"a.target_id = $1 AND a.active", []any{cf}},
	}
	for _, l := range lists {
		for _, spec := range append([]string{""}, l.sorts.Values()...) {
			t.Run(l.path+"?sort="+spec, func(t *testing.T) {
				want := e.expectedIDs(l.sorts, spec, l.from, l.where, l.args...)
				if len(want) < 3 {
					t.Fatalf("the fixture has %d rows, too few to page", len(want))
				}
				got := keysettest.Pages(t, func(cursor string) ([]string, string) {
					page := analyst.must(200, "GET", l.path+"?limit=2&sort="+url.QueryEscape(spec)+"&cursor="+url.QueryEscape(cursor), nil)
					var ids []string
					for _, row := range list(page) {
						ids = append(ids, row.(map[string]any)[l.idField].(string))
					}
					return ids, nextCursor(page)
				})
				keysettest.Equal(t, l.path+" "+spec, got, want)
			})
		}
		t.Run(l.path+" refuses", func(t *testing.T) {
			analyst.must(400, "GET", l.path+"?sort=password_hash", nil)
			first := l.sorts.Values()[0]
			other := l.sorts.Values()[1]
			page := analyst.must(200, "GET", l.path+"?limit=1&sort="+first, nil)
			analyst.must(400, "GET", l.path+"?limit=1&sort="+other+"&cursor="+url.QueryEscape(nextCursor(page)), nil)
		})
	}

	// Rows without a value come last in both directions.
	for _, spec := range []string{"expires_at", "-expires_at"} {
		rows := list(analyst.must(200, "GET", "/blocklist?limit=200&sort="+spec, nil))
		seenNull := false
		for _, row := range rows {
			isNull := row.(map[string]any)["expires_at"] == nil
			if seenNull && !isNull {
				t.Fatalf("sort %s: a row with expiry after one without", spec)
			}
			seenNull = seenNull || isNull
		}
		if !seenNull {
			t.Fatalf("sort %s: the fixture has no entry without expiry", spec)
		}
	}
}
