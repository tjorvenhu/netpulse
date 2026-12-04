package account

import (
	"context"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
)

var (
	cancelLink = regexp.MustCompile(`/account/cancel-deletion\?token=([A-Za-z0-9_-]+)`)
	mailedCode = regexp.MustCompile(`code is: ([a-z2-7]{5}-[a-z2-7]{5})`)
)

// lastMail returns the newest mail to addr whose subject contains want.
func (e *env) lastMail(addr, want string) auth.Message {
	e.t.Helper()
	mails := e.mailsTo(addr)
	for i := len(mails) - 1; i >= 0; i-- {
		if strings.Contains(mails[i].Subject, want) {
			return mails[i]
		}
	}
	e.t.Fatalf("no mail to %s with %q in the subject (%d mails)", addr, want, len(mails))
	return auth.Message{}
}

func TestDeleteAccountScheduled(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	aliceID := e.user("alice@example.org", auth.RoleContributor)
	a := e.login("alice@example.org")
	plain, n1 := e.populate(a, aliceID, "alice", "DE-FRA-RES-001", "192.0.2.10", "hooks.example.com")
	n2 := e.node(&aliceID, "DE-FRA-RES-002", "attic", "retired", "192.0.2.11")

	opts := data(a.must(200, "GET", "/me/deletion", nil))
	if opts["allowed"] != true || opts["grace_days"] != float64(14) || opts["has_password"] != true || opts["active_nodes"] != float64(1) || opts["owned_nodes"] != float64(2) {
		t.Fatalf("options: %v", opts)
	}

	out := data(a.must(200, "DELETE", "/me", map[string]any{"password": testPassword, "erase_measurements": true}))
	want := e.clock.Now().Add(14 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if out["status"] != "scheduled" || out["scheduled_at"] != want || out["nodes_paused"] != float64(1) {
		t.Fatalf("scheduled: %v (want %s)", out, want)
	}
	// Signed out everywhere, API keys stop, the node pauses, the account stays.
	if rec, _ := a.do("GET", "/me/api-keys", nil); rec.Code != 401 {
		t.Errorf("the session survived: %d", rec.Code)
	}
	if _, err := e.svc.AuthenticateAPIKey(ctx, plain); err == nil {
		t.Error("an API key of an account pending deletion works")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND paused AND paused_reason = $2`, n1, datarights.PauseReason); n != 1 {
		t.Error("the node was not paused")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND status = 'retired' AND NOT paused`, n2); n != 1 {
		t.Error("the retired node was touched")
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1 AND deletion_erase_measurements`, aliceID); n != 1 {
		t.Error("the account is gone or lost its erase choice")
	}
	mail := e.lastMail("alice@example.org", "will be deleted on")
	if !cancelLink.MatchString(mail.Text) || !strings.Contains(mail.Text, "stored measurements of your nodes") {
		t.Errorf("confirmation mail: %s", mail.Text)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'account.deletion_requested' AND actor_id = $1`, aliceID); n != 1 {
		t.Error("no audit row of the request")
	}

	// Signing in again cancels it.
	if _, err := e.svc.Login(ctx, auth.LoginInput{Email: "alice@example.org", Password: testPassword, Scope: auth.ScopeWeb,
		IP: netip.MustParseAddr("198.51.100.20"), RateKey: "x"}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1 AND deletion_scheduled_at IS NULL AND NOT deletion_erase_measurements`, aliceID); n != 1 {
		t.Error("signing in did not cancel the deletion")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND NOT paused`, n1); n != 1 {
		t.Error("the node did not resume")
	}
	if _, err := e.svc.AuthenticateAPIKey(ctx, plain); err != nil {
		t.Errorf("the API key does not work again: %v", err)
	}
	e.lastMail("alice@example.org", "deletion cancelled")
	// The link of the first mail is dead now.
	token := cancelLink.FindStringSubmatch(mail.Text)[1]
	if rec, out := e.anonymous().do("POST", "/account/deletion/cancel", map[string]any{"token": token}); rec.Code != 400 {
		t.Errorf("a link of a cancelled deletion: %d %v", rec.Code, out)
	}
}

func TestCancelDeletionLink(t *testing.T) {
	e := newEnv(t, nil)
	bobID := e.user("bob@example.org", auth.RoleContributor)
	b := e.login("bob@example.org")
	b.must(200, "DELETE", "/me", map[string]any{"password": testPassword})
	token := cancelLink.FindStringSubmatch(e.lastMail("bob@example.org", "will be deleted").Text)[1]

	anon := e.anonymous()
	if rec, out := anon.do("POST", "/account/deletion/cancel", map[string]any{"token": "nope"}); rec.Code != 400 || problemFields(out) != "token" {
		t.Errorf("wrong token: %d %v", rec.Code, out)
	}
	out := data(anon.must(200, "POST", "/account/deletion/cancel", map[string]any{"token": token}))
	if out["status"] != "cancelled" {
		t.Fatalf("cancel: %v", out)
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1 AND deletion_requested_at IS NULL`, bobID); n != 1 {
		t.Error("the link did not cancel")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'account.deletion_cancelled' AND details->>'by' = 'link' AND actor_label = 'bob@example.org'`); n != 1 {
		t.Error("no audit row of the cancellation")
	}
	e.lastMail("bob@example.org", "deletion cancelled")
	if rec, _ := anon.do("POST", "/account/deletion/cancel", map[string]any{"token": token}); rec.Code != 400 {
		t.Errorf("the link worked twice: %d", rec.Code)
	}
}

// An account without a password confirms with a mailed code.
func TestDeletePasskeyOnlyAccount(t *testing.T) {
	e := newEnv(t, nil)
	id := e.user("pat@example.org", auth.RoleContributor)
	p := e.login("pat@example.org")
	// As if the account had only passkeys: the session stays, the password goes.
	e.exec(`UPDATE users SET password_hash = NULL WHERE id = $1`, id)
	if opts := data(p.must(200, "GET", "/me/deletion", nil)); opts["has_password"] != false {
		t.Fatalf("options: %v", opts)
	}
	if rec, out := p.do("DELETE", "/me", map[string]any{"password": "anything"}); rec.Code != 400 || problemFields(out) != "password" ||
		!strings.Contains(out["detail"].(string), "no password") {
		t.Fatalf("password of an account without one: %d %v", rec.Code, out)
	}
	if out := data(p.must(202, "POST", "/me/deletion/code", nil)); out["status"] != "code_sent" {
		t.Fatalf("code: %v", out)
	}
	first := mailedCode.FindStringSubmatch(e.lastMail("pat@example.org", "confirmation code").Text)
	if first == nil {
		t.Fatal("no code in the mail")
	}
	if rec, out := p.do("DELETE", "/me", map[string]any{"code": "aaaaa-bbbbb"}); rec.Code != 400 || problemFields(out) != "code" {
		t.Fatalf("wrong code: %d %v", rec.Code, out)
	}
	// A new code replaces the open one. Three mails per 10 minutes.
	p.must(202, "POST", "/me/deletion/code", nil)
	p.must(202, "POST", "/me/deletion/code", nil)
	if rec, _ := p.do("POST", "/me/deletion/code", nil); rec.Code != 429 {
		t.Errorf("fourth code mail: %d", rec.Code)
	}
	if rec, _ := p.do("DELETE", "/me", map[string]any{"code": first[1]}); rec.Code != 400 {
		t.Errorf("a replaced code works: %d", rec.Code)
	}
	m := mailedCode.FindStringSubmatch(e.lastMail("pat@example.org", "confirmation code").Text)
	// Typed in capitals and without the dash it is the same code.
	code := strings.ToUpper(strings.ReplaceAll(m[1], "-", ""))
	if out := data(p.must(200, "DELETE", "/me", map[string]any{"code": code})); out["status"] != "scheduled" {
		t.Fatalf("delete with code: %v", out)
	}
	if n := e.count(`SELECT count(*) FROM user_tokens WHERE user_id = $1 AND purpose = 'step_up' AND used_at IS NULL`, id); n != 0 {
		t.Error("the code can be used again")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'account.delete_failed' AND actor_id = $1`, id); n != 3 {
		t.Errorf("failed attempts audited: %d", n)
	}
}

func TestOwnErasures(t *testing.T) {
	e := newEnv(t, nil)
	aliceID := e.user("alice@example.org", auth.RoleContributor)
	e.user("bob@example.org", auth.RoleContributor)
	a, b := e.login("alice@example.org"), e.login("bob@example.org")
	n1 := e.node(&aliceID, "DE-FRA-RES-001", "box", "online", "192.0.2.10")

	out := data(a.must(202, "POST", "/me/nodes/"+n1.String()+"/erase-measurements", nil))
	if out["kind"] != "node" || out["node_id"] != n1.String() || out["origin"] != "owner" || out["status"] != "pending" ||
		out["requested_by"] != nil || out["cutoff"] == nil {
		t.Fatalf("erasure: %v", out)
	}
	again := data(a.must(202, "POST", "/me/nodes/"+n1.String()+"/erase-measurements", nil))
	if again["id"] != out["id"] {
		t.Error("a second request made a second erasure")
	}
	if l := list(a.must(200, "GET", "/me/erasures", nil)); len(l) != 1 {
		t.Errorf("own erasures: %v", l)
	}
	if rec, _ := b.do("POST", "/me/nodes/"+n1.String()+"/erase-measurements", nil); rec.Code != 404 {
		t.Errorf("foreign node: %d", rec.Code)
	}
	if l := list(b.must(200, "GET", "/me/erasures", nil)); len(l) != 0 {
		t.Errorf("bob sees alice's erasures: %v", l)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'measurements.erase_requested' AND actor_id = $1 AND entity_id = $2`, aliceID, n1.String()); n != 1 {
		t.Errorf("audit rows: %d", n)
	}
}
