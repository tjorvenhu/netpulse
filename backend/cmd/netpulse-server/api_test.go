package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// TestServerServesAPIs checks that the role api mounts the public and the
// admin API on the real server: a public route answers, an admin route wants
// a session, and the first administrator is created from the environment.
func TestServerServesAPIs(t *testing.T) {
	s := startServer(t, map[string]string{
		"NETPULSE_ROLES":           "api",
		"NETPULSE_ADMIN_URL":       "https://admin.netpulse.test",
		"NETPULSE_BOOTSTRAP_EMAIL": "root@netpulse.test",
	})

	status, header, body := get(t, s.base+"/api/v1/meta")
	if status != 200 || !strings.HasPrefix(header.Get("Content-Type"), "application/json") {
		t.Fatalf("GET /api/v1/meta: %d %s", status, body)
	}
	var meta struct {
		Data struct {
			Urls map[string]any `json:"urls"`
		} `json:"data"`
		Meta map[string]any `json:"meta"`
	}
	if err := json.Unmarshal([]byte(body), &meta); err != nil || meta.Meta["generated_at"] == nil {
		t.Fatalf("GET /api/v1/meta is not an envelope: %v %s", err, body)
	}
	if !strings.Contains(body, "https://netpulse.test") {
		t.Fatalf("GET /api/v1/meta does not name the configured site: %s", body)
	}

	if status, _, body := get(t, s.base+"/api/v1/openapi.json"); status != 200 || !strings.Contains(body, `"openapi":"3.1.0"`) {
		t.Fatalf("GET /api/v1/openapi.json: %d %.200s", status, body)
	}
	if status, header, body := get(t, s.base+"/api/v1/no-such-route"); status != 404 || !strings.HasPrefix(header.Get("Content-Type"), "application/problem+json") {
		t.Fatalf("unknown public route: %d %s", status, body)
	}

	for _, path := range []string{"/api/admin/v1/overview", "/api/admin/v1/system/health", "/api/admin/v1/nodes", "/api/admin/v1/session"} {
		status, header, body := get(t, s.base+path)
		if status != http.StatusUnauthorized || !strings.Contains(body, `"code":"unauthenticated"`) ||
			!strings.HasPrefix(header.Get("Content-Type"), "application/problem+json") {
			t.Fatalf("GET %s without a session: %d %s", path, status, body)
		}
	}

	// Community routes run behind the same session middleware.
	if status, _, body := get(t, s.base+"/api/v1/community"); status != 200 || !strings.Contains(body, `"totals"`) {
		t.Fatalf("GET /api/v1/community: %d %.300s", status, body)
	}
	if status, _, body := get(t, s.base+"/api/v1/community/achievements"); status != 200 || !strings.Contains(body, "founding_contributor") {
		t.Fatalf("GET /api/v1/community/achievements: %d %.300s", status, body)
	}
	for _, path := range []string{"/api/v1/me/contributor", "/api/admin/v1/community/stats"} {
		if status, _, body := get(t, s.base+path); status != http.StatusUnauthorized {
			t.Fatalf("GET %s without a session: %d %.300s", path, status, body)
		}
	}

	// A login from a foreign origin is refused before it is checked.
	req, _ := http.NewRequest("POST", s.base+"/api/admin/v1/auth/login", strings.NewReader(`{"email":"root@netpulse.test","password":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-NP-CSRF", "1")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("login from a foreign origin: %d", resp.StatusCode)
	}

	if logs := s.logs.String(); !strings.Contains(logs, "first administrator created") || !strings.Contains(logs, "root@netpulse.test") {
		t.Fatalf("the first administrator was not created from NETPULSE_BOOTSTRAP_EMAIL:\n%s", logs)
	}
}

func TestAPIAdapters(t *testing.T) {
	got := trustedPrefixes(" 10.0.0.0/8, 192.0.2.7 ,::ffff:198.51.100.1, 2001:db8::/32,")
	want := []string{"10.0.0.0/8", "192.0.2.7/32", "198.51.100.1/32", "2001:db8::/32"}
	if len(got) != len(want) {
		t.Fatalf("trusted proxies: %v", got)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Fatalf("trusted proxy %d: %s, want %s", i, got[i], want[i])
		}
	}

	reg := health.NewRegistry(nil)
	reg.Register("nats", func(context.Context) health.Status {
		return health.Status{State: health.StateFailing, Detail: "NATS JetStream does not answer"}
	})
	reg.Register("ingest", func(context.Context) health.Status {
		return health.Status{State: health.StateDegraded, Metrics: map[string]float64{"lag_sec": 42}}
	})
	reg.Register("geoip", func(context.Context) health.Status { return health.Status{State: health.StateOK} })
	components, err := healthSource{func(ctx context.Context) ([]health.Status, error) { return reg.Snapshot(ctx), nil }}.Components(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, c := range components {
		states[c.ID] = c.State
		if c.Name == "" || c.Metrics == nil || c.CheckedAt.IsZero() {
			t.Fatalf("component %+v", c)
		}
	}
	if states["nats"] != "outage" || states["ingest"] != "degraded" || states["geoip"] != "operational" {
		t.Fatalf("states %v", states)
	}
}
