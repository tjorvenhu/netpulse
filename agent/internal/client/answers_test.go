package client_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestForgedAnswersAreTransportErrors covers threat B2-7: an answer that is
// not signed by a pinned controller key for this very request and body is
// a transport error. Its code is never reported, so a forged or replayed
// "revoked" cannot stop the node.
func TestForgedAnswersAreTransportErrors(t *testing.T) {
	forgeries := map[string]testcontroller.Forgery{
		"unsigned":                    testcontroller.ForgeUnsigned,
		"signed by a foreign key":     testcontroller.ForgeForeignKey,
		"replayed from another nonce": testcontroller.ForgeOtherNonce,
		"signed for another node":     testcontroller.ForgeOtherNode,
		"body changed":                testcontroller.ForgeTampered,
		"signed for another status":   testcontroller.ForgeStatus,
	}
	for name, forgery := range forgeries {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.enroll(t)
			ctx := context.Background()
			f.ctl.Revoke(f.cl.NodeID())
			f.ctl.SetForgery(forgery)
			_, err := f.cl.Heartbeat(ctx, &protocol.HeartbeatRequest{})
			var ue *client.UnverifiedError
			if !errors.As(err, &ue) || !errors.Is(err, client.ErrUnverified) || client.CodeOf(err) != "" {
				t.Fatalf("forged revocation: %v (code %q)", err, client.CodeOf(err))
			}
			// The same holds for a success answer, for every call.
			f.ctl.Unrevoke(f.cl.NodeID())
			if _, err := f.cl.Heartbeat(ctx, &protocol.HeartbeatRequest{}); !errors.Is(err, client.ErrUnverified) {
				t.Errorf("forged heartbeat answer: %v", err)
			}
			if _, err := f.cl.FetchControllerKeys(ctx); !errors.Is(err, client.ErrUnverified) {
				t.Errorf("forged key list answer: %v", err)
			}
			if _, err := f.cl.Enroll(ctx, "", protocol.AgentInfo{}, protocol.Capabilities{}, protocol.LocalLimits{}); !errors.Is(err, client.ErrUnverified) {
				t.Errorf("forged enrollment answer: %v", err)
			}
			// Once the answers are genuine again, so is the revocation.
			f.ctl.SetForgery(testcontroller.ForgeNone)
			if _, err := f.cl.Heartbeat(ctx, &protocol.HeartbeatRequest{}); err != nil {
				t.Fatalf("genuine answer: %v", err)
			}
			f.ctl.Revoke(f.cl.NodeID())
			if _, err := f.cl.Heartbeat(ctx, &protocol.HeartbeatRequest{}); client.CodeOf(err) != client.CodeRevoked {
				t.Fatalf("signed revocation: %v", err)
			}
		})
	}
}

func TestUnverifiedRetryAfterIsBounded(t *testing.T) {
	f := setup(t)
	f.enroll(t)
	f.ctl.SetForgery(testcontroller.ForgeUnsigned)
	f.ctl.SetFail(testcontroller.FailRateLimited, 17)
	_, err := f.cl.Heartbeat(context.Background(), &protocol.HeartbeatRequest{})
	if client.CodeOf(err) != "" || client.RetryAfterOf(err) != 17*time.Second {
		t.Fatalf("unsigned 429: %v, retry %v", err, client.RetryAfterOf(err))
	}
	f.ctl.SetFail(testcontroller.FailRateLimited, 86400)
	_, err = f.cl.Heartbeat(context.Background(), &protocol.HeartbeatRequest{})
	if client.RetryAfterOf(err) != time.Hour {
		t.Fatalf("unsigned 429 asking for a day: retry %v", client.RetryAfterOf(err))
	}
}

// TestFirstEnrollmentNeedsASignedAnswer: before any key is pinned, the
// enrollment answer must be signed by a key it announces. A controller that
// does not sign its answers, or announces a key it does not sign with, is
// refused right away instead of failing on every later request.
func TestFirstEnrollmentNeedsASignedAnswer(t *testing.T) {
	ctx := context.Background()
	t.Run("signed by the announced key", func(t *testing.T) {
		f := setup(t)
		f.enroll(t)
		if got := f.rec.last.Header.Get(protocol.HeaderNonce); got == "" {
			t.Fatal("the enrollment carries no nonce header")
		} else {
			var req protocol.EnrollRequest
			if err := json.Unmarshal(f.rec.body, &req); err != nil || req.Nonce != got {
				t.Errorf("header nonce %q, body nonce %q", got, req.Nonce)
			}
		}
	})
	t.Run("not signed", func(t *testing.T) {
		f := setup(t)
		f.ctl.SetResponseKeys(nil)
		if _, err := f.cl.Enroll(ctx, "", protocol.AgentInfo{}, protocol.Capabilities{}, protocol.LocalLimits{}); !errors.Is(err, client.ErrUnverified) {
			t.Fatalf("unsigned enrollment answer: %v", err)
		}
	})
	t.Run("announces a key it does not sign with", func(t *testing.T) {
		f := setup(t)
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		f.ctl.SetEnrollKeys([]protocol.ControllerKey{{KeyID: "other", PublicKey: protocol.EncodePublicKey(pub)}})
		if _, err := f.cl.Enroll(ctx, "", protocol.AgentInfo{}, protocol.Capabilities{}, protocol.LocalLimits{}); !errors.Is(err, client.ErrUnverified) {
			t.Fatalf("enrollment answer signed by another key: %v", err)
		}
	})
}

func TestRotateKey(t *testing.T) {
	f := setup(t)
	resp := f.enroll(t)
	ctx := context.Background()
	next := identity(t)

	out, err := f.cl.RotateKey(ctx, next)
	if err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	if out.NodeID != resp.NodeID || out.KeyFingerprint != next.Fingerprint() {
		t.Fatalf("answer = %+v", out)
	}
	n := f.ctl.Node(resp.NodeID)
	if n.PublicKey != next.PublicKeyB64() || len(n.OldKeys) != 1 || n.OldKeys[0] != f.id.PublicKeyB64() {
		t.Fatalf("controller record = key %s old %v", n.PublicKey, n.OldKeys)
	}
	// The client keeps its key until the caller adopts the new one: the
	// old key is now refused, as replaced, not revoked.
	if _, err := f.cl.Heartbeat(ctx, &protocol.HeartbeatRequest{}); client.CodeOf(err) != client.CodeKeyReplaced {
		t.Fatalf("old key: %v", err)
	}
	if _, err := f.cl.Enroll(ctx, "", protocol.AgentInfo{}, protocol.Capabilities{}, protocol.LocalLimits{}); client.CodeOf(err) != client.CodeKeyReplaced {
		t.Fatalf("old key enrolling: %v", err)
	}
	probe := f.cl.WithIdentity(next)
	if probe.NodeID() != resp.NodeID {
		t.Fatal("WithIdentity lost the node id")
	}
	if _, err := probe.FetchControllerKeys(ctx); err != nil {
		t.Fatalf("new key: %v", err)
	}
	f.cl.SetIdentity(next)
	if _, err := f.cl.Heartbeat(ctx, &protocol.HeartbeatRequest{}); err != nil {
		t.Fatalf("heartbeat with the adopted key: %v", err)
	}
	if f.cl.Identity() != next {
		t.Error("Identity")
	}

	// Back to the old key: refused.
	old := &state.Identity{Private: f.id.Private, Public: f.id.Public}
	if _, err := f.cl.RotateKey(ctx, old); client.CodeOf(err) != client.CodeKeyReused {
		t.Fatalf("rotation to a replaced key: %v", err)
	}
}
