package healthboard

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/problems"
)

// SubjectInstance carries InstanceEvent: a server process stopped writing
// its reports, reports again, or was retired by an operator. The
// notification engine turns them into platform.problem and
// platform.problem.resolved (cmd/netpulse-server/busevents.go).
const SubjectInstance = "np.events.platform.instance"

// Actions of an InstanceEvent.
const (
	InstanceSilent    = "silent"
	InstanceReporting = "reporting"
	InstanceRetired   = "retired"
)

// States of an Instance.
const (
	StateReporting = "reporting" // its last report is fresh
	StateLate      = "late"      // stale, not yet silent long enough to be announced
	StateSilent    = "silent"    // announced as a platform problem
)

// instanceLockKey makes one process at a time judge the instances.
const instanceLockKey int64 = 0x4e505f494e5354 // "NP_INST"

// keepResolved is how long ended problems stay in platform_problems.
const keepResolved = 90 * 24 * time.Hour

// Errors of Retire.
var (
	ErrUnknownInstance   = errors.New("healthboard: unknown instance")
	ErrInstanceReporting = errors.New("healthboard: the instance still reports")
)

// InstanceEvent is the payload on SubjectInstance.
type InstanceEvent struct {
	Action    string    `json:"action"` // silent, reporting, retired
	Instance  string    `json:"instance"`
	ProblemID uuid.UUID `json:"problem_id"`
	// Since is when the process was announced as silent. Every event of one
	// problem carries the same Since and ProblemID.
	Since      time.Time `json:"since"`
	LastReport time.Time `json:"last_report"` // the last report before it fell silent
	Components []string  `json:"components,omitempty"`
	At         time.Time `json:"at"`
}

// Instance is one server process as the operations center shows it.
type Instance struct {
	Name        string
	Self        bool
	State       string // reporting, late, silent
	Components  []string
	LastReport  time.Time // zero when no report is left (deleted after Forget)
	SilentSince *time.Time
}

type instanceReport struct {
	Name       string
	LastReport time.Time
	Components []string
}

type instanceBack struct {
	problem problems.Problem
	report  instanceReport
}

// decideInstances is the rule of the watcher. A process whose newest report
// is older than silentAfter is raised, unless a problem of it is open. An
// open problem ends when the process reports again: a report newer than the
// one it fell silent with, and fresh.
func decideInstances(reports []instanceReport, open []problems.Problem, now time.Time, silentAfter, staleAfter time.Duration) (raise []instanceReport, back []instanceBack) {
	openOf := make(map[string]problems.Problem, len(open))
	for _, p := range open {
		openOf[p.Subject] = p
	}
	for _, r := range reports {
		p, isOpen := openOf[r.Name]
		if !isOpen {
			if now.Sub(r.LastReport) > silentAfter {
				raise = append(raise, r)
			}
			continue
		}
		last := problemTime(p, "last_report_at")
		if r.LastReport.After(last) && now.Sub(r.LastReport) <= staleAfter {
			back = append(back, instanceBack{problem: p, report: r})
		}
	}
	return raise, back
}

func problemTime(p problems.Problem, key string) time.Time {
	s, _ := p.Details[key].(string)
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func problemStrings(p problems.Problem, key string) []string {
	raw, _ := p.Details[key].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (b *Board) reports(ctx context.Context, q pgx.Tx) ([]instanceReport, error) {
	rows, err := q.Query(ctx, `SELECT instance, max(checked_at), array_agg(component ORDER BY component)
		FROM component_health GROUP BY instance ORDER BY instance`)
	if err != nil {
		return nil, fmt.Errorf("healthboard: instances: %w", err)
	}
	defer rows.Close()
	var out []instanceReport
	for rows.Next() {
		var r instanceReport
		if err := rows.Scan(&r.Name, &r.LastReport, &r.Components); err != nil {
			return nil, fmt.Errorf("healthboard: instances: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CheckInstances raises a platform problem for every server process that
// stopped reporting and ends it when the process reports again. One process
// at a time does the work (advisory lock); the row in platform_problems makes
// sure that each problem is announced once. Until this process has run for
// SilentAfter it judges nobody: after a restart of the whole platform the
// other processes need that time to report.
func (b *Board) CheckInstances(ctx context.Context) error {
	now := b.d.Now().UTC()
	if now.Sub(b.started) < b.cfg.SilentAfter {
		return nil
	}
	var events []InstanceEvent
	err := pgx.BeginFunc(ctx, b.d.Pool, func(tx pgx.Tx) error {
		events = nil
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, instanceLockKey).Scan(&locked); err != nil {
			return fmt.Errorf("healthboard: lock: %w", err)
		}
		if !locked {
			return nil
		}
		reports, err := b.reports(ctx, tx)
		if err != nil {
			return err
		}
		open, err := problems.OpenOf(ctx, tx, problems.KindInstanceSilent)
		if err != nil {
			return err
		}
		raise, back := decideInstances(reports, open, now, b.cfg.SilentAfter, b.cfg.StaleAfter)
		for _, r := range raise {
			p, opened, err := problems.Open(ctx, tx, problems.KindInstanceSilent, r.Name, now, map[string]any{
				"last_report_at": r.LastReport.UTC().Format(time.RFC3339Nano), "components": r.Components})
			if err != nil {
				return err
			}
			if opened {
				events = append(events, InstanceEvent{Action: InstanceSilent, Instance: r.Name, ProblemID: p.ID, Since: p.OpenedAt,
					LastReport: r.LastReport.UTC(), Components: r.Components, At: now})
			}
		}
		for _, bk := range back {
			p, resolved, err := problems.Resolve(ctx, tx, bk.problem.ID, now, problems.Recovered, map[string]any{
				"reported_again_at": bk.report.LastReport.UTC().Format(time.RFC3339Nano)})
			if err != nil {
				return err
			}
			if resolved {
				events = append(events, InstanceEvent{Action: InstanceReporting, Instance: p.Subject, ProblemID: p.ID, Since: p.OpenedAt,
					LastReport: problemTime(p, "last_report_at"), Components: bk.report.Components, At: now})
			}
		}
		if now.Sub(b.prunedAt) >= time.Hour {
			if _, err := problems.Prune(ctx, tx, now.Add(-keepResolved)); err != nil {
				return err
			}
			b.prunedAt = now
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, ev := range events {
		if ev.Action == InstanceSilent {
			b.d.Logger.Error("server process stopped reporting", "instance", ev.Instance, "last_report", ev.LastReport)
		} else {
			b.d.Logger.Info("server process reports again", "instance", ev.Instance)
		}
		b.publishInstance(ctx, ev)
	}
	return nil
}

func (b *Board) publishInstance(ctx context.Context, ev InstanceEvent) {
	if b.d.Events == nil {
		return
	}
	// The row is written: a lost event is not sent again, the operations
	// center still shows the process.
	if err := b.d.Events.Publish(ctx, SubjectInstance, ev); err != nil {
		b.d.Logger.Warn("instance event not published", "instance", ev.Instance, "action", ev.Action, "error", err)
	}
}

// Instances lists the server processes that report, reported or are
// announced as silent, this process first, then by name.
func (b *Board) Instances(ctx context.Context) ([]Instance, error) {
	now := b.d.Now().UTC()
	var out []Instance
	err := pgx.BeginFunc(ctx, b.d.Pool, func(tx pgx.Tx) error {
		out = nil
		reports, err := b.reports(ctx, tx)
		if err != nil {
			return err
		}
		open, err := problems.OpenOf(ctx, tx, problems.KindInstanceSilent)
		if err != nil {
			return err
		}
		byName := map[string]int{}
		for _, r := range reports {
			in := Instance{Name: r.Name, Self: r.Name == b.d.Instance, Components: r.Components, LastReport: r.LastReport.UTC(), State: StateLate}
			if now.Sub(r.LastReport) <= b.cfg.StaleAfter {
				in.State = StateReporting
			}
			byName[r.Name] = len(out)
			out = append(out, in)
		}
		for _, p := range open {
			since := p.OpenedAt.UTC()
			i, ok := byName[p.Subject]
			if !ok {
				// The reports were deleted after Forget; the problem is still open.
				out = append(out, Instance{Name: p.Subject, Self: p.Subject == b.d.Instance, Components: problemStrings(p, "components")})
				i = len(out) - 1
				if last := problemTime(p, "last_report_at"); !last.IsZero() {
					out[i].LastReport = last
				}
			}
			out[i].SilentSince = &since
			if out[i].State != StateReporting {
				out[i].State = StateSilent
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Self != out[j].Self {
			return out[i].Self
		}
		return out[i].Name < out[j].Name
	})
	return out, err
}

// Retire removes a server process that will not come back: its reports are
// deleted and its silent problem, if one is open, ends as retired. A process
// that still reports cannot be retired. audit is called inside the
// transaction, so the change and its audit row commit together.
func (b *Board) Retire(ctx context.Context, name string, audit func(ctx context.Context, tx pgx.Tx, details map[string]any) error) (Instance, error) {
	now := b.d.Now().UTC()
	var (
		out Instance
		ev  *InstanceEvent
	)
	err := pgx.BeginFunc(ctx, b.d.Pool, func(tx pgx.Tx) error {
		ev = nil
		// Wait for a running check, so it cannot raise the process again
		// from reports this call deletes.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, instanceLockKey); err != nil {
			return fmt.Errorf("healthboard: lock: %w", err)
		}
		var (
			last       *time.Time
			components []string
		)
		if err := tx.QueryRow(ctx, `SELECT max(checked_at), coalesce(array_agg(component ORDER BY component) FILTER (WHERE component IS NOT NULL), '{}')
			FROM component_health WHERE instance = $1`, name).Scan(&last, &components); err != nil {
			return fmt.Errorf("healthboard: retire: %w", err)
		}
		p, isOpen, err := problems.Current(ctx, tx, problems.KindInstanceSilent, name)
		if err != nil {
			return err
		}
		if last == nil && !isOpen {
			return ErrUnknownInstance
		}
		if name == b.d.Instance || (last != nil && now.Sub(*last) <= b.cfg.StaleAfter) {
			return ErrInstanceReporting
		}
		out = Instance{Name: name, State: StateLate, Components: components}
		if last != nil {
			out.LastReport = last.UTC()
		}
		if _, err := tx.Exec(ctx, `DELETE FROM component_health WHERE instance = $1`, name); err != nil {
			return fmt.Errorf("healthboard: retire: %w", err)
		}
		details := map[string]any{"instance": name, "components": components}
		if last != nil {
			details["last_report_at"] = last.UTC()
		}
		if isOpen {
			since := p.OpenedAt.UTC()
			out.State, out.SilentSince = StateSilent, &since
			if len(out.Components) == 0 {
				out.Components = problemStrings(p, "components")
			}
			if out.LastReport.IsZero() {
				out.LastReport = problemTime(p, "last_report_at")
			}
			r, resolved, err := problems.Resolve(ctx, tx, p.ID, now, problems.Retired, map[string]any{"retired_at": now.Format(time.RFC3339Nano)})
			if err != nil {
				return err
			}
			if resolved {
				details["problem_id"] = r.ID
				ev = &InstanceEvent{Action: InstanceRetired, Instance: name, ProblemID: r.ID, Since: r.OpenedAt.UTC(),
					LastReport: out.LastReport, Components: out.Components, At: now}
			}
		}
		if audit != nil {
			return audit(ctx, tx, details)
		}
		return nil
	})
	if err != nil {
		return Instance{}, err
	}
	if ev != nil {
		b.publishInstance(ctx, *ev)
	}
	return out, nil
}
