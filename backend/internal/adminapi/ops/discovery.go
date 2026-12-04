package ops

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagDiscovery = "Discovery"

// DiscoverySource is an external source of registry data (PeeringDB,
// RIPEstat, GeoIP databases) with its license and sync state.
type DiscoverySource struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Kind            string          `json:"kind"`
	URL             string          `json:"url"`
	License         string          `json:"license"`
	LicenseURL      string          `json:"license_url"`
	Attribution     string          `json:"attribution"`
	CommercialUse   string          `json:"commercial_use"`
	Enabled         bool            `json:"enabled"`
	SyncIntervalSec int             `json:"sync_interval_sec"`
	Config          contract.Object `json:"config"`
	Health          string          `json:"health"`
	LastSyncAt      *contract.Time  `json:"last_sync_at"`
	LastSuccessAt   *contract.Time  `json:"last_success_at"`
	LastError       string          `json:"last_error"`
	UpdatedAt       contract.Time   `json:"updated_at"`
	LastRun         *DiscoveryRun   `json:"last_run"`
}

// DiscoveryRun is one sync run of a source.
type DiscoveryRun struct {
	ID           string          `json:"id"`
	SourceID     string          `json:"source_id"`
	StartedAt    contract.Time   `json:"started_at"`
	FinishedAt   *contract.Time  `json:"finished_at"`
	Status       string          `json:"status"`
	ItemsSeen    int             `json:"items_seen"`
	ItemsCreated int             `json:"items_created"`
	ItemsUpdated int             `json:"items_updated"`
	Error        string          `json:"error"`
	Details      contract.Object `json:"details"`
}

// DiscoverySourceUpdate is the body of PATCH /discovery/sources/{id}.
type DiscoverySourceUpdate struct {
	// Enabled switches the source on or off. Whether a source may run here
	// is a licence decision (docs/data-sources.md), so it needs
	// settings.write.
	Enabled *bool `json:"enabled"`
}

// DiscoverySyncStarted is the answer of POST /discovery/sources/{id}/sync.
type DiscoverySyncStarted struct {
	SourceID string `json:"source_id"`
	RunID    string `json:"run_id"`
}

var sourceIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

var runStatuses = []string{"running", "success", "partial", "failed"}

var runSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"started_at":    {Expr: "r.started_at", Kind: httpx.KeyTime},
		"finished_at":   {Expr: "r.finished_at", Kind: httpx.KeyTime, Nullable: true},
		"source":        {Expr: "r.source_id", Kind: httpx.KeyText},
		"status":        {Expr: "r.status", Kind: httpx.KeyText},
		"items_seen":    {Expr: "r.items_seen", Kind: httpx.KeyInt},
		"items_created": {Expr: "r.items_created", Kind: httpx.KeyInt},
		"items_updated": {Expr: "r.items_updated", Kind: httpx.KeyInt},
	},
	Default: "-started_at", ID: "r.id", IDKind: httpx.KeyUUID,
}

func (a *API) mountDiscovery(rt *httpx.Router) {
	route(rt, "GET", "/discovery/sources", auth.PermTargetsRead, a.listSources, httpx.Doc{Summary: "External sources with license, health and their last sync run",
		Tag: tagDiscovery, Response: []DiscoverySource{}})
	route(rt, "PATCH", "/discovery/sources/{id}", auth.PermSettingsWrite, a.updateSource, httpx.Doc{Summary: "Switch an external source on or off",
		Tag: tagDiscovery, Body: DiscoverySourceUpdate{}, Response: DiscoverySource{}})
	route(rt, "POST", "/discovery/sources/{id}/sync", auth.PermDiscoverySync, a.syncSource, httpx.Doc{Summary: "Start a sync of an external source now",
		Tag: tagDiscovery, Response: DiscoverySyncStarted{}, Needs: "Discovery"})
	route(rt, "GET", "/discovery/runs", auth.PermTargetsRead, a.listRuns, httpx.Doc{Summary: "Sync runs of the external sources, newest first unless sorted", Tag: tagDiscovery,
		Query: []string{"source", "status", "sort", "limit", "cursor"}, Sort: runSorts.Values(), SortDefault: runSorts.Default, Response: []DiscoveryRun{}})
}

func (a *API) listSources(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	out, err := loadSources(r.Context(), pool, "")
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

// loadSources reads every source, or the one with the given ID, with its
// last run.
func loadSources(ctx context.Context, q auth.Querier, id string) ([]DiscoverySource, error) {
	rows, err := q.Query(ctx, `SELECT s.id, s.name, s.kind, s.url, s.license, s.license_url, s.attribution, s.commercial_use, s.enabled,
			s.sync_interval_sec, s.config, s.health, s.last_sync_at, s.last_success_at, s.last_error, s.updated_at,
			l.id, l.started_at, l.finished_at, l.status, l.items_seen, l.items_created, l.items_updated, l.error, l.details
		FROM external_sources s LEFT JOIN LATERAL (SELECT * FROM source_sync_runs x WHERE x.source_id = s.id ORDER BY x.started_at DESC, x.id DESC LIMIT 1) l ON true
		WHERE $1 = '' OR s.id = $1
		ORDER BY s.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscoverySource{}
	for rows.Next() {
		var s DiscoverySource
		var (
			runID                  *uuid.UUID
			started, finished      *contract.Time
			status, runError       *string
			seen, created, updated *int
			details                contract.Object
		)
		if err := rows.Scan(&s.ID, &s.Name, &s.Kind, &s.URL, &s.License, &s.LicenseURL, &s.Attribution, &s.CommercialUse, &s.Enabled,
			&s.SyncIntervalSec, &s.Config, &s.Health, &s.LastSyncAt, &s.LastSuccessAt, &s.LastError, &s.UpdatedAt,
			&runID, &started, &finished, &status, &seen, &created, &updated, &runError, &details); err != nil {
			return nil, err
		}
		if runID != nil && started != nil && status != nil {
			s.LastRun = &DiscoveryRun{ID: runID.String(), SourceID: s.ID, StartedAt: *started, FinishedAt: finished, Status: *status,
				ItemsSeen: *seen, ItemsCreated: *created, ItemsUpdated: *updated, Error: *runError, Details: details}
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// notImplemented is the last_error the discovery runner gives a source whose
// connector is a stub. Such a source cannot be switched on.
const notImplemented = "not implemented"

// updateSource is PATCH /discovery/sources/{id}. The discovery runner reads
// enabled on every pass, so the change takes effect without a restart. A
// request that changes nothing writes no audit row.
func (a *API) updateSource(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	if !sourceIDRe.MatchString(id) {
		return httpx.NotFound("Source")
	}
	var in DiscoverySourceUpdate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Enabled == nil {
		return httpx.Validation("Nothing to change.", httpx.Field("enabled", "is required"))
	}
	ctx := r.Context()
	var out DiscoverySource
	err = core.InTx(ctx, pool, func(tx pgx.Tx) error {
		var enabled bool
		var lastError string
		err := tx.QueryRow(ctx, `SELECT enabled, last_error FROM external_sources WHERE id = $1 FOR UPDATE`, id).Scan(&enabled, &lastError)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Source")
		}
		if err != nil {
			return err
		}
		if *in.Enabled && !enabled && lastError == notImplemented {
			return httpx.Conflict("This source has no connector yet and cannot be switched on.")
		}
		if *in.Enabled != enabled {
			// health follows the switch the way the runner keeps it (reconcileHealth).
			if _, err := tx.Exec(ctx, `UPDATE external_sources SET enabled = $2,
					health = CASE WHEN $2 THEN (CASE WHEN health = 'disabled' THEN 'unknown' ELSE health END) ELSE 'disabled' END,
					updated_at = now()
				WHERE id = $1`, id, *in.Enabled); err != nil {
				return err
			}
			if err := auth.AuditRequest(ctx, tx, r, "discovery.source_update", "external_source", id,
				map[string]any{"enabled": map[string]any{"from": enabled, "to": *in.Enabled}}); err != nil {
				return err
			}
		}
		list, err := loadSources(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(list) != 1 {
			return httpx.NotFound("Source")
		}
		out = list[0]
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) syncSource(w http.ResponseWriter, r *http.Request) error {
	if a.d.Discovery == nil {
		return core.NotWired("The discovery connectors", "Discovery")
	}
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	if !sourceIDRe.MatchString(id) {
		return httpx.NotFound("Source")
	}
	ctx := r.Context()
	var enabled bool
	err = pool.QueryRow(ctx, `SELECT enabled FROM external_sources WHERE id = $1`, id).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("Source")
	}
	if err != nil {
		return err
	}
	if !enabled {
		return httpx.Conflict("The source is disabled.")
	}
	runID, err := a.d.Discovery.SyncSource(ctx, id)
	if err != nil {
		return err
	}
	// The run is the connector's own transaction and has started: the audit
	// row cannot share one with it.
	if err := a.inTx(ctx, func(tx pgx.Tx) error {
		return auth.AuditRequest(ctx, tx, r, "discovery.sync", "external_source", id, map[string]any{"run_id": runID.String()})
	}); err != nil {
		return err
	}
	return httpx.OK(w, DiscoverySyncStarted{SourceID: id, RunID: runID.String()}, a.d.Meta())
}

func (a *API) listRuns(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	if v := q.Strings("source"); len(v) > 0 {
		c.add("r.source_id = ANY(?)", v)
	}
	if v := q.Enums("status", runStatuses...); len(v) > 0 {
		c.add("r.status = ANY(?)", v)
	}
	k := q.Keyset(runSorts)
	if err := q.Err(); err != nil {
		return err
	}
	out, _, next, err := keysetPage(r.Context(), pool, `SELECT r.id, r.source_id, r.started_at, r.finished_at, r.status, r.items_seen, r.items_created, r.items_updated, r.error, r.details`,
		` FROM source_sync_runs r`, c, k, cursor, limit, func(row pgx.Row, key any) (DiscoveryRun, uuid.UUID, error) {
			var run DiscoveryRun
			var id uuid.UUID
			if err := row.Scan(&id, &run.SourceID, &run.StartedAt, &run.FinishedAt, &run.Status, &run.ItemsSeen, &run.ItemsCreated, &run.ItemsUpdated,
				&run.Error, &run.Details, key); err != nil {
				return run, id, err
			}
			run.ID = id.String()
			return run, id, nil
		})
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
