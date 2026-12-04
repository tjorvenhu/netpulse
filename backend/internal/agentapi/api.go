// Package agentapi implements the controller side of the agent wire contract
// (module protocol): enrollment, signed heartbeat, plan delivery and result
// upload under /agent/v1.
package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/releases"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Error codes of protocol.ErrorResponse.
const (
	CodeBadSignature = "bad_signature"
	CodeClockSkew    = "clock_skew"
	CodeReplay       = "replay"
	CodeRevoked      = "revoked"
	CodeRateLimited  = "rate_limited"
	CodeTooLarge     = "too_large"
	CodeUnsupported  = "unsupported_protocol"
	CodeInvalid      = "invalid"
	CodeUnknownNode  = "unknown_node"
	CodeUnavailable  = "unavailable"
	// CodeNoRelease is returned by the release endpoint when no release is
	// offered to the node. Agents treat any 404 there as "nothing to update".
	CodeNoRelease = "no_release"
	// CodeKeyReplaced: the request is signed with a key that a rotation
	// replaced. CodeKeyReused: the new key of a rotation is or was in use.
	CodeKeyReplaced = protocol.CodeKeyReplaced
	CodeKeyReused   = protocol.CodeKeyReused
)

// Reasons of protocol.RejectedResult.
const (
	RejectUnknownTask = "unknown_task"
	RejectExpired     = "expired"
	RejectSchema      = "schema"
	RejectTimestamp   = "timestamp"
	RejectNotAssigned = "not_assigned"
)

// ResultBus is what the result endpoint needs from the bus.
type ResultBus interface {
	PublishResults(ctx context.Context, nodeID string, msgs []bus.ResultMessage) (duplicate []bool, err error)
	ResultsBacklog(ctx context.Context) (uint64, error)
	Connected() bool
}

// Limits bounds the unauthenticated enrollment endpoint.
type Limits struct {
	EnrollRequestsPerIPMinute int // default 10
	NewPerIPHour              int // default 5
	NewPerPrefixHour          int // default 20, per /24 or /48
	NewGlobalHour             int // default 500
}

// Config is the static configuration of the agent API.
type Config struct {
	// Audience is the host of NETPULSE_AGENT_URL as agents sign it.
	Audience string
	// PublicURL is NETPULSE_PUBLIC_URL without trailing slash, for claim URLs.
	PublicURL        string
	TrustedProxies   platform.TrustedProxies
	PublicEnrollment bool // default of the setting enrollment.public_enabled
	Limits           Limits
	// RenameDebounce: see nodes.Tracker. Negative selects the default (6 h).
	RenameDebounce time.Duration
	// BackpressurePending is the result backlog above which agents are asked
	// to slow down. Default 200000.
	BackpressurePending int
	// ResultHeadroom multiplies the result rate a node's assignments justify.
	// Default 3.
	ResultHeadroom float64
	// ThroughputTokenKey signs the tokens of the throughput endpoints. Empty:
	// plans carry no throughput grant and agents run no throughput tests.
	ThroughputTokenKey []byte
}

// Deps are the dependencies of the agent API.
type Deps struct {
	Pool       *pgxpool.Pool
	ClickHouse driver.Conn   // optional: node_metrics are dropped without it
	Results    ResultBus     // result stream
	Events     bus.Publisher // node events, optional
	Settings   *platform.Settings
	Sealer     *platform.Sealer
	GeoIP      geoip.Resolver         // optional: without it every address is unknown
	Location   nodes.LocationCodeFunc // optional: LOC component of names, default "UNK"
	Clock      platform.Clock
	Logger     *slog.Logger
	Metrics    prometheus.Registerer // optional
	Health     *health.Registry      // optional
	// Releases offers agent releases and follows rollouts. Optional: without
	// it no release is offered.
	Releases *releases.Service
	// Nonces shares replay protection between API processes. Optional:
	// without it each process remembers the nonces it accepted.
	Nonces NonceStore
	// Limiter counts enrollment requests, new nodes and results in a store
	// shared by the API processes. Optional: without it, or when it is not
	// shared, each process counts on its own.
	Limiter *httpx.Limiter
	// InternalEgress returns the public address of this host
	// (localnode.Egress). A node that reaches the internal listener
	// (InternalHandler) from a private address runs on this host, and this
	// address stands in for its source address in GeoIP. Optional: without
	// it such a node gets no location.
	InternalEgress func(ctx context.Context) (netip.Addr, bool)
	Config         Config
}

// API serves /agent/v1.
type API struct {
	d       Deps
	cfg     Config
	clock   platform.Clock
	logger  *slog.Logger
	keys    *KeyRing
	asns    *asnExpander
	tracker *nodes.Tracker

	nonces       *nonceCache
	enrollIP     *keyedLimiter
	enrollWindow *windowCounter
	resultRate   *keyedLimiter
	assignments  *assignmentCache
	metricsOut   *metricsWriter

	backlog       atomic.Uint64
	backlogFailed atomic.Bool

	// rechecks holds, per node on the internal listener without a
	// location, when GeoIP was last asked again (recheckDue).
	rechecks sync.Map

	// loadNodeFn looks up the node of a signed request. It is a field so the
	// request authentication can be tested without a database.
	loadNodeFn func(ctx context.Context, id uuid.UUID) (*authNode, []identityKey, error)

	m apiMetrics
}

type apiMetrics struct {
	rejected    *prometheus.CounterVec
	results     *prometheus.CounterVec
	resultsRej  *prometheus.CounterVec
	enrollments *prometheus.CounterVec
	heartbeats  prometheus.Counter
	plans       prometheus.Counter
	backlog     prometheus.Gauge
}

// New creates the API and makes sure a controller signing key exists.
func New(ctx context.Context, d Deps) (*API, error) {
	if d.Pool == nil || d.Results == nil || d.Settings == nil || d.Sealer == nil {
		return nil, errors.New("agentapi: Pool, Results, Settings and Sealer are required")
	}
	if d.Config.Audience == "" {
		return nil, errors.New("agentapi: Config.Audience is required")
	}
	if d.Clock == nil {
		d.Clock = platform.SystemClock()
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	cfg := d.Config
	if cfg.Limits.EnrollRequestsPerIPMinute <= 0 {
		cfg.Limits.EnrollRequestsPerIPMinute = 10
	}
	if cfg.Limits.NewPerIPHour <= 0 {
		cfg.Limits.NewPerIPHour = 5
	}
	if cfg.Limits.NewPerPrefixHour <= 0 {
		cfg.Limits.NewPerPrefixHour = 20
	}
	if cfg.Limits.NewGlobalHour <= 0 {
		cfg.Limits.NewGlobalHour = 500
	}
	if cfg.BackpressurePending <= 0 {
		cfg.BackpressurePending = 200_000
	}
	if cfg.ResultHeadroom <= 0 {
		cfg.ResultHeadroom = 3
	}
	keys, err := LoadOrCreateKeys(ctx, d.Pool, d.Sealer, d.Clock)
	if err != nil {
		return nil, err
	}
	a := &API{
		d: d, cfg: cfg, clock: d.Clock, logger: d.Logger, keys: keys, asns: newASNExpander(d.ClickHouse, d.Logger),
		tracker:      &nodes.Tracker{LocationCode: d.Location, RenameDebounce: cfg.RenameDebounce},
		nonces:       newNonceCache(NonceTTL, 4096, 2_000_000),
		enrollIP:     newKeyedLimiter(),
		enrollWindow: newWindowCounter(time.Hour),
		resultRate:   newKeyedLimiter(),
		assignments:  newAssignmentCache(d.Pool, 30*time.Second),
		metricsOut:   newMetricsWriter(d.ClickHouse, d.Logger),
	}
	a.m = newAPIMetrics()
	a.loadNodeFn = a.loadNode
	if d.Metrics != nil {
		d.Metrics.MustRegister(a.m.rejected, a.m.results, a.m.resultsRej, a.m.enrollments, a.m.heartbeats, a.m.plans, a.m.backlog)
	}
	if d.Health != nil {
		d.Health.Register("agent_api", a.healthCheck)
	}
	return a, nil
}

func newAPIMetrics() apiMetrics {
	return apiMetrics{
		rejected: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_agent_requests_rejected_total", Help: "Agent API requests answered with an error, by code.",
		}, []string{"code"}),
		results: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_results_received_total", Help: "Results received by the API, by outcome (accepted, duplicate, rejected).",
		}, []string{"outcome"}),
		resultsRej: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_results_rejected_total", Help: "Results rejected by the API, by reason.",
		}, []string{"reason"}),
		enrollments: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_enrollments_total", Help: "Enrollment requests by outcome.",
		}, []string{"outcome"}),
		heartbeats: prometheus.NewCounter(prometheus.CounterOpts{Name: "netpulse_heartbeats_total", Help: "Accepted heartbeats."}),
		plans:      prometheus.NewCounter(prometheus.CounterOpts{Name: "netpulse_plans_served_total", Help: "Plans built and signed."}),
		backlog:    prometheus.NewGauge(prometheus.GaugeOpts{Name: "netpulse_results_backlog", Help: "Results waiting in the stream for the ingest worker."}),
	}
}

// Mount registers the agent routes. It has the signature of platform.Mount.
// Every answer is signed with the controller keys (signResponses).
func (a *API) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST "+protocol.PathEnroll, a.signResponses(a.handleEnroll))
	mux.HandleFunc("POST "+protocol.PathHeartbeat, a.signResponses(a.signed(a.handleHeartbeat)))
	mux.HandleFunc("GET "+protocol.PathPlan, a.signResponses(a.signed(a.handlePlan)))
	mux.HandleFunc("POST "+protocol.PathResults, a.signResponses(a.signed(a.handleResults)))
	mux.HandleFunc("GET "+protocol.PathControllerKey, a.signResponses(a.signed(a.handleControllerKeys)))
	mux.HandleFunc("POST "+protocol.PathDeregister, a.signResponses(a.signed(a.handleDeregister)))
	mux.HandleFunc("GET "+protocol.PathRelease, a.signResponses(a.signed(a.handleRelease)))
	mux.HandleFunc("POST "+protocol.PathRotateKey, a.signResponses(a.signed(a.handleRotateKey)))
}

// internalKey marks a request that arrived on the internal listener.
type internalKey struct{}

// InternalHandler serves the agent routes for the internal listener
// (NETPULSE_AGENT_INTERNAL_LISTEN): a port inside the compose network that is
// not published on the host and not routed by the reverse proxy. It is the
// path of the built-in node (docs/operations/deployment.md). Requests on it
// are checked exactly like those on the public listener, with three
// differences:
//
//   - X-Forwarded-For is never read: no proxy stands in front.
//   - Enrollment tokens of the built-in node (localnode.Purpose) are
//     accepted here and nowhere else.
//   - A private source address is replaced by the public address of this
//     host (Deps.InternalEgress) for location and network of the node.
func (a *API) InternalHandler() http.Handler {
	mux := http.NewServeMux()
	a.Mount(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		marked := r.WithContext(context.WithValue(r.Context(), internalKey{}, true))
		mux.ServeHTTP(w, marked)
		// The access log and metrics of the caller read the route from r.
		r.Pattern = marked.Pattern
	})
}

func isInternal(r *http.Request) bool {
	v, _ := r.Context().Value(internalKey{}).(bool)
	return v
}

// clientIP is the source address of a request: the peer on the internal
// listener, the address X-Forwarded-For names through trusted proxies on the
// public one.
func (a *API) clientIP(r *http.Request) netip.Addr {
	if isInternal(r) {
		return platform.ClientIPFrom(r.RemoteAddr, nil, platform.TrustedProxies{})
	}
	return platform.ClientIP(r, a.cfg.TrustedProxies)
}

// observedIP is the address GeoIP is asked about for a node that connects
// from ip. On the internal listener a private address stands for this host:
// its public address is used, or none while that is unknown.
func (a *API) observedIP(ctx context.Context, ip netip.Addr, internal bool) netip.Addr {
	if !internal || geoip.IsPublic(ip) {
		return ip
	}
	if a.d.InternalEgress == nil {
		return netip.Addr{}
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if addr, ok := a.d.InternalEgress(c); ok {
		return addr
	}
	return netip.Addr{}
}

// locationRecheck is how often a node on the internal listener without a
// country is looked up again at an unchanged address.
const locationRecheck = 5 * time.Minute

// recheckDue reports whether GeoIP may be asked again for the node, and if
// so, notes the time. Only nodes of this host get here, so the map stays
// small.
func (a *API) recheckDue(id uuid.UUID, now time.Time) bool {
	if last, ok := a.rechecks.Load(id); ok && now.Sub(last.(time.Time)) < locationRecheck {
		return false
	}
	a.rechecks.Store(id, now)
	return true
}

// Run does the background work of the API until ctx ends: flushing node
// metrics, watching the result backlog, expiring caches, reloading keys.
func (a *API) Run(ctx context.Context) error {
	go a.metricsOut.run(ctx)
	fast := time.NewTicker(2 * time.Second)
	slow := time.NewTicker(time.Minute)
	defer fast.Stop()
	defer slow.Stop()
	a.pollBacklog(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-fast.C:
			a.pollBacklog(ctx)
		case <-slow.C:
			now := a.clock.Now()
			a.nonces.prune(now)
			a.enrollIP.prune(now, 10*time.Minute)
			a.resultRate.prune(now, 30*time.Minute)
			a.enrollWindow.prune(now)
			a.assignments.prune(now)
			if err := a.keys.Reload(ctx); err != nil {
				a.logger.Warn("controller keys not reloaded", "error", err)
			}
		}
	}
}

func (a *API) pollBacklog(ctx context.Context) {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	n, err := a.d.Results.ResultsBacklog(c)
	if err != nil {
		a.backlogFailed.Store(true)
		return
	}
	a.backlogFailed.Store(false)
	a.backlog.Store(n)
	a.m.backlog.Set(float64(n))
}

// backoffMs returns the pause agents are asked to take before the next
// upload: nothing while the backlog is below the threshold, then growing with
// the backlog from 5 s up to 2 min.
func (a *API) backoffMs() int {
	backlog := a.backlog.Load()
	threshold := uint64(a.cfg.BackpressurePending)
	if backlog <= threshold {
		return 0
	}
	ms := 5000 * float64(backlog) / float64(threshold)
	return int(math.Min(ms, 120_000))
}

func (a *API) healthCheck(context.Context) health.Status {
	s := health.Status{State: health.StateOK, Metrics: map[string]float64{"results_backlog": float64(a.backlog.Load())}}
	switch {
	case !a.d.Results.Connected():
		s.State, s.Detail = health.StateFailing, "result stream unreachable, uploads are refused"
	case a.backlogFailed.Load():
		s.State, s.Detail = health.StateDegraded, "result backlog unknown"
	case a.backoffMs() > 0:
		s.State, s.Detail = health.StateDegraded, "result backlog above threshold, agents are slowed down"
	}
	return s
}

func (a *API) heartbeatIntervalSec() int {
	return clampInt(a.d.Settings.Int(platform.SettingHeartbeatIntervalSec, 30), 5, 600)
}

func (a *API) resultFlushSec() int {
	return clampInt(a.d.Settings.Int(platform.SettingResultFlushSec, 20), 1, 600)
}

func clampInt(v, lo, hi int) int {
	return max(lo, min(v, hi))
}

func (a *API) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError sends a protocol.ErrorResponse. Every error carries the server
// time so an agent with a wrong clock can correct itself.
func (a *API) writeError(w http.ResponseWriter, status int, code, message string, retryAfterSec int) {
	a.m.rejected.WithLabelValues(code).Inc()
	if retryAfterSec > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
	}
	a.writeJSON(w, status, protocol.ErrorResponse{
		Code: code, Message: message, ServerTime: a.clock.Now(), RetryAfter: retryAfterSec,
	})
}

func (a *API) internalError(w http.ResponseWriter, r *http.Request, what string, err error) {
	a.logger.ErrorContext(r.Context(), what, "error", err)
	a.writeError(w, http.StatusServiceUnavailable, CodeUnavailable, "temporary controller problem, try again", 15)
}
