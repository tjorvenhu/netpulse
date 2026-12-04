package params

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

func TestThroughputParams(t *testing.T) {
	cases := []struct {
		raw    string
		anchor bool
		ok     bool
	}{
		{`{"direction":"download"}`, true, true},
		{`{"direction":"upload","http_version":"1.1","streams":4,"duration_sec":15,"max_bytes":209715200}`, true, true},
		{`{"direction":"download","http_version":"2"}`, true, true},
		{`{"direction":"download","http_version":"3"}`, true, false},
		{`{"direction":"download"}`, false, false},
		{`{"direction":"download","streams":5}`, true, false},
		{`{"direction":"download","url":"https://example.org/big.iso"}`, true, false},
	}
	for _, c := range cases {
		if err := Validate(protocol.TypeThroughput, json.RawMessage(c.raw), c.anchor); (err == nil) != c.ok {
			t.Errorf("Validate(%s, anchor %v) = %v, want ok %v", c.raw, c.anchor, err, c.ok)
		}
	}
}

func TestThroughputPortAndInterval(t *testing.T) {
	if got := MinIntervalSec(protocol.TypeThroughput); got != 21600 {
		t.Errorf("MinIntervalSec(throughput) = %d, want 21600", got)
	}
	cases := []struct {
		params     string
		configured int
		ports      []int
		want       int
	}{
		{`{}`, 0, []int{443}, 443},
		{`{}`, 0, []int{8443, 443}, 443},
		{`{}`, 0, []int{8443}, 0},
		{`{}`, 8443, []int{8443, 443}, 0},
	}
	for _, c := range cases {
		got, err := PortFor(protocol.TypeThroughput, json.RawMessage(c.params), c.configured, c.ports, true)
		if c.want == 0 {
			if !errors.Is(err, ErrPortUnavailable) {
				t.Errorf("PortFor(%s, %d, %v) = %d %v, want ErrPortUnavailable", c.params, c.configured, c.ports, got, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("PortFor(%s, %d, %v) = %d %v, want %d", c.params, c.configured, c.ports, got, err, c.want)
		}
	}
}
