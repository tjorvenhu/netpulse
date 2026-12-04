// Package chq holds the ClickHouse query helpers shared by the public and the
// admin API.
//
// Cost control is built in, not left to callers: every query that goes
// through Client carries max_execution_time, max_memory_usage,
// max_rows_to_read and a result cap. Identifiers in generated SQL come from
// closed lists in this package (rollup tables, dimensions); everything a
// client supplied travels as a bound parameter.
package chq

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Limits are the per-query caps.
type Limits struct {
	MaxExecutionTime time.Duration
	MaxMemoryBytes   uint64
	MaxRowsToRead    uint64
	// MaxResultRows cuts the result (result_overflow_mode = break). Queries
	// also carry their own LIMIT; this is the backstop.
	MaxResultRows uint64
}

// PublicLimits are the caps of the public API (docs/api/contract.md: 10 s,
// 1 GB per query).
var PublicLimits = Limits{MaxExecutionTime: 10 * time.Second, MaxMemoryBytes: 1 << 30, MaxRowsToRead: 200_000_000, MaxResultRows: 20_000}

// AdminLimits are the caps of the admin API.
var AdminLimits = Limits{MaxExecutionTime: 30 * time.Second, MaxMemoryBytes: 2 << 30, MaxRowsToRead: 1_000_000_000, MaxResultRows: 100_000}

// Client runs capped queries.
type Client struct {
	conn   driver.Conn
	limits Limits
}

// New returns a client. conn may be nil: every query then fails with
// ErrNotConnected, which the APIs report as 503 unavailable.
func New(conn driver.Conn, limits Limits) *Client {
	return &Client{conn: conn, limits: limits}
}

// With returns a client on the same connection with other limits.
func (c *Client) With(l Limits) *Client { return &Client{conn: c.conn, limits: l} }

// Ready reports whether a connection is configured.
func (c *Client) Ready() bool { return c != nil && c.conn != nil }

// Limits returns the caps of this client.
func (c *Client) Limits() Limits { return c.limits }

// ErrNotConnected is returned when no ClickHouse connection is configured.
var ErrNotConnected = httpx.Unavailable("The measurement store is not connected.")

func (c *Client) context(ctx context.Context) (context.Context, context.CancelFunc) {
	l := c.limits
	ctx, cancel := context.WithTimeout(ctx, l.MaxExecutionTime+2*time.Second)
	return clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"max_execution_time":   int(math.Ceil(l.MaxExecutionTime.Seconds())),
		"max_memory_usage":     l.MaxMemoryBytes,
		"max_rows_to_read":     l.MaxRowsToRead,
		"read_overflow_mode":   "throw",
		"max_result_rows":      l.MaxResultRows,
		"result_overflow_mode": "break",
	})), cancel
}

const codeMemoryLimitExceeded = 241

// ClickHouse exception codes that mean "the query hit a cap".
var capCodes = map[int32]bool{
	158:                     true, // TOO_MANY_ROWS
	159:                     true, // TIMEOUT_EXCEEDED
	codeMemoryLimitExceeded: true,
	307:                     true, // TOO_MANY_BYTES
	396:                     true, // TOO_MANY_ROWS_OR_BYTES
}

// ErrTooExpensive is the answer to a query that hit a cap.
var ErrTooExpensive = httpx.Validation("The query is too expensive. Narrow the time range or add filters.")

// Err maps a ClickHouse error to an API error: a hit cap is a validation
// problem of the request, an unreachable server is 503. Apply it to the
// errors of Rows.Next/Scan/Err as well.
func Err(err error) error {
	if err == nil {
		return nil
	}
	var ex *clickhouse.Exception
	if errors.As(err, &ex) {
		// "Memory limit (total) exceeded" is the whole server running out of
		// memory, not this query being too big: the same request works a
		// moment later. Telling the client to narrow its query would be wrong.
		if ex.Code == codeMemoryLimitExceeded && strings.Contains(ex.Message, "(total)") {
			u := httpx.Unavailable("The measurement store is busy. Try again in a moment.")
			u.RetryAfter = 5
			u.Err = err
			return u
		}
		if capCodes[ex.Code] {
			e := *ErrTooExpensive
			e.Err = err
			return &e
		}
		return fmt.Errorf("chq: %w", err)
	}
	var he *httpx.Error
	if errors.As(err, &he) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTooExpensive
	}
	u := httpx.Unavailable("The measurement store is not reachable.")
	u.Err = err
	return u
}

// rows wraps driver.Rows so that the query context lives as long as the
// result is read.
type rows struct {
	driver.Rows
	cancel context.CancelFunc
}

func (r *rows) Close() error {
	err := r.Rows.Close()
	r.cancel()
	return err
}

// Query runs a capped SELECT. Close the result.
func (c *Client) Query(ctx context.Context, sql string, args ...any) (driver.Rows, error) {
	if !c.Ready() {
		return nil, ErrNotConnected
	}
	qctx, cancel := c.context(ctx)
	r, err := c.conn.Query(qctx, sql, args...)
	if err != nil {
		cancel()
		return nil, Err(err)
	}
	return &rows{Rows: r, cancel: cancel}, nil
}

// Scan runs a capped SELECT that returns one row and scans it into dest.
func (c *Client) Scan(ctx context.Context, sql string, args []any, dest ...any) error {
	if !c.Ready() {
		return ErrNotConnected
	}
	qctx, cancel := c.context(ctx)
	defer cancel()
	return Err(c.conn.QueryRow(qctx, sql, args...).Scan(dest...))
}

// Exec runs a statement without the read caps (retention changes).
func (c *Client) Exec(ctx context.Context, sql string, args ...any) error {
	if !c.Ready() {
		return ErrNotConnected
	}
	return Err(c.conn.Exec(ctx, sql, args...))
}

// Named is clickhouse.Named, re-exported so callers need one import.
func Named(name string, value any) driver.NamedValue { return clickhouse.Named(name, value) }

// ---------------------------------------------------------------------------
// Resolutions
// ---------------------------------------------------------------------------

// Resolution is a rollup resolution.
type Resolution string

const (
	Res1m Resolution = "1m"
	Res5m Resolution = "5m"
	Res1h Resolution = "1h"
	Res1d Resolution = "1d"
)

// MaxPoints is the cap on points per series of the public API.
const MaxPoints = 500

var resolutions = []struct {
	res       Resolution
	table     string
	step      time.Duration
	retention time.Duration // default TTL of the table, 0 = kept
}{
	{Res1m, "agg_1m", time.Minute, 30 * 24 * time.Hour},
	{Res5m, "agg_5m", 5 * time.Minute, 90 * 24 * time.Hour},
	{Res1h, "agg_1h", time.Hour, 730 * 24 * time.Hour},
	{Res1d, "agg_1d", 24 * time.Hour, 0},
}

// Table returns the rollup table of a resolution ("" for an unknown one).
func (r Resolution) Table() string {
	for _, x := range resolutions {
		if x.res == r {
			return x.table
		}
	}
	return ""
}

// Step returns the bucket width.
func (r Resolution) Step() time.Duration {
	for _, x := range resolutions {
		if x.res == r {
			return x.step
		}
	}
	return 0
}

// Pick chooses the finest resolution that yields at most maxPoints buckets
// for the window and whose table still holds the start of the window.
func Pick(from, to, now time.Time, maxPoints int) Resolution {
	span := to.Sub(from)
	for _, x := range resolutions {
		if int(span/x.step) > maxPoints {
			continue
		}
		if x.retention > 0 && now.Sub(from) > x.retention {
			continue
		}
		return x.res
	}
	return Res1d
}

// Fill turns sparse buckets into a gapless series from from to to: buckets
// without a value get v = null. A missing measurement is never a zero.
func Fill(from, to time.Time, res Resolution, values map[int64]*float64) []contract.Point {
	step := res.Step()
	if step <= 0 {
		return nil
	}
	start := from.UTC().Truncate(step)
	n := int(to.Sub(start)/step) + 1
	if n > 2*MaxPoints {
		n = 2 * MaxPoints
	}
	out := make([]contract.Point, 0, n)
	for t := start; t.Before(to) && len(out) < n; t = t.Add(step) {
		out = append(out, contract.Point{T: contract.T(t), V: values[t.Unix()]})
	}
	return out
}

// ---------------------------------------------------------------------------
// Honesty thresholds (documented in docs/api/data-quality.md)
// ---------------------------------------------------------------------------

// Coverage thresholds: below MinNodes nodes or MinASNs networks an aggregate
// says nothing about the Internet. It only says something about those nodes.
const (
	MinNodes       = 3
	MinASNs        = 2
	EnoughNodes    = 10
	EnoughASNs     = 5
	LiveLagSec     = 180
	DelayedLagSec  = 900
	DegradedBelow  = 0.95 // success rate
	OutageBelow    = 0.50
	DegradedLossPc = 5.0 // packet loss percent
)

// CoverageOf classifies how much an aggregate rests on.
func CoverageOf(nodes, asns, countries int) contract.CoverageSummary {
	level := contract.CoverageEnough
	switch {
	case nodes < MinNodes || asns < MinASNs:
		level = contract.CoverageInsufficient
	case nodes < EnoughNodes || asns < EnoughASNs:
		level = contract.CoverageLimited
	}
	return contract.CoverageSummary{NodesReporting: nodes, ASNs: asns, Countries: countries, Level: level}
}

// FreshnessOf classifies the age of the newest data.
func FreshnessOf(now time.Time, newest *time.Time) contract.Freshness {
	if newest == nil || newest.IsZero() || newest.Unix() <= 0 {
		return contract.Freshness{State: contract.FreshNoData}
	}
	lag := int64(now.Sub(*newest).Seconds())
	if lag < 0 {
		lag = 0
	}
	state := contract.FreshStale
	switch {
	case lag <= LiveLagSec:
		state = contract.FreshLive
	case lag <= DelayedLagSec:
		state = contract.FreshDelayed
	}
	return contract.Freshness{NewestDataAt: contract.TP(newest), LagSec: &lag, State: state}
}

// StateOf derives the observed state of one aggregate. No measurements:
// unknown. Too few independent perspectives: insufficient_data, whatever the
// numbers say. Otherwise by success rate and packet loss.
func StateOf(total uint64, successRate, lossPct *float64, nodes, asns int) string {
	switch {
	case total == 0 || successRate == nil:
		return contract.StateUnknown
	case nodes < MinNodes || asns < MinASNs:
		return contract.StateInsufficient
	case *successRate < OutageBelow:
		return contract.StateOutage
	case *successRate < DegradedBelow || (lossPct != nil && *lossPct > DegradedLossPc):
		return contract.StateDegraded
	}
	return contract.StateOperational
}

func finite(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// Round rounds to the given number of decimals, keeping nil.
func Round(v *float64, decimals int) *float64 {
	if v == nil {
		return nil
	}
	p := math.Pow(10, float64(decimals))
	r := math.Round(*v*p) / p
	return &r
}
