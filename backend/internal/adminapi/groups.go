package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/rules"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const (
	tagGroups          = "Node groups"
	maxStaticMembers   = 5000
	previewSampleNodes = 20
)

var (
	groupKinds = []string{"static", "dynamic"}
	slugRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
)

// NodeGroup is one node group. Rules is the rule tree of a dynamic group and
// null for a static one.
type NodeGroup struct {
	ID          string          `json:"id"`
	Slug        string          `json:"slug"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Kind        string          `json:"kind"`
	Rules       json.RawMessage `json:"rules"`
	Members     int             `json:"members"`
	Policies    int             `json:"policies"`
	CreatedAt   contract.Time   `json:"created_at"`
	UpdatedAt   contract.Time   `json:"updated_at"`
}

// NodeGroupInput is the body of POST /node-groups. A dynamic group takes
// rules, a static group takes node_ids.
type NodeGroupInput struct {
	Slug        string          `json:"slug"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Kind        string          `json:"kind"`
	Rules       json.RawMessage `json:"rules,omitempty"`
	NodeIDs     []string        `json:"node_ids,omitempty"`
}

// NodeGroupPatch is the body of PATCH /node-groups/{id}. Absent fields stay.
// node_ids replaces the members of a static group. Slug and kind are fixed.
type NodeGroupPatch struct {
	Name        *string         `json:"name,omitempty"`
	Description *string         `json:"description,omitempty"`
	Rules       json.RawMessage `json:"rules,omitempty"`
	NodeIDs     *[]string       `json:"node_ids,omitempty"`
}

// NodeGroupPreviewRequest is the body of POST /node-groups/preview.
type NodeGroupPreviewRequest struct {
	Rules json.RawMessage `json:"rules"`
}

// NodeGroupPreview tells which nodes a rule tree matches right now.
type NodeGroupPreview struct {
	Count  int                    `json:"count"`
	Sample []NodeGroupPreviewNode `json:"sample"`
}

type NodeGroupPreviewNode struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Status      string  `json:"status"`
	Country     *string `json:"country"`
	ASN         *int64  `json:"asn"`
	NetworkType string  `json:"network_type"`
}

func (a *API) mountGroups(rt *httpx.Router) {
	route(rt, "GET", "/node-groups", auth.PermNodesRead, a.listGroups, httpx.Doc{Summary: "List node groups by slug",
		Tag: tagGroups, Query: []string{"q", "kind", "sort", "limit", "cursor"}, Sort: groupSorts.Values(), SortDefault: groupSorts.Default,
		Response: []NodeGroup{}})
	route(rt, "POST", "/node-groups", auth.PermGroupsWrite, a.createGroup, httpx.Doc{Summary: "Create a node group. A dynamic group is filled from its rules at once",
		Tag: tagGroups, Body: NodeGroupInput{}, Response: NodeGroup{}, Status: http.StatusCreated})
	route(rt, "POST", "/node-groups/preview", auth.PermGroupsWrite, a.previewGroup, httpx.Doc{Summary: "Count and sample the nodes a rule tree matches, without storing anything",
		Tag: tagGroups, Body: NodeGroupPreviewRequest{}, Response: NodeGroupPreview{}})
	route(rt, "GET", "/node-groups/{id}", auth.PermNodesRead, a.getGroup, httpx.Doc{Summary: "One node group", Tag: tagGroups, Response: NodeGroup{}})
	route(rt, "PATCH", "/node-groups/{id}", auth.PermGroupsWrite, a.updateGroup, httpx.Doc{Summary: "Change a node group. New rules are evaluated at once",
		Tag: tagGroups, Body: NodeGroupPatch{}, Response: NodeGroup{}})
	route(rt, "DELETE", "/node-groups/{id}", auth.PermGroupsWrite, a.deleteGroup, httpx.Doc{Summary: "Delete a node group that no policy and no plan uses",
		Tag: tagGroups, Status: http.StatusNoContent})
	members := []string{}
	for _, p := range nodeFilterParams {
		if p != "group" {
			members = append(members, p)
		}
	}
	route(rt, "GET", "/node-groups/{id}/members", auth.PermNodesRead, a.groupMembers, httpx.Doc{Summary: "Nodes of a group, with the filters and sort orders of the node list",
		Tag: tagGroups, Query: append(members, "sort", "limit", "cursor"), Sort: nodeSortValues, SortDefault: nodeSortDefault, Response: []contract.AdminNode{}})
}

const (
	groupMembersExpr  = `(SELECT count(*) FROM node_group_members m WHERE m.group_id = g.id)`
	groupPoliciesExpr = `(SELECT count(*) FROM node_policies p WHERE p.group_id = g.id)`
)

const groupCols = `SELECT g.id, g.slug::text, g.name, g.description, g.kind, g.rules, ` + groupMembersExpr + `, ` + groupPoliciesExpr + `, g.created_at, g.updated_at`

const groupSelect = groupCols + ` FROM node_groups g`

// groupSorts are the orders of GET /node-groups. The slug is unique: it is
// its own tie-breaker in practice, the ID keeps the cursor exact.
var groupSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"slug":       {Expr: "g.slug::text", Kind: httpx.KeyText},
		"name":       {Expr: "g.name", Kind: httpx.KeyText},
		"kind":       {Expr: "g.kind", Kind: httpx.KeyText},
		"members":    {Expr: groupMembersExpr, Kind: httpx.KeyInt},
		"policies":   {Expr: groupPoliciesExpr, Kind: httpx.KeyInt},
		"created_at": {Expr: "g.created_at", Kind: httpx.KeyTime},
		"updated_at": {Expr: "g.updated_at", Kind: httpx.KeyTime},
	},
	Default: "slug",
	ID:      "g.id",
	IDKind:  httpx.KeyUUID,
}

func scanGroup(row pgx.Row, extra ...any) (NodeGroup, error) {
	var (
		g                NodeGroup
		id               uuid.UUID
		raw              []byte
		created, updated time.Time
	)
	if err := row.Scan(append([]any{&id, &g.Slug, &g.Name, &g.Description, &g.Kind, &raw, &g.Members, &g.Policies, &created, &updated}, extra...)...); err != nil {
		return g, err
	}
	g.ID, g.CreatedAt, g.UpdatedAt = id.String(), contract.T(created), contract.T(updated)
	g.Rules = json.RawMessage("null")
	if g.Kind == "dynamic" && len(raw) > 0 {
		g.Rules = raw
	}
	return g, nil
}

func loadGroup(ctx context.Context, q auth.Querier, id uuid.UUID) (NodeGroup, error) {
	g, err := scanGroup(q.QueryRow(ctx, groupSelect+` WHERE g.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return g, httpx.NotFound("Node group")
	}
	return g, err
}

func (g NodeGroup) auditFields() map[string]any {
	return map[string]any{"name": g.Name, "description": g.Description, "rules": string(g.Rules), "members": g.Members}
}

// parseRules checks a rule tree and returns it in its stored form.
func parseRules(raw json.RawMessage) (rules.Rule, []byte, error) {
	if b := bytes.TrimSpace(raw); len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return rules.Rule{}, nil, httpx.Validation("A dynamic group needs rules.", httpx.Field(rules.Root, "is required"))
	}
	tree, err := rules.Parse(raw)
	if err != nil {
		return tree, nil, ruleProblem(err)
	}
	if _, _, err := rules.Compile(tree); err != nil {
		return tree, nil, ruleProblem(err)
	}
	stored, err := json.Marshal(tree)
	return tree, stored, err
}

func parseNodeIDs(in []string) ([]uuid.UUID, error) {
	if len(in) > maxStaticMembers {
		return nil, httpx.Validation("Too many nodes.", httpx.Field("node_ids", "at most "+strconv.Itoa(maxStaticMembers)+" nodes"))
	}
	seen := make(map[uuid.UUID]bool, len(in))
	out := make([]uuid.UUID, 0, len(in))
	for _, s := range in {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, httpx.Validation("A node ID is not valid.", httpx.Field("node_ids", "must contain UUIDs"))
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func (a *API) listGroups(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	term, kinds := q.String("q"), q.Enums("kind", groupKinds...)
	k := q.Keyset(groupSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if term != "" {
		c.add(`(g.name ILIKE ? ESCAPE '' OR g.slug::text ILIKE ? ESCAPE '')`, like(term), like(term))
	}
	if len(kinds) > 0 {
		c.add("g.kind = ANY(?)", kinds)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), groupCols+", "+k.Expr()+` FROM node_groups g`+c.where()+` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]NodeGroup, 0, limit)
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		g, err := scanGroup(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, g), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], uuid.MustParse(out[limit-1].ID))
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getGroup(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Node group")
	if err != nil {
		return err
	}
	g, err := loadGroup(r.Context(), pool, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, g, a.d.Meta())
}

func (a *API) createGroup(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in NodeGroupInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	if !slugRE.MatchString(in.Slug) {
		return httpx.Validation("The slug is not valid.", httpx.Field("slug", "has 2 to 63 characters of a-z, 0-9 and -, and does not start with -"))
	}
	var err error
	if in.Name, err = cleanText("name", in.Name, 1, 100); err != nil {
		return err
	}
	if in.Description, err = cleanText("description", in.Description, 0, 500); err != nil {
		return err
	}
	if in.Kind == "" {
		in.Kind = "static"
	}
	var (
		stored  = []byte(`{}`)
		members []uuid.UUID
	)
	switch in.Kind {
	case "dynamic":
		if len(in.NodeIDs) > 0 {
			return httpx.Validation("A dynamic group takes its members from its rules.", httpx.Field("node_ids", "must be empty for a dynamic group"))
		}
		if _, stored, err = parseRules(in.Rules); err != nil {
			return err
		}
	case "static":
		if b := bytes.TrimSpace(in.Rules); len(b) > 0 && !bytes.Equal(b, []byte("null")) {
			return httpx.Validation("A static group has no rules.", httpx.Field(rules.Root, "must be absent for a static group"))
		}
		if members, err = parseNodeIDs(in.NodeIDs); err != nil {
			return err
		}
	default:
		return httpx.Validation("The kind is not valid.", httpx.Field("kind", "must be static or dynamic"))
	}
	id := uuid.Must(uuid.NewV7())
	var out NodeGroup
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if _, err := tx.Exec(ctx, `INSERT INTO node_groups (id, slug, name, description, kind, rules, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, in.Slug, in.Name, in.Description, in.Kind, stored, auth.MustIdentity(r).UserID); err != nil {
			return err
		}
		if in.Kind == "dynamic" {
			if _, _, err := rules.Rematerialize(ctx, tx, id); err != nil {
				return ruleProblem(err)
			}
		} else if err := setStaticMembers(ctx, tx, id, members); err != nil {
			return err
		}
		if out, err = loadGroup(ctx, tx, id); err != nil {
			return err
		}
		details := out.auditFields()
		details["slug"], details["kind"] = out.Slug, out.Kind
		return auth.AuditRequest(ctx, tx, r, "node_group.create", "node_group", id.String(), details)
	})
	if isUniqueViolation(err) {
		return httpx.Conflict("A node group with the slug " + in.Slug + " exists already.")
	}
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

// setStaticMembers makes ids the static members of the group and bumps the
// plan of every node that entered or left.
func setStaticMembers(ctx context.Context, tx pgx.Tx, group uuid.UUID, ids []uuid.UUID) error {
	var known int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE id = ANY($1)`, ids).Scan(&known); err != nil {
		return err
	}
	if known != len(ids) {
		return httpx.Validation("Some nodes do not exist.", httpx.Field("node_ids", strconv.Itoa(len(ids)-known)+" of the IDs are not nodes"))
	}
	rows, err := tx.Query(ctx, `WITH gone AS (
			DELETE FROM node_group_members WHERE group_id = $1 AND NOT (node_id = ANY($2)) RETURNING node_id),
		came AS (
			INSERT INTO node_group_members (group_id, node_id, source) SELECT $1, id, 'static' FROM unnest($2::uuid[]) AS id
			ON CONFLICT (group_id, node_id) DO NOTHING RETURNING node_id)
		SELECT node_id FROM gone UNION ALL SELECT node_id FROM came`, group, ids)
	if err != nil {
		return err
	}
	changed, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	_, err = nodectl.BumpPlan(ctx, tx, changed...)
	return err
}

func (a *API) updateGroup(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Node group")
	if err != nil {
		return err
	}
	var in NodeGroupPatch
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
	var (
		stored  []byte
		members []uuid.UUID
	)
	if len(in.Rules) > 0 {
		if _, stored, err = parseRules(in.Rules); err != nil {
			return err
		}
	}
	if in.NodeIDs != nil {
		if members, err = parseNodeIDs(*in.NodeIDs); err != nil {
			return err
		}
	}
	var out NodeGroup
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		var kind string
		err := tx.QueryRow(ctx, `SELECT kind FROM node_groups WHERE id = $1 FOR UPDATE`, id).Scan(&kind)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Node group")
		}
		if err != nil {
			return err
		}
		if stored != nil && kind != "dynamic" {
			return httpx.Validation("A static group has no rules.", httpx.Field(rules.Root, "can only be set on a dynamic group"))
		}
		if in.NodeIDs != nil && kind != "static" {
			return httpx.Validation("A dynamic group takes its members from its rules.", httpx.Field("node_ids", "can only be set on a static group"))
		}
		before, err := loadGroup(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE node_groups SET name = COALESCE($2, name), description = COALESCE($3, description),
			rules = COALESCE($4, rules), updated_at = now() WHERE id = $1`, id, in.Name, in.Description, stored); err != nil {
			return err
		}
		if stored != nil {
			if _, _, err := rules.Rematerialize(ctx, tx, id); err != nil {
				return ruleProblem(err)
			}
		}
		if in.NodeIDs != nil {
			if err := setStaticMembers(ctx, tx, id, members); err != nil {
				return err
			}
		}
		if out, err = loadGroup(ctx, tx, id); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "node_group.update", "node_group", id.String(),
			map[string]any{"slug": out.Slug, "changes": auth.Diff(before.auditFields(), out.auditFields())})
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteGroup(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Node group")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := tx.QueryRow(ctx, `SELECT 1 FROM node_groups WHERE id = $1 FOR UPDATE`, id).Scan(new(int)); errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Node group")
		} else if err != nil {
			return err
		}
		g, err := loadGroup(ctx, tx, id)
		if err != nil {
			return err
		}
		// The schema would delete the policies of the group with it. That
		// would change limits of nodes without anyone having asked for it.
		if g.Policies > 0 {
			return httpx.Conflict(strconv.Itoa(g.Policies) + " policies are bound to this group. Delete them or bind them to another group first.")
		}
		var plan *string
		if err := tx.QueryRow(ctx, `SELECT min(name) FROM measurement_plans WHERE status <> 'archived' AND node_selector -> 'group_ids' ? $1`,
			id.String()).Scan(&plan); err != nil {
			return err
		}
		if plan != nil {
			return httpx.Conflict("The measurement plan " + *plan + " selects nodes by this group. Change the plan first.")
		}
		rows, err := tx.Query(ctx, `DELETE FROM node_group_members WHERE group_id = $1 RETURNING node_id`, id)
		if err != nil {
			return err
		}
		members, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		if _, err := nodectl.BumpPlan(ctx, tx, members...); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM node_groups WHERE id = $1`, id); err != nil {
			return err
		}
		details := g.auditFields()
		details["slug"], details["kind"] = g.Slug, g.Kind
		return auth.AuditRequest(ctx, tx, r, "node_group.delete", "node_group", id.String(), details)
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) groupMembers(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Node group")
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	f, s := parseNodeFilter(q), parseNodeSort(q)
	if err := q.Err(); err != nil {
		return err
	}
	if _, err := loadGroup(r.Context(), pool, id); err != nil {
		return err
	}
	f.groups = []uuid.UUID{id}
	page, next, err := a.nodePage(r.Context(), pool, f, s, cursor, limit)
	if err != nil {
		return err
	}
	var total *int64
	if cursor == "" {
		if total, err = nodeTotal(r.Context(), pool, f); err != nil {
			return err
		}
	}
	nodes := make([]*contract.AdminNode, len(page))
	for i := range page {
		nodes[i] = &page[i].AdminNode
	}
	if err := a.enrichLive(r.Context(), pool, nodes); err != nil {
		return err
	}
	return httpx.List(w, nodes, a.d.Meta(), httpx.NextPage(limit, next, total))
}

func (a *API) previewGroup(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	var in NodeGroupPreviewRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	tree, _, err := parseRules(in.Rules)
	if err != nil {
		return err
	}
	where, args, err := rules.Compile(tree)
	if err != nil {
		return ruleProblem(err)
	}
	out := NodeGroupPreview{Sample: []NodeGroupPreviewNode{}}
	if err := pool.QueryRow(r.Context(), `SELECT count(*) FROM nodes n WHERE `+where, args...).Scan(&out.Count); err != nil {
		return err
	}
	rows, err := pool.Query(r.Context(), `SELECT n.id::text, n.name, n.status, n.country::text, n.asn, n.network_type FROM nodes n WHERE `+where+
		` ORDER BY n.name LIMIT `+strconv.Itoa(previewSampleNodes), args...)
	if err != nil {
		return err
	}
	var n NodeGroupPreviewNode
	if _, err := pgx.ForEachRow(rows, []any{&n.ID, &n.Name, &n.Status, &n.Country, &n.ASN, &n.NetworkType}, func() error {
		out.Sample = append(out.Sample, n)
		n = NodeGroupPreviewNode{}
		return nil
	}); err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}
