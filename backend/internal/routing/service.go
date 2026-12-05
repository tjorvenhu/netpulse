package routing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

// SourceRPKI is the id of the external_sources row of the VRP source.
const SourceRPKI = "rpki"

// ErrRPKIDisabled is returned by RefreshRPKI when no VRP source is
// configured.
var ErrRPKIDisabled = errors.New("routing: no RPKI source configured")

// Deps are the dependencies of the observatory.
type Deps struct {
	// Postgres holds the watchlist, the anomalies and the source health. It
	// may be nil; the service then runs without watchlist and anomalies.
	Postgres *pgxpool.Pool
	// ClickHouse receives routing_events, routing_stats_1m (through
	// routing_stats_in) and routing_notable. It may be nil or failing; rows
	// are then buffered up to the configured bounds, counted and dropped.
	ClickHouse driver.Conn
	Log        *slog.Logger
	// Clock defaults to the system clock.
	Clock Clock
	// Options: start from DefaultOptions or OptionsFromEnv. The zero value
	// switches every external connection off.
	Options Options
	// Publisher is optional. Notable events are published on
	// SubjectRoutingEvents.
	Publisher EventPublisher
	// HTTPClient is used for the VRP download and RIPEstat. Optional.
	HTTPClient *http.Client
	// FetchPolicy guards the downloads of RouteViews archive files. The
	// zero value allows https to public addresses only; tests relax it.
	FetchPolicy safedial.Policy
	// RouteViewsCollectors is asked before every poll of the RouteViews
	// archive and replaces Options.RouteViewsCollectors (the operations
	// center can set the list). Optional: without it the list of the
	// options applies for the life of the process.
	RouteViewsCollectors CollectorSource
}

type controlFunc func(g *engine, now time.Time) []Notable

// batch is what the reader hands to the processor: the events of one UPDATE
// that belong to one tier, or one session change.
type batch struct {
	events []Event
	peer   *PeerState
}

type counters struct {
	eventsWatched   atomic.Uint64
	eventsGlobal    atomic.Uint64
	eventsUnmatched atomic.Uint64 // delivered with a matching UPDATE, but neither watched nor global
	eventsArchived  atomic.Uint64 // read from RouteViews files and handed to the processor
	skippedPrefixes atomic.Uint64
	peerStates      atomic.Uint64

	dropWatchedQueue   atomic.Uint64
	dropGlobalQueue    atomic.Uint64
	dropPeerStateQueue atomic.Uint64
	globalOverBudget   atomic.Uint64
}

// Service is the routing observatory: one RIS Live connection, the watch
// tier and the global tier, RPKI validation and the detectors.
type Service struct {
	opt   Options
	log   *slog.Logger
	clock Clock
	pg    *pgxpool.Pool
	ch    driver.Conn

	client *risClient  // nil if RIS Live is switched off
	stat   *ripestat   // nil if RIPEstat is switched off
	vrps   *vrpSource  // nil if RPKI is switched off
	rv     *routeViews // nil if no RouteViews collector is configured and none can be set at run time
	orgs   *orgCache

	watch     atomic.Pointer[watchSet]
	globalSet map[string]struct{}
	rpki      atomic.Pointer[rpkiData]

	watchCh   chan batch
	globalCh  chan batch
	archiveCh chan batch // RouteViews files; the sender waits instead of dropping
	ctl       chan controlFunc
	reconnCh  chan time.Duration
	pokeWatch chan struct{}

	agg    *aggregator
	writer *chWriter
	sink   *notableSink
	engine *engine // owned by the processor goroutine once Run started
	bucket tokenBucket

	c         counters
	overLimit atomic.Int64
	reseed    atomic.Bool

	keeperMu   sync.Mutex
	keeper     *watchKeeper
	keeperView atomic.Pointer[WatchlistStatus]

	rpkiMu   sync.Mutex // serialises refreshes
	rpkiInfo atomic.Pointer[rpkiProgress]

	statusMu   sync.Mutex
	engineView engineView
	samples    []rateSample

	running atomic.Bool

	// tap, if set, sees every event after classification and validation.
	// Tests use it; it runs on the processor goroutine.
	tap func(e *Event)
}

type rpkiProgress struct {
	lastAttempt time.Time
	lastSuccess time.Time
	lastError   string
	stats       VRPStats
	refreshes   uint64
	failures    uint64
	notModified uint64
}

type engineView struct {
	warmupUntil      time.Time
	prefixes, routes int
	evicted          uint64
	rejectedPrefixes uint64
	rejectedRoutes   uint64
	counters         engineCounters
}

type rateSample struct {
	at       time.Time
	messages uint64
	events   uint64
}

// New builds the service. It opens no connection; Run does.
func New(deps Deps) (*Service, error) {
	opt := deps.Options
	if err := opt.Validate(); err != nil {
		return nil, err
	}
	opt.normalize()
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	clock := deps.Clock
	if clock == nil {
		clock = systemClock{}
	}
	httpClient := deps.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	userAgent := opt.RISClient
	if opt.SiteURL != "" {
		userAgent += " (+" + opt.SiteURL + ")"
	}

	s := &Service{
		opt: opt, log: log, clock: clock, pg: deps.Postgres, ch: deps.ClickHouse,
		orgs:      &orgCache{},
		globalSet: map[string]struct{}{},
		watchCh:   make(chan batch, opt.QueueWatched),
		globalCh:  make(chan batch, opt.QueueGlobal),
		archiveCh: make(chan batch, 64),
		ctl:       make(chan controlFunc, 256),
		reconnCh:  make(chan time.Duration, 8),
		pokeWatch: make(chan struct{}, 1),
		keeper:    &watchKeeper{covering: map[netip.Addr]coveringPrefix{}, seeded: map[netip.Prefix]bool{}},
		bucket:    tokenBucket{rate: float64(opt.RISRawRowsPerSec), burst: float64(opt.RISRawRowsPerSec)},
	}
	s.watch.Store(newWatchSet(nil))
	s.rpkiInfo.Store(&rpkiProgress{})
	s.keeperView.Store(&WatchlistStatus{})

	if !isOff(opt.RISURL) {
		for _, c := range opt.RISCollectors {
			s.globalSet[c] = struct{}{}
		}
		s.client = newRISClient(risConfig{
			url: opt.RISURL, client: opt.RISClient, maxMessageBytes: opt.RISMaxMessageBytes,
			silenceTimeout: opt.RISSilenceTimeout, pingInterval: opt.RISPingInterval, dialTimeout: opt.RISDialTimeout,
			backoffMin: opt.RISBackoffMin, backoffMax: opt.RISBackoffMax, backoffReset: opt.RISBackoffReset,
		}, log, risCallbacks{onMessage: s.onMessage, onConnect: s.onConnect})
	}
	if !isOff(opt.RouteViewsURL) && (len(opt.RouteViewsCollectors) > 0 || deps.RouteViewsCollectors != nil) {
		var positions routeViewsPositions
		if deps.Postgres != nil {
			positions = pgRouteViewsPositions{pool: deps.Postgres}
		}
		s.rv = newRouteViews(opt, deps.FetchPolicy, positions, userAgent, log, clock)
		s.rv.source = deps.RouteViewsCollectors
	}
	if !isOff(opt.RIPEstatURL) {
		s.stat = newRIPEstat(opt.RIPEstatURL, opt.RISClient, userAgent, httpClient)
	}
	if !isOff(opt.RPKIURL) {
		s.vrps = &vrpSource{
			url: opt.RPKIURL, client: httpClient, userAgent: userAgent,
			maxBytes: opt.RPKIMaxBytes, minVRPs: opt.RPKIMinVRPs, maxShrink: opt.RPKIMaxShrink,
		}
	}

	s.agg = newAggregator(opt.AggMaxTuples)
	s.writer = newCHWriter(deps.ClickHouse, log, clock, s.agg, opt)
	s.sink = newNotableSink(deps.Postgres, deps.ClickHouse, deps.Publisher, log, clock)
	s.sink.annotate = s.annotate
	s.engine = newEngine(opt.Detect, newStateTable(opt.StateMaxPrefixes, opt.StateMaxRoutes), s.orgs, s.validate)
	return s, nil
}

func (s *Service) validate(now time.Time, prefix netip.Prefix, origin uint32) Validation {
	return s.rpki.Load().validate(now, s.opt.RPKIMaxAge, prefix, origin)
}

// annotate adds the watchlist entry to the details of a finding and returns
// the name of its origin AS.
func (s *Service) annotate(n *Notable) string {
	if n.Prefix.IsValid() {
		if e, ok := s.watch.Load().Lookup(n.Prefix); ok {
			if n.Details == nil {
				n.Details = map[string]any{}
			}
			n.Details["watch"] = map[string]any{
				"prefix": e.Prefix.String(), "label": e.Label, "origin": e.Origin,
				"entity_type": e.EntityType, "entity_id": e.EntityID,
			}
		}
	}
	if n.OriginASN != 0 {
		return s.orgs.Name(n.OriginASN)
	}
	return ""
}

// run runs the observatory until ctx is cancelled. It returns nil after an
// orderly shutdown: the WebSocket is closed with a normal close frame and
// buffered rows and findings are written with a short deadline. Errors of
// RIS Live, the VRP source, RIPEstat, PostgreSQL and ClickHouse never end
// Run; they are logged, counted, shown in Status and retried.
func (s *Service) run(ctx context.Context) error {
	if !s.running.CompareAndSwap(false, true) {
		return errors.New("routing: Run was already called")
	}
	s.log.Info("routing: observatory starting",
		"ris_live", s.client != nil, "client", s.opt.RISClient, "global_collectors", s.opt.RISCollectors,
		"rpki", s.vrps != nil, "ripestat", s.stat != nil, "routeviews_collectors", s.opt.RouteViewsCollectors)

	// Writer and sink outlive the rest by a moment, to store what is queued.
	ioCtx, ioCancel := context.WithCancel(context.Background())
	defer ioCancel()
	var sinks, work sync.WaitGroup
	sinks.Add(2)
	go func() { defer sinks.Done(); s.writer.run(ioCtx) }()
	go func() { defer sinks.Done(); s.sink.run(ioCtx) }()

	start := func(fn func(context.Context)) {
		work.Add(1)
		go func() { defer work.Done(); fn(ctx) }()
	}
	start(s.process)
	if s.client != nil {
		start(func(ctx context.Context) { _ = s.client.Run(ctx) })
	}
	start(s.watchlistLoop)
	if s.rv != nil {
		start(func(ctx context.Context) { s.rv.run(ctx, s.ingestArchived) })
	}
	if s.vrps != nil {
		start(s.rpkiLoop)
	}
	if s.pg != nil {
		start(s.healthLoop)
	}
	work.Wait()
	ioCancel()
	sinks.Wait()
	s.log.Info("routing: observatory stopped")
	return nil
}

// ---------------------------------------------------------------------------
// Reader side: classification and bounded queues
// ---------------------------------------------------------------------------

// onMessage runs on the reader goroutine. It must not block: when a queue
// is full the events are counted (also in the per-minute aggregate) and
// dropped. The global queue is small and fills first; the watch queue is
// large and only fills if the processor is stuck.
func (s *Service) onMessage(msg *Message) {
	if msg.Type != risTypeMessage {
		return
	}
	if msg.PeerState != nil {
		select {
		case s.watchCh <- batch{peer: msg.PeerState}:
			s.c.peerStates.Add(1)
		default:
			s.c.dropPeerStateQueue.Add(1)
		}
		return
	}
	if msg.SkippedPrefixes > 0 {
		s.c.skippedPrefixes.Add(uint64(msg.SkippedPrefixes))
	}
	if len(msg.Events) == 0 {
		return
	}
	ws := s.watch.Load()
	var nWatched, nGlobal int
	for i := range msg.Events {
		e := &msg.Events[i]
		if entry, ok := ws.Lookup(e.Prefix); ok {
			e.Watched, e.Watch = true, entry.Prefix
			nWatched++
		}
		if _, ok := s.globalSet[e.Collector]; ok {
			e.Global = true
			if !e.Watched {
				nGlobal++
			}
		}
	}
	if un := len(msg.Events) - nWatched - nGlobal; un > 0 {
		// RIS Live delivers the whole UPDATE when one of its prefixes
		// matches a subscription. The other prefixes are not ours.
		s.c.eventsUnmatched.Add(uint64(un))
	}
	var watched, global []Event
	switch {
	case nWatched == len(msg.Events):
		watched = msg.Events
	case nGlobal == len(msg.Events):
		global = msg.Events
	default:
		watched = make([]Event, 0, nWatched)
		global = make([]Event, 0, nGlobal)
		for i := range msg.Events {
			switch e := &msg.Events[i]; {
			case e.Watched:
				watched = append(watched, *e)
			case e.Global:
				global = append(global, *e)
			}
		}
	}
	if len(watched) > 0 {
		s.c.eventsWatched.Add(uint64(len(watched)))
		select {
		case s.watchCh <- batch{events: watched}:
		default:
			s.c.dropWatchedQueue.Add(uint64(len(watched)))
			for i := range watched {
				s.agg.add(&watched[i])
			}
		}
	}
	if len(global) > 0 {
		s.c.eventsGlobal.Add(uint64(len(global)))
		select {
		case s.globalCh <- batch{events: global}:
		default:
			s.c.dropGlobalQueue.Add(uint64(len(global)))
			for i := range global {
				s.agg.add(&global[i])
			}
		}
	}
}

// ingestArchived classifies the events of one record of a RouteViews file
// and hands them to the processor. Unlike onMessage it waits while the
// processor is busy: a file is not a live stream that would close the
// connection on a slow reader.
func (s *Service) ingestArchived(ctx context.Context, rec *MRTRecord) error {
	var b batch
	if rec.PeerState != nil {
		s.rv.peerStates.Add(1)
		b.peer = rec.PeerState
	} else {
		ws := s.watch.Load()
		events := rec.Events[:0]
		for _, e := range rec.Events {
			if entry, ok := ws.Lookup(e.Prefix); ok {
				e.Watched, e.Watch = true, entry.Prefix
			} else if s.rv.scope != RouteViewsScopeAll {
				s.rv.discarded.Add(1)
				continue
			}
			events = append(events, e)
		}
		if len(events) == 0 {
			return nil
		}
		s.rv.events.Add(uint64(len(events)))
		s.c.eventsArchived.Add(uint64(len(events)))
		b.events = events
	}
	select {
	case s.archiveCh <- b:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) onConnect(gap time.Duration) {
	select {
	case s.reconnCh <- gap:
	default:
	}
}

// control runs fn on the processor goroutine, which owns the detectors.
func (s *Service) control(ctx context.Context, fn controlFunc) {
	select {
	case s.ctl <- fn:
	case <-ctx.Done():
	}
}

// ---------------------------------------------------------------------------
// Processor: state, detectors, tier budget
// ---------------------------------------------------------------------------

// tokenBucket limits the raw rows of the global tier.
type tokenBucket struct {
	rate, burst, tokens float64
	last                time.Time
}

func (b *tokenBucket) allow(now time.Time) bool {
	if b.rate <= 0 {
		return false
	}
	if b.last.IsZero() {
		b.tokens = b.burst
	} else if d := now.Sub(b.last).Seconds(); d > 0 {
		b.tokens = min(b.burst, b.tokens+d*b.rate)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// watchedBurst is how many batches of the watch tier are handled in a row
// before the other inputs get a turn.
const watchedBurst = 256

func (s *Service) process(ctx context.Context) {
	g := s.engine
	g.extendWarmup(s.clock.Now().Add(s.opt.Warmup))
	s.publishEngine(s.clock.Now())
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	burst := 0
	for {
		// Watched events first: they are the ones that must not be lost.
		if burst < watchedBurst {
			select {
			case b := <-s.watchCh:
				s.handle(b)
				burst++
				continue
			default:
			}
		}
		burst = 0
		select {
		case <-ctx.Done():
			// Finish what the reader already queued for the watch tier.
			for {
				select {
				case b := <-s.watchCh:
					s.handle(b)
					continue
				default:
				}
				return
			}
		case b := <-s.watchCh:
			s.handle(b)
		case b := <-s.globalCh:
			s.handle(b)
		case b := <-s.archiveCh:
			s.handle(b)
		case fn := <-s.ctl:
			s.emit(fn(g, s.clock.Now()))
		case gap := <-s.reconnCh:
			s.reconnected(gap)
		case <-tick.C:
			now := s.clock.Now()
			s.emit(g.Tick(now))
			s.publishEngine(now)
		}
	}
}

func (s *Service) reconnected(gap time.Duration) {
	g, now := s.engine, s.clock.Now()
	switch {
	case gap == 0:
		// First connection of this process: the warm-up counts from here.
		g.extendWarmup(now.Add(s.opt.Warmup))
	case gap >= reseedAfterGap:
		s.log.Warn("routing: stream was interrupted for a long time, the state of watched prefixes is rebuilt", "gap", gap.Round(time.Second).String())
		g.table.reset()
		g.Reconnected(now, gap, now.Add(s.opt.Warmup))
		s.reseed.Store(true)
		select {
		case s.pokeWatch <- struct{}{}:
		default:
		}
	default:
		g.Reconnected(now, gap, now.Add(s.opt.ReconnectWarmup))
	}
	s.publishEngine(now)
}

func (s *Service) handle(b batch) {
	g, now := s.engine, s.clock.Now()
	if b.peer != nil {
		g.PeerState(now, b.peer)
		return
	}
	for i := range b.events {
		e := &b.events[i]
		if e.Type == Announcement {
			e.RPKI = s.validate(now, e.Prefix, e.OriginASN).Status
		}
		if s.tap != nil {
			s.tap(e)
		}
		s.emit(g.Observe(now, e))
		switch {
		case e.Watched:
			s.writer.addWatched(e)
		case e.archived():
			// RouteViews events outside the watchlist are counted, never
			// stored raw: the budget of raw rows belongs to the stream.
			s.agg.add(e)
		case s.bucket.allow(now):
			s.writer.addGlobal(e)
		default:
			// Over the budget of raw rows: the event is counted, not stored.
			s.c.globalOverBudget.Add(1)
			s.agg.add(e)
		}
	}
}

func (s *Service) emit(notables []Notable) {
	for _, n := range notables {
		s.sink.submit(n)
	}
}

func (s *Service) publishEngine(now time.Time) {
	g := s.engine
	v := engineView{
		warmupUntil: g.warmupUntil, prefixes: len(g.table.prefixes), routes: g.table.routes,
		evicted: g.table.evictedPrefixes, rejectedPrefixes: g.table.rejectedPrefixes, rejectedRoutes: g.table.rejectedRoutes,
		counters: g.counters,
	}
	sample := rateSample{at: now, events: s.c.eventsWatched.Load() + s.c.eventsGlobal.Load()}
	if s.client != nil {
		sample.messages = s.client.messages.Load()
	}
	s.statusMu.Lock()
	s.engineView = v
	s.samples = append(s.samples, sample)
	if len(s.samples) > 61 {
		s.samples = append(s.samples[:0], s.samples[len(s.samples)-61:]...)
	}
	s.statusMu.Unlock()
}

// ---------------------------------------------------------------------------
// Background loops
// ---------------------------------------------------------------------------

func (s *Service) watchlistLoop(ctx context.Context) {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.pokeWatch:
		}
		if err := s.RefreshWatchlist(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("routing: watchlist refresh incomplete", "error", err)
		}
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(s.opt.WatchlistRefresh)
	}
}

func (s *Service) publishKeeper() {
	k := s.keeper
	s.keeperView.Store(&WatchlistStatus{
		LastRefreshAt: k.lastRefresh, LastError: k.lastError, AutoComplete: k.lastComplete,
		AutoEntries: k.autoEntries, PrefixLookups: k.lookups, Seeded: len(k.seeded),
		SeedRequests: k.seeds, SeedErrors: k.seedErrors,
	})
}

func (s *Service) rpkiLoop(ctx context.Context) {
	failures := 0
	delay := time.Duration(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		err := s.RefreshRPKI(ctx, s.opt.RPKIForce)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			// Retry sooner than the regular interval, but politely.
			delay = min(s.opt.RPKIRefresh, backoffDelay(time.Minute, 30*time.Minute, failures))
			continue
		}
		failures = 0
		delay = s.opt.RPKIRefresh
	}
}

// RefreshRPKI downloads the VRP set now. With force a set that shrank by
// more than the configured share is accepted and the conditional request is
// skipped. Run calls it periodically.
//
// A failed refresh keeps the set in use until it is older than
// NETPULSE_RPKI_MAX_AGE; after that every validation answers "unknown".
func (s *Service) RefreshRPKI(ctx context.Context, force bool) error {
	if s.vrps == nil {
		return ErrRPKIDisabled
	}
	s.rpkiMu.Lock()
	defer s.rpkiMu.Unlock()
	cur := s.rpki.Load()
	previous := 0
	if cur != nil {
		previous = cur.table.Len()
	}
	fctx, cancel := context.WithTimeout(ctx, s.opt.RPKITimeout)
	defer cancel()
	now := s.clock.Now()
	if cur != nil && now.Sub(cur.dataTime) > 3*s.opt.RPKIRefresh {
		// "Not modified" has been the answer for several refreshes while
		// the set aged. A validator publishes a new set every few minutes,
		// so the cache validators are not to be trusted: ask for the body.
		s.vrps.etag, s.vrps.lastModified = "", ""
	}
	load, err := s.vrps.Fetch(fctx, now, previous, force)
	info := *s.rpkiInfo.Load()
	info.lastAttempt = now
	info.refreshes++
	if err != nil {
		info.failures++
		info.lastError = err.Error()
		s.rpkiInfo.Store(&info)
		if ctx.Err() == nil {
			s.log.Warn("routing: VRP refresh failed", "error", err, "vrps_in_use", previous)
		}
		return err
	}
	info.lastSuccess = now
	info.lastError = ""
	if load.NotModified {
		info.notModified++
		s.rpkiInfo.Store(&info)
		return nil
	}
	info.stats = load.Stats
	s.rpki.Store(&rpkiData{table: load.Table, dataTime: load.DataTime, loadedAt: now})
	s.rpkiInfo.Store(&info)
	v4, v6 := load.Table.Counts()
	s.log.Info("routing: VRP set loaded", "vrps", load.Table.Len(), "ipv4", v4, "ipv6", v6,
		"format", load.Stats.Format, "generated", load.DataTime.Format(time.RFC3339), "skipped", load.Stats.Skipped)
	return nil
}

// ---------------------------------------------------------------------------
// AS names
// ---------------------------------------------------------------------------

type orgEntry struct{ org, name string }

// orgCache answers "which organisation runs this AS" from a copy of
// autonomous_systems. It is read by the processor and replaced as a whole.
type orgCache struct {
	m atomic.Pointer[map[uint32]orgEntry]
}

// OrgName implements OrgResolver.
func (c *orgCache) OrgName(asn uint32) string {
	if m := c.m.Load(); m != nil {
		return (*m)[asn].org
	}
	return ""
}

// Name returns the AS name, or the organisation if there is no name.
func (c *orgCache) Name(asn uint32) string {
	if m := c.m.Load(); m != nil {
		e := (*m)[asn]
		if e.name != "" {
			return e.name
		}
		return e.org
	}
	return ""
}

func (c *orgCache) load(ctx context.Context, pg *pgxpool.Pool) error {
	rows, err := pg.Query(ctx, `SELECT asn, org_name, name FROM autonomous_systems WHERE org_name <> '' OR name <> ''`)
	if err != nil {
		return fmt.Errorf("routing: read autonomous systems: %w", err)
	}
	defer rows.Close()
	m := map[uint32]orgEntry{}
	for rows.Next() {
		var asn int64
		var e orgEntry
		if err := rows.Scan(&asn, &e.org, &e.name); err != nil {
			return fmt.Errorf("routing: read autonomous systems: %w", err)
		}
		if asn > 0 && asn <= 0xffffffff {
			m[uint32(asn)] = e
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("routing: read autonomous systems: %w", err)
	}
	c.m.Store(&m)
	return nil
}

// redactURL removes credentials and the query from a URL before it is shown
// or stored.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}
