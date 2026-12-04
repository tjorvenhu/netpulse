package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime/debug"
	"strings"
	"time"
)

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain applies mw so that the first one is the outermost.
func Chain(h http.Handler, mw ...Middleware) http.Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}

type ctxKey int

const (
	ctxRequestID ctxKey = iota
	ctxClientIP
	ctxLogger
)

// HeaderCSRF must be "1" on every mutating request.
const HeaderCSRF = "X-NP-CSRF"

// statusWriter records the status for the access log and lets WriteProblem
// know whether the response has started.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

// Unwrap lets http.ResponseController reach Flush and the deadlines.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// RequestID accepts a well-formed X-Request-Id or creates one, stores it in
// the context and echoes it.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get("X-Request-Id")
			if !validRequestID(id) {
				var b [12]byte
				_, _ = rand.Read(b[:])
				id = hex.EncodeToString(b[:])
			}
			w.Header().Set("X-Request-Id", id)
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxRequestID, id)))
		})
	}
}

func validRequestID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// RequestIDFrom returns the request ID, "" outside a request.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(ctxRequestID).(string)
	return id
}

// LoggerFrom returns the request logger, slog.Default outside a request.
func LoggerFrom(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(ctxLogger).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

// RealIP resolves the client address. X-Forwarded-For is believed only when
// the direct peer is inside one of the trusted prefixes; then the right-most
// entry that is not itself a trusted proxy is the client.
func RealIP(trusted []netip.Prefix) Middleware {
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := peerAddr(r.RemoteAddr)
			if ip.IsValid() && isTrusted(ip) {
				parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
				for i := len(parts) - 1; i >= 0; i-- {
					a, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
					if err != nil {
						break
					}
					ip = a.Unmap()
					if !isTrusted(ip) {
						break
					}
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxClientIP, ip)))
		})
	}
}

func peerAddr(remote string) netip.Addr {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// ClientIP returns the address resolved by RealIP, or the direct peer.
func ClientIP(r *http.Request) netip.Addr {
	if a, ok := r.Context().Value(ctxClientIP).(netip.Addr); ok {
		return a
	}
	return peerAddr(r.RemoteAddr)
}

// ClientIPString returns ClientIP as text, "" when unknown.
func ClientIPString(r *http.Request) string {
	if a := ClientIP(r); a.IsValid() {
		return a.String()
	}
	return ""
}

// RateKey returns the key rate limits use for an anonymous caller: the IPv4
// address, or the /64 of an IPv6 address (one subscriber usually owns it).
func RateKey(r *http.Request) string {
	a := ClientIP(r)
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

// Recover turns a panic into a 500 problem and logs the stack.
func Recover(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if v := recover(); v != nil {
					if v == http.ErrAbortHandler {
						panic(v)
					}
					log.Error("panic in handler", "panic", fmt.Sprint(v), "path", r.URL.Path,
						"request_id", RequestIDFrom(r.Context()), "stack", string(debug.Stack()))
					WriteProblem(w, r, Internal(fmt.Errorf("panic: %v", v)))
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// AccessLog puts a request-scoped logger into the context and logs one line
// per request with the request ID and client address. The server's outer
// middleware (observability) already logs every request at info, so this line
// is debug, and warn for server errors. Query strings are not logged: they can
// carry tokens.
func AccessLog(log *slog.Logger, clock func() time.Time) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := clock()
			rl := log.With("request_id", RequestIDFrom(r.Context()))
			sw := &statusWriter{ResponseWriter: w}
			next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), ctxLogger, rl)))
			status := sw.status
			if status == 0 {
				status = http.StatusOK
			}
			level := slog.LevelDebug
			if status >= 500 {
				level = slog.LevelWarn
			}
			rl.LogAttrs(r.Context(), level, "http",
				slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Int("status", status),
				slog.Int("bytes", sw.bytes), slog.Duration("duration", clock().Sub(start)),
				slog.String("ip", ClientIPString(r)))
		})
	}
}

// SecurityHeaders sets the headers every API response carries. The API never
// serves HTML, so the content security policy denies everything.
func SecurityHeaders() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			next.ServeHTTP(w, r)
		})
	}
}

// Origin normalizes a site URL or an Origin header to scheme://host[:port].
// It returns "" for anything that is not an http(s) origin.
func Origin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// Origins normalizes a list of site URLs, dropping empty and invalid ones.
func Origins(urls ...string) []string {
	var out []string
	for _, u := range urls {
		if o := Origin(u); o != "" {
			out = append(out, o)
		}
	}
	return out
}

func isSafeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// CSRF protects mutating requests: they must carry X-NP-CSRF: 1 and an Origin
// (or, when the browser sent none, a Referer) that matches one of the allowed
// site origins. A cross-site form or fetch can set neither.
func CSRF(allowed ...string) Middleware {
	ok := map[string]bool{}
	for _, o := range Origins(allowed...) {
		ok[o] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isSafeMethod(r.Method) {
				next.ServeHTTP(w, r)
				return
			}
			if r.Header.Get(HeaderCSRF) != "1" {
				WriteProblem(w, r, Forbidden("Mutating requests must carry the header X-NP-CSRF: 1."))
				return
			}
			origin := r.Header.Get("Origin")
			if origin == "" {
				origin = r.Header.Get("Referer")
			}
			if o := Origin(origin); o == "" || !ok[o] {
				WriteProblem(w, r, Forbidden("The request origin is not one of the configured site URLs."))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CORSOptions configures CORS.
type CORSOptions struct {
	// Origins may send credentialed requests (the configured site URLs).
	Origins []string
	// AnyOriginRead lets any other origin read GET responses without
	// credentials (the public API is open data).
	AnyOriginRead bool
}

// CORS answers preflight requests and sets the response headers. Mount it
// around the whole prefix, including the catch-all OPTIONS route.
func CORS(o CORSOptions) Middleware {
	ok := map[string]bool{}
	for _, s := range Origins(o.Origins...) {
		ok[s] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			h := w.Header()
			if origin != "" {
				h.Add("Vary", "Origin")
				switch {
				case ok[Origin(origin)]:
					h.Set("Access-Control-Allow-Origin", origin)
					h.Set("Access-Control-Allow-Credentials", "true")
				case o.AnyOriginRead:
					h.Set("Access-Control-Allow-Origin", "*")
				}
				h.Set("Access-Control-Expose-Headers", "RateLimit-Limit, RateLimit-Remaining, RateLimit-Reset, Retry-After, ETag, X-Request-Id")
			}
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				if ok[Origin(origin)] {
					h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE")
					h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Last-Event-ID, "+HeaderCSRF)
				} else if o.AnyOriginRead {
					h.Set("Access-Control-Allow-Methods", "GET")
					h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Last-Event-ID")
				}
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
