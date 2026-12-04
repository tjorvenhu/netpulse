// Package measure defines the contract every measurement module implements
// and the registry the runtime uses to find modules.
//
// A module is fixed code compiled into the agent. The controller can only
// choose among registered modules and fill their typed, validated parameters.
package measure

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Request is one measurement to run.
type Request struct {
	Target protocol.Target
	Params json.RawMessage
	// Timeout is the total budget of the run. The context passed to Run
	// carries the same deadline.
	Timeout time.Duration
}

// Env is what the runtime hands to a module. Modules must not open sockets by
// any other means than through Guard.
type Env struct {
	Guard   *netguard.Guard
	Logger  *slog.Logger
	HasIPv4 bool
	HasIPv6 bool
	// UserAgent identifies the agent in HTTP requests, e.g.
	// "NetPulse-Agent/1.2.0 (+https://example.org/about/measurements)".
	UserAgent string
	// Now returns the current time. Injectable for tests.
	Now func() time.Time
	// DNSReferenceZones are the zones in which a DNS measurement may put a
	// random label in front of the query name, from the local
	// configuration only (NETPULSE_DNS_REFERENCE_ZONES). Empty: never.
	DNSReferenceZones []string
	// Throughput admits throughput tests and keeps their budget
	// (limits.ThroughputGate). nil: no throughput test runs.
	Throughput ThroughputGate
}

// ThroughputGate decides whether a throughput test may start and books what
// it moved. The throughput module asks it before every test.
type ThroughputGate interface {
	// Admit decides whether a test against host may start now. want is the
	// byte cap of the task. On success the admission carries the lower cap
	// the test must keep and the token to present, and the caller must call
	// Done exactly once. Otherwise class and reason say why not.
	Admit(host string, want int64) (adm ThroughputAdmission, class protocol.ErrorClass, reason string)
	// Done books the bytes the test moved on the wire. failed marks an
	// outcome that counts toward the backoff; retryAfter is the far end's
	// request to wait, 0 for none.
	Done(used int64, failed bool, retryAfter time.Duration)
}

// ThroughputAdmission is a granted throughput test.
type ThroughputAdmission struct {
	MaxBytes int64
	Token    string
}

// Cost is an upper estimate of what one run consumes. The runtime uses it for
// traffic budgets and rate limits before the run and corrects it with
// Result.BytesSent/BytesReceived afterwards.
type Cost struct {
	Bytes   int64
	Packets int
}

// Module is one measurement type.
type Module interface {
	// Type returns the protocol type this module implements.
	Type() protocol.MeasurementType

	// Validate checks target and params against the module's hard limits
	// without touching the network. It is called when a plan is accepted and
	// again before every run. It must reject unknown fields that would change
	// behaviour, out-of-range values and ports outside protocol.AllowedPorts
	// (unless the target is an anchor).
	Validate(target protocol.Target, params json.RawMessage) error

	// Cost estimates the consumption of one run.
	Cost(target protocol.Target, params json.RawMessage) Cost

	// Available reports whether the module can run on this host right now and
	// why not, e.g. (false, "CAP_NET_RAW not granted"). Used for capability
	// discovery. It may open a local socket but must not send traffic to
	// third parties.
	Available(ctx context.Context, env *Env) (bool, string)

	// Run executes one measurement and always returns a result. It must
	// honor ctx, must never panic, must pass every destination through
	// env.Guard, and must set Success, ErrorClass, IPVersion, ResolvedIP,
	// DurationMs, byte counters and the typed detail field. The runtime fills
	// ID, TaskID, JobID, Target, Type, ScheduledAt and StartedAt.
	Run(ctx context.Context, env *Env, req Request) protocol.Result
}

var (
	mu       sync.RWMutex
	registry = map[protocol.MeasurementType]Module{}
)

// Register adds a module. It panics on a duplicate type: that is a build
// error, not a runtime condition.
func Register(m Module) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := registry[m.Type()]; dup {
		panic(fmt.Sprintf("measure: module %q registered twice", m.Type()))
	}
	registry[m.Type()] = m
}

// Lookup returns the module for a type.
func Lookup(t protocol.MeasurementType) (Module, bool) {
	mu.RLock()
	defer mu.RUnlock()
	m, ok := registry[t]
	return m, ok
}

// All returns the registered modules ordered by type.
func All() []Module {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Module, 0, len(registry))
	for _, m := range registry {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type() < out[j].Type() })
	return out
}

// Fail builds a failed result with the given class. detail is truncated to
// 200 characters and must not contain payload data.
func Fail(class protocol.ErrorClass, detail string) protocol.Result {
	if len(detail) > 200 {
		detail = detail[:200]
	}
	return protocol.Result{Success: false, ErrorClass: class, ErrorDetail: detail}
}
