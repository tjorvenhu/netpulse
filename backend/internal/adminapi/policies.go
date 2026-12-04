package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const (
	tagPolicies         = "Node policies"
	maxPolicySettings   = 50
	maxPolicyBytes      = 16 << 10
	minPolicyPriority   = 0
	maxPolicyPriority   = 1000
	defaultPolicyWeight = 100
)

var settingKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// NodePolicy is one node policy. Group null means the policy applies to all
// nodes. Per setting the enabled policy with the highest priority wins, see
// PolicyTrace. Nodes is the number of nodes the policy applies to now.
type NodePolicy struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Group       *contract.IDName `json:"group"`
	Priority    int              `json:"priority"`
	Enabled     bool             `json:"enabled"`
	Settings    contract.Object  `json:"settings"`
	Nodes       int              `json:"nodes"`
	CreatedAt   contract.Time    `json:"created_at"`
	UpdatedAt   contract.Time    `json:"updated_at"`
}

// NodePolicyInput is the body of POST /policies.
type NodePolicyInput struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	GroupID     *string         `json:"group_id"`
	Priority    *int            `json:"priority"`
	Enabled     *bool           `json:"enabled"`
	Settings    json.RawMessage `json:"settings"`
}

// NodePolicyPatch is the body of PATCH /policies/{id}. Absent fields stay.
// group_id null binds the policy to all nodes.
type NodePolicyPatch struct {
	Name        *string         `json:"name,omitempty"`
	Description *string         `json:"description,omitempty"`
	GroupID     json.RawMessage `json:"group_id,omitempty"`
	Priority    *int            `json:"priority,omitempty"`
	Enabled     *bool           `json:"enabled,omitempty"`
	Settings    json.RawMessage `json:"settings,omitempty"`
}

func (a *API) mountPolicies(rt *httpx.Router) {
	route(rt, "GET", "/policies", auth.PermNodesRead, a.listPolicies, httpx.Doc{Summary: "List node policies, highest priority first",
		Tag: tagPolicies, Query: []string{"q", "group", "enabled", "sort", "limit", "cursor"}, Sort: policySorts.Values(), SortDefault: policySorts.Default,
		Response: []NodePolicy{}})
	route(rt, "POST", "/policies", auth.PermPoliciesWrite, a.createPolicy, httpx.Doc{Summary: "Create a node policy",
		Tag: tagPolicies, Body: NodePolicyInput{}, Response: NodePolicy{}, Status: http.StatusCreated})
	route(rt, "GET", "/policies/{id}", auth.PermNodesRead, a.getPolicy, httpx.Doc{Summary: "One node policy", Tag: tagPolicies, Response: NodePolicy{}})
	route(rt, "PATCH", "/policies/{id}", auth.PermPoliciesWrite, a.updatePolicy, httpx.Doc{Summary: "Change a node policy",
		Tag: tagPolicies, Body: NodePolicyPatch{}, Response: NodePolicy{}})
	route(rt, "DELETE", "/policies/{id}", auth.PermPoliciesWrite, a.deletePolicy, httpx.Doc{Summary: "Delete a node policy",
		Tag: tagPolicies, Status: http.StatusNoContent})
}

const policyCols = `SELECT p.id, p.name, p.description, g.id, g.name, p.priority, p.enabled, p.settings,
		CASE WHEN p.group_id IS NULL THEN (SELECT count(*) FROM nodes WHERE status NOT IN ('revoked', 'retired'))
			ELSE (SELECT count(*) FROM node_group_members m WHERE m.group_id = p.group_id) END, p.created_at, p.updated_at`

const policyFrom = ` FROM node_policies p LEFT JOIN node_groups g ON g.id = p.group_id`

const policySelect = policyCols + policyFrom

// policySorts are the orders of GET /policies. A policy without a group
// applies to all nodes and has no group name: it comes last.
var policySorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"priority":   {Expr: "p.priority", Kind: httpx.KeyInt},
		"name":       {Expr: "p.name", Kind: httpx.KeyText},
		"group":      {Expr: "g.name", Kind: httpx.KeyText, Nullable: true},
		"enabled":    {Expr: "p.enabled", Kind: httpx.KeyBool},
		"created_at": {Expr: "p.created_at", Kind: httpx.KeyTime},
		"updated_at": {Expr: "p.updated_at", Kind: httpx.KeyTime},
	},
	Default: "-priority",
	ID:      "p.id",
	IDKind:  httpx.KeyUUID,
}

type policyRow struct {
	NodePolicy
	id    uuid.UUID
	group *uuid.UUID
}

func scanPolicy(row pgx.Row, extra ...any) (policyRow, error) {
	var (
		p                policyRow
		groupName        *string
		created, updated time.Time
	)
	if err := row.Scan(append([]any{&p.id, &p.Name, &p.Description, &p.group, &groupName, &p.Priority, &p.Enabled, &p.Settings, &p.Nodes, &created, &updated}, extra...)...); err != nil {
		return p, err
	}
	p.ID, p.CreatedAt, p.UpdatedAt = p.id.String(), contract.T(created), contract.T(updated)
	if p.group != nil && groupName != nil {
		p.Group = &contract.IDName{ID: p.group.String(), Name: *groupName}
	}
	return p, nil
}

func loadPolicy(ctx context.Context, q auth.Querier, id uuid.UUID, tail string) (policyRow, error) {
	p, err := scanPolicy(q.QueryRow(ctx, policySelect+` WHERE p.id = $1`+tail, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, httpx.NotFound("Node policy")
	}
	return p, err
}

func (p policyRow) auditFields() map[string]any {
	var settings map[string]any
	_ = json.Unmarshal(p.Settings, &settings)
	out := map[string]any{"name": p.Name, "description": p.Description, "group_id": nil, "priority": p.Priority, "enabled": p.Enabled, "settings": settings}
	if p.group != nil {
		out["group_id"] = p.group.String()
	}
	return out
}

// parseSettings checks the settings object of a policy and returns it in
// compact form. The keys are free, because the scheduler and the rollout
// engine define their own. A key that starts with max_ is a limit, and a
// limit is a number that is not negative.
func parseSettings(raw json.RawMessage) ([]byte, error) {
	bad := func(msg string) ([]byte, error) {
		return nil, httpx.Validation("The settings are not valid.", httpx.Field("settings", msg))
	}
	if len(raw) > maxPolicyBytes {
		return bad("must be at most 16 KiB")
	}
	var settings map[string]json.RawMessage
	if b := bytes.TrimSpace(raw); len(b) == 0 || b[0] != '{' || json.Unmarshal(b, &settings) != nil {
		return bad("must be a JSON object")
	}
	if len(settings) > maxPolicySettings {
		return bad("must have at most 50 keys")
	}
	for key, value := range settings {
		if !settingKeyRE.MatchString(key) {
			return bad("the key " + strings.ToValidUTF8(key, "?") + " must be lower snake case")
		}
		if strings.HasPrefix(key, "max_") {
			var n float64
			if json.Unmarshal(value, &n) != nil || n < 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return nil, httpx.Validation("The settings are not valid.", httpx.Field("settings."+key, "must be a number that is not negative"))
			}
		}
	}
	return json.Marshal(settings)
}

func checkPriority(p int) error {
	if p < minPolicyPriority || p > maxPolicyPriority {
		return httpx.Validation("The priority is not valid.", httpx.Field("priority", "must be between 0 and 1000"))
	}
	return nil
}

func parseGroupID(s string) (*uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return nil, httpx.Validation("The group is not valid.", httpx.Field("group_id", "must be the UUID of a node group, or null for all nodes"))
	}
	return &id, nil
}

func requireGroup(ctx context.Context, q auth.Querier, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_groups WHERE id = $1)`, *id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return httpx.Validation("The group does not exist.", httpx.Field("group_id", "must be the UUID of a node group, or null for all nodes"))
	}
	return nil
}

// bumpPolicyScope gives the nodes a policy applies to a fresh plan version:
// all nodes for a policy without a group, the members of its group otherwise.
func bumpPolicyScope(ctx context.Context, tx pgx.Tx, group *uuid.UUID) error {
	if group == nil {
		_, err := nodectl.BumpAllPlans(ctx, tx)
		return err
	}
	rows, err := tx.Query(ctx, `SELECT node_id FROM node_group_members WHERE group_id = $1`, *group)
	if err != nil {
		return err
	}
	members, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	_, err = nodectl.BumpPlan(ctx, tx, members...)
	return err
}

func (a *API) listPolicies(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	term, group, enabled := q.String("q"), q.UUID("group"), q.Bool("enabled")
	k := q.Keyset(policySorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if term != "" {
		c.add(`p.name ILIKE ? ESCAPE ''`, like(term))
	}
	if group != nil {
		c.add("p.group_id = ?", *group)
	}
	if enabled != nil {
		c.add("p.enabled = ?", *enabled)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), policyCols+", "+k.Expr()+policyFrom+c.where()+` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]NodePolicy, 0, limit)
	var (
		keys []any
		ids  []uuid.UUID
	)
	for rows.Next() {
		key := k.NewKey()
		p, err := scanPolicy(rows, key)
		if err != nil {
			return err
		}
		out, keys, ids = append(out, p.NodePolicy), append(keys, key), append(ids, p.id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], ids[limit-1])
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getPolicy(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Node policy")
	if err != nil {
		return err
	}
	p, err := loadPolicy(r.Context(), pool, id, "")
	if err != nil {
		return err
	}
	return httpx.OK(w, p.NodePolicy, a.d.Meta())
}

func (a *API) createPolicy(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in NodePolicyInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var err error
	if in.Name, err = cleanText("name", in.Name, 1, 100); err != nil {
		return err
	}
	if in.Description, err = cleanText("description", in.Description, 0, 500); err != nil {
		return err
	}
	var group *uuid.UUID
	if in.GroupID != nil {
		if group, err = parseGroupID(*in.GroupID); err != nil {
			return err
		}
	}
	priority := defaultPolicyWeight
	if in.Priority != nil {
		priority = *in.Priority
	}
	if err := checkPriority(priority); err != nil {
		return err
	}
	settings, err := parseSettings(in.Settings)
	if err != nil {
		return err
	}
	enabled := in.Enabled == nil || *in.Enabled
	id := uuid.Must(uuid.NewV7())
	var out policyRow
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := requireGroup(ctx, tx, group); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO node_policies (id, name, description, group_id, priority, enabled, settings) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, in.Name, in.Description, group, priority, enabled, settings); err != nil {
			return err
		}
		if enabled {
			if err := bumpPolicyScope(ctx, tx, group); err != nil {
				return err
			}
		}
		if out, err = loadPolicy(ctx, tx, id, ""); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "node_policy.create", "node_policy", id.String(), out.auditFields())
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out.NodePolicy, a.d.Meta())
}

func (a *API) updatePolicy(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Node policy")
	if err != nil {
		return err
	}
	var in NodePolicyPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Name != nil {
		if *in.Name, err = cleanText("name", *in.Name, 1, 100); err != nil {
			return err
		}
	}
	if in.Description != nil {
		if *in.Description, err = cleanText("description", *in.Description, 0, 500); err != nil {
			return err
		}
	}
	if in.Priority != nil {
		if err := checkPriority(*in.Priority); err != nil {
			return err
		}
	}
	var (
		setGroup bool
		group    *uuid.UUID
		settings []byte
	)
	if b := bytes.TrimSpace(in.GroupID); len(b) > 0 {
		setGroup = true
		if !bytes.Equal(b, []byte("null")) {
			var s string
			if json.Unmarshal(b, &s) != nil {
				s = ""
			}
			if group, err = parseGroupID(s); err != nil {
				return err
			}
		}
	}
	if len(in.Settings) > 0 {
		if settings, err = parseSettings(in.Settings); err != nil {
			return err
		}
	}
	var out policyRow
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		before, err := loadPolicy(ctx, tx, id, " FOR UPDATE OF p")
		if err != nil {
			return err
		}
		if !setGroup {
			group = before.group
		} else if err := requireGroup(ctx, tx, group); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE node_policies SET name = COALESCE($2, name), description = COALESCE($3, description), group_id = $4,
			priority = COALESCE($5, priority), enabled = COALESCE($6, enabled), settings = COALESCE($7, settings), updated_at = now() WHERE id = $1`,
			id, in.Name, in.Description, group, in.Priority, in.Enabled, settings); err != nil {
			return err
		}
		if out, err = loadPolicy(ctx, tx, id, ""); err != nil {
			return err
		}
		sameGroup := (before.group == nil) == (out.group == nil) && (before.group == nil || *before.group == *out.group)
		effective := !sameGroup || before.Priority != out.Priority || before.Enabled != out.Enabled || !jsonEqual(before.Settings, out.Settings)
		if effective {
			if before.Enabled {
				if err := bumpPolicyScope(ctx, tx, before.group); err != nil {
					return err
				}
			}
			if out.Enabled && !(before.Enabled && sameGroup) {
				if err := bumpPolicyScope(ctx, tx, out.group); err != nil {
					return err
				}
			}
		}
		return auth.AuditRequest(ctx, tx, r, "node_policy.update", "node_policy", id.String(),
			map[string]any{"name": out.Name, "changes": auth.Diff(before.auditFields(), out.auditFields())})
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out.NodePolicy, a.d.Meta())
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

func (a *API) deletePolicy(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Node policy")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		p, err := loadPolicy(ctx, tx, id, " FOR UPDATE OF p")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM node_policies WHERE id = $1`, id); err != nil {
			return err
		}
		if p.Enabled {
			if err := bumpPolicyScope(ctx, tx, p.group); err != nil {
				return err
			}
		}
		return auth.AuditRequest(ctx, tx, r, "node_policy.delete", "node_policy", id.String(), p.auditFields())
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
