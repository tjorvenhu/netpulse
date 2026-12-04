// Package contract holds the Go mirror of packages/api-client/src/types.ts.
//
// The TypeScript file is the source of truth. A test in this package parses it
// and compares the key set of every interface with the JSON keys of the Go type
// of the same name (see contract_test.go). Rules that follow from the contract:
//   - "T | null" is a pointer, never a zero value.
//   - Arrays are never null in JSON. The response writer in httpx replaces nil
//     slices and maps before encoding, so handlers do not have to.
//   - Timestamps are Time (RFC 3339, UTC).
package contract

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Time is a timestamp that always encodes as RFC 3339 in UTC with at most
// millisecond precision. It scans from PostgreSQL and ClickHouse.
type Time struct{ time.Time }

// T converts a time.Time.
func T(t time.Time) Time { return Time{t} }

// TP converts an optional time. A nil pointer or a zero time gives nil.
func TP(t *time.Time) *Time {
	if t == nil || t.IsZero() {
		return nil
	}
	return &Time{*t}
}

// TZ returns nil for the zero time, for columns where "never" is stored as zero.
func TZ(t time.Time) *Time {
	if t.IsZero() || t.Unix() <= 0 {
		return nil
	}
	return &Time{t}
}

// MarshalJSON implements json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.UTC().Truncate(time.Millisecond).Format(time.RFC3339Nano) + `"`), nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (t *Time) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	p, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return fmt.Errorf("contract: timestamp must be RFC 3339: %w", err)
	}
	t.Time = p.UTC()
	return nil
}

// Scan implements sql.Scanner (used by clickhouse-go and as a fallback by pgx).
func (t *Time) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		t.Time = time.Time{}
	case time.Time:
		t.Time = v.UTC()
	case *time.Time:
		if v == nil {
			t.Time = time.Time{}
		} else {
			t.Time = v.UTC()
		}
	default:
		return fmt.Errorf("contract: cannot scan %T into Time", src)
	}
	return nil
}

// ScanTimestamptz implements pgtype.TimestamptzScanner.
func (t *Time) ScanTimestamptz(v pgtype.Timestamptz) error {
	if !v.Valid {
		t.Time = time.Time{}
		return nil
	}
	t.Time = v.Time.UTC()
	return nil
}

// Value implements driver.Valuer.
func (t Time) Value() (driver.Value, error) { return t.Time, nil }

// Object is a JSON object passed through as stored (jsonb columns). An empty
// or null value encodes as {}.
type Object json.RawMessage

// MarshalJSON implements json.Marshaler.
func (o Object) MarshalJSON() ([]byte, error) {
	b := bytes.TrimSpace(o)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return []byte("{}"), nil
	}
	return b, nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *Object) UnmarshalJSON(b []byte) error {
	*o = append((*o)[:0], b...)
	return nil
}

// Scan implements sql.Scanner.
func (o *Object) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*o = nil
	case []byte:
		*o = append((*o)[:0], v...)
	case string:
		*o = Object(v)
	default:
		return fmt.Errorf("contract: cannot scan %T into Object", src)
	}
	return nil
}

// ObjectOf encodes v as an Object. Encoding errors give {}.
func ObjectOf(v any) Object {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return Object(b)
}

// Envelope wraps every success body.
type Envelope struct {
	Data any   `json:"data"`
	Meta Meta  `json:"meta"`
	Page *Page `json:"page,omitempty"`
}

// Meta accompanies every response.
type Meta struct {
	GeneratedAt Time             `json:"generated_at"`
	Freshness   *Freshness       `json:"freshness,omitempty"`
	Coverage    *CoverageSummary `json:"coverage,omitempty"`
	Sources     []SourceRef      `json:"sources,omitempty"`
	Demo        bool             `json:"demo,omitempty"`
	// Privacy is set when the response withholds groups that are too small
	// to publish (docs/api/privacy-aggregation.md).
	Privacy *PrivacyNote `json:"privacy,omitempty"`
}

// PrivacyNote says how many groups a response withholds: entries of a
// breakdown with fewer than MinGroup nodes or operators, which are left out
// or merged into a coarser one instead of being shown.
type PrivacyNote struct {
	MinGroup   int `json:"min_group"`
	Suppressed int `json:"suppressed"`
}

// Freshness states.
const (
	FreshLive    = "live"
	FreshDelayed = "delayed"
	FreshStale   = "stale"
	FreshNoData  = "no_data"
)

// Freshness tells how old the underlying data is.
type Freshness struct {
	NewestDataAt *Time  `json:"newest_data_at"`
	LagSec       *int64 `json:"lag_sec"`
	State        string `json:"state"`
}

// Coverage levels.
const (
	CoverageEnough       = "enough"
	CoverageLimited      = "limited"
	CoverageInsufficient = "insufficient"
)

// CoverageSummary tells how much of the world an aggregate rests on.
type CoverageSummary struct {
	NodesReporting int    `json:"nodes_reporting"`
	ASNs           int    `json:"asns"`
	Countries      int    `json:"countries"`
	Level          string `json:"level"`
}

// SourceRef attributes external data.
type SourceRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	License string `json:"license"`
	URL     string `json:"url"`
}

// Page is the pagination block of list responses.
type Page struct {
	NextCursor *string `json:"next_cursor"`
	Total      *int64  `json:"total"`
	Limit      int     `json:"limit"`
}

// ProblemField is one entry of Problem.errors.
type ProblemField struct {
	Field   string `json:"field"`
	Message string `json:"message"`
	// Code is a stable code for messages that clients translate, for
	// example reserved_name. Message stays the English text.
	Code string `json:"code,omitempty"`
}

// Problem is the RFC 9457 error body.
type Problem struct {
	Type          string         `json:"type"`
	Title         string         `json:"title"`
	Status        int            `json:"status"`
	Detail        string         `json:"detail,omitempty"`
	Code          string         `json:"code"`
	Errors        []ProblemField `json:"errors,omitempty"`
	RetryAfterSec int            `json:"retry_after_sec,omitempty"`
}

// Observed states.
const (
	StateOperational  = "operational"
	StateDegraded     = "degraded"
	StateOutage       = "outage"
	StateUnknown      = "unknown"
	StateInsufficient = "insufficient_data"
)

// Point is one point of a time series. V is nil where there is no data.
type Point struct {
	T Time     `json:"t"`
	V *float64 `json:"v"`
}

// Series is one line of a chart.
type Series struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	Unit   string  `json:"unit"`
	Points []Point `json:"points"`
}

// F returns a pointer to v.
func F(v float64) *float64 { return &v }

// I returns a pointer to v.
func I(v int64) *int64 { return &v }

// S returns a pointer to v.
func S(v string) *string { return &v }

// SNE returns nil for the empty string.
func SNE(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}
