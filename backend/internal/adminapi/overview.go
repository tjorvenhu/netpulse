package adminapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const (
	// Alerts of the overview.
	alertIncidentsMax   = 10
	schedulerStaleAfter = 30 * time.Minute
	ingestLagWarn       = 5 * time.Minute
	ingestLagCritical   = 30 * time.Minute
	offlineShareWarn    = 0.2
	healthCheckTimeout  = 3 * time.Second
	searchDefaultPerSet = 5
	searchMaxPerSet     = 20
)

var incidentSeverities = []string{"informational", "minor", "moderate", "major", "critical"}

// SearchResult is one hit of GET /search. Href is the path of the resource
// below the admin API prefix.
type SearchResult struct {
	Kind     string `json:"kind"` // node, target, incident, asn, user
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Href     string `json:"href"`
}

// SearchResponse is GET /search: the hits of every kind the caller may read,
// in the order node, target, incident, asn, user.
type SearchResponse struct {
	Query   string         `json:"query"`
	Results []SearchResult `json:"results"`
}

func (a *API) mountOverview(rt *httpx.Router) {
	route(rt, "GET", "/overview", auth.PermSystemRead, a.overview, httpx.Doc{Summary: "State of the platform and of the observed Internet at a glance",
		Tag: tagOverview, Response: contract.AdminOverview{}})
	route(rt, "GET", "/system/health", auth.PermSystemRead, a.systemHealth, httpx.Doc{Summary: "Health of the server components",
		Tag: tagOverview, Response: contract.SystemHealth{}})
	route(rt, "POST", "/system/instances/{instance}/retire", auth.PermSettingsWrite, a.retireInstance, httpx.Doc{
		Summary: "Retire a server process that stopped reporting: its reports are deleted and its platform problem ends",
		Tag:     tagOverview, Response: contract.ServerInstance{}, Needs: "Instances"})
	route(rt, "GET", "/search", auth.PermNodesRead, a.search, httpx.Doc{Summary: "Search nodes, targets, incidents, networks and users",
		Tag: tagOverview, Query: []string{"q", "limit"}, Response: SearchResponse{}})
}

// ---------------------------------------------------------------------------
// Overview
// ---------------------------------------------------------------------------

func (a *API) overview(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	ctx, now := r.Context(), a.d.Clock().UTC()
	out := contract.AdminOverview{Nodes: map[string]int{"total": 0, "platform": 0, "community": 0, "anchors": 0},
		AgentVersions: []contract.AgentVersionCount{}, Feeds: []contract.AdminFeed{}, Alerts: []contract.AdminAlert{}}
	out.Incidents.BySeverity = map[string]int{}
	for _, s := range nodeStatuses {
		out.Nodes[s] = 0
	}
	var alerts alertList

	// Nodes.
	rows, err := pool.Query(ctx, `SELECT status, ownership, role = 'anchor', count(*) FROM nodes GROUP BY 1, 2, 3`)
	if err != nil {
		return err
	}
	var (
		status, ownership string
		anchor            bool
		count             int
	)
	if _, err := pgx.ForEachRow(rows, []any{&status, &ownership, &anchor, &count}, func() error {
		out.Nodes[status] += count
		out.Nodes["total"] += count
		if ownership == "platform" || ownership == "community" {
			out.Nodes[ownership] += count
		}
		if anchor {
			out.Nodes["anchors"] += count
		}
		return nil
	}); err != nil {
		return err
	}
	rows, err = pool.Query(ctx, `SELECT agent_version, count(*) FROM nodes WHERE status NOT IN ('revoked', 'retired') AND agent_version <> ''
		GROUP BY 1 ORDER BY 2 DESC, 1 DESC LIMIT 20`)
	if err != nil {
		return err
	}
	var v contract.AgentVersionCount
	if _, err := pgx.ForEachRow(rows, []any{&v.Version, &v.Nodes}, func() error {
		out.AgentVersions = append(out.AgentVersions, v)
		return nil
	}); err != nil {
		return err
	}
	if n := out.Nodes["quarantined"]; n > 0 {
		alerts.add("warning", "platform", "nodes_quarantined", map[string]any{"count": n},
			plural(n, "node is", "nodes are")+" quarantined", "Their results are not used until an operator releases them.", "/nodes?status=quarantined")
	}
	if n := out.Nodes["pending"]; n > 0 {
		alerts.add("info", "platform", "nodes_pending", map[string]any{"count": n},
			plural(n, "node waits", "nodes wait")+" for approval", "", "/nodes?status=pending")
	}
	if active := out.Nodes["online"] + out.Nodes["degraded"] + out.Nodes["offline"]; active >= 5 && float64(out.Nodes["offline"]) > offlineShareWarn*float64(active) {
		share := 100 * out.Nodes["offline"] / active
		alerts.add("warning", "platform", "nodes_offline", map[string]any{"count": out.Nodes["offline"], "percent": share},
			plural(out.Nodes["offline"], "node is", "nodes are")+" offline", fmt.Sprintf("That is %d %% of the approved nodes.", share), "/nodes?status=offline")
	}

	// Scheduler.
	var lastRun *time.Time
	var runError string
	err = pool.QueryRow(ctx, `SELECT started_at, status, error FROM scheduler_runs ORDER BY started_at DESC LIMIT 1`).
		Scan(&lastRun, &out.Scheduler.LastRunStatus, &runError)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if lastRun != nil {
		t := contract.T(*lastRun)
		out.Scheduler.LastRunAt = &t
	}
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM measurement_assignments WHERE active),
			count(*) FILTER (WHERE not_after > $1), count(*) FILTER (WHERE not_after > $1 AND not_before <= $1)
		FROM measurement_jobs WHERE status = 'queued'`, now).
		Scan(&out.Scheduler.AssignmentsActive, &out.Scheduler.JobsQueued, &out.Scheduler.Backlog); err != nil {
		return err
	}
	switch {
	case out.Scheduler.LastRunStatus == "failed":
		alerts.add("critical", "platform", "scheduler_failed", map[string]any{"error": runError}, "The last scheduler run failed", runError, "/scheduler")
	case lastRun != nil && out.Scheduler.LastRunStatus != "running" && now.Sub(*lastRun) > schedulerStaleAfter:
		minutes := int(now.Sub(*lastRun).Minutes())
		alerts.add("warning", "platform", "scheduler_stale", map[string]any{"minutes": minutes},
			"The scheduler has not run for "+strconv.Itoa(minutes)+" minutes", "", "/scheduler")
	}
	var emergency bool
	if err := pool.QueryRow(ctx, `SELECT coalesce((SELECT value = 'true'::jsonb FROM system_settings WHERE key = 'scheduler.emergency_stop'), false)`).
		Scan(&emergency); err != nil {
		return err
	}
	if emergency {
		alerts.add("critical", "platform", "emergency_stop", nil, "The emergency stop is active",
			"Agents receive stopped plans until the scheduler is resumed.", "/scheduler")
	}
	var review int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM targets WHERE status = 'pending_review'`).Scan(&review); err != nil {
		return err
	}
	if review > 0 {
		alerts.add("info", "platform", "targets_pending_review", map[string]any{"count": review},
			plural(review, "target waits", "targets wait")+" for review", "Nothing is measured before the review.", "/targets/pending")
	}

	// Incidents: the open ones, the most severe first.
	rows, err = pool.Query(ctx, `SELECT id::text, public_id, title, status, severity FROM incidents WHERE status NOT IN ('resolved', 'false_positive')
		ORDER BY array_position($1::text[], severity) DESC, started_at DESC LIMIT 500`, incidentSeverities)
	if err != nil {
		return err
	}
	var id, publicID, title, severity string
	if _, err := pgx.ForEachRow(rows, []any{&id, &publicID, &title, &status, &severity}, func() error {
		out.Incidents.Open++
		out.Incidents.BySeverity[severity]++
		if out.Incidents.Open <= alertIncidentsMax {
			level := "info"
			switch severity {
			case "critical", "major":
				level = "critical"
			case "moderate":
				level = "warning"
			}
			alerts.add(level, "internet", "incident", map[string]any{"public_id": publicID, "status": status, "severity": severity},
				title, publicID+", "+status+", severity "+severity, "/incidents/"+id)
		}
		return nil
	}); err != nil {
		return err
	}

	// Feeds.
	rows, err = pool.Query(ctx, `SELECT id, name, health, last_success_at FROM external_sources ORDER BY name, id LIMIT 100`)
	if err != nil {
		return err
	}
	var feed contract.AdminFeed
	var lastSuccess *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&feed.ID, &feed.Name, &feed.Health, &lastSuccess}, func() error {
		feed.LastSuccessAt = nil
		if lastSuccess != nil {
			t := contract.T(*lastSuccess)
			feed.LastSuccessAt = &t
		}
		out.Feeds = append(out.Feeds, feed)
		switch feed.Health {
		case "failing":
			alerts.add("warning", "platform", "feed_failing", map[string]any{"name": feed.Name}, "The feed "+feed.Name+" is failing", "", "/sources")
		case "degraded":
			alerts.add("info", "platform", "feed_degraded", map[string]any{"name": feed.Name}, "The feed "+feed.Name+" is degraded", "", "/sources")
		}
		return nil
	}); err != nil {
		return err
	}

	// Storage and pipeline. rejected_1h and duplicates_1h stay null: no
	// table records what the ingest refused or dropped as a duplicate.
	var pgBytes int64
	if err := pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&pgBytes); err != nil {
		return err
	}
	out.Storage.PostgresBytes = &pgBytes
	if a.d.Queues != nil {
		queues, err := a.d.Queues.Queues(ctx)
		if err != nil {
			a.d.Logger.Warn("overview: queues unavailable", "error", err)
		} else {
			var depth int64
			for _, q := range queues {
				depth += q.Depth
			}
			out.Pipeline.QueueDepth = &depth
		}
	}
	if err := a.overviewClickHouse(ctx, now, &out); err != nil {
		a.d.Logger.Warn("overview: ClickHouse unavailable", "error", err)
		alerts.add("critical", "platform", "clickhouse_down", nil, "ClickHouse does not answer", "Measurement numbers are missing from this page.", "")
	} else if lag := out.Pipeline.IngestLagSec; lag != nil && out.Nodes["online"] > 0 {
		switch d := time.Duration(*lag) * time.Second; {
		case d > ingestLagCritical:
			alerts.add("critical", "platform", "results_missing", map[string]any{"minutes": int(d.Minutes())},
				"No results for "+strconv.Itoa(int(d.Minutes()))+" minutes", "Nodes are online, but the newest stored result is that old.", "/pipeline")
		case d > ingestLagWarn:
			alerts.add("warning", "platform", "results_late", map[string]any{"minutes": int(d.Minutes())},
				"Results arrive "+strconv.Itoa(int(d.Minutes()))+" minutes late", "", "/pipeline")
		}
	}

	// Coverage.
	if a.d.Coverage != nil {
		report, err := a.coverageFacts(ctx, pool)
		if err == nil {
			err = a.d.Coverage.Score(ctx, &report)
		}
		if err != nil {
			a.d.Logger.Warn("overview: coverage score unavailable", "error", err)
		} else {
			out.Coverage = contract.AdminCoverageSummary{Score: chq.Round(&report.Score, 4), Countries: report.Totals.Countries, ASNs: report.Totals.ASNs}
		}
	}
	if out.Coverage.Score == nil {
		totals, err := coverageTotals(ctx, pool)
		if err != nil {
			return err
		}
		out.Coverage.Countries, out.Coverage.ASNs = totals.Countries, totals.ASNs
	}

	if a.d.Health != nil {
		components, err := a.d.Health.Components(ctx)
		if err != nil {
			a.d.Logger.Warn("overview: component health unavailable", "error", err)
		}
		for _, c := range components {
			switch c.State {
			case contract.StateOutage:
				alerts.add("critical", "platform", "component_down", map[string]any{"name": c.Name, "detail": c.Detail}, c.Name+" is down", c.Detail, "")
			case contract.StateDegraded:
				alerts.add("warning", "platform", "component_degraded", map[string]any{"name": c.Name, "detail": c.Detail}, c.Name+" is degraded", c.Detail, "")
			}
		}
	}
	if a.d.Instances != nil {
		list, err := a.d.Instances.Instances(ctx)
		if err != nil {
			a.d.Logger.Warn("overview: server processes unavailable", "error", err)
		}
		for _, in := range list {
			if in.State != "silent" || in.SilentSince == nil {
				continue
			}
			since := in.SilentSince.UTC().Format(time.RFC3339)
			alerts.add("warning", "platform", "instance_silent", map[string]any{"instance": in.Instance, "since": since},
				"Server process "+in.Instance+" stopped reporting", "Announced at "+since+". Retire it on the health page if it was removed on purpose.", "/health")
		}
	}
	a.updateAlerts(r, now, &alerts)
	out.Alerts = alerts.sorted()
	return httpx.OK(w, out, a.d.Meta())
}

// overviewClickHouse fills the numbers that come from ClickHouse. Without a
// connection they stay null.
func (a *API) overviewClickHouse(ctx context.Context, now time.Time, out *contract.AdminOverview) error {
	if !a.ch.Ready() {
		return nil
	}
	// Whole minutes: the running minute is still filling.
	minute := now.Truncate(time.Minute)
	last, err := a.ch.Global(ctx, minute.Add(-5*time.Minute), minute)
	if err != nil {
		return err
	}
	out.Measurements.PerSec = chq.Round(contract.F(float64(last.Total)/300), 3)
	today, err := a.ch.Global(ctx, now.Truncate(24*time.Hour), minute.Add(time.Minute))
	if err != nil {
		return err
	}
	out.Measurements.Today = contract.I(int64(today.Total))
	hour, err := a.ch.Global(ctx, minute.Add(-time.Hour), minute.Add(time.Minute))
	if err != nil {
		return err
	}
	if hour.Total > 0 {
		out.Measurements.FailedShare1h = chq.Round(contract.F(1-float64(hour.OK)/float64(hour.Total)), 4)
	}
	fresh, err := a.ch.Freshness(ctx, now)
	if err != nil {
		return err
	}
	out.Pipeline.IngestLagSec = fresh.LagSec

	var bytesDay, buckets uint64
	if err := a.ch.Scan(ctx, `SELECT sumMerge(bytes), count() FROM agg_node_1h WHERE bucket >= toDateTime(@t_from, 'UTC')`,
		[]any{chq.Named("t_from", now.Add(-24*time.Hour).Truncate(time.Hour).Unix())}, &bytesDay, &buckets); err != nil {
		return err
	}
	if buckets > 0 {
		out.Traffic.EstimatedBytesDay = contract.I(int64(bytesDay))
	}
	var disk, rowCount, raw, compressed uint64
	if err := a.ch.Scan(ctx, `SELECT sum(bytes_on_disk), sum(rows), sum(data_uncompressed_bytes), sum(data_compressed_bytes)
		FROM system.parts WHERE active AND database = currentDatabase()`, nil, &disk, &rowCount, &raw, &compressed); err != nil {
		return err
	}
	out.Storage.ClickHouseBytes, out.Storage.ClickHouseRows = contract.I(int64(disk)), contract.I(int64(rowCount))
	if compressed > 0 {
		out.Storage.CompressionRatio = chq.Round(contract.F(float64(raw)/float64(compressed)), 2)
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// alertList keeps alerts in the order an operator reads them: the highest
// level first, within a level the platform before the Internet, because "is
// it us?" is the first question.
type alertList []contract.AdminAlert

func (l *alertList) add(level, scope, code string, params map[string]any, title, detail, href string) {
	if params == nil {
		params = map[string]any{}
	}
	*l = append(*l, contract.AdminAlert{Level: level, Scope: scope, Code: code, Params: params, Title: title, Detail: detail, Href: contract.SNE(href)})
}

func (l alertList) sorted() []contract.AdminAlert {
	rank := func(a contract.AdminAlert) int {
		r := map[string]int{"critical": 0, "warning": 2, "info": 4}[a.Level]
		if a.Scope != "platform" {
			r++
		}
		return r
	}
	out := append([]contract.AdminAlert{}, l...)
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

// ---------------------------------------------------------------------------
// Health
// ---------------------------------------------------------------------------

func (a *API) systemHealth(w http.ResponseWriter, r *http.Request) error {
	now := a.d.Clock()
	checked := contract.T(now)
	out := contract.SystemHealth{Version: a.d.Options.Version, Commit: a.d.Options.Commit, StartedAt: contract.T(a.d.Options.StartedAt)}
	api := contract.HealthComponent{ID: "api", Name: "Admin API", State: contract.StateOperational, Detail: "", Metrics: map[string]any{}, CheckedAt: checked}
	if !a.d.Options.StartedAt.IsZero() {
		api.Metrics["uptime_sec"] = int64(now.Sub(a.d.Options.StartedAt).Seconds())
	}
	out.Components = []contract.HealthComponent{api, a.checkPostgres(r.Context(), checked), a.checkClickHouse(r.Context(), checked)}
	if a.d.Health != nil {
		own := map[string]bool{"api": true, "postgres": true, "clickhouse": true}
		others, err := a.d.Health.Components(r.Context())
		if err != nil {
			a.d.Logger.Warn("system health: components unavailable", "error", err)
			out.Components = append(out.Components, contract.HealthComponent{ID: "server", Name: "Server components", State: contract.StateUnknown,
				Detail: "The server did not report the state of its components.", Metrics: map[string]any{}, CheckedAt: checked})
		}
		for _, c := range others {
			if own[c.ID] {
				continue
			}
			if c.Metrics == nil {
				c.Metrics = map[string]any{}
			}
			out.Components = append(out.Components, c)
		}
	}
	out.Instances = []contract.ServerInstance{}
	if a.d.Instances != nil {
		list, err := a.d.Instances.Instances(r.Context())
		if err != nil {
			a.d.Logger.Warn("system health: server processes unavailable", "error", err)
		}
		if list != nil {
			out.Instances = list
		}
	}
	// The worst component gives the state. One whose state is not known
	// weighs more than a healthy one and less than a degraded one. A server
	// process that stopped reporting degrades the platform: a role may be
	// missing.
	rank := map[string]int{contract.StateOperational: 0, contract.StateUnknown: 1, contract.StateInsufficient: 1, contract.StateDegraded: 2, contract.StateOutage: 3}
	out.State = contract.StateOperational
	for _, c := range out.Components {
		if rank[c.State] > rank[out.State] {
			out.State = c.State
		}
	}
	for _, in := range out.Instances {
		if in.State == "silent" && rank[contract.StateDegraded] > rank[out.State] {
			out.State = contract.StateDegraded
		}
	}
	return httpx.OK(w, out, a.d.Meta())
}

// retireInstance is POST /system/instances/{instance}/retire.
func (a *API) retireInstance(w http.ResponseWriter, r *http.Request) error {
	if a.d.Instances == nil {
		return core.NotWired("The health board", "Instances")
	}
	name := strings.TrimSpace(r.PathValue("instance"))
	if name == "" || len(name) > 300 {
		return httpx.NotFound("Server process")
	}
	out, err := a.d.Instances.Retire(r.Context(), name, func(ctx context.Context, tx pgx.Tx, details map[string]any) error {
		return auth.AuditRequest(ctx, tx, r, "system.instance_retire", "server_instance", name, details)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) checkPostgres(ctx context.Context, checked contract.Time) contract.HealthComponent {
	c := contract.HealthComponent{ID: "postgres", Name: "PostgreSQL", State: contract.StateUnknown, Detail: "Not connected.", Metrics: map[string]any{}, CheckedAt: checked}
	if a.d.Pool == nil {
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, healthCheckTimeout)
	defer cancel()
	start := time.Now()
	var one int
	if err := a.d.Pool.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		a.d.Logger.Warn("system health: PostgreSQL check failed", "error", err)
		c.State, c.Detail = contract.StateOutage, "The check query failed."
		return c
	}
	stat := a.d.Pool.Stat()
	c.State, c.Detail = contract.StateOperational, ""
	c.Metrics["latency_ms"] = round3(float64(time.Since(start).Microseconds()) / 1000)
	c.Metrics["connections"], c.Metrics["connections_in_use"], c.Metrics["connections_max"] = int64(stat.TotalConns()), int64(stat.AcquiredConns()), int64(stat.MaxConns())
	if stat.MaxConns() > 0 && stat.AcquiredConns() >= stat.MaxConns() {
		c.State, c.Detail = contract.StateDegraded, "Every connection of the pool is in use."
	}
	return c
}

func (a *API) checkClickHouse(ctx context.Context, checked contract.Time) contract.HealthComponent {
	c := contract.HealthComponent{ID: "clickhouse", Name: "ClickHouse", State: contract.StateUnknown, Detail: "Not connected.", Metrics: map[string]any{}, CheckedAt: checked}
	if !a.ch.Ready() {
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, healthCheckTimeout)
	defer cancel()
	start := time.Now()
	var one uint8
	if err := a.ch.Scan(ctx, `SELECT 1`, nil, &one); err != nil {
		a.d.Logger.Warn("system health: ClickHouse check failed", "error", err)
		c.State, c.Detail = contract.StateOutage, "The check query failed."
		return c
	}
	c.State, c.Detail = contract.StateOperational, ""
	c.Metrics["latency_ms"] = round3(float64(time.Since(start).Microseconds()) / 1000)
	return c
}

// ---------------------------------------------------------------------------
// Search
// ---------------------------------------------------------------------------

func (a *API) search(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	term, limit := q.String("q"), q.Int("limit", searchDefaultPerSet, 1, searchMaxPerSet)
	if n := len([]rune(term)); n < 2 || n > 100 {
		q.Fail("q", "must have 2 to 100 characters")
	}
	if err := q.Err(); err != nil {
		return err
	}
	role := auth.MustIdentity(r).Role
	out := SearchResponse{Query: term, Results: []SearchResult{}}
	sets := []struct {
		permission string
		run        func(context.Context, *pgxpool.Pool, string, int) ([]SearchResult, error)
	}{
		{auth.PermNodesRead, searchNodes}, {auth.PermTargetsRead, searchTargets}, {auth.PermIncidentsRead, searchIncidents},
		{auth.PermNodesRead, searchNetworks}, {auth.PermUsersRead, searchUsers},
	}
	for _, s := range sets {
		if !role.Can(s.permission) {
			continue
		}
		hits, err := s.run(r.Context(), pool, term, limit)
		if err != nil {
			return err
		}
		out.Results = append(out.Results, hits...)
	}
	return httpx.OK(w, out, a.d.Meta())
}

func collectHits(rows pgx.Rows, err error, kind, hrefPrefix string) ([]SearchResult, error) {
	if err != nil {
		return nil, err
	}
	var out []SearchResult
	h := SearchResult{Kind: kind}
	_, err = pgx.ForEachRow(rows, []any{&h.ID, &h.Title, &h.Subtitle}, func() error {
		h.Href = hrefPrefix + h.ID
		out = append(out, h)
		return nil
	})
	return out, err
}

func searchNodes(ctx context.Context, pool *pgxpool.Pool, term string, limit int) ([]SearchResult, error) {
	c := &conds{}
	cond := `(n.name || ' ' || n.display_name || ' ' || n.as_name || ' ' || n.city) ILIKE ? ESCAPE '\' OR n.public_id = ?`
	args := []any{like(term), term}
	if id, err := uuid.Parse(term); err == nil {
		cond += " OR n.id = ?"
		args = append(args, id)
	}
	if ip, err := netip.ParseAddr(term); err == nil {
		cond += " OR n.ipv4 = ? OR n.ipv6 = ?"
		args = append(args, ip, ip)
	}
	c.add("("+cond+")", args...)
	rows, err := pool.Query(ctx, `SELECT n.id::text, n.name, concat_ws(', ', n.status, NULLIF(n.display_name, ''), NULLIF(n.city, ''), n.country::text, NULLIF(n.as_name, ''))
		FROM nodes n`+c.where()+` ORDER BY n.name LIMIT `+c.arg(limit), c.args...)
	return collectHits(rows, err, "node", "/nodes/")
}

func searchTargets(ctx context.Context, pool *pgxpool.Pool, term string, limit int) ([]SearchResult, error) {
	rows, err := pool.Query(ctx, `SELECT t.id::text, t.name, concat_ws(', ', t.category, t.host, t.status) FROM targets t
		WHERE t.merged_into IS NULL AND (t.name ILIKE $1 ESCAPE '\' OR t.slug::text ILIKE $1 ESCAPE '\' OR t.host ILIKE $1 ESCAPE '\')
		ORDER BY t.name, t.id LIMIT $2`, like(term), limit)
	return collectHits(rows, err, "target", "/targets/")
}

func searchIncidents(ctx context.Context, pool *pgxpool.Pool, term string, limit int) ([]SearchResult, error) {
	rows, err := pool.Query(ctx, `SELECT i.id::text, i.title, concat_ws(', ', i.public_id, i.status, 'severity ' || i.severity, i.visibility) FROM incidents i
		WHERE i.title ILIKE $1 ESCAPE '\' OR i.public_id = upper($2) ORDER BY i.started_at DESC, i.id LIMIT $3`, like(term), term, limit)
	return collectHits(rows, err, "incident", "/incidents/")
}

// searchNetworks finds autonomous systems by number ("3320", "AS3320") or by
// name. The hit leads to the nodes in that network.
func searchNetworks(ctx context.Context, pool *pgxpool.Pool, term string, limit int) ([]SearchResult, error) {
	number := strings.TrimPrefix(strings.ToUpper(term), "AS")
	var rows pgx.Rows
	var err error
	if asn, perr := strconv.ParseInt(number, 10, 64); perr == nil && asn > 0 {
		rows, err = pool.Query(ctx, `SELECT s.asn::text, 'AS' || s.asn || ' ' || s.name, concat_ws(', ', NULLIF(s.org_name, ''), s.country::text, s.network_type)
			FROM autonomous_systems s WHERE s.asn = $1`, asn)
	} else {
		rows, err = pool.Query(ctx, `SELECT s.asn::text, 'AS' || s.asn || ' ' || s.name, concat_ws(', ', NULLIF(s.org_name, ''), s.country::text, s.network_type)
			FROM autonomous_systems s WHERE s.name ILIKE $1 ESCAPE '\' OR s.org_name ILIKE $1 ESCAPE '\' ORDER BY s.asn LIMIT $2`, like(term), limit)
	}
	return collectHits(rows, err, "asn", "/nodes?asn=")
}

func searchUsers(ctx context.Context, pool *pgxpool.Pool, term string, limit int) ([]SearchResult, error) {
	rows, err := pool.Query(ctx, `SELECT u.id::text, u.email::text, concat_ws(', ', NULLIF(u.display_name, ''), u.role, u.status) FROM users u
		WHERE u.email::text ILIKE $1 ESCAPE '\' OR u.display_name ILIKE $1 ESCAPE '\' ORDER BY u.email LIMIT $2`, like(term), limit)
	return collectHits(rows, err, "user", "/users/")
}
