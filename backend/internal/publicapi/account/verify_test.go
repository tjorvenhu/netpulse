package account

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/notify"
)

// fakeVerifier stands in for the notify engine: email channels get a code,
// the others a test message that fails for the URL "fail".
type fakeVerifier struct {
	e    *env
	mu   sync.Mutex
	sent []uuid.UUID
}

func (f *fakeVerifier) Verify(ctx context.Context, id uuid.UUID) (string, error) {
	f.mu.Lock()
	f.sent = append(f.sent, id)
	f.mu.Unlock()
	var kind string
	if err := f.e.pool.QueryRow(ctx, `SELECT kind FROM notification_channels WHERE id = $1`, id).Scan(&kind); err != nil {
		return "", err
	}
	if kind == "email" {
		return "code", nil
	}
	if _, err := f.e.pool.Exec(ctx, `UPDATE notification_channels SET verified_at = $2 WHERE id = $1`, id, time.Now()); err != nil {
		return "", err
	}
	return "test", nil
}

func (f *fakeVerifier) ConfirmChannel(ctx context.Context, id uuid.UUID, code string) error {
	if code != "12345678" {
		return notify.ErrVerification
	}
	_, err := f.e.pool.Exec(ctx, `UPDATE notification_channels SET verified_at = $2 WHERE id = $1`, id, time.Now())
	return err
}

func TestVerifyOwnChannel(t *testing.T) {
	fv := &fakeVerifier{}
	e := newEnv(t, func(d *Deps) { d.Verifier = fv })
	fv.e = e
	e.user("alice@example.org", "contributor")
	e.user("bob@example.org", "contributor")
	alice, bob := e.login("alice@example.org"), e.login("bob@example.org")

	hookID := data(alice.must(201, "POST", "/me/notifications/channels", webhook("Hook")))["id"].(string)
	mailID := data(alice.must(201, "POST", "/me/notifications/channels", map[string]any{"name": "Mail", "kind": "email",
		"config": map[string]any{"address": "alerts@example.org"}}))["id"].(string)

	res := data(alice.must(200, "POST", "/me/notifications/channels/"+hookID+"/verify", nil))
	if res["method"] != "test" || res["sent"] != true || res["channel"].(map[string]any)["verified_at"] == nil {
		t.Fatalf("verify webhook: %v", res)
	}
	res = data(alice.must(200, "POST", "/me/notifications/channels/"+mailID+"/verify", nil))
	if res["method"] != "code" || res["channel"].(map[string]any)["verified_at"] != nil {
		t.Fatalf("verify email: %v", res)
	}
	rec, body := alice.do("POST", "/me/notifications/channels/"+mailID+"/confirm", map[string]any{"code": "00000000"})
	if rec.Code != 400 || problemFields(body) != "code" {
		t.Fatalf("wrong code: %d %v", rec.Code, body)
	}
	if c := data(alice.must(200, "POST", "/me/notifications/channels/"+mailID+"/confirm", map[string]any{"code": " 12345678 "})); c["verified_at"] == nil {
		t.Fatalf("confirmed channel: %v", c)
	}

	// Somebody else's channel does not exist for the caller, and nothing is sent.
	before := len(fv.sent)
	for _, path := range []string{"/verify", "/confirm"} {
		if rec, _ := bob.do("POST", "/me/notifications/channels/"+hookID+path, map[string]any{"code": "12345678"}); rec.Code != 404 {
			t.Errorf("bob %s: %d", path, rec.Code)
		}
	}
	if len(fv.sent) != before {
		t.Error("a message was sent for somebody else's channel")
	}

	// Without the notifier in this process the routes say so.
	e2 := newEnv(t, nil)
	e2.user("carol@example.org", "contributor")
	carol := e2.login("carol@example.org")
	id := data(carol.must(201, "POST", "/me/notifications/channels", webhook("Hook")))["id"].(string)
	if rec, body := carol.do("POST", "/me/notifications/channels/"+id+"/verify", nil); rec.Code != 503 || problemCode(body) != "unavailable" {
		t.Errorf("without verifier: %d %v", rec.Code, body)
	}
}
