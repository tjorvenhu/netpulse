package geoip

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Config is the configuration of the whole package. ConfigFromEnv fills it
// from NETPULSE_* variables.
type Config struct {
	Dir          string   // NETPULSE_GEOIP_DIR, default data/geoip
	AutoDownload bool     // NETPULSE_GEOIP_AUTO_DOWNLOAD, default true
	Databases    []string // NETPULSE_GEOIP_DATABASES, list of .mmdb files
	Order        []string // NETPULSE_GEOIP_ORDER, default maxmind,dbip,ipinfo

	MaxMindAccountID  string // NETPULSE_MAXMIND_ACCOUNT_ID
	MaxMindLicenseKey string // NETPULSE_MAXMIND_LICENSE_KEY
	IPinfoToken       string // NETPULSE_IPINFO_TOKEN

	RIPEstatMode       RoutingMode // NETPULSE_RIPESTAT_MODE: off, fallback (default), crosscheck
	RIPEstatSourceApp  string      // NETPULSE_RIPESTAT_SOURCEAPP, default netpulse
	RIPEstatDailyLimit int         // NETPULSE_RIPESTAT_DAILY_LIMIT, default 1000

	PeeringDBAPIKey string // NETPULSE_PEERINGDB_API_KEY, optional

	// UserAgent is sent to every data source. Default "netpulse-geoip/1",
	// followed by NETPULSE_REPOSITORY_URL in parentheses when that is set.
	UserAgent string
}

// ConfigFromEnv reads the configuration. getenv is os.Getenv in production.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		Dir:                getenv("NETPULSE_GEOIP_DIR"),
		AutoDownload:       true,
		MaxMindAccountID:   strings.TrimSpace(getenv("NETPULSE_MAXMIND_ACCOUNT_ID")),
		MaxMindLicenseKey:  strings.TrimSpace(getenv("NETPULSE_MAXMIND_LICENSE_KEY")),
		IPinfoToken:        strings.TrimSpace(getenv("NETPULSE_IPINFO_TOKEN")),
		RIPEstatMode:       RoutingFallback,
		RIPEstatSourceApp:  strings.TrimSpace(getenv("NETPULSE_RIPESTAT_SOURCEAPP")),
		RIPEstatDailyLimit: 1000,
		PeeringDBAPIKey:    strings.TrimSpace(getenv("NETPULSE_PEERINGDB_API_KEY")),
		UserAgent:          DefaultUserAgent,
	}
	if cfg.Dir == "" {
		cfg.Dir = filepath.Join("data", "geoip")
	}
	if v := strings.TrimSpace(getenv("NETPULSE_GEOIP_AUTO_DOWNLOAD")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("geoip: NETPULSE_GEOIP_AUTO_DOWNLOAD=%q is not true or false", v)
		}
		cfg.AutoDownload = b
	}
	cfg.Databases = splitList(getenv("NETPULSE_GEOIP_DATABASES"))
	cfg.Order = splitList(strings.ToLower(getenv("NETPULSE_GEOIP_ORDER")))
	for _, vendor := range cfg.Order {
		if vendor != SourceDBIP && vendor != SourceMaxMind && vendor != SourceIPinfo {
			return Config{}, fmt.Errorf("geoip: NETPULSE_GEOIP_ORDER names %q, known are dbip, maxmind, ipinfo", vendor)
		}
	}
	if (cfg.MaxMindAccountID == "") != (cfg.MaxMindLicenseKey == "") {
		return Config{}, errors.New("geoip: set both NETPULSE_MAXMIND_ACCOUNT_ID and NETPULSE_MAXMIND_LICENSE_KEY, or neither")
	}
	if v := strings.ToLower(strings.TrimSpace(getenv("NETPULSE_RIPESTAT_MODE"))); v != "" {
		switch RoutingMode(v) {
		case RoutingOff, RoutingFallback, RoutingCrossCheck:
			cfg.RIPEstatMode = RoutingMode(v)
		default:
			return Config{}, fmt.Errorf("geoip: NETPULSE_RIPESTAT_MODE=%q, known are off, fallback, crosscheck", v)
		}
	}
	if cfg.RIPEstatSourceApp == "" {
		cfg.RIPEstatSourceApp = "netpulse"
	}
	if !sourceAppPattern.MatchString(cfg.RIPEstatSourceApp) {
		return Config{}, fmt.Errorf("geoip: NETPULSE_RIPESTAT_SOURCEAPP=%q: only letters, digits, hyphen and underscore are allowed", cfg.RIPEstatSourceApp)
	}
	if v := strings.TrimSpace(getenv("NETPULSE_RIPESTAT_DAILY_LIMIT")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n == 0 {
			return Config{}, fmt.Errorf("geoip: NETPULSE_RIPESTAT_DAILY_LIMIT=%q is not a number (negative means no limit)", v)
		}
		cfg.RIPEstatDailyLimit = n
	}
	if repo := strings.TrimSpace(getenv("NETPULSE_REPOSITORY_URL")); repo != "" {
		cfg.UserAgent += " (+" + repo + ")"
	}
	return cfg, nil
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// Deps are the dependencies of the package.
type Deps struct {
	// Pool is optional. With it, the operator's overrides and the PeeringDB
	// types are read from autonomous_systems and SyncNetworks works.
	Pool       *pgxpool.Pool
	HTTPClient *http.Client
	Logger     *slog.Logger
	Now        func() time.Time
}

// Service wires the database manager, RIPEstat, the classifier and the chain
// resolver. It implements Resolver.
type Service struct {
	Manager    *Manager
	Chain      *Chain
	RIPEstat   *RIPEstat  // nil when NETPULSE_RIPESTAT_MODE=off
	PeeringDB  *PeeringDB // nil without a pool
	Classifier *Classifier
}

// New builds the service. It loads the databases that are on disk and makes
// no request. Run starts the downloads.
func New(cfg Config, deps Deps) (*Service, error) {
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.HTTPClient == nil {
		deps.HTTPClient = &http.Client{}
	}
	logger := deps.Logger.With("component", "geoip")

	manager, err := NewManager(ManagerConfig{
		Dir:               cfg.Dir,
		AutoDownload:      cfg.AutoDownload,
		Files:             cfg.Databases,
		MaxMindAccountID:  cfg.MaxMindAccountID,
		MaxMindLicenseKey: cfg.MaxMindLicenseKey,
		IPinfoToken:       cfg.IPinfoToken,
		Order:             cfg.Order,
		HTTPClient:        deps.HTTPClient,
		UserAgent:         cfg.UserAgent,
		Now:               deps.Now,
		Logger:            logger,
	})
	if err != nil {
		return nil, err
	}
	s := &Service{Manager: manager, Classifier: &Classifier{Logger: logger}}

	if cfg.RIPEstatMode != RoutingOff {
		s.RIPEstat, err = NewRIPEstat(RIPEstatConfig{
			SourceApp:  cfg.RIPEstatSourceApp,
			DailyLimit: cfg.RIPEstatDailyLimit,
			HTTPClient: deps.HTTPClient,
			UserAgent:  cfg.UserAgent,
			Now:        deps.Now,
			Logger:     logger,
		})
		if err != nil {
			_ = manager.Close()
			return nil, err
		}
	}
	if deps.Pool != nil {
		s.Classifier.Store = NewPGASStore(deps.Pool, 0, deps.Now)
		s.PeeringDB = NewPeeringDB(PeeringDBConfig{
			APIKey:     cfg.PeeringDBAPIKey,
			UserAgent:  cfg.UserAgent,
			HTTPClient: deps.HTTPClient,
			Now:        deps.Now,
			Logger:     logger,
		}, deps.Pool)
	}

	chainCfg := ChainConfig{
		Providers:   manager.Providers(),
		RoutingMode: cfg.RIPEstatMode,
		Classifier:  s.Classifier,
		Now:         deps.Now,
		Logger:      logger,
	}
	if s.RIPEstat != nil {
		chainCfg.Routing = s.RIPEstat
	}
	s.Chain = NewChain(chainCfg)
	manager.onInstall = s.Chain.Purge
	return s, nil
}

// Lookup implements Resolver.
func (s *Service) Lookup(ctx context.Context, ip netip.Addr) (Info, error) {
	return s.Chain.Lookup(ctx, ip)
}

// LookupWithHints is Lookup with facts about the node, see Hints.
func (s *Service) LookupWithHints(ctx context.Context, ip netip.Addr, hints Hints) (Info, error) {
	return s.Chain.LookupWithHints(ctx, ip, hints)
}

// Run downloads missing databases and keeps them fresh until ctx ends.
func (s *Service) Run(ctx context.Context) { s.Manager.Run(ctx) }

// Attributions returns the credits the website has to show for the data
// sources in use.
func (s *Service) Attributions() []Attribution { return s.Chain.Attributions() }

// Health returns the state of every provider.
func (s *Service) Health() []Health { return s.Chain.Health() }

// ErrNoDatabase is returned by SyncNetworks when the service was built
// without a pool.
var ErrNoDatabase = errors.New("geoip: no database pool configured")

// SyncNetworks runs the PeeringDB sync, see PeeringDB.SyncNetworks. Call it
// from a daily job of the discovery role.
func (s *Service) SyncNetworks(ctx context.Context) (SyncResult, error) {
	if s.PeeringDB == nil {
		return SyncResult{}, ErrNoDatabase
	}
	res, err := s.PeeringDB.SyncNetworks(ctx)
	if err == nil && !res.Skipped {
		if store, ok := s.Classifier.Store.(*PGASStore); ok {
			store.Purge()
		}
		s.Chain.Purge()
	}
	return res, err
}

// Close releases the databases.
func (s *Service) Close() error { return s.Manager.Close() }
