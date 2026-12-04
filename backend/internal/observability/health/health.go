// Package health collects the state of every role of the server so that
// /readyz and the operations center can show it in one place.
package health

import (
	"context"
	"sort"
	"sync"
	"time"
)

// State is the condition of one component.
type State string

const (
	StateOK       State = "ok"
	StateDegraded State = "degraded"
	StateFailing  State = "failing"
	StateUnknown  State = "unknown"
)

// Status is the result of one check.
type Status struct {
	Name      string             `json:"name"`
	State     State              `json:"state"`
	Detail    string             `json:"detail,omitempty"`
	Metrics   map[string]float64 `json:"metrics,omitempty"`
	CheckedAt time.Time          `json:"checked_at"`
}

// Check reports the current state of a component. Name and CheckedAt are
// filled in by the registry. A check must return quickly and honour ctx.
type Check func(ctx context.Context) Status

// Registry holds named checks. It is safe for concurrent use.
type Registry struct {
	mu     sync.RWMutex
	checks map[string]Check
	now    func() time.Time
}

// NewRegistry creates an empty registry. now may be nil.
func NewRegistry(now func() time.Time) *Registry {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Registry{checks: map[string]Check{}, now: now}
}

// Register adds or replaces the check of a component.
func (r *Registry) Register(name string, check Check) {
	r.mu.Lock()
	r.checks[name] = check
	r.mu.Unlock()
}

// Unregister removes a check.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	delete(r.checks, name)
	r.mu.Unlock()
}

// Snapshot runs all checks concurrently and returns them sorted by name.
func (r *Registry) Snapshot(ctx context.Context) []Status {
	r.mu.RLock()
	names := make([]string, 0, len(r.checks))
	checks := make([]Check, 0, len(r.checks))
	for name, c := range r.checks {
		names = append(names, name)
		checks = append(checks, c)
	}
	r.mu.RUnlock()

	out := make([]Status, len(checks))
	var wg sync.WaitGroup
	for i := range checks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					out[i] = Status{State: StateFailing, Detail: "check panicked"}
				}
				out[i].Name = names[i]
				out[i].CheckedAt = r.now()
				if out[i].State == "" {
					out[i].State = StateUnknown
				}
			}()
			out[i] = checks[i](ctx)
		}(i)
	}
	wg.Wait()
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}

// Worst returns the most severe state in a snapshot. An empty snapshot and
// unknown components count as ok: only a reported problem lowers the result.
func Worst(statuses []Status) State {
	worst := StateOK
	for _, s := range statuses {
		switch s.State {
		case StateFailing:
			return StateFailing
		case StateDegraded:
			worst = StateDegraded
		}
	}
	return worst
}
