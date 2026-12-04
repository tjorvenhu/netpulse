package main

import (
	"context"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/ingest"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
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
//	geoip.Resolver          the provider chain replaces the empty table below
//	nodes.LocationCodeFunc  internal/naming supplies the LOC part of node names
//	ingest.Deps.ASNLookup   maps traceroute hops to origin ASNs
//	app.bus                 bus.Publisher and bus.Subscriber for events
//	app.settings            cached system_settings reader
//	app.sealer              encryption of *_enc columns
//	app.health              health.Registry, one check per role
//	app.metrics             Prometheus registry
func (a *app) modules(ctx context.Context) ([]module, error) {
	var (
		resolver     geoip.Resolver         = geoip.Static{}
		locationCode nodes.LocationCodeFunc = nodes.UnknownLocationCode
	)
	var mods []module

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
