// Package throughput is the far end of throughput measurements: the role
// throughput of netpulse-server (docs/architecture/throughput.md).
//
// Three routes, all behind a token the controller minted for one node:
//
//	GET  /throughput/v1/hello              204, proves the far end is a NetPulse endpoint
//	GET  /throughput/v1/download?bytes=N   N incompressible bytes
//	POST /throughput/v1/upload             reads and discards the body, answers its size
//
// Every route is bounded: bytes and time per request, transfers at once per
// process, per node and per source address, requests per address and minute,
// and bytes per node and UTC day. Source addresses are held in memory for the
// limits only and never logged, stored or used as a metric label.
package throughput

import (
	"encoding/binary"
	"errors"
	"log/slog"
	mrand "math/rand/v2"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Fixed limits of the endpoint. The settings are in Config.
const (
	// RequestTime bounds one transfer. The agent stops at
	// protocol.ThroughputMaxSec; the rest is slack for slow starts.
	RequestTime = 20 * time.Second
	// StreamsPerNode is the most transfers of one node at once.
	StreamsPerNode = protocol.ThroughputMaxStreams
	// StreamsPerAddress is the most transfers from one source address
	// (an IPv6 /64) at once.
	StreamsPerAddress = 4
	// RequestsPerAddressMinute bounds every request from one source address.
	RequestsPerAddressMinute = 30

	chunk = 64 << 10
)

// Config holds the settings of the endpoint.
type Config struct {
	// TokenKey verifies the tokens of protocol.MintThroughputToken.
	TokenKey []byte
	// MaxStreams is the most transfers at once in this process.
	MaxStreams int
	// NodeBytesDay is what one node may move per UTC day.
	NodeBytesDay int64
	// TrustedProxies decides whether X-Forwarded-For names the client.
	TrustedProxies platform.TrustedProxies
}

// Deps are the collaborators of the endpoint.
type Deps struct {
	Logger *slog.Logger
	Now    func() time.Time
	// Metrics, when set, receives the counters of the endpoint.
	Metrics prometheus.Registerer
	// Limiter, when set, counts the requests per address. Shared between
	// processes (NETPULSE_SHARED_STATE=nats), it makes the limit one for all
	// throughput processes. Streams and the daily volume of a node stay per
	// process.
	Limiter *httpx.Limiter
}

// Service serves the routes.
type Service struct {
	cfg  Config
	log  *slog.Logger
	now  func() time.Time
	rate *httpx.Limiter

	mu       sync.Mutex
	active   int
	perNode  map[string]int
	perAddr  map[string]int
	day      time.Time
	dayBytes map[string]int64
	warned   map[string]bool

	bytesTotal *prometheus.CounterVec
	refused    *prometheus.CounterVec
	streams    prometheus.Gauge
}

// Refusal reasons, the label of netpulse_throughput_refused_total.
const (
	refuseToken       = "token"
	refuseRate        = "address_rate"
	refuseAddrStreams = "address_streams"
	refuseNodeStreams = "node_streams"
	refuseBusy        = "process_streams"
	refuseNodeDay     = "node_daily_bytes"
	refuseRequest     = "bad_request"
)

// New checks the configuration and builds the service.
func New(cfg Config, deps Deps) (*Service, error) {
	if len(cfg.TokenKey) < 32 {
		return nil, errors.New("throughput: token key must have at least 32 bytes")
	}
	if cfg.MaxStreams < 1 {
		return nil, errors.New("throughput: MaxStreams must be at least 1")
	}
	if cfg.NodeBytesDay < 1<<20 {
		return nil, errors.New("throughput: NodeBytesDay must be at least 1 MiB")
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Limiter == nil {
		deps.Limiter = httpx.NewLimiter(deps.Now)
	}
	s := &Service{
		cfg: cfg, log: deps.Logger, now: deps.Now, rate: deps.Limiter,
		perNode: map[string]int{}, perAddr: map[string]int{}, dayBytes: map[string]int64{}, warned: map[string]bool{},
		bytesTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_throughput_bytes_total", Help: "Payload bytes moved by the throughput endpoint.",
		}, []string{"direction"}),
		refused: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_throughput_refused_total", Help: "Requests the throughput endpoint refused, by reason.",
		}, []string{"reason"}),
		streams: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "netpulse_throughput_active_streams", Help: "Transfers running in this process.",
		}),
	}
	if deps.Metrics != nil {
		for _, c := range []prometheus.Collector{s.bytesTotal, s.refused, s.streams} {
			if err := deps.Metrics.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// Mount registers the routes.
func (s *Service) Mount(mux *http.ServeMux) {
	mux.Handle("GET "+protocol.ThroughputPathHello, s.guard(s.hello))
	mux.Handle("GET "+protocol.ThroughputPathDownload, s.guard(s.download))
	mux.Handle("POST "+protocol.ThroughputPathUpload, s.guard(s.upload))
}

// caller is what guard learned about a request.
type caller struct {
	node string
	addr string
}

// guard sets the marker headers, applies the address rate limit and checks
// the token. The marker goes on refusals as well, so the agent can tell a
// busy endpoint from a stranger.
func (s *Service) guard(next func(http.ResponseWriter, *http.Request, caller)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set(protocol.HeaderThroughput, protocol.ThroughputMarker)
		h.Set("Cache-Control", "no-store")
		nonce := r.Header.Get(protocol.HeaderThroughputNonce)
		if !protocol.ValidThroughputNonce(nonce) {
			s.refuse(w, r, refuseRequest, httpx.Validation("The header "+protocol.HeaderThroughputNonce+" needs 16 to 64 base64url characters."))
			return
		}
		h.Set(protocol.HeaderThroughputNonce, nonce)

		addr := addressKey(platform.ClientIP(r, s.cfg.TrustedProxies))
		if d := s.rate.Allow(addr, RequestsPerAddressMinute, time.Minute); !d.Allowed {
			s.refuse(w, r, refuseRate, httpx.RateLimited(d.ResetSec()))
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			s.refuse(w, r, refuseToken, httpx.Unauthenticated("A throughput token is required."))
			return
		}
		node, _, err := protocol.VerifyThroughputToken(s.cfg.TokenKey, strings.TrimSpace(token), s.now())
		if err != nil {
			s.refuse(w, r, refuseToken, httpx.Unauthenticated("The throughput token is not valid."))
			return
		}
		next(w, r, caller{node: node, addr: addr})
	})
}

func (s *Service) refuse(w http.ResponseWriter, r *http.Request, reason string, e *httpx.Error) {
	s.refused.WithLabelValues(reason).Inc()
	httpx.WriteProblem(w, r, e)
}

func (s *Service) hello(w http.ResponseWriter, _ *http.Request, _ caller) {
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) download(w http.ResponseWriter, r *http.Request, c caller) {
	n, err := strconv.ParseInt(r.URL.Query().Get("bytes"), 10, 64)
	if err != nil || n < 1 || n > protocol.ThroughputMaxBytes {
		s.refuse(w, r, refuseRequest, httpx.Validation("bytes must be between 1 and "+strconv.FormatInt(protocol.ThroughputMaxBytes, 10)+"."))
		return
	}
	t := s.admit(w, r, c, n)
	if t == nil {
		return
	}
	defer t.release()

	// Deadlines are wall clock time, not the injectable clock.
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(RequestTime)
	_ = rc.SetWriteDeadline(deadline)
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(n, 10))
	w.WriteHeader(http.StatusOK)

	rng := newStream()
	buf := make([]byte, chunk)
	for t.moved < n {
		if r.Context().Err() != nil || !time.Now().Before(deadline) {
			// Ending early breaks Content-Length on purpose: the agent counts
			// what arrived and sees the stream end.
			panic(http.ErrAbortHandler)
		}
		part := buf[:min(int64(len(buf)), n-t.moved)]
		_, _ = rng.Read(part)
		m, err := w.Write(part)
		t.moved += int64(m)
		if err != nil {
			return
		}
	}
}

func (s *Service) upload(w http.ResponseWriter, r *http.Request, c caller) {
	if r.ContentLength > protocol.ThroughputMaxBytes {
		s.refuse(w, r, refuseRequest, httpx.TooLarge("The body may have at most "+strconv.FormatInt(protocol.ThroughputMaxBytes, 10)+" bytes."))
		return
	}
	// A body of unknown length (chunked, as the agent sends it) is booked
	// while it is read.
	t := s.admit(w, r, c, max(r.ContentLength, 0))
	if t == nil {
		return
	}
	defer t.release()

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(RequestTime))
	body := http.MaxBytesReader(w, r.Body, protocol.ThroughputMaxBytes)
	buf := make([]byte, chunk)
	for {
		m, err := body.Read(buf)
		if m > 0 && !t.book(int64(m)) {
			break
		}
		if err != nil {
			// The end of the body, the size cap or the time cap: what was
			// read is the answer either way.
			break
		}
	}
	_ = httpx.JSON(w, http.StatusOK, protocol.ThroughputUploadAnswer{Bytes: t.moved})
}

// ticket is one admitted transfer.
type ticket struct {
	s         *Service
	c         caller
	day       time.Time
	direction string
	reserved  int64 // booked against the day at admission
	moved     int64
}

// admit takes the slots of one transfer and books reserve bytes against the
// node's day. It writes the refusal and returns nil when a limit is reached.
func (s *Service) admit(w http.ResponseWriter, r *http.Request, c caller, reserve int64) *ticket {
	now := s.now()
	s.mu.Lock()
	day := now.UTC().Truncate(24 * time.Hour)
	if !day.Equal(s.day) {
		s.day, s.dayBytes, s.warned = day, map[string]int64{}, map[string]bool{}
	}
	reason := ""
	var e *httpx.Error
	switch {
	case s.active >= s.cfg.MaxStreams:
		reason, e = refuseBusy, httpx.Unavailable("The throughput endpoint is busy.")
		e.RetryAfter = 60
	case s.perAddr[c.addr] >= StreamsPerAddress:
		reason, e = refuseAddrStreams, httpx.RateLimited(60)
	case s.perNode[c.node] >= StreamsPerNode:
		reason, e = refuseNodeStreams, httpx.RateLimited(60)
	case s.dayBytes[c.node]+max(reserve, 1) > s.cfg.NodeBytesDay:
		reason, e = refuseNodeDay, httpx.RateLimited(int(day.Add(24*time.Hour).Sub(now).Seconds())+1)
		s.warnDayLocked(c.node)
	}
	if reason != "" {
		s.mu.Unlock()
		s.refuse(w, r, reason, e)
		return nil
	}
	s.active++
	s.perAddr[c.addr]++
	s.perNode[c.node]++
	s.dayBytes[c.node] += reserve
	s.mu.Unlock()
	s.streams.Inc()

	t := &ticket{s: s, c: c, day: day, direction: "download", reserved: reserve}
	if r.Method == http.MethodPost {
		t.direction = "upload"
	}
	return t
}

// warnDayLocked names a node that reached its daily volume, once a day.
func (s *Service) warnDayLocked(node string) {
	if !s.warned[node] {
		s.warned[node] = true
		s.log.Warn("node reached the daily throughput volume", "node_id", node, "limit_bytes", s.cfg.NodeBytesDay)
	}
}

// book counts n more bytes moved. Bytes beyond the reservation are booked
// against the node's day; book reports false, without counting, when that
// would overflow it.
func (t *ticket) book(n int64) bool {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	extra := max(t.moved+n, t.reserved) - max(t.moved, t.reserved)
	if s.day.Equal(t.day) && extra > 0 {
		if s.dayBytes[t.c.node]+extra > s.cfg.NodeBytesDay {
			s.warnDayLocked(t.c.node)
			return false
		}
		s.dayBytes[t.c.node] += extra
	}
	t.moved += n
	return true
}

// release gives the slots back and replaces the reservation by what moved.
func (t *ticket) release() {
	s := t.s
	s.streams.Dec()
	s.bytesTotal.WithLabelValues(t.direction).Add(float64(t.moved))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
	if s.perAddr[t.c.addr]--; s.perAddr[t.c.addr] <= 0 {
		delete(s.perAddr, t.c.addr)
	}
	if s.perNode[t.c.node]--; s.perNode[t.c.node] <= 0 {
		delete(s.perNode, t.c.node)
	}
	if s.day.Equal(t.day) && t.reserved > t.moved {
		s.dayBytes[t.c.node] -= t.reserved - t.moved
	}
}

// addressKey is the key of the per-address limits: the IPv4 address or the
// /64 of an IPv6 address.
func addressKey(a netip.Addr) string {
	if !a.IsValid() {
		return "unknown"
	}
	if a.Is6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
	}
	return a.String()
}

// newStream returns a ChaCha8 generator with a fresh seed, so no two
// downloads carry the same bytes and nothing between the two ends can
// compress or cache them.
func newStream() *mrand.ChaCha8 {
	var seed [32]byte
	for i := 0; i < len(seed); i += 8 {
		binary.LittleEndian.PutUint64(seed[i:], mrand.Uint64())
	}
	return mrand.NewChaCha8(seed)
}
