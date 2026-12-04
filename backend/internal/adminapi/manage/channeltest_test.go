package manage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

type fakeTester struct {
	mu    sync.Mutex
	calls []uuid.UUID
	fail  error
	e     *env
}

func (f *fakeTester) SendTest(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	f.calls = append(f.calls, id)
	fail := f.fail
	f.mu.Unlock()
	if fail != nil {
		return fail
	}
	// What the notify engine does after an accepted message of a channel verified by test.
	_, err := f.e.pool.Exec(ctx, `UPDATE notification_channels SET verified_at = coalesce(verified_at, now()), last_success_at = now() WHERE id = $1`, id)
	return err
}

func TestChannelTestWithoutTester(t *testing.T) {
	a := New(core.Deps{})
	req := httptest.NewRequest("POST", "/", nil)
	req.SetPathValue("id", uuid.NewString())
	rec := httptest.NewRecorder()
	httpx.HandlerFunc(a.testChannel).ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
}

func TestChannelTest(t *testing.T) {
	e := newEnv(t)
	tester := &fakeTester{e: e}
	// The env mounts the API without a tester; mount a second one with it on a fresh mux.
	e.mux = http.NewServeMux()
	rt := e.svc.Router(e.mux, core.Prefix, auth.ScopeAdmin, auth.RouterOptions{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	e.svc.Handlers(auth.ScopeAdmin).Mount(rt)
	key := make([]byte, 32)
	for i := range key {
		key[i] = 9
	}
	New(core.Deps{Pool: e.pool, Auth: e.svc, Options: core.Options{SecretKey: key}, ChannelTester: tester}).Mount(rt)
	rt.Fallback()

	admin := e.signIn("admin@example.org", auth.RoleAdministrator)
	operator := e.signIn("operator@example.org", auth.RoleOperator)

	ch := data(admin.must(201, "POST", "/notifications/channels", map[string]any{"name": "Ops webhook", "kind": "webhook",
		"config": map[string]any{"url": "https://hooks.example.org/in/x", "secret": "signing-secret-0123"}}))
	chID := ch["id"].(string)
	if ch["verified_at"] != nil {
		t.Fatalf("a new channel is verified: %v", ch)
	}

	operator.must(403, "POST", "/notifications/channels/"+chID+"/test", nil)
	admin.must(404, "POST", "/notifications/channels/"+uuid.NewString()+"/test", nil)
	admin.must(404, "POST", "/notifications/channels/not-a-uuid/test", nil)

	out := data(admin.must(200, "POST", "/notifications/channels/"+chID+"/test", nil))
	if out["sent"] != true || out["error"] != "" {
		t.Fatalf("test result: %v", out)
	}
	if got := out["channel"].(map[string]any); got["verified_at"] == nil || got["id"] != chID {
		t.Fatalf("channel after the test: %v", got)
	}
	if n := e.audits("notification_channel.test", chID); n != 1 {
		t.Fatalf("%d audit rows", n)
	}

	tester.fail = errors.New("notify: test message: HTTP 410 from hooks.example.org")
	out = data(admin.must(200, "POST", "/notifications/channels/"+chID+"/test", nil))
	if out["sent"] != false || out["error"] != "notify: test message: HTTP 410 from hooks.example.org" {
		t.Fatalf("failed test result: %v", out)
	}

	// A contributor's channel is not reachable from here, and nothing is sent to it.
	user := e.signIn("user@example.org", auth.RoleContributor)
	userCh := uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO notification_channels (id, owner_user_id, name, kind, config_enc) VALUES ($1, $2, 'mine', 'email', '\x00')`,
		userCh, user.id); err != nil {
		t.Fatal(err)
	}
	before := len(tester.calls)
	admin.must(404, "POST", "/notifications/channels/"+userCh.String()+"/test", nil)
	if len(tester.calls) != before {
		t.Fatal("a contributor channel was tested")
	}
}
