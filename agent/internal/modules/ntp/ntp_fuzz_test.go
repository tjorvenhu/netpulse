package ntp

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz tests of the NTP module: the reply a server sends and the params of a
// plan. go test runs the seeds only; .github/workflows/fuzz.yml runs the
// fuzzers on a schedule.

func FuzzParseReply(f *testing.F) {
	for _, s := range []string{
		// Stratum 2 server, version 4, mode 4 (constructed from RFC 5905).
		"240203e800000a1e0000052bc0000201eb1d3f0a1c28f5c3" + "0102030405060708" + "eb1d3f1b2b020c4a" + "eb1d3f1b2b03a1f0",
		// Kiss-of-death RATE, stratum 0.
		"e40000000000000000000000524154450000000000000000" + "0102030405060708" + "0000000000000000" + "0000000000000000",
		// Stratum 1 with reference "GPS\0".
		"240106e900000000000000014750530000000000000000000102030405060708eb1d3f1b00000000eb1d3f1b00000001",
		// Era 1 timestamps (top bit clear).
		"2402000000000000000000000a00000100000000000000000102030405060708" + "0000000100000000" + "7fffffffffffffff",
	} {
		b, err := hex.DecodeString(s)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add(make([]byte, 47))
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := parseReply(b)
		if err != nil {
			if len(b) >= packetSize && b[0]>>3&7 >= 1 && b[0]>>3&7 <= 4 {
				t.Fatalf("valid header refused: %v", err)
			}
			return
		}
		switch {
		case len(b) < packetSize:
			t.Fatalf("%d bytes accepted", len(b))
		case r.version < 1 || r.version > 4 || r.leap < 0 || r.leap > 3 || r.mode < 0 || r.mode > 7 || r.stratum < 0 || r.stratum > 255:
			t.Fatalf("header %+v", r)
		case r.rootDelay < 0 || r.rootDispersion < 0 || r.rootDelay > 65536*time.Second:
			t.Fatalf("root delay %v dispersion %v", r.rootDelay, r.rootDispersion)
		}
		for _, ts := range []time.Time{r.receive, r.transmit} {
			if !ts.IsZero() && (ts.Year() < 1968 || ts.Year() > 2105) {
				t.Fatalf("timestamp %v outside the eras 0 and 1", ts)
			}
		}
		id := r.referenceID()
		if len(id) > 15 {
			t.Fatalf("reference id %q", id)
		}
		for i := 0; i < len(id); i++ {
			if id[i] < 0x20 || id[i] > 0x7e {
				t.Fatalf("reference id %q is not printable", id)
			}
		}
		var d protocol.NTPResult
		fill(&d, r, time.Second, time.Millisecond)
		for _, v := range []float64{d.OffsetMs, d.DelayMs, d.RootDelayMs, d.RootDispMs} {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("value %v in %+v", v, d)
			}
		}
		if d.Synchronized && (r.leap == 3 || r.stratum < 1 || r.stratum > 15) {
			t.Fatalf("unsynchronized server reported as synchronized: %+v", d)
		}
	})
}

func FuzzParams(f *testing.F) {
	for _, p := range []string{``, `{}`, `{"samples":4}`, `{"samples":5}`, `{"samples":-1}`, `{"x":1}`} {
		f.Add([]byte(p), "time.example.org", 123, false)
	}
	f.Add([]byte(`{}`), "time.example.org", 1234, true)
	f.Fuzz(func(t *testing.T, raw []byte, host string, port int, anchor bool) {
		c, err := parse(protocol.Target{ID: "tg", Host: host, Port: port, Anchor: anchor}, raw)
		if err != nil {
			return
		}
		if c.samples < 1 || c.samples > protocol.NTPMaxSamples || c.port < 1 || c.port > 65535 || (!anchor && c.port != 123) {
			t.Fatalf("config %+v accepted", c)
		}
		cost := (&Module{}).Cost(protocol.Target{Host: host, Port: port, Anchor: anchor}, json.RawMessage(raw))
		if cost.Packets != c.samples || cost.Bytes <= 0 {
			t.Fatalf("cost %+v for %d samples", cost, c.samples)
		}
	})
}
