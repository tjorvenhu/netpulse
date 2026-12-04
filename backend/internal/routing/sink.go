package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// SubjectRoutingEvents is the subject on which notable routing events are
// published.
const SubjectRoutingEvents = "np.events.routing"

// EventPublisher publishes notable events to the rest of the system (NATS in
// production). It is optional.
type EventPublisher interface {
	Publish(ctx context.Context, subject string, v any) error
}

// RoutingEvent is the payload published on SubjectRoutingEvents. The first
// twelve fields are RoutingEventSummary of packages/api-client; the rest is
// what a consumer needs to relate the event to its anomaly.
type RoutingEvent struct {
	At                time.Time `json:"at"`
	Kind              string    `json:"kind"`
	Prefix            *string   `json:"prefix"`
	OriginASN         *uint32   `json:"origin_asn"`
	OriginName        *string   `json:"origin_name"`
	PreviousOriginASN *uint32   `json:"previous_origin_asn"`
	Summary           string    `json:"summary"`
	Severity          Severity  `json:"severity"`
	// Suspected is always true: a routing finding is a suspicion until a
	// person confirms it.
	Suspected bool       `json:"suspected"`
	RPKI      RPKIStatus `json:"rpki"`
	// Country is always null: this package does not locate prefixes.
	Country   *string `json:"country"`
	PeersSeen int     `json:"peers_seen"`
	// SummaryText is Summary as a key with params, null when there is none.
	SummaryText *loctext.LocalizedText `json:"summary_text"`

	AnomalyKind string `json:"anomaly_kind"`
	Fingerprint string `json:"fingerprint"`
	// Resolved marks the end of a finding (only published for the recovery
	// of visibility).
	Resolved bool `json:"resolved"`
	// Escalated marks a repeated finding whose severity went up.
	Escalated bool `json:"escalated"`
}

// stored tells what became of a finding in PostgreSQL.
type stored struct {
	record    bool // write a routing_notable row and publish
	escalated bool
}

type pendingNotable struct {
	n          Notable
	originName string
	pgDone     bool
	res        stored
}

// notableSink turns findings into anomalies (PostgreSQL), routing_notable
// rows (ClickHouse) and published events. It keeps the order of findings: a
// finding that could not be stored blocks the ones behind it until the
// database is back, so a resolution never overtakes its detection.
type notableSink struct {
	pg    *pgxpool.Pool
	ch    driver.Conn
	pub   EventPublisher
	log   *slog.Logger
	clock Clock
	// annotate adds what only the service knows: it puts the watchlist entry
	// into the details and returns the name of the origin AS.
	annotate func(n *Notable) (originName string)

	in       chan Notable
	queue    []pendingNotable // waiting for PostgreSQL, in order
	chQueue  []pendingNotable // waiting for ClickHouse
	maxQueue int

	received      atomic.Uint64
	dropped       atomic.Uint64 // queue full
	anomaliesNew  atomic.Uint64
	anomaliesSeen atomic.Uint64 // repeated finding for an open anomaly
	anomaliesShut atomic.Uint64
	rowsWritten   atomic.Uint64
	published     atomic.Uint64
	pgErrors      atomic.Uint64
	chErrors      atomic.Uint64
	publishErrors atomic.Uint64
	queued        atomic.Int64
	lastError     atomic.Value // string
}

func newNotableSink(pg *pgxpool.Pool, ch driver.Conn, pub EventPublisher, log *slog.Logger, clock Clock) *notableSink {
	s := &notableSink{pg: pg, ch: ch, pub: pub, log: log, clock: clock, in: make(chan Notable, 4096), maxQueue: 5000}
	s.lastError.Store("")
	return s
}

// submit hands a finding to the sink without blocking.
func (s *notableSink) submit(n Notable) {
	s.received.Add(1)
	select {
	case s.in <- n:
	default:
		s.dropped.Add(1)
		s.log.Error("routing: finding dropped, the sink queue is full", "kind", n.Kind, "fingerprint", n.Fingerprint)
	}
}

func (s *notableSink) run(ctx context.Context) {
	retry := time.NewTicker(5 * time.Second)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			// Store what is already queued, with a deadline.
			final, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			for {
				select {
				case n := <-s.in:
					s.enqueue(n)
					continue
				default:
				}
				break
			}
			s.drain(final)
			cancel()
			return
		case n := <-s.in:
			s.enqueue(n)
			s.drain(ctx)
		case <-retry.C:
			s.drain(ctx)
		}
	}
}

func (s *notableSink) enqueue(n Notable) {
	if len(s.queue) >= s.maxQueue {
		s.dropped.Add(1)
		s.log.Error("routing: finding dropped, PostgreSQL has been failing for too long", "kind", n.Kind, "fingerprint", n.Fingerprint)
		return
	}
	p := pendingNotable{n: n}
	if s.annotate != nil {
		p.originName = s.annotate(&p.n)
	}
	s.queue = append(s.queue, p)
}

func (s *notableSink) noteError(counter *atomic.Uint64, what string, err error) {
	if counter.Add(1) == 1 || counter.Load()%50 == 0 {
		s.log.Warn("routing: "+what+" failed, will retry", "error", err)
	}
	s.lastError.Store(what + ": " + err.Error())
}

func (s *notableSink) drain(ctx context.Context) {
	for len(s.queue) > 0 && ctx.Err() == nil {
		p := &s.queue[0]
		if !p.pgDone {
			res, err := s.storeAnomaly(ctx, &p.n)
			if err != nil {
				s.noteError(&s.pgErrors, "storing an anomaly in PostgreSQL", err)
				break
			}
			p.pgDone, p.res = true, res
		}
		done := *p
		s.queue = s.queue[1:]
		if !done.res.record {
			continue
		}
		s.publish(ctx, &done)
		if len(s.chQueue) > 0 {
			// Keep the order of rows while ClickHouse is behind.
			s.pushCH(done)
			continue
		}
		if err := s.insertNotable(ctx, &done.n); err != nil {
			s.noteError(&s.chErrors, "writing routing_notable to ClickHouse", err)
			s.pushCH(done)
		}
	}
	for len(s.chQueue) > 0 && ctx.Err() == nil {
		if err := s.insertNotable(ctx, &s.chQueue[0].n); err != nil {
			s.noteError(&s.chErrors, "writing routing_notable to ClickHouse", err)
			break
		}
		s.chQueue = s.chQueue[1:]
	}
	s.queued.Store(int64(len(s.queue) + len(s.chQueue)))
}

func (s *notableSink) pushCH(p pendingNotable) {
	if len(s.chQueue) >= s.maxQueue {
		s.dropped.Add(1)
		return
	}
	s.chQueue = append(s.chQueue, p)
}

func (s *notableSink) publish(ctx context.Context, p *pendingNotable) {
	n, originName := &p.n, p.originName
	if s.pub == nil {
		return
	}
	ev := RoutingEvent{
		At: n.At, Kind: n.Kind, Summary: n.Summary, SummaryText: n.SummaryText, Severity: n.Severity, Suspected: true,
		RPKI: n.RPKI, PeersSeen: n.PeersSeen, AnomalyKind: n.AnomalyKind, Fingerprint: n.Fingerprint,
		Resolved: n.Resolved, Escalated: p.res.escalated,
	}
	if ev.RPKI == "" {
		ev.RPKI = RPKIUnknown
	}
	if n.Prefix.IsValid() {
		v := n.Prefix.String()
		ev.Prefix = &v
	}
	if n.OriginASN != 0 {
		v := n.OriginASN
		ev.OriginASN = &v
		if originName != "" {
			ev.OriginName = &originName
		}
	}
	if n.PreviousOriginASN != 0 {
		v := n.PreviousOriginASN
		ev.PreviousOriginASN = &v
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.pub.Publish(pctx, SubjectRoutingEvents, ev); err != nil {
		// Published events are a live feed. A missed one is not repeated:
		// the anomaly and the routing_notable row are the record.
		s.publishErrors.Add(1)
		s.lastError.Store("publishing: " + err.Error())
		s.log.Warn("routing: publishing a routing event failed", "error", err)
		return
	}
	s.published.Add(1)
}

// anomalyDetails is what is stored in anomalies.details: the evidence of the
// detector plus the fields that have no column of their own.
func anomalyDetails(n *Notable) ([]byte, error) {
	d := make(map[string]any, len(n.Details)+8)
	for k, v := range n.Details {
		d[k] = v
	}
	d["summary"] = n.Summary
	if n.SummaryText != nil {
		d["summary_text"] = n.SummaryText
	}
	if n.Prefix.IsValid() {
		d["prefix"] = n.Prefix.String()
	}
	if n.OriginASN != 0 {
		d["origin_asn"] = n.OriginASN
	}
	if n.PreviousOriginASN != 0 {
		d["previous_origin_asn"] = n.PreviousOriginASN
	}
	if len(n.Path) > 0 {
		d["as_path"] = n.Path
	}
	if len(n.Collectors) > 0 {
		d["collectors"] = n.Collectors
	}
	d["peers_seen"] = n.PeersSeen
	d["rpki_status"] = string(n.RPKI)
	return json.Marshal(d)
}

// storeAnomaly upserts the anomaly of a finding.
//
// The index on (fingerprint) WHERE status = 'open' is not unique, so the
// check-then-insert is serialised per fingerprint with an advisory lock. A
// detection for a fingerprint that is already open updates that anomaly
// instead of adding one; it is recorded again only if the severity went up.
func (s *notableSink) storeAnomaly(ctx context.Context, n *Notable) (stored, error) {
	if s.pg == nil {
		return stored{record: n.Record}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if n.Resolved {
		closing, err := json.Marshal(map[string]any{"closed_summary": n.Summary, "closed_details": n.Details})
		if err != nil {
			return stored{}, fmt.Errorf("routing: encode details: %w", err)
		}
		tag, err := s.pg.Exec(ctx, `
			UPDATE anomalies
			   SET status = 'closed', closed_at = $2, window_end = GREATEST(window_end, $2), details = details || $3::jsonb
			 WHERE fingerprint = $1 AND status = 'open' AND kind = $4`,
			n.Fingerprint, n.At, string(closing), n.AnomalyKind)
		if err != nil {
			return stored{}, err
		}
		s.anomaliesShut.Add(uint64(tag.RowsAffected()))
		return stored{record: n.Record}, nil
	}

	details, err := anomalyDetails(n)
	if err != nil {
		return stored{}, fmt.Errorf("routing: encode details: %w", err)
	}
	dimension := []byte("{}")
	if len(n.Dimension) > 0 {
		if dimension, err = json.Marshal(n.Dimension); err != nil {
			return stored{}, fmt.Errorf("routing: encode dimension: %w", err)
		}
	}
	start, end := n.WindowStart, n.WindowEnd
	if start.IsZero() {
		start = n.At
	}
	if end.IsZero() {
		end = n.At
	}

	tx, err := s.pg.Begin(ctx)
	if err != nil {
		return stored{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, n.Fingerprint); err != nil {
		return stored{}, err
	}
	var (
		id       string
		severity string
	)
	err = tx.QueryRow(ctx, `
		SELECT id::text, severity FROM anomalies
		 WHERE fingerprint = $1 AND status = 'open'
		 ORDER BY detected_at LIMIT 1 FOR UPDATE`, n.Fingerprint).Scan(&id, &severity)
	var res stored
	isNew := false
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		newID, uerr := uuid.NewV7()
		if uerr != nil {
			return stored{}, uerr
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, metric, scope_type, scope_id,
			                       dimension, observed, baseline, deviation, severity, asns_affected, fingerprint, details)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12, $13, $14, $15, $16::jsonb)`,
			newID.String(), n.At, start, end, n.AnomalyKind, n.Metric, n.ScopeType, n.ScopeID,
			string(dimension), n.Observed, n.Baseline, n.Deviation, string(n.Severity), n.PeerASNs, n.Fingerprint, string(details))
		if err != nil {
			return stored{}, err
		}
		res, isNew = stored{record: n.Record}, true
	case err != nil:
		return stored{}, err
	default:
		sev := n.Severity
		escalated := sev.rank() > Severity(severity).rank()
		if !escalated {
			sev = Severity(severity)
		}
		_, err = tx.Exec(ctx, `
			UPDATE anomalies
			   SET window_end = GREATEST(window_end, $2), observed = COALESCE($3, observed), baseline = COALESCE($4, baseline),
			       deviation = COALESCE($5, deviation), severity = $6, asns_affected = GREATEST(asns_affected, $7),
			       details = details || $8::jsonb
			 WHERE id = $1::uuid`,
			id, end, n.Observed, n.Baseline, n.Deviation, string(sev), n.PeerASNs, string(details))
		if err != nil {
			return stored{}, err
		}
		res = stored{record: n.Record && escalated, escalated: escalated}
	}
	if err := tx.Commit(ctx); err != nil {
		return stored{}, err
	}
	if isNew {
		s.anomaliesNew.Add(1)
	} else {
		s.anomaliesSeen.Add(1)
	}
	return res, nil
}

func (s *notableSink) insertNotable(ctx context.Context, n *Notable) error {
	if s.ch == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	details, err := json.Marshal(notableDetails(n))
	if err != nil {
		details = []byte(`{}`)
	}
	prefix := ""
	if n.Prefix.IsValid() {
		prefix = n.Prefix.String()
	}
	path, collectors := n.Path, n.Collectors
	if path == nil {
		path = []uint32{}
	}
	if collectors == nil {
		collectors = []string{}
	}
	rpki := n.RPKI
	if rpki == "" {
		rpki = RPKIUnknown
	}
	batch, err := s.ch.PrepareBatch(ctx, `INSERT INTO routing_notable (at, kind, prefix, ip_version, origin_asn, previous_origin_asn, as_path, collectors, peers_seen, rpki, severity, summary, details)`)
	if err != nil {
		return err
	}
	defer func() { _ = batch.Abort() }()
	if err := batch.Append(n.At, n.Kind, prefix, n.IPVersion(), n.OriginASN, n.PreviousOriginASN, path, collectors,
		uint16(min(n.PeersSeen, 65535)), string(rpki), string(n.Severity), n.Summary, string(details)); err != nil {
		return err
	}
	if err := batch.Send(); err != nil {
		return err
	}
	s.rowsWritten.Add(1)
	return nil
}

// loadOpenFindings returns the open anomalies of this package, so that a new
// process can close what an earlier one reported. The intelligence engine
// writes anomalies of the same kinds for monitored networks; those carry
// details.family and are not this package's to close.
func loadOpenFindings(ctx context.Context, pg *pgxpool.Pool) ([]OpenFinding, error) {
	rows, err := pg.Query(ctx, `
		SELECT fingerprint, detected_at FROM anomalies
		 WHERE status = 'open' AND kind = ANY($1) AND NOT details ? 'family' ORDER BY detected_at`, routingAnomalyKinds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpenFinding
	for rows.Next() {
		var f OpenFinding
		if err := rows.Scan(&f.Fingerprint, &f.DetectedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// notableDetails is what is stored in routing_notable.details: the evidence
// of the detector plus the summary as a key with params.
func notableDetails(n *Notable) map[string]any {
	if n.SummaryText == nil {
		return n.Details
	}
	d := make(map[string]any, len(n.Details)+1)
	for k, v := range n.Details {
		d[k] = v
	}
	d["summary_text"] = n.SummaryText
	return d
}
