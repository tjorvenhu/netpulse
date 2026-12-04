package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

const tagJobs = "Jobs and campaigns"

// Caps of one-off measurements. A job is a measurement somebody asked for by
// hand, so it is bounded in every direction: how many nodes one request
// reaches, how long a job may wait, how often it repeats and how many jobs a
// node may have open at once.
const (
	maxJobNodes        = 50
	maxJobValidity     = time.Hour
	defaultJobValidity = 15 * time.Minute
	maxJobRepeat       = protocol.MaxJobRepeat
	maxJobRetries      = protocol.MaxJobRetries
	maxOpenJobsPerNode = 20
	defaultJobPriority = 70
	defaultJobTimeout  = 10000
)

var idempotencyKeyRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)

// Job is one row of GET /jobs: a one-off measurement of one node against one
// target.
type Job struct {
	ID              string           `json:"id"`
	Campaign        *contract.IDName `json:"campaign"`
	Node            contract.IDName  `json:"node"`
	Target          contract.IDName  `json:"target"`
	MeasurementType string           `json:"measurement_type"`
	Params          contract.Object  `json:"params"`
	IPVersion       int              `json:"ip_version"`
	Priority        int              `json:"priority"`
	TimeoutMs       int              `json:"timeout_ms"`
	Repeat          int              `json:"repeat"`
	MaxRetries      int              `json:"max_retries"`
	Status          string           `json:"status"`
	NotBefore       contract.Time    `json:"not_before"`
	NotAfter        contract.Time    `json:"not_after"`
	LeasedAt        *contract.Time   `json:"leased_at"`
	CompletedAt     *contract.Time   `json:"completed_at"`
	ResultsReceived int              `json:"results_received"`
	CreatedBy       *string          `json:"created_by"`
	CreatedAt       contract.Time    `json:"created_at"`
}

// JobCreate is the body of POST /jobs. One job is created per node.
// Caps: at most 50 nodes, not_after at most one hour ahead (default 15
// minutes), repeat 1 to 5, max_retries 0 to 2, at most 20 open jobs per node.
type JobCreate struct {
	NodeIDs         []string        `json:"node_ids"`
	TargetID        string          `json:"target_id"`
	MeasurementType string          `json:"measurement_type"`
	Params          contract.Object `json:"params,omitempty"`
	// IPVersion is 0 (the node decides), 4 or 6.
	IPVersion  int            `json:"ip_version,omitempty"`
	Priority   int            `json:"priority,omitempty"`
	TimeoutMs  int            `json:"timeout_ms,omitempty"`
	Repeat     int            `json:"repeat,omitempty"`
	MaxRetries int            `json:"max_retries,omitempty"`
	NotBefore  *contract.Time `json:"not_before,omitempty"`
	NotAfter   *contract.Time `json:"not_after,omitempty"`
	// IdempotencyKey makes a repeated request return the jobs of the first one.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

func (a *API) mountJobs(rt *httpx.Router) {
	route(rt, "GET", "/jobs", auth.PermPlansRead, a.listJobs, httpx.Doc{Summary: "List one-off measurement jobs, newest first unless sorted", Tag: tagJobs,
		Query: []string{"node", "target", "campaign", "status", "type", "sort", "limit", "cursor"}, Sort: jobSorts.Values(), SortDefault: jobSorts.Default, Response: []Job{}})
	route(rt, "POST", "/jobs", auth.PermJobsWrite, a.createJobs, httpx.Doc{
		Summary: "Create one-off measurements of one target from up to 50 nodes, valid for at most one hour", Tag: tagJobs,
		Body: JobCreate{}, Response: []Job{}, Status: 201})
	route(rt, "POST", "/jobs/{id}/cancel", auth.PermJobsWrite, a.cancelJob, httpx.Doc{Summary: "Cancel a job that has not finished", Tag: tagJobs, Response: Job{}})
}

const (
	jobCols = `SELECT j.id, j.campaign_id, c.name, j.node_id, n.name, j.target_id, t.name, j.measurement_type, j.params, j.ip_version, j.priority,
	j.timeout_ms, j.repeat, j.max_retries, j.status, j.not_before, j.not_after, j.leased_at, j.completed_at, j.results_received, j.created_by, j.created_at`
	jobSelect = jobCols + jobFrom
)

var jobSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"created_at":       {Expr: "j.created_at", Kind: httpx.KeyTime},
		"not_before":       {Expr: "j.not_before", Kind: httpx.KeyTime},
		"not_after":        {Expr: "j.not_after", Kind: httpx.KeyTime},
		"completed_at":     {Expr: "j.completed_at", Kind: httpx.KeyTime, Nullable: true},
		"status":           {Expr: "j.status", Kind: httpx.KeyText},
		"type":             {Expr: "j.measurement_type", Kind: httpx.KeyText},
		"priority":         {Expr: "j.priority", Kind: httpx.KeyInt},
		"results_received": {Expr: "j.results_received", Kind: httpx.KeyInt},
		"node":             {Expr: "n.name", Kind: httpx.KeyText},
		"target":           {Expr: "t.name", Kind: httpx.KeyText},
	},
	Default: "-created_at", ID: "j.id", IDKind: httpx.KeyUUID,
}

const jobFrom = `
	FROM measurement_jobs j JOIN nodes n ON n.id = j.node_id JOIN targets t ON t.id = j.target_id
	LEFT JOIN measurement_campaigns c ON c.id = j.campaign_id`

func scanJob(row pgx.Row, extra ...any) (Job, error) {
	var j Job
	var id, node, target uuid.UUID
	var campaign, createdBy *uuid.UUID
	var campaignName *string
	var leased, completed *time.Time
	if err := row.Scan(append([]any{&id, &campaign, &campaignName, &node, &j.Node.Name, &target, &j.Target.Name, &j.MeasurementType, &j.Params, &j.IPVersion, &j.Priority,
		&j.TimeoutMs, &j.Repeat, &j.MaxRetries, &j.Status, &j.NotBefore, &j.NotAfter, &leased, &completed, &j.ResultsReceived, &createdBy, &j.CreatedAt}, extra...)...); err != nil {
		return j, err
	}
	j.ID, j.Node.ID, j.Target.ID = id.String(), node.String(), target.String()
	if campaign != nil && campaignName != nil {
		j.Campaign = &contract.IDName{ID: campaign.String(), Name: *campaignName}
	}
	j.LeasedAt, j.CompletedAt, j.CreatedBy = contract.TP(leased), contract.TP(completed), uuidString(createdBy)
	return j, nil
}

var jobStatuses = []string{"queued", "leased", "completed", "failed", "expired", "cancelled"}

func (a *API) listJobs(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	if v := q.UUIDs("node"); len(v) > 0 {
		c.add("j.node_id = ANY(?)", v)
	}
	if v := q.UUIDs("target"); len(v) > 0 {
		c.add("j.target_id = ANY(?)", v)
	}
	if v := q.UUIDs("campaign"); len(v) > 0 {
		c.add("j.campaign_id = ANY(?)", v)
	}
	if v := q.Enums("status", jobStatuses...); len(v) > 0 {
		c.add("j.status = ANY(?)", v)
	}
	if v := q.Enums("type", typeNames()...); len(v) > 0 {
		c.add("j.measurement_type = ANY(?)", v)
	}
	k := q.Keyset(jobSorts)
	if err := q.Err(); err != nil {
		return err
	}
	out, _, next, err := keysetPage(r.Context(), pool, jobCols, jobFrom, c, k, cursor, limit, func(row pgx.Row, key any) (Job, uuid.UUID, error) {
		j, err := scanJob(row, key)
		return j, idOf(j.ID), err
	})
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

// checkMeasurable reports under field every target of ids that a one-off
// measurement of type typ must not go to: unknown, not approved, switched
// off, merged away, on the blocklist, not offering the type or without a
// port the agent would accept. It returns the names by ID.
func (a *API) checkMeasurable(ctx context.Context, q auth.Querier, p *problems, field string, ids []uuid.UUID, typ string) (map[uuid.UUID]string, error) {
	names := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return names, nil
	}
	blocklist, err := loadBlocklist(ctx, q, a.d.Clock())
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT id, name, host, status, enabled, is_anchor, merged_into IS NOT NULL, asn, protocols, ports FROM targets WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	var (
		id                      uuid.UUID
		name, host, status      string
		enabled, anchor, merged bool
		asn                     *int64
		protocols               []string
		ports32                 []int32
	)
	_, err = pgx.ForEachRow(rows, []any{&id, &name, &host, &status, &enabled, &anchor, &merged, &asn, &protocols, &ports32}, func() error {
		names[id] = name
		ports := make([]int, len(ports32))
		for i, v := range ports32 {
			ports[i] = int(v)
		}
		switch {
		case status != "approved" || merged:
			p.add(field, "the target "+name+" is not approved")
		case !enabled:
			p.add(field, "the target "+name+" is switched off")
		case !contains(protocols, typ):
			p.add(field, "the target "+name+" may not be measured with "+typ)
		case typ == string(protocol.TypeThroughput) && !anchor:
			p.add(field, "throughput is measured against anchors only, "+name+" is none")
		case !typeHasPort(typ, ports, anchor):
			p.add(field, "the target "+name+" has no port that "+typ+" measurements may use")
		default:
			for i := range blocklist {
				if blocklist[i].matches(host, asn) {
					p.add(field, "the target "+name+" is on the blocklist ("+blocklist[i].Kind+" "+blocklist[i].Value+")")
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, ok := names[id]; !ok {
			p.add(field, "names a target that does not exist")
			break
		}
	}
	return names, nil
}

// emergencyStopped reads the switch of the emergency stop.
func emergencyStopped(ctx context.Context, q auth.Querier) (bool, error) {
	var value []byte
	err := q.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = $1`, settingEmergencyStop).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var stopped bool
	_ = json.Unmarshal(value, &stopped)
	return stopped, nil
}

// checkJobNodes reports the nodes of a job request that cannot run it.
func checkJobNodes(ctx context.Context, q auth.Querier, p *problems, ids []uuid.UUID, in *JobCreate) error {
	rows, err := q.Query(ctx, `SELECT n.id, n.name, n.status, n.paused, n.has_ipv4, n.has_ipv6, n.capabilities, n.local_limits,
			(SELECT count(*) FROM measurement_jobs j WHERE j.node_id = n.id AND j.status IN ('queued','leased'))
		FROM nodes n WHERE n.id = ANY($1) FOR UPDATE OF n`, ids)
	if err != nil {
		return err
	}
	var (
		id               uuid.UUID
		name, status     string
		paused, v4, v6   bool
		rawCaps, rawLims []byte
		open, found      int
	)
	_, err = pgx.ForEachRow(rows, []any{&id, &name, &status, &paused, &v4, &v6, &rawCaps, &rawLims, &open}, func() error {
		found++
		var caps struct {
			Types []string `json:"types"`
		}
		var limits struct {
			AllowedTypes []string `json:"allowed_types"`
		}
		_ = json.Unmarshal(rawCaps, &caps)
		_ = json.Unmarshal(rawLims, &limits)
		switch {
		case contains([]string{"pending", "quarantined", "revoked", "retired"}, status):
			p.add("node_ids", "the node "+name+" is "+status+" and takes no jobs")
		case paused:
			p.add("node_ids", "the node "+name+" is paused")
		case !contains(caps.Types, in.MeasurementType):
			p.add("node_ids", "the node "+name+" does not report the capability "+in.MeasurementType)
		case len(limits.AllowedTypes) > 0 && !contains(limits.AllowedTypes, in.MeasurementType):
			p.add("node_ids", "the operator of "+name+" does not allow "+in.MeasurementType+" measurements")
		case in.IPVersion == 6 && !v6 || in.IPVersion == 4 && !v4:
			p.add("node_ids", fmt.Sprintf("the node %s has no IPv%d", name, in.IPVersion))
		case open >= maxOpenJobsPerNode:
			p.add("node_ids", fmt.Sprintf("the node %s already has %d open jobs", name, open))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if found != len(ids) {
		p.add("node_ids", "names a node that does not exist")
	}
	return nil
}

func (a *API) createJobs(w http.ResponseWriter, r *http.Request) error {
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	in := JobCreate{Priority: defaultJobPriority, TimeoutMs: defaultJobTimeout, Repeat: 1}
	if err := apply(raw, &in); err != nil {
		return err
	}
	now := a.d.Clock().UTC()
	notBefore, notAfter := now, now.Add(defaultJobValidity)
	if in.NotBefore != nil {
		notBefore = in.NotBefore.Time
	}
	if in.NotAfter != nil {
		notAfter = in.NotAfter.Time
	} else if in.NotBefore != nil {
		notAfter = notBefore.Add(defaultJobValidity)
	}

	var p problems
	if len(in.NodeIDs) == 0 || len(in.NodeIDs) > maxJobNodes {
		p.add("node_ids", fmt.Sprintf("must name 1 to %d nodes", maxJobNodes))
		in.NodeIDs = nil
	}
	nodes := p.uuidList("node_ids", in.NodeIDs)
	target, err := uuid.Parse(strings.TrimSpace(in.TargetID))
	if err != nil {
		p.add("target_id", "must be the UUID of a target")
	}
	typeOK := isType(in.MeasurementType)
	if !typeOK {
		p.add("measurement_type", "must be one of: "+strings.Join(typeNames(), ", "))
	} else {
		for _, msg := range paramProblems(in.MeasurementType, in.Params, false) {
			p.add("params", msg)
		}
	}
	if in.IPVersion != 0 && in.IPVersion != 4 && in.IPVersion != 6 {
		p.add("ip_version", "must be 0, 4 or 6")
	}
	p.intRange("priority", in.Priority, 0, 100)
	p.intRange("timeout_ms", in.TimeoutMs, minTaskTimeoutMs, protocol.MaxTaskTimeoutMs)
	p.intRange("repeat", in.Repeat, 1, maxJobRepeat)
	p.intRange("max_retries", in.MaxRetries, 0, maxJobRetries)
	switch {
	case notBefore.Before(now.Add(-time.Minute)):
		p.add("not_before", "must not be in the past")
	case !notAfter.After(notBefore):
		p.add("not_after", "must be after not_before")
	case notAfter.After(now.Add(maxJobValidity)):
		p.add("not_after", "must be at most one hour ahead")
	}
	if in.IdempotencyKey != "" && !idempotencyKeyRe.MatchString(in.IdempotencyKey) {
		p.add("idempotency_key", "must have 1 to 80 characters of A-Z, a-z, 0-9, dot, underscore and hyphen")
	}
	if err := p.err("The job is not valid."); err != nil {
		return err
	}
	params := []byte(in.Params)
	if len(params) == 0 {
		params = []byte(`{}`)
	}
	keys := make([]*string, len(nodes))
	if in.IdempotencyKey != "" {
		for i, n := range nodes {
			k := in.IdempotencyKey + ":" + n.String()
			keys[i] = &k
		}
	}

	ctx := r.Context()
	var out []Job
	replay := false
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		if in.IdempotencyKey != "" {
			existing, err := loadJobs(ctx, tx, `j.idempotency_key = ANY($1)`, keys)
			if err != nil {
				return err
			}
			if len(existing) > 0 {
				out, replay = existing, true
				return nil
			}
		}
		stopped, err := emergencyStopped(ctx, tx)
		if err != nil {
			return err
		}
		if stopped {
			return httpx.Conflict("The emergency stop is active. No measurements are handed out until it is lifted.")
		}
		var p problems
		names, err := a.checkMeasurable(ctx, tx, &p, "target_id", []uuid.UUID{target}, in.MeasurementType)
		if err != nil {
			return err
		}
		if err := checkJobNodes(ctx, tx, &p, nodes, &in); err != nil {
			return err
		}
		if err := p.err("The job is not possible."); err != nil {
			return err
		}
		version := protocol.CurrentConfigVersion[protocol.MeasurementType(in.MeasurementType)]
		ids := make([]uuid.UUID, len(nodes))
		for i, n := range nodes {
			ids[i] = core.NewID()
			if _, err := tx.Exec(ctx, `INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, config_version, params, ip_version, priority,
					timeout_ms, repeat, max_retries, status, not_before, not_after, idempotency_key, created_by, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'queued', $12, $13, $14, $15, $16)`,
				ids[i], n, target, in.MeasurementType, version, params, in.IPVersion, in.Priority, in.TimeoutMs, in.Repeat, in.MaxRetries,
				notBefore, notAfter, keys[i], actorID(r), now); err != nil {
				return err
			}
		}
		if _, err := nodectl.BumpPlan(ctx, tx, nodes...); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "job.create", "target", target.String(), map[string]any{
			"target": names[target], "measurement_type": in.MeasurementType, "params": json.RawMessage(params), "ip_version": in.IPVersion,
			"repeat": in.Repeat, "not_after": notAfter, "nodes": uuidStrings(nodes), "jobs": uuidStrings(ids)}); err != nil {
			return err
		}
		out, err = loadJobs(ctx, tx, `j.id = ANY($1)`, ids)
		return err
	})
	if err != nil {
		return err
	}
	if replay {
		return httpx.OK(w, out, a.d.Meta())
	}
	return httpx.Created(w, out, a.d.Meta())
}

// loadJobs reads jobs by a fixed condition with one parameter.
func loadJobs(ctx context.Context, q auth.Querier, cond string, arg any) ([]Job, error) {
	rows, err := q.Query(ctx, jobSelect+` WHERE `+cond+` ORDER BY n.name, j.id`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (a *API) cancelJob(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Job")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out Job
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var status string
		var node uuid.UUID
		err := tx.QueryRow(ctx, `SELECT status, node_id FROM measurement_jobs WHERE id = $1 FOR UPDATE`, id).Scan(&status, &node)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Job")
		}
		if err != nil {
			return err
		}
		if status != "queued" && status != "leased" {
			return httpx.Conflict("The job is " + status + " and cannot be cancelled.")
		}
		if _, err := tx.Exec(ctx, `UPDATE measurement_jobs SET status = 'cancelled', completed_at = $2 WHERE id = $1`, id, a.d.Clock()); err != nil {
			return err
		}
		if _, err := nodectl.BumpPlan(ctx, tx, node); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "job.cancel", "job", id.String(), map[string]any{
			"node_id": node.String(), "status": map[string]any{"from": status, "to": "cancelled"}}); err != nil {
			return err
		}
		jobs, err := loadJobs(ctx, tx, `j.id = $1`, id)
		if err != nil {
			return err
		}
		out = jobs[0]
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}
