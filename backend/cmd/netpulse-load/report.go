package main

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// recorder collects the latency of every request by endpoint. Only requests
// that finish inside the measured window count, except enrollments, which
// are recorded during the ramp.
type recorder struct {
	mu  sync.Mutex
	eps map[string]*endpoint
}

type endpoint struct {
	ms     []float64
	status map[int]int64
}

func newRecorder() *recorder { return &recorder{eps: map[string]*endpoint{}} }

func (r *recorder) observe(name string, d time.Duration, status int, record bool) {
	if !record {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.eps[name]
	if e == nil {
		e = &endpoint{status: map[int]int64{}}
		r.eps[name] = e
	}
	e.ms = append(e.ms, float64(d.Microseconds())/1000)
	e.status[status]++
}

// EndpointStats is the summary of one endpoint. Status 0 counts transport
// errors and answers whose signature did not verify.
type EndpointStats struct {
	Requests  int64            `json:"requests"`
	PerSecond float64          `json:"per_second"`
	P50Ms     float64          `json:"p50_ms"`
	P95Ms     float64          `json:"p95_ms"`
	P99Ms     float64          `json:"p99_ms"`
	MaxMs     float64          `json:"max_ms"`
	Status    map[string]int64 `json:"status"`
}

func (r *recorder) summary(window time.Duration) map[string]EndpointStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]EndpointStats, len(r.eps))
	for name, e := range r.eps {
		ms := slices.Clone(e.ms)
		sort.Float64s(ms)
		st := EndpointStats{Requests: int64(len(ms)), P50Ms: quantile(ms, 0.50), P95Ms: quantile(ms, 0.95), P99Ms: quantile(ms, 0.99),
			Status: map[string]int64{}}
		if len(ms) > 0 {
			st.MaxMs = ms[len(ms)-1]
		}
		if window > 0 && name != "enroll" {
			st.PerSecond = round3(float64(len(ms)) / window.Seconds())
		}
		for code, n := range e.status {
			st.Status[strconv.Itoa(code)] = n
		}
		out[name] = st
	}
	return out
}

// quantile of sorted values, nearest rank.
func quantile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(math.Ceil(q*float64(len(sorted)))) - 1
	i = min(max(i, 0), len(sorted)-1)
	return round3(sorted[i])
}

type report struct {
	Params      map[string]any `json:"params"`
	StartedAt   time.Time      `json:"started_at"`
	WindowStart time.Time      `json:"window_start"`
	WindowEnd   time.Time      `json:"window_end"`
	FinishedAt  time.Time      `json:"finished_at"`

	Agents struct {
		Requested     int              `json:"requested"`
		Enrolled      int              `json:"enrolled"`
		EnrollFailed  int64            `json:"enroll_failed"`
		EnrollErrors  map[string]int64 `json:"enroll_errors,omitempty"`
		EnrollSeconds float64          `json:"enroll_seconds"`
		WithTasks     int              `json:"with_tasks"`
		Tasks         int64            `json:"tasks"`
		// ExpectedResultsPerSec follows from the tasks of all plans at the
		// end of the window: the sum of 1/interval.
		ExpectedResultsPerSec float64 `json:"expected_results_per_sec"`
	} `json:"agents"`

	Endpoints map[string]EndpointStats `json:"endpoints"`

	// Window is what happened inside the measured window, Total over the
	// whole run including warm-up and drain. Accepted plus duplicates plus
	// rejected is what the server acknowledged.
	Window   resultCounts     `json:"window"`
	Total    resultCounts     `json:"total"`
	Rejected map[string]int64 `json:"rejected_by_reason,omitempty"`
	// Unsent is what was still buffered when the generator stopped.
	Unsent int64 `json:"unsent"`

	SSE struct {
		Streams       int     `json:"streams"`
		MaxOpen       int64   `json:"max_open"`
		Events        int64   `json:"events_in_window"`
		Bytes         int64   `json:"bytes_in_window"`
		Drops         int64   `json:"drops_in_window"`
		EventsPerConn float64 `json:"events_per_stream_per_min"`
	} `json:"sse"`
}

type resultCounts struct {
	Generated       int64   `json:"generated"`
	Accepted        int64   `json:"accepted"`
	Duplicates      int64   `json:"duplicates"`
	Rejected        int64   `json:"rejected"`
	Dropped         int64   `json:"dropped"`
	Uploads         int64   `json:"uploads"`
	UploadFailures  int64   `json:"upload_failures"`
	Heartbeats      int64   `json:"heartbeats"`
	PlanFetches     int64   `json:"plan_fetches"`
	AcceptedPerSec  float64 `json:"accepted_per_sec,omitempty"`
	GeneratedPerSec float64 `json:"generated_per_sec,omitempty"`
}

func counts(s snapshot, d time.Duration) resultCounts {
	c := resultCounts{Generated: s.Generated, Accepted: s.Accepted, Duplicates: s.Duplicates, Rejected: s.Rejected, Dropped: s.Dropped,
		Uploads: s.Uploads, UploadFailures: s.UploadFailures, Heartbeats: s.Heartbeats, PlanFetches: s.Plans}
	if d > 0 {
		c.AcceptedPerSec = round3(float64(s.Accepted) / d.Seconds())
		c.GeneratedPerSec = round3(float64(s.Generated) / d.Seconds())
	}
	return c
}

func (o options) public() map[string]any {
	return map[string]any{
		"url": o.URL, "audience": o.Audience, "agents": o.Agents, "enroll_rate": o.EnrollRate, "enroll_workers": o.EnrollWorkers,
		"warmup": o.Warmup.String(), "duration": o.Duration.String(), "drain": o.Drain.String(), "xff_cidr": o.XFFCIDR,
		"readers": o.Readers, "reader_pause": o.ReaderPause.String(), "sse": o.SSE, "queue_max": o.QueueMax, "success_rate": o.SuccessRate, "rate_factor": o.RateFactor,
	}
}

func (r *report) finish(o options, f *fleet, rec *recorder, rs *readerStats, now func() time.Time) {
	r.FinishedAt = now().UTC()
	window := time.Duration(0)
	if !r.WindowStart.IsZero() && !r.WindowEnd.IsZero() {
		window = r.WindowEnd.Sub(r.WindowStart)
	}
	r.Agents.Requested = o.Agents
	r.Agents.Enrolled = f.enrolled()
	r.Agents.EnrollFailed = f.enrollFailed.Load()
	r.Agents.EnrollErrors = mapCounts(&f.enrollErrors)
	r.Agents.WithTasks = f.withTasks()
	r.Agents.Tasks = f.tasks()
	var perSec float64
	for _, a := range f.agents {
		a.mu.Lock()
		for _, tr := range a.tasks {
			perSec += 1 / tr.every.Seconds()
		}
		a.mu.Unlock()
	}
	r.Agents.ExpectedResultsPerSec = round3(perSec)
	r.Endpoints = rec.summary(window)
	if window > 0 {
		r.Window = counts(f.windowEnd.sub(f.windowOpen), window)
	}
	r.Total = counts(f.c.snap(), 0)
	r.Rejected = mapCounts(&f.rejectReasons)
	for _, a := range f.agents {
		r.Unsent += a.buffered.Load() + a.inflight.Load()
	}
	r.SSE.Streams = o.SSE
	r.SSE.MaxOpen = rs.sseMaxOpen.Load()
	r.SSE.Events = rs.sseEvents.Load()
	r.SSE.Bytes = rs.sseBytes.Load()
	r.SSE.Drops = rs.sseDrops.Load()
	if o.SSE > 0 && window > 0 {
		r.SSE.EventsPerConn = round3(float64(r.SSE.Events) / float64(o.SSE) / window.Minutes())
	}
}

func mapCounts(m *sync.Map) map[string]int64 {
	out := map[string]int64{}
	m.Range(func(k, v any) bool {
		out[k.(string)] = v.(*atomic.Int64).Load()
		return true
	})
	if len(out) == 0 {
		return nil
	}
	return out
}
