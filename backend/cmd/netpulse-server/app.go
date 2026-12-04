package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/coverage"
	"github.com/tjorvenhu/netpulse/backend/internal/discovery"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/incidents"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/migrate"
	"github.com/tjorvenhu/netpulse/backend/internal/notify"
	"github.com/tjorvenhu/netpulse/backend/internal/observability"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/healthboard"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/registry"
	"github.com/tjorvenhu/netpulse/backend/internal/routing"
	"github.com/tjorvenhu/netpulse/backend/internal/scheduler"
	"github.com/tjorvenhu/netpulse/backend/migrations"
)

// startupPatience is how long the server waits for PostgreSQL, ClickHouse and
// NATS at start, so that it can be started together with them.
const startupPatience = 90 * time.Second

// app holds what every module is built from.
type app struct {
	cfg      *config.Config
	logger   *slog.Logger
	clock    platform.Clock
	pool     *pgxpool.Pool
	ch       driver.Conn
	bus      *bus.Bus
	settings *platform.Settings
	sealer   *platform.Sealer
	metrics  *prometheus.Registry
	health   *health.Registry
	board    *healthboard.Board // the checks of all processes

	// Set by modules for the roles this process runs, nil otherwise. The
	// admin API reads status from them and starts manual runs.
	discovery    *discovery.Runner
	routing      *routing.Service
	notify       *notify.Engine
	intelligence *intelligence.Engine
	incidents    *incidents.Engine
	scheduler    *scheduler.Service
	registry     *registry.Service
	coverage     *coverage.Service

	// agentInternal serves the internal agent listener
	// (NETPULSE_AGENT_INTERNAL_LISTEN). Nil when there is none or this
	// process does not run the api role.
	agentInternal http.Handler
}

// module is one part of the server: an HTTP surface, background work, or both.
type module struct {
	name  string
	mount platform.Mount
	run   func(ctx context.Context) error
}

// run starts the server and blocks until ctx ends or a part fails. onListen,
// when not nil, is called with the bound address once the listener is open.
func run(ctx context.Context, cfg *config.Config, logger *slog.Logger, onListen func(net.Addr)) error {
	logger.Info("starting", "version", version, "roles", cfg.RoleList(), "listen", cfg.Listen)

	shutdownTracing, err := observability.SetupTracing(ctx, cfg.OTLPEndpoint, "netpulse-server", version)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(c)
	}()

	a := &app{cfg: cfg, logger: logger, clock: platform.SystemClock(), metrics: observability.NewMetricsRegistry()}
	a.health = health.NewRegistry(a.clock.Now)

	if err := platform.Retry(ctx, startupPatience, 2*time.Second, func(ctx context.Context) error {
		a.pool, err = platform.OpenPostgres(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
		return err
	}); err != nil {
		return err
	}
	defer a.pool.Close()

	if err := platform.Retry(ctx, startupPatience, 2*time.Second, func(ctx context.Context) error {
		a.ch, err = platform.OpenClickHouse(ctx, cfg.ClickHouseURL)
		return err
	}); err != nil {
		return err
	}
	defer a.ch.Close()

	if err := platform.Retry(ctx, startupPatience, 2*time.Second, func(ctx context.Context) error {
		a.bus, err = bus.Connect(bus.Options{
			URL: cfg.NATSURL, Prefix: cfg.NATSPrefix, Logger: logger,
			DedupWindow: cfg.Ingest.DedupWindow, ResultsMaxBytes: cfg.Ingest.StreamMaxBytes,
		})
		if err != nil {
			return err
		}
		if err := a.bus.EnsureStreams(ctx); err != nil {
			a.bus.Close()
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	defer a.bus.Close()

	var migrated atomic.Bool
	migrateOpts := migrate.Options{Logger: logger.With("module", "migrate")}
	if cfg.Getenv != nil {
		migrateOpts.AcceptChanged = migrate.ParseAccepted(cfg.Getenv(migrate.EnvAcceptChanged))
	}
	applied, err := migrate.Postgres(ctx, a.pool, migrations.FS, "postgres", migrateOpts)
	if err != nil {
		return err
	}
	appliedCH, err := migrate.ClickHouse(ctx, a.ch, migrations.FS, "clickhouse", migrateOpts)
	if err != nil {
		return err
	}
	migrated.Store(true)
	logger.Info("migrations applied", "postgres", applied, "clickhouse", appliedCH)

	if a.sealer, err = platform.NewSealer(cfg.SecretKey, cfg.SecretKeyPrevious...); err != nil {
		return err
	}
	a.settings = platform.NewSettings(a.pool, logger)
	if err := a.settings.Refresh(ctx); err != nil {
		return err
	}
	a.registerInfrastructureHealth()

	mods, err := a.modules(ctx)
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle("GET /healthz", observability.Healthz())
	mux.Handle("GET /readyz", observability.Readyz(logger,
		observability.ReadyCheck{Name: "postgres", Check: a.pool.Ping},
		observability.ReadyCheck{Name: "clickhouse", Check: a.ch.Ping},
		observability.ReadyCheck{Name: "nats", Check: a.bus.Ping},
		observability.ReadyCheck{Name: "migrations", Check: func(context.Context) error {
			if !migrated.Load() {
				return errors.New("migrations not applied")
			}
			return nil
		}},
	))
	mux.Handle("GET /metrics", observability.MetricsHandler(a.metrics, cfg.MetricsToken, cfg.TrustedProxies))
	for _, m := range mods {
		if m.mount != nil {
			m.mount(mux)
		}
	}

	// The security headers of the API go on every response of this listener:
	// agent routes, install script, health, metrics and unknown paths as well.
	httpMetrics := observability.NewHTTPMetrics(a.metrics)
	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           observability.Middleware(logger, httpMetrics, cfg.TrustedProxies)(httpx.SecurityHeaders()(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		// No WriteTimeout: the same listener will carry server-sent events.
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
	}

	if onListen != nil {
		onListen(listener.Addr())
	}

	// The internal agent listener carries the agent routes only, for the
	// node built into the stack. No proxy stands in front of it.
	var internal *http.Server
	var internalListener net.Listener
	if a.agentInternal != nil {
		internal = &http.Server{
			Handler:           observability.Middleware(logger, httpMetrics, platform.TrustedProxies{})(httpx.SecurityHeaders()(a.agentInternal)),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       60 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
		}
		if internalListener, err = net.Listen("tcp", cfg.AgentInternalListen); err != nil {
			listener.Close()
			return fmt.Errorf("listen on %s (NETPULSE_AGENT_INTERNAL_LISTEN): %w", cfg.AgentInternalListen, err)
		}
	}

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error { return a.settings.Run(gctx) })
	for _, m := range mods {
		if m.run == nil {
			continue
		}
		g.Go(func() error {
			if err := m.run(gctx); err != nil && gctx.Err() == nil {
				return fmt.Errorf("%s: %w", m.name, err)
			}
			return nil
		})
	}
	g.Go(func() error {
		logger.Info("listening", "addr", listener.Addr().String())
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	})
	if internal != nil {
		g.Go(func() error {
			logger.Info("internal agent listener", "addr", internalListener.Addr().String())
			if err := internal.Serve(internalListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		})
	}
	g.Go(func() error {
		<-gctx.Done()
		logger.Info("shutting down")
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if internal != nil {
			_ = internal.Shutdown(c)
		}
		return server.Shutdown(c)
	})
	return g.Wait()
}

func (a *app) registerInfrastructureHealth() {
	check := func(ping func(context.Context) error, failing string) health.Check {
		return func(ctx context.Context) health.Status {
			c, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			start := time.Now()
			if err := ping(c); err != nil {
				return health.Status{State: health.StateFailing, Detail: failing}
			}
			return health.Status{State: health.StateOK, Metrics: map[string]float64{"ping_ms": float64(time.Since(start).Microseconds()) / 1000}}
		}
	}
	a.health.Register("postgres", check(a.pool.Ping, "PostgreSQL does not answer"))
	a.health.Register("clickhouse", check(a.ch.Ping, "ClickHouse does not answer"))
	a.health.Register("nats", check(a.bus.Ping, "NATS JetStream does not answer"))
}
