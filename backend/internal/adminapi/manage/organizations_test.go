package manage

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

func TestOrganizationModeration(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	analyst := e.signIn("analyst@example.org", auth.RoleAnalyst)
	op := e.signIn("operator@example.org", auth.RoleOperator)
	owner := e.signIn("owner@example.org", auth.RoleContributor)
	member := e.signIn("member@example.org", auth.RoleContributor)

	orgID, otherID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO organizations (id, slug, name, is_public) VALUES ($1, 'river-lab', 'River Lab', true), ($2, 'hill-club', 'Hill Club', false)`, orgID, otherID)
	exec(`INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, 'owner'), ($1, $3, 'member')`, orgID, owner.id, member.id)
	tokenID, nodeID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(`INSERT INTO enrollment_tokens (id, token_hash, label, organization_id, ownership, expires_at)
		VALUES ($1, 'h-org', 'lab', $2, 'community', $3)`, tokenID, orgID, time.Now().Add(24*time.Hour))
	exec(`INSERT INTO nodes (id, name, public_id, status, organization_id, plan_version) VALUES ($1, 'river-1', 'pub-river-1', 'online', $2, 'v0')`, nodeID, orgID)

	// List and search.
	all := list(analyst.must(200, "GET", "/organizations", nil))
	if len(all) != 2 {
		t.Fatalf("organizations: %v", all)
	}
	found := list(analyst.must(200, "GET", "/organizations?q=owner@example", nil))
	if len(found) != 1 {
		t.Fatalf("search by owner: %v", found)
	}
	o := found[0].(map[string]any)
	if o["name"] != "River Lab" || o["members"] != 2.0 || o["active_nodes"] != 1.0 || o["active_tokens"] != 1.0 ||
		o["owner"].(map[string]any)["name"] != "owner@example.org" {
		t.Fatalf("listed organization: %v", o)
	}
	detail := data(analyst.must(200, "GET", "/organizations/"+orgID.String(), nil))
	if len(detail["members_list"].([]any)) != 2 || len(detail["nodes"].([]any)) != 1 {
		t.Fatalf("detail: %v", detail)
	}
	analyst.must(404, "GET", "/organizations/"+uuid.NewString(), nil)

	// Analysts read, operators moderate.
	if status, _, _ := analyst.do("PATCH", "/organizations/"+orgID.String(), map[string]any{"is_public": false}); status != 403 {
		t.Errorf("analyst patch: %d", status)
	}
	if status, _, _ := op.do("PATCH", "/organizations/"+orgID.String(), map[string]any{"status": "suspended"}); status != 400 {
		t.Errorf("suspension without reason: %d", status)
	}
	if status, _, _ := op.do("PATCH", "/organizations/"+orgID.String(), map[string]any{"kind": "galaxy"}); status != 400 {
		t.Errorf("bad kind: %d", status)
	}
	sus := data(op.must(200, "PATCH", "/organizations/"+orgID.String(), map[string]any{"status": "suspended", "suspended_reason": "Spam in the name"}))
	if sus["status"] != "suspended" || sus["active_tokens"] != 0.0 || sus["suspended_reason"] != "Spam in the name" {
		t.Fatalf("suspended: %v", sus)
	}
	back := data(op.must(200, "PATCH", "/organizations/"+orgID.String(), map[string]any{"status": "active", "name": "River Lab e.V.", "kind": "enterprise"}))
	if back["status"] != "active" || back["suspended_reason"] != "" || back["name"] != "River Lab e.V." || back["kind"] != "enterprise" {
		t.Fatalf("reinstated: %v", back)
	}
	for _, action := range []string{"organization.suspend", "organization.reinstate"} {
		var n int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = $1 AND entity_id = $2`, action, orgID.String()).Scan(&n); err != nil || n != 1 {
			t.Errorf("audit %s: %d %v", action, n, err)
		}
	}

	// Delete with a reason: the node is retired and detached.
	if status, _, _ := op.do("DELETE", "/organizations/"+orgID.String(), map[string]any{"reason": ""}); status != 400 {
		t.Errorf("delete without reason: %d", status)
	}
	op.must(204, "DELETE", "/organizations/"+orgID.String(), map[string]any{"reason": "Asked by the owner"})
	var status string
	var org *uuid.UUID
	if err := e.pool.QueryRow(ctx, `SELECT status, organization_id FROM nodes WHERE id = $1`, nodeID).Scan(&status, &org); err != nil {
		t.Fatal(err)
	}
	if status != "retired" || org != nil {
		t.Fatalf("node after delete: %s %v", status, org)
	}
	op.must(404, "DELETE", "/organizations/"+orgID.String(), map[string]any{"reason": "again"})
}
