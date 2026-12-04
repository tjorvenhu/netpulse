package ops

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"time"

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

// DiscoverySyncStarted is the answer of POST /discovery/sources/{id}/sync.
type DiscoverySyncStarted struct {
	SourceID string `json:"source_id"`
	RunID    string `json:"run_id"`
}

// sourceSyncer is what the sync route needs from Deps.Discovery.
//
// core.DiscoverySyncer.Sync takes a uuid.UUID, but the key of
// external_sources is text ("peeringdb"), so a source cannot be named through
// it. Until the interface in core is corrected, the route asks the wired
// value for this method and answers 503 when it is missing.
type sourceSyncer interface {
	SyncSource(ctx context.Context, sourceID string) (uuid.UUID, error)
}

var sourceIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

var runStatuses = []string{"running", "success", "partial", "failed"}

func (a *API) mountDiscovery(rt *httpx.Router) {
	route(rt, "GET", "/discovery/sources", auth.PermTargetsRead, a.listSources, httpx.Doc{Summary: "External sources with license, health and their last sync run",
		Tag: tagDiscovery, Response: []DiscoverySource{}})
	route(rt, "POST", "/discovery/sources/{id}/sync", auth.PermDiscoverySync, a.syncSource, httpx.Doc{Summary: "Start a sync of an external source now",
		Tag: tagDiscovery, Response: DiscoverySyncStarted{}, Needs: "Discovery"})
	route(rt, "GET", "/discovery/runs", auth.PermTargetsRead, a.listRuns, httpx.Doc{Summary: "Sync runs of the external sources, newest first", Tag: tagDiscovery,
		Query: []string{"source", "status", "limit", "cursor"}, Response: []DiscoveryRun{}})
}

func (a *API) listSources(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	rows, err := pool.Query(r.Context(), `SELECT s.id, s.name, s.kind, s.url, s.license, s.license_url, s.attribution, s.commercial_use, s.enabled,
			s.sync_interval_sec, s.config, s.health, s.last_sync_at, s.last_success_at, s.last_error, s.updated_at,
			l.id, l.started_at, l.finished_at, l.status, l.items_seen, l.items_created, l.items_updated, l.error, l.details
		FROM external_sources s LEFT JOIN LATERAL (SELECT * FROM source_sync_runs x WHERE x.source_id = s.id ORDER BY x.started_at DESC, x.id DESC LIMIT 1) l ON true
		ORDER BY s.id`)
	if err != nil {
		return err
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
			return err
		}
		if runID != nil && started != nil && status != nil {
			s.LastRun = &DiscoveryRun{ID: runID.String(), SourceID: s.ID, StartedAt: *started, FinishedAt: finished, Status: *status,
				ItemsSeen: *seen, ItemsCreated: *created, ItemsUpdated: *updated, Error: *runError, Details: details}
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) syncSource(w http.ResponseWriter, r *http.Request) error {
	if a.d.Discovery == nil {
		return core.NotWired("The discovery connectors", "Discovery")
	}
	syncer, ok := a.d.Discovery.(sourceSyncer)
	if !ok {
		return httpx.Unavailable("The discovery connectors cannot start a sync by source name (adminapi.Deps.Discovery lacks SyncSource(ctx, sourceID string)).")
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
	runID, err := syncer.SyncSource(ctx, id)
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
		c.add("source_id = ANY(?)", v)
	}
	if v := q.Enums("status", runStatuses...); len(v) > 0 {
		c.add("status = ANY(?)", v)
	}
	if err := q.Err(); err != nil {
		return err
	}
	if cursor != "" {
		var at time.Time
		var id uuid.UUID
		if err := httpx.DecodeCursor(cursor, &at, &id); err != nil {
			return err
		}
		c.add("(started_at, id) < (?, ?)", at, id)
	}
	rows, err := pool.Query(r.Context(), `SELECT id, source_id, started_at, finished_at, status, items_seen, items_created, items_updated, error, details
		FROM source_sync_runs`+c.where()+` ORDER BY started_at DESC, id DESC LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []DiscoveryRun{}
	for rows.Next() {
		var run DiscoveryRun
		var id uuid.UUID
		if err := rows.Scan(&id, &run.SourceID, &run.StartedAt, &run.FinishedAt, &run.Status, &run.ItemsSeen, &run.ItemsCreated, &run.ItemsUpdated,
			&run.Error, &run.Details); err != nil {
			return err
		}
		run.ID = id.String()
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = httpx.EncodeCursor(out[limit-1].StartedAt.Time, out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
