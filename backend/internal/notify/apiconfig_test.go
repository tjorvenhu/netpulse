package notify

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// The admin and public APIs store channel configs through package auth. The
// engine must open them with the sealer the server gives it.
func TestEngineOpensConfigsStoredByTheAPI(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	secret := bytes.Repeat([]byte{9}, 32)
	apiSealer, err := auth.NewChannelSealer(secret)
	if err != nil {
		t.Fatal(err)
	}
	serverSealer, err := platform.NewSealer(secret)
	if err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, pool, newClock(), nil)
	e.sealer = serverSealer

	var hits atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()

	insert := func(kind string, cfg auth.ChannelConfig) uuid.UUID {
		t.Helper()
		id := uuid.Must(uuid.NewV7())
		enc, err := auth.SealChannelConfig(apiSealer, cfg)
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, pool, `INSERT INTO notification_channels (id, name, kind, config_enc, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, true, $5, $5)`, id, kind+" channel", kind, enc, time.Now())
		return id
	}
	email := insert(KindEmail, auth.ChannelConfig{Address: "ops@example.org"})
	webhook := insert(KindWebhook, auth.ChannelConfig{URL: hook.URL + "/in", Secret: "signing-secret-0123"})

	info, err := e.Channel(ctx, email)
	if err != nil || info.Target != "ops@example.org" {
		t.Fatalf("email channel: target %q, %v", info.Target, err)
	}
	if err := e.SendTest(ctx, webhook); err != nil {
		t.Fatalf("webhook test message: %v", err)
	}
	if hits.Load() != 1 {
		t.Errorf("webhook received %d requests", hits.Load())
	}
}
