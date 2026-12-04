package publicapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/keysettest"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type listPage struct {
	Data []map[string]any `json:"data"`
	Page *contract.Page   `json:"page"`
}

func fetchPage(t *testing.T, h http.Handler, target string) listPage {
	t.Helper()
	rec := request(h, target)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", target, rec.Code, rec.Body.String())
	}
	var p listPage
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	return p
}

// rowID is the identity of a row of each list.
func rowID(row map[string]any) string {
	for _, k := range []string{"id", "target_id", "asn"} {
		if v, ok := row[k]; ok {
			return fmt.Sprint(v)
		}
	}
	return ""
}

// ordered checks that a numeric or time field never goes against the order,
// with rows without a value last. Text fields are not checked here: the
// database collation decides their order.
func ordered(t *testing.T, name string, rows []map[string]any, field string, desc bool, key func(map[string]any) (float64, bool)) {
	t.Helper()
	if key == nil {
		return
	}
	seenMissing := false
	var last float64
	first := true
	for i, r := range rows {
		v, ok := key(r)
		if !ok {
			seenMissing = true
			continue
		}
		if seenMissing {
			t.Fatalf("%s: row %d has a %s after rows without one", name, i, field)
		}
		if !first && ((desc && v > last) || (!desc && v < last)) {
			t.Fatalf("%s: row %d breaks the order of %s (%v after %v)", name, i, field, v, last)
		}
		last, first = v, false
	}
}

func numberKey(field string) func(map[string]any) (float64, bool) {
	return func(r map[string]any) (float64, bool) {
		v, ok := r[field].(float64)
		return v, ok
	}
}

func timeKey(field string) func(map[string]any) (float64, bool) {
	return func(r map[string]any) (float64, bool) {
		s, ok := r[field].(string)
		if !ok {
			return 0, false
		}
		ts, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return 0, false
		}
		return float64(ts.UnixMicro()), true
	}
}

func severityKey(r map[string]any) (float64, bool) {
	s, _ := r["severity"].(string)
	return float64(severityRank(s)), severityRank(s) >= 0
}

type keyFuncs = map[string]func(map[string]any) (float64, bool)

// checkSorts walks every order of a list in both directions with pages of
// two rows and compares the walk with one page of all rows. It also checks
// that a bad sort and a cursor of another order are refused.
func checkSorts(t *testing.T, h http.Handler, listPath string, sorts httpx.Sorts, keys keyFuncs) {
	t.Helper()
	for _, spec := range sorts.Values() {
		name := listPath + "?sort=" + spec
		t.Run(name, func(t *testing.T) {
			base := path(listPath) + "?sort=" + url.QueryEscape(spec)
			all := fetchPage(t, h, base+"&limit=200")
			if all.Page != nil && all.Page.NextCursor != nil {
				t.Fatalf("the fixture outgrew one page of 200")
			}
			if len(all.Data) < 3 {
				t.Fatalf("the fixture has %d rows, too few to test an order", len(all.Data))
			}
			want := make([]string, len(all.Data))
			for i, r := range all.Data {
				want[i] = rowID(r)
			}
			field := strings.TrimPrefix(spec, "-")
			ordered(t, name, all.Data, field, strings.HasPrefix(spec, "-"), keys[field])
			got := keysettest.Pages(t, func(cursor string) ([]string, string) {
				target := base + "&limit=2"
				if cursor != "" {
					target += "&cursor=" + url.QueryEscape(cursor)
				}
				p := fetchPage(t, h, target)
				ids := make([]string, len(p.Data))
				for i, r := range p.Data {
					ids[i] = rowID(r)
				}
				next := ""
				if p.Page != nil && p.Page.NextCursor != nil {
					next = *p.Page.NextCursor
				}
				return ids, next
			})
			keysettest.Equal(t, name, got, want)
		})
	}
	t.Run(listPath+" refuses", func(t *testing.T) {
		p := problem(t, h, http.StatusBadRequest, path(listPath)+"?sort=password_hash")
		if len(p.Errors) == 0 || p.Errors[0].Field != "sort" {
			t.Fatalf("bad sort: %+v", p)
		}
		first := fetchPage(t, h, path(listPath)+"?limit=1")
		if first.Page == nil || first.Page.NextCursor == nil {
			t.Fatal("no second page in the fixture")
		}
		other := sorts.Default
		if strings.HasPrefix(other, "-") {
			other = strings.TrimPrefix(other, "-")
		} else {
			other = "-" + other
		}
		problem(t, h, http.StatusBadRequest, path(listPath)+"?sort="+url.QueryEscape(other)+"&cursor="+url.QueryEscape(*first.Page.NextCursor))
	})
}

func testSorting(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	checkSorts(t, h, "/incidents", incidentSorts, keyFuncs{
		"started_at": timeKey("started_at"), "updated_at": timeKey("updated_at"), "resolved_at": timeKey("resolved_at"),
		"severity": severityKey, "nodes_affected": numberKey("nodes_affected"), "asns_affected": numberKey("asns_affected")})
	checkSorts(t, h, "/networks", networkSortDoc, keyFuncs{"asn": numberKey("asn"),
		"prefixes_v4": numberKey("prefixes_v4"), "prefixes_v6": numberKey("prefixes_v6")})
	checkSorts(t, h, "/dns", targetSorts, nil)

	t.Run("explore documents its orders", func(t *testing.T) {
		if len(exploreSortValues) != len(exploreSorts) {
			t.Fatalf("exploreSortValues %v does not match exploreSorts", exploreSortValues)
		}
		for _, v := range exploreSortValues {
			if _, ok := exploreSorts[v]; !ok {
				t.Fatalf("documented sort %q is not accepted", v)
			}
		}
	})
}

// The fixture world has one IXP and one service. These lists get their own
// databases with rows that share names and lack countries, providers and AS
// numbers.
func TestPublicSortingRegistry(t *testing.T) {
	pool, ch := testdb.Postgres(t), testdb.ClickHouse(t)
	ctx := context.Background()
	provA, provB := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO providers (id, slug, name) VALUES ($1, 'zeta', 'Zeta'), ($2, 'alpha', 'Alpha')`, provA, provB); err != nil {
		t.Fatal(err)
	}
	ixps := []struct {
		name, city string
		country    *string
		asn        *int64
		provider   *uuid.UUID
	}{
		{"Example-IX", "Berlin", ptr("DE"), ptr(int64(64500)), &provA},
		{"Example-IX", "Amsterdam", ptr("NL"), nil, nil},
		{"Beta-IX", "Berlin", nil, ptr(int64(64500)), &provB},
		{"Alpha-IX", "Zurich", ptr("CH"), ptr(int64(64501)), nil},
		{"Gamma-IX", "Amsterdam", ptr("NL"), nil, &provA},
	}
	for i, x := range ixps {
		if _, err := pool.Exec(ctx, `INSERT INTO infrastructure_entities (id, kind, slug, name, asn, country, city, provider_id)
			VALUES ($1, 'ixp', $2, $3, $4, $5, $6, $7)`, uuid.Must(uuid.NewV7()), fmt.Sprintf("ix-%d", i), x.name, x.asn, x.country, x.city, x.provider); err != nil {
			t.Fatal(err)
		}
	}
	services := []struct {
		name, category string
		country        *string
		provider       *uuid.UUID
	}{
		{"Mail", "service", ptr("DE"), &provA},
		{"Mail", "cdn", nil, nil},
		{"Video", "service", ptr("US"), &provB},
		{"Clock", "ntp", ptr("DE"), nil},
		{"Assets", "cdn", nil, &provA},
	}
	for i, x := range services {
		if _, err := pool.Exec(ctx, `INSERT INTO targets (id, slug, name, category, host, country, provider_id, protocols, status, approval_basis, enabled)
			VALUES ($1, $2, $3, $4, $5, $6, $7, '{ping}', 'approved', 'operator_documented', true)`,
			uuid.Must(uuid.NewV7()), fmt.Sprintf("svc-%d", i), x.name, x.category, fmt.Sprintf("svc%d.example", i), x.country, x.provider); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	a := New(Deps{Pool: pool, CH: ch, Clock: func() time.Time { return now }, Options: Options{
		PublicURL: "https://netpulse.example", AnonRatePerMin: 1_000_000, MinGroup: 2}})
	mux := http.NewServeMux()
	a.Mount(mux)
	t.Cleanup(a.d.Broker.Close)
	checkSorts(t, mux, "/ixps", ixpSorts, keyFuncs{"asn": numberKey("asn")})
	checkSorts(t, mux, "/services", targetSorts, nil)
}

func ptr[T any](v T) *T { return &v }
