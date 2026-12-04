// Package sse serves the live streams of the public and the admin API as
// Server-Sent Events.
//
// A Broker fans events out to connected clients. Events come from two kinds
// of sources:
//
//  1. an optional EventSource (to be backed by NATS), attached with Attach;
//  2. pollers, added with AddPoller: functions that derive events from
//     PostgreSQL and ClickHouse every few seconds. They are the fallback that
//     works without any bus, and they only run while a client is connected.
//
// Every client has a bounded buffer. A client that does not keep up is
// disconnected instead of slowing the others down; it reconnects and resumes
// with Last-Event-ID from a small replay buffer.
package sse

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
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

// EventSource delivers events from outside the process (NATS). The channel
// is closed when ctx ends.
type EventSource interface {
	Subscribe(ctx context.Context, subjects ...string) (<-chan Event, error)
}

// PollFunc derives events from the databases. It is called every interval
// while at least one client is connected. It keeps its own watermark (what it
// reported last) and is never called concurrently with itself.
type PollFunc func(ctx context.Context) ([]Event, error)

// Options configure a Broker. Zero values give the defaults.
type Options struct {
	Logger *slog.Logger
	Clock  func() time.Time
	// Heartbeat is the interval of keep-alive messages. Default 15 s.
	Heartbeat time.Duration
	// ClientBuffer is the number of events a client may lag behind before it
	// is dropped. Default 64.
	ClientBuffer int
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
}

func (c *client) wants(e Event) bool {
	if e.Internal && !c.internal {
		return false
	}
	return c.types == nil || c.types[e.Type]
}

type poller struct {
	name  string
	every time.Duration
	fn    PollFunc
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
	pollers  []poller
	stopPoll context.CancelFunc
	pollWG   sync.WaitGroup
	closed   bool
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

// AddPoller registers a polling source. Register before clients connect.
func (b *Broker) AddPoller(name string, every time.Duration, fn PollFunc) {
	if every < time.Second {
		every = time.Second
	}
	b.mu.Lock()
	b.pollers = append(b.pollers, poller{name: name, every: every, fn: fn})
	b.mu.Unlock()
}

// Attach forwards the events of an external source until ctx ends.
func (b *Broker) Attach(ctx context.Context, src EventSource, subjects ...string) error {
	ch, err := src.Subscribe(ctx, subjects...)
	if err != nil {
		return fmt.Errorf("sse: subscribe: %w", err)
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-ch:
				if !ok {
					return
				}
				b.Publish(e)
			}
		}
	}()
	return nil
}

// Publish sends an event to every client that may see it. It never blocks: a
// client whose buffer is full is dropped.
func (b *Broker) Publish(e Event) {
	// The type becomes a line of the wire format: a source must not be able
	// to inject fields through it.
	if e.Type == "" || strings.ContainsAny(e.Type, "\r\n") || len(e.Data) == 0 {
		return
	}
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
		select {
		case c.ch <- e:
		default:
			b.dropLocked(c)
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

// Close disconnects all clients and stops the pollers.
func (b *Broker) Close() {
	b.mu.Lock()
	b.closed = true
	for c := range b.clients {
		b.dropLocked(c)
	}
	stop := b.stopPoll
	b.stopPoll = nil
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
	for _, p := range b.pollers {
		b.pollWG.Add(1)
		go b.runPoller(ctx, p)
	}
}

func (b *Broker) runPoller(ctx context.Context, p poller) {
	defer b.pollWG.Done()
	t := time.NewTicker(p.every)
	defer t.Stop()
	for {
		b.pollOnce(ctx, p)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (b *Broker) pollOnce(ctx context.Context, p poller) {
	defer func() {
		if v := recover(); v != nil {
			b.opt.Logger.Error("sse poller panicked", "poller", p.name, "panic", fmt.Sprint(v))
		}
	}()
	pctx, cancel := context.WithTimeout(ctx, p.every+10*time.Second)
	defer cancel()
	events, err := p.fn(pctx)
	if err != nil {
		if ctx.Err() == nil {
			b.opt.Logger.Warn("sse poller failed", "poller", p.name, "error", err)
		}
		return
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
			if len(b.clients) == 0 && b.stopPoll != nil {
				b.stopPoll()
				b.stopPoll = nil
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
				// Too slow, or the broker closed. The client reconnects.
				return nil
			case e := <-c.ch:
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
