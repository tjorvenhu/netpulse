package plan

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/protocol"
)

const node = "0192f0c0-0000-7000-8000-000000000001"

var now = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func sign(priv ed25519.PrivateKey, keyID string, raw []byte) *protocol.SignedPlan {
	return &protocol.SignedPlan{KeyID: keyID, Signature: protocol.Sign(priv, protocol.PlanSigningMessage(raw)), Plan: raw}
}

func encode(t *testing.T, p protocol.Plan) []byte {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func validPlan() protocol.Plan {
	return protocol.Plan{
		Version: "v7", NodeID: node, IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour),
		Tasks: []protocol.Task{{ID: "t1", Type: protocol.TypeTCP, ConfigVersion: 1, IntervalSec: 60}},
	}
}

func TestVerify(t *testing.T) {
	pub, priv := newKey(t)
	otherPub, otherPriv := newKey(t)
	pinned := []protocol.ControllerKey{{KeyID: "k1", PublicKey: protocol.EncodePublicKey(pub)}}
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	mod := func(f func(p *protocol.Plan)) *protocol.SignedPlan {
		p := validPlan()
		f(&p)
		return sign(priv, "k1", encode(t, p))
	}
	many := func(n int) []protocol.Task {
		out := make([]protocol.Task, n)
		for i := range out {
			out[i] = protocol.Task{ID: fmt.Sprintf("t%d", i), Type: protocol.TypeTCP, IntervalSec: 60}
		}
		return out
	}
	tampered := sign(priv, "k1", encode(t, validPlan()))
	tampered.Plan = []byte(strings.Replace(string(tampered.Plan), `"t1"`, `"t9"`, 1))
	badSig := sign(priv, "k1", encode(t, validPlan()))
	badSig.Signature = protocol.Sign(priv, []byte("something else"))

	tests := []struct {
		name      string
		sp        *protocol.SignedPlan
		keys      []protocol.ControllerKey
		notBefore time.Time
		want      error
	}{
		{"valid", sign(priv, "k1", encode(t, validPlan())), pinned, time.Time{}, nil},
		{"valid, same issue time as the plan held", sign(priv, "k1", encode(t, validPlan())), pinned, now.Add(-time.Minute), nil},
		{"key from configuration has no id", sign(priv, "whatever", encode(t, validPlan())),
			[]protocol.ControllerKey{{PublicKey: protocol.EncodePublicKey(pub)}}, time.Time{}, nil},
		{"second pinned key", sign(otherPriv, "k2", encode(t, validPlan())),
			append([]protocol.ControllerKey{{KeyID: "k2", PublicKey: protocol.EncodePublicKey(otherPub)}}, pinned...), time.Time{}, nil},
		{"key still valid", sign(priv, "k1", encode(t, validPlan())),
			[]protocol.ControllerKey{{KeyID: "k1", PublicKey: protocol.EncodePublicKey(pub), NotAfter: &future}}, time.Time{}, nil},

		{"nil", nil, pinned, time.Time{}, ErrMalformed},
		{"empty plan", &protocol.SignedPlan{KeyID: "k1", Signature: "AAAA"}, pinned, time.Time{}, ErrMalformed},
		{"plan bytes changed after signing", tampered, pinned, time.Time{}, protocol.ErrBadSignature},
		{"signature over other bytes", badSig, pinned, time.Time{}, protocol.ErrBadSignature},
		{"signature not base64", &protocol.SignedPlan{KeyID: "k1", Signature: "%%%", Plan: encode(t, validPlan())}, pinned, time.Time{}, protocol.ErrBadSignature},
		{"signature missing", &protocol.SignedPlan{KeyID: "k1", Plan: encode(t, validPlan())}, pinned, time.Time{}, protocol.ErrBadSignature},
		{"wrong key under the pinned key id", sign(otherPriv, "k1", encode(t, validPlan())), pinned, time.Time{}, protocol.ErrBadSignature},
		{"key id that is not pinned", sign(otherPriv, "k2", encode(t, validPlan())), pinned, time.Time{}, ErrUnknownKey},
		{"right key under another id", sign(priv, "k2", encode(t, validPlan())), pinned, time.Time{}, ErrUnknownKey},
		{"no pinned keys", sign(priv, "k1", encode(t, validPlan())), nil, time.Time{}, ErrUnknownKey},
		{"pinned key expired", sign(priv, "k1", encode(t, validPlan())),
			[]protocol.ControllerKey{{KeyID: "k1", PublicKey: protocol.EncodePublicKey(pub), NotAfter: &past}}, time.Time{}, ErrUnknownKey},
		{"pinned key unreadable", sign(priv, "k1", encode(t, validPlan())),
			[]protocol.ControllerKey{{KeyID: "k1", PublicKey: "garbage"}}, time.Time{}, ErrUnknownKey},
		// Garbage with a wrong signature is a signature failure: the
		// bytes are not parsed before they are authenticated.
		{"unsigned garbage", &protocol.SignedPlan{KeyID: "k1", Signature: badSig.Signature, Plan: []byte("{not json")}, pinned, time.Time{}, protocol.ErrBadSignature},
		{"signed garbage", sign(priv, "k1", []byte("{not json")), pinned, time.Time{}, ErrMalformed},

		{"other node", mod(func(p *protocol.Plan) { p.NodeID = "0192f0c0-0000-7000-8000-000000000002" }), pinned, time.Time{}, ErrWrongNode},
		{"no node", mod(func(p *protocol.Plan) { p.NodeID = "" }), pinned, time.Time{}, ErrWrongNode},
		{"expired", mod(func(p *protocol.Plan) { p.IssuedAt, p.ExpiresAt = now.Add(-2*time.Hour), now.Add(-time.Second) }), pinned, time.Time{}, ErrExpired},
		{"expires right now", mod(func(p *protocol.Plan) { p.ExpiresAt = now }), pinned, time.Time{}, ErrExpired},
		{"valid for more than six hours", mod(func(p *protocol.Plan) { p.ExpiresAt = p.IssuedAt.Add(protocol.MaxPlanValidity + time.Second) }), pinned, time.Time{}, ErrValidity},
		{"valid for exactly six hours", mod(func(p *protocol.Plan) { p.ExpiresAt = p.IssuedAt.Add(protocol.MaxPlanValidity) }), pinned, time.Time{}, nil},
		{"issued in the future", mod(func(p *protocol.Plan) { p.IssuedAt, p.ExpiresAt = now.Add(10*time.Minute), now.Add(time.Hour) }), pinned, time.Time{}, ErrFromFuture},
		{"issued slightly ahead (clock tolerance)", mod(func(p *protocol.Plan) { p.IssuedAt = now.Add(time.Minute) }), pinned, time.Time{}, nil},
		{"older than the plan held", sign(priv, "k1", encode(t, validPlan())), pinned, now, ErrRollback},
		{"no version", mod(func(p *protocol.Plan) { p.Version = "" }), pinned, time.Time{}, ErrMalformed},
		{"no issue time", mod(func(p *protocol.Plan) { p.IssuedAt = time.Time{} }), pinned, time.Time{}, ErrMalformed},
		{"expires before issued", mod(func(p *protocol.Plan) { p.ExpiresAt = p.IssuedAt.Add(-time.Second) }), pinned, time.Time{}, ErrMalformed},
		{"501 tasks", mod(func(p *protocol.Plan) { p.Tasks = many(protocol.MaxPlanTasks + 1) }), pinned, time.Time{}, ErrTooManyTasks},
		{"500 tasks", mod(func(p *protocol.Plan) { p.Tasks = many(protocol.MaxPlanTasks) }), pinned, time.Time{}, nil},
		{"201 jobs", mod(func(p *protocol.Plan) { p.Jobs = make([]protocol.Job, protocol.MaxPlanJobs+1) }), pinned, time.Time{}, ErrTooManyTasks},
		{"200 jobs", mod(func(p *protocol.Plan) { p.Jobs = make([]protocol.Job, protocol.MaxPlanJobs) }), pinned, time.Time{}, nil},
		{"oversized blocklist", mod(func(p *protocol.Plan) { p.Blocklist = make([]string, MaxBlocklistEntries+1) }), pinned, time.Time{}, ErrMalformed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Verify(tc.sp, tc.keys, node, At{Now: now}, tc.notBefore)
			if tc.want == nil {
				if err != nil || p == nil || p.Version != "v7" {
					t.Fatalf("Verify = %v, %v; want the plan", p, err)
				}
				return
			}
			if !errors.Is(err, tc.want) || p != nil {
				t.Fatalf("Verify = %v, %v; want %v", p, err, tc.want)
			}
		})
	}
}

// TestVerifyJudgesExpiryByTheLaterClock: a controller that sets the agent's
// corrected clock back cannot keep an expired plan or key alive, because
// expiry is judged by the later of the corrected and the system clock.
func TestVerifyJudgesExpiryByTheLaterClock(t *testing.T) {
	pub, priv := newKey(t)
	keyEnd := now.Add(30 * time.Minute)
	pinned := []protocol.ControllerKey{{KeyID: "k1", PublicKey: protocol.EncodePublicKey(pub)}}
	expiring := []protocol.ControllerKey{{KeyID: "k1", PublicKey: protocol.EncodePublicKey(pub), NotAfter: &keyEnd}}
	p := validPlan() // expires at now + 1 h
	sp := sign(priv, "k1", encode(t, p))
	tests := []struct {
		name string
		keys []protocol.ControllerKey
		at   At
		want error
	}{
		{"both clocks before expiry", pinned, At{Now: now, Expiry: now}, nil},
		{"system clock past the plan, corrected clock set back", pinned, At{Now: now.Add(-10 * time.Minute), Expiry: now.Add(2 * time.Hour)}, ErrExpired},
		{"system clock past the key, corrected clock set back", expiring, At{Now: now, Expiry: now.Add(45 * time.Minute)}, ErrUnknownKey},
		{"an earlier Expiry does not extend anything", pinned, At{Now: now.Add(2 * time.Hour), Expiry: now}, ErrExpired},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Verify(sp, tc.keys, node, tc.at, time.Time{})
			if tc.want == nil {
				if err != nil || got == nil {
					t.Fatalf("Verify = %v, %v; want the plan", got, err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Verify = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestCapIssuedAt(t *testing.T) {
	local := now
	if got := CapIssuedAt(now.Add(-time.Minute), local); !got.Equal(now.Add(-time.Minute)) {
		t.Errorf("a past issue time changed to %v", got)
	}
	if got := CapIssuedAt(now.AddDate(5, 0, 0), local); !got.Equal(local.Add(futureTolerance)) {
		t.Errorf("an issue time five years ahead is remembered as %v, want the system clock plus the tolerance", got)
	}
}

// fakeModule accepts every target whose host is not "bad" and params that
// are not "unsupported".
type fakeModule struct{ t protocol.MeasurementType }

func (m fakeModule) Type() protocol.MeasurementType { return m.t }
func (m fakeModule) Validate(target protocol.Target, params json.RawMessage) error {
	switch {
	case target.Host == "bad":
		return errors.New("target: bad host")
	case string(params) == `"unsupported"`:
		return fmt.Errorf("variant: %w", measure.ErrUnsupported)
	}
	return nil
}
func (fakeModule) Cost(protocol.Target, json.RawMessage) measure.Cost     { return measure.Cost{} }
func (fakeModule) Available(context.Context, *measure.Env) (bool, string) { return true, "" }
func (fakeModule) Run(context.Context, *measure.Env, measure.Request) protocol.Result {
	return protocol.Result{}
}

func checker(op protocol.LocalLimits) *Checker {
	return &Checker{
		Local: limits.Resolve(protocol.ProfileBalanced, op),
		Lookup: func(t protocol.MeasurementType) (measure.Module, bool) {
			switch t {
			case protocol.TypeTCP, protocol.TypePing, protocol.TypeTraceroute, protocol.TypeHTTP:
				return fakeModule{t}, true
			}
			return nil, false
		},
		Unavailable: map[protocol.MeasurementType]string{protocol.TypePing: "no ICMP socket"},
	}
}

func TestCheckTasks(t *testing.T) {
	good := protocol.Task{ID: "ok", Type: protocol.TypeTCP, ConfigVersion: 1, IntervalSec: 60, JitterSec: 10,
		Target: protocol.Target{ID: "tg", Host: "example.org", Port: 443, Category: "cloud"}}
	with := func(f func(*protocol.Task)) protocol.Task {
		t := good
		f(&t)
		return t
	}
	tests := []struct {
		name   string
		op     protocol.LocalLimits
		task   protocol.Task
		class  protocol.ErrorClass
		detail string
	}{
		{"valid", protocol.LocalLimits{}, good, protocol.ErrNone, ""},
		{"interval at the minimum", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.IntervalSec, t.JitterSec = 30, 30 }), protocol.ErrNone, ""},
		{"timeout at the maximum", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.TimeoutMs = 60000 }), protocol.ErrNone, ""},
		{"traceroute at its minimum", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Type, t.IntervalSec = protocol.TypeTraceroute, 300 }), protocol.ErrNone, ""},

		{"no id", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.ID = "" }), protocol.ErrInvalidParams, "task id"},
		{"id too long", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.ID = strings.Repeat("x", 129) }), protocol.ErrInvalidParams, "task id"},
		{"interval too short", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.IntervalSec, t.JitterSec = 29, 0 }), protocol.ErrInvalidParams, "interval_sec"},
		{"interval zero", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.IntervalSec, t.JitterSec = 0, 0 }), protocol.ErrInvalidParams, "interval_sec"},
		{"interval absurd", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.IntervalSec = 1 << 30 }), protocol.ErrInvalidParams, "interval_sec"},
		{"traceroute too often", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Type, t.IntervalSec = protocol.TypeTraceroute, 299 }), protocol.ErrInvalidParams, "interval_sec"},
		{"negative jitter", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.JitterSec = -1 }), protocol.ErrInvalidParams, "jitter_sec"},
		{"jitter above interval", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.JitterSec = 61 }), protocol.ErrInvalidParams, "jitter_sec"},
		{"timeout too long", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.TimeoutMs = 60001 }), protocol.ErrInvalidParams, "timeout_ms"},
		{"negative timeout", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.TimeoutMs = -5 }), protocol.ErrInvalidParams, "timeout_ms"},
		{"module refuses the target", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Target.Host = "bad" }), protocol.ErrInvalidParams, "bad host"},
		{"module does not support the variant", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Params = json.RawMessage(`"unsupported"`) }), protocol.ErrUnsupported, "variant"},
		{"type not built in", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Type = protocol.TypeQUIC }), protocol.ErrUnsupported, "not built into"},
		{"type unknown to the protocol", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Type = "shell" }), protocol.ErrUnsupported, "not built into"},
		{"module cannot run here", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Type = protocol.TypePing }), protocol.ErrUnsupported, "no ICMP socket"},
		{"config version from the future", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.ConfigVersion = 2 }), protocol.ErrUnsupported, "schema version 2"},
		{"config version missing", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.ConfigVersion = 0 }), protocol.ErrUnsupported, "schema version 0"},
		{"throughput not allowed", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Type = protocol.TypeThroughput }), protocol.ErrLocalLimit, "throughput"},
		{"throughput against a non-anchor", protocol.LocalLimits{AllowThroughput: true}, with(func(t *protocol.Task) { t.Type = protocol.TypeThroughput }), protocol.ErrInvalidParams, "anchor"},
		{"throughput against an anchor the plan does not list", protocol.LocalLimits{AllowThroughput: true},
			with(func(t *protocol.Task) { t.Type, t.Target.Anchor = protocol.TypeThroughput, true }), protocol.ErrInvalidParams, "lists no throughput endpoints"},
		{"node to node not allowed", protocol.LocalLimits{}, with(func(t *protocol.Task) { t.Bucket, t.Target.Anchor = "node_to_node", true }), protocol.ErrLocalLimit, "node-to-node"},
		{"node to node against a non-anchor", protocol.LocalLimits{AllowNodeToNode: true}, with(func(t *protocol.Task) { t.Bucket = "node_to_node" }), protocol.ErrInvalidParams, "anchor"},
		{"node to node allowed", protocol.LocalLimits{AllowNodeToNode: true}, with(func(t *protocol.Task) { t.Bucket, t.Target.Anchor = "node_to_node", true }), protocol.ErrNone, ""},
		{"type excluded by the operator", protocol.LocalLimits{AllowedTypes: []protocol.MeasurementType{protocol.TypeHTTP}}, good, protocol.ErrLocalLimit, "not allowed"},
		{"category denied by the operator", protocol.LocalLimits{DeniedCategories: []string{"cloud"}}, good, protocol.ErrLocalLimit, "denied"},
		{"category not on the operator's list", protocol.LocalLimits{AllowedCategories: []string{"cdn"}}, good, protocol.ErrLocalLimit, "not allowed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// The task under test sits between two valid ones: a bad
			// task must never take its neighbours down.
			before, after := good, good
			before.ID, after.ID = "before", "after"
			if tc.op.AllowedTypes != nil || tc.op.DeniedCategories != nil || tc.op.AllowedCategories != nil {
				before.Type, after.Type = protocol.TypeHTTP, protocol.TypeHTTP
				before.Target.Category, after.Target.Category = "cdn", "cdn"
			}
			tasks, _, rejected := checker(tc.op).Check(&protocol.Plan{Tasks: []protocol.Task{before, tc.task, after}})
			wantTasks := 3
			if tc.class != protocol.ErrNone {
				wantTasks = 2
			}
			if len(tasks) != wantTasks || tasks[0].ID != "before" || tasks[len(tasks)-1].ID != "after" {
				t.Fatalf("accepted %d tasks, want %d with both neighbours", len(tasks), wantTasks)
			}
			if tc.class == protocol.ErrNone {
				if len(rejected) != 0 {
					t.Fatalf("rejected: %+v", rejected)
				}
				return
			}
			if len(rejected) != 1 || rejected[0].Class != tc.class || !strings.Contains(rejected[0].Detail, tc.detail) ||
				rejected[0].TaskID != tc.task.ID || rejected[0].Target != "tg" || rejected[0].Type != tc.task.Type {
				t.Fatalf("rejected = %+v, want class %s with %q", rejected, tc.class, tc.detail)
			}
		})
	}
}

func TestCheckThroughputHosts(t *testing.T) {
	task := protocol.Task{ID: "tp", Type: protocol.TypeThroughput, ConfigVersion: 1, IntervalSec: 21600,
		Target: protocol.Target{ID: "tg", Host: "Speed.example.org", Port: 443, Category: "throughput", Anchor: true}}
	grant := &protocol.ThroughputGrant{Hosts: []string{"speed.example.org"}, Token: "t"}
	cases := []struct {
		name   string
		grant  *protocol.ThroughputGrant
		local  []string
		class  protocol.ErrorClass
		detail string
	}{
		{"listed, then the module decides", grant, nil, protocol.ErrUnsupported, "not built into"},
		{"listed and in the operator's list", grant, []string{".example.org"}, protocol.ErrUnsupported, "not built into"},
		{"not in the operator's list", grant, []string{"speed.netpulse.example"}, protocol.ErrInvalidParams, "NETPULSE_THROUGHPUT_HOSTS"},
		{"another host listed", &protocol.ThroughputGrant{Hosts: []string{"other.example.org"}}, nil, protocol.ErrInvalidParams, "not a throughput endpoint"},
		{"no list", nil, nil, protocol.ErrInvalidParams, "lists no throughput endpoints"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := checker(protocol.LocalLimits{AllowThroughput: true})
			c.ThroughputHosts = tc.local
			_, _, rejected := c.Check(&protocol.Plan{Tasks: []protocol.Task{task}, Throughput: tc.grant})
			if len(rejected) != 1 || rejected[0].Class != tc.class || !strings.Contains(rejected[0].Detail, tc.detail) {
				t.Fatalf("rejected = %+v, want %s with %q", rejected, tc.class, tc.detail)
			}
		})
	}
}

func TestCheckNormalizesAndDeduplicates(t *testing.T) {
	base := protocol.Task{Type: protocol.TypeTCP, ConfigVersion: 1, IntervalSec: 60, Target: protocol.Target{ID: "tg", Host: "example.org"}}
	a, b, dupe, c := base, base, base, base
	a.ID, a.Priority = "a", 500
	b.ID, b.Priority, b.TimeoutMs = "b", -3, 2500
	dupe.ID, dupe.IntervalSec = "a", 120
	c.ID = "c"
	tasks, _, rejected := checker(protocol.LocalLimits{}).Check(&protocol.Plan{Tasks: []protocol.Task{a, b, dupe, c}})
	if len(tasks) != 3 || len(rejected) != 0 {
		t.Fatalf("tasks=%d rejected=%+v", len(tasks), rejected)
	}
	if tasks[0].Priority != 100 || tasks[0].TimeoutMs != DefaultTimeoutMs || tasks[0].IntervalSec != 60 {
		t.Errorf("first task = %+v", tasks[0])
	}
	if tasks[1].Priority != 0 || tasks[1].TimeoutMs != 2500 {
		t.Errorf("second task = %+v", tasks[1])
	}

	// The test knob lowers the interval floor, for every type.
	fast := base
	fast.ID, fast.IntervalSec, fast.Type = "fast", 1, protocol.TypeTraceroute
	ck := checker(protocol.LocalLimits{})
	ck.MinIntervalSec = 1
	if tasks, _, _ := ck.Check(&protocol.Plan{Tasks: []protocol.Task{fast}}); len(tasks) != 1 {
		t.Error("MinIntervalSec was not applied")
	}
}

func TestCheckJobs(t *testing.T) {
	good := protocol.Job{ID: "j", Type: protocol.TypeTCP, ConfigVersion: 1, NotBefore: now, NotAfter: now.Add(time.Minute),
		Target: protocol.Target{ID: "tg", Host: "example.org", Category: "cloud"}}
	with := func(f func(*protocol.Job)) protocol.Job {
		j := good
		f(&j)
		return j
	}
	tests := []struct {
		name  string
		job   protocol.Job
		class protocol.ErrorClass
	}{
		{"valid", good, protocol.ErrNone},
		{"no lease start", with(func(j *protocol.Job) { j.NotBefore = time.Time{} }), protocol.ErrNone},
		{"already expired is not a validation error", with(func(j *protocol.Job) { j.NotBefore, j.NotAfter = now.Add(-time.Hour), now.Add(-time.Minute) }), protocol.ErrNone},
		{"repeat at the maximum", with(func(j *protocol.Job) {
			j.Repeat, j.RepeatGapSec, j.MaxRetries = MaxJobRepeat, MaxJobRepeatGap, MaxJobRetries
		}), protocol.ErrNone},
		{"no id", with(func(j *protocol.Job) { j.ID = "" }), protocol.ErrInvalidParams},
		{"no lease end", with(func(j *protocol.Job) { j.NotAfter = time.Time{} }), protocol.ErrInvalidParams},
		{"lease ends before it starts", with(func(j *protocol.Job) { j.NotAfter = j.NotBefore.Add(-time.Second) }), protocol.ErrInvalidParams},
		{"too many repeats", with(func(j *protocol.Job) { j.Repeat = MaxJobRepeat + 1 }), protocol.ErrInvalidParams},
		{"negative repeat", with(func(j *protocol.Job) { j.Repeat = -1 }), protocol.ErrInvalidParams},
		{"gap too long", with(func(j *protocol.Job) { j.RepeatGapSec = MaxJobRepeatGap + 1 }), protocol.ErrInvalidParams},
		{"too many retries", with(func(j *protocol.Job) { j.MaxRetries = MaxJobRetries + 1 }), protocol.ErrInvalidParams},
		{"timeout too long", with(func(j *protocol.Job) { j.TimeoutMs = 60001 }), protocol.ErrInvalidParams},
		{"module refuses", with(func(j *protocol.Job) { j.Target.Host = "bad" }), protocol.ErrInvalidParams},
		{"type not built in", with(func(j *protocol.Job) { j.Type = protocol.TypeNTP }), protocol.ErrUnsupported},
		{"config version", with(func(j *protocol.Job) { j.ConfigVersion = 9 }), protocol.ErrUnsupported},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			other := good
			other.ID = "other"
			_, jobs, rejected := checker(protocol.LocalLimits{}).Check(&protocol.Plan{Jobs: []protocol.Job{tc.job, other, other}})
			if tc.class == protocol.ErrNone {
				if len(jobs) != 2 || len(rejected) != 0 {
					t.Fatalf("jobs=%d rejected=%+v", len(jobs), rejected)
				}
				if jobs[0].Repeat < 1 || jobs[0].TimeoutMs == 0 || (jobs[0].Repeat > 1 && jobs[0].RepeatGapSec < protocol.MinTaskIntervalSec) {
					t.Errorf("job not normalized: %+v", jobs[0])
				}
				return
			}
			if len(jobs) != 1 || jobs[0].ID != "other" || len(rejected) != 1 || rejected[0].Class != tc.class || rejected[0].JobID != tc.job.ID {
				t.Fatalf("jobs=%+v rejected=%+v, want class %s", jobs, rejected, tc.class)
			}
		})
	}
	// A job repeats no faster than a task may run, and the controller's
	// bounds are the agent's: 100 runs a second apart are not a job.
	if MaxJobRepeat > 5 || MaxJobRetries > 2 {
		t.Errorf("job bounds repeat %d, retries %d: wider than the controller's 5 and 2", MaxJobRepeat, MaxJobRetries)
	}
	for _, tc := range []struct {
		typ       protocol.MeasurementType
		repeat    int
		gap, want int
	}{
		{protocol.TypeTCP, 5, 0, protocol.MinTaskIntervalSec},
		{protocol.TypeTCP, 5, 1, protocol.MinTaskIntervalSec},
		{protocol.TypeTCP, 3, protocol.MinTaskIntervalSec + 7, protocol.MinTaskIntervalSec + 7},
		{protocol.TypeTraceroute, 2, protocol.MinTaskIntervalSec, protocol.MinTracerouteInterval},
		{protocol.TypeTCP, 1, 0, 0}, // a single run has no gap
	} {
		j := good
		j.Type, j.Repeat, j.RepeatGapSec = tc.typ, tc.repeat, tc.gap
		_, jobs, rejected := checker(protocol.LocalLimits{}).Check(&protocol.Plan{Jobs: []protocol.Job{j}})
		if len(jobs) != 1 || len(rejected) != 0 || jobs[0].RepeatGapSec != tc.want {
			t.Errorf("%s repeat %d gap %d: jobs=%+v rejected=%+v, want gap %d", tc.typ, tc.repeat, tc.gap, jobs, rejected, tc.want)
		}
	}

	// A task and a job may share an ID: they live in different namespaces.
	task := protocol.Task{ID: "j", Type: protocol.TypeTCP, ConfigVersion: 1, IntervalSec: 60, Target: good.Target}
	tasks, jobs, rejected := checker(protocol.LocalLimits{}).Check(&protocol.Plan{Tasks: []protocol.Task{task}, Jobs: []protocol.Job{good}})
	if len(tasks) != 1 || len(jobs) != 1 || len(rejected) != 0 {
		t.Errorf("tasks=%d jobs=%d rejected=%+v", len(tasks), len(jobs), rejected)
	}
}
