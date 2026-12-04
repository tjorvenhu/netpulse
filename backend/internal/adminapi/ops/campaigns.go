package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Caps of a campaign: a bounded series of one-off jobs the scheduler creates
// between starts_at and ends_at.
const (
	maxCampaignTargets  = 20
	maxCampaignDuration = 7 * 24 * time.Hour
	maxCampaignJobs     = 1000
	defaultCampaignJobs = 200
)

var (
	campaignKinds    = []string{"manual", "diagnostic", "regional", "global"}
	campaignStatuses = []string{"scheduled", "running", "paused", "completed", "cancelled", "expired"}
	// A campaign in one of these states is over and does not change any more.
	campaignFinal = []string{"completed", "cancelled", "expired"}
)

// Campaign is one row of GET /campaigns.
type Campaign struct {
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	Kind            string                `json:"kind"`
	Status          string                `json:"status"`
	IncidentID      *string               `json:"incident_id"`
	MeasurementType string                `json:"measurement_type"`
	Params          contract.Object       `json:"params"`
	Targets         []contract.IDName     `json:"targets"`
	NodeSelector    contract.NodeSelector `json:"node_selector"`
	StartsAt        contract.Time         `json:"starts_at"`
	EndsAt          contract.Time         `json:"ends_at"`
	MaxJobs         int                   `json:"max_jobs"`
	CreatedBy       *string               `json:"created_by"`
	CreatedAt       contract.Time         `json:"created_at"`
	UpdatedAt       contract.Time         `json:"updated_at"`
	Live            CampaignLive          `json:"live"`
}

// CampaignLive counts the jobs a campaign has caused so far.
type CampaignLive struct {
	Jobs int `json:"jobs"`
	// ByStatus has one key per job status.
	ByStatus map[string]int `json:"by_status"`
}

// CampaignInput is the body of POST /campaigns and PATCH /campaigns/{id}.
// Caps: 1 to 20 targets, at most 7 days from starts_at to ends_at, max_jobs
// 1 to 1000 (default 200).
type CampaignInput struct {
	Name            string                `json:"name"`
	Kind            string                `json:"kind,omitempty"`
	IncidentID      *string               `json:"incident_id,omitempty"`
	MeasurementType string                `json:"measurement_type"`
	Params          contract.Object       `json:"params,omitempty"`
	TargetIDs       []string              `json:"target_ids"`
	NodeSelector    contract.NodeSelector `json:"node_selector,omitempty"`
	// StartsAt defaults to now.
	StartsAt *contract.Time `json:"starts_at,omitempty"`
	EndsAt   *contract.Time `json:"ends_at"`
	MaxJobs  int            `json:"max_jobs,omitempty"`
	// Status is read by PATCH only: paused (from scheduled or running),
	// scheduled (from paused, the scheduler takes it up again) or cancelled.
	Status string `json:"status,omitempty"`
}

func (a *API) mountCampaigns(rt *httpx.Router) {
	route(rt, "GET", "/campaigns", auth.PermPlansRead, a.listCampaigns, httpx.Doc{Summary: "List measurement campaigns with their job counts, newest first unless sorted", Tag: tagJobs,
		Query: []string{"q", "status", "kind", "type", "incident", "sort", "limit", "cursor"}, Sort: campaignSorts.Values(), SortDefault: campaignSorts.Default, Response: []Campaign{}})
	route(rt, "POST", "/campaigns", auth.PermCampaignsWrite, a.createCampaign, httpx.Doc{
		Summary: "Create a campaign of at most 7 days and 1000 jobs against up to 20 targets", Tag: tagJobs,
		Body: CampaignInput{}, Response: Campaign{}, Status: 201})
	route(rt, "GET", "/campaigns/{id}", auth.PermPlansRead, a.getCampaign, httpx.Doc{Summary: "One measurement campaign", Tag: tagJobs, Response: Campaign{}})
	route(rt, "PATCH", "/campaigns/{id}", auth.PermCampaignsWrite, a.updateCampaign, httpx.Doc{Summary: "Change, pause, continue or cancel a campaign that is not over", Tag: tagJobs,
		Body: CampaignInput{}, Response: Campaign{}})
	route(rt, "DELETE", "/campaigns/{id}", auth.PermCampaignsWrite, a.deleteCampaign, httpx.Doc{Summary: "Delete a campaign that is not running, with its jobs", Tag: tagJobs, Status: 204})
}

const campaignCols = `SELECT c.id, c.name, c.kind, c.status, c.incident_id, c.measurement_type, c.params, c.target_ids, c.node_selector, c.starts_at, c.ends_at,
	c.max_jobs, c.created_by, c.created_at, c.updated_at,
	COALESCE((SELECT jsonb_agg(jsonb_build_object('id', t.id, 'name', t.name) ORDER BY t.name, t.id) FROM targets t WHERE t.id = ANY(c.target_ids)), '[]'::jsonb),
	COALESCE((SELECT jsonb_object_agg(s.status, s.n) FROM (SELECT j.status, count(*) AS n FROM measurement_jobs j WHERE j.campaign_id = c.id GROUP BY j.status) s), '{}'::jsonb)`

const (
	campaignFrom   = ` FROM measurement_campaigns c`
	campaignSelect = campaignCols + campaignFrom
)

var campaignSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"created_at": {Expr: "c.created_at", Kind: httpx.KeyTime},
		"updated_at": {Expr: "c.updated_at", Kind: httpx.KeyTime},
		"starts_at":  {Expr: "c.starts_at", Kind: httpx.KeyTime},
		"ends_at":    {Expr: "c.ends_at", Kind: httpx.KeyTime},
		"name":       {Expr: "c.name", Kind: httpx.KeyText},
		"status":     {Expr: "c.status", Kind: httpx.KeyText},
		"kind":       {Expr: "c.kind", Kind: httpx.KeyText},
		"type":       {Expr: "c.measurement_type", Kind: httpx.KeyText},
		"max_jobs":   {Expr: "c.max_jobs", Kind: httpx.KeyInt},
	},
	Default: "-created_at", ID: "c.id", IDKind: httpx.KeyUUID,
}

func scanCampaign(row pgx.Row, extra ...any) (Campaign, error) {
	var c Campaign
	var id uuid.UUID
	var incident, createdBy *uuid.UUID
	var targetIDs []uuid.UUID
	var nodeSel, targets, byStatus []byte
	if err := row.Scan(append([]any{&id, &c.Name, &c.Kind, &c.Status, &incident, &c.MeasurementType, &c.Params, &targetIDs, &nodeSel, &c.StartsAt, &c.EndsAt,
		&c.MaxJobs, &createdBy, &c.CreatedAt, &c.UpdatedAt, &targets, &byStatus}, extra...)...); err != nil {
		return c, err
	}
	c.ID, c.IncidentID, c.CreatedBy = id.String(), uuidString(incident), uuidString(createdBy)
	_ = json.Unmarshal(nodeSel, &c.NodeSelector)
	c.Targets = []contract.IDName{}
	_ = json.Unmarshal(targets, &c.Targets)
	c.Live.ByStatus = make(map[string]int, len(jobStatuses))
	for _, s := range jobStatuses {
		c.Live.ByStatus[s] = 0
	}
	_ = json.Unmarshal(byStatus, &c.Live.ByStatus)
	for _, n := range c.Live.ByStatus {
		c.Live.Jobs += n
	}
	return c, nil
}

func loadCampaign(ctx context.Context, q auth.Querier, id uuid.UUID) (Campaign, error) {
	c, err := scanCampaign(q.QueryRow(ctx, campaignSelect+` WHERE c.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, httpx.NotFound("Campaign")
	}
	return c, err
}

func (a *API) listCampaigns(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	if term := q.String("q"); term != "" {
		c.add(`c.name ILIKE ? ESCAPE '\'`, like(term))
	}
	if v := q.Enums("status", campaignStatuses...); len(v) > 0 {
		c.add("c.status = ANY(?)", v)
	}
	if v := q.Enums("kind", campaignKinds...); len(v) > 0 {
		c.add("c.kind = ANY(?)", v)
	}
	if v := q.Enums("type", typeNames()...); len(v) > 0 {
		c.add("c.measurement_type = ANY(?)", v)
	}
	if v := q.UUID("incident"); v != nil {
		c.add("c.incident_id = ?", *v)
	}
	k := q.Keyset(campaignSorts)
	if err := q.Err(); err != nil {
		return err
	}
	out, _, next, err := keysetPage(r.Context(), pool, campaignCols, campaignFrom, c, k, cursor, limit, func(row pgx.Row, key any) (Campaign, uuid.UUID, error) {
		cp, err := scanCampaign(row, key)
		return cp, idOf(cp.ID), err
	})
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getCampaign(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Campaign")
	if err != nil {
		return err
	}
	c, err := loadCampaign(r.Context(), pool, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c, a.d.Meta())
}

// checkCampaign normalizes and validates the fields. checkTargets is false
// for an edit that leaves targets and type alone, so that a campaign whose
// target was switched off since can still be renamed or shortened.
func (a *API) checkCampaign(ctx context.Context, q auth.Querier, in *CampaignInput, checkTargets bool) (targets []uuid.UUID, incident *uuid.UUID, err error) {
	var p problems
	p.text("name", &in.Name, 1, 120)
	p.oneOf("kind", in.Kind, campaignKinds)
	typeOK := isType(in.MeasurementType)
	if !typeOK {
		p.add("measurement_type", "must be one of: "+strings.Join(typeNames(), ", "))
	} else {
		for _, msg := range paramProblems(in.MeasurementType, in.Params, false) {
			p.add("params", msg)
		}
	}
	if len(in.TargetIDs) == 0 || len(in.TargetIDs) > maxCampaignTargets {
		p.add("target_ids", fmt.Sprintf("must name 1 to %d targets", maxCampaignTargets))
	} else {
		targets = p.uuidList("target_ids", in.TargetIDs)
		in.TargetIDs = uuidStrings(targets)
	}
	if err := checkNodeSelector(ctx, q, &p, "node_selector", &in.NodeSelector); err != nil {
		return nil, nil, err
	}
	switch {
	case in.StartsAt == nil || in.EndsAt == nil:
		p.add("ends_at", "is required")
	case !in.EndsAt.After(in.StartsAt.Time):
		p.add("ends_at", "must be after starts_at")
	case in.EndsAt.Sub(in.StartsAt.Time) > maxCampaignDuration:
		p.add("ends_at", "must be at most 7 days after starts_at")
	}
	p.intRange("max_jobs", in.MaxJobs, 1, maxCampaignJobs)
	if in.IncidentID != nil {
		id, err := uuid.Parse(strings.TrimSpace(*in.IncidentID))
		if err != nil {
			p.add("incident_id", "must be the UUID of an incident")
		} else {
			var exists bool
			if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM incidents WHERE id = $1)`, id).Scan(&exists); err != nil {
				return nil, nil, err
			}
			if !exists {
				p.add("incident_id", "names an incident that does not exist")
			}
			s := id.String()
			incident, in.IncidentID = &id, &s
		}
	}
	if checkTargets && typeOK && len(targets) > 0 {
		if _, err := a.checkMeasurable(ctx, q, &p, "target_ids", targets, in.MeasurementType); err != nil {
			return nil, nil, err
		}
	}
	return targets, incident, p.err("The campaign is not valid.")
}

func (a *API) createCampaign(w http.ResponseWriter, r *http.Request) error {
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	now := contract.T(a.d.Clock().UTC())
	in := CampaignInput{Kind: "manual", MaxJobs: defaultCampaignJobs}
	if err := apply(raw, &in); err != nil {
		return err
	}
	if in.StartsAt == nil {
		in.StartsAt = &now
	}
	in.Status = "scheduled"
	ctx := r.Context()
	var out Campaign
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		targets, incident, err := a.checkCampaign(ctx, tx, &in, true)
		if err != nil {
			return err
		}
		if !in.EndsAt.After(now.Time) {
			return httpx.Validation("The campaign is not valid.", httpx.Field("ends_at", "must be in the future"))
		}
		id := core.NewID()
		nodeSel, _ := json.Marshal(in.NodeSelector)
		if _, err := tx.Exec(ctx, `INSERT INTO measurement_campaigns (id, name, kind, status, incident_id, measurement_type, params, target_ids, node_selector,
				starts_at, ends_at, max_jobs, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			id, in.Name, in.Kind, in.Status, incident, in.MeasurementType, objectOrEmpty(in.Params), targets, nodeSel,
			in.StartsAt.Time, in.EndsAt.Time, in.MaxJobs, actorID(r)); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "campaign.create", "campaign", id.String(), snapshot(in)); err != nil {
			return err
		}
		out, err = loadCampaign(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func objectOrEmpty(o contract.Object) []byte {
	if len(o) == 0 {
		return []byte(`{}`)
	}
	return []byte(o)
}

// campaignMoves says which status a PATCH may set from which.
var campaignMoves = map[string][]string{
	"paused":    {"scheduled", "running"},
	"scheduled": {"paused"},
	"cancelled": {"scheduled", "running", "paused"},
}

// bumpOpenJobs gives the nodes that hold open jobs of a campaign a fresh plan
// version and returns them.
func bumpOpenJobs(ctx context.Context, tx pgx.Tx, campaign uuid.UUID) (int64, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT node_id FROM measurement_jobs WHERE campaign_id = $1 AND status IN ('queued','leased')`, campaign)
	if err != nil {
		return 0, err
	}
	nodes, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	return nodectl.BumpPlan(ctx, tx, nodes...)
}

func (a *API) updateCampaign(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Campaign")
	if err != nil {
		return err
	}
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out Campaign
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var in CampaignInput
		var incident *uuid.UUID
		var targetIDs []uuid.UUID
		var nodeSel []byte
		var starts, ends time.Time
		err := tx.QueryRow(ctx, `SELECT name, kind, status, incident_id, measurement_type, params, target_ids, node_selector, starts_at, ends_at, max_jobs
			FROM measurement_campaigns WHERE id = $1 FOR UPDATE`, id).Scan(&in.Name, &in.Kind, &in.Status, &incident, &in.MeasurementType, &in.Params,
			&targetIDs, &nodeSel, &starts, &ends, &in.MaxJobs)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Campaign")
		}
		if err != nil {
			return err
		}
		if contains(campaignFinal, in.Status) {
			return httpx.Conflict("The campaign is " + in.Status + " and cannot change any more.")
		}
		_ = json.Unmarshal(nodeSel, &in.NodeSelector)
		in.IncidentID, in.TargetIDs = uuidString(incident), uuidStrings(targetIDs)
		startsAt, endsAt := contract.T(starts.UTC()), contract.T(ends.UTC())
		in.StartsAt, in.EndsAt = &startsAt, &endsAt
		before, oldType, oldStatus := snapshot(in), in.MeasurementType, in.Status

		// apply writes through pointers: fresh ones keep the stored values out of reach.
		fields := named(raw)
		if fields["node_selector"] {
			in.NodeSelector = contract.NodeSelector{}
		}
		if fields["incident_id"] {
			in.IncidentID = nil
		}
		if fields["starts_at"] {
			in.StartsAt = nil
		}
		if fields["ends_at"] {
			in.EndsAt = nil
		}
		if err := apply(raw, &in); err != nil {
			return err
		}
		if in.StartsAt == nil {
			in.StartsAt = &startsAt
		}
		if in.MeasurementType != oldType {
			return httpx.Validation("The measurement type of a campaign cannot change.", httpx.Field("measurement_type", "cannot change: create another campaign"))
		}
		if in.Status != oldStatus && !contains(campaignMoves[in.Status], oldStatus) {
			return httpx.Validation("The status cannot change this way.",
				httpx.Field("status", "can be set to paused (from scheduled or running), scheduled (from paused) or cancelled"))
		}
		if oldStatus == "running" && !in.StartsAt.Equal(starts) {
			return httpx.Validation("A running campaign has started.", httpx.Field("starts_at", "cannot change once the campaign runs"))
		}
		targets, incidentID, err := a.checkCampaign(ctx, tx, &in, fields["target_ids"])
		if err != nil {
			return err
		}
		diff := auth.Diff(before, snapshot(in))
		if len(diff) == 0 {
			out, err = loadCampaign(ctx, tx, id)
			return err
		}
		nodeSel, _ = json.Marshal(in.NodeSelector)
		if _, err := tx.Exec(ctx, `UPDATE measurement_campaigns SET name = $2, kind = $3, status = $4, incident_id = $5, params = $6, target_ids = $7,
				node_selector = $8, starts_at = $9, ends_at = $10, max_jobs = $11, updated_at = now() WHERE id = $1`,
			id, in.Name, in.Kind, in.Status, incidentID, objectOrEmpty(in.Params), targets, nodeSel, in.StartsAt.Time, in.EndsAt.Time, in.MaxJobs); err != nil {
			return err
		}
		if in.Status != oldStatus {
			// Before the jobs change: the bump goes to the nodes that hold open ones.
			nodes, err := bumpOpenJobs(ctx, tx, id)
			if err != nil {
				return err
			}
			diff["nodes"] = nodes
			if in.Status == "cancelled" {
				tag, err := tx.Exec(ctx, `UPDATE measurement_jobs SET status = 'cancelled', completed_at = $2
					WHERE campaign_id = $1 AND status IN ('queued','leased')`, id, a.d.Clock())
				if err != nil {
					return err
				}
				diff["jobs_cancelled"] = tag.RowsAffected()
			}
		}
		if err := auth.AuditRequest(ctx, tx, r, "campaign.update", "campaign", id.String(), diff); err != nil {
			return err
		}
		out, err = loadCampaign(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteCampaign(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Campaign")
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var name, status string
		err := tx.QueryRow(ctx, `SELECT name, status FROM measurement_campaigns WHERE id = $1 FOR UPDATE`, id).Scan(&name, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Campaign")
		}
		if err != nil {
			return err
		}
		if status == "running" {
			return httpx.Conflict("The campaign is running. Pause or cancel it before deleting it.")
		}
		// Before the delete: the jobs that name the nodes go with the row.
		nodes, err := bumpOpenJobs(ctx, tx, id)
		if err != nil {
			return err
		}
		var jobs int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM measurement_jobs WHERE campaign_id = $1`, id).Scan(&jobs); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM measurement_campaigns WHERE id = $1`, id); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "campaign.delete", "campaign", id.String(), map[string]any{"name": name, "status": status, "jobs": jobs, "nodes": nodes})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
