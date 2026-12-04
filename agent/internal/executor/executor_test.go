package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/plan"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/protocol"
)

// fakeModule records its runs. Time inside a synctest bubble is virtual, so
// "takes 30 seconds" costs nothing.
type fakeModule struct {
	dur   time.Duration
	bytes int64
	cost  int64
	// behave, if set, decides the outcome of the n-th run (from 0).
	behave  func(ctx context.Context, n int, req measure.Request) protocol.Result
	invalid bool

	mu      sync.Mutex
	starts  []time.Time
	targets []string
	cur     int
	maxCur  int
	timeout []time.Duration
}

func (m *fakeModule) Type() protocol.MeasurementType { return protocol.TypeTCP }
func (m *fakeModule) Validate(protocol.Target, json.RawMessage) error {
	if m.invalid {
		return errors.New("target: refused by the module")
	}
	return nil
}
func (m *fakeModule) Cost(protocol.Target, json.RawMessage) measure.Cost {
	return measure.Cost{Bytes: m.cost}
}
func (m *fakeModule) Available(context.Context, *measure.Env) (bool, string) { return true, "" }
func (m *fakeModule) Run(ctx context.Context, _ *measure.Env, req measure.Request) protocol.Result {
	m.mu.Lock()
	n := len(m.starts)
	m.starts = append(m.starts, time.Now())
	m.targets = append(m.targets, req.Target.ID)
	m.cur++
	m.maxCur = max(m.maxCur, m.cur)
	if dl, ok := ctx.Deadline(); ok {
		m.timeout = append(m.timeout, time.Until(dl))
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.cur--
		m.mu.Unlock()
	}()
	if m.behave != nil {
		return m.behave(ctx, n, req)
	}
	select {
	case <-time.After(m.dur):
	case <-ctx.Done():
		return measure.Fail(protocol.ErrTimeout, "deadline")
	}
	return protocol.Result{Success: true, BytesSent: m.bytes}
}

func (m *fakeModule) snapshot() (starts []time.Time, targets []string, maxCur int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]time.Time(nil), m.starts...), append([]string(nil), m.targets...), m.maxCur
}

type harness struct {
	ex     *Executor
	mod    *fakeModule
	budget *limits.Budget
	cancel context.CancelFunc
	exited chan struct{}
	t0     time.Time

	mu       sync.Mutex
	results  []protocol.Result
	doneJobs map[string]time.Time
}

type option func(*Deps)

// start launches an executor inside a synctest bubble. All tasks share
// phase zero unless an option says otherwise, so that they come due together
// on full multiples of their interval.
func start(t *testing.T, mod *fakeModule, opts ...option) *harness {
	t.Helper()
	h := &harness{mod: mod, doneJobs: map[string]time.Time{}, exited: make(chan struct{}), t0: time.Now()}
	h.budget = limits.NewBudget(time.Now, state.Traffic{})
	d := Deps{
		NodeID: "node-1",
		Env:    func() *measure.Env { return &measure.Env{} },
		Lookup: func(protocol.MeasurementType) (measure.Module, bool) { return mod, true },
		Budget: h.budget,
		Sink: func(r protocol.Result) {
			h.mu.Lock()
			h.results = append(h.results, r)
			h.mu.Unlock()
		},
		JobDone: func(id string, forget time.Time) {
			h.mu.Lock()
			h.doneJobs[id] = forget
			h.mu.Unlock()
		},
		Phase: func(string, time.Duration) time.Duration { return 0 },
	}
	for _, o := range opts {
		o(&d)
	}
	h.ex = New(d)
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() {
		h.ex.Run(ctx)
		close(h.exited)
	}()
	t.Cleanup(h.stop)
	return h
}

func (h *harness) stop() {
	h.cancel()
	<-h.exited
}

func (h *harness) res() []protocol.Result {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]protocol.Result(nil), h.results...)
}

func task(id string, interval int) protocol.Task {
	return protocol.Task{ID: id, Type: protocol.TypeTCP, ConfigVersion: 1, IntervalSec: interval, TimeoutMs: 5000,
		Target: protocol.Target{ID: "target-" + id, Host: "example.org", Port: 443}}
}

func planOf(tasks ...protocol.Task) *Plan {
	return &Plan{Version: "v1", ExpiresAt: time.Now().Add(6 * time.Hour), Tasks: tasks,
		Limits: limits.Effective{MaxConcurrent: 16}}
}

// since returns the start times relative to the beginning of the test.
func (h *harness) since(starts []time.Time) []time.Duration {
	out := make([]time.Duration, len(starts))
	for i, s := range starts {
		out[i] = s.Sub(h.t0)
	}
	return out
}

func equalDurations(a, b []time.Duration) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func seconds(s ...int) []time.Duration {
	out := make([]time.Duration, len(s))
	for i, v := range s {
		out[i] = time.Duration(v) * time.Second
	}
	return out
}

func TestTasksRunOnAStableGrid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: 100 * time.Millisecond}
		h := start(t, mod, func(d *Deps) { d.Phase = nil })
		h.ex.SetPlan(planOf(task("a", 60), task("b", 60), task("c", 300)))
		time.Sleep(10*time.Minute + time.Second)

		phaseA, phaseB := h.ex.phase("a", time.Minute), h.ex.phase("b", time.Minute)
		if phaseA == phaseB {
			t.Fatal("two tasks share a phase: the load would not be spread")
		}
		starts, targets, _ := mod.snapshot()
		by := map[string][]time.Time{}
		for i, s := range starts {
			by[targets[i]] = append(by[targets[i]], s)
		}
		if len(by["target-a"]) != 10 || len(by["target-b"]) != 10 || len(by["target-c"]) != 2 {
			t.Fatalf("runs: a=%d b=%d c=%d, want 10, 10, 2", len(by["target-a"]), len(by["target-b"]), len(by["target-c"]))
		}
		for id, phase := range map[string]time.Duration{"target-a": phaseA, "target-b": phaseB} {
			for i, s := range by[id] {
				if (s.UnixNano()-int64(phase))%int64(time.Minute) != 0 {
					t.Errorf("%s run %d at %v is off the grid (phase %v)", id, i, s, phase)
				}
				if i > 0 && s.Sub(by[id][i-1]) != time.Minute {
					t.Errorf("%s: %v between runs, want exactly one interval", id, s.Sub(by[id][i-1]))
				}
			}
		}
		// Another node measures the same task at another moment.
		other := New(Deps{NodeID: "node-2"})
		if other.phase("a", time.Minute) == phaseA {
			t.Error("two nodes share the phase of a task")
		}
		if st := h.ex.Stats(); st.Total != 22 || st.OK != 22 || st.Fail != 0 || st.Skip != 0 {
			t.Errorf("stats = %+v", st)
		}
	})
}

func TestResultFieldsAndClockOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: 250 * time.Millisecond, bytes: 123}
		h := start(t, mod, func(d *Deps) { d.Offset = func() time.Duration { return time.Hour } })
		h.ex.SetPlan(planOf(task("a", 60)))
		time.Sleep(3*time.Minute + time.Second)
		results := h.res()
		if len(results) != 3 {
			t.Fatalf("%d results", len(results))
		}
		ids := map[string]bool{}
		for i, r := range results {
			id, err := uuid.Parse(r.ID)
			if err != nil || id.Version() != 7 || ids[r.ID] {
				t.Errorf("result id %q is not a fresh UUIDv7", r.ID)
			}
			ids[r.ID] = true
			if r.TaskID != "a" || r.JobID != "" || r.Target != "target-a" || r.Type != protocol.TypeTCP || !r.Success || r.BytesSent != 123 {
				t.Errorf("result = %+v", r)
			}
			// Controller time is one hour ahead of the local clock.
			want := h.t0.Add(time.Hour + time.Duration(i+1)*time.Minute).UTC()
			if !r.ScheduledAt.Equal(want) || !r.StartedAt.Equal(want) {
				t.Errorf("run %d: scheduled %v started %v, want %v", i, r.ScheduledAt, r.StartedAt, want)
			}
			if r.DurationMs != 250 {
				t.Errorf("duration = %v ms", r.DurationMs)
			}
		}
	})
}

func TestJitterSpreadsRunsInsideTheWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{}
		h := start(t, mod)
		tk := task("a", 60)
		tk.JitterSec = 20
		h.ex.SetPlan(planOf(tk))
		time.Sleep(time.Hour + 30*time.Second)
		starts, _, _ := mod.snapshot()
		if len(starts) != 60 {
			t.Fatalf("%d runs in an hour, want 60", len(starts))
		}
		distinct := map[time.Duration]bool{}
		for i, s := range h.since(starts) {
			slot := time.Duration(i+1) * time.Minute
			if s < slot || s > slot+20*time.Second {
				t.Fatalf("run %d at %v, want within %v..%v", i, s, slot, slot+20*time.Second)
			}
			distinct[s-slot] = true
		}
		if len(distinct) < 30 {
			t.Errorf("only %d distinct jitter values in 60 runs", len(distinct))
		}
	})
}

func TestConcurrencyLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: 10 * time.Second}
		h := start(t, mod)
		var tasks []protocol.Task
		for i := 0; i < 6; i++ {
			tk := task(fmt.Sprintf("t%d", i), 60)
			tk.TimeoutMs = 30000
			tasks = append(tasks, tk)
		}
		p := planOf(tasks...)
		p.Limits.MaxConcurrent = 2
		h.ex.SetPlan(p)
		time.Sleep(119 * time.Second)
		starts, _, maxCur := mod.snapshot()
		if maxCur != 2 {
			t.Errorf("up to %d measurements ran at once, limit is 2", maxCur)
		}
		// Six tasks of ten seconds, two at a time: pairs at 60, 70, 80.
		if !equalDurations(h.since(starts), seconds(60, 60, 70, 70, 80, 80)) {
			t.Errorf("starts = %v", h.since(starts))
		}
		if st := h.ex.Stats(); st.Skip != 0 || st.Total != 6 {
			t.Errorf("stats = %+v", st)
		}
	})
}

func TestHigherPriorityRunsFirstUnderPressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: time.Second}
		h := start(t, mod)
		var tasks []protocol.Task
		for _, prio := range []int{10, 90, 50, 70, 30} {
			tk := task(fmt.Sprintf("p%d", prio), 60)
			tk.Priority = prio
			tasks = append(tasks, tk)
		}
		p := planOf(tasks...)
		p.Limits.MaxConcurrent = 1
		h.ex.SetPlan(p)
		time.Sleep(90 * time.Second)
		_, targets, _ := mod.snapshot()
		want := []string{"target-p90", "target-p70", "target-p50", "target-p30", "target-p10"}
		if fmt.Sprint(targets) != fmt.Sprint(want) {
			t.Errorf("order = %v, want %v", targets, want)
		}
	})
}

func TestStartRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: 10 * time.Millisecond}
		h := start(t, mod)
		var tasks []protocol.Task
		for i := 0; i < 10; i++ {
			tasks = append(tasks, task(fmt.Sprintf("t%d", i), 60))
		}
		p := planOf(tasks...)
		p.Limits.MaxRequestsPerSec = 2
		h.ex.SetPlan(p)
		time.Sleep(119 * time.Second)
		starts, _, _ := mod.snapshot()
		if len(starts) != 10 {
			t.Fatalf("%d runs, want 10", len(starts))
		}
		// A burst of two, then one start every half second.
		rel := h.since(starts)
		for k, s := range rel {
			earliest := time.Minute
			if k >= 2 {
				earliest += time.Duration(k-1) * 500 * time.Millisecond
			}
			if s < earliest-time.Millisecond || s > earliest+50*time.Millisecond {
				t.Errorf("start %d at %v, want about %v", k, s, earliest)
			}
		}
		if st := h.ex.Stats(); st.Skip != 0 {
			t.Errorf("a rate limit delays, it does not skip: %+v", st)
		}
	})
}

func TestTrafficBudgetSkipsWithoutResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Align the test with a full hour so that the window is known.
		time.Sleep(time.Until(time.Now().Truncate(time.Hour).Add(time.Hour)))
		mod := &fakeModule{cost: 400, bytes: 300}
		h := start(t, mod)
		p := planOf(task("a", 60))
		p.Limits.TrafficHour = 1000
		h.ex.SetPlan(p)

		// 59 slots in the first hour. Three runs use 900 bytes; the fourth
		// would need a reservation of 400 and does not fit.
		time.Sleep(59*time.Minute + 30*time.Second)
		if got := len(h.res()); got != 3 {
			t.Fatalf("%d results in the first hour, want 3", got)
		}
		if st := h.ex.Stats(); st.Skip != 56 || st.Total != 3 {
			t.Errorf("stats = %+v, want 56 skipped and 3 run", st)
		}
		if limited, until := h.budget.Limited(); !limited || !until.Equal(h.t0.Add(time.Hour)) {
			t.Errorf("limited = %v until %v", limited, until)
		}
		if tr := h.budget.Snapshot(); tr.HourBytes != 900 {
			t.Errorf("accounted %d bytes, want 900", tr.HourBytes)
		}

		// The next hour brings a new budget.
		time.Sleep(3 * time.Minute)
		if got := len(h.res()); got != 6 {
			t.Errorf("%d results after the window ended, want 6", got)
		}
		if limited, _ := h.budget.Limited(); limited {
			t.Error("still limited in the new hour")
		}
	})
}

func TestTimeoutAndStuckModule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{behave: func(ctx context.Context, n int, _ measure.Request) protocol.Result {
			if n == 0 {
				<-ctx.Done() // honors the deadline
				return measure.Fail(protocol.ErrTimeout, "deadline")
			}
			if n == 1 {
				time.Sleep(10 * time.Minute) // ignores the deadline
				return protocol.Result{Success: true}
			}
			return protocol.Result{Success: true}
		}}
		h := start(t, mod)
		tk := task("a", 60)
		tk.TimeoutMs = 2000
		p := planOf(tk)
		p.Limits.MaxConcurrent = 1
		h.ex.SetPlan(p)
		time.Sleep(4*time.Minute + time.Second)
		results := h.res()
		if len(results) != 4 {
			t.Fatalf("%d results, want 4", len(results))
		}
		if results[0].ErrorClass != protocol.ErrTimeout || results[0].DurationMs != 2000 {
			t.Errorf("first run = %+v", results[0])
		}
		// The stuck run is written off after deadline plus grace and
		// frees its slot: the following runs happen.
		if results[1].ErrorClass != protocol.ErrInternal || results[1].DurationMs != 7000 {
			t.Errorf("stuck run = %+v", results[1])
		}
		if !results[2].Success || !results[3].Success {
			t.Errorf("runs after the stuck one: %+v %+v", results[2], results[3])
		}
		mod.mu.Lock()
		for _, d := range mod.timeout {
			if d != 2*time.Second {
				t.Errorf("module saw a deadline of %v, want 2s", d)
			}
		}
		mod.mu.Unlock()
		time.Sleep(10 * time.Minute) // let the stuck goroutine end
	})
}

func TestModulePanicIsContained(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{behave: func(_ context.Context, n int, _ measure.Request) protocol.Result {
			if n == 0 {
				var m map[string]int
				m["boom"] = 1
			}
			return protocol.Result{Success: true}
		}}
		h := start(t, mod)
		h.ex.SetPlan(planOf(task("a", 60)))
		time.Sleep(2*time.Minute + time.Second)
		results := h.res()
		if len(results) != 2 || results[0].ErrorClass != protocol.ErrInternal || results[0].ErrorDetail != "module panic" || !results[1].Success {
			t.Fatalf("results = %+v", results)
		}
		if st := h.ex.Stats(); st.Fail != 1 || st.OK != 1 || st.Running != 0 {
			t.Errorf("stats = %+v", st)
		}
	})
}

func TestRuntimeValidationFailureIsReportedOncePerHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{invalid: true}
		h := start(t, mod)
		h.ex.SetPlan(planOf(task("a", 60)))
		time.Sleep(30 * time.Minute)
		results := h.res()
		if len(results) != 1 || results[0].ErrorClass != protocol.ErrInvalidParams {
			t.Fatalf("results = %+v", results)
		}
		if starts, _, _ := mod.snapshot(); len(starts) != 0 {
			t.Error("the module ran although its validation failed")
		}
	})
}

func TestNoMeasurementAfterPlanExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{}
		h := start(t, mod)
		p := planOf(task("a", 60))
		p.ExpiresAt = time.Now().Add(150 * time.Second)
		h.ex.SetPlan(p)
		time.Sleep(100 * time.Second)
		if !h.ex.Active() {
			t.Error("not active before expiry")
		}
		time.Sleep(20 * time.Minute)
		starts, _, _ := mod.snapshot()
		if !equalDurations(h.since(starts), seconds(60, 120)) {
			t.Errorf("starts = %v, want only the two before expiry", h.since(starts))
		}
		if h.ex.Active() {
			t.Error("still active after the plan expired")
		}
		// A fresh plan brings it back, on the same grid.
		h.ex.SetPlan(planOf(task("a", 60)))
		time.Sleep(61 * time.Second)
		if starts, _, _ := mod.snapshot(); len(starts) != 3 || !h.ex.Active() {
			t.Errorf("%d runs after a fresh plan", len(starts))
		}
	})
}

func TestExpiryFollowsControllerTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The local clock is 100 s behind the controller. A plan that
		// expires in 150 s of controller time has 50 s of local time left.
		mod := &fakeModule{}
		h := start(t, mod, func(d *Deps) { d.Offset = func() time.Duration { return 100 * time.Second } })
		p := planOf(task("a", 30))
		p.ExpiresAt = time.Now().Add(250 * time.Second)
		h.ex.SetPlan(p)
		time.Sleep(10 * time.Minute)
		starts, _, _ := mod.snapshot()
		if !equalDurations(h.since(starts), seconds(30, 60, 90, 120)) {
			t.Errorf("starts = %v", h.since(starts))
		}
	})
}

func TestOffsetBackDoesNotStretchThePlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The controller claims a time ten minutes behind the local clock.
		// The plan still ends when the system clock reaches ExpiresAt.
		mod := &fakeModule{}
		h := start(t, mod, func(d *Deps) { d.Offset = func() time.Duration { return -10 * time.Minute } })
		p := planOf(task("a", 60))
		p.ExpiresAt = time.Now().Add(150 * time.Second)
		h.ex.SetPlan(p)
		time.Sleep(20 * time.Minute)
		starts, _, _ := mod.snapshot()
		if !equalDurations(h.since(starts), seconds(60, 120)) {
			t.Errorf("starts = %v, want only the two before the system clock reached the expiry", h.since(starts))
		}
		if h.ex.Active() {
			t.Error("still active after the plan expired")
		}
	})
}

func TestPauseResumeAndPausedPlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{}
		h := start(t, mod)
		h.ex.SetPlan(planOf(task("a", 60)))
		time.Sleep(90 * time.Second)
		h.ex.SetPaused(true)
		if h.ex.Active() {
			t.Error("active while paused")
		}
		time.Sleep(110 * time.Second) // slots 120 and 180 pass
		h.ex.SetPaused(false)
		time.Sleep(70 * time.Second) // slot 240
		starts, _, _ := mod.snapshot()
		if !equalDurations(h.since(starts), seconds(60, 240)) {
			t.Errorf("starts = %v, want 60s and 240s", h.since(starts))
		}
		if st := h.ex.Stats(); st.Skip != 0 {
			t.Errorf("a pause is not a limit: %+v", st)
		}

		paused := planOf(task("a", 60))
		paused.Paused = true
		h.ex.SetPlan(paused)
		time.Sleep(5 * time.Minute)
		if got, _, _ := mod.snapshot(); len(got) != 2 || h.ex.Active() {
			t.Errorf("a paused plan ran: %d runs", len(got))
		}
		h.ex.SetPlan(nil)
		time.Sleep(5 * time.Minute)
		if got, _, _ := mod.snapshot(); len(got) != 2 {
			t.Errorf("ran without a plan: %d runs", len(got))
		}
	})
}

func TestCancelRunningDiscardsResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: 30 * time.Second}
		h := start(t, mod)
		tk := task("a", 60)
		tk.TimeoutMs = 60000
		h.ex.SetPlan(planOf(tk))
		time.Sleep(70 * time.Second) // the run started at 60 s is in flight
		h.ex.CancelRunning()
		h.ex.SetPlan(nil)
		synctest.Wait()
		if got := h.res(); len(got) != 0 {
			t.Errorf("an aborted measurement was reported: %+v", got)
		}
		if st := h.ex.Stats(); st.Total != 0 || st.Running != 0 {
			t.Errorf("stats = %+v", st)
		}
		// The executor keeps working afterwards.
		h.ex.SetPlan(planOf(tk))
		time.Sleep(90 * time.Second)
		if got := h.res(); len(got) != 1 || !got[0].Success {
			t.Errorf("after the stop: %+v", got)
		}
	})
}

func TestShutdownAbortsRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: 30 * time.Second}
		h := start(t, mod)
		tk := task("a", 60)
		tk.TimeoutMs = 60000
		h.ex.SetPlan(planOf(tk))
		time.Sleep(70 * time.Second)
		before := time.Now()
		h.stop()
		if waited := time.Since(before); waited > time.Second {
			t.Errorf("shutdown took %v", waited)
		}
		if got := h.res(); len(got) != 0 {
			t.Errorf("a measurement cut off by shutdown was reported: %+v", got)
		}
		// Calls after shutdown return instead of blocking.
		h.ex.SetPlan(nil)
		h.ex.SetPaused(true)
	})
}

func TestDefaultTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: time.Hour}
		h := start(t, mod)
		tk := task("a", 60)
		tk.TimeoutMs = 0
		h.ex.SetPlan(planOf(tk))
		time.Sleep(2*time.Minute + 30*time.Second)
		results := h.res()
		if len(results) != 2 || results[0].ErrorClass != protocol.ErrTimeout || results[0].DurationMs != plan.DefaultTimeoutMs {
			t.Fatalf("results = %+v", results)
		}
	})
}

func TestOverlappingOccurrenceIsSkipped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A run of 50 seconds on a 30 second interval: every second
		// occurrence finds the previous one still running.
		mod := &fakeModule{dur: 50 * time.Second}
		h := start(t, mod)
		tk := task("a", 30)
		tk.TimeoutMs = 60000
		h.ex.SetPlan(planOf(tk))
		time.Sleep(200 * time.Second)
		starts, _, maxCur := mod.snapshot()
		if !equalDurations(h.since(starts), seconds(30, 90, 150)) || maxCur != 1 {
			t.Errorf("starts = %v, at most %d at once", h.since(starts), maxCur)
		}
		if st := h.ex.Stats(); st.Skip != 3 {
			t.Errorf("skipped = %d, want 3 (slots 60, 120, 180)", st.Skip)
		}
	})
}

func TestPlanRefreshKeepsTheSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: time.Second}
		h := start(t, mod, func(d *Deps) { d.Phase = nil })
		tk := task("a", 60)
		tk.JitterSec = 30
		h.ex.SetPlan(planOf(tk))
		// A new plan version every 7 seconds, for five minutes: each
		// occurrence must still happen exactly once.
		for i := 0; i < 43; i++ {
			time.Sleep(7 * time.Second)
			p := planOf(tk, task(fmt.Sprintf("extra-%d", i), 3600))
			p.Version = fmt.Sprintf("v%d", i+2)
			h.ex.SetPlan(p)
		}
		starts, targets, _ := mod.snapshot()
		var a []time.Time
		for i, s := range starts {
			if targets[i] == "target-a" {
				a = append(a, s)
			}
		}
		if len(a) < 4 || len(a) > 5 {
			t.Fatalf("task a ran %d times in 301 s, want 4 or 5", len(a))
		}
		phase := h.ex.phase("a", time.Minute)
		seen := map[int64]bool{}
		for _, s := range a {
			slot := (s.UnixNano() - int64(phase)) / int64(time.Minute)
			if seen[slot] {
				t.Errorf("slot %d was measured twice", slot)
			}
			seen[slot] = true
		}
	})
}

func job(id string, notBefore, notAfter time.Duration) protocol.Job {
	now := time.Now()
	return protocol.Job{ID: id, Type: protocol.TypeTCP, ConfigVersion: 1, TimeoutMs: 5000, Repeat: 1,
		NotBefore: now.Add(notBefore), NotAfter: now.Add(notAfter),
		Target: protocol.Target{ID: "target-" + id, Host: "example.org", Port: 443}}
}

func TestJobRepeats(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{dur: time.Second}
		h := start(t, mod)
		j := job("j1", 10*time.Second, 5*time.Minute)
		j.Repeat, j.RepeatGapSec = 3, 20
		p := planOf()
		p.Jobs = []protocol.Job{j}
		h.ex.SetPlan(p)
		time.Sleep(4 * time.Minute)
		results := h.res()
		if len(results) != 3 {
			t.Fatalf("%d results, want 3", len(results))
		}
		starts, _, _ := mod.snapshot()
		rel := h.since(starts)
		if rel[0] < 10*time.Second || rel[0] > 15*time.Second {
			t.Errorf("first run at %v, want shortly after not_before (10s)", rel[0])
		}
		for i := 1; i < 3; i++ {
			if gap := rel[i] - rel[i-1]; gap != 21*time.Second {
				t.Errorf("gap %d = %v, want run time plus 20s", i, gap)
			}
		}
		for _, r := range results {
			if r.JobID != "j1" || r.TaskID != "" || r.Target != "target-j1" || !r.Success {
				t.Errorf("result = %+v", r)
			}
		}
		h.mu.Lock()
		forget, done := h.doneJobs["j1"]
		h.mu.Unlock()
		if !done || !forget.Equal(j.NotAfter.Add(jobForgetAfter)) {
			t.Errorf("job done = %v, forget at %v", done, forget)
		}
		// The plan still lists the job after a refresh: it does not run
		// again, neither from memory nor from the persisted list.
		h.ex.SetPlan(p)
		time.Sleep(30 * time.Second)
		p2 := planOf()
		p2.Jobs, p2.DoneJobs = []protocol.Job{j}, map[string]bool{"j1": true}
		h.ex.SetPlan(nil)
		h.ex.SetPlan(p2)
		time.Sleep(30 * time.Second)
		if got := h.res(); len(got) != 3 {
			t.Errorf("the finished job ran again: %d results", len(got))
		}
	})
}

func TestJobRetries(t *testing.T) {
	tests := []struct {
		name       string
		retries    int
		outcomes   []protocol.ErrorClass // per attempt; "" is success
		wantRuns   int
		wantClass  protocol.ErrorClass
		wantResult int
	}{
		{"succeeds on the third attempt", 2, []protocol.ErrorClass{protocol.ErrTimeout, protocol.ErrConnRefused, ""}, 3, "", 1},
		{"retries exhausted", 2, []protocol.ErrorClass{protocol.ErrTimeout, protocol.ErrTimeout, protocol.ErrTimeout, ""}, 3, protocol.ErrTimeout, 1},
		{"no retries configured", 0, []protocol.ErrorClass{protocol.ErrTimeout, ""}, 1, protocol.ErrTimeout, 1},
		{"a policy block is not retried", 3, []protocol.ErrorClass{protocol.ErrBlockedByPolicy, ""}, 1, protocol.ErrBlockedByPolicy, 1},
		{"invalid params are not retried", 3, []protocol.ErrorClass{protocol.ErrInvalidParams, ""}, 1, protocol.ErrInvalidParams, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mod := &fakeModule{behave: func(_ context.Context, n int, _ measure.Request) protocol.Result {
					if c := tc.outcomes[min(n, len(tc.outcomes)-1)]; c != "" {
						return measure.Fail(c, "scripted")
					}
					return protocol.Result{Success: true}
				}}
				h := start(t, mod)
				j := job("j", 0, 10*time.Minute)
				j.MaxRetries = tc.retries
				p := planOf()
				p.Jobs = []protocol.Job{j}
				h.ex.SetPlan(p)
				time.Sleep(5 * time.Minute)
				starts, _, _ := mod.snapshot()
				results := h.res()
				if len(starts) != tc.wantRuns || len(results) != tc.wantResult {
					t.Fatalf("%d attempts and %d results, want %d and %d", len(starts), len(results), tc.wantRuns, tc.wantResult)
				}
				// Only the final attempt is reported.
				if results[0].ErrorClass != tc.wantClass || results[0].Success != (tc.wantClass == "") {
					t.Errorf("result = %+v", results[0])
				}
				for i := 1; i < len(starts); i++ {
					if gap := starts[i].Sub(starts[i-1]); gap < time.Second {
						t.Errorf("retry %d after %v: too eager", i, gap)
					}
				}
			})
		})
	}
}

func TestExpiredJobs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// One slot, taken for 50 seconds by a task.
		mod := &fakeModule{behave: func(_ context.Context, _ int, req measure.Request) protocol.Result {
			if req.Target.ID == "target-blocker" {
				time.Sleep(50 * time.Second)
			}
			return protocol.Result{Success: true}
		}}
		h := start(t, mod)
		tk := task("blocker", 3600)
		tk.TimeoutMs = 60000
		p := planOf(tk)
		p.Limits.MaxConcurrent = 1
		p.Jobs = []protocol.Job{
			job("late", -10*time.Minute, -time.Second),                        // lease over before the plan arrived
			job("starved", time.Hour+5*time.Second, time.Hour+20*time.Second), // due while the slot is taken
			job("fine", time.Hour+5*time.Second, time.Hour+10*time.Minute),
		}
		h.ex.SetPlan(p)
		synctest.Wait()
		results := h.res()
		if len(results) != 1 || results[0].JobID != "late" || results[0].ErrorClass != protocol.ErrExpired || results[0].Success {
			t.Fatalf("results after accepting the plan = %+v", results)
		}
		time.Sleep(time.Hour + 5*time.Minute)
		by := map[string]protocol.Result{}
		for _, r := range h.res() {
			by[r.JobID+r.TaskID] = r
		}
		if r := by["starved"]; r.ErrorClass != protocol.ErrExpired || r.Target != "target-starved" || r.Type != protocol.TypeTCP {
			t.Errorf("starved job = %+v", r)
		}
		if r := by["fine"]; !r.Success {
			t.Errorf("job with a long lease = %+v", r)
		}
		if !by["blocker"].Success || len(h.res()) != 4 {
			t.Errorf("results = %+v", h.res())
		}
		_, targets, _ := mod.snapshot()
		for _, tg := range targets {
			if tg == "target-late" || tg == "target-starved" {
				t.Errorf("expired job %s was measured", tg)
			}
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, id := range []string{"late", "starved", "fine"} {
			if _, ok := h.doneJobs[id]; !ok {
				t.Errorf("job %s not marked done", id)
			}
		}
	})
}

func TestJobWithoutBudgetReportsLocalLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{cost: 500}
		h := start(t, mod)
		p := planOf()
		p.Limits.TrafficHour = 100
		p.Jobs = []protocol.Job{job("j", 0, time.Minute)}
		h.ex.SetPlan(p)
		time.Sleep(30 * time.Second)
		results := h.res()
		if len(results) != 1 || results[0].ErrorClass != protocol.ErrLocalLimit || results[0].JobID != "j" {
			t.Fatalf("results = %+v", results)
		}
		if starts, _, _ := mod.snapshot(); len(starts) != 0 {
			t.Error("the job ran without budget")
		}
	})
}

func TestPolicyBlocksAreReportedOncePerHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{behave: func(_ context.Context, _ int, req measure.Request) protocol.Result {
			if req.Target.ID == "target-blocked" {
				return measure.Fail(protocol.ErrBlockedByPolicy, "private address")
			}
			return protocol.Result{Success: true}
		}}
		h := start(t, mod)
		h.ex.SetPlan(planOf(task("blocked", 60), task("open", 60)))
		time.Sleep(3*time.Hour + 30*time.Second)
		var blocked, open []protocol.Result
		for _, r := range h.res() {
			if r.TaskID == "blocked" {
				blocked = append(blocked, r)
			} else {
				open = append(open, r)
			}
		}
		if len(open) != 180 {
			t.Errorf("%d results of the open task, want 180", len(open))
		}
		if len(blocked) != 3 {
			t.Fatalf("%d reports of the blocked task in three hours, want 3", len(blocked))
		}
		for i, r := range blocked {
			if r.ErrorClass != protocol.ErrBlockedByPolicy || r.Success {
				t.Errorf("report = %+v", r)
			}
			if i > 0 && r.StartedAt.Sub(blocked[i-1].StartedAt) < time.Hour {
				t.Errorf("reports %v apart", r.StartedAt.Sub(blocked[i-1].StartedAt))
			}
		}
		// Every attempt still counts.
		if st := h.ex.Stats(); st.Fail != 180 || st.OK != 180 {
			t.Errorf("stats = %+v", st)
		}
	})
}

func TestPlanRejectionsAreReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mod := &fakeModule{}
		h := start(t, mod)
		rejected := []plan.Rejection{
			{TaskID: "bad", Target: "tg1", Type: protocol.TypeHTTP, Class: protocol.ErrInvalidParams, Detail: "interval_sec 5 outside 30..2592000"},
			{JobID: "badjob", Target: "tg2", Type: protocol.TypeQUIC, Class: protocol.ErrUnsupported, Detail: "not built into this agent"},
			{Class: protocol.ErrInvalidParams, Detail: "task id missing"},
		}
		mk := func(done map[string]bool) *Plan {
			p := planOf(task("ok", 60))
			p.Rejected, p.DoneJobs = rejected, done
			return p
		}
		h.ex.SetPlan(mk(nil))
		synctest.Wait()
		results := h.res()
		if len(results) != 2 {
			t.Fatalf("results = %+v", results)
		}
		if r := results[0]; r.TaskID != "bad" || r.ErrorClass != protocol.ErrInvalidParams || r.Target != "tg1" || r.Type != protocol.TypeHTTP ||
			r.Success || r.ID == "" || r.StartedAt.IsZero() || r.ErrorDetail == "" {
			t.Errorf("task rejection = %+v", r)
		}
		if r := results[1]; r.JobID != "badjob" || r.ErrorClass != protocol.ErrUnsupported {
			t.Errorf("job rejection = %+v", r)
		}
		h.mu.Lock()
		_, jobDone := h.doneJobs["badjob"]
		h.mu.Unlock()
		if !jobDone {
			t.Error("a rejected job must be remembered as done")
		}

		// The same plan again and again within the hour: nothing new.
		for i := 0; i < 5; i++ {
			time.Sleep(5 * time.Minute)
			h.ex.SetPlan(mk(map[string]bool{"badjob": true}))
		}
		count := func() (n int) {
			for _, r := range h.res() {
				if r.TaskID == "bad" || r.JobID == "badjob" {
					n++
				}
			}
			return n
		}
		if count() != 2 {
			t.Errorf("%d rejection reports within the hour, want 2", count())
		}
		// After an hour the task is reported again, the job never.
		time.Sleep(time.Hour)
		h.ex.SetPlan(mk(map[string]bool{"badjob": true}))
		synctest.Wait()
		if count() != 3 {
			t.Errorf("%d rejection reports after an hour, want 3", count())
		}
	})
}

func TestNextSlot(t *testing.T) {
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		at       time.Time
		interval time.Duration
		phase    time.Duration
		want     time.Time
	}{
		{base, time.Minute, 0, base.Add(time.Minute)},
		{base.Add(time.Nanosecond), time.Minute, 0, base.Add(time.Minute)},
		{base.Add(59 * time.Second), time.Minute, 0, base.Add(time.Minute)},
		{base, time.Minute, 20 * time.Second, base.Add(20 * time.Second)},
		{base.Add(20 * time.Second), time.Minute, 20 * time.Second, base.Add(80 * time.Second)},
		{base.Add(21 * time.Second), 5 * time.Minute, 20 * time.Second, base.Add(5*time.Minute + 20*time.Second)},
		{time.Unix(-90, 0), time.Minute, 0, time.Unix(-60, 0)},
		{time.Unix(-60, 0), time.Minute, 0, time.Unix(0, 0)},
	}
	for _, tc := range tests {
		if got := nextSlot(tc.at, tc.interval, tc.phase); !got.Equal(tc.want) {
			t.Errorf("nextSlot(%v, %v, %v) = %v, want %v", tc.at, tc.interval, tc.phase, got, tc.want)
		}
	}
}
