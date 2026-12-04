package publicapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

var pathParam = regexp.MustCompile(`\{([a-z_]+)\}`)

// scanValues returns the fixture values a path parameter is replaced with.
// ok is false for a parameter the scan knows no values for.
func (e *env) scanValues(route httpx.Route, param string) (values []string, ok bool) {
	p := strings.TrimPrefix(route.Path, Prefix)
	var slugs []string
	for _, t := range e.world.Targets {
		slugs = append(slugs, t.Slug)
	}
	switch {
	case param == "metric":
		return timeseriesMetrics, true
	case param == "code":
		return []string{"DE", "FR", "US", "JP", "BR", "ZZ", "de"}, true
	case param == "asn":
		seen := map[int64]bool{}
		for _, n := range e.world.Nodes {
			if !seen[n.ASN] {
				seen[n.ASN] = true
				values = append(values, fmt.Sprint(n.ASN))
			}
		}
		return append(values, "13335", "AS19281", "64500"), true
	case param == "slug" && strings.HasPrefix(p, "/organizations/"):
		return []string{publicOrgSlug, privateOrgSlug, "missing"}, true
	case param == "slug" && strings.HasPrefix(p, "/ixps/"):
		return []string{e.ixpSlug, "example-dc-ashburn", "missing"}, true
	case param == "slug":
		return append(slugs, "example-ix-rs1", "missing"), true
	case param == "id" && strings.HasPrefix(p, "/incidents/"):
		for _, i := range e.world.Incidents {
			values = append(values, i.ID.String(), i.PublicID)
		}
		return append(values, "missing"), true
	case param == "id":
		// Routes of other packages: try what a curious caller would try.
		for _, n := range e.world.Nodes[:4] {
			values = append(values, n.ID.String(), n.PublicID)
		}
		for _, o := range e.world.Owners {
			values = append(values, o.ID.String())
		}
		return values, true
	}
	return nil, false
}

// scanQueries returns the query strings a route is called with.
func (e *env) scanQueries(route httpx.Route) []string {
	past := url.QueryEscape(e.now.Add(-time.Minute).Format(time.RFC3339))
	switch p := strings.TrimPrefix(route.Path, Prefix); p {
	case "/globe":
		return []string{"", "layers=nodes", "layers=nodes,anchors,incidents", "layers=links,facilities,countries,bgp"}
	case "/measurements":
		return []string{"", "group_by=country", "group_by=country,asn&metric=nodes,asns,latency_p95,measurements&sort=-nodes",
			"group_by=target,type,ip_version&limit=500", "group_by=time,target&range=1h", "group_by=time&range=6h&country=DE",
			"group_by=asn&asn=3320,28573", "group_by=country&target=quad9-dns&range=7d"}
	case "/timeseries/{metric}":
		return []string{"", "country=DE", "country=BR", "asn=3320", "target=quad9-dns,google-dns&range=1h", "category=cloud&range=7d", "ip_version=6&type=dns"}
	case "/incidents":
		return []string{"", "status=investigating", "country=DE", "severity=minor&limit=2"}
	case "/networks":
		return []string{"", "q=tele", "q=AS3320", "limit=3"}
	case "/replay":
		return []string{"at=" + past, "at=" + url.QueryEscape(e.now.Add(-25*time.Hour).Format(time.RFC3339))}
	case "/routing/events":
		return []string{"", "kind=origin_change", "asn=19281"}
	case "/routing/stats":
		return []string{"", "range=1h"}
	case "/latency-matrix":
		return []string{"", "range=1h&type=http"}
	}
	return []string{""}
}

// scanTargets expands a route into the URLs the scan requests.
func (e *env) scanTargets(t *testing.T, route httpx.Route) []string {
	t.Helper()
	paths := []string{route.Path}
	for _, m := range pathParam.FindAllStringSubmatch(route.Path, -1) {
		values, ok := e.scanValues(route, m[1])
		if !ok {
			t.Errorf("%s %s: the privacy scan has no fixture values for the path parameter {%s}. Add them to scanValues.", route.Method, route.Path, m[1])
			return nil
		}
		var next []string
		for _, p := range paths {
			for _, v := range values {
				next = append(next, strings.Replace(p, m[0], url.PathEscape(v), 1))
			}
		}
		paths = next
	}
	var out []string
	for _, p := range paths {
		for _, q := range e.scanQueries(route) {
			if q != "" {
				out = append(out, p+"?"+q)
			} else {
				out = append(out, p)
			}
		}
	}
	return out
}

// leaks lists the private fixture values found in body.
func (e *env) leaks(body string) []string {
	var out []string
	secrets := append(e.world.Secrets(), testworld.Secret{Kind: "private organization", Value: privateOrgName},
		testworld.Secret{Kind: "private organization", Value: privateOrgSlug})
	for _, s := range secrets {
		if at := strings.Index(body, s.Value); at >= 0 {
			out = append(out, fmt.Sprintf("%s %q: ...%s...", s.Kind, s.Value, body[max(0, at-80):min(len(body), at+len(s.Value)+80)]))
		}
	}
	return out
}

func assertNoSecrets(t *testing.T, e *env, what, body string) {
	t.Helper()
	for _, l := range e.leaks(body) {
		t.Errorf("%s leaks %s", what, l)
	}
}

// TestPrivacyScan requests every GET route the API mounts, with fixture
// values for path parameters and with several query and Accept variants, and
// asserts that no response contains a private value of the fixture. It walks
// the mounted routes, so a new route is scanned without a change here, and a
// new path parameter the scan knows no values for fails the test.
func testPrivacyScan(t *testing.T, e *env) {
	user, err := e.auth.CreateUser(context.Background(), e.pool, auth.CreateUserInput{Email: "scan@example.com", Password: "a good password",
		Role: auth.RoleContributor, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	key, err := e.auth.CreateAPIKey(context.Background(), e.pool, auth.CreateAPIKeyInput{UserID: &user, Name: "scan",
		Scopes: []string{auth.KeyScopeRead, auth.KeyScopeExplore}, RateLimitPerMin: 6000})
	if err != nil {
		t.Fatal(err)
	}
	a, h := e.api(t, func(d *Deps) { d.Auth = e.auth; d.Coverage = fakeScorer{} })
	if n := len(e.world.Secrets()); n < 100 {
		t.Fatalf("the fixture names only %d private values: the scan would prove nothing", n)
	}
	// The scan itself must be able to fail.
	for _, n := range e.world.Nodes[:3] {
		for _, v := range []string{n.IPv4, n.ID.String(), n.Name, fmt.Sprintf("%.4f", n.Lat), n.Owner.Email} {
			if len(e.leaks(`{"value":"`+v+`"}`)) == 0 {
				t.Fatalf("the scan does not notice %q in a response", v)
			}
		}
	}

	var scanned, ok200, anonymous int
	status := map[string]int{}
	for _, route := range a.Routes() {
		if route.Method != http.MethodGet {
			continue
		}
		scanned++
		if route.Auth == httpx.AuthNone {
			anonymous++
		}
		for _, target := range e.scanTargets(t, route) {
			variants := [][]string{nil, {"Authorization", "Bearer " + key.Key}}
			if strings.HasSuffix(route.Path, "/measurements") {
				variants = append(variants, []string{"Accept", "text/csv"}, []string{"Accept", "text/csv", "Authorization", "Bearer " + key.Key})
			}
			for _, headers := range variants {
				var body string
				var code int
				if route.Produces == "text/event-stream" {
					code, body = readStream(h, target, 700*time.Millisecond)
				} else {
					rec := request(h, target, headers...)
					code, body = rec.Code, rec.Body.String()
				}
				what := fmt.Sprintf("GET %s %v (%d)", target, headers, code)
				if code >= 500 {
					t.Errorf("%s: server error: %s", what, body)
				}
				if code == http.StatusOK {
					ok200++
					status[route.Path]++
				}
				assertNoSecrets(t, e, what, body)
			}
		}
	}
	// The scan must have seen real data, or it proves nothing.
	if scanned < 30 || anonymous < 28 {
		t.Errorf("scanned %d GET routes (%d anonymous): the data routes are missing", scanned, anonymous)
	}
	for _, route := range a.Routes() {
		if route.Method == http.MethodGet && route.Auth == httpx.AuthNone && status[route.Path] == 0 {
			t.Errorf("GET %s never answered 200 in the scan: its payload was not checked", route.Path)
		}
	}
	t.Logf("privacy scan: %d GET routes, %d responses with status 200", scanned, ok200)

	// The stream events the pollers derive, from a watermark before the
	// fixture so that every incident and routing event becomes an event.
	events := 0
	types := map[string]int{}
	for _, p := range a.pollers(e.now.Add(-72 * time.Hour)) {
		list, err := p.fn(context.Background())
		if err != nil {
			t.Fatalf("poller %s: %v", p.name, err)
		}
		for _, ev := range list {
			events++
			types[ev.Type]++
			if ev.Internal {
				t.Errorf("poller %s produced an internal event on the public stream", p.name)
			}
			assertNoSecrets(t, e, "stream event "+ev.Type, string(ev.Data))
		}
	}
	for _, typ := range []string{eventStats, eventCellActivity, eventIncident, eventRouting} {
		if types[typ] == 0 {
			t.Errorf("no %s event was produced: the scan did not cover it (%v)", typ, types)
		}
	}
	t.Logf("privacy scan: %d stream events %v", events, types)
}

// readStream opens an SSE route and returns what arrived within d.
func readStream(h http.Handler, target string, d time.Duration) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
	req.RemoteAddr = "203.0.113.77:40000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}
