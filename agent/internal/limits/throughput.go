package limits

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netclass"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Bounds of throughput tests that hold whatever the controller and the
// operator say (docs/architecture/throughput.md).
const (
	// ThroughputDayCeilingMB is the largest daily budget an operator can set.
	ThroughputDayCeilingMB = 20480
	// ThroughputDefaultDayMB is the daily budget without a setting,
	// ThroughputDefaultDayMBAnchor that of the profile anchor.
	ThroughputDefaultDayMB       = 100
	ThroughputDefaultDayMBAnchor = 2048
	// ThroughputDefaultTestMB is the byte cap of one test without a setting.
	ThroughputDefaultTestMB = 25
	// ThroughputMaxTestsPerDay bounds the tests of one UTC day.
	ThroughputMaxTestsPerDay = 24
	// ThroughputMinGap is the least time between two test starts.
	ThroughputMinGap = 15 * time.Minute
	// ThroughputBackoffBase is the wait after the first failure; it doubles
	// with every failure in a row up to ThroughputBackoffMax.
	ThroughputBackoffBase = 15 * time.Minute
	ThroughputBackoffMax  = 12 * time.Hour
	// throughputMinUseful is the least budget a test is started with.
	throughputMinUseful = 1 << 20
)

// Metered modes of NETPULSE_METERED.
const (
	MeteredAuto = "auto"
	MeteredNo   = "no"
	MeteredYes  = "yes"
)

// ThroughputConfig is what the operator set for throughput tests.
type ThroughputConfig struct {
	Allowed bool
	// DayBytes and TestBytes are the daily budget and the cap per test.
	DayBytes  int64
	TestBytes int64
	// Hosts narrows the far ends the plan may name: exact host names, or
	// suffixes with a leading dot. Empty: the plan's list alone.
	Hosts []string
	// Metered is MeteredAuto, MeteredNo or MeteredYes.
	Metered string
}

// DefaultThroughputDayMB is the daily budget of a profile without a setting.
func DefaultThroughputDayMB(p protocol.Profile) int {
	if p == protocol.ProfileAnchor {
		return ThroughputDefaultDayMBAnchor
	}
	return ThroughputDefaultDayMB
}

// ThroughputHostAllowed reports whether a plan may run a throughput test
// against host: the host must be in the signed list of the plan and, if the
// operator set one, in the local list.
func ThroughputHostAllowed(grant *protocol.ThroughputGrant, local []string, host string) (bool, string) {
	h := normHost(host)
	if grant == nil || len(grant.Hosts) == 0 {
		return false, "the plan lists no throughput endpoints"
	}
	listed := false
	for _, g := range grant.Hosts {
		if normHost(g) == h {
			listed = true
			break
		}
	}
	if !listed {
		return false, "host " + h + " is not a throughput endpoint of this plan"
	}
	if len(local) == 0 {
		return true, ""
	}
	for _, l := range local {
		l = normHost(l)
		if l == h || (strings.HasPrefix(l, ".") && (strings.HasSuffix(h, l) || h == l[1:])) {
			return true, ""
		}
	}
	return false, "host " + h + " is not in NETPULSE_THROUGHPUT_HOSTS"
}

func normHost(h string) string { return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".") }

// ThroughputGate keeps the throughput budget of the node and admits tests.
// It implements measure.ThroughputGate and is safe for concurrent use.
type ThroughputGate struct {
	now    func() time.Time
	cfg    ThroughputConfig
	detect func() netclass.Verdict

	mu         sync.Mutex
	c          state.ThroughputCounters
	grant      *protocol.ThroughputGrant
	planMobile bool
	running    bool
	dirty      bool
}

var _ measure.ThroughputGate = (*ThroughputGate)(nil)

// NewThroughputGate continues the counters saved by an earlier run. now is
// the system clock; detect classifies the link before every test.
func NewThroughputGate(now func() time.Time, cfg ThroughputConfig, detect func() netclass.Verdict, saved state.ThroughputCounters) *ThroughputGate {
	g := &ThroughputGate{now: now, cfg: cfg, detect: detect, c: saved}
	g.roll(now())
	g.dirty = false
	return g
}

// SetPlan installs the throughput part of the plan in force.
func (g *ThroughputGate) SetPlan(grant *protocol.ThroughputGrant, network protocol.NetworkType) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if grant != nil {
		c := *grant
		c.Hosts = append([]string(nil), grant.Hosts...)
		grant = &c
	}
	g.grant, g.planMobile = grant, network == protocol.NetMobile
}

// roll starts a new day when the clock passed the end of the current one. A
// clock that steps back keeps the running day.
func (g *ThroughputGate) roll(now time.Time) {
	_, day, _ := windowStarts(now)
	if day.After(g.c.DayStart) {
		g.c.DayStart, g.c.DayBytes, g.c.DayTests, g.dirty = day, 0, 0, true
	}
}

// network applies NETPULSE_METERED and the detection.
func (g *ThroughputGate) network() (bool, string) {
	if g.cfg.Metered == MeteredYes {
		return false, "the operator marked this network as metered (NETPULSE_METERED)"
	}
	if g.planMobile {
		return false, "the controller classifies this network as mobile"
	}
	v := netclass.Unknown("no detection")
	if g.detect != nil {
		v = g.detect()
	}
	switch {
	case v.Known && v.Mobile:
		return false, "mobile or tethered link detected (" + v.Reason + ")"
	case !v.Known && g.cfg.Metered != MeteredNo:
		return false, "cannot tell whether this network is metered (" + v.Reason + "); set NETPULSE_METERED=0 if it is not"
	}
	return true, ""
}

// Admit implements measure.ThroughputGate.
func (g *ThroughputGate) Admit(host string, want int64) (measure.ThroughputAdmission, protocol.ErrorClass, string) {
	refuse := func(format string, args ...any) (measure.ThroughputAdmission, protocol.ErrorClass, string) {
		return measure.ThroughputAdmission{}, protocol.ErrLocalLimit, fmt.Sprintf(format, args...)
	}
	if !g.cfg.Allowed {
		return refuse("throughput measurements are not allowed on this node")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.roll(now)
	if ok, why := g.network(); !ok {
		return refuse("%s", why)
	}
	if ok, why := ThroughputHostAllowed(g.grant, g.cfg.Hosts, host); !ok {
		return refuse("%s", why)
	}
	if g.grant.Token == "" {
		return refuse("the plan carries no throughput token")
	}
	if g.running {
		return refuse("another throughput test is running")
	}
	if g.c.DayTests >= ThroughputMaxTestsPerDay {
		return refuse("%d throughput tests today, the most this agent runs in a day", g.c.DayTests)
	}
	if next := g.c.LastStart.Add(ThroughputMinGap); now.Before(next) {
		return refuse("the last throughput test started less than %s ago", ThroughputMinGap)
	}
	if now.Before(g.c.BackoffUntil) {
		return refuse("throughput tests back off until %s after %d failure(s)", g.c.BackoffUntil.UTC().Format(time.RFC3339), g.c.Failures)
	}
	left := g.cfg.DayBytes - g.c.DayBytes
	if left < throughputMinUseful {
		return refuse("the daily throughput budget of this node is used up until %s", g.c.DayStart.AddDate(0, 0, 1).Format(time.RFC3339))
	}
	limit := min(max(want, 1), g.cfg.TestBytes, left)
	g.running = true
	g.c.DayTests++
	g.c.LastStart = now
	g.dirty = true
	return measure.ThroughputAdmission{MaxBytes: limit, Token: g.grant.Token}, protocol.ErrNone, ""
}

// Done implements measure.ThroughputGate.
func (g *ThroughputGate) Done(used int64, failed bool, retryAfter time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.roll(now)
	g.running = false
	if used > 0 {
		g.c.DayBytes += used
	}
	if failed {
		g.c.Failures++
		wait := ThroughputBackoffBase << min(g.c.Failures-1, 10)
		wait = max(min(wait, ThroughputBackoffMax), min(max(retryAfter, 0), ThroughputBackoffMax))
		g.c.BackoffUntil = now.Add(wait)
	} else {
		g.c.Failures, g.c.BackoffUntil = 0, time.Time{}
		if retryAfter > 0 {
			g.c.BackoffUntil = now.Add(min(retryAfter, ThroughputBackoffMax))
		}
	}
	g.dirty = true
}

// Snapshot returns the counters for persistence and the status command.
func (g *ThroughputGate) Snapshot() state.ThroughputCounters {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.roll(g.now())
	return g.c
}

// TakeDirty reports whether the counters changed since the last call.
func (g *ThroughputGate) TakeDirty() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.dirty
	g.dirty = false
	return d
}
