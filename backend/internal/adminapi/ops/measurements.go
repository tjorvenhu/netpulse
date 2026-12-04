package ops

import (
	"context"
	"math"
	"net/http"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagMeasurements = "Measurements"

// maxMeasurementWindow bounds the time range of GET /measurements. Raw rows
// are read here, not rollups: a longer window belongs to the aggregated
// endpoints. Inside the window the row cap of the ClickHouse client holds.
const maxMeasurementWindow = 24 * time.Hour

var errorClassRe = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

func (a *API) mountMeasurements(rt *httpx.Router) {
	route(rt, "GET", "/measurements", auth.PermMeasurementsRead, a.listMeasurements, httpx.Doc{
		Summary: "Single measurement results, newest first, within at most 24 hours (default: the last hour)", Tag: tagMeasurements,
		Query:    []string{"node", "target", "type", "country", "asn", "ip_version", "success", "error_class", "from", "to", "limit", "cursor"},
		Response: []contract.MeasurementRow{}})
}

const measurementCols = `result_id, started_at, received_at, node_id, target_id, type, ip_version, success, error_class, latency_ms, loss_pct,
	duration_ms, error_detail, resolved_ip, job_id, dns_rcode, dns_transport, dns_qname, dns_qtype, http_status, http_version, failed_phase,
	tls_version, ping_sent, ping_received`

// measurementWindow resolves ?from= and ?to=. Without them it is the last
// hour.
func measurementWindow(q *httpx.Query, now time.Time) (from, to time.Time) {
	now = now.UTC()
	to = now
	if t := q.Time("to"); t != nil && t.Before(now) {
		to = *t
	}
	from = to.Add(-time.Hour)
	if t := q.Time("from"); t != nil {
		from = *t
	}
	switch span := to.Sub(from); {
	case span <= 0:
		q.Fail("from", "must be before to and not in the future")
	case span > maxMeasurementWindow:
		q.Fail("from", "the window may span at most 24 hours")
	}
	return from, to
}

func (a *API) listMeasurements(w http.ResponseWriter, r *http.Request) error {
	if !a.ch.Ready() {
		return chq.ErrNotConnected
	}
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	from, to := measurementWindow(q, a.d.Clock())
	where := `started_at >= fromUnixTimestamp64Milli(@t_from, 'UTC') AND started_at < fromUnixTimestamp64Milli(@t_to, 'UTC')`
	args := []any{chq.Named("t_from", from.UnixMilli()), chq.Named("t_to", to.UnixMilli())}
	if v := q.UUIDs("node"); len(v) > 0 {
		where += ` AND node_id IN (SELECT toUUID(arrayJoin(@nodes)))`
		args = append(args, chq.Named("nodes", uuidStrings(v)))
	}
	if v := q.UUIDs("target"); len(v) > 0 {
		where += ` AND target_id IN (SELECT toUUID(arrayJoin(@targets)))`
		args = append(args, chq.Named("targets", uuidStrings(v)))
	}
	if v := q.Enums("type", typeNames()...); len(v) > 0 {
		where += ` AND type IN (SELECT arrayJoin(@types))`
		args = append(args, chq.Named("types", v))
	}
	if v := q.Countries("country"); len(v) > 0 {
		where += ` AND node_country IN (SELECT arrayJoin(@countries))`
		args = append(args, chq.Named("countries", v))
	}
	if v := q.Int64s("asn", 1, maxASN); len(v) > 0 {
		where += ` AND node_asn IN (SELECT toUInt32(arrayJoin(@asns)))`
		args = append(args, chq.Named("asns", v))
	}
	if v := q.Enum("ip_version", "", "4", "6"); v != "" {
		where += ` AND ip_version = @ipv`
		args = append(args, chq.Named("ipv", uint8(v[0]-'0')))
	}
	if v := q.Bool("success"); v != nil {
		ok := uint8(0)
		if *v {
			ok = 1
		}
		where += ` AND success = @success`
		args = append(args, chq.Named("success", ok))
	}
	if v := q.Strings("error_class"); len(v) > 0 {
		for _, class := range v {
			if !errorClassRe.MatchString(class) {
				q.Fail("error_class", "must be error classes such as timeout or dns_servfail")
				break
			}
		}
		where += ` AND error_class IN (SELECT arrayJoin(@classes))`
		args = append(args, chq.Named("classes", v))
	}
	if err := q.Err(); err != nil {
		return err
	}
	if cursor != "" {
		var ms int64
		var id uuid.UUID
		if err := httpx.DecodeCursor(cursor, &ms, &id); err != nil {
			return err
		}
		where += ` AND (started_at, result_id) < (fromUnixTimestamp64Milli(@c_at, 'UTC'), toUUID(@c_id))`
		args = append(args, chq.Named("c_at", ms), chq.Named("c_id", id.String()))
	}
	args = append(args, chq.Named("limit", uint32(limit+1)))

	ctx := r.Context()
	raws, err := a.readMeasurements(ctx, `WHERE `+where+` ORDER BY started_at DESC, result_id DESC LIMIT @limit`, args...)
	if err != nil {
		return err
	}
	next := ""
	if len(raws) > limit {
		raws = raws[:limit]
		last := raws[limit-1]
		next = httpx.EncodeCursor(last.startedAt.UnixMilli(), last.resultID)
	}
	out, err := nameMeasurements(ctx, pool, raws)
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

// rawMeasurement is one row of the ClickHouse table measurements before the
// names of node and target are attached.
type rawMeasurement struct {
	row          contract.MeasurementRow
	node, target uuid.UUID
	resultID     uuid.UUID
	startedAt    time.Time
}

// readMeasurements runs a SELECT of measurementCols. tail is fixed text
// written by the caller; values travel in args.
func (a *API) readMeasurements(ctx context.Context, tail string, args ...any) ([]rawMeasurement, error) {
	rs, err := a.ch.Query(ctx, `SELECT `+measurementCols+` FROM measurements `+tail, args...)
	if err != nil {
		return nil, chq.Err(err)
	}
	defer rs.Close()
	var out []rawMeasurement
	for rs.Next() {
		var (
			m                                              rawMeasurement
			receivedAt                                     time.Time
			ipv, success, pingSent, pingReceived           uint8
			latency, loss                                  *float32
			duration                                       float32
			errorDetail, resolvedIP                        string
			jobID                                          uuid.UUID
			rcode, transport, qname, qtype                 string
			httpStatus                                     uint16
			httpVersion, failedPhase, tlsVersion, typeName string
		)
		if err := rs.Scan(&m.resultID, &m.startedAt, &receivedAt, &m.node, &m.target, &typeName, &ipv, &success, &m.row.ErrorClass, &latency, &loss,
			&duration, &errorDetail, &resolvedIP, &jobID, &rcode, &transport, &qname, &qtype, &httpStatus, &httpVersion, &failedPhase,
			&tlsVersion, &pingSent, &pingReceived); err != nil {
			return nil, chq.Err(err)
		}
		m.row.ResultID = m.resultID.String()
		m.row.StartedAt, m.row.ReceivedAt = contract.T(m.startedAt), contract.T(receivedAt)
		m.row.Type, m.row.IPVersion, m.row.Success = typeName, int(ipv), success != 0
		m.row.LatencyMs, m.row.LossPct = finite32(latency), finite32(loss)
		detail := map[string]any{"duration_ms": round3(float64(duration))}
		put := func(key, v string) {
			if v != "" {
				detail[key] = v
			}
		}
		put("error_detail", errorDetail)
		put("resolved_ip", resolvedIP)
		if jobID != uuid.Nil {
			detail["job_id"] = jobID.String()
		}
		switch typeName {
		case "dns":
			put("rcode", rcode)
			put("transport", transport)
			put("qname", qname)
			put("qtype", qtype)
		case "http":
			if httpStatus != 0 {
				detail["status"] = int(httpStatus)
			}
			put("http_version", httpVersion)
			put("failed_phase", failedPhase)
		case "tls":
			put("tls_version", tlsVersion)
		case "ping":
			if pingSent != 0 {
				detail["sent"], detail["received"] = int(pingSent), int(pingReceived)
			}
		}
		m.row.Detail = contract.ObjectOf(detail)
		out = append(out, m)
	}
	return out, chq.Err(rs.Err())
}

// nameMeasurements attaches the names of nodes and targets. A node or target
// that no longer exists keeps an empty name.
func nameMeasurements(ctx context.Context, q auth.Querier, raws []rawMeasurement) ([]contract.MeasurementRow, error) {
	out := make([]contract.MeasurementRow, len(raws))
	if len(raws) == 0 {
		return out, nil
	}
	nodes, targets := map[uuid.UUID]string{}, map[uuid.UUID]string{}
	for _, m := range raws {
		nodes[m.node], targets[m.target] = "", ""
	}
	load := func(sql string, set map[uuid.UUID]string) error {
		ids := make([]uuid.UUID, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		rows, err := q.Query(ctx, sql, ids)
		if err != nil {
			return err
		}
		var id uuid.UUID
		var name string
		_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error {
			set[id] = name
			return nil
		})
		return err
	}
	if err := load(`SELECT id, name FROM nodes WHERE id = ANY($1)`, nodes); err != nil {
		return nil, err
	}
	if err := load(`SELECT id, name FROM targets WHERE id = ANY($1)`, targets); err != nil {
		return nil, err
	}
	for i, m := range raws {
		m.row.Node = contract.IDName{ID: m.node.String(), Name: nodes[m.node]}
		m.row.Target = contract.IDName{ID: m.target.String(), Name: targets[m.target]}
		out[i] = m.row
	}
	return out, nil
}

func finite32(v *float32) *float64 {
	if v == nil || math.IsNaN(float64(*v)) || math.IsInf(float64(*v), 0) {
		return nil
	}
	f := round3(float64(*v))
	return &f
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
