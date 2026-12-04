// Package limits computes what the agent may consume. Three parties set
// bounds: the profile (defaults shipped with the agent), the operator (local
// configuration) and the controller (plan). The effective value is always the
// smallest one. The controller can lower a limit but never raise it.
package limits

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Hard ceilings that no profile and no operator value exceeds.
const (
	MaxConcurrentCeiling = 256
	MaxRPSCeiling        = 500
	MaxQueueCeiling      = 1_000_000
	mb                   = 1 << 20
)

// Profile holds the defaults of an operating profile.
type Profile struct {
	MaxConcurrent     int
	MaxRequestsPerSec float64
	MaxTrafficMBHour  int
	MaxTrafficMBDay   int
	MaxTrafficMBMonth int
	MaxQueueResults   int
	// MaxQueueMB bounds the result buffer in memory and on disk together.
	MaxQueueMB int
}

// Profiles are the shipped defaults. agent/README.md documents them; keep
// both in step.
var Profiles = map[protocol.Profile]Profile{
	protocol.ProfileMinimal:         {4, 2, 50, 500, 10 * 1024, 5000, 16},
	protocol.ProfileBalanced:        {16, 10, 200, 2048, 40 * 1024, 20000, 64},
	protocol.ProfileHighPerformance: {64, 50, 1024, 10 * 1024, 200 * 1024, 100000, 256},
	protocol.ProfileAnchor:          {128, 100, 4096, 40 * 1024, 1024 * 1024, 200000, 512},
}

// Local is what the host allows: the profile combined with the operator's
// settings. It does not change while the agent runs.
type Local struct {
	Profile           protocol.Profile
	MaxConcurrent     int
	MaxRequestsPerSec float64
	MaxTrafficMBHour  int
	MaxTrafficMBDay   int
	MaxTrafficMBMonth int
	MaxQueueResults   int
	MaxQueueBytes     int64

	AllowedTypes      []protocol.MeasurementType
	AllowedCategories []string
	DeniedCategories  []string
	AllowNodeToNode   bool
	AllowThroughput   bool
	// ThroughputMBDay is the daily budget of throughput tests in MiB: the
	// operator's value up to ThroughputDayCeilingMB, or the profile default.
	ThroughputMBDay  int
	PublicVisibility string
	PolicyOverrides  []string
}

func minPositive(a, b int) int {
	switch {
	case b <= 0:
		return a
	case a <= 0:
		return b
	}
	return min(a, b)
}

func minPositiveF(a, b float64) float64 {
	switch {
	case b <= 0:
		return a
	case a <= 0:
		return b
	}
	return min(a, b)
}

// Resolve combines a profile with the operator's limits. For the named
// profiles an operator value can only lower the default. The custom profile
// starts from balanced and takes every operator value as given, up to the
// hard ceilings.
func Resolve(profile protocol.Profile, op protocol.LocalLimits) Local {
	base, ok := Profiles[profile]
	custom := !ok
	if custom {
		base = Profiles[protocol.ProfileBalanced]
		profile = protocol.ProfileCustom
	}
	pickInt := func(def, v int) int {
		if custom && v > 0 {
			return v
		}
		return minPositive(def, v)
	}
	l := Local{
		Profile:           profile,
		MaxConcurrent:     min(pickInt(base.MaxConcurrent, op.MaxConcurrent), MaxConcurrentCeiling),
		MaxTrafficMBHour:  pickInt(base.MaxTrafficMBHour, op.MaxTrafficMBHour),
		MaxTrafficMBDay:   pickInt(base.MaxTrafficMBDay, op.MaxTrafficMBDay),
		MaxTrafficMBMonth: pickInt(base.MaxTrafficMBMonth, op.MaxTrafficMBMonth),
		MaxQueueResults:   min(pickInt(base.MaxQueueResults, op.MaxQueueResults), MaxQueueCeiling),
		MaxQueueBytes:     int64(base.MaxQueueMB) * mb,

		AllowedTypes:      slices.Clone(op.AllowedTypes),
		AllowedCategories: slices.Clone(op.AllowedCategories),
		DeniedCategories:  slices.Clone(op.DeniedCategories),
		AllowNodeToNode:   op.AllowNodeToNode,
		AllowThroughput:   op.AllowThroughput,
		PublicVisibility:  op.PublicVisibility,
		PolicyOverrides:   slices.Clone(op.PolicyOverrides),
	}
	if custom && op.MaxRequestsPerSec > 0 {
		l.MaxRequestsPerSec = op.MaxRequestsPerSec
	} else {
		l.MaxRequestsPerSec = minPositiveF(base.MaxRequestsPerSec, op.MaxRequestsPerSec)
	}
	l.MaxRequestsPerSec = min(l.MaxRequestsPerSec, MaxRPSCeiling)
	if l.PublicVisibility == "" {
		l.PublicVisibility = "aggregate"
	}
	l.ThroughputMBDay = DefaultThroughputDayMB(profile)
	if op.ThroughputMBDay > 0 {
		l.ThroughputMBDay = op.ThroughputMBDay
	}
	l.ThroughputMBDay = min(l.ThroughputMBDay, ThroughputDayCeilingMB)
	return l
}

// Report returns the limits in the form the controller receives them.
func (l Local) Report() protocol.LocalLimits {
	return protocol.LocalLimits{
		MaxConcurrent:     l.MaxConcurrent,
		MaxRequestsPerSec: l.MaxRequestsPerSec,
		MaxTrafficMBHour:  l.MaxTrafficMBHour,
		MaxTrafficMBDay:   l.MaxTrafficMBDay,
		MaxTrafficMBMonth: l.MaxTrafficMBMonth,
		MaxQueueResults:   l.MaxQueueResults,
		AllowedTypes:      slices.Clone(l.AllowedTypes),
		AllowedCategories: slices.Clone(l.AllowedCategories),
		DeniedCategories:  slices.Clone(l.DeniedCategories),
		AllowNodeToNode:   l.AllowNodeToNode,
		AllowThroughput:   l.AllowThroughput,
		PublicVisibility:  l.PublicVisibility,
		PolicyOverrides:   slices.Clone(l.PolicyOverrides),
		ThroughputMBDay:   l.reportedThroughputMBDay(),
	}
}

func (l Local) reportedThroughputMBDay() int {
	if !l.AllowThroughput {
		return 0
	}
	return l.ThroughputMBDay
}

// Allows reports whether the operator permits a measurement type against a
// target category, and if not, why.
func (l Local) Allows(t protocol.MeasurementType, category string) (bool, string) {
	if len(l.AllowedTypes) > 0 && !slices.Contains(l.AllowedTypes, t) {
		return false, "measurement type " + string(t) + " is not allowed on this node"
	}
	category = strings.ToLower(category)
	if slices.Contains(l.DeniedCategories, category) {
		return false, "target category " + category + " is denied on this node"
	}
	if len(l.AllowedCategories) > 0 && !slices.Contains(l.AllowedCategories, category) {
		return false, "target category " + category + " is not allowed on this node"
	}
	return true, ""
}

// Effective are the limits in force for the current plan.
type Effective struct {
	MaxConcurrent     int
	MaxRequestsPerSec float64
	TrafficHour       int64 // bytes
	TrafficDay        int64
	TrafficMonth      int64
}

// Effective returns the minimum of the local limits and the plan's. A plan
// value of zero or less means the controller set no bound.
func (l Local) Effective(p protocol.PlanLimits) Effective {
	return Effective{
		MaxConcurrent:     max(1, minPositive(l.MaxConcurrent, p.MaxConcurrent)),
		MaxRequestsPerSec: minPositiveF(l.MaxRequestsPerSec, p.MaxRequestsPerSec),
		TrafficHour:       int64(minPositive(l.MaxTrafficMBHour, p.MaxTrafficMBHour)) * mb,
		TrafficDay:        int64(minPositive(l.MaxTrafficMBDay, p.MaxTrafficMBDay)) * mb,
		TrafficMonth:      int64(l.MaxTrafficMBMonth) * mb,
	}
}

// Budget accounts measurement traffic per calendar hour, day and month (UTC)
// and refuses runs that would exceed a limit. It is safe for concurrent use.
type Budget struct {
	now func() time.Time

	mu       sync.Mutex
	t        state.Traffic
	limit    [3]int64 // hour, day, month; 0 means unbounded
	reserved int64
	// deniedUntil is the end of the window that caused the last refusal.
	deniedUntil time.Time
	dirty       bool
}

// NewBudget continues the counters saved by an earlier run.
func NewBudget(now func() time.Time, saved state.Traffic) *Budget {
	b := &Budget{now: now, t: saved}
	b.roll()
	b.dirty = false
	return b
}

func windowStarts(now time.Time) (hour, day, month time.Time) {
	now = now.UTC()
	y, m, d := now.Date()
	return time.Date(y, m, d, now.Hour(), 0, 0, 0, time.UTC),
		time.Date(y, m, d, 0, 0, 0, 0, time.UTC),
		time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

// roll starts new windows when the clock passed the end of the current ones.
// A clock that steps backwards keeps the running window: it must not hand out
// a fresh budget.
func (b *Budget) roll() {
	h, d, m := windowStarts(b.now())
	if h.After(b.t.HourStart) {
		b.t.HourStart, b.t.HourBytes, b.dirty = h, 0, true
	}
	if d.After(b.t.DayStart) {
		b.t.DayStart, b.t.DayBytes, b.dirty = d, 0, true
	}
	if m.After(b.t.MonthStart) {
		b.t.MonthStart, b.t.MonthBytes, b.dirty = m, 0, true
	}
}

// SetLimits installs the limits in bytes; zero means unbounded.
func (b *Budget) SetLimits(hour, day, month int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := [3]int64{max(hour, 0), max(day, 0), max(month, 0)}
	if next != b.limit {
		b.limit = next
		b.deniedUntil = time.Time{}
	}
}

// Reserve books n bytes for a run that is about to start. It returns false
// when a window has no room left; until names the end of that window.
func (b *Budget) Reserve(n int64) (ok bool, until time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll()
	n = max(n, 0)
	used := [3]int64{b.t.HourBytes, b.t.DayBytes, b.t.MonthBytes}
	ends := [3]time.Time{b.t.HourStart.Add(time.Hour), b.t.DayStart.AddDate(0, 0, 1), b.t.MonthStart.AddDate(0, 1, 0)}
	for i := range used {
		if b.limit[i] > 0 && used[i]+b.reserved+n > b.limit[i] {
			if ends[i].After(until) {
				until = ends[i]
			}
		}
	}
	if !until.IsZero() {
		b.deniedUntil = until
		return false, until
	}
	b.reserved += n
	return true, time.Time{}
}

// Commit replaces a reservation by the bytes the run really used.
func (b *Budget) Commit(reserved, actual int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll()
	b.reserved = max(b.reserved-max(reserved, 0), 0)
	if actual > 0 {
		b.t.HourBytes += actual
		b.t.DayBytes += actual
		b.t.MonthBytes += actual
		b.dirty = true
	}
}

// Limited reports whether a run was refused in a window that is still open.
func (b *Budget) Limited() (bool, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.deniedUntil.IsZero() || !b.now().Before(b.deniedUntil) {
		b.deniedUntil = time.Time{}
		return false, time.Time{}
	}
	return true, b.deniedUntil
}

// Snapshot returns the counters for the heartbeat and for persistence.
func (b *Budget) Snapshot() state.Traffic {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll()
	return b.t
}

// TakeDirty reports whether the counters changed since the last call, so the
// caller can skip a write to disk.
func (b *Budget) TakeDirty() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	d := b.dirty
	b.dirty = false
	return d
}
