package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/cleanup"
	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/coverage"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
	"github.com/tjorvenhu/netpulse/backend/internal/discovery"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/incidents"
	"github.com/tjorvenhu/netpulse/backend/internal/ingest"
	"github.com/tjorvenhu/netpulse/backend/internal/installer"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/loop"
	"github.com/tjorvenhu/netpulse/backend/internal/localnode"
	"github.com/tjorvenhu/netpulse/backend/internal/naming"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/notify"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/healthboard"
	"github.com/tjorvenhu/netpulse/backend/internal/registry"
	"github.com/tjorvenhu/netpulse/backend/internal/releases"
	"github.com/tjorvenhu/netpulse/backend/internal/routing"
	"github.com/tjorvenhu/netpulse/backend/internal/scheduler"
	"github.com/tjorvenhu/netpulse/backend/internal/throughput"
	"github.com/tjorvenhu/netpulse/backend/internal/trust"
)

// modules builds the parts of the server this process runs, by role. It is
// the one place where packages are wired together. A package that joins the
// server adds a block here: construct it from the fields of app, append a
// module with its Mount (HTTP routes) and Run (background work).
//
// Expected to join, by role (api: auth, publicapi, adminapi and sse are wired
// in api.go):
//
//	scheduler     registry, scheduler, coverage
//	intelligence  stats, intelligence, incidents, trust
//	routing       routing
//	discovery     discovery
//	notify        notifications
//	throughput    far end of throughput measurements (opt-in, never in "all")
//
// Seams those packages replace or use:
//
//	ingest.Deps.ASNLookup   maps traceroute hops to origin ASNs (geoip.ASNCache)
//	app.bus                 bus.Publisher and bus.Subscriber for events
//	app.settings            cached system_settings reader
//	app.sealer              encryption of *_enc columns
//	app.health              health.Registry, one check per role
//	app.metrics             Prometheus registry
func (a *app) modules(ctx context.Context) ([]module, error) {
	var mods []module

	// Every process reports its checks to component_health, so the
	// operations center of any process shows all roles. A check that keeps
	// failing goes to the notification engine as platform.problem
	// (busevents.go), and so does a process that stops reporting.
	host, _ := os.Hostname()
	a.board = healthboard.New(healthboard.Deps{
		Pool: a.pool, Registry: a.health, Logger: a.logger.With("module", "healthboard"), Now: a.clock.Now,
		Instance: fmt.Sprintf("%s:%d", host, os.Getpid()), Events: a.bus,
	}, healthboard.Config{SilentAfter: a.cfg.InstanceSilentAfter})
	mods = append(mods, module{name: "healthboard", run: a.board.Run})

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

	// The PeeringDB connector of discovery is the one importer of network
	// types; geoip reads what it wrote to autonomous_systems.
	if a.cfg.Has(config.RoleDiscovery) {
		runner, err := discovery.NewRunner(
			discovery.Deps{Pool: a.pool, Logger: a.logger.With("module", "discovery"), Clock: a.clock},
			discovery.Options{
				BrandName: a.cfg.BrandName, SiteURL: a.cfg.PublicURL.String(),
				CacheDir: filepath.Join(a.cfg.DataDir, "discovery"), Getenv: a.sourceCredentials().Getenv,
			},
			discovery.DefaultConnectors()...)
		if err != nil {
			return nil, err
		}
		a.discovery = runner
		run := runner.Run
		if a.cfg.DiscoverySync {
			a.health.Register("discovery", runner.Health)
		} else {
			run = runner.EnsureSources
		}
		mods = append(mods, module{name: "discovery", run: run})
	}

	if a.cfg.Has(config.RoleRouting) {
		opt, err := routing.OptionsFromEnv(a.cfg.Getenv, a.cfg.BrandName, a.cfg.PublicURL.String())
		if err != nil {
			return nil, err
		}
		opt.TempDir = filepath.Join(a.cfg.DataDir, "routing-tmp")
		svc, err := routing.New(routing.Deps{
			Postgres: a.pool, ClickHouse: a.ch, Log: a.logger.With("module", "routing"),
			Clock: a.clock, Options: opt, Publisher: a.bus, RouteViewsCollectors: a.sourceCredentials().RouteViewsCollectors,
		})
		if err != nil {
			return nil, err
		}
		a.routing = svc
		a.health.Register("routing", svc.Health)
		mods = append(mods, module{name: "routing", run: svc.Run})
	}

	if a.cfg.Has(config.RoleScheduler) {
		if err := a.schedulerModules(ctx, &mods); err != nil {
			return nil, err
		}
	}

	if a.cfg.Has(config.RoleNotify) {
		engine, err := notify.New(
			notify.Deps{Pool: a.pool, Logger: a.logger.With("module", "notify"), Clock: a.clock, Sealer: a.sealer, Events: busEvents{a.bus}},
			notify.Options{
				BrandName: a.cfg.BrandName, SiteURL: strings.TrimRight(a.cfg.PublicURL.String(), "/"), AdminURL: urlString(a.cfg.AdminURL),
				SMTP: notify.SMTPOptions{
					Addr: a.cfg.SMTP.Addr, From: a.cfg.SMTP.From, FromName: a.cfg.SMTP.FromName,
					Username: a.cfg.SMTP.Username, Password: a.cfg.SMTP.Password, ImplicitTLS: a.cfg.SMTP.ImplicitTLS,
				},
			})
		if err != nil {
			return nil, err
		}
		a.notify = engine
		a.health.Register("notify", engine.Health)
		mods = append(mods, module{name: "notify", run: engine.Run})
	}

	// Detectors and incident correlation. Both read their thresholds from
	// system_settings (intelligence.*, incidents.*) at every pass and run
	// single-flight across processes through PostgreSQL advisory locks.
	// Platform health is derived from the data (age of the newest
	// measurement, nodes that went offline together). Diagnostics go to the
	// scheduler (incidentDiagnostics), bounded by the incidents.diagnostics_*
	// settings.
	if a.cfg.Has(config.RoleIntelligence) {
		instance, _ := os.Hostname()
		det := intelligence.New(intelligence.Deps{
			Pool: a.pool, ClickHouse: a.ch, Logger: a.logger.With("module", "intelligence"),
			Now: a.clock.Now, Events: a.bus, Instance: instance,
		})
		sched, _, _ := a.plannerServices()
		eng := incidents.New(incidents.Deps{
			Pool: a.pool, ClickHouse: a.ch, Logger: a.logger.With("module", "incidents"),
			Now: a.clock.Now, Events: a.bus, Instance: instance, Diagnostics: incidentDiagnostics{sched},
		})
		// Trust scores and levels of the nodes (docs/trust.md), every
		// trust.interval_sec, single-flight like the detectors.
		tr := trust.New(trust.Deps{
			Pool: a.pool, ClickHouse: a.ch, Logger: a.logger.With("module", "trust"),
			Now: a.clock.Now, Events: a.bus, Instance: instance,
		})
		a.intelligence, a.incidents = det, eng
		a.health.Register("intelligence", loopHealth(a.clock.Now, det.Status, func() time.Duration { return det.Config().Interval }, a.storedLoop("intelligence.detector")))
		a.health.Register("incidents", loopHealth(a.clock.Now, eng.Status, func() time.Duration { return eng.Config().Interval }, a.storedLoop("incidents")))
		a.health.Register("trust", trustHealth(a.clock.Now, tr, a.storedLoop(trust.LoopName)))
		a.metrics.MustRegister(loopCollector{det.Status, det.BaselineStatus, eng.Status, tr.Status})
		mods = append(mods, module{name: "intelligence", run: det.Run}, module{name: "incidents", run: eng.Run},
			module{name: "trust", run: tr.Run})
	}

	var (
		resolver     geoip.Resolver         = geo
		locationCode nodes.LocationCodeFunc = naming.LocationCode
	)
	if a.cfg.GeoIPFixedFile != "" {
		fixed, err := geoip.LoadFixed(a.cfg.GeoIPFixedFile)
		if err != nil {
			return nil, err
		}
		resolver = geoip.Layered{First: fixed, Then: geo}
		a.logger.Warn("fixed location table in use: it is asked before the databases", "file", a.cfg.GeoIPFixedFile)
	}

	if a.cfg.Has(config.RoleAPI) {
		if len(a.cfg.ReleaseKeys) == 0 {
			a.logger.Info("no release key configured (NETPULSE_RELEASE_KEY): agent releases are not offered")
		}
		rel := releases.New(releases.Deps{Keys: a.cfg.ReleaseKeys, Events: a.bus, Clock: a.clock, Logger: a.logger.With("module", "releases")})
		nonces, err := a.nonceStore(ctx)
		if err != nil {
			return nil, err
		}
		limiter, err := a.limiter(ctx)
		if err != nil {
			return nil, err
		}
		api, err := agentapi.New(ctx, agentapi.Deps{
			Pool: a.pool, ClickHouse: a.ch, Results: a.bus, Events: a.bus, Settings: a.settings, Sealer: a.sealer,
			GeoIP: resolver, Location: locationCode, Clock: a.clock, Logger: a.logger.With("module", "agentapi"),
			Metrics: a.metrics, Health: a.health, Releases: rel, Nonces: nonces, Limiter: limiter,
			InternalEgress: a.localNodeEgress().Addr,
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
				ThroughputTokenKey:  a.cfg.Throughput.TokenKey,
			},
		})
		if err != nil {
			return nil, err
		}
		mods = append(mods, module{name: "agentapi", mount: api.Mount, run: api.Run})
		if a.cfg.AgentInternalListen != "" {
			a.agentInternal = api.InternalHandler()
		}
		a.ensureLocalNodeToken(ctx)

		inst, err := installer.New(installer.Config{
			Brand: a.cfg.BrandName, PublicURL: a.cfg.PublicURL.String(),
			AgentURL: a.cfg.AgentURL.String(), APIURL: a.cfg.APIURL.String(), ReleaseKeys: a.cfg.ReleaseKeys,
		}, installer.Deps{Pool: a.pool, Logger: a.logger.With("module", "installer")})
		if err != nil {
			return nil, err
		}
		mods = append(mods, module{name: "installer", mount: inst.Mount})

		monitor := nodes.NewMonitor(nodes.MonitorDeps{
			Pool: a.pool, ClickHouse: a.ch, Bus: a.bus, Settings: a.settings, Clock: a.clock,
			Logger: a.logger.With("module", "nodes"), Health: a.health, Metrics: a.metrics,
			Config: nodes.MonitorConfig{
				OfflineGrace:              a.cfg.Nodes.OfflineGrace,
				MassOfflineShare:          a.cfg.Nodes.MassOfflineShare,
				MassOfflineMinimum:        a.cfg.Nodes.MassOfflineMinimum,
				MassOfflineRecoveredShare: a.cfg.Nodes.MassOfflineRecoveredShare,
				MassOfflineMaxDuration:    a.cfg.Nodes.MassOfflineMaxDuration,
			},
		})
		mods = append(mods, module{name: "nodes", run: monitor.Run})

		apiMods, err := a.apiModules(ctx)
		if err != nil {
			return nil, err
		}
		mods = append(mods, apiMods...)
	}

	if a.cfg.Has(config.RoleThroughput) {
		limiter, err := a.limiter(ctx)
		if err != nil {
			return nil, err
		}
		tp, err := throughput.New(throughput.Config{
			TokenKey: a.cfg.Throughput.TokenKey, MaxStreams: a.cfg.Throughput.MaxStreams,
			NodeBytesDay: int64(a.cfg.Throughput.NodeMBDay) << 20, TrustedProxies: a.cfg.TrustedProxies,
		}, throughput.Deps{Logger: a.logger.With("module", "throughput"), Now: a.clock.Now, Metrics: a.metrics, Limiter: limiter})
		if err != nil {
			return nil, err
		}
		mods = append(mods, module{name: "throughput", mount: tp.Mount})
	}

	if a.cfg.Has(config.RoleIngest) {
		// Hop ASNs come from the local databases of the geoip service that
		// every process starts above, never from the online routing source:
		// see geoip.Service.LookupASN.
		asns := geoip.NewASNCache(geo.LookupASN, geoip.ASNCacheConfig{Now: a.clock.Now})
		// Late results are claimed here by every ingest process. On disk:
		// it must survive a restart of NATS for a day.
		seen, err := a.bus.Store(ctx, bus.BucketResultsSeen, bus.StoreOptions{TTL: ingest.SeenTTL, MaxBytes: 1 << 30})
		if err != nil {
			return nil, err
		}
		worker, err := ingest.New(ingest.Deps{
			Pool: a.pool, ClickHouse: a.ch, Stream: a.bus, Clock: a.clock, ASNLookup: asns.ASN, Seen: seen,
			Logger: a.logger.With("module", "ingest"), Metrics: a.metrics, Health: a.health,
			Config: ingest.Config{
				BatchSize:     a.cfg.Ingest.BatchSize,
				FlushInterval: a.cfg.Ingest.FlushInterval,
				MaxDeliver:    a.cfg.Ingest.MaxDeliver,
				SampleRate:    a.cfg.Ingest.SampleRate,
				DedupWindow:   a.cfg.Ingest.DedupWindow,
			},
		})
		if err != nil {
			return nil, err
		}
		mods = append(mods, module{name: "ingest", run: worker.Run})
	}

	return mods, nil
}

// subjectSchedulerTrigger asks the process that runs the scheduler role to
// plan again. Core NATS, not persisted: a lost message only delays the change
// to the next interval run.
const subjectSchedulerTrigger = "np.events.scheduler.trigger"

// schedulerModules wires the target registry, the scheduler and the coverage
// engine. The registry's changes trigger a scheduler run, and so do node
// events that change what a node can measure or which dynamic groups it is
// in. Every run first rewrites the members of the dynamic node groups
// (refreshGroups) and the targets of the platform anchors (SyncAnchors).
// The built-in target catalog is loaded before the first
// run; a catalog that fails to load is logged and the scheduler plans with
// what the database holds.
func (a *app) schedulerModules(ctx context.Context, mods *[]module) error {
	var reg *registry.Service
	sched := scheduler.New(scheduler.Deps{
		Pool: a.pool, ClickHouse: a.ch, Logger: a.logger.With("module", "scheduler"), Now: a.clock.Now,
		Prepare: a.prepareRun(func() *registry.Service { return reg }),
	})
	reg = registry.New(registry.Deps{
		Pool: a.pool, Logger: a.logger.With("module", "registry"), Now: a.clock.Now,
		Resolver: net.DefaultResolver, OnPlanChange: sched.Trigger,
	})
	cov := coverage.New(coverage.Deps{
		Pool: a.pool, ClickHouse: a.ch, Logger: a.logger.With("module", "coverage"), Now: a.clock.Now,
	})
	a.scheduler, a.registry, a.coverage = sched, reg, cov
	a.health.Register("scheduler", sched.Health)

	for _, kind := range []string{bus.NodeEventStatus, bus.NodeEventRegistered, bus.NodeEventNetwork, bus.NodeEventLocation,
		bus.NodeEventCapabilities, bus.NodeEventVersion, bus.NodeEventRetired} {
		if _, err := a.bus.Subscribe(ctx, bus.NodeSubject(kind), func(context.Context, bus.Message) error {
			sched.Trigger(scheduler.TriggerNodeChange)
			return nil
		}); err != nil {
			return err
		}
	}

	// Changes made through the admin API, possibly in another process.
	if _, err := a.bus.Subscribe(ctx, subjectSchedulerTrigger, func(_ context.Context, m bus.Message) error {
		var req struct {
			Reason string `json:"reason"`
		}
		_ = m.Decode(&req)
		switch req.Reason {
		case scheduler.TriggerPlanChange, scheduler.TriggerTargetChange:
		default:
			req.Reason = scheduler.TriggerPlanChange
		}
		sched.Trigger(req.Reason)
		return nil
	}); err != nil {
		return err
	}

	// The PostgreSQL cleanup job: single-flight across processes like the
	// scheduler, so it goes with the role every installation runs once.
	instance, _ := os.Hostname()
	clean := cleanup.New(cleanup.Deps{
		Pool: a.pool, Logger: a.logger.With("module", "cleanup"), Now: a.clock.Now, Metrics: a.metrics, Instance: instance,
	}, cleanup.Config{})
	a.health.Register("cleanup", loopHealth(a.clock.Now, clean.Status, clean.Interval, a.storedLoop(cleanup.LoopName)))
	// The data rights worker: account deletions after their grace period
	// and measurement erasures in ClickHouse, single-flight like cleanup.
	rights := datarights.New(datarights.Deps{
		Pool: a.pool, CH: a.ch, Logger: a.logger.With("module", "datarights"), Now: a.clock.Now, Metrics: a.metrics, Instance: instance,
	}, datarights.Config{})
	a.health.Register("datarights", loopHealth(a.clock.Now, rights.Status, rights.Interval, a.storedLoop(datarights.LoopName)))

	*mods = append(*mods,
		module{name: "cleanup", run: clean.Run},
		module{name: "datarights", run: rights.Run},
		module{name: "scheduler", run: func(ctx context.Context) error {
			if report, err := reg.LoadEmbeddedCatalog(ctx); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				a.logger.Error("target catalog not loaded", "module", "registry", "error", err)
			} else {
				a.logger.Info("target catalog loaded", "module", "registry", "report", report)
			}
			return sched.Run(ctx)
		}},
		module{name: "registry", run: func(ctx context.Context) error { return reg.Run(ctx, 0) }},
		module{name: "coverage", run: cov.Run},
	)
	return nil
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

// loopHealth reports a loop that runs single-flight across processes. It
// judges the state the holder of the lock stored in intelligence_loop_state,
// so that every process reports the same, also one that never got the lock.
// The counters of this process (runs, errors, passes skipped because another
// process held the lock) are added as metrics. Without a stored state it
// judges the state in memory.
func loopHealth(now func() time.Time, status func() loop.Status, interval func() time.Duration,
	stored func(context.Context) (loop.Stored, bool, error)) health.Check {
	return func(ctx context.Context) health.Status {
		s := status()
		run := health.Run{At: s.LastRunAt, SuccessAt: s.LastSuccessAt, Running: s.Running, Error: s.LastError}
		items, took, details := s.Items, s.LastDuration, s.Details
		if stored != nil {
			if st, found, err := stored(ctx); err == nil && found {
				run = health.Run{At: st.LastRunAt, SuccessAt: st.LastSuccessAt, Error: st.LastError}
				items, took, details = st.Items, st.Duration, st.Details
			}
		}
		res := health.JudgeRun(run, interval(), now())
		res.Metrics["runs"], res.Metrics["errors"], res.Metrics["skipped_locked"] = float64(s.Runs), float64(s.Errors), float64(s.SkippedLocked)
		res.Metrics["items"], res.Metrics["last_duration_seconds"] = float64(items), took.Seconds()
		for _, k := range []string{"open_anomalies", "open_incidents"} {
			switch v := details[k].(type) {
			case int:
				res.Metrics[k] = float64(v)
			case float64:
				res.Metrics[k] = v
			}
		}
		if res.State == health.StateUnknown && s.SkippedLocked > 0 {
			res.Detail = "another process holds the lock and has not finished a pass yet"
		}
		if paused, _ := details["paused"].(bool); paused && res.State == health.StateOK {
			res.State, res.Detail = health.StateDegraded, "detectors paused by a platform problem"
		}
		return res
	}
}

// storedLoop reads the state of a loop from intelligence_loop_state.
func (a *app) storedLoop(name string) func(context.Context) (loop.Stored, bool, error) {
	return func(ctx context.Context) (loop.Stored, bool, error) { return loop.ReadState(ctx, a.pool, name) }
}

// trustHealth reports the trust engine. A held-back mass quarantine waits
// for an operator, so it degrades the component until a run passes without.
// Like the loop itself, it reads the run of whichever process holds the lock.
func trustHealth(now func() time.Time, tr *trust.Engine, stored func(context.Context) (loop.Stored, bool, error)) health.Check {
	base := loopHealth(now, tr.Status, func() time.Duration { return tr.Config().Interval }, stored)
	return func(ctx context.Context) health.Status {
		st := base(ctx)
		details := tr.Status().Details
		if s, found, err := stored(ctx); err == nil && found {
			details = s.Details
		}
		if stop, _ := details["mass_quarantine_stop"].(bool); stop && st.State == health.StateOK {
			st.State = health.StateDegraded
			st.Detail = "automatic quarantines held back by the mass demotion stop, an operator should check the reference targets"
		}
		return st
	}
}

var (
	loopRunsDesc     = prometheus.NewDesc("netpulse_intelligence_loop_runs_total", "Passes run by this process.", []string{"loop"}, nil)
	loopErrorsDesc   = prometheus.NewDesc("netpulse_intelligence_loop_errors_total", "Passes that failed.", []string{"loop"}, nil)
	loopSkippedDesc  = prometheus.NewDesc("netpulse_intelligence_loop_skipped_locked_total", "Passes skipped because another process held the lock.", []string{"loop"}, nil)
	loopDurationDesc = prometheus.NewDesc("netpulse_intelligence_loop_last_duration_seconds", "Duration of the last pass.", []string{"loop"}, nil)
	loopItemsDesc    = prometheus.NewDesc("netpulse_intelligence_loop_items", "Items evaluated in the last pass.", []string{"loop"}, nil)
)

// loopCollector exports the state of the intelligence loops.
type loopCollector []func() loop.Status

func (c loopCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{loopRunsDesc, loopErrorsDesc, loopSkippedDesc, loopDurationDesc, loopItemsDesc} {
		ch <- d
	}
}

func (c loopCollector) Collect(ch chan<- prometheus.Metric) {
	for _, status := range c {
		s := status()
		ch <- prometheus.MustNewConstMetric(loopRunsDesc, prometheus.CounterValue, float64(s.Runs), s.Name)
		ch <- prometheus.MustNewConstMetric(loopErrorsDesc, prometheus.CounterValue, float64(s.Errors), s.Name)
		ch <- prometheus.MustNewConstMetric(loopSkippedDesc, prometheus.CounterValue, float64(s.SkippedLocked), s.Name)
		ch <- prometheus.MustNewConstMetric(loopDurationDesc, prometheus.GaugeValue, s.LastDuration.Seconds(), s.Name)
		ch <- prometheus.MustNewConstMetric(loopItemsDesc, prometheus.GaugeValue, float64(s.Items), s.Name)
	}
}

// localNodeEgress finds the public address of this host for the built-in
// node: the one the operator set, else from RIPEstat unless the operator
// switched RIPEstat off.
func (a *app) localNodeEgress() *localnode.Egress {
	cfg := localnode.EgressConfig{
		Fixed: a.cfg.AgentInternalPublicIP, URL: localnode.DefaultEgressURL, SourceApp: a.cfg.GeoIP.RIPEstatSourceApp,
		Now: a.clock.Now, Logger: a.logger.With("module", "localnode"),
	}
	if a.cfg.GeoIP.RIPEstatMode == geoip.RoutingOff {
		cfg.URL = ""
	}
	return localnode.NewEgress(cfg)
}

// ensureLocalNodeToken stores the enrollment token of the built-in node
// (NETPULSE_LOCAL_NODE_TOKEN). A failure is logged and does not stop the
// server: the node is an addition, the server works without it.
func (a *app) ensureLocalNodeToken(ctx context.Context) {
	if a.cfg.LocalNodeToken == "" {
		return
	}
	log := a.logger.With("module", "localnode")
	if a.cfg.AgentInternalListen == "" {
		log.Warn("NETPULSE_LOCAL_NODE_TOKEN is set, but NETPULSE_AGENT_INTERNAL_LISTEN is not: the token is accepted on the internal agent listener only")
	}
	state, id, err := localnode.EnsureToken(ctx, a.pool, a.cfg.LocalNodeToken, a.clock.Now())
	switch {
	case err != nil:
		log.Error("enrollment token of the built-in node not stored: the node cannot enroll", "error", err.Error())
	case state == localnode.TokenRevoked:
		log.Warn("the enrollment token of the built-in node is revoked: a node it enrolled keeps running, a new one cannot enroll. "+
			"To enroll one again, remove NETPULSE_LOCAL_NODE_TOKEN from .env and run install-server.sh", "token_id", id.String())
	default:
		log.Info("enrollment token of the built-in node ready", "token_id", id.String(), "state", string(state))
	}
}
