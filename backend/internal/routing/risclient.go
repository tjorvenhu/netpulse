package routing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Subscription is one RIS Live filter (the data of a ris_subscribe message).
// The zero value subscribes to everything. The struct is comparable, so it
// identifies a subscription for ris_unsubscribe, which needs exactly the
// filter that was subscribed.
type Subscription struct {
	Host    string // collector, short name ("rrc00")
	Type    string // UPDATE, OPEN, NOTIFICATION, KEEPALIVE, RIS_PEER_STATE
	Require string // "announcements" or "withdrawals"
	Peer    string // peer IP address
	Path    string // ASN or path pattern, e.g. "64496$"
	Prefix  string // CIDR
	// MoreSpecific and LessSpecific are only sent together with Prefix. The
	// server defaults are true and false; both are always sent explicitly
	// because the server echoes them and matches unsubscribe on them.
	MoreSpecific bool
	LessSpecific bool
}

// MarshalJSON renders the filter as RIS Live expects it.
func (s Subscription) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	if s.Host != "" {
		m["host"] = s.Host
	}
	if s.Type != "" {
		m["type"] = s.Type
	}
	if s.Require != "" {
		m["require"] = s.Require
	}
	if s.Peer != "" {
		m["peer"] = s.Peer
	}
	if s.Path != "" {
		m["path"] = s.Path
	}
	if s.Prefix != "" {
		m["prefix"] = s.Prefix
		m["moreSpecific"] = s.MoreSpecific
		m["lessSpecific"] = s.LessSpecific
	}
	return json.Marshal(m)
}

func (s Subscription) String() string {
	b, _ := s.MarshalJSON()
	return string(b)
}

// risState is the connection state shown in Status.
type risState string

const (
	risDisabled     risState = "disabled"
	risIdle         risState = "idle" // nothing to subscribe to
	risConnecting   risState = "connecting"
	risConnected    risState = "connected"
	risReconnecting risState = "reconnecting"
	risStopped      risState = "stopped"
)

type risConfig struct {
	url             string
	client          string
	maxMessageBytes int64
	silenceTimeout  time.Duration
	pingInterval    time.Duration
	dialTimeout     time.Duration
	backoffMin      time.Duration
	backoffMax      time.Duration
	backoffReset    time.Duration
}

// risCallbacks are invoked from the reader goroutine. They must not block.
type risCallbacks struct {
	// onMessage receives every decoded message except pong.
	onMessage func(msg *Message)
	// onConnect is called after the subscriptions were sent on a new
	// connection. gap is the time since the previous connection ended, zero
	// for the first one.
	onConnect func(gap time.Duration)
}

// risClient keeps one WebSocket connection to RIS Live: it subscribes,
// reads, notices a dead connection and reconnects with backoff.
type risClient struct {
	cfg risConfig
	log *slog.Logger
	cb  risCallbacks

	mu      sync.Mutex
	desired map[Subscription]struct{}
	active  map[Subscription]struct{} // sent on the current connection
	conn    *websocket.Conn
	wake    chan struct{}

	state          atomic.Value // risState
	connectedAt    atomic.Int64 // unix nano, 0 if not connected
	lastMessageAt  atomic.Int64 // unix nano
	lastPingAt     atomic.Int64
	lastErr        atomic.Value // string
	lastErrAt      atomic.Int64
	lastDisconnect atomic.Int64
	nextAttemptAt  atomic.Int64

	messages     atomic.Uint64
	bytes        atomic.Uint64
	parseErrors  atomic.Uint64
	risErrors    atomic.Uint64
	connects     atomic.Uint64
	disconnects  atomic.Uint64
	silentResets atomic.Uint64
	pingsSent    atomic.Uint64
	pongs        atomic.Uint64
	acked        atomic.Int64
}

func newRISClient(cfg risConfig, log *slog.Logger, cb risCallbacks) *risClient {
	c := &risClient{
		cfg:     cfg,
		log:     log,
		cb:      cb,
		desired: map[Subscription]struct{}{},
		active:  map[Subscription]struct{}{},
		wake:    make(chan struct{}, 1),
	}
	c.state.Store(risIdle)
	c.lastErr.Store("")
	return c
}

var errSilent = errors.New("routing: no message from RIS Live within the silence timeout")

// SetSubscriptions replaces the set of wanted subscriptions. On a live
// connection only the difference is sent; the connection is kept.
func (c *risClient) SetSubscriptions(ctx context.Context, subs []Subscription) {
	next := make(map[Subscription]struct{}, len(subs))
	for _, s := range subs {
		next[s] = struct{}{}
	}
	c.mu.Lock()
	c.desired = next
	conn := c.conn
	var add, remove []Subscription
	if conn != nil {
		for s := range c.active {
			if _, ok := next[s]; !ok {
				remove = append(remove, s)
			}
		}
		for s := range next {
			if _, ok := c.active[s]; !ok {
				add = append(add, s)
			}
		}
	}
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	if conn == nil || (len(add) == 0 && len(remove) == 0) {
		return
	}
	sortSubscriptions(add)
	sortSubscriptions(remove)
	if err := c.sendChanges(ctx, conn, add, remove); err != nil {
		c.noteError(fmt.Errorf("routing: update subscriptions: %w", err))
		_ = conn.CloseNow() // the read loop notices and reconnects with the full set
	}
}

func sortSubscriptions(s []Subscription) {
	sort.Slice(s, func(i, j int) bool { return s[i].String() < s[j].String() })
}

type risClientMessage struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type risSubscribeData struct {
	Subscription
	socketOptions bool
}

func (d risSubscribeData) MarshalJSON() ([]byte, error) {
	b, err := d.Subscription.MarshalJSON()
	if err != nil || !d.socketOptions {
		return b, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	// The raw BGP message is not needed. Acknowledgements make the state of
	// each subscription visible.
	m["socketOptions"] = map[string]bool{"includeRaw": false, "acknowledge": true}
	return json.Marshal(m)
}

func (c *risClient) sendChanges(ctx context.Context, conn *websocket.Conn, add, remove []Subscription) error {
	for _, s := range remove {
		if err := c.write(ctx, conn, risClientMessage{Type: "ris_unsubscribe", Data: s}); err != nil {
			return err
		}
		c.mu.Lock()
		if conn == c.conn {
			delete(c.active, s)
		}
		c.mu.Unlock()
	}
	for _, s := range add {
		if err := c.write(ctx, conn, risClientMessage{Type: "ris_subscribe", Data: risSubscribeData{Subscription: s, socketOptions: true}}); err != nil {
			return err
		}
		c.mu.Lock()
		if conn == c.conn {
			c.active[s] = struct{}{}
		}
		c.mu.Unlock()
	}
	return nil
}

func (c *risClient) write(ctx context.Context, conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}

func (c *risClient) noteError(err error) {
	if err == nil {
		return
	}
	c.lastErr.Store(err.Error())
	c.lastErrAt.Store(time.Now().UnixNano())
}

func (c *risClient) desiredCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.desired)
}

// Run connects and reconnects until ctx is cancelled. It returns nil on
// shutdown.
func (c *risClient) Run(ctx context.Context) error {
	defer c.state.Store(risStopped)
	attempt := 0
	for {
		// Without subscriptions there is nothing to receive, so no connection
		// is held open.
		for c.desiredCount() == 0 {
			c.state.Store(risIdle)
			select {
			case <-ctx.Done():
				return nil
			case <-c.wake:
			}
		}

		c.state.Store(risConnecting)
		started := time.Now()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		c.disconnects.Add(1)
		c.lastDisconnect.Store(time.Now().UnixNano())
		c.noteError(err)

		if connected := c.connectedAt.Swap(0); connected != 0 && time.Since(time.Unix(0, connected)) >= c.cfg.backoffReset {
			attempt = 0
		}
		delay := backoffDelay(c.cfg.backoffMin, c.cfg.backoffMax, attempt)
		attempt++
		c.state.Store(risReconnecting)
		c.nextAttemptAt.Store(time.Now().Add(delay).UnixNano())
		c.log.Warn("RIS Live connection ended, reconnecting", "error", err, "after", time.Since(started).Round(time.Millisecond), "retry_in", delay.Round(time.Millisecond), "attempt", attempt)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
}

// backoffDelay returns min*2^attempt capped at max, with the upper half
// randomised so that many clients do not reconnect in step.
func backoffDelay(min, max time.Duration, attempt int) time.Duration {
	d := min
	for i := 0; i < attempt && d < max; i++ {
		d *= 2
	}
	if d > max {
		d = max
	}
	half := d / 2
	if half <= 0 {
		return d
	}
	return half + rand.N(half+1)
}

func (c *risClient) dialURL() (string, error) {
	u, err := url.Parse(c.cfg.url)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("client", c.cfg.client)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// session runs one connection until it fails or ctx is cancelled.
func (c *risClient) session(ctx context.Context) error {
	target, err := c.dialURL()
	if err != nil {
		return fmt.Errorf("routing: RIS Live URL: %w", err)
	}
	dctx, dcancel := context.WithTimeout(ctx, c.cfg.dialTimeout)
	conn, _, err := websocket.Dial(dctx, target, &websocket.DialOptions{
		HTTPHeader: http.Header{"User-Agent": []string{c.cfg.client}},
		// RIS Live does not negotiate permessage-deflate (checked 2026-12-03).
		CompressionMode: websocket.CompressionDisabled,
	})
	dcancel()
	if err != nil {
		return fmt.Errorf("routing: dial RIS Live: %w", err)
	}
	conn.SetReadLimit(c.cfg.maxMessageBytes)

	// The session context is not derived from ctx: on shutdown the close
	// handshake has to run before reads are aborted.
	sctx, scancel := context.WithCancel(context.Background())
	defer scancel()
	done := make(chan struct{})
	var wg sync.WaitGroup
	defer func() {
		close(done)
		wg.Wait()
		c.mu.Lock()
		c.conn = nil
		c.active = map[Subscription]struct{}{}
		c.mu.Unlock()
		c.acked.Store(0)
		_ = conn.CloseNow()
	}()

	now := time.Now()
	c.lastMessageAt.Store(now.UnixNano())
	c.lastPingAt.Store(now.UnixNano())

	c.mu.Lock()
	c.conn = conn
	c.active = map[Subscription]struct{}{}
	subs := make([]Subscription, 0, len(c.desired))
	for s := range c.desired {
		subs = append(subs, s)
	}
	c.mu.Unlock()
	sortSubscriptions(subs)
	if err := c.sendChanges(sctx, conn, subs, nil); err != nil {
		return fmt.Errorf("routing: subscribe: %w", err)
	}
	var gap time.Duration
	if last := c.lastDisconnect.Load(); last != 0 {
		gap = now.Sub(time.Unix(0, last))
	}
	c.connectedAt.Store(now.UnixNano())
	c.connects.Add(1)
	c.state.Store(risConnected)
	c.log.Info("RIS Live connected", "client", c.cfg.client, "subscriptions", len(subs))
	if c.cb.onConnect != nil {
		c.cb.onConnect(gap)
	}

	// Watchdog: application-level ping when the stream is quiet, and a hard
	// reset when nothing at all arrives.
	var silent atomic.Bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		interval := c.cfg.pingInterval / 2
		if s := c.cfg.silenceTimeout / 4; s < interval {
			interval = s
		}
		if interval < 5*time.Millisecond {
			interval = 5 * time.Millisecond
		}
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				// Orderly shutdown: close frame with status 1000.
				_ = conn.Close(websocket.StatusNormalClosure, "client shutting down")
				scancel()
				return
			case now := <-t.C:
				idle := now.Sub(time.Unix(0, c.lastMessageAt.Load()))
				if idle >= c.cfg.silenceTimeout {
					silent.Store(true)
					c.silentResets.Add(1)
					_ = conn.CloseNow()
					scancel()
					return
				}
				if idle >= c.cfg.pingInterval && now.Sub(time.Unix(0, c.lastPingAt.Load())) >= c.cfg.pingInterval {
					c.lastPingAt.Store(now.UnixNano())
					c.pingsSent.Add(1)
					if err := c.write(sctx, conn, risClientMessage{Type: "ping"}); err != nil {
						_ = conn.CloseNow()
						return
					}
				}
			}
		}
	}()

	var buf bytes.Buffer
	for {
		_, r, err := conn.Reader(sctx)
		if err != nil {
			return c.sessionError(ctx, &silent, err)
		}
		buf.Reset()
		if _, err := buf.ReadFrom(r); err != nil {
			return c.sessionError(ctx, &silent, err)
		}
		// One oversized message must not pin its buffer for the lifetime of
		// the connection.
		if buf.Cap() > 1<<20 && buf.Len() < 64<<10 {
			raw := append([]byte(nil), buf.Bytes()...)
			buf = bytes.Buffer{}
			c.dispatch(raw)
			continue
		}
		c.dispatch(buf.Bytes())
	}
}

func (c *risClient) sessionError(ctx context.Context, silent *atomic.Bool, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if silent.Load() {
		return errSilent
	}
	return fmt.Errorf("routing: read from RIS Live: %w", err)
}

func (c *risClient) dispatch(raw []byte) {
	c.lastMessageAt.Store(time.Now().UnixNano())
	c.messages.Add(1)
	c.bytes.Add(uint64(len(raw)))
	msg, err := ParseMessage(raw)
	if err != nil {
		c.parseErrors.Add(1)
		c.log.Debug("RIS Live message not understood", "error", err, "bytes", len(raw))
		return
	}
	switch msg.Type {
	case risTypePong:
		c.pongs.Add(1)
		return
	case risTypeSubscribeOK:
		c.acked.Add(1)
	case risTypeError:
		c.risErrors.Add(1)
		c.noteError(fmt.Errorf("ris_error: %s", msg.Error))
		c.log.Warn("RIS Live reported an error", "message", msg.Error)
	}
	if c.cb.onMessage != nil {
		c.cb.onMessage(&msg)
	}
}

// risStatus is a snapshot for Status.
type risStatus struct {
	State           risState
	ConnectedSince  time.Time
	LastMessageAt   time.Time
	LastError       string
	LastErrorAt     time.Time
	NextAttemptAt   time.Time
	Messages        uint64
	Bytes           uint64
	ParseErrors     uint64
	RISErrors       uint64
	Connects        uint64
	Disconnects     uint64
	SilentResets    uint64
	PingsSent       uint64
	Pongs           uint64
	Wanted          int
	Sent            int
	Acknowledged    int
	Subscriptions   []Subscription
	subscriptionCap int
}

func unixNano(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(0, v).UTC()
}

func (c *risClient) status() risStatus {
	st := risStatus{
		State:         c.state.Load().(risState),
		LastError:     c.lastErr.Load().(string),
		LastErrorAt:   unixNano(c.lastErrAt.Load()),
		Messages:      c.messages.Load(),
		Bytes:         c.bytes.Load(),
		ParseErrors:   c.parseErrors.Load(),
		RISErrors:     c.risErrors.Load(),
		Connects:      c.connects.Load(),
		Disconnects:   c.disconnects.Load(),
		SilentResets:  c.silentResets.Load(),
		PingsSent:     c.pingsSent.Load(),
		Pongs:         c.pongs.Load(),
		Acknowledged:  int(c.acked.Load()),
		LastMessageAt: time.Time{},
	}
	if st.State == risConnected {
		st.ConnectedSince = unixNano(c.connectedAt.Load())
	}
	if st.State == risReconnecting {
		st.NextAttemptAt = unixNano(c.nextAttemptAt.Load())
	}
	if st.Messages > 0 {
		st.LastMessageAt = unixNano(c.lastMessageAt.Load())
	}
	c.mu.Lock()
	st.Wanted = len(c.desired)
	st.Sent = len(c.active)
	for s := range c.desired {
		st.Subscriptions = append(st.Subscriptions, s)
	}
	c.mu.Unlock()
	sortSubscriptions(st.Subscriptions)
	return st
}
