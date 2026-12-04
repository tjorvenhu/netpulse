package account

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// orgNode inserts a node of an organization without a personal owner.
func (e *env) orgNode(orgID, name, ipv4 string) uuid.UUID {
	e.t.Helper()
	id := e.node(nil, name, name+" box", "online", ipv4)
	e.exec(`UPDATE nodes SET organization_id = $2, city = 'Leipzig', country = 'DE' WHERE id = $1`, id, orgID)
	return id
}

func TestOrganizationLifecycle(t *testing.T) {
	e := newEnv(t, nil)
	aliceID := e.user("alice@example.org", "contributor")
	bobID := e.user("bob@example.org", "contributor")
	e.user("carol@example.org", "contributor")
	e.user("dave@example.org", "contributor")
	e.user("eve@example.org", "contributor")
	alice, bob, carol, dave, eve := e.login("alice@example.org"), e.login("bob@example.org"), e.login("carol@example.org"),
		e.login("dave@example.org"), e.login("eve@example.org")

	// Create: slug from the name, chosen slugs are checked.
	org := data(alice.must(201, "POST", "/me/organizations", map[string]any{"name": "  Leipzig   Mesh "}))
	if org["slug"] != "leipzig-mesh" || org["name"] != "Leipzig Mesh" || org["role"] != "owner" || org["members"] != 1.0 ||
		org["is_public"] != false || org["status"] != "active" || org["kind"] != "community" {
		t.Fatalf("created: %v", org)
	}
	orgID := org["id"].(string)
	base := "/me/organizations/" + orgID
	for name, body := range map[string]any{
		"short name":    map[string]any{"name": "x"},
		"reserved slug": map[string]any{"name": "Admins", "slug": "admin"},
		"bad slug":      map[string]any{"name": "Admins", "slug": "Bad Slug"},
	} {
		if rec, out := alice.do("POST", "/me/organizations", body); rec.Code != 400 || problemCode(out) != "validation" {
			t.Errorf("%s: %d %v", name, rec.Code, out)
		}
	}
	if rec, _ := bob.do("POST", "/me/organizations", map[string]any{"name": "Other", "slug": "leipzig-mesh"}); rec.Code != 409 {
		t.Errorf("taken slug: %d", rec.Code)
	}
	second := data(bob.must(201, "POST", "/me/organizations", map[string]any{"name": "Leipzig Mesh"}))
	if s := second["slug"].(string); !strings.HasPrefix(s, "leipzig-mesh-") {
		t.Errorf("second slug from the same name: %q", s)
	}
	if l := list(alice.must(200, "GET", "/me/organizations", nil)); len(l) != 1 {
		t.Fatalf("alice's organizations: %v", l)
	}

	// Strangers do not see it.
	for _, p := range []string{base, base + "/nodes", base + "/enrollment-tokens"} {
		if rec, _ := eve.do("GET", p, nil); rec.Code != 404 {
			t.Errorf("stranger GET %s: %d", p, rec.Code)
		}
	}

	// Invitations: a mail with the page, accept and decline.
	inv := data(alice.must(201, "POST", base+"/invitations", map[string]any{"email": "Bob@Example.org"}))
	if inv["email"] != "bob@example.org" || inv["role"] != "member" {
		t.Fatalf("invitation: %v", inv)
	}
	mails := e.mailsTo("bob@example.org")
	if len(mails) != 1 || !strings.Contains(mails[0].Text, testOrigin+"/account/organizations") || !strings.Contains(mails[0].Text, "Leipzig Mesh") {
		t.Fatalf("invitation mail: %+v", mails)
	}
	alice.must(201, "POST", base+"/invitations", map[string]any{"email": "carol@example.org"})
	if rec, _ := alice.do("POST", base+"/invitations", map[string]any{"email": "alice@example.org"}); rec.Code != 409 {
		t.Errorf("inviting a member: %d", rec.Code)
	}
	if rec, _ := alice.do("POST", base+"/invitations", map[string]any{"email": "x@example.org", "role": "owner"}); rec.Code != 400 {
		t.Errorf("owner invitation: %d", rec.Code)
	}
	detail := data(alice.must(200, "GET", base, nil))
	if invs := detail["invitations"].([]any); len(invs) != 2 {
		t.Fatalf("open invitations: %v", invs)
	}
	mine := list(bob.must(200, "GET", "/me/organization-invitations", nil))
	if len(mine) != 1 || mine[0].(map[string]any)["organization"].(map[string]any)["name"] != "Leipzig Mesh" {
		t.Fatalf("bob's invitations: %v", mine)
	}
	if rec, _ := eve.do("POST", "/me/organization-invitations/"+inv["id"].(string)+"/accept", nil); rec.Code != 404 {
		t.Errorf("accepting someone else's invitation: %d", rec.Code)
	}
	joined := data(bob.must(200, "POST", "/me/organization-invitations/"+inv["id"].(string)+"/accept", nil))
	if joined["role"] != "member" || joined["members"] != 2.0 {
		t.Fatalf("joined: %v", joined)
	}
	if rec, _ := bob.do("POST", "/me/organization-invitations/"+inv["id"].(string)+"/accept", nil); rec.Code != 404 {
		t.Errorf("accepting twice: %d", rec.Code)
	}
	carolInv := list(carol.must(200, "GET", "/me/organization-invitations", nil))[0].(map[string]any)
	carol.must(204, "POST", "/me/organization-invitations/"+carolInv["id"].(string)+"/decline", nil)
	if l := list(carol.must(200, "GET", "/me/organization-invitations", nil)); len(l) != 0 {
		t.Errorf("declined invitation still open: %v", l)
	}

	// A member sees the organization but manages nothing.
	detail = data(bob.must(200, "GET", base, nil))
	if detail["role"] != "member" || len(detail["members_list"].([]any)) != 2 || len(detail["invitations"].([]any)) != 0 {
		t.Fatalf("member view: %v", detail)
	}
	for _, c := range []struct{ method, path string }{
		{"PATCH", base}, {"POST", base + "/invitations"}, {"GET", base + "/enrollment-tokens"},
		{"POST", base + "/enrollment-tokens"}, {"DELETE", base + "/members/" + aliceID.String()},
	} {
		body := map[string]any{"name": "Taken Over", "email": "x@example.org", "label": "x"}
		if rec, out := bob.do(c.method, c.path, body); rec.Code != 403 {
			t.Errorf("member %s %s: %d %v", c.method, c.path, rec.Code, out)
		}
	}

	// Roles: the owner makes bob admin. An admin invites members, not admins,
	// and cannot touch the owner.
	if m := data(alice.must(200, "PATCH", base+"/members/"+bobID.String(), map[string]any{"role": "admin"})); m["role"] != "admin" {
		t.Fatalf("promoted: %v", m)
	}
	if rec, _ := alice.do("PATCH", base+"/members/"+aliceID.String(), map[string]any{"role": "member"}); rec.Code != 409 {
		t.Errorf("owner demoting itself: %d", rec.Code)
	}
	if rec, _ := bob.do("POST", base+"/invitations", map[string]any{"email": "dave@example.org", "role": "admin"}); rec.Code != 403 {
		t.Errorf("admin inviting an admin: %d", rec.Code)
	}
	daveInv := data(bob.must(201, "POST", base+"/invitations", map[string]any{"email": "dave@example.org"}))
	dave.must(200, "POST", "/me/organization-invitations/"+daveInv["id"].(string)+"/accept", nil)
	if rec, _ := bob.do("DELETE", base+"/members/"+aliceID.String(), nil); rec.Code != 403 {
		t.Errorf("admin removing the owner: %d", rec.Code)
	}
	var daveUser string
	for _, m := range data(alice.must(200, "GET", base, nil))["members_list"].([]any) {
		if mm := m.(map[string]any); mm["email"] == "dave@example.org" {
			daveUser = mm["user_id"].(string)
		}
	}
	bob.must(204, "DELETE", base+"/members/"+daveUser, nil)
	if rec, _ := dave.do("GET", base, nil); rec.Code != 404 {
		t.Errorf("removed member still sees the organization: %d", rec.Code)
	}

	// Patch: name and the public flag, written to the audit log.
	patched := data(bob.must(200, "PATCH", base, map[string]any{"name": "Leipzig Mesh e.V.", "is_public": true}))
	if patched["name"] != "Leipzig Mesh e.V." || patched["is_public"] != true {
		t.Fatalf("patched: %v", patched)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'organization.update' AND entity_id = $1`, orgID); n != 1 {
		t.Errorf("update audit rows: %d", n)
	}

	// Leaving: not the owner.
	if rec, _ := alice.do("POST", base+"/leave", nil); rec.Code != 409 {
		t.Errorf("owner leaving: %d", rec.Code)
	}

	// Transfer: password first, then bob owns it and alice is admin.
	if rec, out := alice.do("POST", base+"/transfer", map[string]any{"user_id": bobID.String(), "password": "wrong"}); rec.Code != 400 || problemFields(out) != "password" {
		t.Errorf("transfer with a wrong password: %d %v", rec.Code, out)
	}
	if rec, _ := alice.do("POST", base+"/transfer", map[string]any{"user_id": uuid.NewString(), "password": testPassword}); rec.Code != 400 {
		t.Errorf("transfer to a stranger: %d", rec.Code)
	}
	if o := data(alice.must(200, "POST", base+"/transfer", map[string]any{"user_id": bobID.String(), "password": testPassword})); o["role"] != "admin" {
		t.Fatalf("after transfer: %v", o)
	}
	if n := e.count(`SELECT count(*) FROM organization_members WHERE organization_id = $1 AND role = 'owner' AND user_id = $2`, orgID, bobID); n != 1 {
		t.Fatal("bob is not the owner")
	}
	alice.must(204, "POST", base+"/leave", nil)
	if l := list(alice.must(200, "GET", "/me/organizations", nil)); len(l) != 0 {
		t.Errorf("alice after leaving: %v", l)
	}

	// Delete: the owner with the password.
	if rec, _ := bob.do("DELETE", base, map[string]any{"password": "wrong"}); rec.Code != 400 {
		t.Errorf("delete with a wrong password: %d", rec.Code)
	}
	bob.must(204, "DELETE", base, map[string]any{"password": testPassword})
	if n := e.count(`SELECT count(*) FROM organizations WHERE id = $1`, orgID); n != 0 {
		t.Fatal("organization still there")
	}
	for _, action := range []string{"organization.create", "organization.invite", "organization.invitation_accept", "organization.invitation_decline",
		"organization.member_role", "organization.member_remove", "organization.transfer", "organization.leave", "organization.delete"} {
		if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = $1`, action); n == 0 {
			t.Errorf("no audit row %s", action)
		}
	}
	// No secret of the session or the tokens in any answer.
	for _, c := range []*client{alice, bob, carol, dave, eve} {
		if strings.Contains(c.seen.String(), "password_hash") {
			t.Error("an answer contains a password hash column")
		}
	}
}

func TestOrganizationNodesAndTokens(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	e.user("bob@example.org", "contributor")
	alice, bob := e.login("alice@example.org"), e.login("bob@example.org")
	orgID := data(alice.must(201, "POST", "/me/organizations", map[string]any{"name": "Campus Probes", "slug": "campus-probes"}))["id"].(string)
	base := "/me/organizations/" + orgID
	inv := data(alice.must(201, "POST", base+"/invitations", map[string]any{"email": "bob@example.org"}))
	bob.must(200, "POST", "/me/organization-invitations/"+inv["id"].(string)+"/accept", nil)

	// Tokens: owner and admins create them, pending trust, bounded expiry.
	now := e.clock.Now()
	for name, body := range map[string]any{
		"far expiry":  map[string]any{"label": "lab", "expires_at": now.Add(31 * 24 * time.Hour)},
		"past expiry": map[string]any{"label": "lab", "expires_at": now.Add(-time.Hour)},
		"zero uses":   map[string]any{"label": "lab", "max_uses": 0},
		"no label":    map[string]any{"label": ""},
	} {
		if rec, out := alice.do("POST", base+"/enrollment-tokens", body); rec.Code != 400 {
			t.Errorf("%s: %d %v", name, rec.Code, out)
		}
	}
	tok := data(alice.must(201, "POST", base+"/enrollment-tokens", map[string]any{"label": "lab", "max_uses": 3}))
	secret, _ := tok["token"].(string)
	if secret == "" || tok["state"] != "active" || tok["uses"] != 0.0 || tok["expires_at"] == nil {
		t.Fatalf("token: %v", tok)
	}
	if n := e.count(`SELECT count(*) FROM enrollment_tokens WHERE id = $1 AND organization_id = $2 AND owner_user_id IS NULL
		AND NOT auto_approve AND token_hash <> $3 AND expires_at <= $4`, tok["id"], orgID, secret, now.Add(8*24*time.Hour)); n != 1 {
		t.Fatal("stored token is not an organization token with pending trust and default expiry")
	}
	tokens := list(alice.must(200, "GET", base+"/enrollment-tokens", nil))
	if len(tokens) != 1 || tokens[0].(map[string]any)["token"] != nil {
		t.Fatalf("token list: %v", tokens)
	}
	alice.must(204, "DELETE", base+"/enrollment-tokens/"+tok["id"].(string), nil)
	if st := list(alice.must(200, "GET", base+"/enrollment-tokens", nil))[0].(map[string]any)["state"]; st != "revoked" {
		t.Errorf("state after revoke: %v", st)
	}
	if rec, _ := alice.do("DELETE", base+"/enrollment-tokens/"+tok["id"].(string), nil); rec.Code != 404 {
		t.Errorf("revoking twice: %d", rec.Code)
	}

	// Nodes: members see them without addresses; owner and admins retire.
	nodeA := e.orgNode(orgID, "campus-a", "192.0.2.41")
	nodeB := e.orgNode(orgID, "campus-b", "192.0.2.42")
	other := e.node(nil, "elsewhere", "elsewhere", "online", "192.0.2.43")
	nodes := list(bob.must(200, "GET", base+"/nodes", nil))
	if len(nodes) != 2 || nodes[0].(map[string]any)["city"] != "Leipzig" {
		t.Fatalf("nodes: %v", nodes)
	}
	if strings.Contains(bob.seen.String(), "192.0.2.4") {
		t.Error("an address of a node reached a member")
	}
	if rec, _ := bob.do("DELETE", base+"/nodes/"+nodeA.String(), nil); rec.Code != 403 {
		t.Errorf("member retiring a node: %d", rec.Code)
	}
	if rec, _ := alice.do("DELETE", base+"/nodes/"+other.String(), nil); rec.Code != 404 {
		t.Errorf("retiring a node of no organization: %d", rec.Code)
	}
	alice.must(204, "DELETE", base+"/nodes/"+nodeA.String(), nil)
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND status = 'retired'`, nodeA); n != 1 {
		t.Fatal("node not retired")
	}

	// Public listing only after opting in, and not while suspended.
	if l := list(e.anonymous().must(200, "GET", "/organizations", nil)); len(l) != 0 {
		t.Fatalf("private organization listed: %v", l)
	}
	e.anonymous().must(404, "GET", "/organizations/campus-probes", nil)
	alice.must(200, "PATCH", base, map[string]any{"is_public": true})
	pub := data(e.anonymous().must(200, "GET", "/organizations/campus-probes", nil))
	if pub["name"] != "Campus Probes" || pub["active_nodes"] != 1.0 || pub["id"] != nil {
		t.Fatalf("public organization: %v", pub)
	}
	e.exec(`UPDATE organizations SET status = 'suspended' WHERE id = $1`, orgID)
	e.anonymous().must(404, "GET", "/organizations/campus-probes", nil)
	if rec, _ := alice.do("POST", base+"/enrollment-tokens", map[string]any{"label": "lab"}); rec.Code != 409 {
		t.Errorf("token while suspended: %d", rec.Code)
	}
	if rec, _ := alice.do("POST", base+"/invitations", map[string]any{"email": "x@example.org"}); rec.Code != 409 {
		t.Errorf("invitation while suspended: %d", rec.Code)
	}
	e.exec(`UPDATE organizations SET status = 'active' WHERE id = $1`, orgID)

	// Deleting the organization retires the remaining node and detaches both.
	alice.must(204, "DELETE", base, map[string]any{"password": testPassword})
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = ANY($1) AND organization_id IS NULL AND status = 'retired'`,
		[]uuid.UUID{nodeA, nodeB}); n != 2 {
		t.Fatalf("nodes after deleting the organization: %d retired and detached", n)
	}
	if n := e.count(`SELECT count(*) FROM enrollment_tokens WHERE organization_id = $1`, orgID); n != 0 {
		t.Fatal("tokens outlived the organization")
	}
}

func TestDeleteAccountWithOrganizations(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	bobID := e.user("bob@example.org", "contributor")
	alice, bob := e.login("alice@example.org"), e.login("bob@example.org")
	shared := data(alice.must(201, "POST", "/me/organizations", map[string]any{"name": "Shared"}))["id"].(string)
	solo := data(alice.must(201, "POST", "/me/organizations", map[string]any{"name": "Solo"}))["id"].(string)
	inv := data(alice.must(201, "POST", "/me/organizations/"+shared+"/invitations", map[string]any{"email": "bob@example.org"}))
	bob.must(200, "POST", "/me/organization-invitations/"+inv["id"].(string)+"/accept", nil)
	alice.must(201, "POST", "/me/organizations/"+solo+"/invitations", map[string]any{"email": "nobody@example.org"})
	soloNode := e.orgNode(solo, "solo-node", "192.0.2.50")

	// Owner of an organization with other members: refused.
	if rec, out := alice.do("DELETE", "/me", map[string]any{"password": testPassword}); rec.Code != 409 {
		t.Fatalf("deleting the owner of a shared organization: %d %v", rec.Code, out)
	}
	alice.must(200, "POST", "/me/organizations/"+shared+"/transfer", map[string]any{"user_id": bobID.String(), "password": testPassword})
	alice.must(200, "DELETE", "/me", map[string]any{"password": testPassword, "immediately": true})

	if n := e.count(`SELECT count(*) FROM organizations WHERE id = $1`, solo); n != 0 {
		t.Error("the organization alice was alone in survived")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND status = 'retired' AND organization_id IS NULL`, soloNode); n != 1 {
		t.Error("the node of the deleted organization is not retired")
	}
	if n := e.count(`SELECT count(*) FROM organization_members WHERE organization_id = $1`, shared); n != 1 {
		t.Error("alice is still a member of the shared organization")
	}
	if n := e.count(`SELECT count(*) FROM organization_invitations WHERE email = 'nobody@example.org'`); n != 0 {
		t.Error("an invitation of the deleted organization is left")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE details::text ILIKE '%alice@example.org%'`); n != 0 {
		t.Errorf("%d audit rows still name the deleted account", n)
	}
}
