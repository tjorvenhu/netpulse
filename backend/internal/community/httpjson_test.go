package community

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTimesAreAnsweredInUTC(t *testing.T) {
	zone := time.FixedZone("test", 5*3600+1800)
	local := time.Date(2026, 6, 1, 17, 30, 0, 0, zone)
	type inner struct {
		At  time.Time
		Ptr *time.Time
	}
	type outer struct {
		One   inner
		Many  []inner
		Ref   *inner
		Map   map[string]any
		Typed map[string]time.Time
		Raw   json.RawMessage
		Names []string
		Nil   *time.Time
		priv  time.Time
	}
	p := local
	v := outer{
		One: inner{local, &p}, Many: []inner{{local, nil}}, Ref: &inner{At: local},
		Map:   map[string]any{"t": local, "nested": []inner{{At: local}}, "n": 3},
		Typed: map[string]time.Time{"x": local},
		Raw:   json.RawMessage(`{"a":1}`), Names: []string{"a"}, priv: local,
	}
	for _, in := range []any{v, &v, []outer{v}, map[string]any{"v": v}} {
		raw, err := json.Marshal(utc(in))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "+05:30") || strings.Count(string(raw), "2026-06-01T12:00:00Z") != 7 {
			t.Errorf("%T: %s", in, raw)
		}
	}
	if utc(nil) != nil {
		t.Error("utc(nil) is not nil")
	}
}

func TestProblemFormat(t *testing.T) {
	rec := httptest.NewRecorder()
	writeProblem(rec, http.StatusBadRequest, "validation", "The change is not valid.", fieldError{"handle", "A handle is required."})
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("content type %q", ct)
	}
	var p map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p["type"] != "about:blank" || p["title"] != "The request is not valid" || p["status"] != float64(400) || p["code"] != "validation" ||
		p["detail"] != "The change is not valid." || len(p["errors"].([]any)) != 1 {
		t.Errorf("problem: %v", p)
	}
	for code, title := range problemTitles {
		if title == "" || strings.ContainsAny(title, "!–—") {
			t.Errorf("title of %s: %q", code, title)
		}
	}
}

func TestPublicResponsesAreCachedWithETag(t *testing.T) {
	w := newWorld(t, func(d *Deps) { d.Options.PublicCacheTTL = 30 * time.Second })
	u := w.user("alice", 400*day)
	w.node(nodeSpec{Owner: u, Country: "DE", City: "Berlin", ASN: 3320, Since: 100 * day, UptimeDays: 30})
	w.recompute()
	first := w.call("GET", "/api/v1/community/coverage-map", nil).want(200)
	etag := first.Header.Get("ETag")
	if etag == "" || !strings.Contains(first.Header.Get("Cache-Control"), "public") || !strings.Contains(first.Header.Get("Cache-Control"), "max-age=30") {
		t.Fatalf("headers: %v", first.Header)
	}
	if r := w.call("GET", "/api/v1/community/coverage-map", nil, header("If-None-Match", etag)); r.Status != http.StatusNotModified || len(r.Body) != 0 {
		t.Errorf("conditional request: status %d, %d bytes", r.Status, len(r.Body))
	}
	// Inside the TTL the stored answer is served, also after the data changed.
	w.node(nodeSpec{Country: "FR", City: "Paris", ASN: 3215})
	w.clock.Advance(10 * time.Second)
	if again := w.call("GET", "/api/v1/community/coverage-map", nil).want(200); string(again.Body) != string(first.Body) {
		t.Error("the cached answer changed inside its lifetime")
	}
	// A recomputation empties the cache.
	w.touch()
	w.recompute()
	if fresh := w.call("GET", "/api/v1/community/coverage-map", nil).want(200); fresh.Header.Get("ETag") == etag {
		t.Error("the answer did not change after a recomputation")
	}
	// A signed-in caller gets a personal, uncached map.
	personal := w.call("GET", "/api/v1/community/coverage-map", nil, asUser(u)).want(200)
	if cc := personal.Header.Get("Cache-Control"); strings.Contains(cc, "public") {
		t.Errorf("personal coverage map is publicly cacheable: %q", cc)
	}
}
