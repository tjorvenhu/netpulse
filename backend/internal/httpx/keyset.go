package httpx

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SortKind is the type of a sort key. It decides how a cursor carries the
// key and how it is scanned.
type SortKind uint8

const (
	KeyText SortKind = iota
	KeyTime
	KeyInt
	KeyFloat
	KeyBool
	KeyUUID
)

// SortField is one whitelisted sort order of a list.
type SortField struct {
	// Expr is the SQL expression of the key. It is written in code and never
	// taken from a request. Cast enums and citext to text, so that the cursor
	// value compares as text.
	Expr string
	Kind SortKind
	// Nullable: rows without a value come last in both directions.
	Nullable bool
}

// Sorts is the whitelist of a list with keyset pagination. Whatever the
// order, the cursor is the sort key and the ID of the last row, so a page
// costs the same at any depth and no row is skipped or repeated.
type Sorts struct {
	Fields map[string]SortField
	// Default is "field" or "-field", the order without ?sort=.
	Default string
	// ID is the tie-breaker: a unique, non-null expression of the row,
	// usually the primary key.
	ID     string
	IDKind SortKind
}

// Values returns every accepted value of ?sort= ("field" and "-field"),
// sorted, for the OpenAPI document.
func (s Sorts) Values() []string {
	out := make([]string, 0, 2*len(s.Fields))
	for k := range s.Fields {
		out = append(out, k, "-"+k)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.TrimPrefix(out[i], "-"), strings.TrimPrefix(out[j], "-")
		if a != b {
			return a < b
		}
		return !strings.HasPrefix(out[i], "-")
	})
	return out
}

// Keyset is the resolved ?sort= of one request.
type Keyset struct {
	Field string
	Desc  bool
	f     SortField
	s     Sorts
}

// Keyset resolves ?sort= against the whitelist. An unknown field is a
// validation error (see Err) and falls back to the default.
func (q *Query) Keyset(s Sorts) Keyset {
	allowed := make(map[string]string, len(s.Fields))
	for k, f := range s.Fields {
		allowed[k] = f.Expr
	}
	field, _, desc := q.Sort(s.Default, allowed)
	return Keyset{Field: field, Desc: desc, f: s.Fields[field], s: s}
}

// Spec is the order as ?sort= writes it.
func (k Keyset) Spec() string {
	if k.Desc {
		return "-" + k.Field
	}
	return k.Field
}

// Expr is the SQL expression of the sort key, to be selected as the last
// column and scanned into NewKey.
func (k Keyset) Expr() string { return k.f.Expr }

// OrderBy returns the ORDER BY list (without the keywords).
func (k Keyset) OrderBy() string {
	dir := " ASC"
	if k.Desc {
		dir = " DESC"
	}
	if k.f.Nullable {
		return k.f.Expr + dir + " NULLS LAST, " + k.s.ID + dir
	}
	return k.f.Expr + dir + ", " + k.s.ID + dir
}

// NewKey returns the scan destination of the sort key of one row.
func (k Keyset) NewKey() any { return newKey(k.f.Kind) }

func newKey(kind SortKind) any {
	switch kind {
	case KeyTime:
		return new(*time.Time)
	case KeyInt:
		return new(*int64)
	case KeyFloat:
		return new(*float64)
	case KeyBool:
		return new(*bool)
	case KeyUUID:
		return new(*uuid.UUID)
	}
	return new(*string)
}

// Cursor builds the cursor of a row from its scanned key (from NewKey) and
// its ID.
func (k Keyset) Cursor(key any, id any) string {
	return EncodeCursor(k.Spec(), keyValue(key), id)
}

func keyValue(key any) any {
	switch v := key.(type) {
	case **time.Time:
		if *v != nil {
			return **v
		}
	case **int64:
		if *v != nil {
			return **v
		}
	case **float64:
		if *v != nil {
			return **v
		}
	case **bool:
		if *v != nil {
			return **v
		}
	case **uuid.UUID:
		if *v != nil {
			return **v
		}
	case **string:
		if *v != nil {
			return **v
		}
	}
	return nil
}

func decodeKey(kind SortKind, raw json.RawMessage) (any, error) {
	var err error
	switch kind {
	case KeyTime:
		var t time.Time
		err = json.Unmarshal(raw, &t)
		return t, err
	case KeyInt:
		var n int64
		err = json.Unmarshal(raw, &n)
		return n, err
	case KeyFloat:
		var f float64
		err = json.Unmarshal(raw, &f)
		return f, err
	case KeyBool:
		var b bool
		err = json.Unmarshal(raw, &b)
		return b, err
	case KeyUUID:
		var id uuid.UUID
		err = json.Unmarshal(raw, &id)
		return id, err
	}
	var s string
	err = json.Unmarshal(raw, &s)
	return s, err
}

// After adds the condition "rows behind the cursor in this order" through
// add, which takes a condition with one "?" per argument. A cursor of
// another order or another list is a validation error.
func (k Keyset) After(cursor string, add func(cond string, args ...any)) error {
	bad := Validation("The cursor is not valid.", Field("cursor", "must be a next_cursor value returned by this endpoint with the same sort"))
	var spec string
	var rawKey, rawID json.RawMessage
	if err := DecodeCursor(cursor, &spec, &rawKey, &rawID); err != nil {
		return err
	}
	if spec != k.Spec() {
		return bad
	}
	id, err := decodeKey(k.s.IDKind, rawID)
	if err != nil || strings.TrimSpace(string(rawID)) == "null" {
		return bad
	}
	isNull := strings.TrimSpace(string(rawKey)) == "null"
	var v any
	if !isNull {
		if v, err = decodeKey(k.f.Kind, rawKey); err != nil {
			return bad
		}
	}
	op, e, idCol := ">", k.f.Expr, k.s.ID
	if k.Desc {
		op = "<"
	}
	switch {
	case isNull && !k.f.Nullable:
		return bad
	case !k.f.Nullable:
		add("("+e+", "+idCol+") "+op+" (?, ?)", v, id)
	case isNull:
		add("("+e+" IS NULL AND "+idCol+" "+op+" ?)", id)
	default:
		// NULLS LAST in both directions: every row without a value comes
		// after the rows with one.
		add("("+e+" "+op+" ? OR ("+e+" = ? AND "+idCol+" "+op+" ?) OR "+e+" IS NULL)", v, v, id)
	}
	return nil
}
