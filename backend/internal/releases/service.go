package releases

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Event kinds.
const (
	// KindUpdate is the node_events kind and the np.events.node.<kind> of a
	// change in a node's update state.
	KindUpdate = "update"
	// EventPaused is published on np.events.rollout.paused when a rollout
	// is paused because of its failure share.
	EventPaused = "paused"
)

// Deps are the dependencies of a Service.
type Deps struct {
	// Keys are the release keys (NETPULSE_RELEASE_KEY). Without a key no
	// release is offered.
	Keys   []ed25519.PublicKey
	Events bus.Publisher // optional
	Clock  platform.Clock
	Logger *slog.Logger
	// CacheTTL is how long the list of running rollouts is reused. A pause
	// in the admin API takes effect after at most this long. Default 15 s,
	// negative: no cache.
	CacheTTL time.Duration
}

// Service offers releases and follows their rollouts.
type Service struct {
	d Deps

	mu       sync.Mutex
	list     []*rollout
	loadedAt time.Time
	warned   map[string]bool // "release id/os/arch" whose artifact did not verify
}

// New creates a Service.
func New(d Deps) *Service {
	if d.Clock == nil {
		d.Clock = platform.SystemClock()
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.CacheTTL == 0 {
		d.CacheTTL = 15 * time.Second
	}
	return &Service{d: d, warned: map[string]bool{}}
}

// Keys returns the configured release keys.
func (s *Service) Keys() []ed25519.PublicKey { return s.d.Keys }

// Invalidate drops the cached rollouts, so the next offer reads them again.
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.list = nil
	s.mu.Unlock()
}

// active returns the running rollouts of available releases with their
// verified artifacts.
func (s *Service) active(ctx context.Context, q platform.Querier) ([]*rollout, error) {
	if len(s.d.Keys) == 0 {
		return nil, nil
	}
	now := s.d.Clock.Now()
	s.mu.Lock()
	if s.list != nil && s.d.CacheTTL > 0 && now.Sub(s.loadedAt) < s.d.CacheTTL {
		list := s.list
		s.mu.Unlock()
		return list, nil
	}
	s.mu.Unlock()

	rows, err := q.Query(ctx, `
		SELECT o.id, r.id, r.version, r.channel, r.min_protocol, r.released_at, o.group_id, o.group_scoped, o.percent, r.manifest
		FROM agent_rollouts o JOIN agent_releases r ON r.id = o.release_id
		WHERE o.status = 'running' AND r.status = 'available' AND o.percent > 0
		ORDER BY o.started_at NULLS LAST, o.id`)
	if err != nil {
		return nil, fmt.Errorf("releases: load rollouts: %w", err)
	}
	defer rows.Close()
	list := []*rollout{}
	for rows.Next() {
		o := &rollout{Artifacts: map[string]protocol.ReleaseArtifact{}}
		var manifest []byte
		if err := rows.Scan(&o.ID, &o.ReleaseID, &o.Version, &o.Channel, &o.MinProtocol, &o.ReleasedAt, &o.GroupID, &o.GroupScoped, &o.Percent, &manifest); err != nil {
			return nil, fmt.Errorf("releases: load rollouts: %w", err)
		}
		var m struct {
			Artifacts []protocol.ReleaseArtifact `json:"artifacts"`
		}
		if err := json.Unmarshal(manifest, &m); err != nil {
			s.warn(ctx, o.ReleaseID.String(), "release manifest is not readable, the release is not offered", o.Version, err)
			continue
		}
		for _, a := range m.Artifacts {
			if err := CheckArtifact(o.Version, a, s.d.Keys); err != nil {
				s.warn(ctx, o.ReleaseID.String()+"/"+a.OS+"/"+a.Arch, "release artifact does not verify with a release key, it is not offered", o.Version, err)
				continue
			}
			o.Artifacts[a.OS+"/"+a.Arch] = a
		}
		if len(o.Artifacts) > 0 {
			list = append(list, o)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("releases: load rollouts: %w", err)
	}
	s.mu.Lock()
	s.list, s.loadedAt = list, now
	s.mu.Unlock()
	return list, nil
}

func (s *Service) warn(ctx context.Context, key, msg, version string, err error) {
	s.mu.Lock()
	seen := s.warned[key]
	s.warned[key] = true
	s.mu.Unlock()
	if !seen {
		s.d.Logger.WarnContext(ctx, msg, "version", version, "error", err.Error())
	}
}

// Offer is the release a node is offered.
type Offer struct {
	RolloutID uuid.UUID
	ReleaseID uuid.UUID
	Version   string
	// Release carries exactly one artifact: the one for the node's platform.
	Release protocol.ReleaseInfo
}

// Summary is the form of HeartbeatResponse.Update: the release without
// artifacts.
func (o *Offer) Summary() *protocol.ReleaseInfo {
	info := o.Release
	info.Artifacts = nil
	return &info
}

// Offer returns the release offered to the node, or nil.
func (s *Service) Offer(ctx context.Context, q platform.Querier, n Node) (*Offer, error) {
	list, err := s.active(ctx, q)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	var groups []uuid.UUID
	for _, o := range list {
		if o.GroupID != nil && o.candidate(n) {
			groups = append(groups, *o.GroupID)
		}
	}
	member := map[uuid.UUID]bool{}
	if len(groups) > 0 {
		rows, err := q.Query(ctx, `SELECT group_id FROM node_group_members WHERE node_id = $1 AND group_id = ANY($2)`, n.ID, groups)
		if err != nil {
			return nil, fmt.Errorf("releases: group membership: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return nil, fmt.Errorf("releases: group membership: %w", err)
		}
		for _, id := range ids {
			member[id] = true
		}
	}
	o := pick(n, list, func(g uuid.UUID) bool { return member[g] })
	if o == nil {
		return nil, nil
	}
	art := o.Artifacts[n.OS+"/"+n.Arch]
	return &Offer{
		RolloutID: o.ID, ReleaseID: o.ReleaseID, Version: o.Version,
		Release: protocol.ReleaseInfo{
			Version: o.Version, Channel: o.Channel, MinProtocol: o.MinProtocol, ReleasedAt: o.ReleasedAt.UTC(),
			Artifacts: []protocol.ReleaseArtifact{art},
		},
	}, nil
}

// Fetched records that the node fetched the release of the rollout. A node
// that fetched it before keeps its state.
func (s *Service) Fetched(ctx context.Context, q platform.Querier, rolloutID, nodeID uuid.UUID, at time.Time) error {
	_, err := q.Exec(ctx, `INSERT INTO agent_rollout_nodes (rollout_id, node_id, state, fetched_at, changed_at) VALUES ($1, $2, 'fetched', $3, $3)
		ON CONFLICT (rollout_id, node_id) DO NOTHING`, rolloutID, nodeID, at)
	if err != nil {
		return fmt.Errorf("releases: record fetch: %w", err)
	}
	return nil
}

// Change is a node whose update state in a rollout changed.
type Change struct {
	RolloutID uuid.UUID
	State     string
}

// stateOf maps an update report to the state stored in agent_rollout_nodes.
func stateOf(r *protocol.UpdateReport) string {
	switch r.State {
	case protocol.UpdateStaged:
		return "staged"
	case protocol.UpdateUpdated:
		return "updated"
	case protocol.UpdateFailed, protocol.UpdateRolledBack:
		return "failed"
	}
	return ""
}

// errorClass keeps the reason short and free of anything but a word.
func errorClass(s string) string {
	out := make([]byte, 0, 32)
	for i := 0; i < len(s) && len(out) < 32; i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			out = append(out, c)
		}
	}
	return string(out)
}

// Record applies the update report of a heartbeat to the rollouts the node
// fetched that release from, and writes a node event for every change. It
// runs inside the heartbeat transaction; out collects the bus messages.
func (s *Service) Record(ctx context.Context, q platform.Querier, out *nodes.Outbox, nodeID uuid.UUID, name string, rep *protocol.UpdateReport, at time.Time) ([]Change, error) {
	if rep == nil || !protocol.ValidVersion(rep.Version) {
		return nil, nil
	}
	state := stateOf(rep)
	if state == "" {
		return nil, nil
	}
	class := ""
	if state == "failed" {
		class = errorClass(rep.Error)
	}
	rows, err := q.Query(ctx, `
		UPDATE agent_rollout_nodes n SET state = $3, error = $4, changed_at = $5
		FROM agent_rollouts o JOIN agent_releases r ON r.id = o.release_id
		WHERE n.node_id = $1 AND n.rollout_id = o.id AND r.version = $2 AND (n.state <> $3 OR n.error <> $4)
		RETURNING n.rollout_id`, nodeID, rep.Version, state, class, at)
	if err != nil {
		return nil, fmt.Errorf("releases: record report: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("releases: record report: %w", err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	changes := make([]Change, 0, len(ids))
	for _, id := range ids {
		changes = append(changes, Change{RolloutID: id, State: state})
	}
	ev := nodes.Event{NodeID: nodeID, Name: name, At: at, Kind: KindUpdate,
		Details: map[string]any{"version": rep.Version, "state": rep.State, "rollout_ids": ids}}
	switch rep.State {
	case protocol.UpdateStaged:
		ev.Message = "The agent downloaded and verified release " + rep.Version + " and restarts into it."
	case protocol.UpdateUpdated:
		ev.Message = "The agent runs release " + rep.Version + "."
	case protocol.UpdateFailed:
		ev.Severity, ev.Message = "warning", "The agent did not install release "+rep.Version+"."
		ev.Details["error"] = class
	case protocol.UpdateRolledBack:
		ev.Severity, ev.Message = "warning", "Release "+rep.Version+" did not start; the agent went back to the previous version."
		ev.Details["error"] = class
	}
	if err := nodes.RecordEvent(ctx, q, out, KindUpdate, ev); err != nil {
		return nil, err
	}
	return changes, nil
}

// Evaluate recounts the rollouts that changed and pauses a running rollout
// whose failure share passed max_failure_pct with this change. It uses its
// own transactions, after the heartbeat committed.
func (s *Service) Evaluate(ctx context.Context, pool *pgxpool.Pool, changes []Change) error {
	failed := map[uuid.UUID]bool{}
	var order []uuid.UUID
	for _, c := range changes {
		if _, ok := failed[c.RolloutID]; !ok {
			order = append(order, c.RolloutID)
		}
		failed[c.RolloutID] = failed[c.RolloutID] || c.State == "failed"
	}
	var errs []error
	for _, id := range order {
		if err := s.evaluate(ctx, pool, id, failed[id]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) evaluate(ctx context.Context, pool *pgxpool.Pool, id uuid.UUID, newFailure bool) error {
	now := s.d.Clock.Now()
	var out nodes.Outbox
	paused := false
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		out = nodes.Outbox{}
		var (
			status, version string
			maxFailure      int
			releaseID       uuid.UUID
		)
		err := tx.QueryRow(ctx, `SELECT o.status, o.max_failure_pct, o.release_id, r.version
			FROM agent_rollouts o JOIN agent_releases r ON r.id = o.release_id WHERE o.id = $1 FOR UPDATE OF o`, id).
			Scan(&status, &maxFailure, &releaseID, &version)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		c, err := count(ctx, tx, id)
		if err != nil {
			return err
		}
		stats := c.Stats(now)
		raw := func() ([]byte, error) { return json.Marshal(stats) }
		if status == "running" && newFailure && ShouldPause(c, maxFailure) {
			paused = true
			pause := map[string]any{"at": now.UTC(), "failed": c.Failed, "finished": c.Finished(), "failure_pct": c.FailurePct(),
				"max_failure_pct": maxFailure}
			stats["auto_paused"] = pause
			b, err := raw()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE agent_rollouts SET status = 'paused', stats = stats || $2::jsonb WHERE id = $1`, id, b); err != nil {
				return err
			}
			details := map[string]any{"release_id": releaseID, "release_version": version, "from": "running", "to": "paused",
				"reason": "failure share above max_failure_pct"}
			for k, v := range pause {
				details[k] = v
			}
			if err := auth.WriteAudit(ctx, tx, auth.AuditEntry{ActorType: auth.ActorSystem, ActorLabel: "rollout monitor",
				Action: "rollout.auto_pause", EntityType: "agent_rollout", EntityID: id.String(), Details: details}); err != nil {
				return err
			}
			event := map[string]any{"rollout_id": id, "release_id": releaseID, "release_version": version}
			for k, v := range pause {
				event[k] = v
			}
			out.Add(bus.SubjectRolloutEvents+"."+EventPaused, event)
			return nil
		}
		b, err := raw()
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE agent_rollouts SET stats = stats || $2::jsonb WHERE id = $1`, id, b)
		return err
	})
	if err != nil {
		return fmt.Errorf("releases: evaluate rollout %s: %w", id, err)
	}
	if paused {
		s.Invalidate()
		s.d.Logger.WarnContext(ctx, "rollout paused: too many failed updates", "rollout_id", id.String())
	}
	out.Flush(ctx, s.d.Events, s.d.Logger)
	return nil
}

func count(ctx context.Context, q platform.Querier, id uuid.UUID) (Counts, error) {
	c := Counts{Errors: map[string]int{}}
	rows, err := q.Query(ctx, `SELECT state, error, count(*)::int FROM agent_rollout_nodes WHERE rollout_id = $1 GROUP BY state, error`, id)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var state, class string
		var n int
		if err := rows.Scan(&state, &class, &n); err != nil {
			return c, err
		}
		switch state {
		case "fetched":
			c.Fetched += n
		case "staged":
			c.Staged += n
		case "updated":
			c.Updated += n
		case "failed":
			c.Failed += n
			if class == "" {
				class = "unknown"
			}
			c.Errors[class] += n
		}
	}
	return c, rows.Err()
}
