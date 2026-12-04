package adminapi

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// PolicyTrace computes the effective policy settings of one node and names
// the policy that set each of them.
//
// A policy applies to a node when it is enabled and either has no group (it
// applies to every node) or the node is a member of its group. Per setting
// (top-level key of node_policies.settings) the policy with the highest
// priority wins. Between policies of the same priority the one bound to a
// group beats the one for all nodes, then the newer one wins.
//
// The result is sorted by setting. Settings no policy defines are not part
// of it: their value is the built-in default of whoever consumes them.
func PolicyTrace(ctx context.Context, q auth.Querier, nodeID uuid.UUID) ([]contract.PolicyTraceItem, error) {
	rows, err := q.Query(ctx, `SELECT p.id::text, p.name, p.priority, p.settings FROM node_policies p
		WHERE p.enabled AND (p.group_id IS NULL
			OR EXISTS (SELECT 1 FROM node_group_members m WHERE m.group_id = p.group_id AND m.node_id = $1))
		ORDER BY p.priority DESC, (p.group_id IS NOT NULL) DESC, p.created_at DESC, p.id DESC`, nodeID)
	if err != nil {
		return nil, fmt.Errorf("adminapi: policy trace: %w", err)
	}
	seen := map[string]bool{}
	items := []contract.PolicyTraceItem{}
	var (
		id, name string
		priority int
		raw      []byte
	)
	_, err = pgx.ForEachRow(rows, []any{&id, &name, &priority, &raw}, func() error {
		var settings map[string]json.RawMessage
		if err := json.Unmarshal(raw, &settings); err != nil {
			return nil // settings that are not an object define nothing
		}
		policyID := id
		for key, value := range settings {
			if seen[key] {
				continue
			}
			seen[key] = true
			items = append(items, contract.PolicyTraceItem{Setting: key, Value: value, PolicyID: &policyID, PolicyName: name, Priority: priority})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("adminapi: policy trace: %w", err)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Setting < items[j].Setting })
	return items, nil
}
