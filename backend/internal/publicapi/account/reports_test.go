package account

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestReportStored(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	c := e.anonymous()

	out := data(c.must(201, "POST", "/reports", map[string]any{"kind": "opt_out", "contact": "  noc@optout.example ",
		"subject": " 203.0.113.0/24 ", "message": "Please stop measuring us.\n\tThanks, the NOC"}))
	id, _ := out["id"].(string)
	if len(out) != 2 || id == "" || out["status"] != "open" {
		t.Fatalf("receipt: %v", out)
	}
	var kind, status, contact, subject, message string
	if err := e.pool.QueryRow(ctx, `SELECT kind, status, contact, subject, message FROM abuse_reports WHERE id = $1`, id).Scan(
		&kind, &status, &contact, &subject, &message); err != nil {
		t.Fatal(err)
	}
	if kind != "opt_out" || status != "open" || contact != "noc@optout.example" || subject != "203.0.113.0/24" || message != "Please stop measuring us.\n\tThanks, the NOC" {
		t.Fatalf("stored report: %q %q %q %q %q", kind, status, contact, subject, message)
	}

	// The audit row names kind and subject, never who wrote or what.
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'report.create' AND entity_type = 'abuse_report' AND entity_id = $1
		AND actor_type = 'system' AND host(ip) = '198.51.100.77' AND details = '{"kind": "opt_out", "subject": "203.0.113.0/24"}'::jsonb`, id); n != 1 {
		t.Fatalf("audit row of the report: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs t WHERE t::text LIKE '%optout.example%' OR t::text LIKE '%stop measuring%' OR t::text LIKE '%NOC%'`); n != 0 {
		t.Fatal("the audit log contains the contact or the message")
	}

	// A signed-in reporter is the actor of the audit row. A subject alone is enough.
	userID := e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")
	a.addr = "198.51.100.78:4000"
	out = data(a.must(201, "POST", "/reports", map[string]any{"kind": "abuse", "subject": "node DE-FRA-RES-001"}))
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'report.create' AND entity_id = $1 AND actor_type = 'user' AND actor_id = $2`, out["id"], userID); n != 1 {
		t.Fatalf("audit row of the signed-in report: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM abuse_reports`); n != 2 {
		t.Fatalf("stored reports: %d", n)
	}
}

func TestReportValidation(t *testing.T) {
	e := newEnv(t, nil)
	report := func(extra map[string]any) map[string]any {
		m := map[string]any{"kind": "abuse", "contact": "x@example.net", "subject": "example.net", "message": "m"}
		for k, v := range extra {
			if v == nil {
				delete(m, k)
			} else {
				m[k] = v
			}
		}
		return m
	}
	cases := []struct {
		name   string
		body   any
		status int
		fields string
	}{
		{"unknown kind", report(map[string]any{"kind": "spam"}), 400, "kind"},
		{"no kind", report(map[string]any{"kind": nil}), 400, "kind"},
		{"contact too long", report(map[string]any{"contact": strings.Repeat("c", 201)}), 400, "contact"},
		{"contact with line break", report(map[string]any{"contact": "a@example.net\nBcc: x"}), 400, "contact"},
		{"subject too long", report(map[string]any{"subject": strings.Repeat("s", 301)}), 400, "subject"},
		{"subject with control character", report(map[string]any{"subject": "host\u0000name"}), 400, "subject"},
		{"message too long", report(map[string]any{"message": strings.Repeat("m", 5001)}), 400, "message"},
		{"message with NUL", report(map[string]any{"message": "a\u0000b"}), 400, "message"},
		{"nothing said", report(map[string]any{"subject": " ", "message": nil}), 400, "message"},
		{"several", report(map[string]any{"kind": "x", "contact": strings.Repeat("c", 201), "subject": "a\tb"}), 400, "kind,contact,subject"},
		{"not json", `kind=abuse`, 400, ""},
		{"wrong type", `{"kind":"abuse","message":5}`, 400, ""},
		// Lengths count characters, not bytes.
		{"limits in umlauts", report(map[string]any{"contact": strings.Repeat("ä", 200), "subject": strings.Repeat("ö", 300), "message": strings.Repeat("ü", 5000)}), 201, ""},
		{"no contact", report(map[string]any{"contact": nil}), 201, ""},
		{"every kind: data_removal", report(map[string]any{"kind": "data_removal"}), 201, ""},
		{"every kind: other", report(map[string]any{"kind": "other"}), 201, ""},
	}
	stored := 0
	for i, tc := range cases {
		c := e.anonymous()
		c.addr = fmt.Sprintf("203.0.113.%d:4000", i+1)
		rec, body := c.do("POST", "/reports", tc.body)
		if rec.Code != tc.status || (tc.status == 400 && (problemCode(body) != "validation" || problemFields(body) != tc.fields)) {
			t.Errorf("%s: %d %v", tc.name, rec.Code, body)
		}
		if tc.status == 201 {
			stored++
		}
	}
	if n := e.count(`SELECT count(*) FROM abuse_reports`); n != stored {
		t.Fatalf("stored reports: %d, want %d", n, stored)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'report.create'`); n != stored {
		t.Fatalf("audit rows: %d, want %d", n, stored)
	}
}

func TestReportRateLimit(t *testing.T) {
	e := newEnv(t, nil)
	body := map[string]any{"kind": "other", "message": "hello"}
	c := e.anonymous()
	for i := 1; i <= reportsPerHour; i++ {
		rec, _ := c.do("POST", "/reports", body)
		if rec.Code != 201 || rec.Header().Get("RateLimit-Limit") != "5" || rec.Header().Get("RateLimit-Remaining") != fmt.Sprint(reportsPerHour-i) {
			t.Fatalf("report %d: %d %v", i, rec.Code, rec.Header())
		}
	}
	rec, out := c.do("POST", "/reports", body)
	if rec.Code != 429 || problemCode(out) != "rate_limited" || rec.Header().Get("Retry-After") != "3600" || out["retry_after_sec"] != float64(3600) {
		t.Fatalf("sixth report: %d %v %v", rec.Code, out, rec.Header())
	}
	// Refused requests count nothing in, valid or not.
	if rec, _ := c.do("POST", "/reports", `{"kind":"nonsense"}`); rec.Code != 429 {
		t.Fatalf("invalid report over the limit: %d", rec.Code)
	}
	if n := e.count(`SELECT count(*) FROM abuse_reports`); n != reportsPerHour {
		t.Fatalf("stored reports: %d", n)
	}

	// The budget belongs to the address: another one is free, and an IPv6
	// subscriber is its /64.
	other := e.anonymous()
	other.addr = "198.51.100.200:4000"
	other.must(201, "POST", "/reports", body)
	v6 := e.anonymous()
	for i := 0; i < reportsPerHour; i++ {
		v6.addr = fmt.Sprintf("[2001:db8:1:2::%x]:4000", i+1)
		v6.must(201, "POST", "/reports", body)
	}
	v6.addr = "[2001:db8:1:2:ffff::1]:4000"
	v6.must(429, "POST", "/reports", body)
	v6.addr = "[2001:db8:1:3::1]:4000"
	v6.must(201, "POST", "/reports", body)

	e.clock.Add(59 * time.Minute)
	c.must(429, "POST", "/reports", body)
	e.clock.Add(2 * time.Minute)
	c.must(201, "POST", "/reports", body)
}
