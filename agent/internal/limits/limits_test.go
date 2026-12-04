package limits

import (
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/protocol"
)

func TestResolve(t *testing.T) {
	tests := []struct {
		name    string
		profile protocol.Profile
		op      protocol.LocalLimits
		want    Local
	}{
		{"balanced defaults", protocol.ProfileBalanced, protocol.LocalLimits{},
			Local{MaxConcurrent: 16, MaxRequestsPerSec: 10, MaxTrafficMBHour: 200, MaxTrafficMBDay: 2048, MaxTrafficMBMonth: 40960, MaxQueueResults: 20000, MaxQueueBytes: 64 << 20}},
		{"minimal defaults", protocol.ProfileMinimal, protocol.LocalLimits{},
			Local{MaxConcurrent: 4, MaxRequestsPerSec: 2, MaxTrafficMBHour: 50, MaxTrafficMBDay: 500, MaxTrafficMBMonth: 10240, MaxQueueResults: 5000, MaxQueueBytes: 16 << 20}},
		{"operator lowers", protocol.ProfileBalanced,
			protocol.LocalLimits{MaxConcurrent: 2, MaxRequestsPerSec: 0.5, MaxTrafficMBHour: 10, MaxTrafficMBDay: 20, MaxTrafficMBMonth: 30, MaxQueueResults: 100},
			Local{MaxConcurrent: 2, MaxRequestsPerSec: 0.5, MaxTrafficMBHour: 10, MaxTrafficMBDay: 20, MaxTrafficMBMonth: 30, MaxQueueResults: 100, MaxQueueBytes: 64 << 20}},
		{"operator cannot raise a named profile", protocol.ProfileMinimal,
			protocol.LocalLimits{MaxConcurrent: 500, MaxRequestsPerSec: 999, MaxTrafficMBHour: 99999, MaxQueueResults: 9999999},
			Local{MaxConcurrent: 4, MaxRequestsPerSec: 2, MaxTrafficMBHour: 50, MaxTrafficMBDay: 500, MaxTrafficMBMonth: 10240, MaxQueueResults: 5000, MaxQueueBytes: 16 << 20}},
		{"custom takes operator values", protocol.ProfileCustom,
			protocol.LocalLimits{MaxConcurrent: 40, MaxRequestsPerSec: 25, MaxTrafficMBHour: 5000},
			Local{MaxConcurrent: 40, MaxRequestsPerSec: 25, MaxTrafficMBHour: 5000, MaxTrafficMBDay: 2048, MaxTrafficMBMonth: 40960, MaxQueueResults: 20000, MaxQueueBytes: 64 << 20}},
		{"custom is capped by the ceilings", protocol.ProfileCustom,
			protocol.LocalLimits{MaxConcurrent: 100000, MaxRequestsPerSec: 100000, MaxQueueResults: 50_000_000},
			Local{MaxConcurrent: MaxConcurrentCeiling, MaxRequestsPerSec: MaxRPSCeiling, MaxTrafficMBHour: 200, MaxTrafficMBDay: 2048, MaxTrafficMBMonth: 40960, MaxQueueResults: MaxQueueCeiling, MaxQueueBytes: 64 << 20}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Resolve(tc.profile, tc.op)
			if got.MaxConcurrent != tc.want.MaxConcurrent || got.MaxRequestsPerSec != tc.want.MaxRequestsPerSec ||
				got.MaxTrafficMBHour != tc.want.MaxTrafficMBHour || got.MaxTrafficMBDay != tc.want.MaxTrafficMBDay ||
				got.MaxTrafficMBMonth != tc.want.MaxTrafficMBMonth || got.MaxQueueResults != tc.want.MaxQueueResults ||
				got.MaxQueueBytes != tc.want.MaxQueueBytes {
				t.Errorf("got %+v\nwant %+v", got, tc.want)
			}
			if got.Profile != tc.profile || got.PublicVisibility != "aggregate" {
				t.Errorf("profile=%q visibility=%q", got.Profile, got.PublicVisibility)
			}
		})
	}
	// Every shipped profile is ordered: a bigger profile never has a smaller
	// limit.
	order := []protocol.Profile{protocol.ProfileMinimal, protocol.ProfileBalanced, protocol.ProfileHighPerformance, protocol.ProfileAnchor}
	for i := 1; i < len(order); i++ {
		a, b := Profiles[order[i-1]], Profiles[order[i]]
		if a.MaxConcurrent >= b.MaxConcurrent || a.MaxRequestsPerSec >= b.MaxRequestsPerSec || a.MaxTrafficMBHour >= b.MaxTrafficMBHour ||
			a.MaxTrafficMBDay >= b.MaxTrafficMBDay || a.MaxTrafficMBMonth >= b.MaxTrafficMBMonth || a.MaxQueueResults >= b.MaxQueueResults {
			t.Errorf("profile %s is not smaller than %s", order[i-1], order[i])
		}
	}
}

func TestReportAndAllows(t *testing.T) {
	l := Resolve(protocol.ProfileBalanced, protocol.LocalLimits{
		AllowedTypes:      []protocol.MeasurementType{protocol.TypePing, protocol.TypeDNS},
		AllowedCategories: []string{"dns_resolver", "cdn"},
		DeniedCategories:  []string{"cdn"},
		AllowNodeToNode:   true,
		PublicVisibility:  "hidden",
		PolicyOverrides:   []string{"10.0.0.0/8"},
	})
	r := l.Report()
	if r.MaxConcurrent != 16 || !r.AllowNodeToNode || r.AllowThroughput || r.PublicVisibility != "hidden" ||
		len(r.PolicyOverrides) != 1 || len(r.AllowedTypes) != 2 {
		t.Errorf("report = %+v", r)
	}
	tests := []struct {
		typ      protocol.MeasurementType
		category string
		want     bool
	}{
		{protocol.TypePing, "dns_resolver", true},
		{protocol.TypeDNS, "DNS_Resolver", true},
		{protocol.TypeHTTP, "dns_resolver", false}, // type not allowed
		{protocol.TypePing, "cdn", false},          // denied wins over allowed
		{protocol.TypePing, "cloud", false},        // not on the allow list
	}
	for _, tc := range tests {
		ok, reason := l.Allows(tc.typ, tc.category)
		if ok != tc.want || (ok == (reason != "")) {
			t.Errorf("Allows(%s, %s) = %v %q, want %v", tc.typ, tc.category, ok, reason, tc.want)
		}
	}
	open := Resolve(protocol.ProfileBalanced, protocol.LocalLimits{})
	if ok, _ := open.Allows(protocol.TypeQUIC, "anything"); !ok {
		t.Error("an empty allow list must allow everything")
	}
}

func TestEffectiveIsTheMinimum(t *testing.T) {
	l := Resolve(protocol.ProfileBalanced, protocol.LocalLimits{})
	tests := []struct {
		name string
		plan protocol.PlanLimits
		want Effective
	}{
		{"plan unset", protocol.PlanLimits{},
			Effective{16, 10, 200 << 20, 2048 << 20, 40960 << 20}},
		{"plan lowers", protocol.PlanLimits{MaxConcurrent: 3, MaxRequestsPerSec: 1.5, MaxTrafficMBHour: 5, MaxTrafficMBDay: 50},
			Effective{3, 1.5, 5 << 20, 50 << 20, 40960 << 20}},
		{"plan cannot raise", protocol.PlanLimits{MaxConcurrent: 1000, MaxRequestsPerSec: 1000, MaxTrafficMBHour: 100000, MaxTrafficMBDay: 100000},
			Effective{16, 10, 200 << 20, 2048 << 20, 40960 << 20}},
		{"negative plan values are ignored", protocol.PlanLimits{MaxConcurrent: -1, MaxRequestsPerSec: -1, MaxTrafficMBHour: -1, MaxTrafficMBDay: -1},
			Effective{16, 10, 200 << 20, 2048 << 20, 40960 << 20}},
	}
	for _, tc := range tests {
		if got := l.Effective(tc.plan); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func TestBudget(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 12, 4, 10, 15, 0, 0, time.UTC)}
	b := NewBudget(clk.now, state.Traffic{})
	b.SetLimits(1000, 2500, 0)

	if ok, _ := b.Reserve(400); !ok {
		t.Fatal("first reservation refused")
	}
	if ok, _ := b.Reserve(400); !ok {
		t.Fatal("second reservation refused")
	}
	// 800 reserved: 300 more does not fit into the hour.
	ok, until := b.Reserve(300)
	if ok || !until.Equal(time.Date(2026, 12, 4, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("over-reservation: ok=%v until=%v", ok, until)
	}
	if limited, u := b.Limited(); !limited || !u.Equal(until) {
		t.Errorf("Limited = %v %v", limited, u)
	}
	// The runs used less than estimated: the difference is free again.
	b.Commit(400, 100)
	b.Commit(400, 150)
	if s := b.Snapshot(); s.HourBytes != 250 || s.DayBytes != 250 || s.MonthBytes != 250 {
		t.Errorf("snapshot = %+v", s)
	}
	if ok, _ := b.Reserve(700); !ok {
		t.Error("room after commit was not handed out")
	}
	b.Commit(700, 700)
	if ok, _ := b.Reserve(100); ok {
		t.Error("950 + 100 fits into 1000?")
	}
	if !b.TakeDirty() || b.TakeDirty() {
		t.Error("TakeDirty must report a change exactly once")
	}

	// A new hour opens a new hourly window, the day keeps counting.
	clk.t = time.Date(2026, 12, 4, 11, 0, 1, 0, time.UTC)
	if limited, _ := b.Limited(); limited {
		t.Error("still limited after the window ended")
	}
	if ok, _ := b.Reserve(1000); !ok {
		t.Fatal("fresh hour refused")
	}
	b.Commit(1000, 1000)
	if s := b.Snapshot(); s.HourBytes != 1000 || s.DayBytes != 1950 {
		t.Errorf("snapshot after an hour = %+v", s)
	}
	// Next hour: the day limit (2500) is the one that bites now.
	clk.t = time.Date(2026, 12, 4, 12, 30, 0, 0, time.UTC)
	ok, until = b.Reserve(600)
	if ok || !until.Equal(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("day limit: ok=%v until=%v", ok, until)
	}
	// Raising the limits lifts the refusal at once.
	b.SetLimits(0, 0, 0)
	if limited, _ := b.Limited(); limited {
		t.Error("limited although the limits were lifted")
	}
	if ok, _ := b.Reserve(1 << 40); !ok {
		t.Error("unbounded budget refused a run")
	}
}

func TestBudgetSurvivesRestartAndClockSteps(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 12, 31, 23, 50, 0, 0, time.UTC)}
	b := NewBudget(clk.now, state.Traffic{})
	b.SetLimits(0, 0, 1000)
	b.Reserve(600)
	b.Commit(600, 600)
	saved := b.Snapshot()

	// Restart within the same windows: the counters continue.
	b2 := NewBudget(clk.now, saved)
	b2.SetLimits(0, 0, 1000)
	if b2.TakeDirty() {
		t.Error("loading saved counters must not mark them dirty")
	}
	if ok, until := b2.Reserve(500); ok || !until.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("restart forgot the month counter: ok=%v until=%v", ok, until)
	}
	// A clock that steps back does not open fresh windows.
	clk.t = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if s := b2.Snapshot(); s.MonthBytes != 600 || s.HourBytes != 600 {
		t.Errorf("a backward clock step reset the counters: %+v", s)
	}
	// The new month does.
	clk.t = time.Date(2027, 1, 1, 0, 0, 5, 0, time.UTC)
	if s := b2.Snapshot(); s.MonthBytes != 0 || s.DayBytes != 0 || s.HourBytes != 0 {
		t.Errorf("new month kept old counters: %+v", s)
	}
	if ok, _ := b2.Reserve(900); !ok {
		t.Error("fresh month refused")
	}
	// A restart after the windows ended starts from zero.
	b3 := NewBudget(clk.now, saved)
	if s := b3.Snapshot(); s.MonthBytes != 0 {
		t.Errorf("stale counters kept: %+v", s)
	}
}
