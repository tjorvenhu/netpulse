package community

import (
	"net/url"
	"testing"
)

func TestReservedHandles(t *testing.T) {
	w, admin, alice, _, _ := adminWorld(t)
	base := adminBase + "/reserved-handles"
	read := []reqOpt{asUser(admin), withPerms(PermRead)}
	write := []reqOpt{asUser(admin), withPerms(PermWrite)}

	// Permissions: reading needs community.read, changing needs community.write and CSRF.
	w.call("GET", base, nil).problem(401, "unauthenticated")
	w.call("GET", base, nil, asUser(admin), withPerms(PermWrite)).problem(403, "forbidden")
	w.call("POST", base, map[string]any{"handle": "partner-lab", "reason": "Partner"}, read...).problem(403, "forbidden")
	w.call("POST", base, map[string]any{"handle": "partner-lab", "reason": "Partner"}, asUser(admin), withPerms(PermWrite), noCSRF()).problem(403, "forbidden")
	w.call("DELETE", base+"/root", nil, read...).problem(403, "forbidden")

	// The seed of the migration is listed and marked as the platform's.
	seed := w.call("GET", base+"?q=root", nil, read...).want(200).list()
	if len(seed) != 1 || str(t, seed[0], "handle") != "root" || str(t, seed[0], "reason") != "role" || at(t, seed[0], "system") != true {
		t.Fatalf("seed: %v", seed)
	}
	all := w.call("GET", base+"?limit=200", nil, read...).want(200).list()
	if len(all) < 18 {
		t.Fatalf("seed has %d entries", len(all))
	}

	// Validation.
	for _, body := range []map[string]any{
		{"handle": "ab", "reason": "too short"},
		{"handle": "Bad Handle", "reason": "spaces"},
		{"handle": "two--hyphens", "reason": "double hyphen"},
		{"handle": "partner-lab", "reason": ""},
		{"handle": "partner-lab", "reason": "route"},
	} {
		w.call("POST", base, body, write...).problem(400, "validation")
	}

	// Reserve, list, refuse a duplicate and a handle in use.
	created := w.call("POST", base, map[string]any{"handle": "Partner-Lab", "reason": "Kept for the partner lab."}, write...).want(201).obj()
	if created["handle"] != "partner-lab" || created["system"] != false {
		t.Fatalf("created: %v", created)
	}
	w.call("POST", base, map[string]any{"handle": "partner-lab", "reason": "again"}, write...).problem(409, "conflict")
	w.call("POST", base, map[string]any{"handle": "alice-ops", "reason": "in use"}, write...).problem(409, "conflict")
	// The search covers handle and reason.
	if found := w.call("GET", base+"?q="+url.QueryEscape("partner lab"), nil, read...).want(200).list(); len(found) != 1 {
		t.Fatalf("search by reason: %v", found)
	}
	if found := w.call("GET", base+"?q=partner-l", nil, read...).want(200).list(); len(found) != 1 {
		t.Fatalf("search by handle: %v", found)
	}
	if found := w.call("GET", base+"?q=nothing-like-this", nil, read...).want(200).list(); len(found) != 0 {
		t.Fatalf("search without match: %v", found)
	}

	// A reserved handle cannot be taken for a profile.
	w.call("PUT", "/api/v1/me/contributor/profile", map[string]any{"handle": "partner-lab"}, asUser(alice)).problem(400, "validation")

	// Seeded entries stay, own entries can be released.
	w.call("DELETE", base+"/root", nil, write...).problem(409, "conflict")
	w.call("DELETE", base+"/unknown-handle", nil, write...).problem(404, "not_found")
	w.call("DELETE", base+"/partner-lab", nil, write...).want(204)
	w.call("DELETE", base+"/partner-lab", nil, write...).problem(404, "not_found")

	for action, n := range map[string]int{"community.reserved_handle.create": 1, "community.reserved_handle.delete": 1} {
		calls := w.auditsFor(action)
		if len(calls) != n || calls[0].Actor != admin || calls[0].EntityType != "reserved_handle" || calls[0].EntityID != "partner-lab" {
			t.Errorf("audit %s: %+v", action, calls)
		}
	}
}
