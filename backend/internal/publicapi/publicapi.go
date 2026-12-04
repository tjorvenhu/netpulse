// Package publicapi serves the public API (/api/v1): what the website and
// third parties read, and the account routes of signed-in contributors.
//
// Three rules shape every handler:
//   - Privacy: no response contains an IP address, a hostname, an exact
//     coordinate, an internal name, a node UUID or owner data of a community
//     node. Node data is aggregated into grid cells (cells.go,
//     docs/api/privacy-aggregation.md).
//   - Honesty: aggregates carry meta.freshness and meta.coverage; with no or
//     too little data the state is unknown or insufficient_data and numbers
//     are null (thresholds in package chq).
//   - Cost: ClickHouse is only reached through chq with caps, identifiers are
//     whitelisted, responses are cached in process and rate limited.
package publicapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
	"github.com/tjorvenhu/netpulse/backend/internal/publicapi/account"
	"github.com/tjorvenhu/netpulse/backend/internal/sse"
)

// Prefix is the path prefix of the public API.
const Prefix = "/api/v1"

// Options are the configuration values the public API needs. The server
// bootstrap fills them from NETPULSE_* variables.
type Options struct {
	// Site URLs, as reported by GET /meta.
	PublicURL     string
	AdminURL      string
	APIURL        string
	AgentURL      string
	RepositoryURL string
	DocsURL       string
	BrandName     string
	Tagline       string
	// AgentImage is the container image of the agent, without a tag.
	AgentImage string
	// TrustedProxies are the CIDRs whose X-Forwarded-For is believed.
	TrustedProxies []netip.Prefix
	// SecretKey is NETPULSE_SECRET_KEY decoded (32 bytes). It encrypts the
	// configuration of notification channels.
	SecretKey []byte
	// PreviousSecretKeys are NETPULSE_SECRET_KEY_PREVIOUS decoded: they open
	// channel configurations sealed before a key rotation.
	PreviousSecretKeys [][]byte
	// DemoMode sets meta.demo on every response.
	DemoMode bool
	// PublicRegistration and Accounts are reported in SiteMeta.features.
	PublicRegistration bool
	Accounts           bool
	// AnonRatePerMin bounds requests per client address without an API key
	// (NETPULSE_PUBLIC_RATE_PER_MIN). Default DefaultAnonRatePerMin.
	AnonRatePerMin int
	// MinGroup is the privacy threshold k (NETPULSE_PRIVACY_MIN_GROUP): no
	// public breakdown describes a group of fewer than k community nodes or
	// k operators. Values below 2 select privacy.DefaultMinGroup.
	MinGroup int
	// AccountDeletionGrace is the time between a deletion request and the
	// deletion (NETPULSE_ACCOUNT_DELETION_GRACE_DAYS). Zero: the default.
	AccountDeletionGrace time.Duration
}

// CoverageScorer completes a coverage report (GET /coverage). The API fills
// Totals and the gaps it can read from the data; the scorer sets Score and
// Components and may replace or extend Gaps. Implemented by the coverage
// engine. The method set is the same as adminapi.CoverageScorer.
type CoverageScorer interface {
	Score(ctx context.Context, report *contract.CoverageReport) error
}

// Deps are the dependencies of the public API. Pool, CH and Auth are needed
// to serve requests; with all of them nil the API still mounts, which is how
// the OpenAPI test lists the routes.
type Deps struct {
	Pool   *pgxpool.Pool
	CH     driver.Conn
	Logger *slog.Logger
	Clock  func() time.Time
	Auth   *auth.Service
	// Broker is the event broker shared with the admin API. nil: the public
	// API creates its own.
	Broker *sse.Broker
	// Coverage may be nil: GET /coverage then answers 503 "unavailable".
	Coverage CoverageScorer
	// ChannelVerifier confirms own notification channels. nil: those
	// routes answer 503.
	ChannelVerifier account.ChannelVerifier
	Options         Options
}

// API is the public API. Create it with New, then call Mount once.
type API struct {
	d       Deps
	rt      *httpx.Router
	ch      *chq.Client
	cache   *httpx.Cache
	limiter *httpx.Limiter
}

// New returns the public API.
func New(d Deps) *API {
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.Options.AnonRatePerMin <= 0 {
		d.Options.AnonRatePerMin = DefaultAnonRatePerMin
	}
	d.Options.MinGroup = privacy.Normalize(d.Options.MinGroup)
	if d.Broker == nil {
		d.Broker = sse.NewBroker(sse.Options{Logger: d.Logger, Clock: d.Clock})
	}
	a := &API{d: d, ch: chq.New(d.CH, chq.PublicLimits), cache: httpx.NewCache(4096, d.Clock)}
	if d.Auth != nil {
		a.limiter = d.Auth.Limiter()
	} else {
		a.limiter = httpx.NewLimiter(d.Clock)
	}
	if d.Pool != nil {
		a.registerPollers()
	}
	return a
}

// Mount registers all routes of the public API on mux.
func (a *API) Mount(mux *http.ServeMux) {
	rt := a.d.Auth.Router(mux, Prefix, auth.ScopeWeb, auth.RouterOptions{
		Logger: a.d.Logger, Clock: a.d.Clock, TrustedProxies: a.d.Options.TrustedProxies,
		AnyOriginRead: true, APIKeys: true})
	a.rt = rt
	a.d.Auth.Handlers(auth.ScopeWeb).Mount(rt)
	a.mount(rt)
	account.New(account.Deps{Pool: a.d.Pool, Logger: a.d.Logger, Clock: a.d.Clock, Auth: a.d.Auth,
		SecretKey: a.d.Options.SecretKey, PreviousSecretKeys: a.d.Options.PreviousSecretKeys, DemoMode: a.d.Options.DemoMode, Verifier: a.d.ChannelVerifier,
		DeletionGrace: a.d.Options.AccountDeletionGrace}).Mount(rt)
	rt.Fallback()
}

// Routes lists the mounted routes with their documentation. Call it after
// Mount.
func (a *API) Routes() []httpx.Route {
	if a.rt == nil {
		return nil
	}
	return a.rt.Routes()
}
