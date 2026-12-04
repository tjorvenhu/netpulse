package limits

import (
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/netclass"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/protocol"
)

const mib = 1 << 20

func fixedLink(v netclass.Verdict) func() netclass.Verdict {
	return func() netclass.Verdict { return v }
}

var wired = netclass.Verdict{Known: true, Reason: "default route via eth0"}

func newGate(t *testing.T, clk *fakeClock, cfg ThroughputConfig, link netclass.Verdict, saved state.ThroughputCounters) *ThroughputGate {
	t.Helper()
	g := NewThroughputGate(clk.now, cfg, fixedLink(link), saved)
	g.SetPlan(&protocol.ThroughputGrant{Hosts: []string{"Speed.Example.org."}, Token: "tok"}, protocol.NetResidential)
	return g
}

func baseConfig() ThroughputConfig {
	return ThroughputConfig{Allowed: true, DayBytes: 100 * mib, TestBytes: 25 * mib, Metered: MeteredAuto}
}

func TestThroughputGateAdmission(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		cfg     func(*ThroughputConfig)
		link    netclass.Verdict
		network protocol.NetworkType
		saved   state.ThroughputCounters
		host    string
		want    int64
		refuse  string
	}{
		{name: "admitted, capped by the test cap", link: wired, host: "speed.example.org", want: 25 * mib},
		{name: "not allowed", cfg: func(c *ThroughputConfig) { c.Allowed = false }, link: wired, host: "speed.example.org", refuse: "not allowed"},
		{name: "host not in the plan", link: wired, host: "victim.example.net", refuse: "not a throughput endpoint of this plan"},
		{name: "local host list by suffix", cfg: func(c *ThroughputConfig) { c.Hosts = []string{".example.org"} }, link: wired, host: "speed.example.org", want: 25 * mib},
		{name: "local host list excludes", cfg: func(c *ThroughputConfig) { c.Hosts = []string{"other.example.org"} }, link: wired, host: "speed.example.org", refuse: "NETPULSE_THROUGHPUT_HOSTS"},
		{name: "mobile link", link: netclass.Verdict{Known: true, Mobile: true, Reason: "driver rndis_host"}, host: "speed.example.org", refuse: "mobile or tethered"},
		{name: "mobile link, operator says not metered", cfg: func(c *ThroughputConfig) { c.Metered = MeteredNo }, link: netclass.Verdict{Known: true, Mobile: true, Reason: "x"}, host: "speed.example.org", refuse: "mobile or tethered"},
		{name: "unknown link", link: netclass.Unknown("no detection on windows"), host: "speed.example.org", refuse: "NETPULSE_METERED=0"},
		{name: "unknown link, operator says not metered", cfg: func(c *ThroughputConfig) { c.Metered = MeteredNo }, link: netclass.Unknown("x"), host: "speed.example.org", want: 25 * mib},
		{name: "operator says metered", cfg: func(c *ThroughputConfig) { c.Metered = MeteredYes }, link: wired, host: "speed.example.org", refuse: "metered"},
		{name: "controller says mobile", link: wired, network: protocol.NetMobile, host: "speed.example.org", refuse: "classifies this network as mobile"},
		{name: "budget nearly used up", link: wired, saved: state.ThroughputCounters{DayStart: start.Truncate(24 * time.Hour), DayBytes: 99*mib + 1}, host: "speed.example.org", refuse: "budget"},
		{name: "budget lowers the cap", link: wired, saved: state.ThroughputCounters{DayStart: start.Truncate(24 * time.Hour), DayBytes: 90 * mib}, host: "speed.example.org", want: 10 * mib},
		{name: "budget of yesterday is gone", link: wired, saved: state.ThroughputCounters{DayStart: start.Add(-24 * time.Hour).Truncate(24 * time.Hour), DayBytes: 100 * mib, DayTests: 24}, host: "speed.example.org", want: 25 * mib},
		{name: "too many tests today", link: wired, saved: state.ThroughputCounters{DayStart: start.Truncate(24 * time.Hour), DayTests: ThroughputMaxTestsPerDay}, host: "speed.example.org", refuse: "throughput tests today"},
		{name: "gap since the last start", link: wired, saved: state.ThroughputCounters{DayStart: start.Truncate(24 * time.Hour), LastStart: start.Add(-10 * time.Minute)}, host: "speed.example.org", refuse: "less than"},
		{name: "backoff", link: wired, saved: state.ThroughputCounters{DayStart: start.Truncate(24 * time.Hour), Failures: 2, BackoffUntil: start.Add(time.Minute)}, host: "speed.example.org", refuse: "back off"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := baseConfig()
			if c.cfg != nil {
				c.cfg(&cfg)
			}
			clk := &fakeClock{t: start}
			g := NewThroughputGate(clk.now, cfg, fixedLink(c.link), c.saved)
			network := c.network
			if network == "" {
				network = protocol.NetResidential
			}
			g.SetPlan(&protocol.ThroughputGrant{Hosts: []string{"Speed.Example.org."}, Token: "tok"}, network)
			adm, class, why := g.Admit(c.host, 200*mib)
			if c.refuse != "" {
				if class != protocol.ErrLocalLimit || !strings.Contains(why, c.refuse) {
					t.Fatalf("Admit = %v %q, want local_limit with %q", class, why, c.refuse)
				}
				return
			}
			if class != protocol.ErrNone || adm.MaxBytes != c.want || adm.Token != "tok" {
				t.Fatalf("Admit = %+v %v %q, want cap %d", adm, class, why, c.want)
			}
		})
	}
}

func TestThroughputGateOneAtATimeAndBooking(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
	g := newGate(t, clk, baseConfig(), wired, state.ThroughputCounters{})
	if _, class, _ := g.Admit("speed.example.org", 5*mib); class != protocol.ErrNone {
		t.Fatalf("first admission refused: %v", class)
	}
	if _, class, why := g.Admit("speed.example.org", 5*mib); class != protocol.ErrLocalLimit || !strings.Contains(why, "running") {
		t.Fatalf("second admission while running = %v %q", class, why)
	}
	g.Done(6*mib, false, 0)
	snap := g.Snapshot()
	if snap.DayBytes != 6*mib || snap.DayTests != 1 || snap.Failures != 0 || !g.TakeDirty() {
		t.Fatalf("counters after one test = %+v", snap)
	}
	// Restart with the saved counters: nothing is reset.
	clk.t = clk.t.Add(20 * time.Minute)
	g2 := newGate(t, clk, baseConfig(), wired, snap)
	if got := g2.Snapshot(); got != snap {
		t.Fatalf("counters after restart = %+v, want %+v", got, snap)
	}
	adm, class, _ := g2.Admit("speed.example.org", 200*mib)
	if class != protocol.ErrNone || adm.MaxBytes != 25*mib {
		t.Fatalf("admission after restart = %+v %v", adm, class)
	}
	g2.Done(1, false, 0)
	// A clock that steps back keeps the day and its bytes.
	clk.t = clk.t.Add(-48 * time.Hour)
	if got := g2.Snapshot(); got.DayBytes != 6*mib+1 {
		t.Fatalf("a clock step back reset the day: %+v", got)
	}
}

func TestThroughputGateBackoff(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)}
	g := newGate(t, clk, ThroughputConfig{Allowed: true, DayBytes: 20480 * mib, TestBytes: mib, Metered: MeteredAuto}, wired, state.ThroughputCounters{})
	wantWaits := []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour, 12 * time.Hour}
	for i, want := range wantWaits {
		if _, class, why := g.Admit("speed.example.org", mib); class != protocol.ErrNone {
			t.Fatalf("attempt %d refused: %q", i, why)
		}
		g.Done(0, true, 0)
		if got := g.Snapshot().BackoffUntil.Sub(clk.t); got != want {
			t.Fatalf("wait after failure %d = %s, want %s", i+1, got, want)
		}
		if _, class, _ := g.Admit("speed.example.org", mib); class != protocol.ErrLocalLimit {
			t.Fatalf("admitted during backoff after failure %d", i+1)
		}
		clk.t = clk.t.Add(want)
	}
	// Retry-After of the endpoint wins when it is longer, capped at 12 h.
	clk.t = clk.t.Add(time.Hour)
	g.Admit("speed.example.org", mib)
	g.Done(0, false, 48*time.Hour)
	if got := g.Snapshot().BackoffUntil.Sub(clk.t); got != ThroughputBackoffMax {
		t.Fatalf("Retry-After wait = %s, want %s", got, ThroughputBackoffMax)
	}
	clk.t = clk.t.Add(ThroughputBackoffMax)
	g.Admit("speed.example.org", mib)
	g.Done(mib, false, 0)
	if snap := g.Snapshot(); snap.Failures != 0 || !snap.BackoffUntil.IsZero() {
		t.Fatalf("success did not clear the backoff: %+v", snap)
	}
}

func TestThroughputHostAllowed(t *testing.T) {
	grant := &protocol.ThroughputGrant{Hosts: []string{"speed-fra.netpulse.example"}}
	cases := []struct {
		grant *protocol.ThroughputGrant
		local []string
		host  string
		ok    bool
	}{
		{grant, nil, "speed-fra.netpulse.example", true},
		{grant, nil, "SPEED-FRA.netpulse.example.", true},
		{grant, nil, "speed-ams.netpulse.example", false},
		{nil, nil, "speed-fra.netpulse.example", false},
		{grant, []string{".netpulse.example"}, "speed-fra.netpulse.example", true},
		{grant, []string{"netpulse.example"}, "speed-fra.netpulse.example", false},
		{grant, []string{".evil-netpulse.example"}, "speed-fra.netpulse.example", false},
	}
	for _, c := range cases {
		if ok, why := ThroughputHostAllowed(c.grant, c.local, c.host); ok != c.ok || (!ok && why == "") {
			t.Errorf("ThroughputHostAllowed(%v, %v, %q) = %v %q", c.grant, c.local, c.host, ok, why)
		}
	}
}
