package rules

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

// Errors of Rematerialize.
var (
	ErrGroupNotFound = errors.New("rules: node group not found")
	ErrNotDynamic    = errors.New("rules: node group is not dynamic")
)

// Rematerialize rewrites the rule members of a dynamic group in
// node_group_members: nodes that match the rules now are added with source
// "rule", rule members that no longer match are removed. Static members stay.
// The plan version of every node that entered or left is bumped, because
// policies and plans select nodes by group.
//
// Run it in the transaction that created the group or changed its rules.
func Rematerialize(ctx context.Context, q auth.Querier, groupID uuid.UUID) (added, removed int, err error) {
	return rematerialize(ctx, q, groupID, nil)
}

func rematerialize(ctx context.Context, q auth.Querier, groupID uuid.UUID, only []uuid.UUID) (added, removed int, err error) {
	var kind string
	var raw []byte
	// The row lock serializes concurrent runs for the same group.
	err = q.QueryRow(ctx, `SELECT kind, rules FROM node_groups WHERE id = $1 FOR UPDATE`, groupID).Scan(&kind, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, ErrGroupNotFound
	}
	if err != nil {
		return 0, 0, fmt.Errorf("rules: load group: %w", err)
	}
	if kind != "dynamic" {
		return 0, 0, ErrNotDynamic
	}
	tree, err := Parse(raw)
	if err != nil {
		return 0, 0, fmt.Errorf("rules: group %s: %w", groupID, err)
	}
	cond, args, err := CompileAt(tree, 2)
	if err != nil {
		return 0, 0, fmt.Errorf("rules: group %s: %w", groupID, err)
	}
	args = append([]any{groupID}, args...)
	scopeNodes, scopeMembers := "", ""
	if only != nil {
		args = append(args, only)
		p := "$" + strconv.Itoa(len(args)) + "::uuid[]"
		scopeNodes, scopeMembers = " AND n.id = ANY("+p+")", " AND m.node_id = ANY("+p+")"
	}
	var in, out []uuid.UUID
	err = q.QueryRow(ctx, `WITH want AS (SELECT n.id FROM nodes n WHERE (`+cond+`)`+scopeNodes+`),
		del AS (DELETE FROM node_group_members m WHERE m.group_id = $1 AND m.source = 'rule'`+scopeMembers+`
			AND NOT EXISTS (SELECT 1 FROM want w WHERE w.id = m.node_id) RETURNING m.node_id),
		ins AS (INSERT INTO node_group_members (group_id, node_id, source) SELECT $1, w.id, 'rule' FROM want w
			ON CONFLICT (group_id, node_id) DO NOTHING RETURNING node_id)
		SELECT COALESCE((SELECT array_agg(node_id) FROM ins), '{}'), COALESCE((SELECT array_agg(node_id) FROM del), '{}')`, args...).Scan(&in, &out)
	if err != nil {
		return 0, 0, fmt.Errorf("rules: rewrite members of group %s: %w", groupID, err)
	}
	if _, err := nodectl.BumpPlan(ctx, q, append(append([]uuid.UUID(nil), in...), out...)...); err != nil {
		return 0, 0, err
	}
	return len(in), len(out), nil
}

// Result is the outcome of RematerializeAll.
type Result struct {
	Groups  int
	Added   int
	Removed int
}

func dynamicGroups(ctx context.Context, q auth.Querier) ([]uuid.UUID, error) {
	rows, err := q.Query(ctx, `SELECT id FROM node_groups WHERE kind = 'dynamic' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("rules: list dynamic groups: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("rules: list dynamic groups: %w", err)
	}
	return ids, nil
}

// RematerializeAll rewrites the members of every dynamic group, one
// transaction per group. The scheduler calls it before a run, so that nodes
// whose country, network, tags or version changed are in the right groups. A
// group whose stored rules do not compile is skipped and reported in err;
// the other groups are still processed.
func RematerializeAll(ctx context.Context, pool *pgxpool.Pool) (Result, error) {
	var res Result
	if pool == nil {
		return res, errors.New("rules: no database")
	}
	ids, err := dynamicGroups(ctx, pool)
	if err != nil {
		return res, err
	}
	var errs []error
	for _, id := range ids {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			added, removed, err := Rematerialize(ctx, tx, id)
			if err != nil {
				return err
			}
			res.Added += added
			res.Removed += removed
			return nil
		})
		switch {
		case errors.Is(err, ErrGroupNotFound), errors.Is(err, ErrNotDynamic):
			// Deleted or changed since the list was read.
		case err != nil:
			errs = append(errs, err)
		default:
			res.Groups++
		}
	}
	return res, errors.Join(errs...)
}

// RematerializeNodes re-evaluates every dynamic group for the given nodes
// only. Use it in the transaction that changed a rule field of those nodes
// (tags, role, location, trust level). It returns the number of membership
// changes.
func RematerializeNodes(ctx context.Context, q auth.Querier, nodeIDs ...uuid.UUID) (changed int, err error) {
	if len(nodeIDs) == 0 {
		return 0, nil
	}
	ids, err := dynamicGroups(ctx, q)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		added, removed, err := rematerialize(ctx, q, id, nodeIDs)
		var ve *Error
		if errors.As(err, &ve) {
			// A stored rule that no longer compiles must not block node
			// actions. RematerializeAll reports it.
			continue
		}
		if err != nil {
			return changed, err
		}
		changed += added + removed
	}
	return changed, nil
}
