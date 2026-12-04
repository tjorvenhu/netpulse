package platform

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestSealerKeyRing(t *testing.T) {
	old, _ := NewSealer(testSecret(1))
	sealedOld := old.Seal([]byte("value"))

	ring, err := NewSealer(testSecret(2), testSecret(1), testSecret(2))
	if err != nil {
		t.Fatal(err)
	}
	if len(ring.aeads) != 2 {
		t.Fatalf("the current key repeated as a previous key must be dropped, ring has %d keys", len(ring.aeads))
	}
	if got, err := ring.Open(sealedOld); err != nil || string(got) != "value" {
		t.Fatalf("a previous key must open: %q %v", got, err)
	}
	if _, err := old.Open(ring.Seal([]byte("v"))); err == nil {
		t.Fatal("the ring must seal with the current key")
	}

	out, resealed, err := ring.Reseal(sealedOld)
	if err != nil || !resealed {
		t.Fatalf("reseal: %v %v", resealed, err)
	}
	current, _ := NewSealer(testSecret(2))
	if got, err := current.Open(out); err != nil || string(got) != "value" {
		t.Fatalf("a resealed value must open with the current key alone: %v", err)
	}
	if again, resealed, err := ring.Reseal(out); err != nil || resealed || !bytes.Equal(again, out) {
		t.Fatal("a value on the current key must stay unchanged")
	}
	foreign, _ := NewSealer(testSecret(3))
	if _, _, err := ring.Reseal(foreign.Seal([]byte("x"))); !errors.Is(err, ErrSealed) {
		t.Fatalf("a value of an unknown key: %v", err)
	}
	if _, err := NewSealer(testSecret(2), []byte("short")); err == nil {
		t.Fatal("a previous key of the wrong length was accepted")
	}
}

func TestParseSecretKeyList(t *testing.T) {
	a := base64.StdEncoding.EncodeToString(testSecret(1))
	b := base64.RawURLEncoding.EncodeToString(testSecret(2))
	tests := []struct {
		in      string
		want    int
		wantErr string
	}{
		{"", 0, ""},
		{"  ", 0, ""},
		{a, 1, ""},
		{a + ", " + b + ",", 2, ""},
		{a + ",not-base64!", 0, "key 2"},
		{base64.StdEncoding.EncodeToString([]byte("short")), 0, "key 1"},
	}
	for _, tt := range tests {
		got, err := ParseSecretKeyList(tt.in)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%q: error %v, want one naming %q", tt.in, err, tt.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), a) {
				t.Errorf("%q: the error shows a key", tt.in)
			}
			continue
		}
		if err != nil || len(got) != tt.want {
			t.Errorf("%q: %d keys, %v; want %d", tt.in, len(got), err, tt.want)
		}
	}
}
