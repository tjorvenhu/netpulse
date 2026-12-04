package protocol

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestVerifyResponse(t *testing.T) {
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
	configured := ControllerKey{PublicKey: oldKey.PublicKey} // from NETPULSE_CONTROLLER_KEY, no ID

	body := []byte(`{"code":"revoked"}`)
	msg := ResponseSigningMessage(403, "POST", PathHeartbeat, "node-1", "nonce-1", now.UnixMilli(), body)
	sign := func(entries ...any) string {
		var sigs []KeySignature
		for i := 0; i < len(entries); i += 2 {
			sigs = append(sigs, KeySignature{KeyID: entries[i].(string), Signature: Sign(entries[i+1].(ed25519.PrivateKey), msg)})
		}
		return FormatResponseSignatures(sigs)
	}

	tests := []struct {
		name    string
		trusted []ControllerKey
		header  string
		want    error
	}{
		{"signed by the pinned key", []ControllerKey{oldKey}, sign(oldKey.KeyID, oldPriv), nil},
		{"signed by every valid key during a rotation", []ControllerKey{oldKey}, sign(newKey.KeyID, newPriv, oldKey.KeyID, oldPriv), nil},
		{"the agent pinned only the new key", []ControllerKey{newKey}, sign(newKey.KeyID, newPriv, oldKey.KeyID, oldPriv), nil},
		{"a configured key without id", []ControllerKey{configured}, sign(oldKey.KeyID, oldPriv), nil},
		{"no signature", []ControllerKey{oldKey}, "", ErrUnsignedResponse},
		{"malformed header", []ControllerKey{oldKey}, "nonsense", ErrUnsignedResponse},
		{"signed by a stranger", []ControllerKey{oldKey}, sign("stranger", strangerPriv), ErrBadSignature},
		{"a stranger uses the id of the pinned key", []ControllerKey{oldKey}, sign(oldKey.KeyID, strangerPriv), ErrBadSignature},
		{"only an expired key signed", []ControllerKey{expired, newKey}, sign(oldKey.KeyID, oldPriv), ErrBadSignature},
		{"no trusted key", nil, sign(oldKey.KeyID, oldPriv), ErrBadSignature},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := VerifyResponse(tc.trusted, now, msg, tc.header); !errors.Is(err, tc.want) && err != tc.want {
				t.Fatalf("VerifyResponse = %v, want %v", err, tc.want)
			}
		})
	}

	// Every bound field changes the message: a signature for one answer
	// does not verify another.
	header := sign(oldKey.KeyID, oldPriv)
	others := map[string][]byte{
		"status":  ResponseSigningMessage(200, "POST", PathHeartbeat, "node-1", "nonce-1", now.UnixMilli(), body),
		"method":  ResponseSigningMessage(403, "GET", PathHeartbeat, "node-1", "nonce-1", now.UnixMilli(), body),
		"path":    ResponseSigningMessage(403, "POST", PathPlan, "node-1", "nonce-1", now.UnixMilli(), body),
		"node":    ResponseSigningMessage(403, "POST", PathHeartbeat, "node-2", "nonce-1", now.UnixMilli(), body),
		"nonce":   ResponseSigningMessage(403, "POST", PathHeartbeat, "node-1", "nonce-2", now.UnixMilli(), body),
		"time":    ResponseSigningMessage(403, "POST", PathHeartbeat, "node-1", "nonce-1", now.UnixMilli()+1, body),
		"body":    ResponseSigningMessage(403, "POST", PathHeartbeat, "node-1", "nonce-1", now.UnixMilli(), []byte(`{"code":"invalid"}`)),
		"no body": ResponseSigningMessage(403, "POST", PathHeartbeat, "node-1", "nonce-1", now.UnixMilli(), nil),
	}
	for field, other := range others {
		if bytes.Equal(other, msg) {
			t.Errorf("%s: same message", field)
		}
		if err := VerifyResponse([]ControllerKey{oldKey}, now, other, header); err == nil {
			t.Errorf("a signature verified for another %s", field)
		}
	}
}

func TestResponseMessageDomain(t *testing.T) {
	// A response signature must never be usable as a plan, key list or
	// request signature, whatever the agent put into nonce and node.
	msg := ResponseSigningMessage(200, "GET", PathPlan, "x", "y", 1, []byte("z"))
	for _, prefix := range []string{domainPlan, domainKeys, domainRequest, domainEnroll, domainRelease, domainRotate} {
		if bytes.HasPrefix(msg, []byte(prefix+"\n")) {
			t.Errorf("response message starts with the domain %s", prefix)
		}
	}
	if !bytes.HasPrefix(msg, []byte(domainResponse+"\n")) {
		t.Errorf("message = %q", msg)
	}
	// Values that could break the line structure are not echoed.
	inj := ResponseSigningMessage(200, "GET", PathPlan, "a\nb", strings.Repeat("n", 200), 1, nil)
	if strings.Count(string(inj), "\n") != 7 {
		t.Errorf("message with injected newline = %q", inj)
	}
	if ResponseField("a b") != "" || ResponseField("ok-Value_1") != "ok-Value_1" {
		t.Error("ResponseField")
	}
}

func TestParseResponseSignatures(t *testing.T) {
	sig := strings.Repeat("A", 86) + "=="
	got, err := ParseResponseSignatures("ck-1=" + sig + ", ck-2=" + sig)
	if err != nil || len(got) != 2 || got[0].KeyID != "ck-1" || got[1].KeyID != "ck-2" || got[1].Signature != sig {
		t.Fatalf("parse = %+v %v", got, err)
	}
	many := strings.Repeat("k="+sig+",", 10)
	if got, err := ParseResponseSignatures(strings.TrimSuffix(many, ",")); err != nil || len(got) != MaxResponseSignatures {
		t.Errorf("parse of 10 = %d %v", len(got), err)
	}
	for _, bad := range []string{"", "  ", "=sig", "k=", "k", strings.Repeat("x", 3000)} {
		if _, err := ParseResponseSignatures(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestRotateKeyProofMessage(t *testing.T) {
	a := RotateKeyProofMessage("Agents.Example.org", "node", "old", "new", 5, "n")
	b := RotateKeyProofMessage("agents.example.org", "node", "old", "new", 5, "n")
	if !bytes.Equal(a, b) {
		t.Error("audience is not case-insensitive")
	}
	if bytes.Equal(a, RotateKeyProofMessage("agents.example.org", "node", "new", "old", 5, "n")) {
		t.Error("old and new key can be swapped")
	}
	if !bytes.HasPrefix(a, []byte(domainRotate+"\n")) {
		t.Errorf("message = %q", a)
	}
}
