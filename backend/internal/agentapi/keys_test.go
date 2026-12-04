package agentapi_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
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

// TestSignedKeyList: the key list an agent fetches is signed for that node,
// and during a rotation it is signed by the old and the new key, so an agent
// that pinned either one accepts it.
func TestSignedKeyList(t *testing.T) {
	e := newEnv(t, envOpts{})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)

	pinned := func(c *agenttest.Client) []protocol.ControllerKey {
		var out []protocol.ControllerKey
		for id, pub := range c.ControllerKeys {
			out = append(out, protocol.ControllerKey{KeyID: id, PublicKey: protocol.EncodePublicKey(pub)})
		}
		return out
	}
	resp, err := agent.FetchControllerKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Signed == nil {
		t.Fatal("the key list is not signed")
	}
	list, err := protocol.VerifyKeyList(*resp.Signed, pinned(agent), agent.NodeID, e.clock.Now())
	if err != nil {
		t.Fatalf("verify with the enrollment key: %v", err)
	}
	if len(list.ControllerKeys) != 1 || list.NodeID != agent.NodeID {
		t.Fatalf("key list = %+v", list)
	}
	if _, err := protocol.VerifyKeyList(*resp.Signed, pinned(agent), "another-node", e.clock.Now()); err == nil {
		t.Fatal("a list for one node verified for another")
	}

	sealer, err := platform.NewSealer(bytes.Repeat([]byte{7}, platform.SecretKeySize))
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	newKey := protocol.ControllerKey{KeyID: "ck-" + protocol.KeyFingerprint(pub), PublicKey: protocol.EncodePublicKey(pub)}
	e.exec(`INSERT INTO controller_keys (key_id, public_key, private_key_enc, active, created_at) VALUES ($1, $2, $3, true, $4)`,
		newKey.KeyID, []byte(pub), sealer.Seal(priv.Seed()), e.clock.Now().Add(time.Minute))
	ring, err := agentapi.LoadOrCreateKeys(ctx, e.pool, sealer, e.clock)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := ring.SignKeyList(agent.NodeID, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(signed.Signatures) != 2 {
		t.Fatalf("signatures = %d, want 2 during the rotation", len(signed.Signatures))
	}
	for name, trusted := range map[string][]protocol.ControllerKey{"old key": pinned(agent), "new key": {newKey}} {
		list, err := protocol.VerifyKeyList(*signed, trusted, agent.NodeID, e.clock.Now())
		if err != nil {
			t.Fatalf("verify with the %s: %v", name, err)
		}
		if len(list.ControllerKeys) != 2 {
			t.Fatalf("verify with the %s: %d keys, want 2", name, len(list.ControllerKeys))
		}
	}
}

// TestKeyRotationCommands: a new key takes over signing after a reload, the
// old one keeps verifying the key list until it is retired, and the last
// valid key cannot be retired.
func TestKeyRotationCommands(t *testing.T) {
	e := newEnv(t, envOpts{})
	ctx := context.Background()
	sealer, err := platform.NewSealer(bytes.Repeat([]byte{7}, platform.SecretKeySize))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := agentapi.ListKeys(ctx, e.pool)
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys = %+v, %v", keys, err)
	}
	first := keys[0]
	if err := agentapi.RetireKey(ctx, e.pool, first.KeyID, e.clock.Now(), true); !errors.Is(err, agentapi.ErrLastKey) {
		t.Fatalf("retiring the only key: %v, want ErrLastKey", err)
	}
	created, err := agentapi.CreateKey(ctx, e.pool, sealer, clockAt(e.clock.Now().Add(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	ring, err := agentapi.LoadOrCreateKeys(ctx, e.pool, sealer, e.clock)
	if err != nil {
		t.Fatal(err)
	}
	if sp := ring.SignPlan([]byte(`{}`)); sp.KeyID != created.KeyID {
		t.Fatalf("plans signed by %s, want the new key %s", sp.KeyID, created.KeyID)
	}
	if err := agentapi.RetireKey(ctx, e.pool, first.KeyID, e.clock.Now().Add(-time.Second), false); err != nil {
		t.Fatal(err)
	}
	if err := ring.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if pubs := ring.Public(); len(pubs) != 1 || pubs[0].KeyID != created.KeyID {
		t.Fatalf("announced keys after retiring the old one = %+v", pubs)
	}
	// The signed key list names the retired key with its end of validity,
	// so that agents which pinned it drop it. Only the valid key signs.
	signed, err := ring.SignKeyList("node-1", e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(signed.Signatures) != 1 || signed.Signatures[0].KeyID != created.KeyID {
		t.Fatalf("key list signed by %+v, want only %s", signed.Signatures, created.KeyID)
	}
	var list protocol.KeyList
	if err := json.Unmarshal(signed.KeyList, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.ControllerKeys) != 2 || list.ControllerKeys[0].KeyID != created.KeyID || list.ControllerKeys[0].NotAfter != nil ||
		list.ControllerKeys[1].KeyID != first.KeyID || list.ControllerKeys[1].NotAfter == nil || list.ControllerKeys[1].NotAfter.After(e.clock.Now()) {
		t.Fatalf("key list after retiring the old key = %+v", list.ControllerKeys)
	}
	// A deactivated key is named as ended, even if its row says later.
	third, err := agentapi.CreateKey(ctx, e.pool, sealer, clockAt(e.clock.Now().Add(2*time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE controller_keys SET active = false, not_after = $2 WHERE key_id = $1`, third.KeyID, e.clock.Now().Add(time.Hour))
	if err := ring.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if signed, err = ring.SignKeyList("node-1", e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	list = protocol.KeyList{}
	if err := json.Unmarshal(signed.KeyList, &list); err != nil {
		t.Fatal(err)
	}
	ended := map[string]bool{}
	for _, k := range list.ControllerKeys {
		ended[k.KeyID] = k.NotAfter != nil && !k.NotAfter.After(e.clock.Now())
	}
	if len(list.ControllerKeys) != 3 || !ended[third.KeyID] || !ended[first.KeyID] || ended[created.KeyID] {
		t.Fatalf("key list with a deactivated key = %+v", list.ControllerKeys)
	}
	if err := agentapi.RetireKey(ctx, e.pool, created.KeyID, e.clock.Now(), true); !errors.Is(err, agentapi.ErrLastKey) {
		t.Fatalf("retiring the remaining key: %v, want ErrLastKey", err)
	}
	if err := agentapi.RetireKey(ctx, e.pool, "ck-missing", e.clock.Now(), false); err == nil {
		t.Fatal("retiring an unknown key succeeded")
	}
}

type clockAt time.Time

func (c clockAt) Now() time.Time { return time.Time(c) }
