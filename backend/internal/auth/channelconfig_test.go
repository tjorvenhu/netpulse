package auth

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

func TestChannelConfig(t *testing.T) {
	valid := []struct {
		kind    string
		in      ChannelConfig
		summary string
	}{
		{"email", ChannelConfig{Address: "Ops@Example.org", URL: "https://dropped.example"}, "ops@example.org"},
		{"webhook", ChannelConfig{URL: "https://hooks.example.org/in/abc123", Secret: "s3cr3t-value"}, "hooks.example.org"},
		{"discord", ChannelConfig{URL: "https://discord.com/api/webhooks/1/tokentoken", Secret: "dropped"}, "discord.com"},
		{"slack", ChannelConfig{URL: "https://hooks.slack.com/services/T/B/xyz"}, "hooks.slack.com"},
		{"matrix", ChannelConfig{Homeserver: "https://matrix.example.org", RoomID: "!abc:example.org", AccessToken: "syt_token"}, "!abc:example.org on matrix.example.org"},
	}
	box, err := NewChannelBox(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range valid {
		c, err := ValidateChannelConfig(tc.kind, tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.kind, err)
		}
		if got := c.Summary(tc.kind); got != tc.summary {
			t.Errorf("%s: summary %q, want %q", tc.kind, got, tc.summary)
		}
		for _, secret := range []string{"abc123", "tokentoken", "xyz", "syt_token", "s3cr3t"} {
			if strings.Contains(c.Summary(tc.kind), secret) {
				t.Errorf("%s: summary leaks %q", tc.kind, secret)
			}
		}
		if tc.kind == "email" && c.URL != "" || tc.kind == "discord" && c.Secret != "" {
			t.Errorf("%s: unused fields must be dropped: %+v", tc.kind, c)
		}
		id := uuid.New()
		enc, err := SealChannelConfig(box, id, c)
		if err != nil {
			t.Fatal(err)
		}
		if tc.in.URL != "" && bytes.Contains(enc, []byte(tc.in.URL)) {
			t.Fatalf("%s: config is stored in clear", tc.kind)
		}
		back, err := OpenChannelConfig(box, id, enc)
		if err != nil || back != c {
			t.Fatalf("%s: round trip: %+v %v", tc.kind, back, err)
		}
		if _, err := OpenChannelConfig(box, uuid.New(), enc); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("%s: a config must not open under another channel ID: %v", tc.kind, err)
		}
	}

	invalid := []struct {
		kind string
		in   ChannelConfig
	}{
		{"email", ChannelConfig{Address: "not an address"}},
		{"email", ChannelConfig{Address: "a@example.org\r\nBcc: b@example.org"}},
		{"webhook", ChannelConfig{URL: "http://hooks.example.org/x"}},
		{"webhook", ChannelConfig{URL: "https://user:pw@hooks.example.org/x"}},
		{"webhook", ChannelConfig{URL: "https://127.0.0.1/x"}},
		{"webhook", ChannelConfig{URL: "https://10.1.2.3/x"}},
		{"webhook", ChannelConfig{URL: "https://[::1]/x"}},
		{"webhook", ChannelConfig{URL: "https://169.254.169.254/latest/meta-data"}},
		{"webhook", ChannelConfig{URL: "https://localhost/x"}},
		{"slack", ChannelConfig{URL: "file:///etc/passwd"}},
		{"matrix", ChannelConfig{Homeserver: "https://matrix.example.org", RoomID: "room", AccessToken: "t"}},
		{"matrix", ChannelConfig{Homeserver: "https://matrix.example.org", RoomID: "!a:b"}},
		{"sms", ChannelConfig{Address: "a@example.org"}},
	}
	for _, tc := range invalid {
		_, err := ValidateChannelConfig(tc.kind, tc.in)
		var he *httpx.Error
		if !errors.As(err, &he) || he.Code != "validation" || len(he.Fields) == 0 {
			t.Errorf("%s %+v: want a validation problem with fields, got %v", tc.kind, tc.in, err)
		}
	}
}
