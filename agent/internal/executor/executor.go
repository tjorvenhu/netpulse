// Package executor runs the measurements of an accepted plan: recurring tasks
// on a stable grid with jitter, one-off jobs inside their lease, all within
// the effective limits. One goroutine owns the schedule; each measurement
// runs in its own goroutine with a deadline.
package executor

import (
	"container/heap"
	"context"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/time/rate"

	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/plan"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	// reportEvery bounds how often a task that cannot be measured (blocked
	// by policy, rejected at plan validation) is reported.
	reportEvery = time.Hour
	// stuckGrace is how long after its deadline a module may take to
	// return before the run is written off.
	stuckGrace = 5 * time.Second
	// jobForgetAfter is how long a finished job is remembered after its
	// lease ended, so that a plan that still lists it does not run it again.
	jobForgetAfter = protocol.MaxPlanValidity + time.Hour
	shutdownGrace  = 5 * time.Second
)

// Plan is an accepted plan in the form the executor needs.
type Plan struct {
	Version   string
	ExpiresAt time.Time // controller time
	Paused    bool
	Tasks     []protocol.Task
	Jobs      []protocol.Job
	Rejected  []plan.Rejection
	Limits    limits.Effective
	// DoneJobs are jobs finished by an earlier run of the agent.
	DoneJobs map[string]bool
}

// Deps are the dependencies of an Executor.
type Deps struct {
	Logger *slog.Logger
	NodeID string
	// Offset returns controller time minus local time. Schedules run on the
	// local clock; timestamps in results and lease checks are corrected.
	Offset func() time.Duration
	// Env returns the environment handed to modules.
	Env func() *measure.Env
	// Lookup finds a module; nil selects measure.Lookup.
	Lookup func(protocol.MeasurementType) (measure.Module, bool)
	Budget *limits.Budget
	// Sink receives every result that is to be uploaded.
	Sink func(protocol.Result)
	// JobDone is called when a job is finished for good.
	JobDone func(id string, forgetAfter time.Time)
	// Phase overrides the phase of a task inside its interval. Tests only.
	Phase func(taskID string, interval time.Duration) time.Duration
}

// Stats are the counters of the executor since start.
type Stats struct {
	Total   int64 // measurements finished
	OK      int64
	Fail    int64
	Skip    int64 // runs skipped because of limits
	Running int64
}

type taskState struct {
	task    protocol.Task
	slot    time.Time // grid time of the next occurrence
	at      time.Time // slot plus this occurrence's jitter
	epoch   uint64    // invalidates heap entries after a reschedule
	pending bool      // an occurrence is waiting or running
	running bool
}

type jobState struct {
	job      protocol.Job
	runsDone int
	attempt  int       // failed attempts of the current run
	nextAt   time.Time // start of the next run, zero before the first is planned
	epoch    uint64
	pending  bool
	running  bool
	finished bool
}

type entry struct {
	at    time.Time
	job   bool
	id    string
	epoch uint64
}

type schedule []entry

func (s schedule) Len() int           { return len(s) }
func (s schedule) Less(i, j int) bool { return s[i].at.Before(s[j].at) }
func (s schedule) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }
func (s *schedule) Push(x any)        { *s = append(*s, x.(entry)) }
func (s *schedule) Pop() any {
	old := *s
	e := old[len(old)-1]
	*s = old[:len(old)-1]
	return e
}

type readyItem struct {
	priority int
	due      time.Time
	seq      uint64
	job      bool
	id       string
	// Filled when the run starts, so that the result can be completed even
	// if a new plan dropped the task in the meantime.
	targetID string
	typ      protocol.MeasurementType
}

type readyQueue []readyItem

func (q readyQueue) Len() int { return len(q) }
func (q readyQueue) Less(i, j int) bool {
	if q[i].priority != q[j].priority {
		return q[i].priority > q[j].priority
	}
	if !q[i].due.Equal(q[j].due) {
		return q[i].due.Before(q[j].due)
	}
	return q[i].seq < q[j].seq
}
func (q readyQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *readyQueue) Push(x any)   { *q = append(*q, x.(readyItem)) }
func (q *readyQueue) Pop() any {
	old := *q
	it := old[len(old)-1]
	*q = old[:len(old)-1]
	return it
}

type finished struct {
	item     readyItem
	gen      uint64
	reserved int64
	started  time.Time
	result   protocol.Result
}

// Executor schedules and runs measurements.
type Executor struct {
	d Deps

	cmds    chan func()
	done    chan finished
	stopped chan struct{}

	// Everything below is owned by the Run goroutine.
	plan      *Plan
	tasks     map[string]*taskState
	jobs      map[string]*jobState
	sched     schedule
	ready     readyQueue
	seq       uint64
	running   int
	paused    bool
	maxConc   int
	limiter   *rate.Limiter
	rateWait  time.Time
	reported  map[string]time.Time
	gen       uint64
	runCtx    context.Context
	runCancel context.CancelFunc

	total, ok, fail, skip, runningGauge atomic.Int64
	active                              atomic.Bool
}

// New returns an Executor. Nothing happens before Run is called, and the
// setters block until then.
func New(d Deps) *Executor {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Offset == nil {
		d.Offset = func() time.Duration { return 0 }
	}
	if d.Lookup == nil {
		d.Lookup = measure.Lookup
	}
	if d.Sink == nil {
		d.Sink = func(protocol.Result) {}
	}
	if d.JobDone == nil {
		d.JobDone = func(string, time.Time) {}
	}
	return &Executor{
		d: d, cmds: make(chan func()), done: make(chan finished), stopped: make(chan struct{}),
		tasks: map[string]*taskState{}, jobs: map[string]*jobState{}, reported: map[string]time.Time{},
		maxConc: 1,
	}
}

// Stats returns the counters.
func (e *Executor) Stats() Stats {
	return Stats{Total: e.total.Load(), OK: e.ok.Load(), Fail: e.fail.Load(), Skip: e.skip.Load(), Running: e.runningGauge.Load()}
}

// Active reports whether a plan is being executed: one is set, it has not
// expired, and neither the plan nor the operator or controller paused it.
func (e *Executor) Active() bool { return e.active.Load() }

// do runs f on the Run goroutine and waits for it.
func (e *Executor) do(f func()) {
	ran := make(chan struct{})
	select {
	case e.cmds <- func() { f(); close(ran) }:
		<-ran
	case <-e.stopped:
	}
}

// SetPlan replaces the plan. nil stops all scheduling. Measurements that are
// already running finish and are reported.
func (e *Executor) SetPlan(p *Plan) { e.do(func() { e.setPlan(p) }) }

// SetPaused stops or resumes the start of new measurements.
func (e *Executor) SetPaused(paused bool) {
	e.do(func() {
		if e.paused == paused {
			return
		}
		e.paused = paused
		e.reschedule(time.Now())
	})
}

// CancelRunning aborts every running measurement. Their results are
// discarded.
func (e *Executor) CancelRunning() {
	e.do(func() {
		e.gen++
		e.runCancel()
		e.runCtx, e.runCancel = context.WithCancel(context.Background())
	})
}

// Run executes the schedule until ctx ends.
func (e *Executor) Run(ctx context.Context) {
	defer close(e.stopped)
	e.runCtx, e.runCancel = context.WithCancel(context.Background())
	defer func() { e.runCancel() }()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		now := time.Now()
		e.advance(now)
		e.dispatch(now)
		if wake, ok := e.nextWake(); ok {
			timer.Reset(max(wake.Sub(time.Now()), 0))
		} else {
			timer.Reset(time.Hour)
		}
		select {
		case <-ctx.Done():
			e.shutdown()
			return
		case f := <-e.cmds:
			f()
		case fin := <-e.done:
			e.finish(fin)
		case <-timer.C:
		}
	}
}

func (e *Executor) shutdown() {
	e.gen++
	e.runCancel()
	grace := time.NewTimer(shutdownGrace)
	defer grace.Stop()
	for e.running > 0 {
		select {
		case fin := <-e.done:
			e.finish(fin)
		case <-grace.C:
			e.d.Logger.Warn("executor: measurements still running at shutdown", "count", e.running)
			return
		}
	}
}

func (e *Executor) corrected(local time.Time) time.Time { return local.Add(e.d.Offset()) }

// deadline converts a deadline in controller time to the local clock. It is
// the earlier of the deadline as the corrected clock sees it and the deadline
// read on the system clock, so an offset that puts the agent's time back
// cannot stretch a plan or a job lease.
func (e *Executor) deadline(controller time.Time) time.Time {
	if off := e.d.Offset(); off > 0 {
		return controller.Add(-off)
	}
	return controller
}

func (e *Executor) nextWake() (time.Time, bool) {
	var wake time.Time
	set := func(t time.Time) {
		if wake.IsZero() || t.Before(wake) {
			wake = t
		}
	}
	if len(e.sched) > 0 {
		set(e.sched[0].at)
	}
	if len(e.ready) > 0 && !e.rateWait.IsZero() && e.running < e.maxConc {
		set(e.rateWait)
	}
	if e.active.Load() {
		set(e.deadline(e.plan.ExpiresAt))
	}
	return wake, !wake.IsZero()
}

func (e *Executor) phase(taskID string, interval time.Duration) time.Duration {
	if e.d.Phase != nil {
		return e.d.Phase(taskID, interval)
	}
	h := fnv.New64a()
	h.Write([]byte(e.d.NodeID))
	h.Write([]byte{0})
	h.Write([]byte(taskID))
	// Millisecond steps are fine enough to spread tasks and keep the
	// modulo exact.
	return time.Duration(h.Sum64()%uint64(interval/time.Millisecond)) * time.Millisecond
}

// nextSlot returns the first grid time after t. The grid of a task is
// anchored at the Unix epoch and shifted by the task's phase, so it is the
// same before and after a restart or a plan change.
func nextSlot(t time.Time, interval, phase time.Duration) time.Time {
	n := t.UnixNano() - int64(phase)
	k := n / int64(interval)
	if n < 0 && n%int64(interval) != 0 {
		k--
	}
	return time.Unix(0, (k+1)*int64(interval)+int64(phase))
}

func jitter(maxSec int) time.Duration {
	if maxSec <= 0 {
		return 0
	}
	return rand.N(time.Duration(maxSec)*time.Second + 1)
}

func (e *Executor) push(at time.Time, job bool, id string, epoch uint64) {
	heap.Push(&e.sched, entry{at: at, job: job, id: id, epoch: epoch})
}

func (e *Executor) scheduleTask(ts *taskState, slot time.Time) {
	ts.slot, ts.at = slot, slot.Add(jitter(ts.task.JitterSec))
	ts.epoch++
	e.push(ts.at, false, ts.task.ID, ts.epoch)
}

func (e *Executor) scheduleJob(js *jobState, at time.Time) {
	js.nextAt = at
	js.epoch++
	e.push(at, true, js.job.ID, js.epoch)
}

func (e *Executor) setPlan(p *Plan) {
	now := time.Now()
	e.plan = p
	oldTasks, oldJobs := e.tasks, e.jobs
	e.tasks, e.jobs = map[string]*taskState{}, map[string]*jobState{}
	if p == nil {
		e.reschedule(now)
		return
	}
	for _, t := range p.Tasks {
		ts := &taskState{task: t}
		if old, ok := oldTasks[t.ID]; ok {
			ts.running, ts.epoch = old.running, old.epoch
			if old.task.IntervalSec == t.IntervalSec && old.task.JitterSec == t.JitterSec {
				ts.slot, ts.at = old.slot, old.at
			}
		}
		e.tasks[t.ID] = ts
	}
	for _, j := range p.Jobs {
		if p.DoneJobs[j.ID] {
			continue
		}
		js := &jobState{job: j}
		if old, ok := oldJobs[j.ID]; ok {
			if old.finished {
				continue
			}
			js.runsDone, js.attempt, js.running, js.epoch, js.nextAt = old.runsDone, old.attempt, old.running, old.epoch, old.nextAt
		}
		e.jobs[j.ID] = js
	}

	e.maxConc = max(1, p.Limits.MaxConcurrent)
	if rps := p.Limits.MaxRequestsPerSec; rps > 0 {
		burst := max(1, int(rps))
		if e.limiter == nil {
			e.limiter = rate.NewLimiter(rate.Limit(rps), burst)
		} else {
			e.limiter.SetLimitAt(now, rate.Limit(rps))
			e.limiter.SetBurstAt(now, burst)
		}
	} else {
		e.limiter = nil
	}
	e.rateWait = time.Time{}
	if e.d.Budget != nil {
		e.d.Budget.SetLimits(p.Limits.TrafficHour, p.Limits.TrafficDay, p.Limits.TrafficMonth)
	}

	for key, at := range e.reported {
		if now.Sub(at) >= reportEvery {
			delete(e.reported, key)
		}
	}
	for _, r := range p.Rejected {
		e.reportRejection(r, now)
	}
	e.reschedule(now)
}

func (e *Executor) reportRejection(r plan.Rejection, now time.Time) {
	switch {
	case r.JobID != "":
		// A job is a one-off: one report, then it is done.
		if e.plan.DoneJobs[r.JobID] || !e.reportDue("j:"+r.JobID, now) {
			return
		}
		e.d.JobDone(r.JobID, e.corrected(now).Add(jobForgetAfter))
	case r.TaskID != "":
		if !e.reportDue("t:"+r.TaskID+":"+string(r.Class), now) {
			return
		}
	default:
		return
	}
	e.d.Logger.Warn("plan entry refused", "task", r.TaskID, "job", r.JobID, "type", string(r.Type), "class", string(r.Class), "detail", r.Detail)
	e.emit(protocol.Result{
		TaskID: r.TaskID, JobID: r.JobID, Target: r.Target, Type: r.Type,
		ErrorClass: r.Class, ErrorDetail: measure.Truncate(r.Detail),
	}, now, now)
}

// reportDue reports whether a rate-limited report for key may go out now.
func (e *Executor) reportDue(key string, now time.Time) bool {
	if last, ok := e.reported[key]; ok && now.Sub(last) < reportEvery {
		return false
	}
	e.reported[key] = now
	return true
}

// emit completes a result with the fields the runtime owns and hands it on.
func (e *Executor) emit(r protocol.Result, due, started time.Time) {
	id, err := uuid.NewV7()
	if err != nil {
		e.d.Logger.Error("executor: cannot create a result id", "error", err.Error())
		return
	}
	r.ID = id.String()
	r.ScheduledAt = e.corrected(due).UTC().Truncate(time.Millisecond)
	r.StartedAt = e.corrected(started).UTC().Truncate(time.Millisecond)
	e.d.Sink(r)
}

func (e *Executor) activeNow(now time.Time) bool {
	return e.plan != nil && !e.plan.Paused && !e.paused && now.Before(e.deadline(e.plan.ExpiresAt))
}

// reschedule rebuilds the schedule from the plan. Occurrences that are
// already running stay untouched.
func (e *Executor) reschedule(now time.Time) {
	e.sched = e.sched[:0]
	e.ready = e.ready[:0]
	for _, ts := range e.tasks {
		ts.pending = ts.running
	}
	for _, js := range e.jobs {
		js.pending = js.running
	}
	e.active.Store(e.activeNow(now))
	if !e.active.Load() {
		return
	}
	for _, ts := range e.tasks {
		if ts.at.After(now) {
			// Planned before the plan was replaced: keep the occurrence
			// and its jitter.
			ts.epoch++
			e.push(ts.at, false, ts.task.ID, ts.epoch)
			continue
		}
		interval := time.Duration(ts.task.IntervalSec) * time.Second
		e.scheduleTask(ts, nextSlot(now, interval, e.phase(ts.task.ID, interval)))
	}
	off := e.d.Offset()
	for _, js := range e.jobs {
		if js.finished {
			continue
		}
		if !js.nextAt.IsZero() {
			e.scheduleJob(js, js.nextAt)
			continue
		}
		start := js.job.NotBefore.Add(-off)
		if start.Before(now) {
			start = now
		}
		// Spread jobs that become due together, without eating much of
		// a short lease.
		if spread := min(js.job.NotAfter.Add(-off).Sub(start)/10, 5*time.Second); spread > 0 {
			start = start.Add(rand.N(spread))
		}
		e.scheduleJob(js, start)
	}
}

// advance moves everything that is due into the ready queue.
func (e *Executor) advance(now time.Time) {
	if e.active.Load() && !e.activeNow(now) {
		e.d.Logger.Warn("plan expired without a refresh, measurements stopped", "plan", e.plan.Version)
		e.reschedule(now)
	}
	for len(e.sched) > 0 && !e.sched[0].at.After(now) {
		ent := heap.Pop(&e.sched).(entry)
		if ent.job {
			js := e.jobs[ent.id]
			if js == nil || js.epoch != ent.epoch || js.finished || js.pending {
				continue
			}
			js.pending = true
			e.seq++
			heap.Push(&e.ready, readyItem{priority: js.job.Priority, due: ent.at, seq: e.seq, job: true, id: ent.id})
			continue
		}
		ts := e.tasks[ent.id]
		if ts == nil || ts.epoch != ent.epoch {
			continue
		}
		interval := time.Duration(ts.task.IntervalSec) * time.Second
		next := ts.slot.Add(interval)
		if !next.After(now) {
			// The process was suspended or the clock stepped: do not
			// replay the occurrences that were missed.
			next = nextSlot(now, interval, e.phase(ts.task.ID, interval))
		}
		e.scheduleTask(ts, next)
		if ts.pending {
			// The previous occurrence has not finished or not even
			// started: the node is behind. Drop this one.
			e.skip.Add(1)
			continue
		}
		ts.pending = true
		e.seq++
		heap.Push(&e.ready, readyItem{priority: ts.task.Priority, due: ent.at, seq: e.seq, id: ent.id})
	}
}

// rateDelay takes one token of the start rate, or returns how long to wait
// for one.
func (e *Executor) rateDelay(now time.Time) time.Duration {
	if e.limiter == nil {
		return 0
	}
	if now.Before(e.rateWait) {
		return e.rateWait.Sub(now)
	}
	r := e.limiter.ReserveN(now, 1)
	d := r.DelayFrom(now)
	if d > 0 {
		r.CancelAt(now)
	}
	return d
}

func (e *Executor) setRunning(it readyItem, running bool) {
	if it.job {
		if js := e.jobs[it.id]; js != nil {
			js.running = running
		}
	} else if ts := e.tasks[it.id]; ts != nil {
		ts.running = running
	}
}

// dispatch starts ready measurements, highest priority first, as far as the
// limits allow.
func (e *Executor) dispatch(now time.Time) {
	for e.running < e.maxConc && len(e.ready) > 0 {
		it := e.ready[0]
		var (
			target  protocol.Target
			params  []byte
			timeout time.Duration
		)
		if it.job {
			js := e.jobs[it.id]
			if js == nil || js.finished {
				heap.Pop(&e.ready)
				continue
			}
			if !now.Before(e.deadline(js.job.NotAfter)) {
				heap.Pop(&e.ready)
				e.expireJob(js, now)
				continue
			}
			target, params, it.typ, timeout = js.job.Target, js.job.Params, js.job.Type, time.Duration(js.job.TimeoutMs)*time.Millisecond
		} else {
			ts := e.tasks[it.id]
			if ts == nil {
				heap.Pop(&e.ready)
				continue
			}
			target, params, it.typ, timeout = ts.task.Target, ts.task.Params, ts.task.Type, time.Duration(ts.task.TimeoutMs)*time.Millisecond
		}
		it.targetID = target.ID
		if d := e.rateDelay(now); d > 0 {
			e.rateWait = now.Add(d)
			return
		}
		heap.Pop(&e.ready)

		mod, ok := e.d.Lookup(it.typ)
		if !ok {
			e.settle(it, measure.Fail(protocol.ErrUnsupported, "measurement type "+string(it.typ)+" is not built into this agent"), now, now)
			continue
		}
		var reserved int64
		if e.d.Budget != nil {
			reserved = max(mod.Cost(target, params).Bytes, 0)
			if ok, until := e.d.Budget.Reserve(reserved); !ok {
				e.skip.Add(1)
				if it.job {
					e.settle(it, measure.Fail(protocol.ErrLocalLimit, "traffic budget of this node is used up until "+until.UTC().Format(time.RFC3339)), now, now)
				} else {
					// No result for a skipped run: the heartbeat
					// carries the count and the state "limited".
					e.tasks[it.id].pending = false
				}
				continue
			}
		}
		if timeout <= 0 {
			timeout = plan.DefaultTimeoutMs * time.Millisecond
		}
		e.running++
		e.runningGauge.Store(int64(e.running))
		e.setRunning(it, true)
		go e.work(e.runCtx, e.gen, it, reserved, mod, measure.Request{Target: target, Params: params, Timeout: timeout})
	}
}

// work runs one measurement and always delivers a result, even when the
// module panics or does not come back.
func (e *Executor) work(ctx context.Context, gen uint64, it readyItem, reserved int64, mod measure.Module, req measure.Request) {
	ctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	started := time.Now()
	out := make(chan protocol.Result, 1)
	go func() {
		var res protocol.Result
		defer func() {
			if p := recover(); p != nil {
				e.d.Logger.Error("measurement module panicked", "type", string(mod.Type()), "panic", p, "stack", string(debug.Stack()))
				res = measure.Fail(protocol.ErrInternal, "module panic")
			}
			out <- res
		}()
		if err := mod.Validate(req.Target, req.Params); err != nil {
			res = measure.Fail(protocol.ErrInvalidParams, measure.Truncate(err.Error()))
			return
		}
		res = mod.Run(ctx, e.d.Env(), req)
	}()

	var res protocol.Result
	stuck := time.NewTimer(req.Timeout + stuckGrace)
	select {
	case res = <-out:
		stuck.Stop()
	case <-stuck.C:
		e.d.Logger.Error("measurement module did not return after its deadline", "type", string(mod.Type()))
		res = measure.Fail(protocol.ErrInternal, "module did not return after its deadline")
	}
	if res.DurationMs == 0 {
		res.DurationMs = measure.Ms(time.Since(started))
	}
	select {
	case e.done <- finished{item: it, gen: gen, reserved: reserved, started: started, result: res}:
	case <-e.stopped:
	}
}

func (e *Executor) finish(f finished) {
	e.running--
	e.runningGauge.Store(int64(e.running))
	e.setRunning(f.item, false)
	if e.d.Budget != nil {
		e.d.Budget.Commit(f.reserved, f.result.BytesSent+f.result.BytesReceived)
	}
	if f.gen != e.gen {
		// Aborted by an emergency stop or shutdown: not a measurement.
		if f.item.job {
			if js := e.jobs[f.item.id]; js != nil {
				js.pending = false
			}
		} else if ts := e.tasks[f.item.id]; ts != nil {
			ts.pending = false
		}
		return
	}
	e.settle(f.item, f.result, f.item.due, f.started)
}

// refusal reports whether a class means the agent itself declined to
// measure. Such an outcome repeats unchanged: a job is not retried for it,
// and a task reports it once per hour instead of once per interval.
func refusal(c protocol.ErrorClass) bool {
	switch c {
	case protocol.ErrInvalidParams, protocol.ErrUnsupported, protocol.ErrBlockedByPolicy, protocol.ErrLocalLimit:
		return true
	}
	return false
}

func retryable(c protocol.ErrorClass) bool {
	return !refusal(c) && c != protocol.ErrExpired && c != protocol.ErrInternal
}

// settle accounts one outcome and reports it, unless it is a job attempt
// that will be retried or a refusal that was reported within the hour.
func (e *Executor) settle(it readyItem, res protocol.Result, due, started time.Time) {
	now := time.Now()
	e.total.Add(1)
	if res.Success {
		e.ok.Add(1)
	} else {
		e.fail.Add(1)
	}
	res.Target, res.Type = it.targetID, it.typ
	if !it.job {
		if ts := e.tasks[it.id]; ts != nil {
			ts.pending = false
		}
		res.TaskID = it.id
		if refusal(res.ErrorClass) && !e.reportDue("t:"+it.id+":"+string(res.ErrorClass), now) {
			return
		}
		e.emit(res, due, started)
		return
	}

	res.JobID = it.id
	js := e.jobs[it.id]
	if js == nil {
		// A new plan dropped the job while it ran. It was measured.
		e.emit(res, due, started)
		return
	}
	js.pending = false
	notAfter := e.deadline(js.job.NotAfter)
	if !res.Success && retryable(res.ErrorClass) && js.attempt < js.job.MaxRetries {
		js.attempt++
		retryAt := now.Add(time.Duration(1<<min(js.attempt-1, 5))*time.Second + rand.N(time.Second))
		if retryAt.Before(notAfter) && e.active.Load() {
			e.scheduleJob(js, retryAt)
			return
		}
	}
	e.emit(res, due, started)
	js.attempt = 0
	js.runsDone++
	nextAt := now.Add(time.Duration(js.job.RepeatGapSec) * time.Second)
	if js.runsDone < js.job.Repeat && !refusal(res.ErrorClass) && nextAt.Before(notAfter) && e.active.Load() {
		e.scheduleJob(js, nextAt)
		return
	}
	e.finishJob(js)
}

func (e *Executor) finishJob(js *jobState) {
	js.finished = true
	e.d.JobDone(js.job.ID, js.job.NotAfter.Add(jobForgetAfter))
}

// expireJob ends a job whose lease ran out. If it never ran, that is
// reported; missing data must not look like a measurement that was not due.
func (e *Executor) expireJob(js *jobState, now time.Time) {
	js.pending = false
	if js.runsDone == 0 {
		e.total.Add(1)
		e.fail.Add(1)
		e.emit(protocol.Result{
			JobID: js.job.ID, Target: js.job.Target.ID, Type: js.job.Type,
			ErrorClass: protocol.ErrExpired, ErrorDetail: "lease ended before the job could start",
		}, now, now)
	}
	e.finishJob(js)
}
