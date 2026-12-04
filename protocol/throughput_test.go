package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestThroughputToken(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	node := "01890a5d-ac96-774b-bcce-b302099a8057"
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	tok := MintThroughputToken(key, node, now.Add(2*time.Hour))

	got, exp, err := VerifyThroughputToken(key, tok, now)
	if err != nil || got != node || !exp.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("verify = %q %v %v", got, exp, err)
	}
	flip := func(s string, i int) string {
		b := []byte(s)
		if b[i] == 'A' {
			b[i] = 'B'
		} else {
			b[i] = 'A'
		}
		return string(b)
	}
	other := MintThroughputToken(key, "01890a5d-ac96-774b-bcce-b302099a8058", now.Add(2*time.Hour))
	cases := []struct {
		name  string
		token string
		key   []byte
		at    time.Time
		want  error
	}{
		{"wrong key", tok, []byte("another key of thirty-two bytes."), now, ErrThroughputTokenSignature},
		{"expired", tok, key, now.Add(2*time.Hour + MaxClockSkew + time.Second), ErrThroughputTokenExpired},
		{"within skew", tok, key, now.Add(2*time.Hour + MaxClockSkew), nil},
		{"signature changed", flip(tok, len(tok)-3), key, now, ErrThroughputTokenSignature},
		{"node swapped", strings.Replace(tok, node, "01890a5d-ac96-774b-bcce-b302099a8058", 1), key, now, ErrThroughputTokenSignature},
		{"other node", other, key, now, nil},
		{"upper case node", strings.Replace(tok, "ac96", "AC96", 1), key, now, ErrThroughputTokenMalformed},
		{"no prefix", strings.TrimPrefix(tok, "v1."), key, now, ErrThroughputTokenMalformed},
		{"extra part", tok + ".x", key, now, ErrThroughputTokenMalformed},
		{"empty", "", key, now, ErrThroughputTokenMalformed},
		{"expiry padded", strings.Replace(tok, ".1", ".01", 1), key, now, ErrThroughputTokenMalformed},
		{"too long", tok + strings.Repeat("A", 300), key, now, ErrThroughputTokenMalformed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := VerifyThroughputToken(c.key, c.token, c.at)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
}

func TestValidThroughputNonce(t *testing.T) {
	for s, want := range map[string]bool{
		"abcdefghijklmnop":      true,
		"abc-def_ghi0123456":    true,
		"short":                 false,
		strings.Repeat("a", 64): true,
		strings.Repeat("a", 65): false,
		"abcdefghijklmno=":      false,
		"abcdefghijklmn\r\n":    false,
	} {
		if got := ValidThroughputNonce(s); got != want {
			t.Errorf("ValidThroughputNonce(%q) = %v", s, got)
		}
	}
}

// TestThroughputWireShape pins the JSON names of the additive fields.
func TestThroughputWireShape(t *testing.T) {
	retrans := int64(3)
	r := Result{Type: TypeThroughput, Throughput: &ThroughputResult{Direction: "download", HTTPVersion: "2", Streams: 1,
		Bytes: 1000, TransferMs: 10, Mbps: 0.8, TCPRetransmits: &retrans, LimitedBy: "bytes"}}
	b, _ := json.Marshal(r)
	for _, want := range []string{`"throughput":{`, `"transfer_ms":10`, `"mbps":0.8`, `"tcp_retransmits":3`, `"limited_by":"bytes"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("result JSON %s lacks %s", b, want)
		}
	}
	p := Plan{Throughput: &ThroughputGrant{Hosts: []string{"speed.example.org"}, Token: "t"}, NetworkType: NetMobile}
	b, _ = json.Marshal(p)
	for _, want := range []string{`"throughput":{"hosts":["speed.example.org"],"token":"t"`, `"network_type":"MOB"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("plan JSON %s lacks %s", b, want)
		}
	}
	b, _ = json.Marshal(Plan{})
	if strings.Contains(string(b), "throughput") || strings.Contains(string(b), "network_type") {
		t.Errorf("empty plan JSON %s names throughput fields", b)
	}
}
