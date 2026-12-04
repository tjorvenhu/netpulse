package main

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The mitm mode is a reverse proxy between one agent and the controller, as
// a hostile network or a compromised reverse proxy would be. In mode
// "passthrough" it forwards everything and checks the signature of every real
// answer with its own copy of the message format of protocol/response.go, so
// the test knows the forgeries below are built over the right bytes and fail
// only for the reason they are meant to. In every other mode it answers the
// agent's signed requests itself (enrollment is always forwarded):
//
//	unsigned  403 "revoked" without signature headers
//	wrongkey  403 "revoked", signed over the correct message with a key of
//	          its own under the key ID of the real controller key
//	replay    403 "revoked" with the timestamp and signature of the last real
//	          answer (a valid signature, but over another answer)
//	command   200 heartbeat answer with the command "revoked", signed like
//	          wrongkey (other paths: as wrongkey)
//
// None of them may stop the agent: it acts on "revoked" only when a pinned
// controller key signed exactly this answer.

const (
	headerNode      = "X-NP-Node"
	headerNonce     = "X-NP-Nonce"
	headerRespTS    = "X-NP-Response-Timestamp"
	headerRespSig   = "X-NP-Response-Signature"
	pathEnroll      = "/agent/v1/enroll"
	pathHeartbeat   = "/agent/v1/heartbeat"
	pathControlKeys = "/agent/v1/controller-keys"
)

var forgeModes = map[string]bool{"passthrough": true, "unsigned": true, "wrongkey": true, "replay": true, "command": true}

type mitmStats struct {
	Mode            string         `json:"mode"`
	Requests        int            `json:"requests"`
	Forwarded       int            `json:"forwarded"`
	Forged          map[string]int `json:"forged"`
	RealVerified    int            `json:"real_verified"`
	RealUnverified  int            `json:"real_unverified"`
	KeysLearned     int            `json:"keys_learned"`
	LastRequestAt   time.Time      `json:"last_request_at"`
	LastForwardedAt time.Time      `json:"last_forwarded_at"`
	LastStatus      int            `json:"last_status"`
	RealStatuses    map[string]int `json:"real_statuses"`
}

type mitm struct {
	proxy  *httputil.ReverseProxy
	forger ed25519.PrivateKey

	mu        sync.Mutex
	st        mitmStats
	keys      map[string]ed25519.PublicKey
	lastKeyID string
	lastTS    string
	lastSig   string
}

func runMITM() {
	up, err := url.Parse(envOr("E2E_UPSTREAM", "http://upstream:8080"))
	if err != nil {
		log.Fatalf("E2E_UPSTREAM: %v", err)
	}
	m := newMITM(up)
	ctlMux := http.NewServeMux()
	ctlMux.HandleFunc("POST /mode", func(w http.ResponseWriter, r *http.Request) {
		mode := r.URL.Query().Get("m")
		if !forgeModes[mode] {
			http.Error(w, "unknown mode", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.st.Mode = mode
		m.mu.Unlock()
		log.Printf("mitm: mode %s", mode)
		m.writeStats(w)
	})
	ctlMux.HandleFunc("GET /stats", func(w http.ResponseWriter, _ *http.Request) { m.writeStats(w) })
	go func() {
		log.Fatal((&http.Server{Addr: ctlAddr, Handler: ctlMux, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
	}()
	log.Printf("mitm: :8080 -> %s, control on %s", up, ctlAddr)
	log.Fatal((&http.Server{Addr: ":8080", Handler: m, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe())
}

func newMITM(up *url.URL) *mitm {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	m := &mitm{forger: priv, keys: map[string]ed25519.PublicKey{},
		st: mitmStats{Mode: "passthrough", Forged: map[string]int{}, RealStatuses: map[string]int{}}}
	m.proxy = httputil.NewSingleHostReverseProxy(up)
	m.proxy.ModifyResponse = m.inspect
	return m
}

func (m *mitm) writeStats(w http.ResponseWriter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(m.st)
}

func (m *mitm) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.st.Requests++
	m.st.LastRequestAt = time.Now().UTC()
	mode := m.st.Mode
	m.mu.Unlock()
	if mode != "passthrough" && r.URL.Path != pathEnroll && strings.HasPrefix(r.URL.Path, "/agent/") {
		m.forge(w, r, mode)
		return
	}
	m.proxy.ServeHTTP(w, r)
}

// inspect checks the signature of a real answer and learns the controller
// keys from enrollment and key list answers.
func (m *mitm) inspect(resp *http.Response) error {
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	plain := raw
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		if zr, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
			if b, err := io.ReadAll(zr); err == nil {
				plain = b
			}
		}
	}
	req := resp.Request
	path := req.URL.RequestURI()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.st.Forwarded++
	m.st.LastForwardedAt = time.Now().UTC()
	m.st.LastStatus = resp.StatusCode
	m.st.RealStatuses[strconv.Itoa(resp.StatusCode)]++
	if resp.StatusCode/100 == 2 && (req.URL.Path == pathEnroll || req.URL.Path == pathControlKeys) {
		var keys struct {
			ControllerKeys []struct {
				KeyID     string `json:"key_id"`
				PublicKey string `json:"public_key"`
			} `json:"controller_keys"`
		}
		if json.Unmarshal(plain, &keys) == nil {
			for _, k := range keys.ControllerKeys {
				if b, err := base64.StdEncoding.DecodeString(k.PublicKey); err == nil && len(b) == ed25519.PublicKeySize {
					m.keys[k.KeyID] = ed25519.PublicKey(b)
				}
			}
			m.st.KeysLearned = len(m.keys)
		}
	}
	ts := resp.Header.Get(headerRespTS)
	sigs := resp.Header.Get(headerRespSig)
	tsMs, err := strconv.ParseInt(ts, 10, 64)
	verified := false
	if err == nil {
		msg := responseMessage(resp.StatusCode, req.Method, path, req.Header.Get(headerNode), req.Header.Get(headerNonce), tsMs, plain)
		for _, part := range strings.Split(sigs, ",") {
			id, sig, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok {
				continue
			}
			if m.lastKeyID == "" || id != m.lastKeyID {
				m.lastKeyID = id
			}
			b, err := base64.StdEncoding.DecodeString(sig)
			if pub, known := m.keys[id]; known && err == nil && ed25519.Verify(pub, msg, b) {
				verified = true
			}
		}
	}
	if verified {
		m.st.RealVerified++
	} else {
		m.st.RealUnverified++
	}
	if sigs != "" {
		m.lastTS, m.lastSig = ts, sigs
	}
	return nil
}

func (m *mitm) forge(w http.ResponseWriter, r *http.Request, mode string) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 8<<20))
	now := time.Now().UTC()
	status := http.StatusForbidden
	body, _ := json.Marshal(map[string]any{"code": "revoked", "message": "the identity of this node was revoked", "server_time": now})
	if mode == "command" && r.URL.Path == pathHeartbeat {
		status = http.StatusOK
		body, _ = json.Marshal(map[string]any{
			"server_time": now, "node_id": r.Header.Get(headerNode), "status": "online", "plan_version": "",
			"heartbeat_interval_sec": 10, "result_flush_sec": 10,
			"commands": []map[string]string{{"id": "forged-" + strconv.FormatInt(now.UnixNano(), 36), "type": "revoked", "reason": "forged by the e2e mitm"}},
		})
	}
	m.mu.Lock()
	keyID, lastTS, lastSig := m.lastKeyID, m.lastTS, m.lastSig
	m.st.Forged[mode]++
	m.mu.Unlock()

	h := w.Header()
	h.Set("Content-Type", "application/json")
	switch mode {
	case "wrongkey", "command":
		if keyID == "" {
			keyID = "unknown"
		}
		ts := now.UnixMilli()
		msg := responseMessage(status, r.Method, r.URL.RequestURI(), r.Header.Get(headerNode), r.Header.Get(headerNonce), ts, body)
		h.Set(headerRespTS, strconv.FormatInt(ts, 10))
		h.Set(headerRespSig, keyID+"="+base64.StdEncoding.EncodeToString(ed25519.Sign(m.forger, msg)))
	case "replay":
		if lastSig != "" {
			h.Set(headerRespTS, lastTS)
			h.Set(headerRespSig, lastSig)
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// responseMessage is protocol.ResponseSigningMessage, rebuilt here because
// this program has no dependencies. Its correctness is checked at run time:
// real answers verify with it (mitmStats.RealVerified).
func responseMessage(status int, method, path, nodeID, nonce string, tsMs int64, body []byte) []byte {
	sum := sha256.Sum256(body)
	var b strings.Builder
	b.WriteString("NP1-RESPONSE\n")
	b.WriteString(strconv.Itoa(status))
	b.WriteByte('\n')
	b.WriteString(strings.ToUpper(method))
	b.WriteByte('\n')
	b.WriteString(path)
	b.WriteByte('\n')
	b.WriteString(responseField(nodeID))
	b.WriteByte('\n')
	b.WriteString(responseField(nonce))
	b.WriteByte('\n')
	b.WriteString(strconv.FormatInt(tsMs, 10))
	b.WriteByte('\n')
	b.WriteString(hex.EncodeToString(sum[:]))
	return []byte(b.String())
}

func responseField(v string) string {
	if len(v) > 128 {
		return ""
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return ""
		}
	}
	return v
}
