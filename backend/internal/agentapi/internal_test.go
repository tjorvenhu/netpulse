package agentapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/localnode"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// egressStub is a switchable Deps.InternalEgress.
type egressStub struct{ addr atomic.Pointer[netip.Addr] }

func (s *egressStub) set(ip string) {
	a := netip.MustParseAddr(ip)
	s.addr.Store(&a)
}

func (s *egressStub) get(context.Context) (netip.Addr, bool) {
	if a := s.addr.Load(); a != nil {
		return *a, true
	}
	return netip.Addr{}, false
}

// internalAgent returns an agent that talks to the internal listener of e.
// The test server's peer is 127.0.0.1, a private source like the compose
// network. forwardedFor is sent and must be ignored there.
func internalAgent(e *env, srv *httptest.Server, forwardedFor string) *agenttest.Client {
	c := agenttest.New(srv.URL, testAudience)
	c.HTTP = srv.Client()
	c.HTTP.Timeout = 60 * time.Second
	c.ForwardedFor = forwardedFor
	c.Now = e.clock.Now
	return c
}

func failureStatus(err error) int {
	var f *agenttest.Failure
	if errors.As(err, &f) {
		return f.Status
	}
	return 0
}

// TestBuiltInNode covers the path of the node built into the server stack:
// its token works on the internal listener only, the node gets the public
// address of the host for location and network, X-Forwarded-For is ignored
// there, and the token admits one active node at a time.
func TestBuiltInNode(t *testing.T) {
	egress := &egressStub{}
	e := newEnv(t, envOpts{internalEgress: egress.get})
	internal := httptest.NewServer(e.api.InternalHandler())
	t.Cleanup(internal.Close)

	token := "local-" + randomToken()
	if _, _, err := localnode.EnsureToken(e.ctx, e.pool, token, e.clock.Now()); err != nil {
		t.Fatal(err)
	}

	// The public listener refuses the token like an unknown one.
	_, err := e.agent(ipFrankfurt).Enroll(e.ctx, token)
	if failureStatus(err) != http.StatusForbidden || agenttest.Code(err) != "invalid" {
		t.Fatalf("token of the built-in node on the public listener: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM nodes`); n != 0 {
		t.Fatalf("%d nodes after a refused enrollment", n)
	}
	if n := e.count(`SELECT uses FROM enrollment_tokens WHERE purpose = 'local_node'`); n != 0 {
		t.Fatalf("a refused enrollment counted a use: %d", n)
	}

	// The host's public address is still unknown: the node enrolls without
	// a location and with no address stored. The forged header is ignored.
	node := internalAgent(e, internal, ipAmsterdam)
	resp := mustEnroll(t, node, token)
	if resp.Status != protocol.NodeOnline || resp.ClaimCode != "" {
		t.Fatalf("built-in node: status %q, claim code %q", resp.Status, resp.ClaimCode)
	}
	var (
		ownership, role, trust string
		tags                   []string
		country                *string
		ipv4                   *netip.Addr
	)
	e.scan(`SELECT ownership, role, trust_level, tags, country, ipv4 FROM nodes WHERE id = $1`, []any{resp.NodeID},
		&ownership, &role, &trust, &tags, &country, &ipv4)
	if ownership != "platform" || role != "probe" || trust != "trusted" || len(tags) != 1 || tags[0] != localnode.TokenTag {
		t.Errorf("node: ownership %s, role %s, trust %s, tags %v", ownership, role, trust, tags)
	}
	if country != nil || ipv4 != nil {
		t.Errorf("without the host address the node must have no location and no address, got %v %v", country, ipv4)
	}

	// Once the host address is known the next heartbeat locates the node
	// there, not at the address in X-Forwarded-For.
	egress.set(ipFrankfurt)
	mustHeartbeat(t, node, protocol.HeartbeatRequest{})
	e.scan(`SELECT country, ipv4 FROM nodes WHERE id = $1`, []any{resp.NodeID}, &country, &ipv4)
	if country == nil || *country != "DE" || ipv4 == nil || ipv4.String() != ipFrankfurt {
		t.Errorf("after the host address is known: country %v, ipv4 %v, want DE %s", country, ipv4, ipFrankfurt)
	}
	if asn := e.count(`SELECT asn FROM nodes WHERE id = $1`, resp.NodeID); asn != 64500 {
		t.Errorf("asn = %d, want 64500", asn)
	}

	// The same key enrolls again without counting a use.
	mustEnroll(t, node.Restart(), token)

	// A second node with the token is refused while the first is active.
	second := internalAgent(e, internal, "")
	_, err = second.Enroll(e.ctx, token)
	if failureStatus(err) != http.StatusConflict {
		t.Fatalf("second built-in node while the first is active: %v", err)
	}
	// After an operator retired the first one, the second enrolls, with the
	// host's location from the start.
	e.exec(`UPDATE nodes SET status = 'retired', retired_at = now() WHERE id = $1`, resp.NodeID)
	resp2 := mustEnroll(t, second, token)
	if resp2.Name != "DE-FRA-DC-001" && resp2.Name != "DE-FRA-DC-002" {
		t.Errorf("second built-in node named %s, want DE-FRA-DC-00x", resp2.Name)
	}
	if n := e.count(`SELECT uses FROM enrollment_tokens WHERE purpose = 'local_node'`); n != 2 {
		t.Errorf("uses = %d, want 2", n)
	}

	// An ordinary token works on the internal listener as well.
	other := mustEnroll(t, internalAgent(e, internal, ""), e.seedToken(tokenOpts{}))
	if other.Status != protocol.NodeOnline {
		t.Errorf("ordinary token on the internal listener: status %q", other.Status)
	}

	// A revoked token of the built-in node stays refused on both listeners.
	e.exec(`UPDATE enrollment_tokens SET revoked_at = now() WHERE purpose = 'local_node'`)
	e.exec(`UPDATE nodes SET status = 'retired' WHERE id = $1`, resp2.NodeID)
	if _, err := internalAgent(e, internal, "").Enroll(e.ctx, token); failureStatus(err) != http.StatusForbidden {
		t.Errorf("revoked token of the built-in node: %v", err)
	}
}

// TestInternalListenerWithoutEgress: without a source for the host address a
// node on the internal listener has no location, and the forged header does
// not give it one.
func TestInternalListenerWithoutEgress(t *testing.T) {
	e := newEnv(t, envOpts{})
	internal := httptest.NewServer(e.api.InternalHandler())
	t.Cleanup(internal.Close)
	resp := mustEnroll(t, internalAgent(e, internal, ipFrankfurt), e.seedToken(tokenOpts{}))
	if resp.Name != "XX-UNK-UNK-001" {
		t.Errorf("name = %s, want XX-UNK-UNK-001", resp.Name)
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE ipv4 IS NOT NULL OR country IS NOT NULL`); n != 0 {
		t.Errorf("%d nodes with an address or a country", n)
	}
}

// lateGeo knows nothing until loaded is set: the location databases of a new
// installation arrive after the built-in node enrolled.
type lateGeo struct {
	loaded atomic.Bool
	geo    geoip.Static
}

func (l *lateGeo) Lookup(ctx context.Context, ip netip.Addr) (geoip.Info, error) {
	if !l.loaded.Load() {
		return geoip.Info{}, geoip.ErrNotFound
	}
	return l.geo.Lookup(ctx, ip)
}

// TestBuiltInNodeLocatedLater: the built-in node keeps its address, so its
// location is looked up again, at most every few minutes, until it is known.
func TestBuiltInNodeLocatedLater(t *testing.T) {
	clock := platform.NewFakeClock(time.Now())
	egress := &egressStub{}
	egress.set(ipFrankfurt)
	geo := &lateGeo{geo: testGeo()}
	e := newEnv(t, envOpts{internalEgress: egress.get, geo: geo, clock: clock})
	internal := httptest.NewServer(e.api.InternalHandler())
	t.Cleanup(internal.Close)

	node := internalAgent(e, internal, "")
	resp := mustEnroll(t, node, e.seedToken(tokenOpts{}))
	located := func() bool {
		return e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND country = 'DE' AND city = 'Frankfurt'`, resp.NodeID) == 1
	}
	mustHeartbeat(t, node, protocol.HeartbeatRequest{}) // looked up again: still unknown
	geo.loaded.Store(true)
	clock.Advance(time.Minute)
	mustHeartbeat(t, node, protocol.HeartbeatRequest{})
	if located() {
		t.Fatal("looked up again within the recheck interval")
	}
	clock.Advance(5 * time.Minute)
	mustHeartbeat(t, node, protocol.HeartbeatRequest{})
	if !located() {
		t.Fatal("the node was not located once the databases were there")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND last_ip_change_at IS NULL AND host(ipv4) = $2`, resp.NodeID, ipFrankfurt); n != 1 {
		t.Error("the recheck counted as an address change")
	}
}

func randomToken() string {
	return agenttest.Nonce() + agenttest.Nonce()
}
