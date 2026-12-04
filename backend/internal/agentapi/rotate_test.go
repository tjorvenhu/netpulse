package agentapi_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

// TestNodeKeyRotation: the agent replaces its key with a request signed by the
// old key and proven with the new one. The swap is atomic, the old key is
// refused from then on (key_replaced, not revoked), the history, node event
// and audit row are written, and no key comes back.
func TestNodeKeyRotation(t *testing.T) {
	clock := platform.NewFakeClock(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	e := newEnv(t, envOpts{clock: clock, publicEnrollment: true})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)
	before := agent.Restart() // holds the old key
	oldPub := agent.Pub

	resp, err := agent.RotateKey(ctx)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if resp.NodeID != agent.NodeID || resp.KeyFingerprint != protocol.KeyFingerprint(agent.Pub) || !resp.RotatedAt.Equal(clock.Now()) {
		t.Fatalf("response = %+v", resp)
	}
	mustHeartbeat(t, agent, protocol.HeartbeatRequest{})

	// The old key: refused, but the node is not revoked.
	stale := agent.Restart()
	stale.NodeID, stale.Priv, stale.Pub = agent.NodeID, before.Priv, before.Pub
	stale.ControllerKeys = agent.ControllerKeys
	_, err = stale.Heartbeat(ctx, protocol.HeartbeatRequest{})
	wantCode(t, err, http.StatusUnauthorized, agentapi.CodeKeyReplaced)
	_, err = before.Enroll(ctx, "")
	wantCode(t, err, http.StatusUnauthorized, agentapi.CodeKeyReplaced)
	if s := e.scanString(`SELECT status FROM nodes WHERE id = $1`, agent.NodeID); s != "online" {
		t.Fatalf("status after rotation = %s", s)
	}
	if n := e.count(`SELECT count(*) FROM nodes`); n != 1 {
		t.Fatalf("%d nodes: the old key made a new one", n)
	}

	// The record: two identities, the old one revoked as rotated and
	// pointing to the new one, a history row, a node event, an audit row.
	if n := e.count(`SELECT count(*) FROM node_identities old JOIN node_identities cur ON cur.id = old.replaced_by
		WHERE old.node_id = $1 AND old.public_key = $2 AND old.revoked_reason = 'rotated' AND old.revoked_at IS NOT NULL
		  AND cur.public_key = $3 AND cur.revoked_at IS NULL`, agent.NodeID, []byte(oldPub), []byte(agent.Pub)); n != 1 {
		t.Fatal("identities not swapped as expected")
	}
	if n := e.count(`SELECT count(*) FROM node_key_rotations WHERE node_id = $1 AND old_fingerprint = $2 AND new_fingerprint = $3
		AND agent_version = '0.1.0-test'`, agent.NodeID, protocol.KeyFingerprint(oldPub), resp.KeyFingerprint); n != 1 {
		t.Fatal("no history row")
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind = 'security' AND details->>'new_fingerprint' = $2`,
		agent.NodeID, resp.KeyFingerprint); n != 1 {
		t.Fatal("no node event")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = $1 AND actor_type = 'node' AND entity_type = 'node' AND entity_id = $2 AND ip IS NULL`,
		agentapi.AuditKeyRotated, agent.NodeID); n != 1 {
		t.Fatal("no audit row")
	}

	// A second rotation within the hour is refused with the time to wait.
	_, err = agent.RotateKey(ctx)
	if f := wantCode(t, err, http.StatusTooManyRequests, agentapi.CodeRateLimited); f.Body.RetryAfter != int(agentapi.MinRotationGap.Seconds()) {
		t.Errorf("retry after %d s", f.Body.RetryAfter)
	}
	clock.Advance(agentapi.MinRotationGap)

	// Back to the first key: refused, it was used.
	_, err = agent.RotateKeyTo(ctx, before.Pub, before.Priv, nil)
	wantCode(t, err, http.StatusConflict, agentapi.CodeKeyReused)
	// To the key of another node: refused.
	other := e.onlineAgent(ipAmsterdam)
	_, err = agent.RotateKeyTo(ctx, other.Pub, other.Priv, nil)
	wantCode(t, err, http.StatusConflict, agentapi.CodeKeyReused)
	// To the current key: refused.
	_, err = agent.RotateKeyTo(ctx, agent.Pub, agent.Priv, nil)
	wantCode(t, err, http.StatusConflict, agentapi.CodeKeyReused)

	// Proofs that do not show possession of the new key for this request.
	pub, priv := newKey(t)
	_, strangerPriv := newKey(t)
	for name, mutate := range map[string]func(*protocol.RotateKeyRequest){
		"signed by another key": func(r *protocol.RotateKeyRequest) {
			r.Proof = protocol.Sign(strangerPriv, protocol.RotateKeyProofMessage(testAudience, agent.NodeID,
				protocol.EncodePublicKey(agent.Pub), r.NewPublicKey, clock.Now().UnixMilli(), "x"))
		},
		"made for another request": func(r *protocol.RotateKeyRequest) {
			r.Proof = protocol.Sign(priv, protocol.RotateKeyProofMessage(testAudience, agent.NodeID,
				protocol.EncodePublicKey(agent.Pub), r.NewPublicKey, clock.Now().UnixMilli(), "another-nonce"))
		},
		"made for another controller": func(r *protocol.RotateKeyRequest) {
			r.Proof = protocol.Sign(priv, protocol.RotateKeyProofMessage("other.example.org", agent.NodeID,
				protocol.EncodePublicKey(agent.Pub), r.NewPublicKey, clock.Now().UnixMilli(), "x"))
		},
		"no proof":       func(r *protocol.RotateKeyRequest) { r.Proof = "" },
		"not a key":      func(r *protocol.RotateKeyRequest) { r.NewPublicKey = "bm90IGEga2V5" },
		"key of another": func(r *protocol.RotateKeyRequest) { r.NewPublicKey = protocol.EncodePublicKey(other.Pub) },
	} {
		_, err := agent.RotateKeyTo(ctx, pub, priv, mutate)
		var f *agenttest.Failure
		if !errors.As(err, &f) || f.Status != http.StatusBadRequest || f.Body.Code != agentapi.CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := e.count(`SELECT count(*) FROM node_identities WHERE node_id = $1`, agent.NodeID); n != 2 {
		t.Fatalf("%d identities after refused rotations", n)
	}

	// The refused attempts left the node alone: a proper rotation works.
	if _, err := agent.RotateKeyTo(ctx, pub, priv, nil); err != nil {
		t.Fatalf("second rotation: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM node_key_rotations WHERE node_id = $1`, agent.NodeID); n != 2 {
		t.Fatalf("%d history rows", n)
	}

	// A revoked node cannot rotate.
	clock.Advance(agentapi.MinRotationGap)
	agent.Priv, agent.Pub = priv, pub
	e.exec(`UPDATE nodes SET status = 'revoked' WHERE id = $1`, agent.NodeID)
	_, err = agent.RotateKey(ctx)
	wantCode(t, err, http.StatusForbidden, agentapi.CodeRevoked)
}

// TestErrorAnswersAreSigned: the answers an agent acts on most drastically
// (revoked, unknown node) are signed and bound to the request, so that
// nobody on the path can make them up or replay them (threat B2-7).
func TestErrorAnswersAreSigned(t *testing.T) {
	e := newEnv(t, envOpts{publicEnrollment: true})
	ctx := context.Background()
	agent := e.onlineAgent(ipFrankfurt)
	e.exec(`UPDATE nodes SET status = 'revoked' WHERE id = $1`, agent.NodeID)

	// agenttest verifies every answer against the pinned keys before it
	// looks at the status: a Failure means the signature held.
	_, err := agent.Heartbeat(ctx, protocol.HeartbeatRequest{})
	wantCode(t, err, http.StatusForbidden, agentapi.CodeRevoked)
	ghost := agent.Restart()
	ghost.ControllerKeys = agent.ControllerKeys
	ghost.NodeID = "0192f0c0-0000-7000-8000-00000000abcd"
	_, err = ghost.Heartbeat(ctx, protocol.HeartbeatRequest{})
	wantCode(t, err, http.StatusUnauthorized, agentapi.CodeUnknownNode)

	// The same revoked answer, shown for another request, does not verify.
	r, err := agent.Request(ctx, http.MethodPost, protocol.PathHeartbeat, []byte(`{}`), "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := agent.HTTP.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if err := agent.VerifyAnswer(r, res, body); err != nil {
		t.Fatalf("the genuine answer: %v", err)
	}
	other, _ := agent.Request(ctx, http.MethodPost, protocol.PathHeartbeat, []byte(`{}`), "")
	if err := agent.VerifyAnswer(other, res, body); !errors.Is(err, agenttest.ErrUnverified) {
		t.Fatalf("a replayed answer verified: %v", err)
	}
	tampered := []byte(strings.Replace(string(body), "revoked", "invalid", 1))
	if err := agent.VerifyAnswer(r, res, tampered); !errors.Is(err, agenttest.ErrUnverified) {
		t.Fatalf("a changed answer verified: %v", err)
	}
	res.Header.Del(protocol.HeaderResponseSignature)
	if err := agent.VerifyAnswer(r, res, body); !errors.Is(err, agenttest.ErrUnverified) {
		t.Fatalf("an unsigned answer verified: %v", err)
	}
}
