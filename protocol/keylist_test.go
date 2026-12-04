package protocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestVerifyKeyList(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	key := func() (ControllerKey, ed25519.PrivateKey) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return ControllerKey{KeyID: "ck-" + KeyFingerprint(pub), PublicKey: EncodePublicKey(pub)}, priv
	}
	oldKey, oldPriv := key()
	newKey, newPriv := key()
	_, strangerPriv := key()
	past := now.Add(-time.Hour)
	expired := oldKey
	expired.NotAfter = &past

	sign := func(nodeID string, signers map[string]ed25519.PrivateKey) SignedKeyList {
		raw, err := json.Marshal(KeyList{NodeID: nodeID, IssuedAt: now, ControllerKeys: []ControllerKey{oldKey, newKey}})
		if err != nil {
			t.Fatal(err)
		}
		s := SignedKeyList{KeyList: raw}
		for id, priv := range signers {
			s.Signatures = append(s.Signatures, KeySignature{KeyID: id, Signature: Sign(priv, KeyListSigningMessage(raw))})
		}
		return s
	}

	tests := []struct {
		name    string
		list    SignedKeyList
		trusted []ControllerKey
		node    string
		ok      bool
	}{
		{"signed by the pinned key", sign("n1", map[string]ed25519.PrivateKey{oldKey.KeyID: oldPriv}), []ControllerKey{oldKey}, "n1", true},
		{"signed by both, only the new one pinned", sign("n1", map[string]ed25519.PrivateKey{oldKey.KeyID: oldPriv, newKey.KeyID: newPriv}), []ControllerKey{newKey}, "n1", true},
		{"signed by an unknown key", sign("n1", map[string]ed25519.PrivateKey{newKey.KeyID: newPriv}), []ControllerKey{oldKey}, "n1", false},
		{"stranger reuses a pinned key id", sign("n1", map[string]ed25519.PrivateKey{oldKey.KeyID: strangerPriv}), []ControllerKey{oldKey}, "n1", false},
		{"pinned key expired", sign("n1", map[string]ed25519.PrivateKey{oldKey.KeyID: oldPriv}), []ControllerKey{expired}, "n1", false},
		{"issued for another node", sign("n2", map[string]ed25519.PrivateKey{oldKey.KeyID: oldPriv}), []ControllerKey{oldKey}, "n1", false},
		{"no signatures", sign("n1", nil), []ControllerKey{oldKey}, "n1", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := VerifyKeyList(tc.list, tc.trusted, tc.node, now)
			if tc.ok {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(got.ControllerKeys) != 2 || got.NodeID != tc.node {
					t.Fatalf("unexpected list: %+v", got)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error")
			}
		})
	}

	t.Run("tampered list", func(t *testing.T) {
		s := sign("n1", map[string]ed25519.PrivateKey{oldKey.KeyID: oldPriv})
		s.KeyList = append([]byte(nil), s.KeyList...)
		s.KeyList[len(s.KeyList)-2] ^= 1
		if _, err := VerifyKeyList(s, []ControllerKey{oldKey}, "n1", now); !errors.Is(err, ErrBadSignature) {
			t.Fatalf("want ErrBadSignature, got %v", err)
		}
	})
}
