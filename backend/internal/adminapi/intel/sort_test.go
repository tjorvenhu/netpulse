package intel

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/keysettest"
)

// seedSortRows writes rows with repeated keys and missing values into every
// table whose list sorts on request.
func seedSortRows(e *env) {
	e.t.Helper()
	base := e.now.Add(-48 * time.Hour)
	at := func(i int) time.Time { return base.Add(time.Duration(i%4) * time.Hour) }
	id := func() uuid.UUID { v, _ := uuid.NewV7(); return v }

	group := id()
	e.exec(`INSERT INTO node_groups (id, slug, name) VALUES ($1, 'sort-group', 'Sort group')`, group)
	provider := id()
	e.exec(`INSERT INTO providers (id, slug, name) VALUES ($1, 'sortprov', 'Sort provider')`, provider)
	provider2 := id()
	e.exec(`INSERT INTO providers (id, slug, name) VALUES ($1, 'another', 'Another provider')`, provider2)

	var releases []uuid.UUID
	for i := 0; i < 9; i++ {
		var resolved, closed, started *time.Time
		if i%3 != 0 {
			t := at(i).Add(time.Hour)
			resolved, closed, started = &t, &t, &t
		}
		var deviation *float64
		if i%4 != 0 {
			d := float64(i%3) * 1.5
			deviation = &d
		}
		e.exec(`INSERT INTO incidents (id, public_id, title, category, status, severity, confidence, started_at, detected_at, resolved_at,
			nodes_affected, nodes_observing, asns_affected) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8, $9, $10, $10, $10)`,
			id(), fmt.Sprintf("NP-SORT-%02d", i), []string{"b", "a", "c"}[i%3], []string{"packet_loss", "isp_outage"}[i%2],
			incidentStatuses[i%len(incidentStatuses)], severities[i%3], float32(i%2)/2, at(i), resolved, i%3)
		e.exec(`INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, scope_type, scope_id, severity, status, closed_at,
			deviation, nodes_affected, nodes_observing, asns_affected, fingerprint) VALUES ($1, $2, $2, $2, $3, $4, 'x', $5, $6, $7, $8, $9, $9, $9, $10)`,
			id(), at(i), []string{"loss", "unreachable"}[i%2], []string{"target", "asn", "global"}[i%3], severities[i%5],
			anomalyStatuses[i%3], closed, deviation, i%2, fmt.Sprintf("fp-%d", i))
		e.exec(`INSERT INTO external_status_events (id, provider_id, external_id, title, status, impact, started_at, resolved_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			id(), []uuid.UUID{provider, provider2}[i%2], fmt.Sprintf("ext-%d", i), []string{"b", "a"}[i%2], []string{"resolved", "investigating"}[i%2],
			[]string{"minor", "major", ""}[i%3], started, resolved, at(i))
		rel := id()
		releases = append(releases, rel)
		e.exec(`INSERT INTO agent_releases (id, version, channel, min_protocol, released_at, status, created_at) VALUES ($1, $2, $3, $4, $5, $6, $5)`,
			rel, fmt.Sprintf("0.%d.0", i), releaseChannels[i%3], 1+i%2, at(i), []string{"available", "withdrawn"}[i%2])
		var g *uuid.UUID
		if i%2 == 0 {
			g = &group
		}
		e.exec(`INSERT INTO agent_rollouts (id, release_id, group_id, status, percent, max_failure_pct, started_at, finished_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			id(), releases[i/2], g, rolloutStatuses[i%len(rolloutStatuses)], (i%3)*25, 10, started, resolved, at(i))
		e.exec(`INSERT INTO routing_watchlist (id, prefix, label, origin, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)`,
			id(), []string{"192.0.2.0/24", "10.0.0.0/8", "198.51.100.0/24", "2001:db8::/32", "10.1.0.0/16", "203.0.113.0/24", "2001:db8:1::/48", "10.2.0.0/16", "100.64.0.0/10"}[i],
			[]string{"b", "a", ""}[i%3], []string{"auto", "manual"}[i%2], at(i))
	}
}

// Every sortable list, every order in both directions, pages of two: the walk
// gives every row once and in the order the database gives for the whole
// list.
func TestListSortingAndCursor(t *testing.T) {
	e := newEnv(t)
	seedSortRows(e)
	lists := []struct {
		path, table string
		sorts       httpx.Sorts
		from        string
	}{
		{"/incidents", "incidents i", incidentSorts, ""},
		{"/anomalies", "anomalies a", anomalySorts, ""},
		{"/external-status", "external_status_events e", externalSorts, " JOIN providers p ON p.id = e.provider_id"},
		{"/releases", "agent_releases r", releaseSorts, ""},
		{"/rollouts", "agent_rollouts o", rolloutSorts, " JOIN agent_releases r ON r.id = o.release_id LEFT JOIN node_groups g ON g.id = o.group_id"},
		{"/routing/watchlist", "routing_watchlist w", watchSorts, ""},
	}
	for _, l := range lists {
		values := append([]string{""}, l.sorts.Values()...)
		for _, spec := range values {
			t.Run(l.path+"?sort="+spec, func(t *testing.T) {
				k := httpx.QueryOf(url.Values{"sort": {spec}}).Keyset(l.sorts)
				want := e.ids(`SELECT ` + l.sorts.ID + `::text FROM ` + l.table + l.from + ` ORDER BY ` + k.OrderBy())
				if len(want) < 9 {
					t.Fatalf("fixture has %d rows", len(want))
				}
				got := keysettest.Pages(t, func(cursor string) ([]string, string) {
					v := url.Values{"limit": {"2"}}
					if spec != "" {
						v.Set("sort", spec)
					}
					if cursor != "" {
						v.Set("cursor", cursor)
					}
					out := e.analyst.must(http.StatusOK, http.MethodGet, l.path+"?"+v.Encode(), nil)
					var ids []string
					for _, row := range list(out) {
						ids = append(ids, obj(row)["id"].(string))
					}
					return ids, nextCursor(out)
				})
				keysettest.Equal(t, l.path+" "+spec, got, want)
			})
		}
		t.Run(l.path+" refuses", func(t *testing.T) {
			e.analyst.must(http.StatusBadRequest, http.MethodGet, l.path+"?sort="+url.QueryEscape("id;DROP TABLE incidents"), nil)
			e.analyst.must(http.StatusBadRequest, http.MethodGet, l.path+"?sort=password_hash", nil)
			first := e.analyst.must(http.StatusOK, http.MethodGet, l.path+"?limit=1&sort="+l.sorts.Default, nil)
			other := "-" + strings.TrimPrefix(l.sorts.Default, "-")
			if strings.HasPrefix(l.sorts.Default, "-") {
				other = strings.TrimPrefix(l.sorts.Default, "-")
			}
			e.analyst.must(http.StatusBadRequest, http.MethodGet, l.path+"?limit=1&sort="+other+"&cursor="+url.QueryEscape(nextCursor(first)), nil)
		})
	}

	// The ranks, not the alphabet: critical comes first under -severity.
	out := e.analyst.must(http.StatusOK, http.MethodGet, "/incidents?sort=-severity&limit=1", nil)
	if got := obj(list(out)[0])["severity"]; got != "moderate" {
		t.Fatalf("-severity starts with %v, want the highest seeded rank (moderate)", got)
	}
	// A watchlist cursor whose prefix is not one is refused, not a 500.
	bad := httpx.EncodeCursor("prefix", "not a prefix", uuid.New())
	e.analyst.must(http.StatusBadRequest, http.MethodGet, "/routing/watchlist?cursor="+url.QueryEscape(bad), nil)
}

func (e *env) ids(sql string) []string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), sql)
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
