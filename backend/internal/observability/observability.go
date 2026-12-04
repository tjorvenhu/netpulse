// Package observability provides the operational surface of the server:
// liveness and readiness probes, Prometheus metrics, request logging with
// request IDs and optional OpenTelemetry tracing.
package observability

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// HeaderRequestID carries the request ID in both directions.
const HeaderRequestID = "X-Request-Id"

// NewMetricsRegistry returns a Prometheus registry with the Go runtime and
// process collectors. Every package registers its own metrics on it.
func NewMetricsRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return reg
}

// Healthz is the liveness probe: the process is up and serving.
func Healthz() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
	}
}

// ReadyCheck is one dependency the server needs before it takes traffic.
type ReadyCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

// Readyz is the readiness probe. It answers 200 only when every check passes.
// The body lists each check without internal detail (the error text stays in
// the log).
func Readyz(logger *slog.Logger, checks ...ReadyCheck) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		type result struct {
			name string
			err  error
		}
		results := make(chan result, len(checks))
		for _, c := range checks {
			go func(c ReadyCheck) { results <- result{c.Name, c.Check(ctx)} }(c)
		}
		body := map[string]string{}
		ready := true
		for range checks {
			res := <-results
			if res.err != nil {
				ready = false
				body[res.name] = "failing"
				logger.WarnContext(r.Context(), "readiness check failed", "check", res.name, "error", res.err)
			} else {
				body[res.name] = "ok"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		status := "ready"
		if !ready {
			status = "not_ready"
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "checks": body})
	}
}

// MetricsHandler serves the Prometheus exposition. It answers only when the
// caller is on loopback or inside a trusted proxy network (a request that a
// trusted proxy merely forwards for someone else does not count), or presents
// the bearer token. Everyone else gets 404, so the endpoint is not advertised.
func MetricsHandler(reg *prometheus.Registry, token string, trusted platform.TrustedProxies) http.Handler {
	inner := promhttp.HandlerFor(reg, promhttp.HandlerOpts{})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !metricsAllowed(r, token, trusted) {
			http.NotFound(w, r)
			return
		}
		inner.ServeHTTP(w, r)
	})
}

func metricsAllowed(r *http.Request, token string, trusted platform.TrustedProxies) bool {
	if token != "" {
		if got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok &&
			subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1 {
			return true
		}
	}
	client := platform.ClientIP(r, trusted)
	if !client.IsValid() {
		return false
	}
	return client.IsLoopback() || trusted.Contains(client)
}

// HealthHandler serves the registry as JSON. It is meant to be mounted behind
// authentication by the admin API.
func HealthHandler(reg *health.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		snap := reg.Snapshot(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"state": health.Worst(snap), "components": snap})
	}
}

// HTTPMetrics are the request metrics recorded by Middleware.
type HTTPMetrics struct {
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewHTTPMetrics registers the HTTP metrics.
func NewHTTPMetrics(reg prometheus.Registerer) *HTTPMetrics {
	m := &HTTPMetrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_http_requests_total", Help: "HTTP requests by route, method and status code.",
		}, []string{"route", "method", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "netpulse_http_request_duration_seconds", Help: "HTTP request duration by route and method.",
			Buckets: []float64{.002, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}, []string{"route", "method"}),
	}
	reg.MustRegister(m.requests, m.duration)
	return m
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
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
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)

func newRequestID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Middleware wraps the root handler: it assigns a request ID (an incoming one
// is kept only when it comes through a trusted proxy), recovers panics, logs
// one line per request, records metrics and opens a trace span.
func Middleware(logger *slog.Logger, metrics *HTTPMetrics, trusted platform.TrustedProxies) func(http.Handler) http.Handler {
	tracer := otel.Tracer("netpulse/http")
	propagator := propagation.TraceContext{}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			id := ""
			if peer := platform.ClientIPFrom(r.RemoteAddr, nil, platform.TrustedProxies{}); peer.IsValid() && (trusted.Contains(peer) || peer.IsLoopback()) {
				if in := r.Header.Get(HeaderRequestID); requestIDPattern.MatchString(in) {
					id = in
				}
			}
			if id == "" {
				id = newRequestID()
			}
			ctx := platform.WithRequestID(r.Context(), id)
			ctx = propagator.Extract(ctx, propagation.HeaderCarrier(r.Header))
			ctx, span := tracer.Start(ctx, r.Method, trace.WithSpanKind(trace.SpanKindServer))
			defer span.End()
			r = r.WithContext(ctx)
			w.Header().Set(HeaderRequestID, id)
			sw := &statusWriter{ResponseWriter: w}

			defer func() {
				if rec := recover(); rec != nil {
					if rec == http.ErrAbortHandler {
						panic(rec)
					}
					logger.ErrorContext(ctx, "panic in handler", "panic", fmt.Sprint(rec), "stack", string(debug.Stack()))
					if sw.status == 0 {
						http.Error(sw, `{"code":"internal","message":"internal error"}`, http.StatusInternalServerError)
					}
				}
				status := sw.status
				if status == 0 {
					status = http.StatusOK
				}
				route := r.Pattern
				if route == "" {
					route = "unmatched"
				}
				elapsed := time.Since(start)
				if metrics != nil {
					metrics.requests.WithLabelValues(route, r.Method, strconv.Itoa(status)).Inc()
					metrics.duration.WithLabelValues(route, r.Method).Observe(elapsed.Seconds())
				}
				span.SetName(route)
				span.SetAttributes(attribute.Int("http.response.status_code", status), attribute.String("http.request.method", r.Method))
				if status >= 500 {
					span.SetStatus(codes.Error, http.StatusText(status))
				}
				level := slog.LevelInfo
				if strings.HasSuffix(route, "/healthz") || strings.HasSuffix(route, "/readyz") || strings.HasSuffix(route, "/metrics") {
					level = slog.LevelDebug
				}
				logger.Log(ctx, level, "http request", "method", r.Method, "path", r.URL.Path, "route", route,
					"status", status, "duration_ms", float64(elapsed.Microseconds())/1000, "bytes", sw.bytes)
			}()
			next.ServeHTTP(sw, r)
		})
	}
}

// SetupTracing enables OpenTelemetry tracing when endpoint (the value of
// OTEL_EXPORTER_OTLP_ENDPOINT) is set. The exporter reads its own settings
// from the standard OTEL_* variables. The returned function flushes and stops
// the exporter. Without an endpoint tracing stays a no-op.
func SetupTracing(ctx context.Context, endpoint, service, version string) (shutdown func(context.Context) error, err error) {
	if endpoint == "" {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("tracing: exporter: %w", err)
	}
	res := resource.NewSchemaless(attribute.String("service.name", service), attribute.String("service.version", version))
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(res))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	return provider.Shutdown, nil
}
