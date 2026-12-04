package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func testSecret(b byte) []byte { return bytes.Repeat([]byte{b}, SecretKeySize) }

func TestSealerRoundTrip(t *testing.T) {
	s, err := NewSealer(testSecret(1))
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range [][]byte{nil, []byte("x"), bytes.Repeat([]byte("secret "), 500)} {
		sealed := s.Seal(plain)
		if bytes.Contains(sealed, []byte("secret secret")) {
			t.Fatal("plaintext visible in sealed value")
		}
		got, err := s.Open(sealed)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("round trip changed the value")
		}
	}
	a, b := s.Seal([]byte("same")), s.Seal([]byte("same"))
	if bytes.Equal(a, b) {
		t.Fatal("two seals of the same value must differ (random nonce)")
	}
}

func TestSealerRejects(t *testing.T) {
	s, _ := NewSealer(testSecret(1))
	other, _ := NewSealer(testSecret(2))
	sealed := s.Seal([]byte("value"))

	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 1
	wrongVersion := append([]byte(nil), sealed...)
	wrongVersion[0] = 9

	tests := map[string][]byte{
		"empty":         nil,
		"truncated":     sealed[:10],
		"tampered":      tampered,
		"wrong version": wrongVersion,
	}
	for name, in := range tests {
		if _, err := s.Open(in); !errors.Is(err, ErrSealed) {
			t.Errorf("%s: got %v, want ErrSealed", name, err)
		}
	}
	if _, err := other.Open(sealed); !errors.Is(err, ErrSealed) {
		t.Errorf("other key: got %v, want ErrSealed", err)
	}
	if _, err := NewSealer([]byte("short")); err == nil {
		t.Error("a short key must be refused")
	}
}

func TestParseSecretKey(t *testing.T) {
	key := testSecret(7)
	for name, enc := range map[string]string{
		"std":     base64.StdEncoding.EncodeToString(key),
		"raw std": base64.RawStdEncoding.EncodeToString(key),
		"url":     base64.URLEncoding.EncodeToString(key),
		"spaces":  "  " + base64.StdEncoding.EncodeToString(key) + "\n",
	} {
		got, err := ParseSecretKey(enc)
		if err != nil || !bytes.Equal(got, key) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, bad := range map[string]string{
		"empty":      "",
		"not base64": "!!!!",
		"too short":  base64.StdEncoding.EncodeToString([]byte("short")),
		"too long":   base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 48)),
	} {
		if _, err := ParseSecretKey(bad); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestDeriveKeyIsPurposeBound(t *testing.T) {
	a, _ := DeriveKey(testSecret(1), "seal/v1")
	b, _ := DeriveKey(testSecret(1), "session/v1")
	if bytes.Equal(a, b) || bytes.Equal(a, testSecret(1)) {
		t.Fatal("derived keys must differ per purpose and from the secret")
	}
}

func TestRandomString(t *testing.T) {
	const alphabet = "abc"
	s := RandomString(300, alphabet)
	if len(s) != 300 || strings.Trim(s, alphabet) != "" {
		t.Fatalf("unexpected output %q", s)
	}
	if RandomString(20, alphabet) == RandomString(20, alphabet) {
		t.Fatal("two random strings are equal")
	}
}

func TestFakeClock(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	c := NewFakeClock(start)
	c.Advance(90 * time.Second)
	if got := c.Now(); !got.Equal(start.Add(90 * time.Second)) {
		t.Fatalf("got %v", got)
	}
}

func TestLoggerAddsRequestID(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, slog.LevelInfo)
	logger.InfoContext(WithRequestID(context.Background(), "req-123"), "hello")
	if !strings.Contains(buf.String(), `"request_id":"req-123"`) {
		t.Fatalf("request id missing: %s", buf.String())
	}
	buf.Reset()
	logger.With("module", "x").InfoContext(WithRequestID(context.Background(), "req-456"), "hello")
	if !strings.Contains(buf.String(), `"request_id":"req-456"`) || !strings.Contains(buf.String(), `"module":"x"`) {
		t.Fatalf("derived logger lost the request id: %s", buf.String())
	}
	if _, err := ParseLogLevel("loud"); err == nil {
		t.Fatal("unknown level must be an error")
	}
}
