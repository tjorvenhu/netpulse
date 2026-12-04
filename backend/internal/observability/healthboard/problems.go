package healthboard

import (
	"context"
	"sync"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// SubjectComponent carries ComponentEvent: a server component of this
// process failed, or works again after a failure was reported. The
// notification engine turns a failure into platform.problem
// (cmd/netpulse-server/busevents.go).
const SubjectComponent = "np.events.platform.component"

// Actions of a ComponentEvent.
const (
	ComponentFailing   = "failing"
	ComponentRecovered = "recovered"
)

// ComponentEvent is the payload on SubjectComponent.
type ComponentEvent struct {
	Action    string `json:"action"` // failing, recovered
	Component string `json:"component"`
	Instance  string `json:"instance"`
	Detail    string `json:"detail,omitempty"` // detail of the check, English
	// Since is when this process first saw the component failing. Every
	// event of one failure carries the same Since, so it identifies the
	// failure.
	Since time.Time `json:"since"`
	At    time.Time `json:"at"`
	// State is the state of the check when the failure ended (ok, degraded).
	State string `json:"state,omitempty"`
}

// watch follows the failing state of the checks of this process from one
// report to the next. A component that fails in ProblemAfter consecutive
// reports is published once as failing; when it reports ok or degraded
// again, it is published as recovered. Unknown changes nothing: it says
// nothing about the component.
type watch struct {
	mu    sync.Mutex
	state map[string]*watched
}

type watched struct {
	failing  int // consecutive failing reports
	since    time.Time
	reported bool // a failing event went out
}

func (b *Board) watchProblems(ctx context.Context, snap []health.Status) {
	if b.d.Events == nil {
		return
	}
	now := b.d.Now().UTC()
	var out []ComponentEvent

	b.w.mu.Lock()
	if b.w.state == nil {
		b.w.state = map[string]*watched{}
	}
	seen := map[string]bool{}
	for _, s := range snap {
		seen[s.Name] = true
		w := b.w.state[s.Name]
		if w == nil {
			w = &watched{}
			b.w.state[s.Name] = w
		}
		switch s.State {
		case health.StateFailing:
			if w.failing == 0 {
				w.since = now
			}
			w.failing++
			if !w.reported && w.failing >= b.cfg.ProblemAfter {
				w.reported = true
				out = append(out, ComponentEvent{Action: ComponentFailing, Component: s.Name, Instance: b.d.Instance,
					Detail: s.Detail, Since: w.since, At: now})
			}
		case health.StateOK, health.StateDegraded:
			if w.reported {
				out = append(out, ComponentEvent{Action: ComponentRecovered, Component: s.Name, Instance: b.d.Instance,
					Since: w.since, At: now, State: string(s.State)})
			}
			*w = watched{}
		}
	}
	// A check this process no longer has is not watched any more.
	for name := range b.w.state {
		if !seen[name] {
			delete(b.w.state, name)
		}
	}
	b.w.mu.Unlock()

	for _, ev := range out {
		if err := b.d.Events.Publish(ctx, SubjectComponent, ev); err != nil {
			b.d.Logger.Warn("component problem not published", "component", ev.Component, "action", ev.Action, "error", err)
			if ev.Action == ComponentFailing {
				// Try again with the next report.
				b.w.mu.Lock()
				if w := b.w.state[ev.Component]; w != nil && w.since.Equal(ev.Since) {
					w.reported = false
				}
				b.w.mu.Unlock()
			}
		}
	}
}
