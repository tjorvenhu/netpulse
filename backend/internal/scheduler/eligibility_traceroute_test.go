package scheduler

import (
	"encoding/json"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

func TestTracerouteMethodEligibility(t *testing.T) {
	base := protocol.Capabilities{Types: []protocol.MeasurementType{protocol.TypeTraceroute}, Traceroute: true}
	with := func(f func(*protocol.Capabilities)) *protocol.Capabilities {
		c := base
		f(&c)
		return &c
	}
	for _, tc := range []struct {
		name   string
		caps   *protocol.Capabilities
		params string
		ok     bool
	}{
		{"old agent with raw ICMP", with(func(c *protocol.Capabilities) { c.ICMPRaw = true }), `{}`, true},
		{"old agent without raw ICMP", &base, `{}`, false},
		{"windows: icmp through the IP helper API", with(func(c *protocol.Capabilities) { c.TracerouteMethods = []string{"icmp"} }), `{}`, true},
		{"windows: explicit icmp", with(func(c *protocol.Capabilities) { c.TracerouteMethods = []string{"icmp"} }), `{"method":"icmp"}`, true},
		{"windows: udp is not offered", with(func(c *protocol.Capabilities) { c.TracerouteMethods = []string{"icmp"} }), `{"method":"udp"}`, false},
		{"methods listed but empty", with(func(c *protocol.Capabilities) { c.TracerouteMethods = []string{} }), `{}`, false},
		{"tcp needs traceroute_tcp", with(func(c *protocol.Capabilities) { c.TracerouteMethods = []string{"icmp"} }), `{"method":"tcp"}`, false},
		{"tcp offered", with(func(c *protocol.Capabilities) { c.TracerouteTCP = true; c.TracerouteMethods = []string{"tcp"} }), `{"method":"tcp"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := supportsType(tc.caps, protocol.TypeTraceroute, json.RawMessage(tc.params))
			if v.ok() != tc.ok {
				t.Fatalf("eligible = %v, want %v (%+v)", v.ok(), tc.ok, v)
			}
		})
	}
}
