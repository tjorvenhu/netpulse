package incidents

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/loop"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/settings"
)

// Event subjects. The payload is an IncidentSummary.
const (
	SubjectCreated  = "np.events.incident.created"
	SubjectUpdated  = "np.events.incident.updated"
	SubjectResolved = "np.events.incident.resolved"
)

// EventPublisher publishes engine events, for example to NATS.
type EventPublisher interface {
	Publish(ctx context.Context, subject string, v any) error
}

// Deps are the dependencies of the engine.
type Deps struct {
	Pool *pgxpool.Pool
	// ClickHouse may be nil. Then no snapshots are written and no diagnostic
	// results are read.
	ClickHouse  driver.Conn
	Logger      *slog.Logger     // nil: slog.Default()
	Now         func() time.Time // nil: time.Now
	Events      EventPublisher   // optional
	Diagnostics Diagnostics      // optional
	Instance    string
}

// PassResult summarizes one correlation pass.
type PassResult struct {
	Ran            bool
	Anomalies      int // open anomalies read
	Groups         int
	Created        int
	Updated        int
	Resolved       int
	Reopened       int
	Merged         int
	FalsePositives int
	// PlatformActive: a platform problem is open, all other incidents are frozen.
	PlatformActive bool
}

// Engine is the incident correlation engine.
type Engine struct {
	pool   *pgxpool.Pool
	ch     driver.Conn
	log    *slog.Logger
	now    func() time.Time
	events EventPublisher
	diag   Diagnostics
	runner *loop.Runner

	mu        sync.Mutex
	cfg       Config
	last      PassResult
	snapshots map[uuid.UUID]time.Time
}

// New builds the engine. Nothing runs until Run or RunOnce is called.
func New(deps Deps) *Engine {
	e := &Engine{pool: deps.Pool, ch: deps.ClickHouse, log: deps.Logger, now: deps.Now, events: deps.Events,
		diag: deps.Diagnostics, cfg: DefaultConfig(), snapshots: map[uuid.UUID]time.Time{}}
	if e.log == nil {
		e.log = slog.Default()
	}
	if e.now == nil {
		e.now = time.Now
	}
	e.runner = &loop.Runner{Name: "incidents", LockKey: loop.LockIncidents, Pool: deps.Pool, Logger: e.log, Now: e.now,
		Instance: deps.Instance, Interval: func() time.Duration { return e.Config().Interval }, Pass: e.pass}
	return e
}

// Run correlates every incidents.interval_sec until ctx is done.
func (e *Engine) Run(ctx context.Context) error { return e.runner.Run(ctx) }

// RunOnce runs one pass if no other process is in one.
func (e *Engine) RunOnce(ctx context.Context) (PassResult, error) {
	ran, err := e.runner.RunOnce(ctx)
	if !ran {
		return PassResult{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.last, err
}

// Status returns the state of the loop.
func (e *Engine) Status() loop.Status { return e.runner.Status() }

// Config returns the settings of the last pass.
func (e *Engine) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

func (e *Engine) loadConfig(ctx context.Context) Config {
	var c Config
	errs, err := settings.LoadInto(ctx, e.pool, c.set())
	if err != nil {
		e.log.Warn("settings not loaded, using defaults", "error", err)
	}
	for _, se := range errs {
		e.log.Warn("invalid setting", "error", se)
	}
	e.mu.Lock()
	e.cfg = c
	e.mu.Unlock()
	return c
}

type publication struct {
	subject string
	summary IncidentSummary
}

type snapshot struct {
	inc           *Incident
	statusChanged bool
}

type passState struct {
	now time.Time
	cfg Config
	wc  WorldContext
	res *PassResult

	openByKey   map[string]*Incident
	recentByKey map[string]*Incident
	// linked holds every anomaly linked to an open or recently resolved
	// incident, open or closed.
	linked  map[uuid.UUID][]anomaly.Anomaly
	handled map[uuid.UUID]bool
	// busy holds the targets that are part of a group in this pass.
	busy     map[uuid.UUID]bool
	diagHour int

	pubs  []publication
	snaps []snapshot
}

func (e *Engine) pass(ctx context.Context) (loop.Result, error) {
	res := PassResult{Ran: true}
	ps := &passState{now: e.now().UTC(), cfg: e.loadConfig(ctx), res: &res, openByKey: map[string]*Incident{},
		recentByKey: map[string]*Incident{}, linked: map[uuid.UUID][]anomaly.Anomaly{}, handled: map[uuid.UUID]bool{},
		busy: map[uuid.UUID]bool{}}
	err := e.correlate(ctx, ps)
	e.writeSnapshots(ctx, ps, true)
	if e.events != nil {
		for _, p := range ps.pubs {
			if perr := e.events.Publish(ctx, p.subject, p.summary); perr != nil {
				e.log.Warn("incident event not published", "error", perr, "incident", p.summary.PublicID, "subject", p.subject)
			}
		}
	}
	e.mu.Lock()
	e.last = res
	e.mu.Unlock()
	return loop.Result{Items: res.Anomalies, Details: map[string]any{"anomalies": res.Anomalies, "groups": res.Groups,
		"created": res.Created, "updated": res.Updated, "resolved": res.Resolved, "reopened": res.Reopened, "merged": res.Merged,
		"false_positives": res.FalsePositives, "platform_active": res.PlatformActive, "open_incidents": len(ps.snaps)}}, err
}

func (e *Engine) correlate(ctx context.Context, ps *passState) error {
	now, cfg := ps.now, ps.cfg
	var err error
	if ps.wc, err = loadWorld(ctx, e.pool); err != nil {
		return err
	}
	anoms, err := queryAnomalies(ctx, e.pool, "WHERE status = 'open' ORDER BY detected_at, fingerprint")
	if err != nil {
		return err
	}
	ps.res.Anomalies = len(anoms)
	all, err := queryIncidents(ctx, e.pool, "WHERE status NOT IN ('resolved', 'false_positive') ORDER BY detected_at, id")
	if err != nil {
		return err
	}
	// Incidents an operator created by hand have no correlation key and are
	// never moved by the engine.
	var open []*Incident
	var ids []string
	isOpen := map[uuid.UUID]bool{}
	var keys []OpenKey
	for _, i := range all {
		if i.Origin != "automatic" || i.CorrelationKey == "" {
			continue
		}
		open = append(open, i)
		ps.openByKey[i.CorrelationKey] = i
		isOpen[i.ID] = true
		ids = append(ids, i.ID.String())
		keys = append(keys, OpenKey{Key: i.CorrelationKey})
	}
	recent, err := queryIncidents(ctx, e.pool, `WHERE status = 'resolved' AND origin = 'automatic' AND correlation_key <> ''
		AND resolved_at > $1 ORDER BY resolved_at DESC, id`, now.Add(-cfg.FlapWindow))
	if err != nil {
		return err
	}
	for _, i := range recent {
		if i.Analysis.MergedInto != "" || i.Analysis.ClosedBy != "" || ps.recentByKey[i.CorrelationKey] != nil {
			continue
		}
		ps.recentByKey[i.CorrelationKey] = i
		ids = append(ids, i.ID.String())
	}

	// Open anomalies of an episode an operator already closed stay out until
	// they close. Otherwise the same episode would open a new incident.
	var foreign []string
	seen := map[uuid.UUID]bool{}
	for i := range anoms {
		if id := anoms[i].IncidentID; id != nil && !isOpen[*id] && !seen[*id] {
			seen[*id] = true
			foreign = append(foreign, id.String())
		}
	}
	if len(foreign) > 0 {
		closed, err := queryIncidents(ctx, e.pool, "WHERE id = ANY($1::uuid[])", foreign)
		if err != nil {
			return err
		}
		byOperator := map[uuid.UUID]bool{}
		for _, i := range closed {
			if i.Analysis.ClosedBy != "" {
				byOperator[i.ID] = true
			}
		}
		kept := anoms[:0]
		for _, a := range anoms {
			if a.IncidentID != nil && byOperator[*a.IncidentID] {
				continue
			}
			kept = append(kept, a)
		}
		anoms = kept
	}

	if len(ids) > 0 {
		linked, err := queryAnomalies(ctx, e.pool, "WHERE incident_id = ANY($1::uuid[]) ORDER BY detected_at, fingerprint", ids)
		if err != nil {
			return err
		}
		for _, a := range linked {
			ps.linked[*a.IncidentID] = append(ps.linked[*a.IncidentID], a)
		}
	}
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM incidents i,
			jsonb_array_elements_text(COALESCE(i.analysis->'diagnostics'->'request_times', '[]'::jsonb)) t
		WHERE i.updated_at > $1 AND t::timestamptz > $1`, now.Add(-time.Hour)).Scan(&ps.diagHour); err != nil {
		return fmt.Errorf("incidents: count diagnostics requests: %w", err)
	}

	groups := Correlate(anoms, ps.wc, keys, cfg)
	ps.res.Groups = len(groups)
	for i := range groups {
		if groups[i].Side == SidePlatform {
			ps.res.PlatformActive = true
		}
		for _, id := range groups[i].Targets {
			ps.busy[id] = true
		}
		for _, id := range groups[i].RelatedTargets {
			ps.busy[id] = true
		}
	}

	var firstErr error
	keep := func(err error, what string) {
		if err == nil {
			return
		}
		e.log.Error("incident not written", "what", what, "error", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, g := range groups {
		// While the platform is impaired, nothing but the platform incident moves.
		if ps.res.PlatformActive && g.Side != SidePlatform {
			continue
		}
		keep(e.applyGroup(ctx, ps, g), g.Key)
	}
	for _, inc := range open {
		if ps.handled[inc.ID] {
			continue
		}
		if ps.res.PlatformActive && inc.CorrelationKey != KeyPlatform {
			ps.snaps = append(ps.snaps, snapshot{inc: inc})
			continue
		}
		keep(e.applyIdle(ctx, ps, inc), inc.PublicID)
	}
	return firstErr
}

// writeSnapshots appends one incident_snapshots row per open incident at
// every status change and every snapshot interval. prune forgets incidents
// that are not in ps.snaps, which is right after a full pass only.
func (e *Engine) writeSnapshots(ctx context.Context, ps *passState, prune bool) {
	e.mu.Lock()
	var due []*Incident
	live := map[uuid.UUID]bool{}
	for _, s := range ps.snaps {
		if IsOpen(s.inc.Status) {
			live[s.inc.ID] = true
		}
		last, ok := e.snapshots[s.inc.ID]
		if s.statusChanged || !ok || ps.now.Sub(last) >= ps.cfg.SnapshotInterval {
			due = append(due, s.inc)
			e.snapshots[s.inc.ID] = ps.now
		}
	}
	for id := range e.snapshots {
		if prune && !live[id] {
			delete(e.snapshots, id)
		}
	}
	e.mu.Unlock()
	if e.ch == nil || len(due) == 0 {
		return
	}
	batch, err := e.ch.PrepareBatch(ctx, `INSERT INTO incident_snapshots (at, incident_id, status, severity, category, confidence,
		nodes_affected, nodes_observing, asns_affected, countries, asns)`)
	if err != nil {
		e.log.Warn("incident snapshots not written", "error", err)
		return
	}
	for _, i := range due {
		asns := make([]uint32, 0, len(i.AffectedASNs))
		for _, a := range i.AffectedASNs {
			asns = append(asns, uint32(a))
		}
		if err := batch.Append(ps.now, i.ID, i.Status, i.Severity, i.Category, float32(i.Confidence), uint32(max(i.NodesAffected, 0)),
			uint32(max(i.NodesObserving, 0)), uint32(max(i.ASNsAffected, 0)), nonNil(i.AffectedCountries), asns); err != nil {
			_ = batch.Abort()
			e.log.Warn("incident snapshots not written", "error", err)
			return
		}
	}
	if err := batch.Send(); err != nil {
		e.log.Warn("incident snapshots not written", "error", err)
	}
}
