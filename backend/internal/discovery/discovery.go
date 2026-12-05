// Package discovery imports reference data about Internet infrastructure from
// external sources (see docs/data-sources.md).
//
// Rules that hold for every connector:
//   - Infrastructure entities and reference data are imported freely.
//   - Anything measurable is only proposed: a targets row with status
//     pending_review, written through Store.ProposeTarget and nothing else.
//   - No connector probes, scans or resolves a candidate host. A host name is
//     only ever taken literally from the source.
//   - Every imported row carries its source, a source reference and a license.
//   - Fields an administrator changed are not overwritten (see Store).
package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Clock is the injectable time source.
type Clock interface{ Now() time.Time }

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Deps are the dependencies of the package.
type Deps struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
	Clock  Clock
}

// Commercial use values, matching external_sources.commercial_use.
const (
	CommercialAllowed    = "allowed"
	CommercialRestricted = "restricted"
	CommercialForbidden  = "forbidden"
	CommercialUnknown    = "unknown"
)

// SourceInfo is the static description of a source. It is written to
// external_sources on start.
type SourceInfo struct {
	Name          string
	Kind          string // registry, statistics, enrichment, status, outage
	URL           string
	License       string
	LicenseURL    string
	Attribution   string
	CommercialUse string
	// DefaultInterval is the sync interval of a new external_sources row.
	DefaultInterval time.Duration
	// DefaultEnabled is true only when the source needs no credentials and
	// its terms clearly allow automated use. DefaultReason says why.
	DefaultEnabled bool
	DefaultReason  string
	// Implemented is false for a documented stub. A stub is never enabled.
	Implemented bool
	// MinRequestInterval is the pause between two requests to this source.
	MinRequestInterval time.Duration
	// SecretEnv names the environment variables the connector reads. The
	// server resolves them through sourcecreds: a value stored (encrypted) in
	// the operations center wins, the variable is the fallback. Secrets are
	// never written to external_sources or to a run.
	SecretEnv []string
	// RequiresSecret is true when the connector cannot run without them.
	RequiresSecret bool
}

// Connector imports one external source.
type Connector interface {
	ID() string
	Describe() SourceInfo
	Sync(ctx context.Context, sc *SyncContext) (SyncStats, error)
}

// SyncStats is the outcome of one run. A run with Warnings and no error is
// recorded as partial.
type SyncStats struct {
	Seen     int
	Created  int
	Updated  int
	Warnings []string
	Details  map[string]any
}

// Warn records a non-fatal problem.
func (s *SyncStats) Warn(format string, args ...any) {
	if len(s.Warnings) < 50 {
		s.Warnings = append(s.Warnings, fmt.Sprintf(format, args...))
	}
}

// Detail sets a key of the run details.
func (s *SyncStats) Detail(key string, v any) {
	if s.Details == nil {
		s.Details = map[string]any{}
	}
	s.Details[key] = v
}

func (s *SyncStats) add(r UpsertResult) {
	s.Seen++
	if r.Created {
		s.Created++
	} else if r.Updated {
		s.Updated++
	}
}

// Errors of the runner.
var (
	ErrNotImplemented  = errors.New("discovery: connector not implemented")
	ErrUnknownSource   = errors.New("discovery: unknown source")
	ErrSourceDisabled  = errors.New("discovery: source is disabled")
	ErrAlreadyRunning  = errors.New("discovery: a sync of this source is already running")
	ErrMissingSecret   = errors.New("discovery: required secret is not set")
	ErrResponseTooBig  = errors.New("discovery: response exceeds the size cap")
	ErrMalformedSource = errors.New("discovery: malformed source data")
)

// SyncContext is what the framework hands to a connector for one run.
type SyncContext struct {
	SourceID string
	HTTP     *Fetcher
	Store    *Store
	// Config is external_sources.config: non-secret settings.
	Config json.RawMessage
	// Secret reads a secret by its environment variable name, at the moment
	// it is needed (Options.Getenv; in the server the stored value first).
	Secret func(name string) string
	State  *State
	Log    *slog.Logger
	Now    func() time.Time
}

// DecodeConfig unmarshals the source configuration over the defaults in v.
func (sc *SyncContext) DecodeConfig(v any) error {
	if len(sc.Config) == 0 || string(sc.Config) == "null" {
		return nil
	}
	if err := json.Unmarshal(sc.Config, v); err != nil {
		return fmt.Errorf("discovery: source config of %s: %w", sc.SourceID, err)
	}
	return nil
}
