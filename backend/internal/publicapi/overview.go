package publicapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

func (a *API) siteMeta(ctx context.Context, _ *http.Request) (httpx.Result, error) {
	if err := a.needPool(); err != nil {
		return httpx.Result{}, err
	}
	o := a.d.Options
	sm := contract.SiteMeta{
		Brand:    contract.SiteBrand{Name: a.brand(), Tagline: o.Tagline},
		URLs:     contract.SiteURLs{Public: o.PublicURL, Admin: o.AdminURL, API: o.APIURL, Agent: o.AgentURL, Repository: o.RepositoryURL, Docs: o.DocsURL},
		Agent:    contract.SiteAgent{Image: o.AgentImage},
		Features: contract.SiteFeatures{PublicRegistration: o.PublicRegistration, Accounts: o.Accounts, DemoMode: o.DemoMode},
	}
	if o.AgentURL != "" {
		sm.Agent.InstallScriptURL = strings.TrimRight(o.AgentURL, "/") + "/install.sh"
		sm.Agent.InstallPowerShellURL = strings.TrimRight(o.AgentURL, "/") + "/install.ps1"
	}
	var version string
	err := a.d.Pool.QueryRow(ctx, `SELECT version FROM agent_releases WHERE status = 'available' AND channel = 'stable'
		ORDER BY released_at DESC, version DESC LIMIT 1`).Scan(&version)
	switch {
	case err == nil:
		sm.Agent.LatestVersion = &version
	case !errors.Is(err, pgx.ErrNoRows):
		return httpx.Result{}, fmt.Errorf("publicapi: latest release: %w", err)
	}
	rows, err := a.d.Pool.Query(ctx, `SELECT channel FROM agent_releases WHERE status = 'available' GROUP BY channel
		ORDER BY array_position(ARRAY['stable','beta','canary'], channel)`)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: release channels: %w", err)
	}
	if sm.Agent.Channels, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: release channels: %w", err)
	}
	rows, err = a.d.Pool.Query(ctx, `SELECT id, CASE WHEN attribution <> '' THEN attribution ELSE name END, license, url
		FROM external_sources WHERE enabled ORDER BY name, id`)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: attributions: %w", err)
	}
	sm.Attributions, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.SourceRef, error) {
		var s contract.SourceRef
		return s, row.Scan(&s.ID, &s.Name, &s.License, &s.URL)
	})
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: attributions: %w", err)
	}
	m := a.meta(a.now())
	m.Sources = sm.Attributions
	return httpx.Result{Data: sm, Meta: m}, nil
}

// Mass-offline thresholds: the share of the nodes that were online and went
// offline within massOfflineWindow. That many nodes do not fail on their own
// at the same time: the cause is on the platform side (controller, ingest,
// a bad release) until shown otherwise.
const (
	massOfflineMinNodes = 5
	massOfflineDegraded = 0.25
	massOfflineOutage   = 0.5
)

// platformState derives the state of the platform itself from data: the age
// of the newest ingested measurement and the share of nodes that just went
// offline.
func platformState(now time.Time, newest *time.Time, t nodeTotals) contract.OverviewPlatform {
	p := contract.OverviewPlatform{State: contract.StateOperational}
	fresh := chq.FreshnessOf(now, newest)
	switch fresh.State {
	case contract.FreshNoData:
		p.State, p.Message = contract.StateUnknown, contract.S("No measurements have been received in the last 48 hours.")
	case contract.FreshStale:
		p.State = contract.StateOutage
		p.Message = contract.S(fmt.Sprintf("No measurements have been received for %d minutes. Current data is missing.", *fresh.LagSec/60))
	case contract.FreshDelayed:
		p.State = contract.StateDegraded
		p.Message = contract.S(fmt.Sprintf("Measurements arrive with a delay of %d minutes.", *fresh.LagSec/60))
	}
	if base := t.Online + t.WentOffline; base >= massOfflineMinNodes && t.WentOffline > 0 {
		share := float64(t.WentOffline) / float64(base)
		msg := fmt.Sprintf("%d of %d nodes went offline within %d minutes. This points to a problem of the platform, not of the Internet.",
			t.WentOffline, base, int(massOfflineWindow.Minutes()))
		switch {
		case share >= massOfflineOutage:
			p.State, p.Message = contract.StateOutage, &msg
		case share >= massOfflineDegraded && p.State != contract.StateOutage:
			p.State, p.Message = contract.StateDegraded, &msg
		}
	}
	return p
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// observedState derives the state of the observed Internet from the open
// public incidents and from how much reported. It never concludes anything
// while the platform itself is not operational: missing data is then a
// platform problem, not an outage. Incidents about the measurement
// infrastructure describe the platform and are not counted.
func observedState(platform contract.OverviewPlatform, open []contract.IncidentSummary, reporting chq.Row) contract.OverviewObserved {
	var o contract.OverviewObserved
	worst := -1
	outage := false
	for _, i := range open {
		if i.Category == "measurement_infrastructure" {
			continue
		}
		o.ActiveIncidents++
		if rank := severityRank(i.Severity); rank > worst {
			worst = rank
		}
		if i.Severity == "critical" || (i.Severity == "major" && i.Impact == "outage") {
			outage = true
		}
	}
	if worst >= 0 {
		o.HighestSeverity = contract.S(severities[worst])
	}
	cov := reporting.Coverage()
	o.Reporting = contract.ObservedReporting{Nodes: cov.NodesReporting, Networks: cov.ASNs, Countries: cov.Countries, WindowMin: int(nowWindow.Minutes())}
	based := fmt.Sprintf("%s in %s and %s reported in the last %d minutes.", plural(cov.NodesReporting, "node", "nodes"),
		plural(cov.ASNs, "network", "networks"), plural(cov.Countries, "country", "countries"), int(nowWindow.Minutes()))
	switch {
	case platform.State != contract.StateOperational:
		o.State, o.BasisCode = contract.StateUnknown, contract.BasisPlatformNotOperational
		o.Basis = "The platform is not fully operational, so no statement about the Internet is made."
	case reporting.Total == 0:
		o.State, o.BasisCode = contract.StateUnknown, contract.BasisNoMeasurements
		o.Basis = fmt.Sprintf("No measurements were made in the last %d minutes.", int(nowWindow.Minutes()))
	case cov.Level == contract.CoverageInsufficient:
		o.State, o.BasisCode = contract.StateInsufficient, contract.BasisInsufficientCoverage
		o.Basis = based + " That is too little for a statement about the Internet."
	case o.ActiveIncidents == 0:
		o.State, o.BasisCode = contract.StateOperational, contract.BasisNoIncidents
		o.Basis = "No open incidents. " + based
	default:
		o.State, o.BasisCode = contract.StateDegraded, contract.BasisOpenIncidents
		if outage {
			o.State = contract.StateOutage
		}
		o.Basis = fmt.Sprintf("%s, highest severity %s. %s", plural(o.ActiveIncidents, "open incident", "open incidents"), *o.HighestSeverity, based)
	}
	return o
}

// Status is GET /status: the two state blocks of Overview.
type Status struct {
	Platform contract.OverviewPlatform `json:"platform"`
	Observed contract.OverviewObserved `json:"observed"`
}

type statusPicture struct {
	Status    Status
	Reporting chq.Row
	Open      []contract.IncidentSummary
	View      *nodeView
}

func (a *API) statusPicture(ctx context.Context, now time.Time) (*statusPicture, error) {
	if err := a.needBoth(); err != nil {
		return nil, err
	}
	view, err := a.nodeView(ctx)
	if err != nil {
		return nil, err
	}
	newest, err := a.ch.Newest(ctx, now)
	if err != nil {
		return nil, err
	}
	res, from, to := window(now, nowWindow)
	reporting, err := a.ch.One(ctx, res, from, to, chq.Filter{}, false)
	if err != nil {
		return nil, err
	}
	open, err := a.openIncidents(ctx)
	if err != nil {
		return nil, err
	}
	p := &statusPicture{Reporting: reporting, Open: open, View: view}
	p.Status.Platform = platformState(now, newest, view.Totals)
	p.Status.Observed = observedState(p.Status.Platform, open, reporting)
	return p, nil
}

func (a *API) status(ctx context.Context, _ *http.Request) (httpx.Result, error) {
	now := a.now()
	p, err := a.statusPicture(ctx, now)
	if err != nil {
		return httpx.Result{}, err
	}
	m, err := a.aggMeta(ctx, now, p.Reporting.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	return httpx.Result{Data: p.Status, Meta: m}, nil
}

func change(now, before float64) *float64 {
	if before <= 0 {
		return nil
	}
	return r4(contract.F(now/before - 1))
}

// stats computes Overview.stats. Counts come from the fleet, volumes from
// the global throughput rollup. A volume of zero is reported as null: nothing
// arrived, so nothing is known.
func (a *API) stats(ctx context.Context, now time.Time, view *nodeView) (contract.OverviewStats, error) {
	t := view.Totals
	s := contract.OverviewStats{NodesOnline: t.Online, NodesTotal: t.Total, CountriesCovered: t.Countries, NetworksObserved: t.ASNs,
		IPv6NodeShare: ratio(t.IPv6Online, t.Online)}
	if err := a.d.Pool.QueryRow(ctx, `SELECT count(*) FROM targets t WHERE `+targetPublic).Scan(&s.TargetsMonitored); err != nil {
		return s, fmt.Errorf("publicapi: count targets: %w", err)
	}
	const rateWindow = 5 * time.Minute
	last, err := a.ch.Global(ctx, now.Add(-rateWindow), now)
	if err != nil {
		return s, err
	}
	if last.Total > 0 {
		s.MeasurementsPerSec = r2(contract.F(float64(last.Total) / rateWindow.Seconds()))
	}
	today, err := a.ch.Global(ctx, now.Truncate(day), now)
	if err != nil {
		return s, err
	}
	if today.Total > 0 {
		s.MeasurementsToday = contract.I(int64(today.Total))
	}
	hour, err := a.ch.Global(ctx, now.Add(-time.Hour), now)
	if err != nil {
		return s, err
	}
	if hour.Total > 0 {
		s.ObservedAvailability = r4(contract.F(float64(hour.OK) / float64(hour.Total)))
	}
	// The change compares whole hours: five minutes against five minutes a
	// day earlier would mostly show the jitter of the schedule.
	before, err := a.ch.Global(ctx, now.Add(-day-time.Hour), now.Add(-day))
	if err != nil {
		return s, err
	}
	if last.Total > 0 && hour.Total > 0 && before.Total > 0 {
		s.Change24h.MeasurementsPerSec = change(float64(hour.Total), float64(before.Total))
	}
	snap, err := a.fleetSnapshot(ctx, now.Add(-day), time.Hour)
	if err != nil {
		return s, err
	}
	if snap != nil && t.Online > 0 {
		s.Change24h.NodesOnline = change(float64(t.Online), float64(snap.Online))
	}
	return s, nil
}

func (a *API) overview(ctx context.Context, _ *http.Request) (httpx.Result, error) {
	now := a.now()
	p, err := a.statusPicture(ctx, now)
	if err != nil {
		return httpx.Result{}, err
	}
	o := contract.Overview{Platform: p.Status.Platform, Observed: p.Status.Observed, Incidents: p.Open}
	if len(o.Incidents) > 10 {
		o.Incidents = o.Incidents[:10]
	}
	if o.Stats, err = a.stats(ctx, now, p.View); err != nil {
		return httpx.Result{}, err
	}
	if o.RoutingEvents, _, err = a.routingEvents(ctx, routingQuery{From: now.Add(-7 * day), To: now, Limit: 10}); err != nil {
		return httpx.Result{}, err
	}
	m, err := a.aggMeta(ctx, now, p.Reporting.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	return httpx.Result{Data: o, Meta: m}, nil
}
