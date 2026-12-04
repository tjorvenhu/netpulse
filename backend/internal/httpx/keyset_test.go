package httpx_test

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/keysettest"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

var testSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":    {Expr: "r.name", Kind: httpx.KeyText},
		"at":      {Expr: "r.at", Kind: httpx.KeyTime},
		"score":   {Expr: "r.score", Kind: httpx.KeyFloat, Nullable: true},
		"count":   {Expr: "r.count", Kind: httpx.KeyInt, Nullable: true},
		"enabled": {Expr: "r.enabled", Kind: httpx.KeyBool},
	},
	Default: "-at",
	ID:      "r.id",
	IDKind:  httpx.KeyUUID,
}

// conds mirrors the condition builders of the API packages.
type conds struct {
	parts []string
	args  []any
}

func (c *conds) add(cond string, args ...any) {
	for _, a := range args {
		c.args = append(c.args, a)
		cond = strings.Replace(cond, "?", "$"+strconv.Itoa(len(c.args)), 1)
	}
	c.parts = append(c.parts, cond)
}

func TestKeysetParsing(t *testing.T) {
	cases := []struct {
		sort, field, order string
		desc, fails        bool
	}{
		{"", "at", "r.at DESC, r.id DESC", true, false},
		{"name", "name", "r.name ASC, r.id ASC", false, false},
		{"-score", "score", "r.score DESC NULLS LAST, r.id DESC", true, false},
		{"count", "count", "r.count ASC NULLS LAST, r.id ASC", false, false},
		{"password_hash", "at", "r.at DESC, r.id DESC", true, true},
		{"-r.name; DROP TABLE r", "at", "r.at DESC, r.id DESC", true, true},
	}
	for _, c := range cases {
		t.Run(c.sort, func(t *testing.T) {
			q := httpx.QueryOf(url.Values{"sort": {c.sort}})
			k := q.Keyset(testSorts)
			if (q.Err() != nil) != c.fails {
				t.Fatalf("error %v, want failure %v", q.Err(), c.fails)
			}
			if k.Field != c.field || k.Desc != c.desc || k.OrderBy() != c.order {
				t.Fatalf("got %s %v %q", k.Field, k.Desc, k.OrderBy())
			}
		})
	}
	if got := strings.Join(testSorts.Values(), ","); got != "at,-at,count,-count,enabled,-enabled,name,-name,score,-score" {
		t.Fatalf("values: %s", got)
	}
}

func TestKeysetCursorRejectsOtherOrders(t *testing.T) {
	asc := httpx.QueryOf(url.Values{"sort": {"name"}}).Keyset(testSorts)
	desc := httpx.QueryOf(url.Values{"sort": {"-name"}}).Keyset(testSorts)
	score := httpx.QueryOf(url.Values{"sort": {"score"}}).Keyset(testSorts)
	name := "x"
	key := &name
	cur := asc.Cursor(&key, uuid.New())
	var nilScore *float64
	nullCur := score.Cursor(&nilScore, uuid.New())

	cases := []struct {
		name   string
		k      httpx.Keyset
		cursor string
		ok     bool
	}{
		{"same order", asc, cur, true},
		{"other direction", desc, cur, false},
		{"other field", score, cur, false},
		{"null key of a nullable field", score, nullCur, true},
		{"garbage", asc, "not-a-cursor", false},
		{"wrong id type", asc, httpx.EncodeCursor("name", "x", 12), false},
		{"null key of a field without nulls", asc, httpx.EncodeCursor("name", nil, uuid.New()), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got conds
			err := c.k.After(c.cursor, got.add)
			var he *httpx.Error
			if c.ok != (err == nil) || (err != nil && !errors.As(err, &he)) {
				t.Fatalf("err = %v, want ok %v", err, c.ok)
			}
		})
	}
}

type keysetRow struct {
	id      uuid.UUID
	name    string
	at      time.Time
	score   *float64
	count   *int64
	enabled bool
}

// Every order, both directions, small pages: the walk gives every row once
// and in the order PostgreSQL gives for the whole table.
func TestKeysetWalksEveryOrder(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE r (id uuid PRIMARY KEY, name text NOT NULL, at timestamptz NOT NULL,
		score double precision, count bigint, enabled boolean NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 3, 1, 12, 0, 0, 123456000, time.UTC)
	var rows []keysetRow
	for i := 0; i < 23; i++ {
		id, _ := uuid.NewV7()
		r := keysetRow{id: id, name: []string{"alpha", "beta", "gamma"}[i%3], at: base.Add(time.Duration(i%5) * time.Microsecond), enabled: i%2 == 0}
		if i%4 != 0 {
			s := float64(i%3) / 3
			r.score = &s
		}
		if i%3 != 0 {
			n := int64(i % 4)
			r.count = &n
		}
		rows = append(rows, r)
		if _, err := pool.Exec(ctx, `INSERT INTO r VALUES ($1, $2, $3, $4, $5, $6)`, r.id, r.name, r.at, r.score, r.count, r.enabled); err != nil {
			t.Fatal(err)
		}
	}

	for _, spec := range testSorts.Values() {
		t.Run(spec, func(t *testing.T) {
			full := httpx.QueryOf(url.Values{"sort": {spec}}).Keyset(testSorts)
			want := idsOf(t, pool, `SELECT r.id FROM r ORDER BY `+full.OrderBy())
			if len(want) != len(rows) {
				t.Fatalf("expected all %d rows, got %d", len(rows), len(want))
			}
			for _, limit := range []int{1, 2, 5, 50} {
				got := keysettest.Pages(t, func(cursor string) ([]string, string) {
					q := httpx.QueryOf(url.Values{"sort": {spec}})
					k := q.Keyset(testSorts)
					c := &conds{}
					if cursor != "" {
						if err := k.After(cursor, c.add); err != nil {
							t.Fatal(err)
						}
					}
					where := ""
					if len(c.parts) > 0 {
						where = " WHERE " + strings.Join(c.parts, " AND ")
					}
					c.args = append(c.args, limit+1)
					res, err := pool.Query(ctx, `SELECT r.id, `+k.Expr()+` FROM r`+where+` ORDER BY `+k.OrderBy()+
						` LIMIT $`+strconv.Itoa(len(c.args)), c.args...)
					if err != nil {
						t.Fatal(err)
					}
					defer res.Close()
					var ids []string
					var keys []any
					var last uuid.UUID
					for res.Next() {
						key := k.NewKey()
						if err := res.Scan(&last, key); err != nil {
							t.Fatal(err)
						}
						ids, keys = append(ids, last.String()), append(keys, key)
					}
					if err := res.Err(); err != nil {
						t.Fatal(err)
					}
					if len(ids) > limit {
						lastID := uuid.MustParse(ids[limit-1])
						return ids[:limit], k.Cursor(keys[limit-1], lastID)
					}
					return ids, ""
				})
				keysettest.Equal(t, spec+" limit "+strconv.Itoa(limit), got, want)
			}
		})
	}

	// The order of the database is the one the contract describes: rows
	// without a value last in both directions.
	full := httpx.QueryOf(url.Values{"sort": {"-score"}}).Keyset(testSorts)
	got := idsOf(t, pool, `SELECT r.id FROM r ORDER BY `+full.OrderBy())
	sorted := append([]keysetRow(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if (a.score == nil) != (b.score == nil) {
			return b.score == nil
		}
		if a.score != nil && *a.score != *b.score {
			return *a.score > *b.score
		}
		return a.id.String() > b.id.String()
	})
	want := make([]string, len(sorted))
	for i, r := range sorted {
		want[i] = r.id.String()
	}
	keysettest.Equal(t, "-score", got, want)
}

func idsOf(t *testing.T, pool *pgxpool.Pool, sql string) []string {
	t.Helper()
	res, err := pool.Query(context.Background(), sql)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	var out []string
	for res.Next() {
		var id uuid.UUID
		if err := res.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id.String())
	}
	if err := res.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
