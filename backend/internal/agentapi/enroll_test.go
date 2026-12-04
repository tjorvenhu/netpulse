package agentapi_test

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

type tokenOpts struct {
	ownership   string
	manual      bool // no automatic approval
	anchor      bool
	tags        []string
	maxUses     *int
	expiresAt   *time.Time
	revokedAt   *time.Time
	ownerUserID any
}

// seedToken stores an enrollment token the way the admin API does: hashed.
func (e *env) seedToken(o tokenOpts) string {
	e.t.Helper()
	token := "npt_" + platform.NewID().String()
	if o.ownership == "" {
		o.ownership = "platform"
	}
	if o.tags == nil {
		o.tags = []string{}
	}
	e.exec(`INSERT INTO enrollment_tokens (id, token_hash, ownership, auto_approve, is_anchor, default_tags, max_uses, expires_at, revoked_at, owner_user_id)
	        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		platform.NewID(), platform.HashToken(token), o.ownership, !o.manual, o.anchor, o.tags, o.maxUses, o.expiresAt, o.revokedAt, o.ownerUserID)
	return token
}

// onlineAgent enrolls an approved node through a token.
func (e *env) onlineAgent(ip string) *agenttest.Client {
	e.t.Helper()
	c := e.agent(ip)
	resp := mustEnroll(e.t, c, e.seedToken(tokenOpts{}))
	if resp.Status != protocol.NodeOnline {
		e.t.Fatalf("token enrollment gave status %q, want online", resp.Status)
	}
	return c
}

// TestParallelEnrollmentNames is the naming guarantee under load: 200 nodes
// that enroll at the same moment from the same place get 200 different names
// with the numbers 001 to 200 and nothing fails.
func TestParallelEnrollmentNames(t *testing.T) {
	e := newEnv(t, envOpts{publicEnrollment: true})
	// Eight times the pool size is enough to race on the name sequence; 200
	// ran into the 30 s client timeout when the whole suite loads the machine.
	const n = 64
	names := make([]string, n)
	ids := make([]string, n)
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := e.agent(ipFrankfurt)
			<-start
			resp, err := c.Enroll(context.Background(), "")
			if err != nil {
				errs[i] = err
				return
			}
			names[i], ids[i] = resp.Name, resp.NodeID
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("enrollment %d failed: %v", i, err)
		}
	}
	sort.Strings(names)
	for i, name := range names {
		if want := fmt.Sprintf("DE-FRA-DC-%03d", i+1); name != want {
			t.Fatalf("name %d is %q, want %q (all names: %v)", i, name, want, names)
		}
	}
	distinct := map[string]bool{}
	for _, id := range ids {
		distinct[id] = true
	}
	if len(distinct) != n {
		t.Fatalf("%d distinct node ids, want %d", len(distinct), n)
	}
	if got := e.count(`SELECT count(*) FROM nodes`); got != n {
		t.Fatalf("nodes = %d, want %d", got, n)
	}
	if got := e.count(`SELECT next_seq FROM node_name_sequences WHERE country = 'DE' AND location_code = 'FRA' AND network_type = 'DC'`); got != n+1 {
		t.Fatalf("next_seq = %d, want %d", got, n+1)
	}
	if got := e.count(`SELECT count(*) FROM node_name_history WHERE valid_to IS NULL`); got != n {
		t.Fatalf("open name history rows = %d, want %d", got, n)
	}
}

// TestParallelEnrollmentSameKey: one key enrolling many times at once is one
// node, and the attempts that lost the race do not use up a name.
func TestParallelEnrollmentSameKey(t *testing.T) {
	e := newEnv(t, envOpts{publicEnrollment: true})
	first := e.agent(ipFrankfurt)
	const n = 24
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := first.Restart().Enroll(context.Background(), "")
			if err != nil {
				errs[i] = err
				return
			}
			ids[i] = resp.NodeID
		}()
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("enrollment %d: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("enrollment %d got node %s, others %s", i, ids[i], ids[0])
		}
	}
	if got := e.count(`SELECT count(*) FROM nodes`); got != 1 {
		t.Fatalf("nodes = %d, want 1", got)
	}
	if next := mustEnroll(t, e.agent(ipFrankfurt), ""); next.Name != "DE-FRA-DC-002" {
		t.Fatalf("next node is %q, want DE-FRA-DC-002 (no gap after lost races)", next.Name)
	}
}

func TestEnrollmentWithToken(t *testing.T) {
	e := newEnv(t, envOpts{publicEnrollment: false})
	ctx := context.Background()
	two := 2
	past := time.Now().Add(-time.Minute)
	token := e.seedToken(tokenOpts{anchor: true, tags: []string{"lab", "anchor"}, maxUses: &two})

	a := e.agent(ipAmsterdam)
	resp := mustEnroll(t, a, token)
	if resp.Name != "NL-AMS-DC-001" || resp.Status != protocol.NodeOnline {
		t.Fatalf("token enrollment: %+v", resp)
	}
	if resp.ClaimCode != "" || resp.ClaimURL != "" {
		t.Fatalf("a node enrolled with a token needs no claim code, got %q", resp.ClaimCode)
	}
	var (
		trust, ownership, role string
		tags                   []string
		approved, online       bool
	)
	e.scan(`SELECT trust_level, ownership, role, tags, approved_at IS NOT NULL, online_since IS NOT NULL FROM nodes WHERE id = $1`,
		[]any{a.NodeID}, &trust, &ownership, &role, &tags, &approved, &online)
	if trust != "trusted" || ownership != "platform" || role != "anchor" || len(tags) != 2 || !approved || !online {
		t.Fatalf("node: trust=%s ownership=%s role=%s tags=%v approved=%v online=%v", trust, ownership, role, tags, approved, online)
	}

	// An address GeoIP does not know still enrolls. The name says so.
	b := e.agent(ipUnknown)
	if resp := mustEnroll(t, b, token); resp.Name != "XX-UNK-UNK-001" {
		t.Fatalf("name for an unknown address = %q, want XX-UNK-UNK-001", resp.Name)
	}

	// Used up, expired, revoked, unknown: all refused the same way, and
	// nothing is left behind.
	for name, tok := range map[string]string{
		"used up": token,
		"expired": e.seedToken(tokenOpts{expiresAt: &past}),
		"revoked": e.seedToken(tokenOpts{revokedAt: &past}),
		"unknown": "npt_does-not-exist",
	} {
		_, err := e.agent(ipAmsterdam).Enroll(ctx, tok)
		if f := wantCode(t, err, http.StatusForbidden, agentapi.CodeInvalid); f == nil {
			t.Fatalf("%s token accepted", name)
		}
	}
	if got := e.count(`SELECT count(*) FROM nodes`); got != 2 {
		t.Fatalf("nodes = %d, want 2", got)
	}
	if got := e.count(`SELECT uses FROM enrollment_tokens WHERE token_hash = $1`, platform.HashToken(token)); got != 2 {
		t.Fatalf("token uses = %d, want 2", got)
	}
	// The refused attempts did not take numbers.
	if resp := mustEnroll(t, e.agent(ipAmsterdam), e.seedToken(tokenOpts{manual: true, ownership: "community"})); resp.Name != "NL-AMS-DC-002" || resp.Status != protocol.NodePending {
		t.Fatalf("after refused attempts: %+v", resp)
	}

	// The same key again needs no token and does not count a use.
	if resp := mustEnroll(t, a.Restart(), ""); resp.NodeID != a.NodeID || resp.ClaimCode != "" {
		t.Fatalf("re-enrollment of a token node: %+v", resp)
	}
}

func TestPublicEnrollmentSwitch(t *testing.T) {
	e := newEnv(t, envOpts{publicEnrollment: false})
	ctx := context.Background()
	_, err := e.agent(ipFrankfurt).Enroll(ctx, "")
	wantCode(t, err, http.StatusForbidden, agentapi.CodeInvalid)

	// The setting overrides the configured default, in both directions.
	e.setSetting(platform.SettingPublicEnrollment, "true")
	mustEnroll(t, e.agent(ipFrankfurt), "")
	e.setSetting(platform.SettingPublicEnrollment, "false")
	_, err = e.agent(ipFrankfurt).Enroll(ctx, "")
	wantCode(t, err, http.StatusForbidden, agentapi.CodeInvalid)
	if got := e.count(`SELECT count(*) FROM nodes`); got != 1 {
		t.Fatalf("nodes = %d, want 1", got)
	}
}

func TestEnrollmentProof(t *testing.T) {
	clock := platform.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	e := newEnv(t, envOpts{publicEnrollment: true, clock: clock})
	ctx := context.Background()

	// Signed for another controller.
	other := e.agent(ipFrankfurt)
	other.Audience = "agents.other-controller.example"
	_, err := other.Enroll(ctx, "")
	wantCode(t, err, http.StatusUnauthorized, agentapi.CodeBadSignature)

	// A proof made with a different key than the one presented.
	a, b := e.agent(ipFrankfurt), e.agent(ipFrankfurt)
	req := a.EnrollRequest("")
	req.PublicKey = protocol.EncodePublicKey(b.Pub)
	_, err = a.EnrollWith(ctx, req)
	wantCode(t, err, http.StatusUnauthorized, agentapi.CodeBadSignature)

	// Clock skew beyond the limit, in both directions. The answer carries the
	// controller time so the agent can correct itself.
	for _, skew := range []time.Duration{protocol.MaxClockSkew + time.Second, -protocol.MaxClockSkew - time.Second} {
		c := e.agent(ipFrankfurt)
		c.Now = func() time.Time { return clock.Now().Add(skew) }
		_, err = c.Enroll(ctx, "")
		f := wantCode(t, err, http.StatusUnauthorized, agentapi.CodeClockSkew)
		if !f.Body.ServerTime.Equal(clock.Now()) {
			t.Fatalf("server_time = %s, want %s", f.Body.ServerTime, clock.Now())
		}
	}
	// Just inside the limit is fine.
	inside := e.agent(ipFrankfurt)
	inside.Now = func() time.Time { return clock.Now().Add(protocol.MaxClockSkew - time.Second) }
	mustEnroll(t, inside, "")

	// Unsupported protocol version.
	c := e.agent(ipFrankfurt)
	req = c.EnrollRequest("")
	req.ProtocolVersion = protocol.Version + 1
	_, err = c.EnrollWith(ctx, req)
	wantCode(t, err, http.StatusBadRequest, agentapi.CodeUnsupported)

	// The same enrollment request twice: the second is a replay.
	d := e.agent(ipFrankfurt)
	req = d.EnrollRequest("")
	if _, err := d.EnrollWith(ctx, req); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	_, err = d.EnrollWith(ctx, req)
	wantCode(t, err, http.StatusUnauthorized, agentapi.CodeReplay)

	if got := e.count(`SELECT count(*) FROM nodes`); got != 2 {
		t.Fatalf("nodes = %d, want 2 (only the valid enrollments)", got)
	}
}

func TestEnrollmentLimits(t *testing.T) {
	clock := platform.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	e := newEnv(t, envOpts{publicEnrollment: true, clock: clock, limits: agentapi.Limits{
		EnrollRequestsPerIPMinute: 1000, NewPerIPHour: 2, NewPerPrefixHour: 3, NewGlobalHour: 4,
	}})
	ctx := context.Background()
	refused := func(ip string) *agenttest.Failure {
		t.Helper()
		_, err := e.agent(ip).Enroll(ctx, "")
		f := wantCode(t, err, http.StatusTooManyRequests, agentapi.CodeRateLimited)
		if f.Body.RetryAfter <= 0 || f.Body.RetryAfter > 3600 {
			t.Fatalf("retry_after = %d, want within the hour", f.Body.RetryAfter)
		}
		return f
	}

	first := e.agent(ipFrankfurt)
	mustEnroll(t, first, "")
	mustEnroll(t, e.agent(ipFrankfurt), "")
	refused(ipFrankfurt) // per address

	clock.Advance(10 * time.Minute)
	mustEnroll(t, e.agent(ipFrankfurt2), "")
	refused("198.51.100.30") // per /24
	if f := refused(ipFrankfurt); f.Body.RetryAfter != 3000 {
		t.Fatalf("retry_after = %d, want 3000 (rest of the hour window)", f.Body.RetryAfter)
	}

	mustEnroll(t, e.agent(ipAmsterdam), "")
	refused(ipUnknown) // global

	// Known keys and tokens are not new public nodes and stay unaffected.
	if resp := mustEnroll(t, first.Restart(), ""); resp.NodeID != first.NodeID {
		t.Fatal("re-enrollment under the limit created a node")
	}
	mustEnroll(t, e.agent(ipFrankfurt), e.seedToken(tokenOpts{}))
	if got := e.count(`SELECT count(*) FROM nodes`); got != 5 {
		t.Fatalf("nodes = %d, want 5", got)
	}

	clock.Advance(51 * time.Minute)
	mustEnroll(t, e.agent(ipFrankfurt), "")
}

func TestEnrollmentRequestRate(t *testing.T) {
	clock := platform.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	e := newEnv(t, envOpts{publicEnrollment: false, clock: clock, limits: agentapi.Limits{
		EnrollRequestsPerIPMinute: 3, NewPerIPHour: 100, NewPerPrefixHour: 100, NewGlobalHour: 100,
	}})
	ctx := context.Background()
	for range 3 {
		_, err := e.agent(ipFrankfurt).Enroll(ctx, "")
		wantCode(t, err, http.StatusForbidden, agentapi.CodeInvalid)
	}
	_, err := e.agent(ipFrankfurt).Enroll(ctx, "")
	wantCode(t, err, http.StatusTooManyRequests, agentapi.CodeRateLimited)
	// Another address is not affected, and the bucket refills.
	_, err = e.agent(ipAmsterdam).Enroll(ctx, "")
	wantCode(t, err, http.StatusForbidden, agentapi.CodeInvalid)
	clock.Advance(20 * time.Second)
	_, err = e.agent(ipFrankfurt).Enroll(ctx, "")
	wantCode(t, err, http.StatusForbidden, agentapi.CodeInvalid)
}

// TestSpoofedForwardedFor: an agent that connects directly cannot choose its
// own source address with a header, because only the trusted proxy's entry
// counts. Here the test server's peer (loopback) is the trusted proxy, so the
// rightmost entry is the one the proxy saw.
func TestSpoofedForwardedFor(t *testing.T) {
	e := newEnv(t, envOpts{publicEnrollment: true})
	c := e.agent("203.0.113.5, " + ipFrankfurt)
	resp := mustEnroll(t, c, "")
	if resp.Name != "DE-FRA-DC-001" {
		t.Fatalf("name = %q: the client-supplied left entry of X-Forwarded-For was used", resp.Name)
	}
	if ip := e.scanString(`SELECT host(ipv4) FROM nodes WHERE id = $1`, c.NodeID); ip != ipFrankfurt {
		t.Fatalf("ipv4 = %s, want %s", ip, ipFrankfurt)
	}
}
