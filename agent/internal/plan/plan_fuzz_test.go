package plan_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/all"
	"github.com/tjorvenhu/netpulse/agent/internal/plan"
	"github.com/tjorvenhu/netpulse/protocol"
)

const fuzzNode = "0192f0c0-0000-7000-8000-000000000001"

var fuzzNow = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

// fuzzPlan is a plan as the controller sends it, with a task of every
// built-in type and one-off jobs.
func fuzzPlan() []byte {
	task := func(id string, typ protocol.MeasurementType, host string, port int, params string, interval int) protocol.Task {
		return protocol.Task{ID: id, Type: typ, ConfigVersion: 1, Target: protocol.Target{ID: "tg-" + id, Host: host, Port: port, Category: "service"},
			Params: json.RawMessage(params), IntervalSec: interval, JitterSec: 5, TimeoutMs: 5000, Priority: 60, Bucket: "regional"}
	}
	p := protocol.Plan{
		Version: "pv-0193", NodeID: fuzzNode, IssuedAt: fuzzNow.Add(-time.Minute), ExpiresAt: fuzzNow.Add(2 * time.Hour),
		Tasks: []protocol.Task{
			task("t-ping", protocol.TypePing, "192.0.2.10", 0, `{"count":3,"interval_ms":200}`, 60),
			task("t-dns", protocol.TypeDNS, "1.1.1.1", 53, `{"qname":"www.example.org","qtype":"AAAA","dnssec":true}`, 60),
			task("t-doh", protocol.TypeDNS, "dns.example.net", 443, `{"transport":"doh","qname":"example.org","doh_path":"/dns-query"}`, 120),
			task("t-http", protocol.TypeHTTP, "www.example.org", 443, `{"scheme":"https","path":"/health?x=1","method":"HEAD","expect_status":[200,204]}`, 60),
			task("t-tcp", protocol.TypeTCP, "example.org", 443, `{}`, 30),
			task("t-tls", protocol.TypeTLS, "example.org", 443, `{"server_name":"example.org","alpn":["h2"],"min_version":"TLS1.3"}`, 300),
			task("t-trace", protocol.TypeTraceroute, "2001:db8::1", 33434, `{"method":"udp","max_ttl":30,"probes_per_hop":2}`, 900),
			task("t-ntp", protocol.TypeNTP, "time.example.org", 123, `{"samples":2}`, 600),
			task("t-quic", protocol.TypeQUIC, "example.org", 443, `{"server_name":"example.org","h3_path":"/"}`, 300),
			task("t-tp", protocol.TypeThroughput, "anchor.example.org", 443, `{"direction":"download"}`, 3600),
		},
		Jobs: []protocol.Job{{ID: "j-1", Type: protocol.TypeTraceroute, ConfigVersion: 1, Target: protocol.Target{ID: "tg", Host: "192.0.2.1", Port: 443},
			Params: json.RawMessage(`{"method":"tcp"}`), NotBefore: fuzzNow, NotAfter: fuzzNow.Add(10 * time.Minute), Repeat: 3, RepeatGapSec: 10, MaxRetries: 1}},
		Blocklist: []string{"198.51.100.0/24", "bad.example.org", ".opted-out.example"},
	}
	raw, _ := json.Marshal(p)
	return raw
}

// FuzzVerifyAndCheck feeds plans signed with a pinned key (as a compromised
// or buggy controller could send them) through Verify and Checker.Check
// with every built-in module, and checks that nothing outside the protocol
// bounds is accepted.
func FuzzVerifyAndCheck(f *testing.F) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	key := protocol.ControllerKey{KeyID: "ck-fuzz", PublicKey: protocol.EncodePublicKey(priv.Public().(ed25519.PublicKey))}

	good := fuzzPlan()
	f.Add(good, "ck-fuzz", true)
	f.Add(good, "ck-other", true)
	f.Add(good, "ck-fuzz", false)
	f.Add(bytes.Replace(good, []byte(`"interval_sec":30`), []byte(`"interval_sec":1`), 1), "ck-fuzz", true)
	f.Add(bytes.Replace(good, []byte(`"timeout_ms":5000`), []byte(`"timeout_ms":-1`), 1), "ck-fuzz", true)
	f.Add(bytes.Replace(good, []byte(`"repeat":3`), []byte(`"repeat":99`), 1), "ck-fuzz", true)
	f.Add(bytes.Replace(good, []byte(`"t-dns"`), []byte(`"t-ping"`), 1), "ck-fuzz", true)
	f.Add([]byte(`{"version":"v","node_id":"`+fuzzNode+`","issued_at":"2026-12-04T11:59:00Z","expires_at":"2026-12-04T18:00:00Z","tasks":[{"id":"x","type":"http","config_version":1,"target":{"host":"127.0.0.1","port":22},"params":{"scheme":"gopher"},"interval_sec":60}]}`), "ck-fuzz", true)
	f.Add([]byte(`{"version":"v","node_id":"`+fuzzNode+`","issued_at":"2026-12-04T11:59:00Z","expires_at":"2026-12-04T12:30:00Z","tasks":[{"id":"x","type":"dns","config_version":1,"target":{"host":"1.1.1.1","port":53},"params":{"qname":"a..b","qtype":"ANY","unknown":1},"interval_sec":60,"bucket":"node_to_node"}]}`), "ck-fuzz", true)
	f.Add([]byte(`null`), "ck-fuzz", true)

	checker := &plan.Checker{Local: limits.Resolve(protocol.ProfileBalanced, protocol.LocalLimits{AllowNodeToNode: true, AllowThroughput: true})}

	f.Fuzz(func(t *testing.T, raw []byte, keyID string, signIt bool) {
		sp := &protocol.SignedPlan{KeyID: keyID, Plan: raw, Signature: "AAAA"}
		if signIt {
			sp.Signature = protocol.Sign(priv, protocol.PlanSigningMessage(raw))
		}
		p, err := plan.Verify(sp, []protocol.ControllerKey{key}, fuzzNode, plan.At{Now: fuzzNow}, time.Time{})
		if err != nil {
			return
		}
		switch {
		case !signIt || keyID != key.KeyID:
			t.Fatal("plan accepted without a valid signature of the pinned key")
		case p.NodeID != fuzzNode:
			t.Fatalf("plan for %q accepted", p.NodeID)
		case p.ExpiresAt.Sub(p.IssuedAt) > protocol.MaxPlanValidity || !fuzzNow.Before(p.ExpiresAt):
			t.Fatalf("plan valid %s to %s accepted at %s", p.IssuedAt, p.ExpiresAt, fuzzNow)
		case len(p.Tasks) > protocol.MaxPlanTasks || len(p.Jobs) > protocol.MaxPlanJobs || len(p.Blocklist) > plan.MaxBlocklistEntries:
			t.Fatalf("plan with %d tasks, %d jobs, %d blocklist entries accepted", len(p.Tasks), len(p.Jobs), len(p.Blocklist))
		}

		tasks, jobs, rejected := checker.Check(p)
		if len(tasks)+len(jobs)+len(rejected) > len(p.Tasks)+len(p.Jobs) {
			t.Fatalf("%d tasks, %d jobs, %d rejections from %d entries", len(tasks), len(jobs), len(rejected), len(p.Tasks)+len(p.Jobs))
		}
		ids := map[string]bool{}
		for _, tk := range tasks {
			floor := protocol.MinTaskIntervalSec
			if tk.Type == protocol.TypeTraceroute {
				floor = protocol.MinTracerouteInterval
			}
			switch {
			case tk.ID == "" || len(tk.ID) > 128 || ids["t"+tk.ID]:
				t.Fatalf("task id %q accepted (empty, long or twice)", tk.ID)
			case tk.IntervalSec < floor || tk.IntervalSec > 30*24*3600:
				t.Fatalf("task %s: interval %d accepted", tk.ID, tk.IntervalSec)
			case tk.JitterSec < 0 || tk.JitterSec > tk.IntervalSec:
				t.Fatalf("task %s: jitter %d accepted", tk.ID, tk.JitterSec)
			case tk.TimeoutMs < 1 || tk.TimeoutMs > protocol.MaxTaskTimeoutMs:
				t.Fatalf("task %s: timeout %d accepted", tk.ID, tk.TimeoutMs)
			case tk.Priority < 0 || tk.Priority > 100:
				t.Fatalf("task %s: priority %d accepted", tk.ID, tk.Priority)
			case tk.ConfigVersion != protocol.CurrentConfigVersion[tk.Type]:
				t.Fatalf("task %s: config version %d accepted", tk.ID, tk.ConfigVersion)
			}
			checkPort(t, tk.Type, tk.Target)
			ids["t"+tk.ID] = true
		}
		for _, j := range jobs {
			floor := protocol.MinTaskIntervalSec
			if j.Type == protocol.TypeTraceroute {
				floor = protocol.MinTracerouteInterval
			}
			switch {
			case j.ID == "" || len(j.ID) > 128 || ids["j"+j.ID]:
				t.Fatalf("job id %q accepted (empty, long or twice)", j.ID)
			case j.Repeat < 1 || j.Repeat > protocol.MaxJobRepeat:
				t.Fatalf("job %s: repeat %d accepted", j.ID, j.Repeat)
			case j.Repeat > 1 && j.RepeatGapSec < floor:
				t.Fatalf("job %s: gap %d below %d accepted", j.ID, j.RepeatGapSec, floor)
			case j.MaxRetries < 0 || j.MaxRetries > protocol.MaxJobRetries:
				t.Fatalf("job %s: retries %d accepted", j.ID, j.MaxRetries)
			case j.NotAfter.IsZero() || j.NotAfter.Before(j.NotBefore):
				t.Fatalf("job %s: lease %s to %s accepted", j.ID, j.NotBefore, j.NotAfter)
			case j.TimeoutMs < 1 || j.TimeoutMs > protocol.MaxTaskTimeoutMs:
				t.Fatalf("job %s: timeout %d accepted", j.ID, j.TimeoutMs)
			}
			checkPort(t, j.Type, j.Target)
			ids["j"+j.ID] = true
		}
		for _, r := range rejected {
			if r.Class == protocol.ErrNone || r.Detail == "" {
				t.Fatalf("rejection without class or detail: %+v", r)
			}
		}
		// Checking is deterministic and does not change the plan.
		tasks2, jobs2, rejected2 := checker.Check(p)
		if !reflect.DeepEqual(tasks, tasks2) || !reflect.DeepEqual(jobs, jobs2) || !reflect.DeepEqual(rejected, rejected2) {
			t.Fatal("a second check of the same plan gave another result")
		}
	})
}

// checkPort: a module accepts only the ports of protocol.AllowedPorts for
// targets that are not anchors.
func checkPort(t *testing.T, typ protocol.MeasurementType, tg protocol.Target) {
	t.Helper()
	allowed, listed := protocol.AllowedPorts[typ]
	if !listed || tg.Anchor || tg.Port == 0 {
		return
	}
	if !slices.Contains(allowed, tg.Port) {
		t.Fatalf("%s task to port %d accepted", typ, tg.Port)
	}
}
