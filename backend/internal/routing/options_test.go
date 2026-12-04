package routing

import (
	"strings"
	"testing"
	"time"
)

func TestOptionsFromEnv(t *testing.T) {
	env := map[string]string{
		"NETPULSE_RIS_COLLECTORS":           "rrc25, rrc00.ripe.net,rrc00",
		"NETPULSE_RIS_RAW_ROWS_PER_SEC":     "250",
		"NETPULSE_RIS_SILENCE_TIMEOUT":      "45s",
		"NETPULSE_RIS_PEER_STATE":           "false",
		"NETPULSE_RPKI_URL":                 "http://routinator.internal:8323/json",
		"NETPULSE_RPKI_REFRESH":             "600",
		"NETPULSE_RPKI_MAX_SHRINK":          "0.5",
		"NETPULSE_RIPESTAT_URL":             "off",
		"NETPULSE_ROUTING_ORIGIN_MIN_PEERS": "8",
		"NETPULSE_ROUTING_SIBLINGS":         "AS64496+64497",
		"NETPULSE_ROUTING_LEAK_ENABLED":     "0",
	}
	o, err := OptionsFromEnv(func(k string) string { return env[k] }, "NetPulse", "https://observatory.example.org/")
	if err != nil {
		t.Fatal(err)
	}
	o.normalize()
	if got := strings.Join(o.RISCollectors, ","); got != "rrc00,rrc25" {
		t.Errorf("collectors %q", got)
	}
	if o.RISClient != "netpulse-observatory.example.org" {
		t.Errorf("client id %q", o.RISClient)
	}
	if o.RISRawRowsPerSec != 250 || o.RISSilenceTimeout != 45*time.Second || o.RISPeerState {
		t.Errorf("RIS options %+v", o)
	}
	// The ping must come well before the silence timeout.
	if o.RISPingInterval >= o.RISSilenceTimeout {
		t.Errorf("ping interval %s, silence timeout %s", o.RISPingInterval, o.RISSilenceTimeout)
	}
	if o.RPKIURL != "http://routinator.internal:8323/json" || o.RPKIRefresh != 10*time.Minute || o.RPKIMaxShrink != 0.5 {
		t.Errorf("RPKI options: %s %s %v", o.RPKIURL, o.RPKIRefresh, o.RPKIMaxShrink)
	}
	if !isOff(o.RIPEstatURL) {
		t.Errorf("RIPEstat URL %q", o.RIPEstatURL)
	}
	if o.Detect.OriginMinPeers != 8 || o.Detect.LeakEnabled || o.Detect.Siblings != "AS64496+64497" {
		t.Errorf("detector options %+v", o.Detect)
	}
	// What was not set keeps its default.
	d := DefaultOptions()
	if o.QueueWatched != d.QueueWatched || o.Warmup != d.Warmup || o.Detect.ChurnWindow != d.Detect.ChurnWindow {
		t.Error("defaults were not kept")
	}

	for name, env := range map[string]map[string]string{
		"not a duration": {"NETPULSE_RIS_SILENCE_TIMEOUT": "soon"},
		"not a number":   {"NETPULSE_RIS_RAW_ROWS_PER_SEC": "many"},
		"not a boolean":  {"NETPULSE_ROUTING_SEED": "perhaps"},
		"https for RIS":  {"NETPULSE_RIS_URL": "https://ris-live.ripe.net/v1/ws/"},
		"ftp for RPKI":   {"NETPULSE_RPKI_URL": "ftp://example.org/vrps.json"},
		"bad sibling":    {"NETPULSE_ROUTING_SIBLINGS": "AS1+two"},
	} {
		if _, err := OptionsFromEnv(func(k string) string { return env[k] }, "", ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOptionsNormalizeClampsNonsense(t *testing.T) {
	o := Options{RISSilenceTimeout: -1, QueueWatched: -5, RPKIMaxShrink: 7, RISBackoffMin: time.Minute, RISBackoffMax: time.Second, Warmup: -time.Second}
	o.Detect.VisibilityLossShare, o.Detect.VisibilityRecoverShare = 0.6, 0.4
	o.normalize()
	d := DefaultOptions()
	if o.RISSilenceTimeout != d.RISSilenceTimeout || o.QueueWatched != d.QueueWatched || o.RPKIMaxShrink != d.RPKIMaxShrink {
		t.Errorf("not clamped: %+v", o)
	}
	if o.RISBackoffMax < o.RISBackoffMin || o.Warmup != 0 {
		t.Errorf("backoff %s..%s, warm-up %s", o.RISBackoffMin, o.RISBackoffMax, o.Warmup)
	}
	// Recovery may not be easier to reach than loss, or there is no hysteresis.
	if o.Detect.VisibilityRecoverShare < o.Detect.VisibilityLossShare {
		t.Errorf("recover share %v below loss share %v", o.Detect.VisibilityRecoverShare, o.Detect.VisibilityLossShare)
	}
	if o.Detect.OriginMinPeers != d.Detect.OriginMinPeers {
		t.Errorf("detector defaults not filled: %+v", o.Detect)
	}
}

func TestDeriveClientID(t *testing.T) {
	tests := []struct{ brand, site, want string }{
		{"NetPulse", "https://observatory.example.org", "netpulse-observatory.example.org"},
		{"Net Pulse!", "https://example.org:8443/path?x=1", "net-pulse-example.org"},
		{"", "", "netpulse-routing"},
		{"NetPulse", "http://localhost:3000", "netpulse-routing"},
		{"NetPulse", "not a url", "netpulse-routing"},
	}
	for _, tc := range tests {
		if got := DeriveClientID(tc.brand, tc.site); got != tc.want {
			t.Errorf("DeriveClientID(%q, %q) = %q, want %q", tc.brand, tc.site, got, tc.want)
		}
	}
	// NETPULSE_RIS_CLIENT wins and is made safe for a URL.
	o := DefaultOptions()
	o.RISClient = "my observatory <ops@example.org>"
	o.normalize()
	if o.RISClient != "my-observatory-ops-example.org" {
		t.Errorf("client id %q", o.RISClient)
	}
}

func TestDetectorSettingsJSON(t *testing.T) {
	d := DefaultDetectorOptions()
	err := applyDetectorJSON(&d, []byte(`{"routing_origin_min_peers": 9, "routing_origin_window": "20m", "routing_leak_enabled": false, "routing_churn_factor": 12.5, "unknown_key": 1}`))
	if err != nil {
		t.Fatal(err)
	}
	if d.OriginMinPeers != 9 || d.OriginWindow != 20*time.Minute || d.LeakEnabled || d.ChurnFactor != 12.5 {
		t.Errorf("options %+v", d)
	}
	// A bad value changes nothing.
	before := d
	for _, raw := range []string{`{"routing_origin_min_peers": "many"}`, `{"routing_siblings": "1+x"}`, `[1,2]`, `not json`} {
		if err := applyDetectorJSON(&d, []byte(raw)); err == nil {
			t.Errorf("%s: accepted", raw)
		}
		if d != before {
			t.Errorf("%s: options changed", raw)
		}
	}
}

// TestDescribeOptions keeps the table in docs/architecture/routing.md
// honest: run with -v to print the current list.
func TestDescribeOptions(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range DescribeOptions() {
		if !strings.HasPrefix(o.Env, "NETPULSE_") || seen[o.Env] {
			t.Errorf("option %q", o.Env)
		}
		seen[o.Env] = true
		t.Logf("%s=%s", o.Env, o.Default)
	}
	for _, env := range []string{"NETPULSE_RIS_CLIENT", "NETPULSE_RIS_COLLECTORS", "NETPULSE_RPKI_URL", "NETPULSE_ROUTING_ORIGIN_MIN_PEERS"} {
		if !seen[env] {
			t.Errorf("%s is not described", env)
		}
	}
}
