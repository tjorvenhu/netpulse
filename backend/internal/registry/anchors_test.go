package registry

import (
	"context"
	"testing"
)

// anchorNodeRow inserts a node and returns its ID.
func (e *testEnv) anchorNodeRow(publicID, ownership, role, status, ipv4, ipv6 string) string {
	e.t.Helper()
	id := newID()
	e.exec(`INSERT INTO nodes (id, name, public_id, status, plan_version, ownership, role, ipv4, ipv6, asn, country, continent, city, latitude, longitude)
VALUES ($1::uuid, $2, $3, $4, 'v0', $5, $6, nullif($7, '')::inet, nullif($8, '')::inet, 24940, 'DE', 'EU', 'Nuremberg', 49.45, 11.08)`,
		id, "DE-NUE-DC-"+publicID, publicID, status, ownership, role, ipv4, ipv6)
	return id
}

func (e *testEnv) syncAnchors() AnchorSyncReport {
	e.t.Helper()
	rep, err := e.s.SyncAnchors(context.Background())
	if err != nil {
		e.t.Fatalf("sync anchors: %v", err)
	}
	return rep
}

type anchorRow struct {
	host, status string
	enabled      bool
}

func (e *testEnv) anchorTarget(slug string) (anchorRow, bool) {
	e.t.Helper()
	var r anchorRow
	err := e.pool.QueryRow(context.Background(), `SELECT host, status, enabled FROM targets WHERE slug = $1`, slug).Scan(&r.host, &r.status, &r.enabled)
	if err != nil {
		return anchorRow{}, false
	}
	return r, true
}

func TestSyncAnchors(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()

	anchor := e.anchorNodeRow("np-anchor1", "platform", "anchor", "online", "9.9.9.9", "2620:fe::fe")
	e.anchorNodeRow("np-probe1", "platform", "probe", "online", "149.112.112.112", "")
	e.anchorNodeRow("np-comm1", "community", "anchor", "online", "1.0.0.1", "")
	offline := e.anchorNodeRow("np-anchor2", "platform", "anchor", "offline", "8.8.4.4", "")

	rep := e.syncAnchors()
	if rep.Created != 2 || rep.Paused != 0 || rep.Skipped != 0 {
		t.Fatalf("first sync: %+v, want two targets for the online platform anchor", rep)
	}
	v4, ok := e.anchorTarget("anchor-np-anchor1-v4")
	if !ok || v4.host != "9.9.9.9" || v4.status != StatusApproved || !v4.enabled {
		t.Fatalf("IPv4 target: %+v %v", v4, ok)
	}
	if v6, ok := e.anchorTarget("anchor-np-anchor1-v6"); !ok || v6.host != "2620:fe::fe" || !v6.enabled {
		t.Fatalf("IPv6 target: %+v %v", v6, ok)
	}
	for _, slug := range []string{"anchor-np-probe1-v4", "anchor-np-comm1-v4", "anchor-np-anchor2-v4"} {
		if _, ok := e.anchorTarget(slug); ok {
			t.Fatalf("%s exists: only active platform anchors get targets", slug)
		}
	}
	tgt, err := e.s.GetTargetBySlug(ctx, "anchor-np-anchor1-v4")
	if err != nil {
		t.Fatal(err)
	}
	if !tgt.IsAnchor || tgt.Category != "anchor" || tgt.AnchorNodeID != anchor || tgt.ApprovalBasis != "own_infrastructure" || !tgt.Measurable() {
		t.Fatalf("target fields: %+v", tgt)
	}
	if n := e.count(`SELECT count(*) FROM target_reviews WHERE target_id = $1::uuid AND action = 'approved'`, tgt.ID); n != 1 {
		t.Fatalf("approval reviews = %d, want 1", n)
	}

	if rep := e.syncAnchors(); rep.Changed() || rep.Skipped != 0 {
		t.Fatalf("second sync changed something: %+v", rep)
	}

	// The node gets a new address: the target follows and stays approved.
	e.exec(`UPDATE nodes SET ipv4 = '9.9.9.10' WHERE id = $1::uuid`, anchor)
	if rep := e.syncAnchors(); rep.Updated != 1 {
		t.Fatalf("address change: %+v", rep)
	}
	if v4, _ := e.anchorTarget("anchor-np-anchor1-v4"); v4.host != "9.9.9.10" || v4.status != StatusApproved || !v4.enabled {
		t.Fatalf("after address change: %+v", v4)
	}

	// Offline: paused, assignments removed. Online again: resumed.
	pl := e.plan()
	observer := e.nodes(1)[0]
	e.assign(observer, tgt.ID, pl)
	e.exec(`UPDATE nodes SET status = 'offline' WHERE id = $1::uuid`, anchor)
	if rep := e.syncAnchors(); rep.Paused != 2 {
		t.Fatalf("offline: %+v", rep)
	}
	if v4, _ := e.anchorTarget("anchor-np-anchor1-v4"); v4.enabled || v4.status != StatusApproved {
		t.Fatalf("offline target: %+v", v4)
	}
	if n := e.active(tgt.ID); n != 0 {
		t.Fatalf("active assignments of a paused anchor = %d", n)
	}
	e.exec(`UPDATE nodes SET status = 'online' WHERE id = $1::uuid`, anchor)
	if rep := e.syncAnchors(); rep.Resumed != 2 {
		t.Fatalf("online again: %+v", rep)
	}

	// An operator's decision stands: a disabled anchor target stays disabled.
	if _, err := e.s.Disable(ctx, tgt.ID, Actor{}, "Not now."); err != nil {
		t.Fatal(err)
	}
	if rep := e.syncAnchors(); rep.Changed() {
		t.Fatalf("sync touched a disabled target: %+v", rep)
	}
	if v4, _ := e.anchorTarget("anchor-np-anchor1-v4"); v4.status != StatusDisabled {
		t.Fatalf("disabled target: %+v", v4)
	}

	// The second anchor comes online, the first stops being an anchor.
	e.exec(`UPDATE nodes SET status = 'online' WHERE id = $1::uuid`, offline)
	e.exec(`UPDATE nodes SET role = 'probe' WHERE id = $1::uuid`, anchor)
	rep = e.syncAnchors()
	if rep.Created != 1 || rep.Paused != 1 {
		t.Fatalf("role change: %+v, want the IPv6 target paused and one new target", rep)
	}
	if v6, _ := e.anchorTarget("anchor-np-anchor1-v6"); v6.enabled {
		t.Fatalf("target of a former anchor is still enabled: %+v", v6)
	}

	// The IPv6 address disappears from an anchor: its target is paused.
	e.exec(`UPDATE nodes SET role = 'anchor', ipv6 = NULL WHERE id = $1::uuid`, anchor)
	e.syncAnchors()
	if v6, _ := e.anchorTarget("anchor-np-anchor1-v6"); v6.enabled {
		t.Fatalf("IPv6 target without address is enabled: %+v", v6)
	}
}

func TestSyncAnchorsSkipsBlockedAndTakenAddresses(t *testing.T) {
	e := newEnv(t, nil)

	e.approved("manual", "9.9.9.9", 4)
	e.anchorNodeRow("np-taken", "platform", "anchor", "online", "9.9.9.9", "")
	e.exec(`INSERT INTO target_blocklist (id, kind, value) VALUES ($1::uuid, 'cidr', '8.8.4.0/24')`, newID())
	e.anchorNodeRow("np-blocked", "platform", "anchor", "online", "8.8.4.4", "")
	moving := e.anchorNodeRow("np-moving", "platform", "anchor", "online", "149.112.112.112", "")

	rep := e.syncAnchors()
	if rep.Created != 1 || rep.Skipped != 2 {
		t.Fatalf("first sync: %+v, want one target and two skipped", rep)
	}
	if _, ok := e.anchorTarget("anchor-np-blocked-v4"); ok {
		t.Fatal("a blocklisted anchor address became a target")
	}

	// The moving anchor gets a blocklisted address: the target is paused
	// instead of measuring the old address.
	e.exec(`UPDATE nodes SET ipv4 = '8.8.4.5' WHERE id = $1::uuid`, moving)
	rep = e.syncAnchors()
	if rep.Paused != 1 {
		t.Fatalf("move to a blocked address: %+v", rep)
	}
	if r, _ := e.anchorTarget("anchor-np-moving-v4"); r.enabled || r.host != "149.112.112.112" {
		t.Fatalf("target after a blocked move: %+v", r)
	}
}

func TestParseAnchorSourceRef(t *testing.T) {
	id := newID()
	for _, tc := range []struct {
		ref    string
		family int
		ok     bool
	}{
		{anchorSourceRef(id, 4), 4, true},
		{anchorSourceRef(id, 6), 6, true},
		{anchorSourcePrefix + id + ":v5", 0, false},
		{anchorSourcePrefix + "not-an-id:v4", 0, false},
		{"catalog:" + id, 0, false},
	} {
		gotID, fam, ok := parseAnchorSourceRef(tc.ref)
		if ok != tc.ok || fam != tc.family || (ok && gotID != id) {
			t.Errorf("parseAnchorSourceRef(%q) = %q, %d, %v", tc.ref, gotID, fam, ok)
		}
	}
}
