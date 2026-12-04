package protocol

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// Fuzz tests of everything the agent and the controller read from the other
// side before or while checking a signature. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzers on a schedule.

// fuzzKey is a fixed key pair, so a failing input can be replayed.
func fuzzKey(seed byte) (ControllerKey, ed25519.PrivateKey) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	pub := priv.Public().(ed25519.PublicKey)
	return ControllerKey{KeyID: "ck-" + KeyFingerprint(pub), PublicKey: EncodePublicKey(pub)}, priv
}

var fuzzNow = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func FuzzVerifyKeyList(f *testing.F) {
	trusted, priv := fuzzKey(1)
	other, _ := fuzzKey(2)
	list, _ := json.Marshal(KeyList{NodeID: "0193a5b0-7c1e-7000-8000-000000000001", IssuedAt: fuzzNow,
		ControllerKeys: []ControllerKey{trusted, other}})
	f.Add(list, trusted.KeyID, "", "0193a5b0-7c1e-7000-8000-000000000001", true)
	f.Add(list, trusted.KeyID, "", "another-node", true)
	f.Add(list, other.KeyID, "", "0193a5b0-7c1e-7000-8000-000000000001", true)
	f.Add([]byte(`{"node_id":"n1","issued_at":"2026-12-04T12:00:00Z","controller_keys":[{"key_id":"a","public_key":"x","not_after":"2020-01-01T00:00:00Z"}]}`), trusted.KeyID, "", "n1", true)
	f.Add([]byte(`{"node_id":1}`), trusted.KeyID, "", "n1", true)
	f.Add([]byte(`not json`), trusted.KeyID, "AAAA", "n1", false)
	f.Add(list, trusted.KeyID, Sign(priv, list), "0193a5b0-7c1e-7000-8000-000000000001", false)

	f.Fuzz(func(t *testing.T, raw []byte, keyID, sig, nodeID string, signIt bool) {
		if signIt {
			sig = Sign(priv, KeyListSigningMessage(raw))
		}
		s := SignedKeyList{KeyList: raw, Signatures: []KeySignature{{KeyID: keyID, Signature: sig}}}
		got, err := VerifyKeyList(s, []ControllerKey{trusted}, nodeID, fuzzNow)
		genuine := keyID == trusted.KeyID && Verify(priv.Public().(ed25519.PublicKey), KeyListSigningMessage(raw), sig) == nil
		if err == nil {
			if !genuine {
				t.Fatalf("list accepted without a valid signature of the trusted key (key %q)", keyID)
			}
			if got.NodeID != nodeID {
				t.Fatalf("list for node %q accepted for %q", got.NodeID, nodeID)
			}
			return
		}
		if !genuine && !errors.Is(err, ErrBadSignature) {
			t.Fatalf("unsigned list refused with %v, want ErrBadSignature", err)
		}
	})
}

func FuzzResponseSignatures(f *testing.F) {
	trusted, priv := fuzzKey(3)
	f.Add("", 200, "POST", PathHeartbeat, "0193a5b0-7c1e-7000-8000-000000000001", "bm9uY2Vub25jZQ", int64(1764849600000), []byte(`{"ok":true}`), byte(1))
	f.Add("ck-1=AAAA,ck-2=BBBB==", 403, "GET", PathPlan, "", "", int64(0), []byte(nil), byte(0))
	f.Add("ck-1=AAAA, =x", 500, "get", "/agent/v1/plan?x=1", "node\n", "nonce with space", int64(-1), []byte("x"), byte(3))
	f.Add(strings.Repeat("a=b,", 10), 401, "POST", PathResults, "n", "n", int64(1), []byte("{}"), byte(5))
	f.Add("a=b,,c=d", 200, "POST", PathEnroll, "", "x", int64(7), []byte("{}"), byte(2))

	f.Fuzz(func(t *testing.T, header string, status int, method, path, node, nonce string, ts int64, body []byte, mode byte) {
		if f := ResponseField(node); f != "" && f != node {
			t.Fatalf("ResponseField changed %q to %q", node, f)
		}
		for i := 0; i < len(ResponseField(nonce)); i++ {
			if c := nonce[i]; c < 0x21 || c > 0x7e {
				t.Fatalf("ResponseField kept byte %#x", c)
			}
		}
		msg := ResponseSigningMessage(status, method, path, node, nonce, ts, body)
		real := trusted.KeyID + "=" + Sign(priv, msg)
		switch mode % 4 {
		case 1:
			header = real
		case 2:
			header = real + "," + header
		case 3:
			if header != "" {
				header = header + "," + real
			}
		}

		sigs, perr := ParseResponseSignatures(header)
		if perr == nil {
			if len(sigs) == 0 || len(sigs) > MaxResponseSignatures {
				t.Fatalf("%d signatures parsed from %q", len(sigs), header)
			}
			for _, s := range sigs {
				if s.KeyID == "" || s.Signature == "" || strings.Contains(s.KeyID, ",") || strings.Contains(s.KeyID, "=") || strings.Contains(s.Signature, ",") {
					t.Fatalf("malformed entry %+v from %q", s, header)
				}
			}
			again, err := ParseResponseSignatures(FormatResponseSignatures(sigs))
			if err != nil || len(again) != len(sigs) {
				t.Fatalf("formatted signatures do not parse back: %v", err)
			}
			for i := range sigs {
				if strings.TrimSpace(sigs[i].KeyID) != strings.TrimSpace(again[i].KeyID) || strings.TrimSpace(sigs[i].Signature) != strings.TrimSpace(again[i].Signature) {
					t.Fatalf("round trip changed %+v to %+v", sigs[i], again[i])
				}
			}
		}

		err := VerifyResponse([]ControllerKey{trusted}, fuzzNow, msg, header)
		genuine := false
		for _, s := range sigs {
			if s.KeyID == trusted.KeyID && Verify(priv.Public().(ed25519.PublicKey), msg, s.Signature) == nil {
				genuine = true
			}
		}
		if (err == nil) != genuine {
			t.Fatalf("VerifyResponse = %v, but a genuine signature among the parsed ones: %v", err, genuine)
		}
		if mode%4 == 1 && err != nil {
			t.Fatalf("own signature alone refused: %v", err)
		}
		// Any other message, also one that differs only in the status or
		// the body, must not verify with these signatures.
		if VerifyResponse([]ControllerKey{trusted}, fuzzNow, ResponseSigningMessage(status+1, method, path, node, nonce, ts, body), header) == nil {
			t.Fatal("signature of one status verifies for another")
		}
		if VerifyResponse([]ControllerKey{trusted}, fuzzNow, ResponseSigningMessage(status, method, path, node, nonce, ts, append(append([]byte(nil), body...), 'x')), header) == nil {
			t.Fatal("signature of one body verifies for another")
		}
	})
}

func FuzzDecodePublicKey(f *testing.F) {
	k, priv := fuzzKey(4)
	f.Add(k.PublicKey, []byte("message"), Sign(priv, []byte("message")))
	f.Add("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", []byte(""), "")
	f.Add("not base64!", []byte("x"), "AAAA")
	f.Add(k.PublicKey[:20]+"\n"+k.PublicKey[20:], []byte("m"), strings.Repeat("A", 88))

	f.Fuzz(func(t *testing.T, s string, msg []byte, sig string) {
		pub, err := DecodePublicKey(s)
		if err == nil {
			if len(pub) != ed25519.PublicKeySize {
				t.Fatalf("decoded key of %d bytes", len(pub))
			}
			back, err := DecodePublicKey(EncodePublicKey(pub))
			if err != nil || !back.Equal(pub) {
				t.Fatalf("encoded key does not decode to itself: %v", err)
			}
			if len(KeyFingerprint(pub)) != 16 {
				t.Fatal("fingerprint is not 16 hex characters")
			}
		}
		// A signature over msg by the fixed key verifies for msg only.
		own := Sign(priv, msg)
		pk := priv.Public().(ed25519.PublicKey)
		if Verify(pk, msg, own) != nil {
			t.Fatal("own signature does not verify")
		}
		if Verify(pk, append(append([]byte(nil), msg...), 0), own) == nil {
			t.Fatal("signature verifies for a longer message")
		}
		if err == nil {
			_ = Verify(pub, msg, sig)
		}
	})
}

func FuzzReleaseManifest(f *testing.F) {
	pub := func(seed byte) ed25519.PublicKey {
		return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, 32)).Public().(ed25519.PublicKey)
	}
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{5}, 32))
	sum := sha256.Sum256([]byte("binary"))
	hexSum := string(hexOf(sum[:]))
	good, _ := json.Marshal(ReleaseManifest{Version: "1.4.0", OS: "linux", Arch: "amd64", SHA256: hexSum, Size: 9_000_000})
	f.Add("1.4.0", good, "linux", "amd64", hexSum, int64(9_000_000), true)
	f.Add("1.4.0", good, "linux", "amd64", strings.ToUpper(hexSum), int64(9_000_000), false)
	f.Add("1.4.0-rc.1", []byte(`{"version":"1.4.0-rc.1","os":"linux","arch":"arm","sha256":"`+hexSum+`","size":1,"extra":1}`), "linux", "arm", hexSum, int64(1), true)
	f.Add("1.4.0", []byte(`{"version":"1.4.0","os":"Linux","arch":"amd64","sha256":"`+hexSum+`","size":-1}`), "Linux", "amd64", hexSum, int64(-1), true)
	f.Add("", []byte(`null`), "", "", "", int64(0), false)
	f.Add("1.4.0", []byte(`{"version":"1.4.0"}{"version":"2.0.0"}`), "linux", "amd64", hexSum, int64(1), true)

	f.Fuzz(func(t *testing.T, version string, manifest []byte, osName, arch, sha string, size int64, signIt bool) {
		art := ReleaseArtifact{OS: osName, Arch: arch, SHA256: sha, Size: size, Manifest: manifest}
		if signIt {
			art.Signature = Sign(priv, ReleaseSigningMessage(manifest))
		}
		m, err := CheckReleaseManifest(version, art)
		if err == nil {
			if m.Version != version || m.OS != osName || m.Arch != arch || m.SHA256 != strings.ToLower(sha) || m.Size != size {
				t.Fatalf("manifest %+v accepted for artifact %+v of %q", m, art, version)
			}
			if m.Size < 1 || m.Size > MaxReleaseBytes || len(m.SHA256) != 64 {
				t.Fatalf("manifest outside the bounds accepted: %+v", m)
			}
		}
		keys := []ed25519.PublicKey{pub(6), priv.Public().(ed25519.PublicKey)}
		vm, verr := VerifyReleaseArtifact(version, art, keys)
		switch {
		case !signIt && verr == nil:
			t.Fatal("unsigned artifact verified")
		case signIt && (verr == nil) != (err == nil):
			t.Fatalf("signed artifact: verify %v, check %v", verr, err)
		case verr == nil && vm != m:
			t.Fatalf("verify returned %+v, check %+v", vm, m)
		}
		if _, err := VerifyReleaseArtifact(version, art, []ed25519.PublicKey{pub(6)}); err == nil {
			t.Fatal("artifact verified with a key that did not sign it")
		}
	})
}

func hexOf(b []byte) []byte {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&0xf])
	}
	return out
}

func FuzzCompareVersions(f *testing.F) {
	for _, s := range [][3]string{
		{"1.0.0", "1.0.0-rc.1", "1.0.0-alpha"},
		{"0.9.12", "0.10.0", "0.10.0+build.7"},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-alpha.10"},
		{"dev", "v1.0.0", "1.0"},
		{"18446744073709551616.0.0", "1.0.0-18446744073709551616", "1.0.0-01"},
		{"1.0.0-0.3.7", "1.0.0-x.7.z.92", "1.0.0-x-y-z.--"},
	} {
		f.Add(s[0], s[1], s[2])
	}
	f.Fuzz(func(t *testing.T, a, b, c string) {
		ab, errAB := CompareVersions(a, b)
		ba, errBA := CompareVersions(b, a)
		if (errAB == nil) != (errBA == nil) {
			t.Fatalf("compare(%q,%q) err %v, reverse err %v", a, b, errAB, errBA)
		}
		if errAB != nil {
			if ValidVersion(a) && ValidVersion(b) && !strings.Contains(errAB.Error(), "semantic") {
				t.Fatalf("valid versions %q %q: %v", a, b, errAB)
			}
			return
		}
		if !ValidVersion(a) || !ValidVersion(b) {
			t.Fatalf("compared %q and %q, which are not both valid", a, b)
		}
		if ab != -ba || ab < -1 || ab > 1 {
			t.Fatalf("compare(%q,%q)=%d, reverse %d", a, b, ab, ba)
		}
		if aa, _ := CompareVersions(a, a); aa != 0 {
			t.Fatalf("compare(%q,%q)=%d", a, a, aa)
		}
		bc, errBC := CompareVersions(b, c)
		ac, errAC := CompareVersions(a, c)
		if errBC == nil && errAC == nil && ab <= 0 && bc <= 0 && ac > 0 {
			t.Fatalf("not transitive: %q <= %q <= %q but %q > %q", a, b, c, a, c)
		}
	})
}

func FuzzParseReleaseKeys(f *testing.F) {
	k1, _ := fuzzKey(7)
	k2, _ := fuzzKey(8)
	f.Add(k1.PublicKey + "," + k2.PublicKey)
	f.Add(k1.PublicKey + " " + k1.PublicKey + "\n")
	f.Add(",,, ")
	f.Add("abc," + k1.PublicKey)
	f.Fuzz(func(t *testing.T, s string) {
		keys, err := ParseReleaseKeys(s)
		if err != nil {
			return
		}
		for i, k := range keys {
			if len(k) != ed25519.PublicKeySize {
				t.Fatalf("key of %d bytes", len(k))
			}
			for _, o := range keys[:i] {
				if o.Equal(k) {
					t.Fatal("duplicate key kept")
				}
			}
		}
	})
}

// FuzzPlanJSON decodes a plan and a result batch like both sides do and
// checks that what decodes also encodes and decodes to the same value.
func FuzzPlanJSON(f *testing.F) {
	plan, _ := json.Marshal(Plan{Version: "pv-1", NodeID: "n1", IssuedAt: fuzzNow, ExpiresAt: fuzzNow.Add(time.Hour),
		Tasks: []Task{{ID: "t1", Type: TypeDNS, ConfigVersion: 1, Target: Target{ID: "x", Host: "1.1.1.1", Port: 53, Category: "dns_resolver"},
			Params: json.RawMessage(`{"qname":"example.org","qtype":"AAAA"}`), IntervalSec: 60, JitterSec: 10, TimeoutMs: 5000, Priority: 50, Bucket: "regional"}},
		Jobs:      []Job{{ID: "j1", Type: TypePing, ConfigVersion: 1, NotBefore: fuzzNow, NotAfter: fuzzNow.Add(time.Minute), Repeat: 3}},
		Blocklist: []string{"192.0.2.0/24", ".example.net"}})
	f.Add(plan)
	f.Add([]byte(`{"version":"x","tasks":[{"params":{"a":[1,2,{"b":null}]}}],"issued_at":"9999-12-31T23:59:59.999999999+14:00"}`))
	f.Add([]byte(`{"batch_id":"b","node_id":"n","results":[{"id":"r","type":"ping","ping":{"rtts_ms":[1.5,-1]},"started_at":"2026-12-04T12:00:00.123Z"}]}`))
	f.Add([]byte(`{"tasks":[{"params":"\u0000"}]}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var p Plan
		if json.Unmarshal(raw, &p) == nil {
			roundTrip(t, &p, &Plan{})
		}
		var b ResultBatch
		if json.Unmarshal(raw, &b) == nil {
			roundTrip(t, &b, &ResultBatch{})
		}
	})
}

func roundTrip[T any](t *testing.T, v *T, fresh *T) {
	t.Helper()
	first, err := json.Marshal(v)
	if err != nil {
		return // times outside the years 0 to 9999 do not encode
	}
	if err := json.Unmarshal(first, fresh); err != nil {
		t.Fatalf("encoded value does not decode: %v\n%s", err, first)
	}
	second, err := json.Marshal(fresh)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("round trip changed the value (%v):\n%s\n%s", err, first, second)
	}
}
