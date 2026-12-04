package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMITM runs the proxy against a fake controller that signs its answers
// like protocol/response.go and checks what each mode delivers.
func TestMITM(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		body := []byte(`{"ok":true}`)
		if r.URL.Path == pathEnroll {
			body, _ = json.Marshal(map[string]any{"controller_keys": []map[string]string{{"key_id": "k1", "public_key": base64.StdEncoding.EncodeToString(pub)}}})
		}
		ts := time.Now().UnixMilli()
		msg := responseMessage(http.StatusOK, r.Method, r.URL.RequestURI(), r.Header.Get(headerNode), r.Header.Get(headerNonce), ts, body)
		w.Header().Set(headerRespTS, strconv.FormatInt(ts, 10))
		w.Header().Set(headerRespSig, "k1="+base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)))
		_, _ = w.Write(body)
	}))
	defer upstream.Close()
	up, _ := url.Parse(upstream.URL)
	m := newMITM(up)
	front := httptest.NewServer(m)
	defer front.Close()

	send := func(path string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, front.URL+path, strings.NewReader("{}"))
		req.Header.Set(headerNode, "0190c0de-0000-7000-8000-000000000001")
		req.Header.Set(headerNonce, "nonce-"+strconv.FormatInt(time.Now().UnixNano(), 36))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}
	send(pathEnroll)
	send(pathHeartbeat)
	if m.st.KeysLearned != 1 || m.st.RealVerified != 2 || m.st.RealUnverified != 0 {
		t.Fatalf("passthrough stats: %+v", m.st)
	}
	realSig := m.lastSig

	for _, tt := range []struct {
		mode       string
		wantStatus int
		check      func(t *testing.T, resp *http.Response, body []byte)
	}{
		{"unsigned", 403, func(t *testing.T, resp *http.Response, _ []byte) {
			if resp.Header.Get(headerRespSig) != "" {
				t.Error("unsigned answer carries a signature")
			}
		}},
		{"wrongkey", 403, func(t *testing.T, resp *http.Response, _ []byte) {
			if !strings.HasPrefix(resp.Header.Get(headerRespSig), "k1=") {
				t.Errorf("signature header %q does not name the real key", resp.Header.Get(headerRespSig))
			}
		}},
		{"replay", 403, func(t *testing.T, resp *http.Response, _ []byte) {
			if resp.Header.Get(headerRespSig) != realSig {
				t.Error("replay does not carry the last real signature")
			}
		}},
		{"command", 200, func(t *testing.T, _ *http.Response, body []byte) {
			if !strings.Contains(string(body), `"type":"revoked"`) {
				t.Errorf("forged heartbeat without the revoked command: %s", body)
			}
		}},
	} {
		t.Run(tt.mode, func(t *testing.T) {
			m.st.Mode = tt.mode
			resp, body := send(pathHeartbeat)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			tt.check(t, resp, body)
			// A forged signature never verifies with the real key.
			if sig := resp.Header.Get(headerRespSig); sig != "" {
				ts, _ := strconv.ParseInt(resp.Header.Get(headerRespTS), 10, 64)
				_, s, _ := strings.Cut(sig, "=")
				raw, _ := base64.StdEncoding.DecodeString(s)
				msg := responseMessage(resp.StatusCode, http.MethodPost, pathHeartbeat, "0190c0de-0000-7000-8000-000000000001", "", ts, body)
				if ed25519.Verify(pub, msg, raw) {
					t.Error("forged answer verifies with the controller key")
				}
			}
		})
	}
	// Enrollment is always forwarded.
	m.st.Mode = "unsigned"
	if resp, _ := send(pathEnroll); resp.StatusCode != http.StatusOK {
		t.Errorf("enrollment in a forging mode: %d", resp.StatusCode)
	}
}
