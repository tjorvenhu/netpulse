package httpx

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Pagination bounds of the contract.
const (
	DefaultLimit = 50
	MaxLimit     = 200
	// MaxListValues bounds the values of one repeated filter parameter.
	MaxListValues = 100
)

// Query parses query parameters and collects all errors, so that one response
// names every invalid parameter. Check Err after reading.
type Query struct {
	v    url.Values
	errs []contract.ProblemField
}

// Q starts parsing the query of r.
func Q(r *http.Request) *Query { return &Query{v: r.URL.Query()} }

// QueryOf parses raw values (for tests and internal calls).
func QueryOf(v url.Values) *Query { return &Query{v: v} }

// Fail records an error for a parameter.
func (q *Query) Fail(field, message string) {
	q.errs = append(q.errs, contract.ProblemField{Field: field, Message: message})
}

// Err returns a validation error if any parameter was invalid.
func (q *Query) Err() error {
	if len(q.errs) == 0 {
		return nil
	}
	return Validation("One or more query parameters are invalid.", q.errs...)
}

// Has reports whether the parameter is present and not empty.
func (q *Query) Has(name string) bool { return strings.TrimSpace(q.v.Get(name)) != "" }

// String returns the trimmed value, at most 200 characters.
func (q *Query) String(name string) string {
	s := strings.TrimSpace(q.v.Get(name))
	if len(s) > 200 {
		q.Fail(name, "must be at most 200 characters")
		return ""
	}
	return s
}

// Strings returns all values of a parameter that may be repeated or comma
// separated.
func (q *Query) Strings(name string) []string {
	var out []string
	for _, raw := range q.v[name] {
		for _, part := range strings.Split(raw, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	if len(out) > MaxListValues {
		q.Fail(name, fmt.Sprintf("accepts at most %d values", MaxListValues))
		return nil
	}
	return out
}

// Int returns an integer within [min, max], or def when absent.
func (q *Query) Int(name string, def, min, max int) int {
	s := strings.TrimSpace(q.v.Get(name))
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < min || n > max {
		q.Fail(name, fmt.Sprintf("must be an integer between %d and %d", min, max))
		return def
	}
	return n
}

// Int64s returns the integer values of a list parameter.
func (q *Query) Int64s(name string, min, max int64) []int64 {
	var out []int64
	for _, s := range q.Strings(name) {
		n, err := strconv.ParseInt(strings.TrimPrefix(strings.ToUpper(s), "AS"), 10, 64)
		if err != nil || n < min || n > max {
			q.Fail(name, fmt.Sprintf("must contain integers between %d and %d", min, max))
			return nil
		}
		out = append(out, n)
	}
	return out
}

// Bool returns nil when absent.
func (q *Query) Bool(name string) *bool {
	s := strings.ToLower(strings.TrimSpace(q.v.Get(name)))
	switch s {
	case "":
		return nil
	case "true", "1", "yes":
		b := true
		return &b
	case "false", "0", "no":
		b := false
		return &b
	}
	q.Fail(name, "must be true or false")
	return nil
}

// Enum returns the value if it is allowed, def when absent.
func (q *Query) Enum(name, def string, allowed ...string) string {
	s := strings.TrimSpace(q.v.Get(name))
	if s == "" {
		return def
	}
	for _, a := range allowed {
		if s == a {
			return s
		}
	}
	q.Fail(name, "must be one of: "+strings.Join(allowed, ", "))
	return def
}

// Enums returns the values of a list parameter, all of which must be allowed.
func (q *Query) Enums(name string, allowed ...string) []string {
	vals := q.Strings(name)
	ok := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		ok[a] = true
	}
	for _, v := range vals {
		if !ok[v] {
			q.Fail(name, "must be one of: "+strings.Join(allowed, ", "))
			return nil
		}
	}
	return vals
}

// Countries returns upper-cased ISO 3166-1 alpha-2 codes.
func (q *Query) Countries(name string) []string {
	vals := q.Strings(name)
	for i, v := range vals {
		v = strings.ToUpper(v)
		if len(v) != 2 || v[0] < 'A' || v[0] > 'Z' || v[1] < 'A' || v[1] > 'Z' {
			q.Fail(name, "must contain ISO 3166-1 alpha-2 country codes")
			return nil
		}
		vals[i] = v
	}
	return vals
}

// Time returns an RFC 3339 timestamp, nil when absent.
func (q *Query) Time(name string) *time.Time {
	s := strings.TrimSpace(q.v.Get(name))
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		q.Fail(name, "must be an RFC 3339 timestamp")
		return nil
	}
	t = t.UTC()
	return &t
}

// UUID returns a UUID, nil when absent.
func (q *Query) UUID(name string) *uuid.UUID {
	s := strings.TrimSpace(q.v.Get(name))
	if s == "" {
		return nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		q.Fail(name, "must be a UUID")
		return nil
	}
	return &id
}

// UUIDs returns the UUID values of a list parameter.
func (q *Query) UUIDs(name string) []uuid.UUID {
	var out []uuid.UUID
	for _, s := range q.Strings(name) {
		id, err := uuid.Parse(s)
		if err != nil {
			q.Fail(name, "must contain UUIDs")
			return nil
		}
		out = append(out, id)
	}
	return out
}

// Page returns limit and cursor of a list request.
func (q *Query) Page() (limit int, cursor string) {
	return q.Int("limit", DefaultLimit, 1, MaxLimit), strings.TrimSpace(q.v.Get("cursor"))
}

// Sort resolves ?sort=field or ?sort=-field against a whitelist that maps the
// public field name to a SQL expression. Only whitelisted expressions are
// ever returned, so the result is safe to place in ORDER BY.
func (q *Query) Sort(def string, allowed map[string]string) (field, expr string, desc bool) {
	s := strings.TrimSpace(q.v.Get("sort"))
	if s == "" {
		s = def
	}
	desc = strings.HasPrefix(s, "-")
	field = strings.TrimPrefix(s, "-")
	expr, ok := allowed[field]
	if !ok {
		names := make([]string, 0, len(allowed))
		for k := range allowed {
			names = append(names, k)
		}
		sort.Strings(names)
		q.Fail("sort", "must be one of: "+strings.Join(names, ", ")+" (prefix with - for descending)")
		desc = strings.HasPrefix(def, "-")
		field = strings.TrimPrefix(def, "-")
		expr = allowed[field]
	}
	return field, expr, desc
}

// Ranges of the contract, in ascending order.
var Ranges = []struct {
	Label string
	Span  time.Duration
}{
	{"1h", time.Hour}, {"6h", 6 * time.Hour}, {"24h", 24 * time.Hour},
	{"7d", 7 * 24 * time.Hour}, {"30d", 30 * 24 * time.Hour}, {"90d", 90 * 24 * time.Hour},
}

// TimeRange is a resolved ?range= or ?from=&to= window. Label is the contract
// range that covers the window.
type TimeRange struct {
	From, To time.Time
	Label    string
}

// Span returns To - From.
func (t TimeRange) Span() time.Duration { return t.To.Sub(t.From) }

// Range resolves the time window of a request. def is the range used when
// nothing is given. Windows longer than 90 days or ending in the future are
// rejected.
func (q *Query) Range(now time.Time, def string) TimeRange {
	now = now.UTC()
	from, to := q.Time("from"), q.Time("to")
	if from != nil || to != nil {
		if from == nil {
			q.Fail("from", "is required when to is given")
			from = &now
		}
		end := now
		if to != nil {
			end = *to
		}
		if end.After(now.Add(time.Minute)) {
			end = now
		}
		span := end.Sub(*from)
		if span <= 0 {
			q.Fail("from", "must be before to")
			return TimeRange{From: now.Add(-time.Hour), To: now, Label: "1h"}
		}
		if span > Ranges[len(Ranges)-1].Span {
			q.Fail("from", "the window may span at most 90 days")
			return TimeRange{From: now.Add(-time.Hour), To: now, Label: "1h"}
		}
		label := Ranges[len(Ranges)-1].Label
		for _, r := range Ranges {
			if span <= r.Span {
				label = r.Label
				break
			}
		}
		return TimeRange{From: *from, To: end, Label: label}
	}
	labels := make([]string, len(Ranges))
	for i, r := range Ranges {
		labels[i] = r.Label
	}
	label := q.Enum("range", def, labels...)
	for _, r := range Ranges {
		if r.Label == label {
			return TimeRange{From: now.Add(-r.Span), To: now, Label: label}
		}
	}
	return TimeRange{From: now.Add(-time.Hour), To: now, Label: "1h"}
}

// EncodeCursor packs the sort key of the last row of a page into an opaque
// cursor. The values are only ever used as SQL parameters.
func EncodeCursor(vals ...any) string {
	b, err := json.Marshal(vals)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor unpacks a cursor into dst (pointers, in the order of
// EncodeCursor). A malformed cursor is a validation error.
func DecodeCursor(cursor string, dst ...any) error {
	bad := Validation("The cursor is not valid.", Field("cursor", "must be a next_cursor value returned by this endpoint"))
	if len(cursor) > 1024 {
		return bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return bad
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil || len(parts) != len(dst) {
		return bad
	}
	for i, p := range parts {
		if err := json.Unmarshal(p, dst[i]); err != nil {
			return bad
		}
	}
	return nil
}

// NextPage builds the page block: pass the cursor of the last returned row
// when more rows exist, "" otherwise.
func NextPage(limit int, next string, total *int64) contract.Page {
	p := contract.Page{Limit: limit, Total: total}
	if next != "" {
		p.NextCursor = &next
	}
	return p
}

// CacheKey builds a normalized cache key from the path and the named query
// parameters. Parameters that are not named do not influence the key, so
// unknown parameters cannot be used to fill the cache.
func CacheKey(r *http.Request, names ...string) string {
	v := r.URL.Query()
	var b strings.Builder
	b.WriteString(r.URL.Path)
	sort.Strings(names)
	for _, n := range names {
		var vals []string
		for _, raw := range v[n] {
			for _, part := range strings.Split(raw, ",") {
				if part = strings.TrimSpace(part); part != "" {
					vals = append(vals, part)
				}
			}
		}
		if len(vals) == 0 {
			continue
		}
		sort.Strings(vals)
		b.WriteByte('|')
		b.WriteString(n)
		b.WriteByte('=')
		b.WriteString(strings.Join(vals, ","))
	}
	return b.String()
}
