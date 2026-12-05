// Package core holds what the parts of the admin API share: the dependency
// struct, the interfaces to logic owned by other packages, and a few helpers.
// adminapi re-exports the types, so callers only import adminapi.
package core

import (
	"context"
	"crypto/ed25519"
	"io"
	"log/slog"
	"net/netip"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/sse"
)

// Prefix is the path prefix of the admin API.
const Prefix = "/api/admin/v1"

// Options are the configuration values the admin API needs.
type Options struct {
	PublicURL string
	AdminURL  string
	BrandName string
	// TrustedProxies are the CIDRs whose X-Forwarded-For is believed.
	TrustedProxies []netip.Prefix
	// SecretKey is NETPULSE_SECRET_KEY decoded (32 bytes). It encrypts the
	// configuration of notification channels.
	SecretKey []byte
	// PreviousSecretKeys are NETPULSE_SECRET_KEY_PREVIOUS decoded: they open
	// channel configurations sealed before a key rotation.
	PreviousSecretKeys [][]byte
	DemoMode           bool
	// Version, Commit and StartedAt describe the running binary (SystemHealth).
	Version   string
	Commit    string
	StartedAt time.Time
	// ReleaseKeys are the release keys (NETPULSE_RELEASE_KEY). Release
	// artifacts must verify with one of them; without keys only their form
	// is checked and signature_status is no_key.
	ReleaseKeys []ed25519.PublicKey
	// Getenv reads the environment variables that source credentials fall
	// back to (GET /discovery/credentials shows where a value comes from).
	// Default os.Getenv.
	Getenv func(string) string
}

// Deps are the dependencies of the admin API. Pool, CH and Auth are needed
// to serve requests; with all of them nil the API still mounts, which is how
// the OpenAPI test lists the routes. The interfaces may be nil: the routes
// that need one answer 503 "unavailable" until it is wired.
type Deps struct {
	Pool   *pgxpool.Pool
	CH     driver.Conn
	Logger *slog.Logger
	Clock  func() time.Time
	Auth   *auth.Service
	// Broker is the event broker shared with the public API. nil: the admin
	// API creates its own.
	Broker  *sse.Broker
	Options Options

	Simulator Simulator
	Scheduler SchedulerRunner
	Coverage  CoverageScorer
	Discovery DiscoverySyncer
	Validator TargetValidator
	Explainer Explainer
	Health    HealthSource
	// Instances lists the server processes for GET /system/health and
	// retires one (POST /system/instances/{instance}/retire). nil: health
	// has no instances and that route answers 503.
	Instances InstanceSource
	Queues    QueueSource
	// ChannelTester sends the test message of a notification channel
	// (POST /notifications/channels/{id}/test). nil: that route answers 503.
	ChannelTester ChannelTester
	// Updater is the host updater (GET and POST /system/update). nil: the
	// feature is reported as disabled.
	Updater UpdateSource

	// OnPlanChange is called after a committed change to plans, targets,
	// the blocklist, jobs or campaigns, so the scheduler plans again now
	// instead of at its next interval. Optional.
	OnPlanChange func(reason string)
}

// ChannelTester sends a test message to a notification channel at once and
// marks a channel that is verified by test as verified. Implemented by the
// notify engine.
type ChannelTester interface {
	SendTest(ctx context.Context, id uuid.UUID) error
}

// UpdateSource reads the state of the host updater and writes update
// requests for it. Request calls audit before it writes the request and
// writes nothing when audit fails; Withdraw removes a request whose
// transaction did not commit. Implemented by internal/updater.
type UpdateSource interface {
	Status(ctx context.Context) (contract.ServerUpdateStatus, error)
	Request(ctx context.Context, version string, audit func(job contract.ServerUpdateJob) error) (contract.ServerUpdateJob, error)
	Withdraw(id string)
}

// Simulator computes what a measurement plan would cause before it is
// activated (POST /plans/simulate). Implemented by the scheduler.
type Simulator interface {
	Simulate(ctx context.Context, plan contract.MeasurementPlan) (contract.PlanSimulation, error)
}

// SchedulerRunner starts a scheduler run now (POST /scheduler/run) and
// returns the ID of its scheduler_runs row. Implemented by the scheduler.
type SchedulerRunner interface {
	RunNow(ctx context.Context, trigger string) (uuid.UUID, error)
}

// CoverageScorer completes a coverage report (GET /coverage). The API fills
// Totals and the gaps it can read from the data (overrepresented ASNs,
// missing network types, targets below their minimum of nodes); the scorer
// sets Score and Components and may replace or extend Gaps. Implemented by
// the coverage engine.
type CoverageScorer interface {
	Score(ctx context.Context, report *contract.CoverageReport) error
}

// DiscoverySyncer starts a sync of an external source (POST
// /discovery/sources/{id}/sync) and returns the ID of its source_sync_runs
// row. sourceID is the text key of external_sources ("peeringdb").
// Implemented by the discovery connectors.
type DiscoverySyncer interface {
	SyncSource(ctx context.Context, sourceID string) (uuid.UUID, error)
}

// Explainer answers why a node measures a target, or why not (GET
// /nodes/{id}/explain). It plans the current state without writing anything.
// Implemented by the scheduler.
type Explainer interface {
	Explain(ctx context.Context, nodeID, targetID uuid.UUID) (NodeExplanation, error)
}

// NodeExplanation is the answer of GET /nodes/{id}/explain.
type NodeExplanation struct {
	NodeID   string `json:"node_id"`
	TargetID string `json:"target_id"`
	// Assigned is true when the node measures the target with at least one
	// plan.
	Assigned bool `json:"assigned"`
	// Summary is one sentence for a list.
	Summary     string                `json:"summary"`
	Assignments []ExplainedAssignment `json:"assignments"`
	// Verdicts has one entry per plan that was looked at, or a single entry
	// without a plan when the answer does not depend on a plan (node
	// offline, target disabled, emergency stop).
	Verdicts []PlanVerdict `json:"verdicts"`
}

// ExplainedAssignment is a measurement the scheduler would plan for the pair
// now, with its reasons.
type ExplainedAssignment struct {
	Plan            contract.IDName             `json:"plan"`
	MeasurementType string                      `json:"measurement_type"`
	IPVersion       int                         `json:"ip_version"`
	Port            int                         `json:"port"`
	IntervalSec     int                         `json:"interval_sec"`
	Bucket          string                      `json:"bucket"`
	Priority        int                         `json:"priority"`
	Score           float64                     `json:"score"`
	DistanceKm      *int64                      `json:"distance_km"`
	Reasons         []contract.AssignmentReason `json:"reasons"`
}

// PlanVerdict is the outcome for one plan. Code is a stable key
// (node_unknown, node_not_eligible, node_budget_exhausted, ...); Text says it
// in English.
type PlanVerdict struct {
	// Plan is null when the verdict does not depend on a plan.
	Plan     *contract.IDName `json:"plan"`
	Assigned bool             `json:"assigned"`
	Code     string           `json:"code"`
	Text     string           `json:"text"`
}

// TargetValidation is the result of validating a target.
type TargetValidation struct {
	Status    string        `json:"status"` // ok, failing, unknown
	Detail    string        `json:"detail"`
	CheckedAt contract.Time `json:"checked_at"`
}

// TargetValidator checks that a target resolves, is not blocklisted and may
// be measured (POST /targets/{id}/validate). It stores the outcome in
// targets.validation_status itself. Implemented by the target registry.
type TargetValidator interface {
	Validate(ctx context.Context, targetID uuid.UUID) (TargetValidation, error)
}

// HealthSource reports the state of the server components the API cannot see
// from the databases (scheduler, ingest, intelligence, routing, discovery,
// nats). GET /system/health adds its own checks of api, postgres and
// clickhouse. Implemented by the server bootstrap.
type HealthSource interface {
	Components(ctx context.Context) ([]contract.HealthComponent, error)
}

// InstanceSource knows the server processes that write health reports. A
// process that stopped for good is retired: its reports are deleted and its
// silent problem ends. Retire calls audit inside its transaction and answers
// httpx errors (404 unknown, 409 still reporting). Implemented by the
// health board.
type InstanceSource interface {
	Instances(ctx context.Context) ([]contract.ServerInstance, error)
	Retire(ctx context.Context, instance string, audit func(ctx context.Context, tx pgx.Tx, details map[string]any) error) (contract.ServerInstance, error)
}

// QueueInfo describes one queue or stream of the ingest pipeline.
type QueueInfo struct {
	Name         string   `json:"name"`
	Depth        int64    `json:"depth"`
	Consumers    int      `json:"consumers"`
	OldestAgeSec *float64 `json:"oldest_age_sec"`
	RatePerSec   *float64 `json:"rate_per_sec"`
	Redelivered  int64    `json:"redelivered"`
	Detail       string   `json:"detail"`
}

// QueueSource lists the queues of the message bus (GET /queues, and the
// queue depth in GET /pipeline and GET /overview). Implemented by the bus.
type QueueSource interface {
	Queues(ctx context.Context) ([]QueueInfo, error)
}

// Fill sets the defaults of the optional fields.
func (d *Deps) Fill() {
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
}

// Meta returns the meta block of a response.
func (d *Deps) Meta() contract.Meta {
	m := httpx.NewMeta(d.Clock())
	m.Demo = d.Options.DemoMode
	return m
}

// NotWired is the answer of a route whose optional dependency is nil.
// component names the logic in plain words ("The scheduler"), field the Deps
// field for the integrator.
func NotWired(component, field string) *httpx.Error {
	return httpx.Unavailable(component + " is not connected to this server (adminapi.Deps." + field + " is not set).")
}

// NoDatabase is the answer of a data route when the API was built without a
// PostgreSQL pool or ClickHouse connection.
func NoDatabase(name string) *httpx.Error {
	return httpx.Unavailable(name + " is not connected.")
}

// InTx runs fn in a transaction. A mutation and its audit row belong in one.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error) error {
	if pool == nil {
		return NoDatabase("PostgreSQL")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// NewID returns a UUIDv7, the ID form of every table.
func NewID() uuid.UUID { return uuid.Must(uuid.NewV7()) }
