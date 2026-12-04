// Package community implements operator accounts with several nodes, the
// contribution score, distinctions, leaderboards, optional public profiles and
// the coverage needs of the measurement network.
//
// Contract: docs/api/contract-community.md. Formulas and rules:
// docs/community/contribution-score.md, achievements.md, coverage-needs.md.
//
// Privacy rule that every public handler in this package follows: a public
// response carries a handle, never an email address, a user id, a node id, a
// node name, an address, a prefix, a city or a coordinate of a node.
package community

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// Permissions checked on the admin routes.
const (
	PermRead     = "community.read"
	PermWrite    = "community.write"
	PermSettings = "settings.write"
)

// EventSubject is the subject community events are published on.
const EventSubject = "np.events.community"

// User is the signed-in account as this package needs it.
type User struct {
	ID     string // UUID
	Email  string
	Role   string
	Locale string
}

// GapHint is a coverage gap found by the coverage engine. It is merged into
// the needs this package computes itself. ScopeKey follows the same grammar as
// coverage_needs.scope_key ("country:MN", "region:BR-AM", "asn:DE:3320",
// "access_type:JP:MOB", "ipv6:IN").
type GapHint struct {
	ScopeType    string // country, region, asn, access_type, ipv6
	ScopeKey     string
	Country      string
	RegionCode   string
	RegionName   string
	ASN          int64
	ASName       string
	NetworkType  string
	ReasonCode   string // one of the reason codes of the contract
	Priority     int    // 0..100
	NodesCurrent int
	NodesWanted  int
}

// CoverageGaps is the optional input from the coverage engine.
type CoverageGaps interface {
	Gaps(ctx context.Context) ([]GapHint, error)
}

// EventPublisher publishes domain events (subject EventSubject).
type EventPublisher interface {
	Publish(ctx context.Context, subject string, v any) error
}

// Options are static settings from the environment.
type Options struct {
	BrandName string // reserved as a handle, with and without separators
	PublicURL string // public site URL, used for profile links in events

	// NeedCloseHysteresis is how long the condition of a need must be gone
	// before the need is closed. Default 24 h.
	NeedCloseHysteresis time.Duration
	// PublicCacheTTL caches public responses in memory. Default 60 s, a
	// negative value switches the cache off.
	PublicCacheTTL time.Duration
	// ClaimsPerMinute limits claim attempts per account. Default 5.
	ClaimsPerMinute int
	// ProfileWritesPerMinute limits changes of the own profile and pledges
	// per account. Each change can touch public pages and the handle
	// registry. Default 20.
	ProfileWritesPerMinute int
	// MinGroup is the minimum group of public breakdowns (package privacy,
	// NETPULSE_PRIVACY_MIN_GROUP). Counts per country, region, network or
	// access type of a smaller group are withheld. Default 3.
	MinGroup int
}

// Deps are the dependencies of the service. Pool is required. ClickHouse may
// be nil: statistics that need it are then reported as null, never as zero.
type Deps struct {
	Pool       *pgxpool.Pool
	ClickHouse driver.Conn
	Logger     *slog.Logger
	Now        func() time.Time
	Options    Options

	// CurrentUser returns the signed-in user of a request.
	CurrentUser func(r *http.Request) (User, bool)
	// RequirePermission wraps an admin handler. Without it every admin route
	// answers 403.
	RequirePermission func(permission string, next http.Handler) http.Handler
	// Audit records an administrative or account action. Without it the entry
	// is written to audit_logs directly.
	Audit func(ctx context.Context, r *http.Request, action, entityType, entityID string, details map[string]any)
	// RateLimit wraps a handler with a limit per caller. Without it a small
	// in-memory limiter is used.
	RateLimit func(key string, perMinute int, next http.Handler) http.Handler

	CoverageGaps CoverageGaps   // optional
	Events       EventPublisher // optional
}

// ErrAlreadyRunning is returned by Recompute when another recomputation holds
// the lock, in this process or in another one.
var ErrAlreadyRunning = errors.New("community: a recomputation is already running")

// Status describes the recomputation for the operations UI.
type Status struct {
	Running           bool       `json:"running"`
	LastRunID         string     `json:"last_run_id"`
	LastStartedAt     *time.Time `json:"last_started_at"`
	LastFinishedAt    *time.Time `json:"last_finished_at"`
	LastDurationMs    int64      `json:"last_duration_ms"`
	LastError         string     `json:"last_error"`
	Contributors      int        `json:"contributors"`
	Nodes             int        `json:"nodes"`
	NodesCounted      int        `json:"nodes_counted"`
	NeedsOpen         int        `json:"needs_open"`
	AwardsGranted     int        `json:"awards_granted"`
	ClickHouse        bool       `json:"clickhouse"`
	IntervalSec       int        `json:"interval_sec"`
	RunsCompleted     int64      `json:"runs_completed"`
	RunsSkippedLocked int64      `json:"runs_skipped_locked"`
}

// Service is the community system.
type Service struct {
	pool   *pgxpool.Pool
	ch     driver.Conn
	log    *slog.Logger
	now    func() time.Time
	opts   Options
	deps   Deps
	cache  *responseCache
	claims *limiter

	runMu  sync.Mutex // serializes recomputation inside this process
	mu     sync.Mutex // guards status and agreementAt
	status Status
}

// New builds the service.
func New(deps Deps) *Service {
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	o := deps.Options
	if o.NeedCloseHysteresis == 0 {
		o.NeedCloseHysteresis = 24 * time.Hour
	}
	if o.PublicCacheTTL == 0 {
		o.PublicCacheTTL = 60 * time.Second
	}
	if o.ClaimsPerMinute <= 0 {
		o.ClaimsPerMinute = 5
	}
	if o.ProfileWritesPerMinute <= 0 {
		o.ProfileWritesPerMinute = 20
	}
	o.MinGroup = privacy.Normalize(o.MinGroup)
	deps.Options = o
	return &Service{
		pool:   deps.Pool,
		ch:     deps.ClickHouse,
		log:    deps.Logger.With("component", "community"),
		now:    func() time.Time { return deps.Now().UTC() },
		opts:   o,
		deps:   deps,
		cache:  newResponseCache(o.PublicCacheTTL),
		claims: newLimiter(),
		status: Status{ClickHouse: deps.ClickHouse != nil},
	}
}

// Status returns the state of the recomputation.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Run recomputes on the configured interval until ctx ends. The interval is
// read again before every wait, so a changed setting applies without restart.
func (s *Service) Run(ctx context.Context) error {
	for {
		if _, err := s.recompute(ctx, "interval"); err != nil && !errors.Is(err, ErrAlreadyRunning) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Error("recompute failed", "error", err)
		}
		interval := time.Duration(defaultSettings().RecomputeIntervalSec) * time.Second
		if st, err := s.loadSettings(ctx); err == nil {
			interval = time.Duration(st.RecomputeIntervalSec) * time.Second
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// Recompute recalculates scores, distinctions and coverage needs now. It
// returns ErrAlreadyRunning when another run holds the lock.
func (s *Service) Recompute(ctx context.Context) error {
	_, err := s.recompute(ctx, "manual")
	return err
}
