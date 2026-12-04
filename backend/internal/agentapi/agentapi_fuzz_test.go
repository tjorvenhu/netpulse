package agentapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz tests of what the agent API reads from a node before and after the
// signature check: the wire body and its encoding, the signed request as a
// whole, and the result batch. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzers on a schedule.

func gzipBytes(b []byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return buf.Bytes()
}

func FuzzDecodeBody(f *testing.F) {
	batch := []byte(`{"batch_id":"0193a5b0-7c1e-7000-8000-000000000001","node_id":"n","results":[]}`)
	f.Add(batch, "")
	f.Add(gzipBytes(batch), "gzip")
	f.Add(gzipBytes(batch), " GZIP ")
	f.Add(gzipBytes(make([]byte, 1<<20)), "gzip") // a bomb: 1 MiB of zeros in about 1 KiB
	f.Add(append(gzipBytes([]byte("a")), gzipBytes([]byte("b"))...), "gzip")
	f.Add(append(gzipBytes(batch), "trailing garbage"...), "gzip")
	f.Add(gzipBytes(batch)[:20], "gzip")
	f.Add(batch, "br")
	f.Add(batch, "identity")
	const limit = 64 << 10
	f.Fuzz(func(t *testing.T, raw []byte, encoding string) {
		out, err := decodeBody(raw, encoding, limit)
		if err != nil {
			if !errors.Is(err, errBodyTooLarge) && !errors.Is(err, errBadEncoding) {
				t.Fatalf("unexpected error %v", err)
			}
			return
		}
		if len(out) > limit {
			t.Fatalf("%d bytes decoded with a limit of %d", len(out), limit)
		}
		switch strings.ToLower(strings.TrimSpace(encoding)) {
		case "", "identity":
			if !bytes.Equal(out, raw) {
				t.Fatal("identity encoding changed the body")
			}
		case "gzip":
			zr, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("decoded what gzip refuses: %v", err)
			}
			want, err := io.ReadAll(io.LimitReader(zr, limit+1))
			if err != nil || !bytes.Equal(out, want) {
				t.Fatalf("decoded %d bytes, gzip gives %d (%v)", len(out), len(want), err)
			}
		default:
			t.Fatalf("encoding %q accepted", encoding)
		}
	})
}

// fuzzAPI is the API of auth_test.go's fixture with a fixed key, built per
// run so that nonces of one input do not collide with those of another.
func fuzzAPI(now time.Time, keys []identityKey, nodeID uuid.UUID, called *[]byte) http.HandlerFunc {
	a := &API{
		clock:  platform.NewFakeClock(now),
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		nonces: newNonceCache(2*protocol.MaxClockSkew+10*time.Second, 4096, 100_000),
		m:      newAPIMetrics(),
	}
	a.loadNodeFn = func(_ context.Context, id uuid.UUID) (*authNode, []identityKey, error) {
		if id != nodeID {
			return nil, nil, nil
		}
		return &authNode{ID: nodeID, Name: "DE-FRA-DC-001", Status: "online", TrustLevel: "trusted"}, keys, nil
	}
	return a.signed(func(w http.ResponseWriter, _ *http.Request, _ *authNode, body []byte) {
		*called = append([]byte{}, body...)
		w.WriteHeader(http.StatusOK)
	})
}

// FuzzSigned sends a request that was signed correctly and then possibly
// changed in transit: other body, path, method, headers. The handler behind
// the middleware runs only when the signature verifies, with the key of the
// node, over exactly the method, path, node, timestamp, nonce and wire body
// the request carries; and then it gets that body decoded.
func FuzzSigned(f *testing.F) {
	body := []byte(`{"agent":{"version":"1.4.0"},"plan_version":"pv-1","state":"running"}`)
	f.Add(body, []byte(nil), uint8(0), "", "", int64(0))
	f.Add(gzipBytes(body), []byte(nil), uint8(1), "gzip", "", int64(0))
	f.Add(body, []byte(" "), uint8(0), "", "", int64(0))
	f.Add(body, []byte(nil), uint8(2), "", "", int64(0))
	f.Add(body, []byte(nil), uint8(3), "", "nonce", int64(0))
	f.Add(body, []byte(nil), uint8(4), "", "", int64(91_000))
	f.Add(body, []byte(nil), uint8(5), "", "", int64(-91_000))
	f.Add(body, []byte(nil), uint8(6), "", "", int64(0))
	f.Add(body, []byte(nil), uint8(7), "deflate", "", int64(0))
	f.Add([]byte{}, []byte(nil), uint8(8), "", "", int64(0))

	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{21}, ed25519.SeedSize))
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{22}, ed25519.SeedSize))
	replaced := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{23}, ed25519.SeedSize))
	nodeID := uuid.MustParse("0193a5b0-7c1e-7000-8000-00000000abcd")
	keys := []identityKey{{id: uuid.New(), pub: priv.Public().(ed25519.PublicKey)}, {id: uuid.New(), pub: replaced.Public().(ed25519.PublicKey), replaced: true}}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	f.Fuzz(func(t *testing.T, signedBody, appended []byte, mode uint8, encoding, nonce string, skewMs int64) {
		if nonce == "" {
			nonce = "bm9uY2Utbm9uY2UtMQ"
		}
		method, path, node := http.MethodPost, protocol.PathHeartbeat, nodeID.String()
		ts := now.UnixMilli() + skewMs
		key := priv
		switch mode % 10 {
		case 2:
			key = other
		case 6:
			key = replaced
		}
		sig := protocol.Sign(key, protocol.RequestSigningMessage(method, path, node, ts, nonce, signedBody))
		wire := append(append([]byte{}, signedBody...), appended...)
		r := httptest.NewRequest(method, path, bytes.NewReader(wire))
		r.Header.Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))
		r.Header.Set(protocol.HeaderNode, node)
		r.Header.Set(protocol.HeaderTimestamp, strconv.FormatInt(ts, 10))
		r.Header.Set(protocol.HeaderNonce, nonce)
		r.Header.Set(protocol.HeaderSignature, sig)
		if encoding != "" {
			r.Header.Set("Content-Encoding", encoding)
		}
		switch mode % 10 {
		case 1:
			r.URL.Path, r.RequestURI = protocol.PathResults, protocol.PathResults
		case 3:
			r.Method = http.MethodPut
		case 8:
			r.Header.Set(protocol.HeaderNode, uuid.NewString())
		case 9:
			r.Header.Set(protocol.HeaderProtocol, "2")
		}

		var got []byte
		h := fuzzAPI(now, keys, nodeID, &got)
		w := httptest.NewRecorder()
		h(w, r)
		if got == nil {
			untouched := mode%10 == 0 && len(appended) == 0 && encoding == "" && skewMs == 0 && len(nonce) >= 8 && len(nonce) <= 64
			for i := 0; i < len(nonce); i++ {
				untouched = untouched && nonce[i] > 0x20 && nonce[i] < 0x7f
			}
			if untouched {
				t.Fatalf("a correctly signed request was refused: %d %s", w.Code, w.Body.Bytes())
			}
			if w.Code == http.StatusOK {
				t.Fatal("200 without the handler")
			}
			var e protocol.ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Code == "" {
				t.Fatalf("refusal %d without an error body: %s", w.Code, w.Body.Bytes())
			}
			return
		}
		// The handler ran: re-verify from what the request carried.
		hts, _ := strconv.ParseInt(r.Header.Get(protocol.HeaderTimestamp), 10, 64)
		msg := protocol.RequestSigningMessage(r.Method, r.URL.RequestURI(), r.Header.Get(protocol.HeaderNode), hts, r.Header.Get(protocol.HeaderNonce), wire)
		if protocol.Verify(priv.Public().(ed25519.PublicKey), msg, r.Header.Get(protocol.HeaderSignature)) != nil {
			t.Fatalf("handler ran for a request whose signature does not verify with the node key (mode %d)", mode%10)
		}
		if d := time.UnixMilli(hts).Sub(now); d > protocol.MaxClockSkew || d < -protocol.MaxClockSkew {
			t.Fatalf("handler ran for a timestamp %s off", d)
		}
		want, err := decodeBody(wire, encoding, protocol.MaxRequestBytes)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("handler got %d bytes, the decoded wire body has %d (%v)", len(got), len(want), err)
		}
		// The same request again is a replay.
		w2 := httptest.NewRecorder()
		got = nil
		r2 := r.Clone(context.Background())
		r2.Body = io.NopCloser(bytes.NewReader(wire))
		h2 := h
		h2(w2, r2)
		if got != nil {
			t.Fatal("replayed request reached the handler")
		}
	})
}

// FuzzResultBatch decodes an upload like handleResults and runs every result
// through validateResult and sanitizeResult. An accepted result encodes
// again, and every free-text field is within its documented bound and stays
// valid UTF-8 when it was.
func FuzzResultBatch(f *testing.F) {
	ok := validPing()
	ok.ID, ok.TaskID, ok.Target = "0193a5b0-7c1e-7000-8000-000000000011", "0193a5b0-7c1e-7000-8000-000000000012", "0193a5b0-7c1e-7000-8000-000000000013"
	ok.StartedAt = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	dns := ok
	dns.Type, dns.Ping = protocol.TypeDNS, nil
	dns.DNS = &protocol.DNSResult{QName: strings.Repeat("ä", 200), QType: "AAAA", RCode: "NOERROR", Answers: []string{"2001:db8::1", strings.Repeat("x", 300)}, Transport: "doh"}
	trace := ok
	trace.Type, trace.Ping = protocol.TypeTraceroute, nil
	trace.Traceroute = &protocol.TracerouteResult{Method: "icmp", Hops: []protocol.TracerouteHop{{TTL: 1, Addrs: []string{"192.0.2.1"}, Masked: []string{"private"}, RTTsMs: []float64{1.5}}}}
	for _, r := range []protocol.Result{ok, dns, trace} {
		raw, _ := json.Marshal(protocol.ResultBatch{BatchID: "b", NodeID: "n", Results: []protocol.Result{r}})
		f.Add(raw)
	}
	f.Add([]byte(`{"results":[{"id":"0193a5b0-7c1e-7000-8000-000000000011","target":"0193a5b0-7c1e-7000-8000-000000000013","type":"http","success":true,"http":{"status_code":200,"url":"` + strings.Repeat("é", 400) + `"},"error_detail":"` + strings.Repeat("€", 100) + `"}]}`))
	f.Add([]byte(`{"results":[{"id":"x","type":"ping","duration_ms":1e308}]}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var batch protocol.ResultBatch
		if json.Unmarshal(raw, &batch) != nil {
			return
		}
		for i := range batch.Results {
			r := &batch.Results[i]
			if validateResult(r) != "" {
				continue
			}
			before := map[string]bool{}
			for name, s := range textFields(r) {
				before[name] = utf8.ValidString(s.v)
			}
			sanitizeResult(r)
			for name, s := range textFields(r) {
				if len(s.v) > s.max {
					t.Fatalf("%s has %d bytes, bound %d", name, len(s.v), s.max)
				}
				if before[name] && !utf8.ValidString(s.v) {
					t.Fatalf("%s was valid UTF-8 and is not after clipping: %q", name, s.v)
				}
			}
			if r.DNS != nil && len(r.DNS.Answers) > 16 {
				t.Fatalf("%d answers kept", len(r.DNS.Answers))
			}
			if _, err := json.Marshal(r); err != nil {
				t.Fatalf("accepted result does not encode: %v", err)
			}
			if validateResult(r) != "" {
				t.Fatal("sanitizing made an accepted result invalid")
			}
		}
	})
}

type bounded struct {
	v   string
	max int
}

// textFields lists the free-text fields sanitizeResult clips, with their
// bounds.
func textFields(r *protocol.Result) map[string]bounded {
	m := map[string]bounded{"error_detail": {r.ErrorDetail, 200}, "error_class": {string(r.ErrorClass), 48}}
	if d := r.DNS; d != nil {
		m["dns.qname"], m["dns.qtype"], m["dns.rcode"] = bounded{d.QName, 255}, bounded{d.QType, 16}, bounded{d.RCode, 16}
		m["dns.transport"], m["dns.server"], m["dns.nsid"] = bounded{d.Transport, 8}, bounded{d.Server, 255}, bounded{d.NSID, 128}
		for i, a := range d.Answers {
			m["dns.answer"+strconv.Itoa(i)] = bounded{a, 255}
		}
	}
	if h := r.HTTP; h != nil {
		m["http.url"], m["http.method"], m["http.version"] = bounded{h.URL, 512}, bounded{h.Method, 8}, bounded{h.HTTPVersion, 8}
		m["http.tls"], m["http.alpn"], m["http.phase"] = bounded{h.TLSVersion, 16}, bounded{h.ALPN, 32}, bounded{h.FailedPhase, 16}
	}
	if s := r.TLS; s != nil {
		m["tls.sni"], m["tls.version"], m["tls.cipher"] = bounded{s.ServerName, 255}, bounded{s.Version, 16}, bounded{s.CipherSuite, 64}
		m["tls.alpn"], m["tls.issuer"], m["tls.subject"] = bounded{s.ALPN, 32}, bounded{s.Issuer, 255}, bounded{s.Subject, 255}
		m["tls.fp"], m["tls.key"] = bounded{s.LeafFingerprint, 64}, bounded{s.KeyType, 32}
	}
	if tr := r.Traceroute; tr != nil {
		m["trace.method"], m["trace.hash"] = bounded{tr.Method, 8}, bounded{tr.PathHash, 64}
		for i, h := range tr.Hops {
			m["trace.icmp"+strconv.Itoa(i)] = bounded{h.ICMPErr, 32}
		}
	}
	if p := r.Ping; p != nil {
		m["ping.method"] = bounded{p.Method, 16}
	}
	if q := r.QUIC; q != nil {
		m["quic.version"], m["quic.alpn"] = bounded{q.QUICVersion, 16}, bounded{q.ALPN, 32}
	}
	if n := r.NTP; n != nil {
		m["ntp.ref"] = bounded{n.ReferenceID, 32}
	}
	return m
}
