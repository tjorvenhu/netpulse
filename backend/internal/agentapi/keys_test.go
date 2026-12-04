package agentapi_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// TestControllerKeyPersistence: the key that signs plans is created once and
// read again by every later start. Its private part is stored encrypted, and
// a server started with another NETPULSE_SECRET_KEY refuses to run instead of
// quietly making a new key that no enrolled agent would trust.
func TestControllerKeyPersistence(t *testing.T) {
	e := newEnv(t, envOpts{})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)

	var keyID string
	var public, sealed []byte
	e.scan(`SELECT key_id, public_key, private_key_enc FROM controller_keys WHERE active`, nil, &keyID, &public, &sealed)
	if !strings.HasPrefix(keyID, "ck-") || len(public) != 32 {
		t.Fatalf("controller key row: id=%q public=%d bytes", keyID, len(public))
	}
	// The stored private key is neither the seed in the clear nor of its
	// plain length: 1 version byte, 12 nonce, 32 seed, 16 tag.
	if len(sealed) != 61 {
		t.Fatalf("private_key_enc has %d bytes, want 61 (sealed 32 byte seed)", len(sealed))
	}

	sameSecret, err := platform.NewSealer(bytes.Repeat([]byte{7}, platform.SecretKeySize))
	if err != nil {
		t.Fatal(err)
	}
	deps := agentapi.Deps{
		Pool: e.pool, Results: e.bus, Settings: e.settings, Sealer: sameSecret, Clock: e.clock,
		Config: agentapi.Config{Audience: testAudience},
	}
	// A second process (or the same one after a restart) uses the stored key.
	if _, err := agentapi.New(ctx, deps); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM controller_keys`); n != 1 {
		t.Fatalf("controller keys = %d, want 1", n)
	}
	if _, err := agent.Plan(ctx); err != nil {
		t.Fatalf("plan after the second start: %v", err)
	}

	otherSecret, err := platform.NewSealer(bytes.Repeat([]byte{8}, platform.SecretKeySize))
	if err != nil {
		t.Fatal(err)
	}
	deps.Sealer = otherSecret
	if _, err := agentapi.New(ctx, deps); err == nil || !strings.Contains(err.Error(), "NETPULSE_SECRET_KEY") {
		t.Fatalf("start with another secret key: %v, want an error that names NETPULSE_SECRET_KEY", err)
	}
	if n := e.count(`SELECT count(*) FROM controller_keys`); n != 1 {
		t.Fatalf("controller keys after the failed start = %d, want 1", n)
	}
}
