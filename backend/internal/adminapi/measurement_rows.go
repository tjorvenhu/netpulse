package adminapi

import (
	"context"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const measurementCols = `result_id, started_at, received_at, node_id, target_id, type, ip_version, success, error_class, latency_ms, loss_pct,
	duration_ms, error_detail, resolved_ip, job_id, dns_rcode, dns_transport, dns_qname, dns_qtype, http_status, http_version, failed_phase,
	tls_version, ping_sent, ping_received`

// rawMeasurement is one row of the ClickHouse table measurements, before the
// names of node and target are attached.
type rawMeasurement struct {
	row            contract.MeasurementRow
	node, target   uuid.UUID
	startedAt      time.Time
	resultID       uuid.UUID
	receivedAtTime time.Time
}

// readMeasurements runs a SELECT of measurementCols. where and order are
// written by the caller from fixed text; values travel in args.
func (a *API) readMeasurements(ctx context.Context, ch *chq.Client, tail string, args ...any) ([]rawMeasurement, error) {
	rs, err := ch.Query(ctx, `SELECT `+measurementCols+` FROM measurements `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []rawMeasurement
	for rs.Next() {
		var (
			m                                              rawMeasurement
			ipv, success, pingSent, pingReceived           uint8
			latency, loss                                  *float32
			duration                                       float32
			errorDetail, resolvedIP                        string
			jobID                                          uuid.UUID
			rcode, transport, qname, qtype                 string
			httpStatus                                     uint16
			httpVersion, failedPhase, tlsVersion, typeName string
		)
		if err := rs.Scan(&m.resultID, &m.startedAt, &m.receivedAtTime, &m.node, &m.target, &typeName, &ipv, &success, &m.row.ErrorClass, &latency, &loss,
			&duration, &errorDetail, &resolvedIP, &jobID, &rcode, &transport, &qname, &qtype, &httpStatus, &httpVersion, &failedPhase,
			&tlsVersion, &pingSent, &pingReceived); err != nil {
			return nil, chq.Err(err)
		}
		m.row.ResultID = m.resultID.String()
		m.row.StartedAt, m.row.ReceivedAt = contract.T(m.startedAt), contract.T(m.receivedAtTime)
		m.row.Type, m.row.IPVersion, m.row.Success = typeName, int(ipv), success != 0
		m.row.LatencyMs, m.row.LossPct = f32(latency), f32(loss)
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
func (a *API) nameMeasurements(ctx context.Context, q pgxQuerier, raws []rawMeasurement) ([]contract.MeasurementRow, error) {
	out := make([]contract.MeasurementRow, len(raws))
	if len(raws) == 0 {
		return out, nil
	}
	nodeSet, targetSet := map[uuid.UUID]string{}, map[uuid.UUID]string{}
	for _, m := range raws {
		nodeSet[m.node], targetSet[m.target] = "", ""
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
	if err := load(`SELECT id, name FROM nodes WHERE id = ANY($1)`, nodeSet); err != nil {
		return nil, err
	}
	if err := load(`SELECT id, name FROM targets WHERE id = ANY($1)`, targetSet); err != nil {
		return nil, err
	}
	for i, m := range raws {
		m.row.Node = contract.IDName{ID: m.node.String(), Name: nodeSet[m.node]}
		m.row.Target = contract.IDName{ID: m.target.String(), Name: targetSet[m.target]}
		out[i] = m.row
	}
	return out, nil
}

type pgxQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func f32(v *float32) *float64 {
	if v == nil || math.IsNaN(float64(*v)) || math.IsInf(float64(*v), 0) {
		return nil
	}
	f := round3(float64(*v))
	return &f
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
