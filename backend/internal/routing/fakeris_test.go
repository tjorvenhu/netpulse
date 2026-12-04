package routing

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeRIS is a RIS Live WebSocket server for tests. It records what clients
// send, acknowledges subscriptions and answers pings like the real service
// (see the captured ris_subscribe_ok and pong in testdata).
type fakeRIS struct {
	t   testing.TB
	srv *httptest.Server

	mu       sync.Mutex
	conns    []*fakeConn
	mute     bool // do not answer anything: a connection that went silent
	onAccept func(c *fakeConn)
}

type clientMessage struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type fakeConn struct {
	ws        *websocket.Conn
	client    string // ?client= of the request
	userAgent string

	mu          sync.Mutex
	received    []clientMessage
	closed      chan struct{}
	closeStatus websocket.StatusCode
}

func newFakeRIS(t testing.TB) *fakeRIS {
	f := &fakeRIS{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(func() {
		f.mu.Lock()
		conns := append([]*fakeConn(nil), f.conns...)
		f.mu.Unlock()
		for _, c := range conns {
			_ = c.ws.CloseNow()
		}
		f.srv.Close()
	})
	return f
}

// URL returns the ws:// endpoint.
func (f *fakeRIS) URL() string {
	return "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/v1/ws/"
}

func (f *fakeRIS) setMute(v bool) {
	f.mu.Lock()
	f.mute = v
	f.mu.Unlock()
}

func (f *fakeRIS) muted() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mute
}

func (f *fakeRIS) handle(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)
	c := &fakeConn{ws: ws, client: r.URL.Query().Get("client"), userAgent: r.Header.Get("User-Agent"), closed: make(chan struct{})}
	f.mu.Lock()
	f.conns = append(f.conns, c)
	hook := f.onAccept
	f.mu.Unlock()
	if hook != nil {
		hook(c)
	}
	defer close(c.closed)
	ctx := context.Background()
	for {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			c.mu.Lock()
			c.closeStatus = websocket.CloseStatus(err)
			c.mu.Unlock()
			return
		}
		var m clientMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			_ = c.send(`{"type":"ris_error","data":{"message":"Can't parse message"}}`)
			continue
		}
		c.mu.Lock()
		c.received = append(c.received, m)
		c.mu.Unlock()
		if f.muted() {
			continue
		}
		switch m.Type {
		case "ping":
			_ = c.send(`{"type":"pong","data":null}`)
		case "ris_subscribe":
			var data map[string]json.RawMessage
			_ = json.Unmarshal(m.Data, &data)
			opts := data["socketOptions"]
			delete(data, "socketOptions")
			if strings.Contains(string(opts), `"acknowledge":true`) {
				sub, _ := json.Marshal(data)
				_ = c.send(`{"type":"ris_subscribe_ok","data":{"subscription":` + string(sub) + `,"socketOptions":{"includeRaw":false,"acknowledge":true}}}`)
			}
		}
	}
}

func (c *fakeConn) send(raw string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, []byte(raw))
}

// drop cuts the connection without a close handshake.
func (c *fakeConn) drop() { _ = c.ws.CloseNow() }

func (c *fakeConn) messages(typ string) []clientMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []clientMessage
	for _, m := range c.received {
		if typ == "" || m.Type == typ {
			out = append(out, m)
		}
	}
	return out
}

// subscribed returns the filters of all ris_subscribe messages, without
// socketOptions, as canonical JSON.
func (c *fakeConn) subscribed() []string {
	var out []string
	for _, m := range c.messages("ris_subscribe") {
		var data map[string]any
		_ = json.Unmarshal(m.Data, &data)
		delete(data, "socketOptions")
		b, _ := json.Marshal(data)
		out = append(out, string(b))
	}
	return out
}

func (c *fakeConn) status() websocket.StatusCode {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeStatus
}

func (f *fakeRIS) connCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.conns)
}

// conn waits for the n-th connection (0-based).
func (f *fakeRIS) conn(n int) *fakeConn {
	f.t.Helper()
	waitUntil(f.t, 5*time.Second, "connection to the fake RIS Live server", func() bool { return f.connCount() > n })
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns[n]
}

func waitUntil(t testing.TB, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
