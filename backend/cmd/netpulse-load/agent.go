package main

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/protocol"
)

// counters are the fleet's result and request totals. The window copies are
// taken when the measured window opens and closes.
type counters struct {
	generated, accepted, duplicates, rejected, dropped atomic.Int64
	uploads, uploadFailures, heartbeats, plans         atomic.Int64
	planVersionsSeen                                   atomic.Int64
}

type snapshot struct {
	Generated, Accepted, Duplicates, Rejected, Dropped int64
	Uploads, UploadFailures, Heartbeats, Plans         int64
}

func (c *counters) snap() snapshot {
	return snapshot{c.generated.Load(), c.accepted.Load(), c.duplicates.Load(), c.rejected.Load(), c.dropped.Load(),
		c.uploads.Load(), c.uploadFailures.Load(), c.heartbeats.Load(), c.plans.Load()}
}

func (s snapshot) sub(o snapshot) snapshot {
	return snapshot{s.Generated - o.Generated, s.Accepted - o.Accepted, s.Duplicates - o.Duplicates, s.Rejected - o.Rejected,
		s.Dropped - o.Dropped, s.Uploads - o.Uploads, s.UploadFailures - o.UploadFailures, s.Heartbeats - o.Heartbeats, s.Plans - o.Plans}
}

type fleet struct {
	o      options
	rec    *recorder
	ph     *phase
	logger *slog.Logger
	now    func() time.Time

	agents       []*simAgent
	enrollFailed atomic.Int64
	enrollErrors sync.Map // code -> *atomic.Int64

	c                     counters
	windowOpen, windowEnd snapshot
	rejectReasons         sync.Map // reason -> *atomic.Int64

	generating atomic.Bool
	flushNow   atomic.Bool
}

func newFleet(o options, rec *recorder, ph *phase, logger *slog.Logger, now func() time.Time) *fleet {
	f := &fleet{o: o, rec: rec, ph: ph, logger: logger, now: now}
	f.generating.Store(true)
	return f
}

func (f *fleet) count(m *sync.Map, key string) {
	v, _ := m.LoadOrStore(key, new(atomic.Int64))
	v.(*atomic.Int64).Add(1)
}

func (f *fleet) enrolled() int { return len(f.agents) }

func (f *fleet) withTasks() int {
	n := 0
	for _, a := range f.agents {
		if a.taskCount.Load() > 0 {
			n++
		}
	}
	return n
}

func (f *fleet) tasks() int64 {
	var n int64
	for _, a := range f.agents {
		n += a.taskCount.Load()
	}
	return n
}

// simAgent is one simulated node.
type simAgent struct {
	f      *fleet
	c      *agenttest.Client
	rng    *rand.Rand
	index  int
	hbSec  int
	flush  int
	backTo time.Time // no upload before this (backoff_ms, 429, 503)

	mu        sync.Mutex
	tasks     []*taskRun
	buf       []protocol.Result
	taskCount atomic.Int64
	buffered  atomic.Int64
	inflight  atomic.Int64
}

type taskRun struct {
	t     protocol.Task
	every time.Duration // the task interval divided by -rate-factor
	next  time.Time
	base  float64 // typical round trip in ms of this pair
}

func newTransport() *http.Transport {
	return &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     120 * time.Second,
		DisableCompression:  true,
	}
}

// enrollAll enrolls the agents at the configured rate. An agent that is
// refused with rate_limited retries after the time the server names; any
// other failure counts and the agent is left out.
func (f *fleet) enrollAll(ctx context.Context) {
	var prefix netip.Prefix
	if f.o.XFFCIDR != "" {
		prefix = netip.MustParsePrefix(f.o.XFFCIDR)
	}
	jobs := make(chan int)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range f.o.EnrollWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				a := f.enrollOne(ctx, i, prefix)
				if a != nil {
					mu.Lock()
					f.agents = append(f.agents, a)
					mu.Unlock()
				}
			}
		}()
	}
	gap := time.Duration(float64(time.Second) / f.o.EnrollRate)
	tick := time.NewTicker(gap)
	defer tick.Stop()
feed:
	for i := range f.o.Agents {
		select {
		case <-ctx.Done():
			break feed
		case jobs <- i:
		}
		select {
		case <-ctx.Done():
			break feed
		case <-tick.C:
		}
	}
	close(jobs)
	wg.Wait()
}

func (f *fleet) enrollOne(ctx context.Context, i int, prefix netip.Prefix) *simAgent {
	c := agenttest.New(f.o.URL, f.o.Audience)
	c.HTTP = &http.Client{Timeout: 30 * time.Second, Transport: newTransport()}
	if prefix.IsValid() {
		c.ForwardedFor = spreadAddr(prefix, i).String()
	}
	for attempt := 0; attempt < 6; attempt++ {
		start := time.Now()
		resp, err := c.Enroll(ctx, f.o.Token)
		f.rec.observe("enroll", time.Since(start), statusOf(err), true)
		if err == nil {
			hb := resp.HeartbeatIntervalSec
			if hb <= 0 {
				hb = 60
			}
			return &simAgent{f: f, c: c, index: i, hbSec: hb, flush: 30, rng: rand.New(rand.NewPCG(uint64(i), uint64(time.Now().UnixNano())))}
		}
		var fail *agenttest.Failure
		if errors.As(err, &fail) && fail.Body.Code == "rate_limited" {
			wait := time.Duration(max(fail.Body.RetryAfter, 1)) * time.Second
			if !sleep(ctx, wait) {
				break
			}
			continue
		}
		f.count(&f.enrollErrors, errCode(err))
		if ctx.Err() != nil || (fail != nil && fail.Status < 500) {
			break
		}
		if !sleep(ctx, time.Second) {
			break
		}
	}
	f.enrollFailed.Add(1)
	return nil
}

func statusOf(err error) int {
	if err == nil {
		return 200
	}
	var fail *agenttest.Failure
	if errors.As(err, &fail) {
		return fail.Status
	}
	return 0 // transport error or unverified answer
}

func errCode(err error) string {
	var fail *agenttest.Failure
	if errors.As(err, &fail) {
		if fail.Body.Code != "" {
			return fail.Body.Code
		}
		return http.StatusText(fail.Status)
	}
	if errors.Is(err, agenttest.ErrUnverified) {
		return "unverified_answer"
	}
	return "transport"
}

// start runs every enrolled agent until ctx ends.
func (f *fleet) start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	var wg sync.WaitGroup
	for _, a := range f.agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.loop(ctx)
		}()
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	return done
}

func (f *fleet) markWindow()     { f.windowOpen = f.c.snap() }
func (f *fleet) closeWindow()    { f.windowEnd = f.c.snap() }
func (f *fleet) stopGenerating() { f.generating.Store(false) }

// drain asks every agent to upload what it holds and waits until all buffers
// are empty or ctx ends.
func (f *fleet) drain(ctx context.Context) {
	f.flushNow.Store(true)
	for {
		var left int64
		for _, a := range f.agents {
			left += a.buffered.Load() + a.inflight.Load()
		}
		if left == 0 {
			return
		}
		if !sleep(ctx, time.Second) {
			f.logger.Warn("drain ended with results still buffered", "results", left)
			return
		}
	}
}

// loop is the life of one agent: heartbeat, plan, generate, upload.
func (a *simAgent) loop(ctx context.Context) {
	f := a.f
	// Spread the agents over one heartbeat interval, like agents that were
	// started at different times.
	if !sleep(ctx, time.Duration(a.rng.Int64N(int64(a.hbSec)*int64(time.Second)))) {
		return
	}
	first := true
	nextHB := time.Now()
	nextFlush := time.Now().Add(time.Duration(a.flush) * time.Second)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		now := time.Now()
		if !now.Before(nextHB) {
			a.heartbeat(ctx, first)
			first = false
			nextHB = now.Add(time.Duration(a.hbSec) * time.Second)
		}
		if f.generating.Load() {
			a.generate(now)
		}
		if (f.flushNow.Load() || !now.Before(nextFlush)) && !now.Before(a.backTo) {
			a.upload(ctx)
			nextFlush = time.Now().Add(time.Duration(a.flush) * time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *simAgent) heartbeat(ctx context.Context, first bool) {
	f := a.f
	req := protocol.HeartbeatRequest{
		Metrics: protocol.NodeMetrics{UptimeSec: 3600, CPUPercent: 2.5, MemoryRSSMB: 24, Goroutines: 40, QueueResults: int(a.buffered.Load())},
	}
	if first {
		caps := agenttest.Capabilities()
		limits := protocol.LocalLimits{MaxQueueResults: f.o.QueueMax}
		req.Capabilities, req.LocalLimits = &caps, &limits
	}
	start := time.Now()
	resp, err := a.c.Heartbeat(ctx, req)
	f.rec.observe("heartbeat", time.Since(start), statusOf(err), f.ph.recording.Load())
	f.c.heartbeats.Add(1)
	if err != nil {
		return
	}
	if resp.HeartbeatIntervalSec > 0 {
		a.hbSec = resp.HeartbeatIntervalSec
	}
	if resp.ResultFlushSec > 0 {
		a.flush = resp.ResultFlushSec
	}
	if resp.PlanVersion != "" && resp.PlanVersion != a.c.PlanVersion {
		f.c.planVersionsSeen.Add(1)
		a.fetchPlan(ctx)
	}
}

func (a *simAgent) fetchPlan(ctx context.Context) {
	f := a.f
	start := time.Now()
	plan, err := a.c.Plan(ctx)
	f.rec.observe("plan", time.Since(start), statusOf(err), f.ph.recording.Load())
	f.c.plans.Add(1)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	old := make(map[string]*taskRun, len(a.tasks))
	for _, tr := range a.tasks {
		old[tr.t.ID] = tr
	}
	now := time.Now()
	runs := make([]*taskRun, 0, len(plan.Tasks))
	if !plan.Paused {
		for _, t := range plan.Tasks {
			if t.IntervalSec <= 0 {
				continue
			}
			every := time.Duration(float64(t.IntervalSec) * float64(time.Second) / f.o.RateFactor)
			if tr, ok := old[t.ID]; ok {
				tr.t, tr.every = t, every
				runs = append(runs, tr)
				continue
			}
			// First run somewhere in the first interval, like the agent's
			// jitter.
			runs = append(runs, &taskRun{t: t, every: every, next: now.Add(time.Duration(a.rng.Int64N(int64(every)))),
				base: 5 + a.rng.Float64()*120})
		}
	}
	a.tasks = runs
	a.taskCount.Store(int64(len(runs)))
}

func (a *simAgent) generate(now time.Time) {
	f := a.f
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, tr := range a.tasks {
		for !now.Before(tr.next) {
			r := fakeResult(a.rng, tr.t, tr.next, tr.next.Add(time.Duration(a.rng.Int64N(int64(time.Second)))), tr.base, f.o.SuccessRate)
			tr.next = tr.next.Add(tr.every)
			if r.StartedAt.After(now) {
				r.StartedAt = now.UTC()
			}
			a.buf = append(a.buf, r)
			f.c.generated.Add(1)
			if len(a.buf) > f.o.QueueMax {
				drop := len(a.buf) - f.o.QueueMax
				a.buf = append(a.buf[:0], a.buf[drop:]...)
				f.c.dropped.Add(int64(drop))
			}
		}
	}
	a.buffered.Store(int64(len(a.buf)))
}

// upload sends the oldest results, at most one batch per call, and removes
// whatever the server acknowledged: accepted, duplicates and rejected alike,
// as the agent does. A failed upload keeps the buffer.
func (a *simAgent) upload(ctx context.Context) {
	f := a.f
	a.mu.Lock()
	n := min(len(a.buf), protocol.MaxResultsPerBatch)
	if n == 0 {
		a.mu.Unlock()
		return
	}
	batch := append([]protocol.Result(nil), a.buf[:n]...)
	a.buf = append(a.buf[:0], a.buf[n:]...)
	a.inflight.Store(int64(n))
	a.mu.Unlock()
	defer a.inflight.Store(0)

	start := time.Now()
	ack, err := a.c.Upload(ctx, batch)
	f.rec.observe("results", time.Since(start), statusOf(err), f.ph.recording.Load())
	f.c.uploads.Add(1)
	if err != nil {
		f.c.uploadFailures.Add(1)
		wait := 15 * time.Second
		var fail *agenttest.Failure
		if errors.As(err, &fail) && fail.Body.RetryAfter > 0 {
			wait = time.Duration(fail.Body.RetryAfter) * time.Second
		}
		a.backTo = time.Now().Add(wait)
		// Put the batch back in front; the oldest results go first when
		// the buffer is full.
		a.mu.Lock()
		a.buf = append(batch, a.buf...)
		if drop := len(a.buf) - f.o.QueueMax; drop > 0 {
			a.buf = a.buf[drop:]
			f.c.dropped.Add(int64(drop))
		}
		a.buffered.Store(int64(len(a.buf)))
		a.mu.Unlock()
		return
	}
	f.c.accepted.Add(int64(ack.Accepted))
	f.c.duplicates.Add(int64(ack.Duplicates))
	f.c.rejected.Add(int64(len(ack.Rejected)))
	for _, rj := range ack.Rejected {
		f.count(&f.rejectReasons, rj.Reason)
	}
	if ack.BackoffMs > 0 {
		a.backTo = time.Now().Add(time.Duration(ack.BackoffMs) * time.Millisecond)
	}
	a.mu.Lock()
	a.buffered.Store(int64(len(a.buf)))
	a.mu.Unlock()
}
