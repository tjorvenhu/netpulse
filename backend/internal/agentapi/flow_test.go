package agentapi_test

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

func pingResult(taskID, targetID string, at time.Time, avgMs float64, received int) protocol.Result {
	r := protocol.Result{
		ID: agenttest.NewResultID(), TaskID: taskID, Target: targetID, Type: protocol.TypePing,
		ScheduledAt: at, StartedAt: at, DurationMs: 3000, IPVersion: 4, ResolvedIP: "192.0.2.1",
		Success: received > 0, BytesSent: 256, BytesReceived: int64(64 * received),
		Ping: &protocol.PingResult{
			Method: "icmp_datagram", Sent: 4, Received: received, LossPct: float64(4-received) / 4 * 100,
			PacketSize: 56,
		},
	}
	if received > 0 {
		r.Ping.MinMs, r.Ping.AvgMs, r.Ping.MedianMs, r.Ping.MaxMs = avgMs-1, avgMs, avgMs, avgMs+1
		r.Ping.StddevMs, r.Ping.JitterMs = 0.5, 0.4
	} else {
		r.ErrorClass = protocol.ErrPacketLoss
	}
	return r
}

var claimCodePattern = regexp.MustCompile(`^([A-HJKMNP-Z2-9]{4}-){7}[A-HJKMNP-Z2-9]{4}$`)

func (e *env) chCount(sql string, args ...any) uint64 {
	e.t.Helper()
	var n uint64
	if err := e.ch.QueryRow(e.ctx, sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("clickhouse %q: %v", sql, err)
	}
	return n
}

// TestAgentFlow walks one agent through its whole life against the real
// stores: enrollment, heartbeat, signed plan, result upload down to the
// ClickHouse tables and rollups, resends, forged requests, restart, address
// change and revocation.
func TestAgentFlow(t *testing.T) {
	e := newEnv(t, envOpts{publicEnrollment: true, ingest: true})
	ctx := context.Background()
	agent := e.agent(ipFrankfurt)

	// Enrollment.
	enrolled := mustEnroll(t, agent, "")
	if enrolled.Name != "DE-FRA-DC-001" {
		t.Fatalf("name = %q, want DE-FRA-DC-001", enrolled.Name)
	}
	if enrolled.Status != protocol.NodePending {
		t.Fatalf("status = %q, want pending", enrolled.Status)
	}
	if !claimCodePattern.MatchString(enrolled.ClaimCode) {
		t.Fatalf("claim code %q has an unexpected format", enrolled.ClaimCode)
	}
	if !strings.HasPrefix(enrolled.ClaimURL, testPublicURL+"/claim?code=") {
		t.Fatalf("claim url = %q", enrolled.ClaimURL)
	}
	if len(enrolled.ControllerKeys) == 0 || !strings.HasPrefix(enrolled.PublicID, "np-") || enrolled.HeartbeatIntervalSec != 30 {
		t.Fatalf("incomplete enrollment response: %+v", enrolled)
	}
	var (
		country, locationCode, networkType, ipv4, prefix string
		asn                                              int64
	)
	e.scan(`SELECT country, location_code, network_type, host(ipv4), prefix_v4::text, asn FROM nodes WHERE id = $1`,
		[]any{agent.NodeID}, &country, &locationCode, &networkType, &ipv4, &prefix, &asn)
	if country != "DE" || locationCode != "FRA" || networkType != "DC" || ipv4 != ipFrankfurt || prefix != "198.51.100.0/24" || asn != 64500 {
		t.Fatalf("node row: country=%s loc=%s net=%s ip=%s prefix=%s asn=%d", country, locationCode, networkType, ipv4, prefix, asn)
	}
	if n := e.count(`SELECT count(*) FROM node_name_history WHERE node_id = $1 AND valid_to IS NULL AND reason = 'registered'`, agent.NodeID); n != 1 {
		t.Fatalf("open name history rows = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind = 'registered'`, agent.NodeID); n != 1 {
		t.Fatalf("registered events = %d, want 1", n)
	}
	// The claim code is stored hashed only.
	if n := e.count(`SELECT count(*) FROM node_claims WHERE node_id = $1 AND code_hash = sha256(convert_to($2, 'UTF8'))`, agent.NodeID, enrolled.ClaimCode); n != 1 {
		t.Fatalf("claim row with the hash of the code = %d, want 1", n)
	}
	eventually(t, 5*time.Second, "registered event on the bus", func() bool { return len(e.eventsOf(bus.NodeEventRegistered)) == 1 })

	// Heartbeat.
	caps := agenttest.Capabilities()
	hb := mustHeartbeat(t, agent, protocol.HeartbeatRequest{
		CapabilitiesHash: "caps-1", Capabilities: &caps,
		Metrics: protocol.NodeMetrics{UptimeSec: 12, CPUPercent: 1.5, MemoryRSSMB: 40, MeasurementsTotal: 3, MeasurementsOK: 3},
	})
	if hb.Status != protocol.NodePending || hb.Name != enrolled.Name || hb.PlanVersion == "" || hb.HeartbeatIntervalSec != 30 || hb.ResultFlushSec != 20 {
		t.Fatalf("heartbeat response: %+v", hb)
	}
	if len(hb.Commands) != 0 {
		t.Fatalf("unexpected commands: %+v", hb.Commands)
	}

	// The scheduler assigns work and bumps the plan version.
	target := e.seedTarget("resolver-a", "dns_resolver", "192.0.2.1")
	pingTask := e.assign(agent.NodeID, target, "ping", 60, `{}`)
	dnsTask := e.assign(agent.NodeID, target, "dns", 120, `{"port": 53, "qname": "example.com", "qtype": "A"}`)
	traceTask := e.assign(agent.NodeID, target, "traceroute", 60, `{}`)

	hb2 := mustHeartbeat(t, agent, protocol.HeartbeatRequest{CapabilitiesHash: "caps-1"})
	if hb2.PlanVersion == hb.PlanVersion {
		t.Fatal("plan version did not change after new assignments")
	}

	// Plan: fetched, signature verified by the client against the pinned key.
	plan, err := agent.Plan(ctx)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if plan.Version != hb2.PlanVersion || plan.Paused || len(plan.Tasks) != 3 {
		t.Fatalf("plan version=%s (heartbeat said %s) paused=%v tasks=%d", plan.Version, hb2.PlanVersion, plan.Paused, len(plan.Tasks))
	}
	if got := plan.ExpiresAt.Sub(plan.IssuedAt); got != 2*time.Hour {
		t.Fatalf("plan validity = %s, want 2h", got)
	}
	tasks := map[string]protocol.Task{}
	for _, task := range plan.Tasks {
		tasks[task.ID] = task
	}
	if got := tasks[pingTask.String()]; got.IntervalSec != 60 || got.JitterSec != 12 || got.Target.Host != "192.0.2.1" || got.Target.ID != target.String() || got.Bucket != "regional" || got.TimeoutMs != 5000 {
		t.Fatalf("ping task: %+v", got)
	}
	if got := tasks[dnsTask.String()]; got.IntervalSec != 120 || got.JitterSec != 24 || got.Target.Port != 53 || len(got.Params) == 0 {
		t.Fatalf("dns task: %+v", got)
	}
	if got := tasks[traceTask.String()]; got.IntervalSec != protocol.MinTracerouteInterval || got.JitterSec != min(protocol.MinTracerouteInterval/5, 30) {
		t.Fatalf("traceroute task not raised to the minimum interval: %+v", got)
	}
	if plan.Limits.MaxConcurrent != 8 {
		t.Fatalf("limits of the balanced profile expected, got %+v", plan.Limits)
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND plan_generated_at IS NOT NULL`, agent.NodeID); n != 1 {
		t.Fatal("plan_generated_at not set")
	}

	// Results.
	now := time.Now().UTC().Truncate(time.Millisecond)
	at := now.Add(-5 * time.Second)
	good := []protocol.Result{
		pingResult(pingTask.String(), target.String(), at, 12.5, 4),
		pingResult(pingTask.String(), target.String(), at.Add(time.Second), 14.5, 3),
		pingResult(pingTask.String(), target.String(), at.Add(2*time.Second), 0, 0),
		{
			ID: agenttest.NewResultID(), TaskID: dnsTask.String(), Target: target.String(), Type: protocol.TypeDNS,
			ScheduledAt: at, StartedAt: at, DurationMs: 21, IPVersion: 4, ResolvedIP: "192.0.2.1", Success: true,
			DNS: &protocol.DNSResult{Transport: "udp", Server: "192.0.2.1", QName: "example.com", QType: "A", RCode: "NOERROR",
				ResolveMs: 20.5, AnswerCount: 1, Answers: []string{"93.184.215.14"}, MinTTL: 300, ResponseSz: 56},
		},
		{
			ID: agenttest.NewResultID(), TaskID: traceTask.String(), Target: target.String(), Type: protocol.TypeTraceroute,
			ScheduledAt: at, StartedAt: at, DurationMs: 900, IPVersion: 4, ResolvedIP: "192.0.2.1", Success: true,
			Traceroute: &protocol.TracerouteResult{Method: "icmp", Reached: true, HopCount: 3, MaxTTL: 30, ProbesPer: 3, PathHash: "abc123",
				Hops: []protocol.TracerouteHop{
					{TTL: 1, Addrs: []string{"198.51.100.1"}, RTTsMs: []float64{1, 1.2, 0.8}, Replies: 3},
					{TTL: 2, Replies: 0},
					{TTL: 3, Addrs: []string{"192.0.2.1"}, RTTsMs: []float64{9, 11}, Replies: 2},
				}},
		},
	}
	unknownTask := pingResult(agenttest.NewResultID(), target.String(), at, 10, 4)
	wrongTarget := pingResult(pingTask.String(), agenttest.NewResultID(), at, 10, 4)
	wrongDetail := pingResult(pingTask.String(), target.String(), at, 10, 4)
	wrongDetail.Ping, wrongDetail.TCP = nil, &protocol.TCPResult{Port: 443, ConnectMs: 4}
	tooOld := pingResult(pingTask.String(), target.String(), now.Add(-25*time.Hour), 10, 4)
	future := pingResult(pingTask.String(), target.String(), now.Add(10*time.Minute), 10, 4)
	batch := append(append([]protocol.Result{}, good...), unknownTask, wrongTarget, wrongDetail, tooOld, future)

	ack, err := agent.Upload(ctx, batch)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if ack.Accepted != 5 || ack.Duplicates != 0 || len(ack.Rejected) != 5 || ack.BackoffMs != 0 {
		t.Fatalf("ack: %+v", ack)
	}
	reasons := map[string]string{}
	for _, r := range ack.Rejected {
		reasons[r.ID] = r.Reason
	}
	for id, want := range map[string]string{
		unknownTask.ID: agentapi.RejectUnknownTask, wrongTarget.ID: agentapi.RejectNotAssigned, wrongDetail.ID: agentapi.RejectSchema,
		tooOld.ID: agentapi.RejectExpired, future.ID: agentapi.RejectTimestamp,
	} {
		if reasons[id] != want {
			t.Errorf("result %s rejected as %q, want %q", id, reasons[id], want)
		}
	}

	// The ingest worker writes them to ClickHouse, enriched.
	eventually(t, 20*time.Second, "5 rows in measurements", func() bool {
		return e.chCount(`SELECT count() FROM measurements WHERE node_id = ?`, agent.NodeID) == 5
	})
	var (
		nodeCountry, nodeNet, nodeTrust, nodeOwnership, category, provider, bucket string
		nodeASN                                                                    uint32
		quality                                                                    uint8
		latency, loss                                                              *float32
	)
	if err := e.ch.QueryRow(ctx, `
		SELECT node_country, node_network_type, node_trust, node_ownership, node_asn, target_category, target_provider, bucket,
		       quality, latency_ms, loss_pct
		FROM measurements WHERE result_id = ?`, good[1].ID).Scan(
		&nodeCountry, &nodeNet, &nodeTrust, &nodeOwnership, &nodeASN, &category, &provider, &bucket, &quality, &latency, &loss); err != nil {
		t.Fatalf("read measurement: %v", err)
	}
	if nodeCountry != "DE" || nodeNet != "DC" || nodeTrust != "pending" || nodeOwnership != "community" || nodeASN != 64500 ||
		category != "dns_resolver" || provider != "prov-resolver-a" || bucket != "regional" {
		t.Fatalf("enrichment: country=%s net=%s trust=%s ownership=%s asn=%d category=%s provider=%s bucket=%s",
			nodeCountry, nodeNet, nodeTrust, nodeOwnership, nodeASN, category, provider, bucket)
	}
	if quality != 80 {
		t.Fatalf("quality = %d, want 80 (trust pending)", quality)
	}
	if latency == nil || *latency != 14.5 || loss == nil || *loss != 25 {
		t.Fatalf("latency=%v loss=%v, want 14.5 and 25", latency, loss)
	}
	// A ping without any reply has no latency and 100 % loss.
	if err := e.ch.QueryRow(ctx, `SELECT latency_ms, loss_pct FROM measurements WHERE result_id = ?`, good[2].ID).Scan(&latency, &loss); err != nil {
		t.Fatal(err)
	}
	if latency != nil || loss == nil || *loss != 100 {
		t.Fatalf("lost ping: latency=%v loss=%v", latency, loss)
	}
	if n := e.chCount(`SELECT count() FROM traceroutes WHERE result_id = ? AND hop_count = 3 AND length(hops.ttl) = 3 AND hops.addr[3] = '192.0.2.1'`, good[4].ID); n != 1 {
		t.Fatalf("traceroute rows = %d, want 1", n)
	}

	// Rollups. ClickHouse feeds the materialized views after the insert into
	// measurements became visible, so they are polled.
	var total, ok uint64
	eventually(t, 10*time.Second, "agg_1m with 5 results, 4 of them successful", func() bool {
		if err := e.ch.QueryRow(ctx, `SELECT countMerge(total), countIfMerge(ok) FROM agg_1m WHERE target_id = ?`, target.String()).Scan(&total, &ok); err != nil {
			t.Fatalf("agg_1m: %v", err)
		}
		return total == 5 && ok == 4
	})
	eventually(t, 10*time.Second, "agg_node_target_1m with 5 results, 4 of them successful", func() bool {
		if err := e.ch.QueryRow(ctx, `SELECT sum(total), sum(ok) FROM agg_node_target_1m WHERE node_id = ?`, agent.NodeID).Scan(&total, &ok); err != nil {
			t.Fatalf("agg_node_target_1m: %v", err)
		}
		return total == 5 && ok == 4
	})
	eventually(t, 5*time.Second, "last_result_at", func() bool {
		return e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND last_result_at IS NOT NULL AND first_result_at IS NOT NULL`, agent.NodeID) == 1
	})
	eventually(t, 5*time.Second, "sampled measurement events", func() bool { return e.measurementEvents() >= 1 })
	eventually(t, 10*time.Second, "heartbeat metrics in node_metrics", func() bool {
		return e.chCount(`SELECT count() FROM node_metrics WHERE node_id = ? AND cpu_percent = 1.5 AND measurements_ok = 3 AND status = 'pending'`, agent.NodeID) == 1
	})

	// Resend of the same results (the acknowledgement got lost): nothing is
	// stored twice. A marker result sent afterwards proves the worker is past
	// the duplicates when the count is checked.
	ack, err = agent.Upload(ctx, batch)
	if err != nil {
		t.Fatalf("resend: %v", err)
	}
	if ack.Accepted != 0 || ack.Duplicates != 5 || len(ack.Rejected) != 5 {
		t.Fatalf("ack of the resend: %+v", ack)
	}
	marker := pingResult(pingTask.String(), target.String(), at.Add(3*time.Second), 11, 4)
	// The same result twice in one batch counts once.
	ack, err = agent.Upload(ctx, []protocol.Result{marker, marker})
	if err != nil {
		t.Fatal(err)
	}
	if ack.Accepted != 1 || ack.Duplicates != 1 {
		t.Fatalf("ack of the marker batch: %+v", ack)
	}
	eventually(t, 20*time.Second, "marker row", func() bool {
		return e.chCount(`SELECT count() FROM measurements WHERE result_id = ?`, marker.ID) == 1
	})
	if n := e.chCount(`SELECT count() FROM measurements WHERE node_id = ?`, agent.NodeID); n != 6 {
		t.Fatalf("rows after resend = %d, want 6", n)
	}

	// A body changed after signing is refused, and so is a request signed by
	// another key or sent twice.
	body := []byte(`{"agent":{"version":"0.1.0-test"},"state":"running"}`)
	req, err := agent.Request(ctx, http.MethodPost, protocol.PathHeartbeat, body, "")
	if err != nil {
		t.Fatal(err)
	}
	tampered, _ := agent.Request(ctx, http.MethodPost, protocol.PathHeartbeat, []byte(`{"agent":{"version":"9.9.9-evil"},"state":"running"}`), "")
	for _, h := range []string{protocol.HeaderTimestamp, protocol.HeaderNonce, protocol.HeaderSignature} {
		tampered.Header.Set(h, req.Header.Get(h))
	}
	wantCode(t, agent.Do(tampered, nil), http.StatusUnauthorized, agentapi.CodeBadSignature)

	stranger := e.agent(ipFrankfurt)
	stranger.NodeID = agent.NodeID
	_, err = stranger.Heartbeat(ctx, protocol.HeartbeatRequest{})
	wantCode(t, err, http.StatusUnauthorized, agentapi.CodeBadSignature)

	if err := agent.Do(req, nil); err != nil {
		t.Fatalf("first use of a signed request: %v", err)
	}
	replay, _ := agent.Request(ctx, http.MethodPost, protocol.PathHeartbeat, body, "")
	for _, h := range []string{protocol.HeaderTimestamp, protocol.HeaderNonce, protocol.HeaderSignature} {
		replay.Header.Set(h, req.Header.Get(h))
	}
	wantCode(t, agent.Do(replay, nil), http.StatusUnauthorized, agentapi.CodeReplay)
	if v := e.scanString(`SELECT agent_version FROM nodes WHERE id = $1`, agent.NodeID); v != "0.1.0-test" {
		t.Fatalf("agent_version = %q after a forged heartbeat", v)
	}

	// The release endpoint exists and says clearly that there is nothing.
	relReq, _ := agent.Request(ctx, http.MethodGet, protocol.PathRelease, nil, "")
	wantCode(t, agent.Do(relReq, nil), http.StatusNotFound, agentapi.CodeNoRelease)

	// Restart with the same key and lost state: same node, same name.
	restarted := agent.Restart()
	again := mustEnroll(t, restarted, "")
	if again.NodeID != enrolled.NodeID || again.Name != enrolled.Name || again.PublicID != enrolled.PublicID {
		t.Fatalf("re-enrollment gave %s %s, want %s %s", again.NodeID, again.Name, enrolled.NodeID, enrolled.Name)
	}
	if again.ClaimCode == "" || again.ClaimCode == enrolled.ClaimCode {
		t.Fatalf("an unclaimed node gets a fresh claim code on re-enrollment, got %q", again.ClaimCode)
	}

	// A changed address does not create a node, neither on heartbeat nor on
	// enrollment.
	restarted.ForwardedFor = ipFrankfurt2
	moved := mustHeartbeat(t, restarted, protocol.HeartbeatRequest{CapabilitiesHash: "caps-1"})
	if moved.NodeID != enrolled.NodeID || moved.Name != enrolled.Name {
		t.Fatalf("heartbeat from a new address: %+v", moved)
	}
	if ip := e.scanString(`SELECT host(ipv4) FROM nodes WHERE id = $1`, agent.NodeID); ip != ipFrankfurt2 {
		t.Fatalf("ipv4 = %s, want %s", ip, ipFrankfurt2)
	}
	elsewhere := agent.Restart()
	elsewhere.ForwardedFor = ipAmsterdam
	if resp := mustEnroll(t, elsewhere, ""); resp.NodeID != enrolled.NodeID {
		t.Fatalf("enrollment from another address created node %s", resp.NodeID)
	}
	if n := e.count(`SELECT count(*) FROM nodes`); n != 1 {
		t.Fatalf("nodes = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM node_identities`); n != 1 {
		t.Fatalf("identities = %d, want 1", n)
	}

	// Revocation ends everything for this key.
	e.exec(`UPDATE node_identities SET revoked_at = now(), revoked_reason = 'test' WHERE node_id = $1`, agent.NodeID)
	_, err = restarted.Heartbeat(ctx, protocol.HeartbeatRequest{})
	wantCode(t, err, http.StatusForbidden, agentapi.CodeRevoked)
	_, err = restarted.Plan(ctx)
	wantCode(t, err, http.StatusForbidden, agentapi.CodeRevoked)
	_, err = restarted.Upload(ctx, []protocol.Result{pingResult(pingTask.String(), target.String(), time.Now(), 10, 4)})
	wantCode(t, err, http.StatusForbidden, agentapi.CodeRevoked)
	_, err = agent.Restart().Enroll(ctx, "")
	wantCode(t, err, http.StatusForbidden, agentapi.CodeRevoked)
	if n := e.count(`SELECT count(*) FROM nodes`); n != 1 {
		t.Fatalf("nodes after revoked enrollment = %d, want 1", n)
	}
}

// TestDeregister retires the node and makes its key unusable for good.
func TestDeregister(t *testing.T) {
	e := newEnv(t, envOpts{publicEnrollment: true})
	ctx := context.Background()
	agent := e.agent(ipFrankfurt)
	mustEnroll(t, agent, "")
	mustHeartbeat(t, agent, protocol.HeartbeatRequest{})
	e.exec(`UPDATE nodes SET latitude = 50.11, longitude = 8.68, city = 'Frankfurt am Main', region_name = 'Hesse',
		prefix_v4 = '198.51.100.0/24', display_name = 'cellar', tags = '{home}' WHERE id = $1`, agent.NodeID)
	target, plan := platform.NewID(), platform.NewID()
	e.exec(`INSERT INTO targets (id, slug, name, category, host, status) VALUES ($1, 'resolver', 'Resolver', 'dns_resolver', '192.0.2.1', 'approved')`, target)
	e.exec(`INSERT INTO measurement_plans (id, name, measurement_type) VALUES ($1, 'p', 'ping')`, plan)
	e.exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, interval_sec, timeout_ms, bucket)
		VALUES ($1, $2, $3, $4, 'ping', 60, 5000, 'regional')`, platform.NewID(), agent.NodeID, target, plan)

	if err := agent.Deregister(ctx); err != nil {
		t.Fatalf("deregister: %v", err)
	}
	if s := e.scanString(`SELECT status FROM nodes WHERE id = $1`, agent.NodeID); s != "retired" {
		t.Fatalf("status = %s, want retired", s)
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND ipv4 IS NULL AND ipv6 IS NULL AND prefix_v4 IS NULL AND latitude IS NULL
		AND longitude IS NULL AND city = '' AND region_name = '' AND display_name = '' AND tags = '{}' AND country IS NOT NULL`, agent.NodeID); n != 1 {
		t.Fatal("personal fields not cleared on deregistration, or the country went with them")
	}
	if n := e.count(`SELECT count(*) FROM measurement_assignments WHERE node_id = $1 AND active`, agent.NodeID); n != 0 {
		t.Fatalf("%d active assignments after deregistration", n)
	}
	if n := e.count(`SELECT count(*) FROM node_networks WHERE node_id = $1`, agent.NodeID); n == 0 {
		t.Fatal("the address history expires with the retention, not at deregistration")
	}
	if n := e.count(`SELECT count(*) FROM node_claims WHERE node_id = $1`, agent.NodeID); n != 0 {
		t.Fatalf("open claims after deregistration = %d", n)
	}
	_, err := agent.Heartbeat(ctx, protocol.HeartbeatRequest{})
	wantCode(t, err, http.StatusForbidden, agentapi.CodeRevoked)
	_, err = agent.Restart().Enroll(ctx, "")
	wantCode(t, err, http.StatusForbidden, agentapi.CodeRevoked)
	eventually(t, 5*time.Second, "retired event", func() bool { return len(e.eventsOf(bus.NodeEventRetired)) == 1 })
}
