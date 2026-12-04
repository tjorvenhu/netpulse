// Package engine is the agent runtime: it enrolls the node, keeps the
// heartbeat going, fetches and verifies plans, feeds the executor and uploads
// results. It only ever acts on the closed command vocabulary of the
// protocol; nothing the controller sends is executed.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/executor"
	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netclass"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/agent/internal/plan"
	"github.com/tjorvenhu/netpulse/agent/internal/queue"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/sysinfo"
	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	defaultHeartbeat = 30 * time.Second
	minHeartbeat     = 5 * time.Second
	maxHeartbeat     = 5 * time.Minute
	defaultFlush     = 10 * time.Second
	minFlush         = time.Second
	maxFlush         = 5 * time.Minute
	maxUploadBackoff = 5 * time.Minute
	rediscoverEvery  = 6 * time.Hour
	maxSeenCommands  = 256
	maxPinnedKeys    = 8
	// The controller's key list is fetched this often, and at most this
	// often when a plan names a key that is not pinned.
	keyRefreshEvery = 12 * time.Hour
	keyRefreshGap   = 10 * time.Minute

	// One upload stays below the protocol limits even when the queue
	// hands out a whole segment more than asked for.
	batchResults = protocol.MaxResultsPerBatch - 500
	batchBytes   = 3 << 20
	// uploadEarlyAt starts an upload before the flush interval when this
	// many results wait.
	uploadEarlyAt = 1000
	// A batch the controller refuses this often as invalid or too large
	// is dropped: it would block everything behind it forever.
	poisonAfter = 3
)

// TestKnobs shorten the timing for tests. Production code leaves them zero.
type TestKnobs struct {
	HeartbeatInterval  time.Duration // overrides the controller's value
	FlushInterval      time.Duration // overrides the controller's value
	BackoffBase        time.Duration
	BackoffMax         time.Duration
	BackoffMin         time.Duration
	PlanRetry          time.Duration
	SaveInterval       time.Duration
	MinTaskIntervalSec int
	Phase              func(taskID string, interval time.Duration) time.Duration
	GuardLookup        netguard.LookupFunc
	KeyRefreshEvery    time.Duration
	KeyRefreshGap      time.Duration
	// AnchorAnyPort lets anchors use any port
	// (netguard.Options.TestAnchorAnyPort), for targets on random loopback
	// ports.
	AnchorAnyPort bool
	HasRoute      func(ipVersion int) bool
	// UpdateRetry is the pause before a release that failed is tried
	// again. UpdateConfirmWithin bounds the time a freshly started release
	// has to reach the controller.
	UpdateRetry         time.Duration
	UpdateConfirmWithin time.Duration
	// KeyRotateRetry is the pause after a failed automatic key rotation.
	KeyRotateRetry time.Duration
	// NetClass replaces the detection of mobile links.
	NetClass func() netclass.Verdict
}

// Options configures an Engine.
type Options struct {
	Config  *config.Config
	Version string
	Commit  string
	Logger  *slog.Logger
	// Modules and Lookup default to the registry of package measure.
	Modules []measure.Module
	Lookup  func(protocol.MeasurementType) (measure.Module, bool)
	HTTP    *http.Client
	Now     func() time.Time
	Test    TestKnobs
	Update  UpdateOptions
}

// UpdateOptions configure the self-update.
type UpdateOptions struct {
	// Updater installs releases. Nil: releases are only announced in the
	// log.
	Updater *update.Updater
	// Reason says why this agent does not install releases itself, for the
	// log. Empty when it does.
	Reason string
	// RunningSlot is the version of the staged release this process was
	// started from, empty for the installed binary.
	RunningSlot string
}

// Errors returned by Run when the engine stops by itself.
var (
	// ErrRestart: a release is staged; the process should exit with
	// update.ExitRestart so that the service manager starts it.
	ErrRestart = errors.New("engine: a new release is staged, restart to run it")
	// ErrUnconfirmed: the release this process runs did not reach the
	// controller in time. Exiting lets the installed binary count the
	// failed start and roll back.
	ErrUnconfirmed = errors.New("engine: the new release did not reach the controller in time")
)

const (
	updateRetry         = time.Hour
	updateConfirmWithin = 10 * time.Minute
	// keyRotateRetry spaces automatic key rotations that failed. The
	// controller refuses more than one rotation an hour anyway.
	keyRotateRetry = time.Hour
)

// Engine is one running agent.
type Engine struct {
	o       Options
	cfg     *config.Config
	log     *slog.Logger
	store   *state.Store
	ident   atomic.Pointer[state.Identity]
	local   limits.Local
	guard   *netguard.Guard
	clock   *client.Clock
	cl      *client.Client
	q       *queue.Queue
	budget  *limits.Budget
	tgate   *limits.ThroughputGate
	ex      *executor.Executor
	sampler *sysinfo.Sampler
	started time.Time
	info    protocol.AgentInfo
	env     atomic.Pointer[measure.Env]

	saveMu sync.Mutex

	mu          sync.Mutex
	st          *state.State
	dirty       bool
	caps        protocol.Capabilities
	capsHash    string
	unavailable map[protocol.MeasurementType]string
	lastError   string
	curPlan     *protocol.Plan
	curSigned   *protocol.SignedPlan
	flushEvery  time.Duration
	savedOffset time.Duration

	// Owned by the control goroutine.
	sentCapsHash    string
	hbInterval      time.Duration
	lastDiscover    time.Time
	lastFetch       time.Time
	lastFetchTarget string
	forcePlan       bool
	forceCaps       bool
	announcedUpdate string
	keysFetchedAt   time.Time
	keysTriggeredAt time.Time
	rotateTriedAt   time.Time
	updateTried     map[string]time.Time

	updating     atomic.Bool
	updWG        sync.WaitGroup
	updateReport atomic.Pointer[protocol.UpdateReport]
	confirmed    atomic.Bool
	stopCh       chan struct{}
	stopOnce     sync.Once
	stopErr      error

	wake      chan struct{}
	kick      chan struct{}
	reenroll  atomic.Bool
	revokedCh chan struct{}
	revokeOne sync.Once
	sinkDrops atomic.Int64
}

// New opens the state directory, loads or creates the node key and prepares
// the runtime. It does not touch the network.
func New(o Options) (*Engine, error) {
	if o.Config == nil {
		return nil, errors.New("engine: no configuration")
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Modules == nil {
		o.Modules = measure.All()
	}
	if o.Lookup == nil {
		o.Lookup = measure.Lookup
	}
	cfg := o.Config
	store, err := state.Open(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	e := &Engine{
		o: o, cfg: cfg, log: o.Logger, store: store, started: o.Now(),
		wake: make(chan struct{}, 1), kick: make(chan struct{}, 1), revokedCh: make(chan struct{}), stopCh: make(chan struct{}),
		hbInterval: defaultHeartbeat, flushEvery: defaultFlush, updateTried: map[string]time.Time{},
	}
	fail := func(err error) (*Engine, error) {
		store.Close()
		return nil, err
	}
	id, created, permsFixed, err := store.LoadOrCreateIdentity()
	if err != nil {
		return fail(err)
	}
	e.ident.Store(id)
	if created {
		e.log.Info("node key created", "fingerprint", id.Fingerprint(), "state_dir", cfg.StateDir)
	}
	if permsFixed {
		e.log.Warn("the node key was readable by other users, permissions tightened to 0600")
	}
	if e.st, err = store.LoadState(); err != nil {
		return fail(err)
	}
	if u := o.Update.Updater; u != nil {
		if st, err := u.Status(); err != nil {
			e.log.Warn("update status unreadable", "error", err.Error())
		} else if st.Report != nil {
			e.updateReport.Store(st.Report)
		}
	}

	if cfg.Controller != nil {
		if url := cfg.Controller.String(); e.st.Controller != "" && e.st.Controller != url {
			e.log.Warn("the controller changed: the node enrolls again with the same key, pinned controller keys and the cached plan are dropped",
				"old", e.st.Controller, "new", url)
			e.st.NodeID, e.st.Name, e.st.PublicID, e.st.Status, e.st.ClaimCode, e.st.ClaimURL = "", "", "", "", "", ""
			e.st.ControllerKeys, e.st.KeysFromConfig, e.st.PlanIssuedAt = nil, false, time.Time{}
			e.st.Revoked, e.st.RevokedReason, e.st.RevokedAt, e.st.Mode = false, "", time.Time{}, state.ModeRunning
			e.st.PendingAcks, e.st.SeenCommands, e.st.DoneJobs = nil, nil, nil
			if err := store.DeletePlan(); err != nil {
				return fail(err)
			}
		}
	}
	if len(cfg.ControllerKeys) > 0 {
		keys := make([]protocol.ControllerKey, 0, len(cfg.ControllerKeys))
		for _, k := range cfg.ControllerKeys {
			keys = append(keys, protocol.ControllerKey{PublicKey: k})
		}
		e.st.ControllerKeys, e.st.KeysFromConfig = keys, true
	} else if e.st.KeysFromConfig {
		// The operator removed the key from the configuration. Trusting
		// whatever the controller says next would defeat the pin.
		e.log.Warn("NETPULSE_CONTROLLER_KEY was removed: the previously configured key stays pinned; delete the state directory to trust the controller's keys on first use")
	}

	e.local = limits.Resolve(cfg.Profile, cfg.Limits)
	e.guard = netguard.New(netguard.Options{
		AllowPrivate: cfg.AllowPrivate, AllowLoopback: cfg.AllowLoopback, Lookup: o.Test.GuardLookup, TestAnchorAnyPort: o.Test.AnchorAnyPort,
	})
	e.savedOffset = time.Duration(e.st.ClockOffsetMs) * time.Millisecond
	e.clock = client.NewClock(o.Now, e.savedOffset, e.st.ClockOffsetKnown)
	e.clock.SetMaxOffset(cfg.MaxClockOffset)
	// A state file written by a build without these bounds may carry a
	// plan issue time far ahead, which would refuse every real plan.
	e.st.PlanIssuedAt = plan.CapIssuedAt(e.st.PlanIssuedAt, o.Now())
	if cfg.Controller != nil {
		e.cl = client.New(client.Deps{
			Base: cfg.Controller, Audience: cfg.Audience(), HTTP: o.HTTP, Identity: id, Clock: e.clock,
			Logger: e.log, UserAgent: "netpulse-agent/" + o.Version, ResponseKeys: e.pinnedKeys,
		})
		e.cl.SetNodeID(e.st.NodeID)
	}
	if e.q, err = queue.Open(queue.Options{
		Dir: store.QueueDir(), MaxResults: e.local.MaxQueueResults, MaxBytes: e.local.MaxQueueBytes, Logger: e.log,
	}); err != nil {
		return fail(err)
	}
	// Traffic windows run on the system clock. The controller's time
	// moves the corrected clock and must not open a fresh budget.
	e.budget = limits.NewBudget(e.clock.Local, e.st.Traffic)
	e.sampler = sysinfo.NewSampler(o.Now, e.started)
	e.info = sysinfo.AgentInfo(o.Version, o.Commit, e.local.Profile, cfg.Channel, cfg.AutoUpdate, e.started)
	// The throughput day runs on the system clock like the traffic budget.
	// In a container the agent sees its own namespace and not the host's
	// link, so the detection answers "unknown" there.
	detect := o.Test.NetClass
	if detect == nil {
		inContainer := e.info.Runtime != "native"
		detect = func() netclass.Verdict { return netclass.Detect(inContainer) }
	}
	testMB := cfg.ThroughputMaxTestMB
	if testMB <= 0 {
		testMB = limits.ThroughputDefaultTestMB
	}
	e.tgate = limits.NewThroughputGate(e.clock.Local, limits.ThroughputConfig{
		Allowed: e.local.AllowThroughput, DayBytes: int64(e.local.ThroughputMBDay) << 20, TestBytes: int64(testMB) << 20,
		Hosts: cfg.ThroughputHosts, Metered: cfg.Metered,
	}, detect, e.st.Throughput)
	e.env.Store(&measure.Env{Guard: e.guard, Logger: e.log, UserAgent: cfg.UserAgent(o.Version), Now: e.clock.Now,
		DNSReferenceZones: cfg.DNSReferenceZones, Throughput: e.tgate})
	e.ex = executor.New(executor.Deps{
		Logger: e.log, NodeID: id.Fingerprint(),
		Offset: func() time.Duration { off, _ := e.clock.Offset(); return off },
		Env:    e.env.Load, Lookup: o.Lookup, Budget: e.budget,
		Sink: e.sink, JobDone: e.jobDone, Phase: o.Test.Phase,
	})
	return e, nil
}

// Close releases the state directory. Call it after Run returned.
func (e *Engine) Close() error {
	if err := e.q.Flush(); err != nil {
		e.log.Warn("result queue not fully written to disk", "error", err.Error())
	}
	e.save()
	return e.store.Close()
}

// Identity returns the node key.
func (e *Engine) Identity() *state.Identity { return e.ident.Load() }

// pinnedKeys returns the pinned controller keys. Every answer of the
// controller is verified against them.
func (e *Engine) pinnedKeys() []protocol.ControllerKey {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.st.ControllerKeys)
}

// Snapshot returns a copy of the persistent state.
func (e *Engine) Snapshot() *state.State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.Clone()
}

// Capabilities returns what discovery found.
func (e *Engine) Capabilities() protocol.Capabilities {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.caps
}

// Stats returns the executor counters.
func (e *Engine) Stats() executor.Stats { return e.ex.Stats() }

// QueueLen returns the number of results waiting for upload.
func (e *Engine) QueueLen() int { return e.q.Len() }

func (e *Engine) setLastError(msg string) {
	if len(msg) > 200 {
		msg = msg[:200]
	}
	e.mu.Lock()
	e.lastError = msg
	e.mu.Unlock()
}

func (e *Engine) nodeID() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.NodeID
}

func (e *Engine) isRevoked() bool {
	select {
	case <-e.revokedCh:
		return true
	default:
		return false
	}
}

func (e *Engine) mode() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.Mode
}

// State names the state reported in the heartbeat.
func (e *Engine) State() string {
	switch e.mode() {
	case state.ModeStopped:
		return "stopped"
	case state.ModePausedRemote:
		return "paused_remote"
	}
	if e.cfg.Paused {
		return "paused_local"
	}
	if limited, _ := e.budget.Limited(); limited {
		return "limited"
	}
	return "running"
}

// save writes the state file.
func (e *Engine) save() {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	now := e.clock.Now()
	off, known := e.clock.Offset()
	e.mu.Lock()
	e.st.Traffic = e.budget.Snapshot()
	e.st.Throughput = e.tgate.Snapshot()
	e.st.ClockOffsetMs, e.st.ClockOffsetKnown = off.Milliseconds(), known
	e.savedOffset = off
	for id, forget := range e.st.DoneJobs {
		if now.After(forget) {
			delete(e.st.DoneJobs, id)
		}
	}
	if n := len(e.st.SeenCommands); n > maxSeenCommands {
		e.st.SeenCommands = slices.Clone(e.st.SeenCommands[n-maxSeenCommands:])
	}
	e.dirty = false
	snapshot := e.st.Clone()
	e.mu.Unlock()
	e.budget.TakeDirty()
	e.tgate.TakeDirty()
	if err := e.store.SaveState(snapshot); err != nil {
		e.log.Error("cannot write the state file", "error", err.Error())
		e.setLastError("state file: " + err.Error())
	}
}

func (e *Engine) markDirty() {
	e.mu.Lock()
	e.dirty = true
	e.mu.Unlock()
}

// sink receives results from the executor.
func (e *Engine) sink(r protocol.Result) {
	data, err := json.Marshal(r)
	if err != nil {
		e.sinkDrops.Add(1)
		e.log.Error("result cannot be encoded", "type", string(r.Type), "error", err.Error())
		return
	}
	if err := e.q.Push(data); err != nil {
		e.log.Error("result refused by the queue", "type", string(r.Type), "error", err.Error())
		return
	}
	if e.q.Len() >= uploadEarlyAt {
		select {
		case e.kick <- struct{}{}:
		default:
		}
	}
}

func (e *Engine) jobDone(id string, forgetAfter time.Time) {
	e.mu.Lock()
	if e.st.DoneJobs == nil {
		e.st.DoneJobs = map[string]time.Time{}
	}
	e.st.DoneJobs[id] = forgetAfter
	e.dirty = true
	e.mu.Unlock()
}

// discover runs capability discovery and installs the result.
func (e *Engine) discover(ctx context.Context) {
	env := *e.env.Load()
	rep := sysinfo.Discover(ctx, sysinfo.Deps{
		Env: &env, Modules: e.o.Modules, Controller: e.cfg.Controller, StateDir: e.cfg.StateDir,
		Logger: e.log, HasRoute: e.o.Test.HasRoute,
	})
	env.HasIPv4, env.HasIPv6 = rep.Capabilities.IPv4, rep.Capabilities.IPv6
	e.env.Store(&env)
	hash := sysinfo.Hash(rep.Capabilities, e.local.Report())
	e.mu.Lock()
	changed := e.capsHash != "" && e.capsHash != hash
	e.caps, e.capsHash, e.unavailable = rep.Capabilities, hash, rep.Unavailable
	cur, signed := e.curPlan, e.curSigned
	e.mu.Unlock()
	e.lastDiscover = e.o.Now()
	e.log.Info("capabilities", "types", rep.Capabilities.Types, "ipv4", rep.Capabilities.IPv4, "ipv6", rep.Capabilities.IPv6,
		"icmp_raw", rep.Capabilities.ICMPRaw, "icmp_datagram", rep.Capabilities.ICMPDatagram, "missing", rep.Capabilities.Missing)
	if changed && cur != nil {
		// What can run changed: check the plan against it again.
		e.applyPlan(signed, cur, false)
	}
}

func (e *Engine) backoff() *client.Backoff {
	b := &client.Backoff{Base: time.Second, Max: 5 * time.Minute, Min: 500 * time.Millisecond}
	if k := e.o.Test; k.BackoffBase > 0 {
		b.Base, b.Max, b.Min = k.BackoffBase, k.BackoffMax, k.BackoffMin
	}
	return b
}

// Enroll registers the node if it is not enrolled yet and returns the state.
// It is the body of the "enroll" command.
func (e *Engine) Enroll(ctx context.Context) (*state.State, error) {
	if err := e.cfg.RequireController(); err != nil {
		return nil, err
	}
	if e.Snapshot().Revoked {
		return nil, errors.New("this identity was revoked by the controller")
	}
	if e.nodeID() == "" {
		e.discover(ctx)
		if err := e.enroll(ctx); err != nil {
			return nil, err
		}
	}
	return e.Snapshot(), nil
}

// RenewClaimCode enrolls again with the key of the node. While the node
// belongs to no account the controller answers with a fresh claim code; for
// a claimed node the answer has none, and the stored code is cleared. A node
// that is not enrolled yet enrolls as with Enroll.
func (e *Engine) RenewClaimCode(ctx context.Context) (*state.State, error) {
	if err := e.cfg.RequireController(); err != nil {
		return nil, err
	}
	if e.Snapshot().Revoked {
		return nil, errors.New("this identity was revoked by the controller")
	}
	e.discover(ctx)
	if err := e.enroll(ctx); err != nil {
		return nil, err
	}
	return e.Snapshot(), nil
}

// Run operates the agent until ctx ends.
func (e *Engine) Run(ctx context.Context) error {
	if err := e.cfg.RequireController(); err != nil {
		return err
	}
	if len(e.cfg.AllowPrivate) > 0 {
		e.log.Warn("ADDRESS POLICY EXEMPTIONS ARE ACTIVE: this node measures destinations inside the listed networks. "+
			"This is meant for private measurement networks and tests, never for a public node. The controller is told.",
			"cidrs", e.guard.PolicyOverrides())
	}
	e.mu.Lock()
	if e.st.HasRun {
		e.st.RestartCount++
	}
	e.st.HasRun = true
	revoked, reason := e.st.Revoked, e.st.RevokedReason
	e.mu.Unlock()
	e.save()
	if revoked {
		e.log.Error("this identity was revoked by the controller: no measurements, no contact with the controller. "+
			"To take part again, remove the state directory and enroll a new identity.", "reason", reason)
		<-ctx.Done()
		return nil
	}

	var wg sync.WaitGroup
	exCtx, stopExecutor := context.WithCancel(context.Background())
	defer stopExecutor()
	wg.Go(func() { e.ex.Run(exCtx) })
	e.ex.SetPaused(e.cfg.Paused || e.mode() != state.ModeRunning)
	e.discover(ctx)
	e.loadCachedPlan()

	loops, stopLoops := context.WithCancel(ctx)
	defer stopLoops()
	var lw sync.WaitGroup
	lw.Go(func() { e.control(loops) })
	lw.Go(func() { e.uploader(loops) })
	lw.Go(func() { e.saver(loops) })
	if slot := e.o.Update.RunningSlot; slot != "" && e.o.Update.Updater != nil {
		lw.Go(func() { e.confirmDeadline(loops, slot) })
	}
	var err error
	select {
	case <-ctx.Done():
	case <-e.stopCh:
		err = e.stopErr
	}
	stopLoops()
	lw.Wait()
	e.updWG.Wait()
	stopExecutor()
	wg.Wait()
	return err
}

// stop ends Run with err.
func (e *Engine) stop(err error) {
	e.stopOnce.Do(func() {
		e.stopErr = err
		close(e.stopCh)
	})
}

func (e *Engine) stopping() bool {
	select {
	case <-e.stopCh:
		return true
	default:
		return false
	}
}

// loadCachedPlan resumes the plan of the previous run, if it still verifies.
// The cache is trusted exactly as much as the network: not at all.
func (e *Engine) loadCachedPlan() {
	if e.mode() == state.ModeStopped || e.nodeID() == "" {
		return
	}
	sp, err := e.store.LoadPlan()
	if err != nil {
		e.log.Warn("cached plan unreadable", "error", err.Error())
		return
	}
	if sp == nil {
		return
	}
	st := e.Snapshot()
	p, err := plan.Verify(sp, st.ControllerKeys, st.NodeID, e.planAt(), st.PlanIssuedAt)
	if err != nil {
		e.log.Info("cached plan not usable", "reason", err.Error())
		return
	}
	e.applyPlan(sp, p, false)
}

// planAt is the time plans and keys are judged at.
func (e *Engine) planAt() plan.At {
	return plan.At{Now: e.clock.Now(), Expiry: e.clock.Expiry()}
}

// applyPlan hands a verified plan to the executor.
func (e *Engine) applyPlan(sp *protocol.SignedPlan, p *protocol.Plan, persist bool) {
	bl := e.guard.LoadBlocklist(p.Blocklist)
	if invalid := bl.Invalid; len(invalid) > 0 {
		e.log.Error("blocklist entries not understood: these destinations are NOT blocked", "count", len(invalid), "first", invalid[0])
		e.setLastError(fmt.Sprintf("plan %s: %d blocklist entries not understood", p.Version, len(invalid)))
	}
	if asn := bl.Unsupported; len(asn) > 0 {
		e.log.Info("blocklist entries for autonomous systems are left to the controller, which keeps their targets out of the plan",
			"count", len(asn), "first", asn[0])
	}
	e.mu.Lock()
	unavailable := make(map[protocol.MeasurementType]string, len(e.unavailable))
	for k, v := range e.unavailable {
		unavailable[k] = v
	}
	done := make(map[string]bool, len(e.st.DoneJobs))
	for id := range e.st.DoneJobs {
		done[id] = true
	}
	e.mu.Unlock()
	checker := plan.Checker{Local: e.local, Lookup: e.o.Lookup, Unavailable: unavailable, MinIntervalSec: e.o.Test.MinTaskIntervalSec,
		ThroughputHosts: e.cfg.ThroughputHosts}
	tasks, jobs, rejected := checker.Check(p)
	e.tgate.SetPlan(p.Throughput, p.NetworkType)
	e.ex.SetPlan(&executor.Plan{
		Version: p.Version, ExpiresAt: p.ExpiresAt, Paused: p.Paused,
		Tasks: tasks, Jobs: jobs, Rejected: rejected,
		Limits: e.local.Effective(p.Limits), DoneJobs: done,
	})
	issued := plan.CapIssuedAt(p.IssuedAt, e.clock.Local())
	e.mu.Lock()
	e.curPlan, e.curSigned = p, sp
	if issued.After(e.st.PlanIssuedAt) {
		e.st.PlanIssuedAt = issued
		e.dirty = true
	}
	e.mu.Unlock()
	e.log.Info("plan in effect", "version", p.Version, "tasks", len(tasks), "jobs", len(jobs), "refused", len(rejected),
		"blocklist", len(p.Blocklist), "paused", p.Paused, "expires_at", p.ExpiresAt.UTC().Format(time.RFC3339))
	if persist {
		if err := e.store.SavePlan(sp); err != nil {
			e.log.Warn("plan cache not written", "error", err.Error())
		}
		e.save()
	}
}

func (e *Engine) dropPlan() {
	e.ex.SetPlan(nil)
	e.tgate.SetPlan(nil, "")
	e.mu.Lock()
	e.curPlan, e.curSigned = nil, nil
	e.mu.Unlock()
	if err := e.store.DeletePlan(); err != nil {
		e.log.Warn("plan cache not removed", "error", err.Error())
	}
}

// planVersion returns the version being executed, "" if there is none or it
// has expired.
func (e *Engine) planVersion() string {
	now := e.clock.Expiry()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.curPlan == nil || !now.Before(e.curPlan.ExpiresAt) {
		return ""
	}
	return e.curPlan.Version
}

func (e *Engine) revoke(reason string) {
	e.revokeOne.Do(func() {
		e.log.Error("identity revoked by the controller: measurements stopped for good", "reason", reason)
		e.mu.Lock()
		e.st.Revoked, e.st.RevokedReason, e.st.RevokedAt = true, reason, e.clock.Now().UTC()
		e.mu.Unlock()
		close(e.revokedCh)
		e.ex.CancelRunning()
		e.dropPlan()
		e.save()
	})
}

func validKeys(keys []protocol.ControllerKey) []protocol.ControllerKey {
	var out []protocol.ControllerKey
	for _, k := range keys {
		if _, err := protocol.DecodePublicKey(k.PublicKey); err == nil && len(out) < maxPinnedKeys {
			out = append(out, k)
		}
	}
	return out
}

// enroll registers the node key. A key the controller already knows gets its
// node back.
func (e *Engine) enroll(ctx context.Context) error {
	e.mu.Lock()
	caps := e.caps
	e.mu.Unlock()
	if off, known := e.clock.Offset(); known {
		ms := off.Milliseconds()
		caps.ClockOffsetMs = &ms
	}
	resp, err := e.cl.Enroll(ctx, e.cfg.EnrollmentToken, e.info, caps, e.local.Report())
	if client.CodeOf(err) == client.CodeKeyReplaced && e.tryPendingKey(ctx) {
		resp, err = e.cl.Enroll(ctx, e.cfg.EnrollmentToken, e.info, caps, e.local.Report())
	}
	if err != nil {
		if client.CodeOf(err) == client.CodeRevoked {
			e.revoke("enrollment refused: identity revoked")
		}
		return err
	}
	offered := validKeys(resp.ControllerKeys)
	e.mu.Lock()
	old := e.st.NodeID
	e.st.NodeID, e.st.Name, e.st.PublicID, e.st.Status = resp.NodeID, resp.Name, resp.PublicID, resp.Status
	e.st.ClaimCode, e.st.ClaimURL = resp.ClaimCode, resp.ClaimURL
	e.st.Controller = e.cfg.Controller.String()
	if e.st.EnrolledAt.IsZero() || old != resp.NodeID {
		e.st.EnrolledAt = e.clock.Now().UTC().Truncate(time.Second)
	}
	pinnedNow := false
	if len(e.st.ControllerKeys) == 0 {
		// Trust on first use. Later enrollments never replace the pin.
		e.st.ControllerKeys, pinnedNow = offered, len(offered) > 0
	}
	pinned := len(e.st.ControllerKeys)
	sameKeys := slices.EqualFunc(e.st.ControllerKeys, offered, func(a, b protocol.ControllerKey) bool { return a.PublicKey == b.PublicKey })
	fromConfig := e.st.KeysFromConfig
	e.mu.Unlock()
	e.cl.SetNodeID(resp.NodeID)
	if old != "" && old != resp.NodeID {
		e.log.Warn("the controller assigned a new node id to this key", "old", old, "new", resp.NodeID)
		e.dropPlan()
	}
	switch {
	case pinned == 0:
		e.log.Error("the controller announced no usable plan signing key: no plan can be accepted")
	case pinnedNow:
		e.log.Info("controller plan signing keys pinned on first enrollment", "keys", pinned)
	case !sameKeys && !fromConfig:
		e.log.Warn("the controller announces other plan signing keys than the pinned ones: the pinned keys stay in force")
	}
	if resp.HeartbeatIntervalSec > 0 {
		e.hbInterval = time.Duration(resp.HeartbeatIntervalSec) * time.Second
	}
	e.sentCapsHash = ""
	e.save()
	e.log.Info("enrolled", "node_id", resp.NodeID, "name", resp.Name, "status", string(resp.Status),
		"claim_code", resp.ClaimCode, "claim_url", resp.ClaimURL, "key", e.Identity().Fingerprint())
	e.forgetEnrollmentToken()
	return nil
}

// refreshKeys fetches the controller's plan signing keys and pins those that
// are new, in addition to the pinned ones. It reports whether a key was added.
//
// A key is pinned only from a list signed for this node by a key that is
// already pinned, so whoever answers in the controller's name cannot add a
// key without a pinned private key. The same list can end a pinned key
// earlier (retirement), never later; expired keys are dropped as long as one
// valid key stays. A pinned key is never replaced, and keys pinned from the
// operator's configuration are never changed from the network.
func (e *Engine) refreshKeys(ctx context.Context) bool {
	e.keysFetchedAt = e.o.Now()
	e.mu.Lock()
	fromConfig := e.st.KeysFromConfig
	trusted := append([]protocol.ControllerKey(nil), e.st.ControllerKeys...)
	nodeID := e.st.NodeID
	e.mu.Unlock()
	if fromConfig || len(trusted) == 0 {
		return false
	}
	resp, err := e.cl.FetchControllerKeys(ctx)
	if err != nil {
		switch client.CodeOf(err) {
		case client.CodeRevoked:
			e.revoke("controller answered: revoked")
		case client.CodeUnknownNode:
			e.reenroll.Store(true)
		}
		e.log.Warn("controller keys not fetched", "error", err.Error())
		return false
	}
	if resp.Signed == nil {
		e.log.Warn("the controller key list is not signed: no key pinned")
		return false
	}
	list, err := protocol.VerifyKeyList(*resp.Signed, trusted, nodeID, e.clock.Expiry())
	if err != nil {
		e.log.Warn("the controller key list is not signed by a pinned key: no key pinned", "error", err.Error())
		return false
	}
	e.mu.Lock()
	merged, m := mergeKeys(e.st.ControllerKeys, decodableKeys(list.ControllerKeys, maxListedKeys), e.clock.Expiry())
	changed := m.changed()
	if changed {
		e.st.ControllerKeys, e.dirty = merged, true
	}
	e.mu.Unlock()
	if len(m.conflicts) > 0 {
		e.log.Warn("the controller announces a pinned key id with another key: not pinned", "key_ids", m.conflicts)
	}
	if m.noRoom > 0 {
		e.log.Warn("no room to pin more controller keys", "dropped", m.noRoom, "pinned", maxPinnedKeys)
	}
	if m.keptLast {
		e.log.Error("the controller key list would end every pinned key: the pinned keys stay as they are. " +
			"If the controller's keys were replaced after a compromise, this node needs the new key out of band (NETPULSE_CONTROLLER_KEY or a new enrollment)")
	}
	if len(m.shortened) > 0 {
		e.log.Warn("the controller retired pinned plan signing keys: they end earlier", "key_ids", m.shortened)
	}
	if len(m.removed) > 0 {
		e.log.Info("expired controller plan signing keys unpinned", "key_ids", m.removed)
	}
	if len(m.added) > 0 {
		e.log.Warn("new controller plan signing keys pinned in addition to the existing ones", "key_ids", m.added)
	}
	if changed {
		e.save()
	}
	return len(m.added) > 0
}

// maxListedKeys bounds how many entries of a key list are looked at: the
// valid keys and the retired ones the controller still names.
const maxListedKeys = 64

// decodableKeys returns the first limit keys with a readable public key.
func decodableKeys(keys []protocol.ControllerKey, limit int) []protocol.ControllerKey {
	var out []protocol.ControllerKey
	for _, k := range keys {
		if _, err := protocol.DecodePublicKey(k.PublicKey); err == nil && len(out) < limit {
			out = append(out, k)
		}
	}
	return out
}

type keyMerge struct {
	added     []string
	conflicts []string
	noRoom    int
	shortened []string
	removed   []string
	// keptLast is set when the list would have left no valid key; the
	// pinned keys were then kept unchanged.
	keptLast bool
}

func (m keyMerge) changed() bool {
	return len(m.added) > 0 || len(m.shortened) > 0 || len(m.removed) > 0
}

// mergeKeys applies a verified key list to the pinned keys.
//
//   - A pinned key named in the list with an earlier NotAfter takes that
//     NotAfter. A later one, or none, changes nothing: a list can end a key,
//     never extend it.
//   - Pinned keys past their NotAfter are dropped.
//   - Offered keys that are new are added. One that is expired, or that
//     reuses the ID of a pinned key with another public key, is not taken.
//     When maxPinnedKeys are pinned, the new key is dropped.
//   - A pinned key missing from the list stays: whoever signs the list must
//     name a key to end it.
//   - If the result had no valid key left, the pinned keys stay unchanged:
//     the agent never ends its last valid key by itself.
func mergeKeys(pinned, offered []protocol.ControllerKey, now time.Time) ([]protocol.ControllerKey, keyMerge) {
	var m keyMerge
	valid := func(k protocol.ControllerKey) bool { return k.NotAfter == nil || !now.After(*k.NotAfter) }
	out := make([]protocol.ControllerKey, 0, len(pinned))
	for _, p := range pinned {
		for _, k := range offered {
			if k.PublicKey != p.PublicKey || k.NotAfter == nil || (p.NotAfter != nil && !k.NotAfter.Before(*p.NotAfter)) {
				continue
			}
			end := *k.NotAfter
			p.NotAfter = &end
			if !slices.Contains(m.shortened, p.KeyID) {
				m.shortened = append(m.shortened, p.KeyID)
			}
		}
		if !valid(p) {
			m.removed = append(m.removed, p.KeyID)
			continue
		}
		out = append(out, p)
	}
	// A key that was pinned and dropped above is known too: it does not come
	// back.
	known := func(f func(protocol.ControllerKey) bool) bool {
		return slices.ContainsFunc(pinned, f) || slices.ContainsFunc(out, f)
	}
	for _, k := range offered {
		if known(func(p protocol.ControllerKey) bool { return p.PublicKey == k.PublicKey }) {
			continue
		}
		if k.KeyID != "" && known(func(p protocol.ControllerKey) bool { return p.KeyID == k.KeyID }) {
			m.conflicts = append(m.conflicts, k.KeyID)
			continue
		}
		if !valid(k) {
			continue
		}
		if len(out) >= maxPinnedKeys {
			m.noRoom++
			continue
		}
		out = append(out, k)
		m.added = append(m.added, k.KeyID)
	}
	if !slices.ContainsFunc(out, valid) {
		return slices.Clone(pinned), keyMerge{keptLast: true}
	}
	return out, m
}

func jittered(d time.Duration) time.Duration {
	// Plus or minus ten percent, so that nodes started together drift apart.
	return d - d/10 + rand.N(d/5+1)
}

func clamp(d, lo, hi time.Duration) time.Duration { return min(max(d, lo), hi) }

// control is the heartbeat loop. It is the only goroutine that enrolls,
// applies commands and changes the plan.
func (e *Engine) control(ctx context.Context) {
	bo := e.backoff()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.revokedCh:
			return
		case <-timer.C:
		case <-e.wake:
		}
		timer.Reset(e.tick(ctx, bo))
	}
}

// enrollRefusedDelay is the least wait after the controller refused an
// enrollment (token unknown, revoked or used up, public enrollment off). That
// does not fix itself within minutes, and fast retries only pile up 403
// answers, for which a WAF in front of the controller bans the node's address
// (CrowdSec http-generic-403-bf). Only the delay depends on the status, so an
// unsigned answer can make the agent wait, nothing else.
const enrollRefusedDelay = 15 * time.Minute

func refusedEnrollment(err error) bool {
	var ae *client.APIError
	return errors.As(err, &ae) && (ae.Status == 400 || ae.Status == 401 || ae.Status == 403)
}

func (e *Engine) failDelay(what string, err error, bo *client.Backoff) time.Duration {
	if errors.Is(err, context.Canceled) {
		return time.Hour
	}
	delay := max(bo.Next(), client.RetryAfterOf(err))
	if what == "enrollment" && refusedEnrollment(err) {
		floor := enrollRefusedDelay
		if m := e.o.Test.BackoffMax; m > 0 {
			floor = m
		}
		delay = max(delay, jittered(floor))
	}
	e.setLastError(what + ": " + err.Error())
	e.log.Warn(what+" failed", "error", err.Error(), "retry_in", delay.Round(time.Millisecond).String(), "attempt", bo.Attempt())
	return delay
}

func (e *Engine) tick(ctx context.Context, bo *client.Backoff) time.Duration {
	if e.nodeID() == "" || e.reenroll.Load() {
		if err := e.enroll(ctx); err != nil {
			return e.failDelay("enrollment", err, bo)
		}
		e.reenroll.Store(false)
	}
	if e.forceCaps || e.o.Now().Sub(e.lastDiscover) >= rediscoverEvery {
		e.discover(ctx)
	}
	req, sentHash := e.buildHeartbeat()
	resp, err := e.cl.Heartbeat(ctx, req)
	if err != nil {
		switch code := client.CodeOf(err); code {
		case client.CodeRevoked:
			// Only a validly signed answer gets here (client.CodeOf).
			e.revoke("controller answered: revoked")
			return time.Hour
		case client.CodeUnknownNode:
			// The controller lost the node (restore from a backup). The
			// identity is the key: enroll again with the same one.
			e.reenroll.Store(true)
		case client.CodeKeyReplaced, client.CodeBadSignature:
			// A key rotation whose answer was lost: the controller may
			// hold the key this node rotated to.
			if e.tryPendingKey(ctx) {
				bo.Reset()
				return 0
			}
			if code == client.CodeKeyReplaced {
				e.log.Error("THE CONTROLLER KNOWS THIS NODE UNDER A NEWER KEY: the node key in the state directory was replaced by a key rotation. " +
					"Restore the state directory that holds the newer key, or remove the state directory and enroll a new identity")
			}
		}
		return e.failDelay("heartbeat", err, bo)
	}
	bo.Reset()
	e.setLastError("")
	e.sentCapsHash = sentHash
	e.forceCaps = false
	e.confirmSlot()
	every := keyRefreshEvery
	if k := e.o.Test.KeyRefreshEvery; k > 0 {
		every = k
	}
	if e.keysFetchedAt.IsZero() {
		e.keysFetchedAt = e.o.Now() // the keys of the enrollment are fresh enough
	} else if e.o.Now().Sub(e.keysFetchedAt) >= every {
		e.refreshKeys(ctx)
	}
	again := e.afterHeartbeat(ctx, req, resp)
	if e.isRevoked() {
		return time.Hour
	}
	e.maybeRotateKey(ctx)
	interval := clamp(e.hbInterval, minHeartbeat, maxHeartbeat)
	if k := e.o.Test.HeartbeatInterval; k > 0 {
		interval = k
	}
	if again {
		// Commands were applied: confirm them without waiting a whole
		// interval.
		return min(interval, time.Second) / 4
	}
	return jittered(interval)
}

func (e *Engine) buildHeartbeat() (*protocol.HeartbeatRequest, string) {
	stats := e.ex.Stats()
	traffic := e.budget.Snapshot()
	cpu, rss := e.sampler.Sample()
	req := &protocol.HeartbeatRequest{
		Agent:       e.info,
		PlanVersion: e.planVersion(),
		State:       e.State(),
		Metrics: protocol.NodeMetrics{
			UptimeSec:         int64(e.o.Now().Sub(e.started) / time.Second),
			CPUPercent:        cpu,
			MemoryRSSMB:       rss,
			Goroutines:        runtime.NumGoroutine(),
			QueueResults:      e.q.Len(),
			QueueDropped:      e.q.Dropped() + e.sinkDrops.Load(),
			MeasurementsTotal: stats.Total,
			MeasurementsOK:    stats.OK,
			MeasurementsFail:  stats.Fail,
			MeasurementsSkip:  stats.Skip,
			TrafficBytesHour:  traffic.HourBytes,
			TrafficBytesDay:   traffic.DayBytes,
			TrafficBytesMonth: traffic.MonthBytes,
		},
	}
	var offset *int64
	if off, known := e.clock.Offset(); known {
		ms := off.Milliseconds()
		offset = &ms
		req.Metrics.ClockOffsetMs = offset
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	req.Update = e.updateReport.Load()
	req.Metrics.RestartCount = e.st.RestartCount
	req.Metrics.LastError = e.lastError
	req.AckedCommands = slices.Clone(e.st.PendingAcks)
	req.CapabilitiesHash = e.capsHash
	if e.capsHash != e.sentCapsHash {
		caps := e.caps
		caps.ClockOffsetMs = offset
		limits := e.local.Report()
		req.Capabilities, req.LocalLimits = &caps, &limits
	}
	return req, e.capsHash
}

// afterHeartbeat applies a heartbeat response. It reports whether another
// heartbeat should follow at once.
func (e *Engine) afterHeartbeat(ctx context.Context, req *protocol.HeartbeatRequest, resp *protocol.HeartbeatResponse) (again bool) {
	e.mu.Lock()
	if resp.Name != "" && resp.Name != e.st.Name {
		e.log.Info("the controller renamed the node", "old", e.st.Name, "new", resp.Name)
		e.st.Name, e.dirty = resp.Name, true
	}
	if resp.Status != "" && resp.Status != e.st.Status {
		e.st.Status, e.dirty = resp.Status, true
	}
	// What this heartbeat carried is confirmed.
	if len(req.AckedCommands) > 0 {
		e.st.PendingAcks = slices.DeleteFunc(e.st.PendingAcks, func(id string) bool { return slices.Contains(req.AckedCommands, id) })
		e.dirty = true
	}
	if resp.ResultFlushSec > 0 {
		e.flushEvery = clamp(time.Duration(resp.ResultFlushSec)*time.Second, minFlush, maxFlush)
	}
	e.mu.Unlock()
	if resp.HeartbeatIntervalSec > 0 {
		e.hbInterval = time.Duration(resp.HeartbeatIntervalSec) * time.Second
	}
	e.considerUpdate(ctx, resp.Update)

	for _, cmd := range resp.Commands {
		if e.command(cmd) {
			again = true
		}
		if e.isRevoked() {
			return false
		}
	}
	e.maybeFetchPlan(ctx, resp.PlanVersion)
	e.mu.Lock()
	dirty := e.dirty
	e.mu.Unlock()
	if again || dirty {
		e.save()
	}
	return again
}

// command applies one controller command and reports whether it was new. The
// vocabulary is closed: a type this build does not know is ignored and not
// acknowledged.
func (e *Engine) command(cmd protocol.Command) (applied bool) {
	if cmd.ID == "" || len(cmd.ID) > 128 {
		return false
	}
	e.mu.Lock()
	seen := slices.Contains(e.st.SeenCommands, cmd.ID)
	e.mu.Unlock()
	if !seen {
		switch cmd.Type {
		case protocol.CmdPause:
			e.setMode(state.ModePausedRemote)
			e.ex.SetPaused(true)
		case protocol.CmdResume:
			e.setMode(state.ModeRunning)
			e.ex.SetPaused(e.cfg.Paused)
			e.forcePlan = true
		case protocol.CmdEmergencyStop:
			e.setMode(state.ModeStopped)
			e.ex.SetPaused(true)
			e.ex.CancelRunning()
			e.dropPlan()
		case protocol.CmdRefreshPlan:
			e.forcePlan = true
		case protocol.CmdReportCaps:
			e.forceCaps = true
			e.sentCapsHash = ""
		case protocol.CmdRevoked:
			e.revoke(cmd.Reason)
			return false
		default:
			e.log.Warn("unknown command ignored", "id", cmd.ID, "type", string(cmd.Type))
			return false
		}
		e.log.Info("command applied", "id", cmd.ID, "type", string(cmd.Type), "reason", cmd.Reason)
	}
	// A command that arrives a second time is acknowledged again, but not
	// applied again and not answered in a hurry.
	e.mu.Lock()
	if !seen {
		e.st.SeenCommands = append(e.st.SeenCommands, cmd.ID)
	}
	if !slices.Contains(e.st.PendingAcks, cmd.ID) {
		e.st.PendingAcks = append(e.st.PendingAcks, cmd.ID)
	}
	e.dirty = true
	e.mu.Unlock()
	return !seen
}

func (e *Engine) setMode(m string) {
	e.mu.Lock()
	e.st.Mode, e.dirty = m, true
	e.mu.Unlock()
}

// maybeFetchPlan downloads the plan when the controller advertises another
// version than the one in effect, when the plan in effect is about to
// expire, or when a command asked for it.
func (e *Engine) maybeFetchPlan(ctx context.Context, advertised string) {
	if e.mode() == state.ModeStopped {
		return
	}
	now := e.clock.Expiry()
	current := e.planVersion()
	e.mu.Lock()
	cur := e.curPlan
	e.mu.Unlock()
	need := e.forcePlan || (advertised != "" && advertised != current)
	if !need && cur != nil && advertised != "" {
		validity := cur.ExpiresAt.Sub(cur.IssuedAt)
		need = cur.ExpiresAt.Sub(now) < max(validity/4, 2*time.Minute)
	}
	if !need {
		return
	}
	retry := time.Minute
	if k := e.o.Test.PlanRetry; k > 0 {
		retry = k
	}
	// A version that was just tried is not asked for on every heartbeat.
	if !e.forcePlan && advertised == e.lastFetchTarget && e.o.Now().Sub(e.lastFetch) < retry {
		return
	}
	e.forcePlan = false
	e.lastFetch, e.lastFetchTarget = e.o.Now(), advertised

	sp, err := e.cl.FetchPlan(ctx)
	if err != nil {
		switch client.CodeOf(err) {
		case client.CodeRevoked:
			e.revoke("controller answered: revoked")
		case client.CodeUnknownNode:
			e.reenroll.Store(true)
		}
		e.setLastError("plan fetch: " + err.Error())
		e.log.Warn("plan fetch failed", "error", err.Error())
		return
	}
	st := e.Snapshot()
	p, err := plan.Verify(sp, st.ControllerKeys, st.NodeID, e.planAt(), st.PlanIssuedAt)
	gap := keyRefreshGap
	if k := e.o.Test.KeyRefreshGap; k > 0 {
		gap = k
	}
	if errors.Is(err, plan.ErrUnknownKey) && (e.keysTriggeredAt.IsZero() || e.o.Now().Sub(e.keysTriggeredAt) >= gap) {
		// The controller may have rotated its key. Rate limited, because
		// anyone who can serve a plan can name an unknown key.
		e.keysTriggeredAt = e.o.Now()
		if e.refreshKeys(ctx) {
			st = e.Snapshot()
			p, err = plan.Verify(sp, st.ControllerKeys, st.NodeID, e.planAt(), st.PlanIssuedAt)
		}
	}
	if err != nil {
		// The plan in effect stays. Nothing of the refused one is used.
		e.setLastError("plan refused: " + err.Error())
		e.log.Warn("plan refused", "advertised", advertised, "key_id", sp.KeyID, "reason", err.Error())
		return
	}
	if cur != nil && p.Version == cur.Version && p.IssuedAt.Equal(cur.IssuedAt) && p.ExpiresAt.Equal(cur.ExpiresAt) && current != "" {
		// A refresh shortly before expiry brought the plan already held.
		return
	}
	e.applyPlan(sp, p, true)
}

// uploader sends buffered results in batches.
func (e *Engine) uploader(ctx context.Context) {
	bo := e.backoff()
	bo.Max = min(bo.Max, maxUploadBackoff)
	timer := time.NewTimer(e.flushInterval())
	defer timer.Stop()
	refused := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.revokedCh:
			return
		case <-timer.C:
		case <-e.kick:
		}
		wait := e.flushInterval()
		for ctx.Err() == nil && e.nodeID() != "" && !e.reenroll.Load() {
			b := e.q.Next(batchResults, batchBytes)
			if b == nil {
				break
			}
			id, err := uuid.NewV7()
			if err != nil {
				break
			}
			batch := &client.RawBatch{
				BatchID: id.String(), NodeID: e.nodeID(), PlanVersion: e.planVersion(),
				SentAt: e.clock.Now().UTC().Truncate(time.Millisecond), Results: make([]json.RawMessage, len(b.Results)),
			}
			for i, r := range b.Results {
				batch.Results[i] = r
			}
			ack, err := e.cl.UploadResults(ctx, batch)
			if err != nil {
				switch code := client.CodeOf(err); code {
				case client.CodeRevoked:
					e.revoke("controller answered: revoked")
					return
				case client.CodeUnknownNode:
					e.reenroll.Store(true)
					e.wakeControl()
				case client.CodeTooLarge, client.CodeInvalid:
					if refused++; refused >= poisonAfter {
						e.log.Error("the controller keeps refusing a batch: dropped", "results", len(b.Results), "code", code)
						e.sinkDrops.Add(int64(len(b.Results)))
						e.q.Ack(b)
						refused = 0
						continue
					}
				}
				if ctx.Err() == nil {
					// Results that only live in memory would be lost
					// by a restart during the outage.
					if ferr := e.q.Flush(); ferr != nil {
						e.log.Warn("result queue not written to disk", "error", ferr.Error())
					}
					wait = max(bo.Next(), client.RetryAfterOf(err))
					e.log.Warn("result upload failed, results stay buffered", "error", err.Error(), "buffered", e.q.Len(),
						"retry_in", wait.Round(time.Millisecond).String())
				}
				break
			}
			refused = 0
			bo.Reset()
			e.q.Ack(b)
			if len(ack.Rejected) > 0 {
				e.log.Warn("the controller rejected results", "count", len(ack.Rejected), "first_reason", ack.Rejected[0].Reason)
			}
			e.log.Debug("results uploaded", "sent", len(b.Results), "accepted", ack.Accepted, "duplicates", ack.Duplicates, "rejected", len(ack.Rejected))
			if ack.BackoffMs > 0 {
				// Backpressure: the controller asks for a pause.
				wait = max(wait, min(time.Duration(ack.BackoffMs)*time.Millisecond, maxUploadBackoff))
				break
			}
		}
		timer.Reset(wait)
	}
}

func (e *Engine) flushInterval() time.Duration {
	if k := e.o.Test.FlushInterval; k > 0 {
		return k
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.flushEvery
}

func (e *Engine) wakeControl() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// saver writes counters to disk now and then, so that a crash loses little.
func (e *Engine) saver(ctx context.Context) {
	every := time.Minute
	if k := e.o.Test.SaveInterval; k > 0 {
		every = k
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		off, _ := e.clock.Offset()
		e.mu.Lock()
		dirty := e.dirty || (off-e.savedOffset).Abs() > 100*time.Millisecond
		e.mu.Unlock()
		budgetDirty := e.budget.TakeDirty()
		if e.tgate.TakeDirty() || budgetDirty || dirty {
			e.save()
		}
	}
}

// RotateKey replaces the node key: it creates a new key pair, asks the
// controller to swap the keys with a request signed by the old key and proven
// with the new one, and makes the new key the node key once the controller
// confirmed it. The old private key is then deleted. It is the body of the
// "rotate-key" command and of the automatic rotation
// (NETPULSE_KEY_ROTATE_AFTER).
//
// The new key is written to the state directory before the controller is
// asked. When the answer is lost, the controller may hold the new key while
// the agent still signs with the old one: the agent then finds out with a
// request signed with the new key, now or when the controller refuses the old
// key (key_replaced).
func (e *Engine) RotateKey(ctx context.Context) (oldFingerprint, newFingerprint string, err error) {
	if err := e.cfg.RequireController(); err != nil {
		return "", "", err
	}
	st := e.Snapshot()
	if st.Revoked {
		return "", "", errors.New("this identity was revoked by the controller")
	}
	if st.NodeID == "" {
		return "", "", errors.New("the node is not enrolled yet: enroll first, the key it enrolls with is then rotated")
	}
	return e.rotateKey(ctx)
}

func (e *Engine) rotateKey(ctx context.Context) (string, string, error) {
	cur := e.Identity()
	next, err := e.store.PendingOrNewIdentity()
	if err != nil {
		return "", "", fmt.Errorf("key rotation: %w", err)
	}
	_, err = e.cl.RotateKey(ctx, next)
	if err == nil {
		e.adoptPendingKey(next)
		return cur.Fingerprint(), next.Fingerprint(), nil
	}
	switch client.CodeOf(err) {
	case client.CodeKeyReused, client.CodeInvalid:
		// The controller will never take this key. The next attempt
		// starts with a fresh one.
		if derr := e.store.DiscardPendingIdentity(); derr != nil {
			e.log.Warn("pending node key not removed", "error", derr.Error())
		}
	case client.CodeRevoked:
		e.revoke("controller answered: revoked")
	case client.CodeRateLimited:
	default:
		// No answer, an unsigned one, or the old key was refused: an
		// earlier or this very attempt may have gone through.
		if e.tryPendingKey(ctx) {
			return cur.Fingerprint(), next.Fingerprint(), nil
		}
	}
	return "", "", fmt.Errorf("key rotation: %w", err)
}

// tryPendingKey asks the controller, with a request signed by the pending
// key, whether it holds that key, and adopts the key if it does.
func (e *Engine) tryPendingKey(ctx context.Context) bool {
	next, err := e.store.PendingIdentity()
	if err != nil {
		e.log.Warn("pending node key unreadable", "error", err.Error())
		return false
	}
	if next == nil || e.cl == nil {
		return false
	}
	if _, err := e.cl.WithIdentity(next).FetchControllerKeys(ctx); err != nil {
		return false
	}
	e.log.Info("the controller holds the key of an earlier rotation whose answer was lost")
	e.adoptPendingKey(next)
	return true
}

// adoptPendingKey makes next the key every request is signed with and the
// node key on disk.
func (e *Engine) adoptPendingKey(next *state.Identity) {
	old := e.Identity()
	e.ident.Store(next)
	e.cl.SetIdentity(next)
	if _, err := e.store.PromotePendingIdentity(); err != nil {
		// The pending file still holds the key. After a restart the old
		// key is refused and the pending one taken again.
		e.log.Error("the controller holds the new node key, but it could not be saved as the node key", "error", err.Error())
		e.setLastError("key rotation: " + err.Error())
	}
	e.mu.Lock()
	e.st.KeySince = e.clock.Now().UTC().Truncate(time.Second)
	e.mu.Unlock()
	e.save()
	e.log.Warn("node key rotated: the old key is deleted and no longer accepted",
		"old_fingerprint", old.Fingerprint(), "new_fingerprint", next.Fingerprint())
}

// maybeRotateKey rotates the node key when NETPULSE_KEY_ROTATE_AFTER is set
// and the key is that old. A failed attempt is repeated after a pause.
func (e *Engine) maybeRotateKey(ctx context.Context) {
	after := e.cfg.KeyRotateAfter
	if after <= 0 || e.isRevoked() {
		return
	}
	gap := keyRotateRetry
	if k := e.o.Test.KeyRotateRetry; k > 0 {
		gap = k
	}
	now := e.clock.Now()
	if !e.rotateTriedAt.IsZero() && e.o.Now().Sub(e.rotateTriedAt) < gap {
		return
	}
	e.mu.Lock()
	since := e.st.KeySince
	if since.IsZero() {
		since = e.st.EnrolledAt
	}
	e.mu.Unlock()
	if since.IsZero() || now.Sub(since) < after {
		return
	}
	e.rotateTriedAt = e.o.Now()
	oldFP, newFP, err := e.rotateKey(ctx)
	if err != nil {
		e.log.Warn("automatic key rotation failed", "error", err.Error(), "retry_in", gap.String())
		return
	}
	e.log.Info("node key rotated automatically", "key_age", now.Sub(since).Round(time.Second).String(),
		"old_fingerprint", oldFP, "new_fingerprint", newFP)
}
