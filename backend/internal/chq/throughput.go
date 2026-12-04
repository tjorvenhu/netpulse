package chq

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ThroughputSide is the rate of one direction in a group of the throughputs
// table: the median Mbit/s of the successful tests and who measured it.
type ThroughputSide struct {
	// Median is nil when the group has no successful test of the direction.
	Median                 *float64
	Tests                  uint64
	Nodes, ASNs, Countries int
}

// ThroughputRow is one group of ThroughputAggregate. The dimension fields
// match those of Row, so a group can be found next to the rollup row with
// the same dimensions. Type is "throughput" when grouped by type.
type ThroughputRow struct {
	Time      time.Time
	Target    uuid.UUID
	Type      string
	IPVersion int
	Country   string
	ASN       uint32

	Download, Upload ThroughputSide
}

// Side returns the rate of a direction, "download" or "upload".
func (r ThroughputRow) Side(direction string) ThroughputSide {
	if direction == "upload" {
		return r.Upload
	}
	return r.Download
}

// Counts returns the side as a Row with the dimensions of r, all tests
// counted as successful, for the coverage rules of rollup rows.
func (r ThroughputRow) Counts(direction string) Row {
	s := r.Side(direction)
	return Row{Time: r.Time, Target: r.Target, Type: r.Type, IPVersion: r.IPVersion, Country: r.Country, ASN: r.ASN,
		Total: s.Tests, OK: s.Tests, Nodes: s.Nodes, ASNs: s.ASNs, Countries: s.Countries}
}

// throughputDims are the columns of the throughputs table per dimension.
// The table holds one measurement type, so the type is a constant.
var throughputDims = map[Dim]struct{ column, zero string }{
	DimTarget:    {"target_id", "toUUID('00000000-0000-0000-0000-000000000000')"},
	DimType:      {"'throughput'", "''"},
	DimIPVersion: {"ip_version", "toUInt8(0)"},
	DimCountry:   {"node_country", "''"},
	DimASN:       {"node_asn", "toUInt32(0)"},
}

// ThroughputAggregate groups the successful throughput tests of quality 50
// or more like Aggregate groups the rollups: the same dimensions, the time
// buckets of q.Res, the same filter. Order and Errors of q are ignored.
func (c *Client) ThroughputAggregate(ctx context.Context, q Query) ([]ThroughputRow, error) {
	step := q.Res.Step()
	if step <= 0 {
		return nil, fmt.Errorf("chq: unknown resolution %q", q.Res)
	}
	if len(q.Filter.Types) > 0 && !slices.Contains(q.Filter.Types, "throughput") {
		return nil, nil
	}
	grouped := map[Dim]bool{}
	for _, d := range q.GroupBy {
		if _, ok := dimColumns[d]; !ok {
			return nil, fmt.Errorf("chq: unknown dimension %q", d)
		}
		grouped[d] = true
	}
	var sel, group []string
	for _, d := range Dims {
		if d == DimTime {
			if grouped[d] {
				sel = append(sel, fmt.Sprintf("toStartOfInterval(started_at, INTERVAL %d SECOND, 'UTC') AS d_time", int(step.Seconds())))
				group = append(group, "d_time")
			} else {
				sel = append(sel, "toDateTime(0, 'UTC') AS d_time")
			}
			continue
		}
		col := throughputDims[d]
		if grouped[d] {
			sel = append(sel, col.column+" AS d_"+string(d))
			group = append(group, "d_"+string(d))
		} else {
			sel = append(sel, col.zero+" AS d_"+string(d))
		}
	}
	for _, dir := range []string{"download", "upload"} {
		cond := "direction = '" + dir + "'"
		sel = append(sel,
			"countIf("+cond+") AS "+dir+"_n",
			"quantileExactIf(0.5)(assumeNotNull(mbps), "+cond+") AS "+dir+"_median",
			"uniqExactIf(node_id, "+cond+") AS "+dir+"_nodes",
			"uniqExactIf(node_asn, "+cond+") AS "+dir+"_asns",
			"uniqExactIf(node_country, "+cond+") AS "+dir+"_countries")
	}
	conds := []string{"started_at >= toDateTime(@t_from, 'UTC')", "started_at < toDateTime(@t_to, 'UTC')",
		"success = 1", "mbps IS NOT NULL", "quality >= 50"}
	args := []any{Named("t_from", q.From.Unix()), Named("t_to", q.To.Unix())}
	f := q.Filter
	f.Types = nil
	f.where(&conds, &args)

	limit := q.Limit
	if limit <= 0 {
		limit = 1000
	}
	limit = min(limit, 20000)
	sql := "SELECT " + strings.Join(sel, ", ") + " FROM throughputs WHERE " + strings.Join(conds, " AND ")
	if len(group) > 0 {
		sql += " GROUP BY " + strings.Join(group, ", ")
	}
	sql += fmt.Sprintf(" ORDER BY d_time ASC LIMIT %d", limit)

	rs, err := c.Query(ctx, sql, args...)
	if err != nil {
		return nil, Err(err)
	}
	defer rs.Close()
	var out []ThroughputRow
	for rs.Next() {
		var (
			r                    ThroughputRow
			ipv                  uint8
			dn, up               uint64
			dMed, uMed           float64
			dNodes, dASNs, dCtry uint64
			uNodes, uASNs, uCtry uint64
		)
		if err := rs.Scan(&r.Time, &r.Target, &r.Type, &ipv, &r.Country, &r.ASN,
			&dn, &dMed, &dNodes, &dASNs, &dCtry, &up, &uMed, &uNodes, &uASNs, &uCtry); err != nil {
			return nil, Err(err)
		}
		if dn+up == 0 && len(group) > 0 {
			continue
		}
		r.IPVersion, r.Time = int(ipv), r.Time.UTC()
		r.Download = ThroughputSide{Tests: dn, Nodes: int(dNodes), ASNs: int(dASNs), Countries: int(dCtry)}
		r.Upload = ThroughputSide{Tests: up, Nodes: int(uNodes), ASNs: int(uASNs), Countries: int(uCtry)}
		if dn > 0 {
			r.Download.Median = finite(dMed)
		}
		if up > 0 {
			r.Upload.Median = finite(uMed)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		return nil, Err(err)
	}
	return out, nil
}
