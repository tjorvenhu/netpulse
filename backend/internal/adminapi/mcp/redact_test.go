package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScrubText(t *testing.T) {
	s := scrubber{}.withTerms("netpulse-prod-7f9c:1", "netpulse-prod-7f9c", "abc")
	cases := []struct {
		name, in, want string
	}{
		{"ipv4", "dial tcp 203.0.113.9:443: refused", "dial tcp " + markIP + ":443: refused"},
		{"ipv4 in prefix", "prefix 198.51.100.0/24 withdrawn", "prefix " + markIP + "/24 withdrawn"},
		{"not an address", "version 999.1.1.1 and 1.2.3", "version 999.1.1.1 and 1.2.3"},
		{"ipv6", "lookup failed for 2001:db8::5 on resolver", "lookup failed for " + markIP + " on resolver"},
		{"ipv6 loopback in brackets", "listen [::1]:8080", "listen [" + markIP + "]:8080"},
		{"ipv6 mapped", "peer ::ffff:192.0.2.1 closed", "peer " + markIP + " closed"},
		{"ipv6 with trailing dot", "unreachable: 2001:db8:1::17.", "unreachable: " + markIP + "."},
		{"email", "mail to ops+alerts@example.org failed", "mail to " + markEmail + " failed"},
		{"url", "GET https://user:pw@api.example.net/v1?key=x: 500", "GET " + markURL + " 500"},
		{"nats url", "connect nats://nats.internal:4222", "connect " + markURL},
		{"host and port", "dial tcp: db-primary.internal:5432 refused", "dial tcp: " + markHost + ":5432 refused"},
		{"term", "netpulse-prod-7f9c:1 stopped reporting", markHost + " stopped reporting"},
		{"term host only", "process on netpulse-prod-7f9c is late", "process on " + markHost + " is late"},
		{"short term ignored", "abc stays", "abc stays"},
		{"timestamp", "Announced at 2026-12-04T10:00:00Z.", "Announced at 2026-12-04T10:00:00Z."},
		{"time of day", "between 10:00:00 and 11:30", "between 10:00:00 and 11:30"},
		{"uuid", "node 0193a4b2-7c1d-7e2f-9a3b-4c5d6e7f8a9b", "node 0193a4b2-7c1d-7e2f-9a3b-4c5d6e7f8a9b"},
		{"code with underscore", "nodes_offline:3", "nodes_offline:3"},
		{"plain", "The scheduler has not run for 42 minutes", "The scheduler has not run for 42 minutes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := s.text(c.in); got != c.want {
				t.Errorf("text(%q)\n got  %q\n want %q", c.in, got, c.want)
			}
		})
	}
}

func TestScrubValue(t *testing.T) {
	var v any
	if err := json.Unmarshal([]byte(`{"a":"10.0.0.1","list":["x@example.com",{"203.0.113.1":"k"}],"n":4,"ok":true,"none":null}`), &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(scrubber{}.value(v))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, leak := range []string{"10.0.0.1", "x@example.com", "203.0.113.1"} {
		if strings.Contains(got, leak) {
			t.Errorf("%s left in %s", leak, got)
		}
	}
	for _, keep := range []string{`"n":4`, `"ok":true`, `"none":null`} {
		if !strings.Contains(got, keep) {
			t.Errorf("%s lost in %s", keep, got)
		}
	}
}
