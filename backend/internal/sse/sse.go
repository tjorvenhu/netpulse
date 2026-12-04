// Package sse serves the live streams of the public and the admin API as
// Server-Sent Events.
//
// A Broker fans events out to connected clients. Events come from polls
// (AddPoll): functions that derive events from PostgreSQL and ClickHouse.
// Polls only run while at least one client is connected to this process.
//
// With the event bus attached (Attach), the bus decides when a poll runs:
//
//   - A message on one of the poll's trigger subjects (an incident changed, a
//     node changed its status) makes it run at once. The poll reads what
//     changed since its watermark, so what reaches a browser is always built
//     by the API's own queries and privacy rules, never taken from the bus
//     as it is.
//   - A shared poll (the overview ticks) runs in one process per interval:
//     the processes claim each interval on the bus, the winner runs the poll
//     and publishes the events, and every process forwards them to its
//     clients.
//   - Timers still run, but slowly (Poll.Reconcile): they catch what a lost
//     message or a writer without bus events left out.
//
// Without the bus, or while it is down, every poll runs on its own fast
// timer (Poll.Every), as before the bus existed.
//
// Every client has a bounded queue (events and bytes). A client that does not
// keep up is disconnected with a retry hint instead of slowing the others
// down; it reconnects and resumes with Last-Event-ID from a small replay
// buffer of this process.
package sse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Event is one message of a stream.
type Event struct {
	// ID is assigned by the broker.
	ID string
	// Type is the SSE event name: stats, cell_activity, incident, routing,
	// node, measurement.
	Type string
	// Data is the JSON payload.
	Data json.RawMessage
	// Internal events only go to streams opened with Internal = true (the
	// admin stream). Everything that names a node is internal.
	Internal bool
}

// NewEvent encodes v as the payload of an event.
func NewEvent(typ string, v any, internal bool) (Event, error) {
	b, err := httpx.Encode(v)
	if err != nil {
		return Event{}, fmt.Errorf("sse: encode %s event: %w", typ, err)
	}
	return Event{Type: typ, Data: b, Internal: internal}, nil
}

// Bus is what the broker needs from the event bus (NATS).
type Bus interface {
	// Subscribe calls fn for every message on subject (wildcards allowed)
	// published from now on. Every process receives every message. stop
	// ends the subscription.
	Subscribe(ctx context.Context, subject string, fn func(subject string, data []byte)) (stop func(), err error)
	// Publish sends data on subject to every process. It need not be
	// stored: shared polls publish live events only.
	Publish(ctx context.Context, subject string, data []byte) error
	// Claim reports whether this call was the first of all processes to
	// claim key. A claim lasts at least a few minutes.
	Claim(ctx context.Context, key string) (bool, error)
	// Connected reports whether the bus is usable right now.
	Connected() bool
}

// PollFunc derives events from the databases. It keeps its own watermark
// (what it reported last) and is never called concurrently with itself.
type PollFunc func(ctx context.Context) ([]Event, error)

// Poll is a source of events. See the package comment for how the bus
// changes when it runs.
type Poll struct {
	Name string
	// Every is the interval without a bus or while the bus is down. At
	// least one second.
	Every time.Duration
	// Reconcile is the interval while the bus is up. 0: no timer, the poll
	// then only runs on triggers. Ignored for shared polls.
	Reconcile time.Duration
	// Triggers are bus subjects. A message on one of them makes the poll
	// run after Debounce.
	Triggers []string
	// Debounce merges a burst of trigger messages into one run. Default
	// 250 ms.
	Debounce time.Duration
	// OnMessage, when set, sees every trigger message before the run. It is
	// only called while clients are connected and must not block.
	OnMessage func(subject string, data []byte)
	// Shared: while the bus is up, one process per Every runs Fn and
	// publishes the events on the bus. Fn must then not depend on what this
	// process reported before.
	Shared bool
	Fn     PollFunc
}

// Options configure a Broker. Zero values give the defaults.
type Options struct {
	Logger *slog.Logger
	Clock  func() time.Time
	// Heartbeat is the interval of keep-alive messages. Default 15 s.
	Heartbeat time.Duration
	// ClientBuffer is the number of events a client may lag behind before it
	// is dropped. Default 64.
	ClientBuffer int
	// ClientBytes is the payload a client may lag behind before it is
	// dropped. Payloads are shared between clients, so this bounds what one
	// slow client keeps alive, not a copy. Default 1 MiB.
	ClientBytes int64
	// MaxEventBytes drops larger events. Default 256 KiB.
	MaxEventBytes int
	// RetryAfterDrop is the reconnect delay a dropped client is told.
	// Default 15 s.
	RetryAfterDrop time.Duration
	// MaxPerIP caps concurrent streams per client address. Default 6.
	MaxPerIP int
	// MaxClients caps concurrent streams in total. Default 5000.
	MaxClients int
	// Replay is the number of recent events kept for Last-Event-ID. Default 256.
	Replay int
	// WriteTimeout bounds one write to a client. Default 10 s.
	WriteTimeout time.Duration
}

type client struct {
	ch       chan Event
	internal bool
	types    map[string]bool // nil: all
	dropped  chan struct{}
	once     sync.Once
	queued   atomic.Int64 // payload bytes waiting in ch
}

func (c *client) wants(e Event) bool {
	if e.Internal && !c.internal {
		return false
	}
	return c.types == nil || c.types[e.Type]
}

type poller struct {
	Poll
	trigger chan struct{}
	lastRun time.Time // only touched by the goroutine of the poll
}

// Broker fans events out to SSE clients.
type Broker struct {
	opt  Options
	boot string

	mu       sync.Mutex
	clients  map[*client]struct{}
	perIP    map[string]int
	seq      uint64
	replay   []Event
	pollers  []*poller
	stopPoll context.CancelFunc
	pollWG   sync.WaitGroup
	closed   bool
	bus      Bus
	live     string // subject prefix of shared polls

	polling atomic.Bool // the polls run: a client is connected
	dropped atomic.Uint64
}

// NewBroker returns a broker.
func NewBroker(o Options) *Broker {
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = 15 * time.Second
	}
	if o.ClientBuffer <= 0 {
		o.ClientBuffer = 64
	}
	if o.ClientBytes <= 0 {
		o.ClientBytes = 1 << 20
	}
	if o.MaxEventBytes <= 0 {
		o.MaxEventBytes = 256 << 10
	}
	if o.RetryAfterDrop <= 0 {
		o.RetryAfterDrop = 15 * time.Second
	}
	if o.MaxPerIP <= 0 {
		o.MaxPerIP = 6
	}
	if o.MaxClients <= 0 {
		o.MaxClients = 5000
	}
	if o.Replay <= 0 {
		o.Replay = 256
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = 10 * time.Second
	}
	return &Broker{opt: o, boot: strconv.FormatInt(o.Clock().UnixMilli(), 36), clients: map[*client]struct{}{}, perIP: map[string]int{}}
}

// AddPoller registers a poll that runs every interval, with or without bus.
func (b *Broker) AddPoller(name string, every time.Duration, fn PollFunc) {
	b.AddPoll(Poll{Name: name, Every: every, Reconcile: every, Fn: fn})
}

// AddPoll registers a poll. Register before Attach and before clients
// connect.
func (b *Broker) AddPoll(p Poll) {
	if p.Every < time.Second {
		p.Every = time.Second
	}
	if p.Reconcile > 0 && p.Reconcile < p.Every {
		p.Reconcile = p.Every
	}
	if p.Debounce <= 0 {
		p.Debounce = 250 * time.Millisecond
	}
	b.mu.Lock()
	b.pollers = append(b.pollers, &poller{Poll: p, trigger: make(chan struct{}, 1)})
	b.mu.Unlock()
}

// wireEvent is an event of a shared poll on the bus.
type wireEvent struct {
	Type     string          `json:"type"`
	Data     json.RawMessage `json:"data"`
	Internal bool            `json:"internal,omitempty"`
}

// Attach connects the broker to the bus until ctx ends: the trigger subjects
// of the polls, and the events of shared polls, which travel below
// liveSubject. Call it once, after the polls are added.
func (b *Broker) Attach(ctx context.Context, bus Bus, liveSubject string) error {
	b.mu.Lock()
	if b.bus != nil {
		b.mu.Unlock()
		return errors.New("sse: a bus is already attached")
	}
	pollers := append([]*poller(nil), b.pollers...)
	b.mu.Unlock()

	var stops []func()
	stopAll := func() {
		for _, stop := range stops {
			stop()
		}
	}
	for _, p := range pollers {
		for _, subject := range p.Triggers {
			stop, err := bus.Subscribe(ctx, subject, func(subject string, data []byte) {
				if !b.polling.Load() {
					return
				}
				if p.OnMessage != nil {
					p.OnMessage(subject, data)
				}
				select {
				case p.trigger <- struct{}{}:
				default:
				}
			})
			if err != nil {
				stopAll()
				return fmt.Errorf("sse: subscribe %s: %w", subject, err)
			}
			stops = append(stops, stop)
		}
	}
	stop, err := bus.Subscribe(ctx, liveSubject+".>", func(subject string, data []byte) {
		var events []wireEvent
		if err := json.Unmarshal(data, &events); err != nil {
			b.opt.Logger.Warn("sse: undecodable shared event", "subject", subject, "error", err)
			return
		}
		for _, e := range events {
			b.Publish(Event{Type: e.Type, Data: e.Data, Internal: e.Internal})
		}
	})
	if err != nil {
		stopAll()
		return fmt.Errorf("sse: subscribe %s: %w", liveSubject, err)
	}
	stops = append(stops, stop)

	b.mu.Lock()
	b.bus, b.live = bus, liveSubject
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		b.bus = nil
		b.mu.Unlock()
		stopAll()
	}()
	return nil
}

// attached returns the bus while it is connected, nil otherwise.
func (b *Broker) attached() (Bus, string) {
	b.mu.Lock()
	bus, live := b.bus, b.live
	b.mu.Unlock()
	if bus == nil || !bus.Connected() {
		return nil, ""
	}
	return bus, live
}

// Publish sends an event to every client that may see it. It never blocks: a
// client whose queue is full is dropped.
func (b *Broker) Publish(e Event) {
	// The type becomes a line of the wire format: a source must not be able
	// to inject fields through it.
	if e.Type == "" || strings.ContainsAny(e.Type, "\r\n") || len(e.Data) == 0 {
		return
	}
	if len(e.Data) > b.opt.MaxEventBytes {
		b.opt.Logger.Warn("sse: event too large, dropped", "type", e.Type, "bytes", len(e.Data))
		return
	}
	size := int64(len(e.Data))
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.seq++
	e.ID = b.boot + "-" + strconv.FormatUint(b.seq, 10)
	b.replay = append(b.replay, e)
	if len(b.replay) > b.opt.Replay {
		b.replay = append(b.replay[:0], b.replay[len(b.replay)-b.opt.Replay:]...)
	}
	for c := range b.clients {
		if !c.wants(e) {
			continue
		}
		if c.queued.Load()+size > b.opt.ClientBytes {
			b.dropLocked(c)
			b.dropped.Add(1)
			continue
		}
		select {
		case c.ch <- e:
			c.queued.Add(size)
		default:
			b.dropLocked(c)
			b.dropped.Add(1)
		}
	}
}

func (b *Broker) dropLocked(c *client) {
	delete(b.clients, c)
	c.once.Do(func() { close(c.dropped) })
}

// Clients returns the number of connected streams.
func (b *Broker) Clients() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.clients)
}

// Dropped returns how many clients were disconnected for not keeping up.
func (b *Broker) Dropped() uint64 { return b.dropped.Load() }

// Close disconnects all clients and stops the pollers.
func (b *Broker) Close() {
	b.mu.Lock()
	b.closed = true
	for c := range b.clients {
		b.dropLocked(c)
	}
	stop := b.stopPoll
	b.stopPoll = nil
	b.polling.Store(false)
	b.mu.Unlock()
	if stop != nil {
		stop()
	}
	b.pollWG.Wait()
}

// since returns the replay events after lastID that the client may see. An
// ID from another process run (other boot prefix) or one that has left the
// buffer gives nothing: the client just continues with new events.
func (b *Broker) sinceLocked(lastID string, c *client) []Event {
	boot, num, ok := strings.Cut(lastID, "-")
	if !ok || boot != b.boot {
		return nil
	}
	last, err := strconv.ParseUint(num, 10, 64)
	if err != nil {
		return nil
	}
	var out []Event
	for _, e := range b.replay {
		_, n, _ := strings.Cut(e.ID, "-")
		if id, _ := strconv.ParseUint(n, 10, 64); id > last && c.wants(e) {
			out = append(out, e)
		}
	}
	if len(out) > cap(c.ch) {
		out = out[len(out)-cap(c.ch):]
	}
	return out
}

func (b *Broker) startPollersLocked() {
	if b.stopPoll != nil || len(b.pollers) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.stopPoll = cancel
	b.polling.Store(true)
	for _, p := range b.pollers {
		b.pollWG.Add(1)
		go b.runPoller(ctx, p)
	}
}

func (b *Broker) stopPollersLocked() {
	if b.stopPoll != nil {
		b.stopPoll()
		b.stopPoll = nil
	}
	b.polling.Store(false)
}

// runPoller runs a poll at once, then on triggers and timers. The timer
// always fires at Every, so a bus that goes down is noticed within one
// interval. While the bus is up, a timer run of a poll that is not shared is
// skipped until Reconcile has passed since its last run.
func (b *Broker) runPoller(ctx context.Context, p *poller) {
	defer b.pollWG.Done()
	t := time.NewTicker(p.Every)
	defer t.Stop()
	b.pollOnce(ctx, p)
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.trigger:
			select {
			case <-ctx.Done():
				return
			case <-time.After(p.Debounce):
			}
			// Triggers that arrived during the wait are covered by this run.
			select {
			case <-p.trigger:
			default:
			}
		case <-t.C:
			if bus, _ := b.attached(); bus != nil && !p.Shared && (p.Reconcile == 0 || time.Since(p.lastRun) < p.Reconcile-p.Every/2) {
				continue
			}
		}
		b.pollOnce(ctx, p)
	}
}

func (b *Broker) pollOnce(ctx context.Context, p *poller) {
	defer func() {
		if v := recover(); v != nil {
			b.opt.Logger.Error("sse poller panicked", "poller", p.Name, "panic", fmt.Sprint(v))
		}
	}()
	p.lastRun = time.Now()
	pctx, cancel := context.WithTimeout(ctx, p.Every+10*time.Second)
	defer cancel()

	var bus Bus
	var live string
	if p.Shared {
		if bus, live = b.attached(); bus != nil {
			key := p.Name + "." + strconv.FormatInt(b.opt.Clock().UnixNano()/int64(p.Every), 10)
			won, err := bus.Claim(pctx, key)
			switch {
			case err != nil:
				b.opt.Logger.Warn("sse: claim failed, the poll runs locally", "poller", p.Name, "error", err)
				bus = nil
			case !won:
				return // another process runs this interval
			}
		}
	}

	events, err := p.Fn(pctx)
	if err != nil {
		if ctx.Err() == nil {
			b.opt.Logger.Warn("sse poller failed", "poller", p.Name, "error", err)
		}
		return
	}
	if bus != nil && len(events) > 0 {
		wire := make([]wireEvent, len(events))
		for i, e := range events {
			wire[i] = wireEvent{Type: e.Type, Data: e.Data, Internal: e.Internal}
		}
		data, err := json.Marshal(wire)
		if err == nil {
			// Every process, this one too, forwards them on receipt.
			if err = bus.Publish(pctx, live+"."+p.Name, data); err == nil {
				return
			}
		}
		b.opt.Logger.Warn("sse: shared events not published, sent locally", "poller", p.Name, "error", err)
	}
	for _, e := range events {
		b.Publish(e)
	}
}

// HandlerOptions configure one stream endpoint.
type HandlerOptions struct {
	// Internal streams also receive internal events (admin API).
	Internal bool
}

var errTooManyStreams = &httpx.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Title: "Too many requests",
	Detail: "Too many open streams from this address.", RetryAfter: 10}

// Handler returns the SSE endpoint. Query parameter ?events=a,b restricts the
// stream to some event types.
func (b *Broker) Handler(o HandlerOptions) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		rc := http.NewResponseController(w)
		c := &client{ch: make(chan Event, b.opt.ClientBuffer), internal: o.Internal, dropped: make(chan struct{})}
		if types := httpx.Q(r).Strings("events"); len(types) > 0 {
			c.types = map[string]bool{}
			for _, t := range types {
				c.types[t] = true
			}
		}
		ip := httpx.RateKey(r)

		b.mu.Lock()
		switch {
		case b.closed:
			b.mu.Unlock()
			return httpx.Unavailable("The stream is shutting down.")
		case len(b.clients) >= b.opt.MaxClients:
			b.mu.Unlock()
			u := httpx.Unavailable("The stream is at capacity. Retry later.")
			u.RetryAfter = 10
			return u
		case b.perIP[ip] >= b.opt.MaxPerIP:
			b.mu.Unlock()
			return errTooManyStreams
		}
		backlog := b.sinceLocked(r.Header.Get("Last-Event-ID"), c)
		b.clients[c] = struct{}{}
		b.perIP[ip]++
		b.startPollersLocked()
		b.mu.Unlock()

		defer func() {
			b.mu.Lock()
			delete(b.clients, c)
			if b.perIP[ip]--; b.perIP[ip] <= 0 {
				delete(b.perIP, ip)
			}
			if len(b.clients) == 0 {
				b.stopPollersLocked()
			}
			b.mu.Unlock()
		}()

		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Accel-Buffering", "no") // nginx: do not buffer the stream
		w.WriteHeader(http.StatusOK)

		write := func(s string) error {
			_ = rc.SetWriteDeadline(time.Now().Add(b.opt.WriteTimeout))
			if _, err := io.WriteString(w, s); err != nil {
				return err
			}
			return rc.Flush()
		}
		heartbeat := func() string {
			hb, _ := json.Marshal(contract.StreamHeartbeat{At: contract.T(b.opt.Clock())})
			return ": keep-alive\nevent: heartbeat\ndata: " + string(hb) + "\n\n"
		}
		// The retry hint and a first heartbeat tell the client at once that
		// the stream is up.
		if err := write("retry: 5000\n\n" + heartbeat()); err != nil {
			return nil
		}
		for _, e := range backlog {
			if err := write(format(e)); err != nil {
				return nil
			}
		}
		tick := time.NewTicker(b.opt.Heartbeat)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return nil
			case <-c.dropped:
				// Too slow, or the broker closes. Tell the client when to
				// come back, with a short deadline: a slow reader may not
				// take even this.
				_ = rc.SetWriteDeadline(time.Now().Add(time.Second))
				_, _ = io.WriteString(w, "retry: "+strconv.FormatInt(b.opt.RetryAfterDrop.Milliseconds(), 10)+"\n: reconnect later\n\n")
				_ = rc.Flush()
				return nil
			case e := <-c.ch:
				c.queued.Add(-int64(len(e.Data)))
				if err := write(format(e)); err != nil {
					return nil
				}
			case <-tick.C:
				if err := write(heartbeat()); err != nil {
					return nil
				}
			}
		}
	}
}

// format renders an event in the SSE wire format. Type and ID come from the
// server; data is JSON on one line (json.Marshal never emits raw newlines).
func format(e Event) string {
	var sb strings.Builder
	sb.WriteString("id: " + e.ID + "\nevent: " + e.Type + "\n")
	for _, line := range strings.Split(string(e.Data), "\n") {
		sb.WriteString("data: " + line + "\n")
	}
	sb.WriteString("\n")
	return sb.String()
}
