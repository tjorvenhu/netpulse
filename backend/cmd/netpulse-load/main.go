// Command netpulse-load is the load generator of NetPulse. It simulates N
// agents against a running netpulse-server, the way the real agent talks to
// it: enrollment with a token and a proof of possession, signed heartbeats at
// the interval the server announces, signed plans fetched when the plan
// version changes and verified against the pinned controller key, and signed
// gzip uploads of results at the rate the plan's tasks give, flushed at the
// interval the server announces. It can add anonymous readers of the public
// API and open server-sent event streams.
//
// The simulated agents measure nothing. They generate plausible results for
// the tasks in their plan. A run therefore says how the server copes with the
// traffic of N agents, nothing about the agent's own resource use.
//
// Every agent can send its own X-Forwarded-For address (-xff-cidr), so that
// enrollment limits per address do not apply and GeoIP gives the nodes
// different countries and networks. The server must trust the generator as a
// proxy for that (NETPULSE_TRUSTED_PROXIES).
//
// The report (JSON) goes to stdout or -report. tests/load drives this program
// against a throwaway stack and adds what the server side saw; see
// tests/load/README.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type options struct {
	URL      string
	Audience string
	Token    string

	Agents        int
	EnrollRate    float64 // enrollments per second while ramping up
	EnrollWorkers int
	Warmup        time.Duration
	Duration      time.Duration
	Drain         time.Duration
	XFFCIDR       string

	Readers     int
	ReaderPause time.Duration
	SSE         int

	QueueMax    int
	SuccessRate float64
	RateFactor  float64 // results per task interval; above 1 is more than the plan asks for
	ReportPath  string
}

func main() {
	var o options
	flag.StringVar(&o.URL, "url", "http://127.0.0.1:8080", "base URL of the server (agent API and public API)")
	flag.StringVar(&o.Audience, "audience", "", "host the enrollment proof is bound to: the host of NETPULSE_AGENT_URL (default: host of -url)")
	flag.StringVar(&o.Token, "token", os.Getenv("NETPULSE_LOAD_TOKEN"), "enrollment token (or NETPULSE_LOAD_TOKEN)")
	flag.IntVar(&o.Agents, "agents", 10, "number of simulated agents")
	flag.Float64Var(&o.EnrollRate, "enroll-rate", 20, "enrollments per second during the ramp")
	flag.IntVar(&o.EnrollWorkers, "enroll-workers", 8, "enrollments in flight at once")
	flag.DurationVar(&o.Warmup, "warmup", 2*time.Minute, "time after the last enrollment before the measured window starts (plans arrive, the scheduler assigns)")
	flag.DurationVar(&o.Duration, "duration", 5*time.Minute, "length of the measured window")
	flag.DurationVar(&o.Drain, "drain", 90*time.Second, "time after the window to upload what is still buffered")
	flag.StringVar(&o.XFFCIDR, "xff-cidr", "", "IPv4 prefix (/24 or larger) for the X-Forwarded-For addresses of the agents, one agent per /24 in turn (empty: none)")
	flag.IntVar(&o.Readers, "readers", 0, "anonymous readers of the public API")
	flag.DurationVar(&o.ReaderPause, "reader-pause", 2*time.Second, "mean pause of a reader between two requests, varied by up to half either way")
	flag.IntVar(&o.SSE, "sse", 0, "open event streams (GET /api/v1/stream)")
	flag.IntVar(&o.QueueMax, "queue-max", 10000, "results an agent buffers before it drops the oldest")
	flag.Float64Var(&o.SuccessRate, "success-rate", 0.97, "share of generated results that are successful")
	flag.Float64Var(&o.RateFactor, "rate-factor", 1, "results per task and plan interval: 1 is what the plan asks for, above 1 drives ingest harder than the plan (the server allows a node its plan rate times 3 plus 120 results per minute)")
	flag.StringVar(&o.ReportPath, "report", "", "write the JSON report here instead of stdout")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := o.check(); err != nil {
		logger.Error("invalid options", "error", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	rep, err := run(ctx, o, logger, time.Now)
	if rep != nil {
		if werr := writeReport(o.ReportPath, rep); werr != nil {
			logger.Error("report", "error", werr)
		}
	}
	if err != nil {
		logger.Error("load run failed", "error", err)
		os.Exit(1)
	}
}

func (o *options) check() error {
	u, err := url.Parse(o.URL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("-url %q is not an absolute URL", o.URL)
	}
	o.URL = strings.TrimRight(o.URL, "/")
	if o.Audience == "" {
		o.Audience = u.Host
	}
	switch {
	case o.Agents < 0 || o.Readers < 0 || o.SSE < 0:
		return errors.New("-agents, -readers and -sse must not be negative")
	case o.Agents > 0 && o.Token == "":
		return errors.New("-token (or NETPULSE_LOAD_TOKEN) is needed to enroll agents")
	case o.EnrollRate <= 0 || o.EnrollWorkers < 1:
		return errors.New("-enroll-rate and -enroll-workers must be positive")
	case o.Duration <= 0:
		return errors.New("-duration must be positive")
	case o.SuccessRate < 0 || o.SuccessRate > 1:
		return errors.New("-success-rate must be between 0 and 1")
	case o.RateFactor <= 0 || o.RateFactor > 100:
		return errors.New("-rate-factor must be above 0 and at most 100")
	}
	if o.XFFCIDR != "" {
		p, err := netip.ParsePrefix(o.XFFCIDR)
		if err != nil {
			return fmt.Errorf("-xff-cidr: %w", err)
		}
		if !p.Addr().Is4() || p.Bits() > 24 || subnets(p)*254 < o.Agents {
			return fmt.Errorf("-xff-cidr %s must be an IPv4 prefix of /24 or larger with room for %d agents (254 per /24)", p, o.Agents)
		}
	}
	return nil
}

// subnets is the number of /24 networks in p.
func subnets(p netip.Prefix) int { return 1 << (24 - p.Bits()) }

// spreadAddr returns the address of agent i: agent i sits in /24 number
// i mod subnets(p), host 1 + i div subnets(p). Consecutive agents land in
// different /24 networks, so a GeoIP table with one entry per /24 gives them
// different countries and networks.
func spreadAddr(p netip.Prefix, i int) netip.Addr {
	n := subnets(p)
	return offsetAddr(p, (i%n)<<8|(1+i/n))
}

// xffAddr returns the i-th address of the prefix, skipping the network
// address.
func xffAddr(p netip.Prefix, i int) netip.Addr {
	return offsetAddr(p, i+1)
}

func offsetAddr(p netip.Prefix, off int) netip.Addr {
	a := p.Masked().Addr().As4()
	v := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	v += uint32(off)
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// phase tells the recorders whether the measured window is open.
type phase struct {
	recording atomic.Bool
}

func run(ctx context.Context, o options, logger *slog.Logger, now func() time.Time) (*report, error) {
	rec := newRecorder()
	ph := &phase{}
	rep := &report{Params: o.public(), StartedAt: now().UTC()}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Readers and streams start with the agents: they are part of the load
	// from the first minute, as on a real site.
	var wg sync.WaitGroup
	readers := &readerStats{}
	for i := range o.Readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reader(runCtx, o, i, rec, ph, readers)
		}()
	}
	for i := range o.SSE {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stream(runCtx, o, i, rec, ph, readers)
		}()
	}

	fleet := newFleet(o, rec, ph, logger, now)
	enrollStart := now()
	fleet.enrollAll(runCtx)
	rep.Agents.EnrollSeconds = round1(now().Sub(enrollStart).Seconds())
	logger.Info("enrollment done", "enrolled", fleet.enrolled(), "failed", fleet.enrollFailed.Load(), "seconds", rep.Agents.EnrollSeconds)
	if o.Agents > 0 && fleet.enrolled() == 0 {
		cancel()
		wg.Wait()
		rep.finish(o, fleet, rec, readers, now)
		return rep, errors.New("no agent could enroll")
	}

	agentsCtx, stopAgents := context.WithCancel(runCtx)
	agentsDone := fleet.start(agentsCtx)

	if !sleep(runCtx, o.Warmup) {
		stopAgents()
		<-agentsDone
		cancel()
		wg.Wait()
		rep.finish(o, fleet, rec, readers, now)
		return rep, ctx.Err()
	}
	rep.WindowStart = now().UTC()
	fleet.markWindow()
	ph.recording.Store(true)
	logger.Info("measured window open", "duration", o.Duration.String(), "agents_with_tasks", fleet.withTasks(), "tasks", fleet.tasks())
	sleep(runCtx, o.Duration)
	ph.recording.Store(false)
	rep.WindowEnd = now().UTC()
	fleet.closeWindow()
	logger.Info("measured window closed, draining buffers")

	// Agents stop generating and upload what they hold. Readers and
	// streams keep going until the drain is over.
	fleet.stopGenerating()
	drainCtx, cancelDrain := context.WithTimeout(ctx, o.Drain)
	fleet.drain(drainCtx)
	cancelDrain()
	stopAgents()
	<-agentsDone
	cancel()
	wg.Wait()
	rep.finish(o, fleet, rec, readers, now)
	return rep, nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func writeReport(path string, rep *report) error {
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if path != "" {
		return os.WriteFile(path, b, 0o644)
	}
	_, err = os.Stdout.Write(b)
	return err
}
