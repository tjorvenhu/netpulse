package agentapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

func testSigner(t *testing.T, id string) (signingKey, protocol.ControllerKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return signingKey{id: id, priv: priv}, protocol.ControllerKey{KeyID: id, PublicKey: protocol.EncodePublicKey(pub)}
}

// TestResponsesAreSigned covers threat B2-7 on the controller side: every
// answer, success and error, carries a signature over status, method, path,
// node, nonce, time and body, made by every valid controller key.
func TestResponsesAreSigned(t *testing.T) {
	clock := platform.NewFakeClock(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	newer, newerPub := testSigner(t, "ck-new")
	older, olderPub := testSigner(t, "ck-old")
	a := &API{
		clock: clock, logger: slog.New(slog.NewTextHandler(io.Discard, nil)), m: newAPIMetrics(),
		keys: &KeyRing{signers: []signingKey{newer, older}},
	}
	handlers := map[string]http.HandlerFunc{
		"success": func(w http.ResponseWriter, _ *http.Request) {
			a.writeJSON(w, http.StatusOK, map[string]string{"status": "online"})
		},
		"revoked": func(w http.ResponseWriter, _ *http.Request) {
			a.writeError(w, http.StatusForbidden, CodeRevoked, "the identity of this node was revoked", 0)
		},
		"empty": func(http.ResponseWriter, *http.Request) {},
	}
	for name, h := range handlers {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, protocol.PathHeartbeat, nil)
			r.Header.Set(protocol.HeaderNode, "0192f0c0-0000-7000-8000-000000000001")
			r.Header.Set(protocol.HeaderNonce, "nonce-of-the-request")
			rec := httptest.NewRecorder()
			a.signResponses(h)(rec, r)
			res := rec.Result()
			body, _ := io.ReadAll(res.Body)
			ts, err := strconv.ParseInt(res.Header.Get(protocol.HeaderResponseTimestamp), 10, 64)
			if err != nil || ts != clock.Now().UnixMilli() {
				t.Fatalf("timestamp header %q", res.Header.Get(protocol.HeaderResponseTimestamp))
			}
			if res.Header.Get("Content-Length") != strconv.Itoa(len(body)) {
				t.Errorf("content length %q for %d bytes", res.Header.Get("Content-Length"), len(body))
			}
			sigs := res.Header.Get(protocol.HeaderResponseSignature)
			if !strings.HasPrefix(sigs, "ck-new=") || !strings.Contains(sigs, ",ck-old=") {
				t.Errorf("signature header %q: want both keys, newest first", sigs)
			}
			msg := protocol.ResponseSigningMessage(res.StatusCode, http.MethodPost, protocol.PathHeartbeat,
				"0192f0c0-0000-7000-8000-000000000001", "nonce-of-the-request", ts, body)
			for _, k := range []protocol.ControllerKey{newerPub, olderPub} {
				if err := protocol.VerifyResponse([]protocol.ControllerKey{k}, clock.Now(), msg, sigs); err != nil {
					t.Errorf("an agent that pinned %s cannot verify: %v", k.KeyID, err)
				}
			}
			other := protocol.ResponseSigningMessage(res.StatusCode, http.MethodPost, protocol.PathHeartbeat,
				"0192f0c0-0000-7000-8000-000000000001", "another-nonce", ts, body)
			if protocol.VerifyResponse([]protocol.ControllerKey{newerPub}, clock.Now(), other, sigs) == nil {
				t.Error("the answer verifies for another request")
			}
		})
	}
}

func TestSignResponseBoundsSignatures(t *testing.T) {
	var signers []signingKey
	for i := range 6 {
		s, _ := testSigner(t, "ck-"+strconv.Itoa(i))
		signers = append(signers, s)
	}
	k := &KeyRing{signers: signers}
	sigs, err := protocol.ParseResponseSignatures(k.SignResponse([]byte("m")))
	if err != nil || len(sigs) != protocol.MaxResponseSignatures || sigs[0].KeyID != "ck-0" {
		t.Fatalf("signatures = %+v %v", sigs, err)
	}
}

// TestReplacedKeyIsNotRevocation: a request signed with a key a rotation
// replaced is told so with key_replaced, not revoked, and never reaches the
// handler.
func TestReplacedKeyIsNotRevocation(t *testing.T) {
	f := newAuthFixture(t)
	oldPriv := f.priv
	newPub, newPriv, _ := ed25519.GenerateKey(rand.Reader)
	f.keys = []identityKey{{id: f.keys[0].id, pub: f.keys[0].pub, replaced: true}, {id: f.keys[0].id, pub: newPub}}

	status, _, body := f.do(t, f.request(reqOpts{priv: oldPriv}))
	if status != http.StatusUnauthorized || !strings.Contains(string(body), CodeKeyReplaced) || f.calls != 0 {
		t.Fatalf("old key: %d %s, handler calls %d", status, body, f.calls)
	}
	if status, _, _ := f.do(t, f.request(reqOpts{priv: newPriv})); status != http.StatusOK || f.calls != 1 {
		t.Fatalf("new key: %d", status)
	}
	// Only replaced keys left: the node has no valid identity.
	f.keys = f.keys[:1]
	status, _, body = f.do(t, f.request(reqOpts{priv: oldPriv}))
	if status != http.StatusForbidden || !strings.Contains(string(body), CodeRevoked) {
		t.Fatalf("no valid key: %d %s", status, body)
	}
}
