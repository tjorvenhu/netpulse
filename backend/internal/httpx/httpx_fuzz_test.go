package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Fuzz tests of the request parsing shared by the public and the admin API:
// JSON bodies, list cursors and query parameters. go test runs the seeds
// only; .github/workflows/fuzz.yml runs the fuzzers on a schedule.

func FuzzDecode(f *testing.F) {
	for _, s := range []string{`{"kind":"cidr","value":"192.0.2.0/24"}`, `{}`, ``, ` `, `null`, `{"a":1}{"a":2}`, `{"a":1} ]`, `{"a":1} }`,
		`{"a":1}   `, `{"a":"\ud800"}`, `{"a":1,"a":2}`, `[1]`, `{"value":12}`, "{\"value\":\"x\"}\n", `{"value":"x"`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		r := httptest.NewRequest(http.MethodPost, "/v1/blocklist", bytes.NewReader(body))
		w := httptest.NewRecorder()
		var dst struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		}
		err := Decode(w, r, &dst)
		if err != nil {
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("Decode(%q) returned %T %v, want *Error", body, err, err)
			}
			return
		}
		// What is accepted is exactly one JSON value of at most 1 MiB.
		if len(body) > MaxBodyBytes || !json.Valid(body) {
			t.Fatalf("Decode accepted %q", body)
		}
	})
}

func FuzzCursor(f *testing.F) {
	f.Add(EncodeCursor("2026-12-04T12:00:00Z", "0193a2b4-0000-7000-8000-000000000000"), "x", int64(0))
	f.Add(EncodeCursor(int64(-1), "a"), "", int64(1<<62))
	f.Add("W10", "", int64(0))
	f.Add("WyJhIiwgMSwgM10", "", int64(0))
	f.Add(strings.Repeat("A", 1025), "", int64(0))
	f.Add("!!", "", int64(0))
	f.Fuzz(func(t *testing.T, cursor, s string, n int64) {
		var gotS string
		var gotN int64
		if err := DecodeCursor(cursor, &gotS, &gotN); err != nil {
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("DecodeCursor(%q) returned %T %v", cursor, err, err)
			}
		} else if len(cursor) > 1024 {
			t.Fatalf("cursor of %d characters accepted", len(cursor))
		}
		// What EncodeCursor writes, DecodeCursor reads back.
		c := EncodeCursor(s, n)
		if len(c) > 1024 {
			return
		}
		gotS, gotN = "", 0
		if err := DecodeCursor(c, &gotS, &gotN); err != nil {
			t.Fatalf("cursor of (%q, %d) does not decode: %v", s, n, err)
		}
		// Invalid UTF-8 comes back as JSON writes it: one U+FFFD per byte.
		var want string
		b, _ := json.Marshal(s)
		_ = json.Unmarshal(b, &want)
		if gotN != n || gotS != want {
			t.Fatalf("cursor of (%q, %d) decodes to (%q, %d)", s, n, gotS, gotN)
		}
	})
}

func FuzzQuery(f *testing.F) {
	for _, s := range []string{"sort=-name&limit=50&range=24h", "from=2026-12-01T00:00:00Z&to=2026-12-04T00:00:00Z", "from=2026-12-05T00:00:00Z",
		"to=2026-12-01T00:00:00Z", "from=2026-08-01T00:00:00Z", "range=1y", "asn=AS13335,15169&country=de,AT,x&id=0193a2b4-0000-7000-8000-000000000000",
		"limit=-1", "limit=99999999999999999999", "sort=--name", "sort=", "status=a,,b&status=c", "online=YES", "from=2026-12-04T11:59:59.999999999Z"} {
		f.Add(s)
	}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	sorts := map[string]string{"name": "n.name", "seen": "n.last_seen_at"}
	f.Fuzz(func(t *testing.T, raw string) {
		v, err := url.ParseQuery(raw)
		if err != nil {
			return
		}
		q := QueryOf(v)
		limit, _ := q.Page()
		if limit < 1 || limit > MaxLimit {
			t.Fatalf("limit %d", limit)
		}
		field, expr, _ := q.Sort("-seen", sorts)
		if sorts[field] != expr || expr == "" {
			t.Fatalf("sort field %q, expression %q", field, expr)
		}
		for _, s := range q.Strings("status") {
			if s == "" || strings.Contains(s, ",") || s != strings.TrimSpace(s) {
				t.Fatalf("list value %q", s)
			}
		}
		if len(q.Strings("status")) > MaxListValues {
			t.Fatal("too many list values")
		}
		for _, c := range q.Countries("country") {
			if len(c) != 2 || c != strings.ToUpper(c) {
				t.Fatalf("country %q", c)
			}
		}
		for _, n := range q.Int64s("asn", 1, 4294967295) {
			if n < 1 || n > 4294967295 {
				t.Fatalf("asn %d", n)
			}
		}
		before := q.Err()
		tr := q.Range(now, "24h")
		if tr.To.After(now.Add(time.Minute)) || !tr.From.Before(tr.To) || tr.Span() > 90*24*time.Hour {
			t.Fatalf("range %v .. %v (%s)", tr.From, tr.To, tr.Label)
		}
		covered := false
		for _, r := range Ranges {
			if r.Label == tr.Label {
				covered = tr.Span() <= r.Span
			}
		}
		if !covered {
			t.Fatalf("range %v .. %v labelled %q", tr.From, tr.To, tr.Label)
		}
		if before == nil && q.Err() == nil && strings.TrimSpace(v.Get("to")) != "" && strings.TrimSpace(v.Get("from")) == "" {
			t.Fatal("to without from accepted")
		}
	})
}
