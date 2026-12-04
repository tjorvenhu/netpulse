// Package plan decides which parts of a controller plan the agent executes.
// Nothing in a plan is trusted: the signature is checked against the pinned
// keys before a single byte is decoded, the envelope is checked against the
// protocol bounds, and every task and job is validated by the module that
// would run it. An invalid task is dropped on its own and reported.
package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Reasons a plan is refused as a whole.
var (
	ErrMalformed    = errors.New("plan: malformed")
	ErrUnknownKey   = errors.New("plan: signed with a key that is not pinned")
	ErrWrongNode    = errors.New("plan: issued for another node")
	ErrExpired      = errors.New("plan: expired")
	ErrValidity     = errors.New("plan: validity exceeds the protocol maximum")
	ErrFromFuture   = errors.New("plan: issued in the future")
	ErrRollback     = errors.New("plan: older than the plan already accepted")
	ErrTooManyTasks = errors.New("plan: too many tasks")
)

const (
	// MaxBlocklistEntries bounds Plan.Blocklist. A longer list refuses the
	// plan: silently cutting a blocklist would unblock destinations.
	MaxBlocklistEntries = 20000
	// futureTolerance is how far IssuedAt may lie ahead of the agent's
	// corrected clock.
	futureTolerance = 5 * time.Minute

	// DefaultTimeoutMs applies to a task or job without a timeout.
	DefaultTimeoutMs = 10000

	maxIDLen        = 128
	maxIntervalSec  = 30 * 24 * 3600
	MaxJobRepeat    = protocol.MaxJobRepeat
	MaxJobRepeatGap = 3600
	MaxJobRetries   = protocol.MaxJobRetries
)

// At is the time a plan is judged at.
type At struct {
	// Now is the local clock corrected by the offset to the controller.
	Now time.Time
	// Expiry is the later of Now and the uncorrected system clock. The
	// expiry of the plan and of the keys is judged by it, so a controller
	// that sets the agent's clock back cannot keep either alive. A value
	// before Now counts as Now.
	Expiry time.Time
}

func (a At) expiry() time.Time {
	if a.Expiry.After(a.Now) {
		return a.Expiry
	}
	return a.Now
}

// CapIssuedAt bounds the issue time that is remembered as the newest plan
// (the notBefore of the next Verify) to the system clock plus the tolerance
// for plans from the future. A plan dated ahead, signed with a stolen key or
// accepted while the clock was wrong, then blocks newer real plans for a few
// minutes at most instead of until its date.
func CapIssuedAt(issued, local time.Time) time.Time {
	if limit := local.Add(futureTolerance); issued.After(limit) {
		return limit
	}
	return issued
}

// Verify authenticates a signed plan and checks its envelope. keys are the
// pinned controller keys; notBefore is the issue time of the newest plan
// accepted so far (zero if none).
func Verify(sp *protocol.SignedPlan, keys []protocol.ControllerKey, nodeID string, at At, notBefore time.Time) (*protocol.Plan, error) {
	now, expiry := at.Now, at.expiry()
	if sp == nil || len(sp.Plan) == 0 || len(sp.Plan) > protocol.MaxRequestBytes*2 {
		return nil, ErrMalformed
	}
	msg := protocol.PlanSigningMessage(sp.Plan)
	candidates, verified := 0, false
	for _, k := range keys {
		// A key from the operator's configuration has no ID and may
		// have signed any plan.
		if k.KeyID != "" && k.KeyID != sp.KeyID {
			continue
		}
		if k.NotAfter != nil && expiry.After(*k.NotAfter) {
			continue
		}
		pub, err := protocol.DecodePublicKey(k.PublicKey)
		if err != nil {
			continue
		}
		candidates++
		if protocol.Verify(pub, msg, sp.Signature) == nil {
			verified = true
			break
		}
	}
	switch {
	case candidates == 0:
		return nil, ErrUnknownKey
	case !verified:
		return nil, protocol.ErrBadSignature
	}

	var p protocol.Plan
	if err := json.Unmarshal(sp.Plan, &p); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	switch {
	case p.Version == "" || len(p.Version) > maxIDLen || p.IssuedAt.IsZero() || p.ExpiresAt.IsZero() || !p.ExpiresAt.After(p.IssuedAt):
		return nil, ErrMalformed
	case p.NodeID != nodeID || nodeID == "":
		return nil, ErrWrongNode
	case p.ExpiresAt.Sub(p.IssuedAt) > protocol.MaxPlanValidity:
		return nil, ErrValidity
	case !expiry.Before(p.ExpiresAt):
		return nil, ErrExpired
	case p.IssuedAt.After(now.Add(futureTolerance)):
		return nil, ErrFromFuture
	case p.IssuedAt.Before(notBefore):
		return nil, ErrRollback
	case len(p.Tasks) > protocol.MaxPlanTasks || len(p.Jobs) > protocol.MaxPlanJobs:
		return nil, ErrTooManyTasks
	case len(p.Blocklist) > MaxBlocklistEntries:
		return nil, fmt.Errorf("%w: blocklist of %d entries", ErrMalformed, len(p.Blocklist))
	}
	return &p, nil
}

// Rejection describes one task or job that will not run.
type Rejection struct {
	TaskID string
	JobID  string
	Target string
	Type   protocol.MeasurementType
	Class  protocol.ErrorClass
	Detail string
}

// Checker validates tasks and jobs.
type Checker struct {
	Local limits.Local
	// Lookup finds the module for a type; nil selects measure.Lookup.
	Lookup func(protocol.MeasurementType) (measure.Module, bool)
	// Unavailable maps module types that are built in but cannot run on
	// this host to the reason, as found by capability discovery.
	Unavailable map[protocol.MeasurementType]string
	// MinIntervalSec overrides protocol.MinTaskIntervalSec. Tests only.
	MinIntervalSec int
	// ThroughputHosts is the operator's list of throughput far ends
	// (NETPULSE_THROUGHPUT_HOSTS). Empty: the plan's signed list alone.
	ThroughputHosts []string

	// grant is the throughput list of the plan being checked.
	grant *protocol.ThroughputGrant
}

func (c *Checker) module(t protocol.MeasurementType) (measure.Module, bool) {
	if c.Lookup != nil {
		return c.Lookup(t)
	}
	return measure.Lookup(t)
}

// common checks what tasks and jobs share. It returns the module to run.
func (c *Checker) common(t protocol.MeasurementType, configVersion int, target protocol.Target, params json.RawMessage, timeoutMs *int, priority *int, bucket string) (protocol.ErrorClass, string) {
	if ok, reason := c.Local.Allows(t, target.Category); !ok {
		return protocol.ErrLocalLimit, reason
	}
	if bucket == "node_to_node" {
		if !c.Local.AllowNodeToNode {
			return protocol.ErrLocalLimit, "node-to-node measurements are not allowed on this node"
		}
		if !target.Anchor {
			return protocol.ErrInvalidParams, "node-to-node measurements need an anchor target"
		}
	}
	if t == protocol.TypeThroughput {
		if !c.Local.AllowThroughput {
			return protocol.ErrLocalLimit, "throughput measurements are not allowed on this node"
		}
		if !target.Anchor {
			return protocol.ErrInvalidParams, "throughput measurements need an anchor target"
		}
		if ok, why := limits.ThroughputHostAllowed(c.grant, c.ThroughputHosts, target.Host); !ok {
			return protocol.ErrInvalidParams, why
		}
	}
	m, ok := c.module(t)
	if !ok {
		return protocol.ErrUnsupported, "measurement type " + string(t) + " is not built into this agent"
	}
	if reason, off := c.Unavailable[t]; off {
		return protocol.ErrUnsupported, "measurement type " + string(t) + " cannot run on this host: " + reason
	}
	if want := protocol.CurrentConfigVersion[t]; configVersion != want {
		return protocol.ErrUnsupported, fmt.Sprintf("params schema version %d is not supported (this agent speaks %d)", configVersion, want)
	}
	switch {
	case *timeoutMs == 0:
		*timeoutMs = DefaultTimeoutMs
	case *timeoutMs < 0 || *timeoutMs > protocol.MaxTaskTimeoutMs:
		return protocol.ErrInvalidParams, fmt.Sprintf("timeout_ms %d outside 1..%d", *timeoutMs, protocol.MaxTaskTimeoutMs)
	}
	*priority = min(max(*priority, 0), 100)
	if err := m.Validate(target, params); err != nil {
		if errors.Is(err, measure.ErrUnsupported) {
			return protocol.ErrUnsupported, measure.Truncate(err.Error())
		}
		return protocol.ErrInvalidParams, measure.Truncate(err.Error())
	}
	return protocol.ErrNone, ""
}

func validID(id string) bool { return id != "" && len(id) <= maxIDLen }

// Check returns the tasks and jobs that may run, normalized (default
// timeout, clamped priority, default repeat), and one Rejection for each one
// that may not. Of two entries with the same ID the first one counts; the
// second is dropped without a Rejection, which would be reported under the ID
// of the first.
func (c *Checker) Check(p *protocol.Plan) (tasks []protocol.Task, jobs []protocol.Job, rejected []Rejection) {
	c.grant = p.Throughput
	defer func() { c.grant = nil }()
	minInterval := protocol.MinTaskIntervalSec
	if c.MinIntervalSec > 0 {
		minInterval = c.MinIntervalSec
	}
	seen := make(map[string]struct{}, len(p.Tasks)+len(p.Jobs))
	for _, t := range p.Tasks {
		rej := Rejection{TaskID: t.ID, Target: t.Target.ID, Type: t.Type}
		_, dup := seen["t:"+t.ID]
		floor := minInterval
		if t.Type == protocol.TypeTraceroute && c.MinIntervalSec == 0 {
			floor = protocol.MinTracerouteInterval
		}
		switch {
		case !validID(t.ID):
			rej.Class, rej.Detail = protocol.ErrInvalidParams, "task id missing or too long"
		case dup:
			rej.Class, rej.Detail = protocol.ErrInvalidParams, "task id appears twice in the plan"
		case t.IntervalSec < floor || t.IntervalSec > maxIntervalSec:
			rej.Class, rej.Detail = protocol.ErrInvalidParams, fmt.Sprintf("interval_sec %d outside %d..%d", t.IntervalSec, floor, maxIntervalSec)
		case t.JitterSec < 0 || t.JitterSec > t.IntervalSec:
			rej.Class, rej.Detail = protocol.ErrInvalidParams, fmt.Sprintf("jitter_sec %d outside 0..interval", t.JitterSec)
		default:
			rej.Class, rej.Detail = c.common(t.Type, t.ConfigVersion, t.Target, t.Params, &t.TimeoutMs, &t.Priority, t.Bucket)
		}
		seen["t:"+t.ID] = struct{}{}
		if rej.Class != protocol.ErrNone {
			if !dup {
				rejected = append(rejected, rej)
			}
			continue
		}
		tasks = append(tasks, t)
	}
	for _, j := range p.Jobs {
		rej := Rejection{JobID: j.ID, Target: j.Target.ID, Type: j.Type}
		_, dup := seen["j:"+j.ID]
		switch {
		case !validID(j.ID):
			rej.Class, rej.Detail = protocol.ErrInvalidParams, "job id missing or too long"
		case dup:
			rej.Class, rej.Detail = protocol.ErrInvalidParams, "job id appears twice in the plan"
		case j.NotAfter.IsZero() || j.NotAfter.Before(j.NotBefore):
			rej.Class, rej.Detail = protocol.ErrInvalidParams, "not_after missing or before not_before"
		case j.Repeat < 0 || j.Repeat > MaxJobRepeat:
			rej.Class, rej.Detail = protocol.ErrInvalidParams, fmt.Sprintf("repeat %d outside 0..%d", j.Repeat, MaxJobRepeat)
		case j.RepeatGapSec < 0 || j.RepeatGapSec > MaxJobRepeatGap:
			rej.Class, rej.Detail = protocol.ErrInvalidParams, fmt.Sprintf("repeat_gap_sec %d outside 0..%d", j.RepeatGapSec, MaxJobRepeatGap)
		case j.MaxRetries < 0 || j.MaxRetries > MaxJobRetries:
			rej.Class, rej.Detail = protocol.ErrInvalidParams, fmt.Sprintf("max_retries %d outside 0..%d", j.MaxRetries, MaxJobRetries)
		default:
			rej.Class, rej.Detail = c.common(j.Type, j.ConfigVersion, j.Target, j.Params, &j.TimeoutMs, &j.Priority, "")
		}
		seen["j:"+j.ID] = struct{}{}
		if rej.Class != protocol.ErrNone {
			if !dup {
				rejected = append(rejected, rej)
			}
			continue
		}
		if j.Repeat == 0 {
			j.Repeat = 1
		}
		// The runs of a job are as far apart as those of a task at least.
		// A shorter gap is raised, not refused: controllers before this
		// rule sent none.
		gapFloor := minInterval
		if j.Type == protocol.TypeTraceroute && c.MinIntervalSec == 0 {
			gapFloor = protocol.MinTracerouteInterval
		}
		if j.Repeat > 1 && j.RepeatGapSec < gapFloor {
			j.RepeatGapSec = gapFloor
		}
		jobs = append(jobs, j)
	}
	return tasks, jobs, rejected
}
