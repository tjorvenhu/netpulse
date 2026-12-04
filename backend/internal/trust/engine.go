// Package trust is the trust engine of docs/trust.md. Every trust.interval_sec
// it scores every node in service from its behaviour (uptime, agreement with
// trusted peers on reference targets, clock, errors, network stability,
// version, signs of fabricated data, rarity of its vantage point), evaluates
// the Sybil indicators and applies the level transitions. It runs in the
// intelligence role, single-flight across processes through an advisory lock.
//
// What an operator decided stays decided: a quarantined node is only
// released by a person, a revoked or retired node is not touched, and
// evidence from before an operator's approval or release does not count
// against the node.
package trust

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/loop"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/settings"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/problems"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// LoopName is the name of the loop in intelligence_loop_state.
const LoopName = "trust"

// Audit actions written by the engine.
const (
	AuditLevelChange      = "node.trust_level"
	AuditMassStop         = "platform.trust_mass_quarantine_stop"
	AuditMassStopResolved = "platform.trust_mass_quarantine_stop.resolved"
)

const auditLabel = "trust engine"

// SubjectMassStop carries MassStopEvent when the mass demotion stop began to
// hold automatic quarantines back. It is raised once per stop: the stop is a
// platform_problems row that stays open while runs keep holding quarantines
// back. The notification engine sends it to platform channels as
// platform.problem (cmd/netpulse-server/busevents.go).
const SubjectMassStop = "np.events.platform.trust_mass_stop"

// SubjectMassStopResolved carries MassStopResolvedEvent: a complete run held
// nothing back, so the stop is over. It becomes platform.problem.resolved.
const SubjectMassStopResolved = "np.events.platform.trust_mass_stop_resolved"

// MassStopEvent is the payload on SubjectMassStop.
type MassStopEvent struct {
	At       time.Time `json:"at"`
	HeldBack int       `json:"held_back"`          // automatic quarantines of this run that were dropped
	Recent   int       `json:"recent_quarantines"` // automatic quarantines in the hour before
	Limit    int       `json:"limit"`
	// ProblemID is the platform_problems row of the stop.
	ProblemID uuid.UUID `json:"problem_id"`
}

// MassStopResolvedEvent is the payload on SubjectMassStopResolved.
type MassStopResolvedEvent struct {
	ProblemID uuid.UUID `json:"problem_id"`
	Since     time.Time `json:"since"` // At of the MassStopEvent
	At        time.Time `json:"at"`
	Limit     int       `json:"limit"` // the limit of the run that ended it
}

// Deps are the dependencies of the engine.
type Deps struct {
	Pool       *pgxpool.Pool
	ClickHouse driver.Conn
	Logger     *slog.Logger     // nil: slog.Default()
	Now        func() time.Time // nil: time.Now
	Events     bus.Publisher    // optional: level changes on np.events.node.status
	Instance   string
}

// PassResult summarizes one run.
type PassResult struct {
	Ran         bool           `json:"ran"`
	At          time.Time      `json:"at"`
	Nodes       int            `json:"nodes"`
	Paused      bool           `json:"paused"` // a measurement_infrastructure incident is open
	Changes     map[string]int `json:"changes"`
	MassStop    bool           `json:"mass_quarantine_stop"`
	HeldBack    []uuid.UUID    `json:"held_back,omitempty"` // automatic quarantines dropped by the mass stop
	SybilGroups int            `json:"sybil_groups"`
	// CorrelatedPairs counts the pairs of nodes indicator I5 fired for.
	CorrelatedPairs int  `json:"correlated_pairs"`
	Vouching        bool `json:"network_can_vouch"`

	limit int // the mass stop limit of this run
}

// Engine is the trust engine.
type Engine struct {
	pool   *pgxpool.Pool
	ch     driver.Conn
	log    *slog.Logger
	now    func() time.Time
	events bus.Publisher
	runner *loop.Runner

	mu   sync.Mutex
	cfg  Config
	last PassResult
}

// New builds the engine. Nothing runs until Run or RunOnce is called.
func New(d Deps) *Engine {
	e := &Engine{pool: d.Pool, ch: d.ClickHouse, log: d.Logger, now: d.Now, events: d.Events, cfg: DefaultConfig()}
	if e.log == nil {
		e.log = slog.Default()
	}
	if e.now == nil {
		e.now = time.Now
	}
	e.runner = &loop.Runner{Name: LoopName, LockKey: loop.LockTrust, Pool: d.Pool, Logger: e.log, Now: e.now,
		Instance: d.Instance, Interval: func() time.Duration { return e.Config().Interval }, Pass: e.pass}
	return e
}

// Run evaluates all nodes every trust.interval_sec until ctx is done.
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
	set := c.set()
	errs, err := settings.LoadInto(ctx, e.pool, set)
	if err != nil {
		e.log.Warn("settings not loaded, using defaults", "error", err)
	}
	for _, se := range errs {
		e.log.Warn("invalid setting", "error", se)
	}
	if c.ReferenceWindow < time.Minute {
		c.ReferenceWindow = 5 * time.Minute
	}
	e.mu.Lock()
	e.cfg = c
	e.mu.Unlock()
	return c
}

// evaluation is the outcome of one run for one node.
type evaluation struct {
	node            nodeRow
	inputs          Inputs
	components      map[string]float64
	score           float64
	belowDemote     int
	belowQuarantine int
	rule            RuleInput
	decision        Decision
	sybil           SybilResult
	prevSybil       string
	historyAt       *time.Time
}

func (e *Engine) pass(ctx context.Context) (loop.Result, error) {
	now := e.now().UTC()
	cfg := e.loadConfig(ctx)
	res := PassResult{Ran: true, At: now, Changes: map[string]int{}}
	finish := func(err error) (loop.Result, error) {
		e.mu.Lock()
		e.last = res
		e.mu.Unlock()
		return loop.Result{Items: res.Nodes, Details: map[string]any{
			"nodes": res.Nodes, "paused": res.Paused, "changes": res.Changes, "mass_quarantine_stop": res.MassStop,
			"held_back": len(res.HeldBack), "sybil_groups": res.SybilGroups, "correlated_pairs": res.CorrelatedPairs,
			"network_can_vouch": res.Vouching,
		}}, err
	}

	open, err := e.platformIncidentOpen(ctx)
	if err != nil {
		return finish(err)
	}
	if open {
		res.Paused = true
		e.log.Info("trust engine paused: a measurement infrastructure incident is open")
		return finish(nil)
	}

	evals, err := e.evaluate(ctx, now, cfg, &res)
	if err != nil {
		return finish(err)
	}

	for _, ev := range evals {
		if err := e.apply(ctx, ev, now, cfg, &res); err != nil {
			return finish(err)
		}
	}
	if !res.MassStop {
		if err := e.endMassStop(ctx, now, res.limit); err != nil {
			return finish(err)
		}
	}
	if err := e.prune(ctx, now, cfg); err != nil {
		e.log.Warn("trust history not pruned", "error", err)
	}
	return finish(nil)
}

// endMassStop ends an open mass demotion stop after a complete run that held
// nothing back. A paused or failed run says nothing about it.
func (e *Engine) endMassStop(ctx context.Context, now time.Time, limit int) error {
	p, open, err := problems.Current(ctx, e.pool, problems.KindTrustMassStop, "")
	if err != nil || !open {
		return err
	}
	var ev *MassStopResolvedEvent
	err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		r, resolved, err := problems.Resolve(ctx, tx, p.ID, now, problems.Recovered, map[string]any{"limit": limit})
		if err != nil || !resolved {
			return err
		}
		ev = &MassStopResolvedEvent{ProblemID: r.ID, Since: r.OpenedAt.UTC(), At: now, Limit: limit}
		return auth.WriteAudit(ctx, tx, auth.AuditEntry{ActorType: auth.ActorSystem, ActorLabel: auditLabel, Action: AuditMassStopResolved,
			EntityType: "platform", Details: map[string]any{"problem_id": r.ID, "since": r.OpenedAt.UTC(), "limit": limit,
				"message": "A complete run held no automatic quarantine back. The engine quarantines automatically again."}})
	})
	if err != nil || ev == nil {
		return err
	}
	e.log.Info("trust engine: mass demotion stop ended", "since", ev.Since)
	if e.events != nil {
		if err := e.events.Publish(ctx, SubjectMassStopResolved, *ev); err != nil {
			e.log.Warn("end of the mass demotion stop not published", "error", err)
		}
	}
	return nil
}

// evaluate reads the data and decides every node. It writes nothing except
// the mass demotion alert.
func (e *Engine) evaluate(ctx context.Context, now time.Time, cfg Config, res *PassResult) ([]*evaluation, error) {
	end := now.Truncate(cfg.ReferenceWindow)
	from7 := end.Add(-time.Duration(cfg.AgreementDays) * 24 * time.Hour)
	from24 := end.Add(-24 * time.Hour)
	from1h := end.Add(-time.Hour)

	list, err := e.loadNodes(ctx)
	if err != nil {
		return nil, err
	}
	res.Nodes = len(list)
	if len(list) == 0 {
		return nil, nil
	}
	state, err := e.loadState(ctx)
	if err != nil {
		return nil, err
	}
	manualAt, err := e.loadManualDecisions(ctx, from7)
	if err != nil {
		return nil, err
	}
	targets, refs, err := e.loadTargets(ctx, from7)
	if err != nil {
		return nil, err
	}
	netHist, err := e.networkHistory(ctx, from7)
	if err != nil {
		return nil, err
	}
	releases, err := e.loadReleases(ctx)
	if err != nil {
		return nil, err
	}

	byID := make(map[uuid.UUID]*nodeRow, len(list))
	since := newLookup[int64](0)
	for i := range list {
		n := &list[i]
		byID[n.ID] = n
		if at, ok := manualAt[n.ID]; ok && at.After(from7) {
			since.add(n.ID.String(), at.Unix())
		}
	}

	// Latency floors: pairs whose fastest result is below the floor are
	// looked at closely; that is rarely more than a handful.
	pairs, err := e.queryPairs(ctx, from7, from24, end, refs)
	if err != nil {
		return nil, err
	}
	floors := newLookup[float64](0)
	suspicious := map[string]bool{}
	noVariance := map[uuid.UUID]bool{}
	for k, p := range pairs {
		n, t := byID[k[0]], targets[k[1]]
		if n == nil {
			continue
		}
		floor, ok := LatencyFloorMs(n.Loc, t.Loc, t.Anycast, cfg)
		if !ok {
			continue
		}
		if p.Min >= 0 && p.Min < floor {
			floors.add(pairKey(k[0].String(), k[1].String()), floor)
			suspicious[k[1].String()] = true
		}
		if p.Lat24h >= distributionMinRuns && p.Stddev24 >= 0 && p.Stddev24 < 0.01 {
			noVariance[k[0]] = true
		}
	}
	suspiciousTargets := make([]string, 0, len(suspicious))
	for t := range suspicious {
		suspiciousTargets = append(suspiciousTargets, t)
	}
	sort.Strings(suspiciousTargets)

	classes, err := e.queryAgreement(ctx, from7, end, refs, since, floors, cfg)
	if err != nil {
		return nil, err
	}
	impossible, err := e.queryImpossible(ctx, from24, end, suspiciousTargets, floors, since)
	if err != nil {
		return nil, err
	}
	results, err := e.queryResults(ctx, from24, end)
	if err != nil {
		return nil, err
	}
	repeats, err := e.queryRepeats(ctx, from24, end)
	if err != nil {
		return nil, err
	}
	beats, err := e.queryHeartbeats(ctx, from7, from24, from1h, end)
	if err != nil {
		return nil, err
	}

	// Who can vouch, who shares a vantage point, who looks like a farm.
	trustedOnline, trustedASNs, trustedAll := 0, map[int64]bool{}, 0
	perspective := map[string]int{}
	var sybilNodes []SybilNode
	for _, n := range list {
		online := n.Status == string(protocol.NodeOnline) || n.Status == string(protocol.NodeDegraded)
		if n.Level == LevelTrusted {
			trustedAll++
			if online {
				trustedOnline++
				if n.ASN != 0 {
					trustedASNs[n.ASN] = true
				}
			}
		}
		if online && n.ASN != 0 && (n.Level == LevelTrusted || n.Level == LevelPending) {
			perspective[fmt.Sprintf("%d %s", n.ASN, n.Country)]++
		}
		sybilNodes = append(sybilNodes, SybilNode{ID: n.ID, ASN: n.ASN, Prefix24: n.Prefix24, Prefix48: n.Prefix48,
			RegisteredAt: n.RegisteredAt, Level: n.Level,
			Fingerprint: Fingerprint(n.OS, n.OSFamily, "", n.Arch, n.Runtime, n.CPUCores, n.MemoryMB, n.Types, n.AgentVersion)})
	}
	vouch := trustedOnline >= cfg.MinPeers && len(trustedASNs) >= cfg.MinPeerASNs
	res.Vouching = vouch
	correlated, err := e.correlate(ctx, list, now, cfg)
	if err != nil {
		return nil, err
	}
	res.CorrelatedPairs = len(correlated)
	sybil := EvaluateSybil(sybilNodes, correlated, now, cfg)
	groups := map[uuid.UUID]bool{}
	for _, r := range sybil {
		if r.Flag != SybilNone && len(r.Members) > 0 {
			groups[r.Members[0]] = true
		}
	}
	res.SybilGroups = len(groups)

	slot := 5 * time.Minute
	evals := make([]*evaluation, 0, len(list))
	for i := range list {
		n := list[i]
		st := state[n.ID]
		in := Inputs{AgeHours: now.Sub(n.RegisteredAt).Hours(), Mobile: n.NetworkType == "MOB", Version: -1}

		hb := beats[n.ID]
		start := from7
		if n.RegisteredAt.After(start) {
			start = n.RegisteredAt.Truncate(slot)
		}
		if expected := int(end.Sub(start)/slot) - hb.MaintSlots; expected > 0 {
			in.ExpectedSlots = expected
			in.UptimeSlots = min(hb.UpSlots, expected)
		}
		in.ClockSamples24h, in.ClockMedian24h = hb.Clock24, hb.ClockMed24
		in.ClockSamples1h, in.ClockMedian1h = hb.Clock1h, hb.ClockMed1h

		in.UsableWindows, in.AgreeingWindows, in.ImpossibleWindows = Tally(classes[n.ID], cfg)

		r := results[n.ID]
		in.Results24h = r.Total
		if r.Total > 0 {
			in.LocalNetworkShare = float64(r.LocalNetwork) / float64(r.Total)
		}
		if r.Compared > 0 {
			in.ComparedResults = r.Compared
			in.NodeFailShare = float64(r.Failed) / float64(r.Compared)
			in.PeerFailShare = r.PeerFailSum / float64(r.Compared)
		}
		h := netHist[n.ID]
		in.AddressChanges7d, in.ASNChanges7d = h[0], h[1]
		in.Version = VersionValue(n.AgentVersion, n.Channel, n.ProtocolVersion, releases)
		in.ImpossibleResults24h = impossible[n.ID]
		in.RepeatedValues = repeats[n.ID]
		in.NoVariance = noVariance[n.ID]
		if n.ASN != 0 {
			k := fmt.Sprintf("%d %s", n.ASN, n.Country)
			in.PerspectiveNodes = perspective[k]
			counted := (n.Status == string(protocol.NodeOnline) || n.Status == string(protocol.NodeDegraded)) &&
				(n.Level == LevelTrusted || n.Level == LevelPending)
			if !counted {
				in.PerspectiveNodes++
			}
		}

		comps := Components(in, cfg)
		score := Score(comps, cfg)
		bd, bq := Runs(score, st.BelowDemote, st.BelowQuarantine, cfg)
		if at, ok := manualAt[n.ID]; ok && at.After(st.EvaluatedAt) {
			// The runs before an operator's decision do not count.
			bd, bq = min(bd, 1), min(bq, 1)
		}
		agreement, _ := in.Agreement()
		sy := sybil[n.ID]
		flag := sy.Flag
		if flag == SybilHard && n.Ownership == "platform" {
			flag = SybilSoft
		}
		validation := time.Time{}
		if n.FirstResultAt != nil {
			validation = *n.FirstResultAt
			if at, ok := manualAt[n.ID]; ok && at.After(validation) {
				validation = at
			}
		}
		ri := RuleInput{Now: now, Level: n.Level, Status: n.Status, Platform: n.Ownership == "platform",
			Score: score, BelowDemoteRuns: bd, BelowQuarantineRuns: bq,
			UsableWindows: in.UsableWindows, Agreement: agreement, NetworkCanVouch: vouch,
			ClockSamples24h: in.ClockSamples24h, ClockMedian24h: in.ClockMedian24h,
			ClockSamples1h: in.ClockSamples1h, ClockMedian1h: in.ClockMedian1h,
			ImpossibleResults24h: in.ImpossibleResults24h, Sybil: flag, SybilTrustedMembers: sy.TrustedMembers,
			ValidationSince: validation}
		if st.StandardSince != nil {
			ri.StandardSince = *st.StandardSince
		}
		evals = append(evals, &evaluation{node: n, inputs: in, components: comps, score: score, belowDemote: bd,
			belowQuarantine: bq, rule: ri, decision: Decide(ri, cfg, true), sybil: sy, prevSybil: st.Sybil,
			historyAt: st.HistoryAt})
	}

	return evals, e.massStop(ctx, evals, trustedAll, now, cfg, res)
}

// correlate records the agent starts of this run and evaluates indicator
// I5 over the last correlated_days.
func (e *Engine) correlate(ctx context.Context, list []nodeRow, now time.Time, cfg Config) ([]CorrelatedPair, error) {
	from := now.Add(-time.Duration(cfg.CorrelatedDays) * 24 * time.Hour)
	if err := e.recordStarts(ctx, list, from); err != nil {
		return nil, err
	}
	starts, err := e.loadStarts(ctx, from)
	if err != nil {
		return nil, err
	}
	offline, heard, err := e.queryOffline(ctx, from, now, cfg.OfflineGap)
	if err != nil {
		return nil, err
	}
	registered := make(map[uuid.UUID]time.Time, len(list))
	for _, n := range list {
		registered[n.ID] = n.RegisteredAt
		if !heard[n.ID] {
			// No heartbeat in the whole period, so node_metrics has no gap row.
			start := from
			if n.RegisteredAt.After(start) {
				start = n.RegisteredAt
			}
			offline[n.ID] = []Span{{From: start, To: now}}
		}
	}
	return Correlate(CorrelationInput{From: from, To: now, Registered: registered, Offline: offline, Starts: starts}, cfg), nil
}

// massStop drops the automatic quarantines of this run when, together with
// those of the last hour, they exceed the limit. Many nodes failing the same
// check at once points at a reference target or at the platform.
func (e *Engine) massStop(ctx context.Context, evals []*evaluation, trusted int, now time.Time, cfg Config, res *PassResult) error {
	var auto []*evaluation
	for _, ev := range evals {
		if ev.decision.Quarantine && ev.decision.Changed(ev.node.Level) {
			auto = append(auto, ev)
		}
	}
	if len(auto) == 0 {
		return nil
	}
	recent, err := e.recentAutoQuarantines(ctx, now.Add(-time.Hour))
	if err != nil {
		return err
	}
	limit := MassStopLimit(trusted, cfg)
	res.limit = limit
	if recent+len(auto) <= limit {
		return nil
	}
	res.MassStop = true
	ids := make([]string, 0, len(auto))
	for _, ev := range auto {
		ev.decision = Decide(ev.rule, cfg, false)
		res.HeldBack = append(res.HeldBack, ev.node.ID)
		ids = append(ids, ev.node.ID.String())
	}
	e.log.Error("trust engine: mass demotion stop, automatic quarantines held back for an operator",
		"held_back", len(auto), "recent", recent, "limit", limit)
	// The stop is announced once: while it is open, later runs that hold
	// quarantines back only update it.
	var ev *MassStopEvent
	err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		details := map[string]any{"held_back": len(auto), "recent_quarantines": recent, "limit": limit}
		p, opened, err := problems.Open(ctx, tx, problems.KindTrustMassStop, "", now, details)
		if err != nil {
			return err
		}
		if !opened {
			if p.ID == uuid.Nil {
				return nil
			}
			return problems.Update(ctx, tx, p.ID, now, details)
		}
		ev = &MassStopEvent{At: now, HeldBack: len(auto), Recent: recent, Limit: limit, ProblemID: p.ID}
		return auth.WriteAudit(ctx, tx, auth.AuditEntry{ActorType: auth.ActorSystem, ActorLabel: auditLabel, Action: AuditMassStop,
			EntityType: "platform", Details: map[string]any{"held_back": ids, "recent_quarantines": recent, "limit": limit, "problem_id": p.ID,
				"message": "More nodes would be quarantined automatically than the limit allows. None were. An operator should check the reference targets and the platform."}})
	})
	if err != nil || ev == nil {
		return err
	}
	if e.events != nil {
		if err := e.events.Publish(ctx, SubjectMassStop, *ev); err != nil {
			// The audit row and the health component still tell the operator.
			e.log.Warn("mass demotion stop not published", "error", err)
		}
	}
	return nil
}

// apply writes the outcome of one node in one transaction and publishes the
// node event after the commit.
func (e *Engine) apply(ctx context.Context, ev *evaluation, now time.Time, cfg Config, res *PassResult) error {
	n := ev.node
	out := &nodes.Outbox{}
	changed := false
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		var level, status, health string
		err := tx.QueryRow(ctx, `SELECT trust_level, status, health FROM nodes WHERE id = $1 FOR UPDATE`, n.ID).Scan(&level, &status, &health)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("trust: lock node: %w", err)
		}
		dec := ev.decision
		// An operator acted while the engine was computing: the operator wins.
		change := dec.Changed(n.Level) && level == n.Level && status == n.Status
		if !change {
			dec = Decision{To: level, StandardSince: dec.StandardSince}
		}

		wantHealth := health
		switch {
		case ev.sybil.Flag != SybilNone:
			wantHealth = nodes.HealthSuspicious
		case health == nodes.HealthSuspicious:
			wantHealth = nodes.HealthUnknown // the node monitor takes it from here
		}
		score := float32(ev.score)
		if _, err := tx.Exec(ctx, `UPDATE nodes SET trust_score = $2, health = $3,
				updated_at = CASE WHEN trust_score IS DISTINCT FROM $2 OR health IS DISTINCT FROM $3 THEN $4 ELSE updated_at END
			WHERE id = $1`, n.ID, score, wantHealth, now); err != nil {
			return fmt.Errorf("trust: update node: %w", err)
		}

		if change {
			changed = true
			if err := e.changeLevel(ctx, tx, out, ev, dec, status, wantHealth, now); err != nil {
				return err
			}
		}
		if err := e.sybilEvent(ctx, tx, ev, health, wantHealth, now); err != nil {
			return err
		}

		historyAt := ev.historyAt
		if change || historyAt == nil || now.Truncate(time.Hour).After(historyAt.Truncate(time.Hour)) {
			prev, rule := "", ""
			if change {
				prev, rule = n.Level, dec.Rule
			}
			comps, _ := json.Marshal(ev.components)
			if _, err := tx.Exec(ctx, `INSERT INTO node_trust_scores (id, node_id, computed_at, score, level, components, previous_level, rule)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, platform.NewID(), n.ID, now, score, dec.To, comps, prev, rule); err != nil {
				return fmt.Errorf("trust: insert history: %w", err)
			}
			historyAt = &now
		}

		inputs := map[string]any{"inputs": ev.inputs, "weakest": Weakest(ev.components)}
		if a, ok := ev.inputs.Agreement(); ok {
			inputs["agreement"] = math.Round(a*10000) / 10000
		}
		if ev.sybil.Flag != SybilNone {
			inputs["sybil"] = ev.sybil
		}
		raw, err := json.Marshal(inputs)
		if err != nil {
			return fmt.Errorf("trust: encode inputs: %w", err)
		}
		var standard *time.Time
		if !dec.StandardSince.IsZero() && dec.To == LevelReduced {
			standard = &dec.StandardSince
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO node_trust_state (node_id, evaluated_at, score, below_demote_runs, below_quarantine_runs, standard_since, history_at, sybil, inputs)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (node_id) DO UPDATE SET evaluated_at = EXCLUDED.evaluated_at, score = EXCLUDED.score,
				below_demote_runs = EXCLUDED.below_demote_runs, below_quarantine_runs = EXCLUDED.below_quarantine_runs,
				standard_since = EXCLUDED.standard_since, history_at = EXCLUDED.history_at, sybil = EXCLUDED.sybil,
				inputs = EXCLUDED.inputs`,
			n.ID, now, score, ev.belowDemote, ev.belowQuarantine, standard, historyAt, ev.sybil.Flag, raw); err != nil {
			return fmt.Errorf("trust: write state: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if changed {
		res.Changes[n.Level+"->"+ev.decision.To]++
		e.log.Info("trust level changed", "node", n.Name, "from", n.Level, "to", ev.decision.To, "rule", ev.decision.Rule, "score", ev.score)
	}
	out.Flush(ctx, e.events, e.log)
	return nil
}

func (e *Engine) changeLevel(ctx context.Context, tx pgx.Tx, out *nodes.Outbox, ev *evaluation, dec Decision, status, health string, now time.Time) error {
	n := ev.node
	details := map[string]any{"trust_from": n.Level, "trust_to": dec.To, "rule": dec.Rule, "reason": dec.Reason,
		"score": ev.score, "components": ev.components}
	if dec.To == LevelQuarantined {
		// Through the status as well, so that the operator's
		// release_quarantine applies and the agent gets a stopped plan.
		if err := nodectl.SetStatus(ctx, tx, protocol.NodeQuarantined, dec.Reason, n.ID); err != nil {
			return err
		}
		details["from"], details["to"], details["health"] = status, string(protocol.NodeQuarantined), health
		if err := nodes.RecordEvent(ctx, tx, out, bus.NodeEventStatus, nodes.Event{NodeID: n.ID, Name: n.Name, At: now,
			Kind: nodes.KindStatusChange, Severity: "warning", Details: details,
			Message: "Quarantined by the trust engine: " + dec.Reason}); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE nodes SET trust_level = $2, updated_at = $3 WHERE id = $1`, n.ID, dec.To, now); err != nil {
			return fmt.Errorf("trust: set level: %w", err)
		}
		if _, err := nodectl.BumpPlan(ctx, tx, n.ID); err != nil {
			return err
		}
		severity := "info"
		if dec.To == LevelReduced {
			severity = "warning"
		}
		details["field"], details["from"], details["to"] = "trust_level", n.Level, dec.To
		if err := nodes.RecordEvent(ctx, tx, out, bus.NodeEventStatus, nodes.Event{NodeID: n.ID, Name: n.Name, At: now,
			Kind: nodes.KindStatusChange, Severity: severity, Details: details,
			Message: fmt.Sprintf("Trust level changed from %s to %s. %s", n.Level, dec.To, dec.Reason)}); err != nil {
			return err
		}
	}
	return auth.WriteAudit(ctx, tx, auth.AuditEntry{ActorType: auth.ActorSystem, ActorLabel: auditLabel, Action: AuditLevelChange,
		EntityType: "node", EntityID: n.ID.String(), Details: details})
}

// sybilEvent writes a security event when a node gets a flag or loses it.
// Only operators read node events; the owner never sees the indicators.
func (e *Engine) sybilEvent(ctx context.Context, tx pgx.Tx, ev *evaluation, health, wantHealth string, now time.Time) error {
	flag := ev.sybil.Flag
	if flag == ev.prevSybil && wantHealth == health {
		return nil
	}
	var (
		msg      string
		severity = "warning"
		details  = map[string]any{}
	)
	switch {
	case flag != SybilNone && flag != ev.prevSybil:
		msg = fmt.Sprintf("Sybil indicators %v fired for a group of %d nodes (%s flag).", ev.sybil.Indicators, len(ev.sybil.Members), flag)
		if flag == SybilHard {
			severity = "critical"
		}
		details = map[string]any{"flag": flag, "indicators": ev.sybil.Indicators, "group_score": ev.sybil.Score,
			"members": ev.sybil.Members, "trusted_members": ev.sybil.TrustedMembers}
	case flag == SybilNone && (ev.prevSybil != SybilNone || health == nodes.HealthSuspicious):
		msg, severity = "Sybil flag cleared: no indicator fired within the memory period.", "info"
		details = map[string]any{"flag": "", "previous_flag": ev.prevSybil}
	default:
		return nil
	}
	return nodes.RecordEvent(ctx, tx, nil, "", nodes.Event{NodeID: ev.node.ID, Name: ev.node.Name, At: now,
		Kind: nodes.KindSecurity, Severity: severity, Message: msg, Details: details})
}

// prune applies the retention of node_trust_scores: hourly rows for
// history_days, level changes for level_change_days.
func (e *Engine) prune(ctx context.Context, now time.Time, cfg Config) error {
	hourly := now.Add(-time.Duration(cfg.HistoryDays) * 24 * time.Hour)
	changes := now.Add(-time.Duration(cfg.LevelChangeDays) * 24 * time.Hour)
	_, err := e.pool.Exec(ctx, `DELETE FROM node_trust_scores
		WHERE (previous_level = '' AND computed_at < $1) OR computed_at < $2`, hourly, changes)
	if err != nil {
		return fmt.Errorf("trust: prune history: %w", err)
	}
	// The newest start of a node stays: it tells the next run whether the
	// agent was updated.
	if _, err := e.pool.Exec(ctx, `DELETE FROM node_agent_starts s
		WHERE started_at < $1 AND EXISTS (SELECT 1 FROM node_agent_starts n WHERE n.node_id = s.node_id AND n.started_at > s.started_at)`,
		now.Add(-time.Duration(cfg.CorrelatedDays)*24*time.Hour)); err != nil {
		return fmt.Errorf("trust: prune agent starts: %w", err)
	}
	return nil
}
