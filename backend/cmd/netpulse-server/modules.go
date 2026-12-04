package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/ingest"
	"github.com/tjorvenhu/netpulse/backend/internal/naming"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// modules builds the parts of the server this process runs, by role. It is
// the one place where packages are wired together. A package that joins the
// server adds a block here: construct it from the fields of app, append a
// module with its Mount (HTTP routes) and Run (background work).
//
// Expected to join, by role:
//
//	api           httpx and auth, adminapi, publicapi, sse
//	scheduler     registry, scheduler, coverage
//	intelligence  stats, intelligence, incidents
//	routing       routing
//	discovery     discovery
//	notify        notifications
//
// Seams those packages replace or use:
//
//	ingest.Deps.ASNLookup   maps traceroute hops to origin ASNs
//	app.bus                 bus.Publisher and bus.Subscriber for events
//	app.settings            cached system_settings reader
//	app.sealer              encryption of *_enc columns
//	app.health              health.Registry, one check per role
//	app.metrics             Prometheus registry
func (a *app) modules(ctx context.Context) ([]module, error) {
	var mods []module

	geo, err := geoip.New(a.cfg.GeoIP, geoip.Deps{Pool: a.pool, Logger: a.logger, Now: a.clock.Now})
	if err != nil {
		return nil, err
	}
	a.health.Register("geoip", geoHealth(geo))
	mods = append(mods, module{name: "geoip", run: func(ctx context.Context) error {
		defer geo.Close()
		geo.Run(ctx)
		return nil
	}})
	if a.cfg.Has(config.RoleDiscovery) && a.cfg.PeeringDBSync {
		mods = append(mods, module{name: "peeringdb-sync", run: func(ctx context.Context) error {
			return syncNetworkTypes(ctx, a, geo)
		}})
	}
	var (
		resolver     geoip.Resolver         = geo
		locationCode nodes.LocationCodeFunc = naming.LocationCode
	)

	if a.cfg.Has(config.RoleAPI) {
		api, err := agentapi.New(ctx, agentapi.Deps{
			Pool: a.pool, ClickHouse: a.ch, Results: a.bus, Events: a.bus, Settings: a.settings, Sealer: a.sealer,
			GeoIP: resolver, Location: locationCode, Clock: a.clock, Logger: a.logger.With("module", "agentapi"),
			Metrics: a.metrics, Health: a.health,
			Config: agentapi.Config{
				Audience:         a.cfg.AgentAudience(),
				PublicURL:        a.cfg.PublicURL.String(),
				TrustedProxies:   a.cfg.TrustedProxies,
				PublicEnrollment: a.cfg.PublicEnrollment,
				Limits: agentapi.Limits{
					EnrollRequestsPerIPMinute: a.cfg.Enrollment.RequestsPerIPMinute,
					NewPerIPHour:              a.cfg.Enrollment.NewPerIPHour,
					NewPerPrefixHour:          a.cfg.Enrollment.NewPerPrefixHour,
					NewGlobalHour:             a.cfg.Enrollment.NewGlobalHour,
				},
				RenameDebounce:      a.cfg.Nodes.RenameDebounce,
				BackpressurePending: a.cfg.Ingest.BackpressurePending,
			},
		})
		if err != nil {
			return nil, err
		}
		mods = append(mods, module{name: "agentapi", mount: api.Mount, run: api.Run})

		monitor := nodes.NewMonitor(nodes.MonitorDeps{
			Pool: a.pool, ClickHouse: a.ch, Bus: a.bus, Settings: a.settings, Clock: a.clock,
			Logger: a.logger.With("module", "nodes"), Health: a.health, Metrics: a.metrics,
			Config: nodes.MonitorConfig{
				OfflineGrace:       a.cfg.Nodes.OfflineGrace,
				MassOfflineShare:   a.cfg.Nodes.MassOfflineShare,
				MassOfflineMinimum: a.cfg.Nodes.MassOfflineMinimum,
			},
		})
		mods = append(mods, module{name: "nodes", run: monitor.Run})
	}

	if a.cfg.Has(config.RoleIngest) {
		worker, err := ingest.New(ingest.Deps{
			Pool: a.pool, ClickHouse: a.ch, Stream: a.bus, Clock: a.clock,
			Logger: a.logger.With("module", "ingest"), Metrics: a.metrics, Health: a.health,
			Config: ingest.Config{
				BatchSize:     a.cfg.Ingest.BatchSize,
				FlushInterval: a.cfg.Ingest.FlushInterval,
				MaxDeliver:    a.cfg.Ingest.MaxDeliver,
				SampleRate:    a.cfg.Ingest.SampleRate,
			},
		})
		if err != nil {
			return nil, err
		}
		mods = append(mods, module{name: "ingest", run: worker.Run})
	}

	return mods, nil
}

// geoHealth reports the location databases as one component. Without any
// usable provider nodes are still enrolled, but named XX-UNK, so that state
// is degraded and not failing.
func geoHealth(geo *geoip.Service) health.Check {
	return func(context.Context) health.Status {
		var ok int
		var problems []string
		for _, h := range geo.Health() {
			switch h.Status {
			case geoip.HealthOK:
				ok++
			case geoip.HealthDegraded, geoip.HealthFailing:
				problems = append(problems, fmt.Sprintf("%s: %s", h.Provider, h.LastError))
			}
		}
		switch {
		case ok == 0:
			return health.Status{State: health.StateDegraded, Detail: "no location database loaded, new nodes are named without a place"}
		case len(problems) > 0:
			return health.Status{State: health.StateDegraded, Detail: strings.Join(problems, "; "), Metrics: map[string]float64{"providers_ok": float64(ok)}}
		}
		return health.Status{State: health.StateOK, Metrics: map[string]float64{"providers_ok": float64(ok)}}
	}
}

// syncNetworkTypes keeps autonomous_systems in step with PeeringDB. The sync
// itself refuses to run more often than once a day, so the hourly attempt
// only decides how soon after a missed day it catches up.
func syncNetworkTypes(ctx context.Context, a *app, geo *geoip.Service) error {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		res, err := geo.SyncNetworks(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			a.logger.Warn("peeringdb sync failed", "error", err)
		case !res.Skipped:
			a.logger.Info("peeringdb sync done", "seen", res.Seen, "created", res.Created, "updated", res.Updated, "removed", res.Removed)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
