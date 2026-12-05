package routing

import (
	"context"
	"time"
)

// Status is a snapshot of the observatory for the admin API and for health
// checks. All counters count since the start of the process.
type Status struct {
	At time.Time

	// Connection is disabled, idle (nothing to subscribe to), connecting,
	// connected, reconnecting or stopped.
	Connection     string
	ConnectedSince time.Time
	LastMessageAt  time.Time
	LastError      string
	LastErrorAt    time.Time
	NextAttemptAt  time.Time // while reconnecting
	Connects       uint64
	Disconnects    uint64
	SilentResets   uint64 // connections given up because nothing arrived

	Messages    uint64
	Bytes       uint64
	ParseErrors uint64
	RISErrors   uint64 // ris_error messages from the server
	// MessagesPerSec and EventsPerSec are averages over the last minute (less
	// right after the start). An event is one prefix of one UPDATE.
	MessagesPerSec float64
	EventsPerSec   float64

	Subscriptions             []Subscription
	SubscriptionsSent         int
	SubscriptionsAcknowledged int // ris_subscribe_ok messages received
	// WatchPrefixesNotSubscribed is above zero if the watchlist has more
	// prefixes than NETPULSE_RIS_MAX_WATCH_SUBSCRIPTIONS.
	WatchPrefixesNotSubscribed int

	WatchedPrefixes  int
	GlobalCollectors []string

	Events    EventCounts
	Drops     DropCounts
	Writer    WriterStatus
	Findings  FindingStatus
	RPKI      RPKIInfo
	State     StateStatus
	Watchlist WatchlistStatus
	// RouteViews describes the reader of RouteViews archive files.
	RouteViews RouteViewsStatus
}

// EventCounts counts events by tier. An event of a watched prefix counts as
// watched even if its collector belongs to the global tier.
type EventCounts struct {
	Watched uint64
	Global  uint64
	// Unmatched events arrived inside an UPDATE that matched a prefix
	// subscription but concern other prefixes. They are discarded.
	Unmatched       uint64
	SkippedPrefixes uint64 // prefixes that could not be parsed
	PeerStates      uint64
	// Archived events were read from RouteViews files. They are counted
	// here and not in Watched or Global.
	Archived uint64
}

// DropCounts counts what was lost to backpressure, by place. Dropped events
// are still counted in routing_stats_1m unless noted otherwise.
type DropCounts struct {
	// GlobalOverBudget: raw rows of the global tier not stored because of
	// NETPULSE_RIS_RAW_ROWS_PER_SEC. This is the normal case, not an error.
	GlobalOverBudget uint64
	// GlobalQueue and WatchedQueue: events dropped by the reader because
	// the processor did not keep up. The detectors did not see them.
	GlobalQueue  uint64
	WatchedQueue uint64
	// GlobalWriter and WatchedWriter: raw rows dropped because ClickHouse
	// did not keep up. The detectors saw them.
	GlobalWriter  uint64
	WatchedWriter uint64
	// PeerStateQueue: session messages dropped by the reader.
	PeerStateQueue uint64
	// AggregateFolded: events counted under another prefix of the same
	// minute and collector because the aggregation table was full. Totals
	// stay exact, distinct counts become a lower bound.
	AggregateFolded uint64
	// AggregateLost: events whose counts could not be written for an hour.
	// These are missing from routing_stats_1m.
	AggregateLost uint64
	// Findings: findings that could not be queued or stored.
	Findings uint64
}

// WriterStatus describes the ClickHouse writer.
type WriterStatus struct {
	RowsWatched       uint64 // rows written to routing_events with watched=1
	RowsGlobal        uint64
	Batches           uint64
	AggregateRows     uint64 // rows written to routing_stats_in
	AggregateEvents   uint64 // events those rows stand for
	Errors            uint64
	LastError         string
	LastErrorAt       time.Time
	LastSuccessAt     time.Time
	BufferedWatched   int
	BufferedGlobal    int
	BufferedAggregate int // tuples waiting for the next flush
}

// FindingStatus describes the detectors' output.
type FindingStatus struct {
	Received           uint64 // detections and resolutions from the detectors
	AnomaliesOpened    uint64
	AnomaliesRepeated  uint64 // detections for an anomaly that was already open
	AnomaliesClosed    uint64
	NotableRows        uint64
	Published          uint64
	PostgresErrors     uint64
	ClickHouseErrors   uint64
	PublishErrors      uint64
	Queued             int // waiting for a database
	LastError          string
	OriginIsASSet      uint64 // announcements whose origin is an AS_SET
	CandidatesDropped  uint64
	PeerResets         uint64 // session resets applied to the state
	PeerResetsFiltered uint64 // withdrawal bursts of a single peer that were not reported
}

// RPKIInfo describes the VRP set in use.
type RPKIInfo struct {
	// State is disabled, loading (no set yet, no failure yet), ok, stale
	// (older than NETPULSE_RPKI_MAX_AGE: validation answers unknown) or
	// failing (no set and the last attempt failed).
	State         string
	Source        string
	VRPs          int
	IPv4, IPv6    int
	Format        string
	DataTime      time.Time     // when the validator produced the set
	DataAge       time.Duration // At - DataTime, zero without a set
	LoadedAt      time.Time
	LastAttemptAt time.Time
	LastSuccessAt time.Time
	LastError     string
	Refreshes     uint64
	Failures      uint64
	NotModified   uint64
}

// StateStatus describes the in-memory state of the watched prefixes.
type StateStatus struct {
	// Warmup is true while the state is known to be incomplete: after the
	// start and after a reconnect. Loss of visibility and instability are
	// not evaluated until WarmupUntil.
	Warmup           bool
	WarmupUntil      time.Time
	Prefixes         int
	Routes           int
	MaxPrefixes      int
	MaxRoutes        int
	EvictedPrefixes  uint64
	RejectedPrefixes uint64
	RejectedRoutes   uint64
	SeededRoutes     uint64
}

// WatchlistStatus describes the watchlist maintenance.
type WatchlistStatus struct {
	LastRefreshAt time.Time
	LastError     string
	// AutoComplete is false if the last pass could not determine every
	// automatic entry (a lookup failed or was postponed). Stale automatic
	// rows are only removed by complete passes.
	AutoComplete  bool
	AutoEntries   int
	PrefixLookups uint64 // RIPEstat network-info requests
	Seeded        int    // watched prefixes with a RIB snapshot
	SeedRequests  uint64 // RIPEstat looking-glass requests that succeeded
	SeedErrors    uint64
}

// Status returns a snapshot. It is safe to call from any goroutine, before,
// during and after Run.
func (s *Service) Status() Status {
	now := s.clock.Now()
	st := Status{At: now, Connection: string(risDisabled), GlobalCollectors: append([]string(nil), s.opt.RISCollectors...)}
	if s.client != nil {
		c := s.client.status()
		st.Connection = string(c.State)
		st.ConnectedSince, st.LastMessageAt = c.ConnectedSince, c.LastMessageAt
		st.LastError, st.LastErrorAt, st.NextAttemptAt = c.LastError, c.LastErrorAt, c.NextAttemptAt
		st.Connects, st.Disconnects, st.SilentResets = c.Connects, c.Disconnects, c.SilentResets
		st.Messages, st.Bytes, st.ParseErrors, st.RISErrors = c.Messages, c.Bytes, c.ParseErrors, c.RISErrors
		st.Subscriptions, st.SubscriptionsSent, st.SubscriptionsAcknowledged = c.Subscriptions, c.Sent, c.Acknowledged
	} else {
		st.GlobalCollectors = nil
	}
	st.WatchPrefixesNotSubscribed = int(s.overLimit.Load())
	st.WatchedPrefixes = s.watch.Load().Len()

	st.Events = EventCounts{
		Watched: s.c.eventsWatched.Load(), Global: s.c.eventsGlobal.Load(), Unmatched: s.c.eventsUnmatched.Load(),
		SkippedPrefixes: s.c.skippedPrefixes.Load(), PeerStates: s.c.peerStates.Load(), Archived: s.c.eventsArchived.Load(),
	}
	st.Drops = DropCounts{
		GlobalOverBudget: s.c.globalOverBudget.Load(),
		GlobalQueue:      s.c.dropGlobalQueue.Load(), WatchedQueue: s.c.dropWatchedQueue.Load(),
		GlobalWriter: s.writer.droppedGlobal.Load(), WatchedWriter: s.writer.droppedWatched.Load(),
		PeerStateQueue:  s.c.dropPeerStateQueue.Load(),
		AggregateFolded: s.agg.folded.Load(), AggregateLost: s.agg.lost.Load(),
		Findings: s.sink.dropped.Load(),
	}
	bw, bg := s.writer.buffered()
	st.Writer = WriterStatus{
		RowsWatched: s.writer.rowsWatched.Load(), RowsGlobal: s.writer.rowsGlobal.Load(), Batches: s.writer.batches.Load(),
		AggregateRows: s.writer.aggRows.Load(), AggregateEvents: s.writer.aggEvents.Load(),
		Errors: s.writer.writeErrors.Load(), LastError: s.writer.lastError.Load().(string),
		LastErrorAt: unixNano(s.writer.lastErrorAt.Load()), LastSuccessAt: unixNano(s.writer.lastSuccess.Load()),
		BufferedWatched: bw, BufferedGlobal: bg, BufferedAggregate: s.agg.len(),
	}

	s.statusMu.Lock()
	ev := s.engineView
	if n := len(s.samples); n >= 2 {
		first, last := s.samples[0], s.samples[n-1]
		if d := last.at.Sub(first.at).Seconds(); d > 0 {
			st.MessagesPerSec = float64(last.messages-first.messages) / d
			st.EventsPerSec = float64(last.events-first.events) / d
		}
	}
	s.statusMu.Unlock()

	st.Findings = FindingStatus{
		Received: s.sink.received.Load(), AnomaliesOpened: s.sink.anomaliesNew.Load(),
		AnomaliesRepeated: s.sink.anomaliesSeen.Load(), AnomaliesClosed: s.sink.anomaliesShut.Load(),
		NotableRows: s.sink.rowsWritten.Load(), Published: s.sink.published.Load(),
		PostgresErrors: s.sink.pgErrors.Load(), ClickHouseErrors: s.sink.chErrors.Load(), PublishErrors: s.sink.publishErrors.Load(),
		Queued: int(s.sink.queued.Load()), LastError: s.sink.lastError.Load().(string),
		OriginIsASSet: ev.counters.OriginUnknown, CandidatesDropped: ev.counters.CandidatesDropped,
		PeerResets: ev.counters.PeerResets, PeerResetsFiltered: ev.counters.PeerResetsRecognised,
	}
	st.State = StateStatus{
		Warmup: ev.warmupUntil.IsZero() || now.Before(ev.warmupUntil), WarmupUntil: ev.warmupUntil,
		Prefixes: ev.prefixes, Routes: ev.routes, MaxPrefixes: s.opt.StateMaxPrefixes, MaxRoutes: s.opt.StateMaxRoutes,
		EvictedPrefixes: ev.evicted, RejectedPrefixes: ev.rejectedPrefixes, RejectedRoutes: ev.rejectedRoutes,
		SeededRoutes: ev.counters.SeededRoutes,
	}
	if !s.running.Load() {
		// Before Run the state is empty and counts as warming up.
		st.State.Warmup = true
	}
	st.Watchlist = *s.keeperView.Load()
	st.RPKI = s.rpkiStatus(now)
	st.RouteViews = RouteViewsStatus{State: "disabled"}
	if s.rv != nil {
		st.RouteViews = s.rv.status(now)
	}
	return st
}

func (s *Service) rpkiStatus(now time.Time) RPKIInfo {
	if s.vrps == nil {
		return RPKIInfo{State: "disabled"}
	}
	p := s.rpkiInfo.Load()
	info := RPKIInfo{
		Source: redactURL(s.opt.RPKIURL), LastAttemptAt: p.lastAttempt, LastSuccessAt: p.lastSuccess, LastError: p.lastError,
		Refreshes: p.refreshes, Failures: p.failures, NotModified: p.notModified, Format: p.stats.Format,
	}
	d := s.rpki.Load()
	switch {
	case d == nil && p.lastError != "":
		info.State = "failing"
	case d == nil:
		info.State = "loading"
	default:
		info.VRPs = d.table.Len()
		info.IPv4, info.IPv6 = d.table.Counts()
		info.DataTime, info.LoadedAt = d.dataTime, d.loadedAt
		info.DataAge = now.Sub(d.dataTime)
		info.State = "ok"
		if info.DataAge > s.opt.RPKIMaxAge {
			info.State = "stale"
		}
	}
	return info
}

// ---------------------------------------------------------------------------
// external_sources
// ---------------------------------------------------------------------------

// The observatory reports the health of its two sources in external_sources.
// It creates the rows if they are missing and afterwards only touches health,
// last_sync_at, last_success_at, last_error and updated_at: name, licence
// and the enabled flag belong to whoever manages the sources. Whether the
// feeds run is decided by the configuration (NETPULSE_RIS_URL,
// NETPULSE_RPKI_URL), not by the enabled flag.

type sourceHealth struct {
	id, name, kind, url   string
	license, licenseURL   string
	attribution           string
	commercialUse         string
	enabled               bool
	intervalSec           int
	health                string
	lastSync, lastSuccess time.Time
	lastError             string
}

func (s *Service) risHealth(st *Status) sourceHealth {
	h := sourceHealth{
		id: SourceRISLive, name: "RIPE NCC RIS Live", kind: "stream", url: redactURL(s.opt.RISURL),
		license:       "RIPE NCC Terms of Service; RIS Commercial Use Terms and Conditions",
		licenseURL:    "https://www.ripe.net/about-us/legal/terms-of-service",
		attribution:   "Routing data: RIPE NCC Routing Information Service (RIS), https://www.ripe.net/ris",
		commercialUse: "restricted", enabled: s.client != nil, intervalSec: 0,
		lastSync: st.At, lastSuccess: st.LastMessageAt,
	}
	switch st.Connection {
	case string(risDisabled):
		h.health, h.url = "disabled", ""
	case string(risIdle):
		// Nothing to subscribe to. No data is not success.
		h.health = "unknown"
	case string(risConnected):
		h.health = "ok"
		if st.LastMessageAt.IsZero() || st.At.Sub(st.LastMessageAt) > s.opt.RISSilenceTimeout {
			h.health = "degraded"
		}
	default:
		h.lastError = st.LastError
		h.health = "degraded"
		if st.LastMessageAt.IsZero() || st.At.Sub(st.LastMessageAt) > 2*time.Minute {
			h.health = "failing"
		}
	}
	return h
}

func (s *Service) rpkiHealth(st *Status) sourceHealth {
	h := sourceHealth{
		id: SourceRPKI, name: "RPKI validated ROA payloads", kind: "dataset", url: st.RPKI.Source,
		commercialUse: "unknown", enabled: s.vrps != nil, intervalSec: int(s.opt.RPKIRefresh.Seconds()),
		lastSync: st.RPKI.LastAttemptAt, lastSuccess: st.RPKI.LastSuccessAt, lastError: st.RPKI.LastError,
	}
	if s.opt.RPKIURL == DefaultRPKIURL {
		h.name = "RPKI validated ROA payloads (RIPE NCC hosted Routinator)"
		h.license = "RIPE NCC Certification Repository Terms and Conditions; best-effort service"
		h.licenseURL = "https://www.ripe.net/manage-ips-and-asns/resource-management/rpki/legal/ripe-ncc-certification-repository-terms-and-conditions/"
		h.commercialUse = "restricted"
	}
	switch st.RPKI.State {
	case "disabled":
		h.health = "disabled"
	case "loading":
		h.health = "unknown"
	case "ok":
		h.health = "ok"
		if st.RPKI.LastError != "" {
			h.health = "degraded" // still validating with the previous set
		}
	default:
		h.health = "failing"
	}
	return h
}

func (s *Service) routeViewsHealth(st *Status) sourceHealth {
	rv := st.RouteViews
	h := sourceHealth{
		id: SourceRouteViews, name: "RouteViews (University of Oregon)", kind: "archive", url: redactURL(s.opt.RouteViewsURL),
		license:       "CC BY 4.0",
		licenseURL:    "https://www.routeviews.org/routeviews/licenses/",
		attribution:   "This product utilizes data provided by RouteViews (www.routeviews.org). Use of this data is subject to the CC BY 4.0 license.",
		commercialUse: "allowed", enabled: s.rv != nil && s.rv.active(), intervalSec: int(s.opt.RouteViewsInterval.Seconds()),
		lastSync: rv.LastPollAt, lastSuccess: rv.LastFileAt, lastError: rv.LastError,
	}
	switch rv.State {
	case "disabled":
		h.health, h.url = "disabled", ""
	case "waiting":
		h.health = "unknown"
	case "ok":
		h.health, h.lastError = "ok", ""
	case "degraded":
		h.health = "degraded"
	default:
		h.health = "failing"
	}
	return h
}

func (s *Service) healthLoop(ctx context.Context) {
	t := time.NewTicker(s.opt.HealthInterval)
	defer t.Stop()
	failed := false
	for {
		st := s.Status()
		var err error
		for _, h := range []sourceHealth{s.risHealth(&st), s.rpkiHealth(&st), s.routeViewsHealth(&st)} {
			if e := s.writeHealth(ctx, h); e != nil {
				err = e
			}
		}
		if err != nil && ctx.Err() == nil && !failed {
			s.log.Warn("routing: updating external_sources failed, will retry", "error", err)
		}
		failed = err != nil
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) writeHealth(ctx context.Context, h sourceHealth) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var lastSync, lastSuccess *time.Time
	if !h.lastSync.IsZero() {
		lastSync = &h.lastSync
	}
	if !h.lastSuccess.IsZero() {
		lastSuccess = &h.lastSuccess
	}
	_, err := s.pg.Exec(ctx, `
		INSERT INTO external_sources (id, name, kind, url, license, license_url, attribution, commercial_use,
		                              enabled, sync_interval_sec, health, last_sync_at, last_success_at, last_error)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (id) DO UPDATE
		   SET health = EXCLUDED.health,
		       last_sync_at = COALESCE(EXCLUDED.last_sync_at, external_sources.last_sync_at),
		       last_success_at = COALESCE(EXCLUDED.last_success_at, external_sources.last_success_at),
		       last_error = EXCLUDED.last_error,
		       updated_at = now()`,
		h.id, h.name, h.kind, h.url, h.license, h.licenseURL, h.attribution, h.commercialUse,
		h.enabled, h.intervalSec, h.health, lastSync, lastSuccess, h.lastError)
	return err
}
