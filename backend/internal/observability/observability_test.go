package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

func TestMetricsHandlerAccess(t *testing.T) {
	trusted, _ := platform.ParseTrustedProxies("10.0.0.0/8")
	h := MetricsHandler(NewMetricsRegistry(), "s3cret-token", trusted)

	tests := []struct {
		name   string
		remote string
		xff    string
		auth   string
		want   int
	}{
		{"loopback", "127.0.0.1:5000", "", "", 200},
		{"loopback v6", "[::1]:5000", "", "", 200},
		{"inside the trusted network", "10.0.0.9:5000", "", "", 200},
		{"public client directly", "203.0.113.5:5000", "", "", 404},
		{"public client through the trusted proxy", "10.0.0.9:5000", "203.0.113.5", "", 404},
		{"public client forging a loopback hop", "203.0.113.5:5000", "127.0.0.1", "", 404},
		{"public client through the proxy forging loopback", "10.0.0.9:5000", "127.0.0.1, 203.0.113.5", "", 404},
		{"public client with the token", "203.0.113.5:5000", "", "Bearer s3cret-token", 200},
		{"public client with a wrong token", "203.0.113.5:5000", "", "Bearer nope", 404},
		{"token without scheme", "203.0.113.5:5000", "", "s3cret-token", 404},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			r.RemoteAddr = tc.remote
			if tc.xff != "" {
				r.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.auth != "" {
				r.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d", w.Code, tc.want)
			}
			if tc.want == 200 && !strings.Contains(w.Body.String(), "go_goroutines") {
				t.Fatal("metrics body missing")
			}
		})
	}

	// Without a configured token an empty bearer must not open the endpoint.
	open := MetricsHandler(NewMetricsRegistry(), "", trusted)
	r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	r.RemoteAddr = "203.0.113.5:5000"
	r.Header.Set("Authorization", "Bearer ")
	w := httptest.NewRecorder()
	open.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("empty token accepted: %d", w.Code)
	}
}

func TestReadyz(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	ok := ReadyCheck{Name: "postgres", Check: func(context.Context) error { return nil }}
	down := ReadyCheck{Name: "nats", Check: func(context.Context) error { return errors.New("dial tcp 10.1.2.3:4222: refused") }}

	w := httptest.NewRecorder()
	Readyz(logger, ok)(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != 200 {
		t.Fatalf("ready: status %d", w.Code)
	}

	w = httptest.NewRecorder()
	Readyz(logger, ok, down)(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != 503 {
		t.Fatalf("not ready: status %d", w.Code)
	}
	var body struct {
		Status string
		Checks map[string]string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "not_ready" || body.Checks["postgres"] != "ok" || body.Checks["nats"] != "failing" {
		t.Fatalf("unexpected body %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "10.1.2.3") {
		t.Fatal("internal error detail leaked into the response")
	}
}

func TestMiddlewareRequestIDAndRecovery(t *testing.T) {
	var logs bytes.Buffer
	logger := platform.NewLogger(&logs, slog.LevelDebug)
	trusted, _ := platform.ParseTrustedProxies("10.0.0.0/8")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ok/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(platform.RequestID(r.Context())))
	})
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) { panic("boom") })
	h := Middleware(logger, NewHTTPMetrics(NewMetricsRegistry()), trusted)(mux)

	// An untrusted caller cannot choose the request ID.
	r := httptest.NewRequest(http.MethodGet, "/ok/1", nil)
	r.RemoteAddr = "203.0.113.5:1"
	r.Header.Set(HeaderRequestID, "attacker-chosen-id")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	id := w.Header().Get(HeaderRequestID)
	if id == "" || id == "attacker-chosen-id" || w.Body.String() != id {
		t.Fatalf("request id %q, body %q", id, w.Body.String())
	}
	if !strings.Contains(logs.String(), `"route":"GET /ok/{id}"`) || !strings.Contains(logs.String(), `"request_id":"`+id+`"`) {
		t.Fatalf("access log incomplete: %s", logs.String())
	}

	// A trusted proxy may pass one on.
	r = httptest.NewRequest(http.MethodGet, "/ok/1", nil)
	r.RemoteAddr = "10.0.0.9:1"
	r.Header.Set(HeaderRequestID, "proxy-request-0001")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Header().Get(HeaderRequestID) != "proxy-request-0001" {
		t.Fatalf("trusted request id not kept: %q", w.Header().Get(HeaderRequestID))
	}

	logs.Reset()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if w.Code != 500 || !strings.Contains(logs.String(), "panic in handler") {
		t.Fatalf("panic not recovered: %d %s", w.Code, logs.String())
	}
	if strings.Contains(w.Body.String(), "boom") {
		t.Fatal("panic value leaked to the client")
	}
}

func TestHealthRegistry(t *testing.T) {
	reg := health.NewRegistry(nil)
	if health.Worst(reg.Snapshot(context.Background())) != health.StateOK {
		t.Fatal("empty registry should be ok")
	}
	reg.Register("b", func(context.Context) health.Status {
		return health.Status{State: health.StateDegraded, Detail: "slow", Metrics: map[string]float64{"lag": 3}}
	})
	reg.Register("a", func(context.Context) health.Status { return health.Status{State: health.StateOK} })
	reg.Register("c", func(context.Context) health.Status { panic("bug") })
	reg.Register("d", func(context.Context) health.Status { return health.Status{} })

	snap := reg.Snapshot(context.Background())
	if len(snap) != 4 || snap[0].Name != "a" || snap[1].Name != "b" || snap[2].Name != "c" || snap[3].Name != "d" {
		t.Fatalf("unexpected snapshot %+v", snap)
	}
	if snap[1].Detail != "slow" || snap[1].Metrics["lag"] != 3 || snap[1].CheckedAt.IsZero() {
		t.Fatalf("status not passed through: %+v", snap[1])
	}
	if snap[2].State != health.StateFailing || snap[3].State != health.StateUnknown {
		t.Fatalf("panic or empty state not handled: %+v %+v", snap[2], snap[3])
	}
	if health.Worst(snap) != health.StateFailing {
		t.Fatal("worst state should be failing")
	}
	reg.Unregister("c")
	if health.Worst(reg.Snapshot(context.Background())) != health.StateDegraded {
		t.Fatal("worst state should be degraded")
	}

	w := httptest.NewRecorder()
	HealthHandler(reg)(w, httptest.NewRequest(http.MethodGet, "/health", nil))
	if !strings.Contains(w.Body.String(), `"state":"degraded"`) {
		t.Fatalf("unexpected body %s", w.Body.String())
	}
}
