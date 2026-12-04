package intel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/protocol"
)

// signedArtifact returns an artifact of version as JSON fields, with mod
// applied, signed with key over a manifest that matches the result.
func signedArtifact(version string, key ed25519.PrivateKey, mod map[string]any) map[string]any {
	a := map[string]any{"os": "linux", "arch": "amd64", "url": "https://releases.netpulse.example/agent-linux-amd64", "sha256": strings.Repeat("ab", 32), "size": 9_400_000}
	for k, v := range mod {
		a[k] = v
	}
	size, _ := a["size"].(int)
	m := protocol.ReleaseManifest{Version: version, OS: a["os"].(string), Arch: a["arch"].(string), SHA256: strings.ToLower(a["sha256"].(string)), Size: int64(size)}
	if v, ok := mod["signed_size"].(int); ok {
		m.Size = int64(v)
		delete(a, "signed_size")
	}
	raw, _ := json.Marshal(m)
	if _, ok := a["manifest"]; !ok {
		a["manifest"] = base64.StdEncoding.EncodeToString(raw)
	}
	if _, ok := a["signature"]; !ok {
		a["signature"] = protocol.Sign(key, protocol.ReleaseSigningMessage(raw))
	}
	if _, ok := a["key_id"]; !ok {
		a["key_id"] = protocol.KeyFingerprint(key.Public().(ed25519.PublicKey))
	}
	for k, v := range mod {
		if v == nil {
			delete(a, k)
		}
	}
	return a
}

func TestReleasesAndRollouts(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	e := newEnv(t, withDeps(func(d *core.Deps) { d.Options.ReleaseKeys = []ed25519.PublicKey{pub} }))
	c := e.admin
	fixture := uuid.Must(uuid.NewV7())
	group := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO agent_releases (id, version, channel, notes, released_at) VALUES ($1, '1.4.2', 'stable', 'Fixture release', $2)`, fixture, e.now.Add(-10*24*time.Hour))
	e.exec(`INSERT INTO node_groups (id, slug, name) VALUES ($1, 'canaries', 'Canary nodes')`, group)
	node := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO nodes (id, name, public_id, plan_version, agent_version) VALUES ($1, 'np-test-1', 'np-test-1', 'v0', '1.4.2')`, node)

	sha := strings.Repeat("ab", 32)
	sig := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 64))
	artifact := func(mod map[string]any) map[string]any { return signedArtifact("1.5.0", priv, mod) }
	manifest := func(arts ...map[string]any) map[string]any { return map[string]any{"artifacts": arts} }

	// Validation of a release.
	for name, tc := range map[string]struct {
		body  map[string]any
		field string
	}{
		"leading v":         {map[string]any{"version": "v1.5.0"}, "version"},
		"two parts":         {map[string]any{"version": "1.5"}, "version"},
		"four parts":        {map[string]any{"version": "1.5.0.1"}, "version"},
		"leading zero":      {map[string]any{"version": "01.5.0"}, "version"},
		"empty version":     {map[string]any{}, "version"},
		"channel":           {map[string]any{"version": "1.5.0", "channel": "nightly"}, "channel"},
		"protocol too low":  {map[string]any{"version": "1.5.0", "min_protocol": 0}, "min_protocol"},
		"protocol too high": {map[string]any{"version": "1.5.0", "min_protocol": 99}, "min_protocol"},
		"http url":          {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"url": "http://releases.netpulse.example/a"})), "manifest_signature": sig}, "manifest.artifacts[0].url"},
		"url credentials":   {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"url": "https://user:pw@releases.netpulse.example/a"})), "manifest_signature": sig}, "manifest.artifacts[0].url"},
		"short digest":      {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"sha256": "abc123"})), "manifest_signature": sig}, "manifest.artifacts[0].sha256"},
		"digest not hex":    {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"sha256": strings.Repeat("zz", 32)})), "manifest_signature": sig}, "manifest.artifacts[0].sha256"},
		"no size":           {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"size": 0})), "manifest_signature": sig}, "manifest.artifacts[0].size"},
		"os":                {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"os": "Linux x86"})), "manifest_signature": sig}, "manifest.artifacts[0].os"},
		"same platform":     {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(nil), artifact(nil)), "manifest_signature": sig}, "manifest.artifacts[1].arch"},
		"unsigned":          {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"manifest": nil, "signature": nil}))}, "manifest.artifacts[0].manifest"},
		"short signature":   {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"signature": base64.StdEncoding.EncodeToString([]byte("short"))}))}, "manifest.artifacts[0].signature"},
		"foreign key":       {map[string]any{"version": "1.5.0", "manifest": manifest(signedArtifact("1.5.0", stranger, nil))}, "manifest.artifacts[0].signature"},
		"signed other size": {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"signed_size": 1}))}, "manifest.artifacts[0].manifest"},
		"signed other ver":  {map[string]any{"version": "1.5.1", "manifest": manifest(artifact(nil))}, "manifest.artifacts[0].manifest"},
		"key id format":     {map[string]any{"version": "1.5.0", "manifest": manifest(artifact(map[string]any{"key_id": "not hex"}))}, "manifest.artifacts[0].key_id"},
		"signature format":  {map[string]any{"version": "1.5.0", "manifest_signature": "not base64!"}, "manifest_signature"},
	} {
		status, out, raw := c.do("POST", "/releases", tc.body)
		if status != 400 || problemFields(out) != tc.field {
			t.Errorf("create release (%s): %d, fields %q, want %q: %s", name, status, problemFields(out), tc.field, raw)
		}
	}
	if n := e.count(`SELECT count(*) FROM agent_releases`); n != 1 {
		t.Fatalf("%d releases after refused creates", n)
	}

	rc := func(mod map[string]any) map[string]any { return signedArtifact("1.5.0-rc.1+build.7", priv, mod) }
	created := data(c.must(201, "POST", "/releases", map[string]any{"version": "1.5.0-rc.1+build.7", "channel": "beta", "notes": "First candidate.\nSecond line.",
		"manifest": manifest(rc(map[string]any{"sha256": strings.ToUpper(sha)}), rc(map[string]any{"arch": "arm64"})), "manifest_signature": sig}))
	id := created["id"].(string)
	arts := obj(created["manifest"])["artifacts"].([]any)
	if created["version"] != "1.5.0-rc.1+build.7" || created["channel"] != "beta" || created["status"] != "available" || created["min_protocol"] != 1.0 ||
		created["manifest_signature"] != sig || len(arts) != 2 || obj(arts[0])["sha256"] != sha || obj(arts[1])["arch"] != "arm64" ||
		created["rollouts"] != 0.0 || created["nodes"] != 0.0 || created["released_at"] == nil || created["signature_status"] != "verified" ||
		obj(arts[0])["key_id"] != protocol.KeyFingerprint(pub) || obj(arts[0])["signature"] == "" || obj(arts[0])["manifest"] == "" {
		t.Fatalf("created release: %v", created)
	}
	if e.audits("release.create", id) != 1 {
		t.Fatal("create release: no audit row")
	}
	c.must(409, "POST", "/releases", map[string]any{"version": "1.5.0-rc.1+build.7"})
	for _, m := range []string{"POST", "PATCH", "DELETE"} {
		path := "/releases"
		if m != "POST" {
			path += "/" + id
		}
		if status, _, raw := e.operator.do(m, path, map[string]any{"version": "9.9.9"}); status != 403 {
			t.Errorf("%s %s as operator: %d, want 403: %s", m, path, status, raw)
		}
	}

	// Reading.
	e.analyst.counts(t, "/releases", map[string]int{"": 2, "?channel=beta": 1, "?channel=stable,canary": 1, "?status=withdrawn": 0, "?q=fixture": 1, "?q=1.5.0": 1})
	e.analyst.refused(t, "/releases", "?channel=nightly", "?status=gone", "?cursor=x")
	if versions := e.analyst.pages(t, "/releases", 1, "version"); strings.Join(versions, " ") != "1.5.0-rc.1+build.7 1.4.2" {
		t.Fatalf("release pages: %v", versions)
	}
	if got := data(e.analyst.must(200, "GET", "/releases/"+fixture.String(), nil)); got["version"] != "1.4.2" || got["nodes"] != 1.0 ||
		len(obj(got["manifest"])) != 0 || got["manifest_signature"] != "" || got["signature_status"] != "no_artifacts" {
		t.Fatalf("fixture release: %v", got)
	}

	// Editing.
	patched := data(c.must(200, "PATCH", "/releases/"+id, map[string]any{"channel": "canary", "notes": "Candidate for the canaries.", "version": "9.9.9"}))
	if patched["channel"] != "canary" || patched["version"] != "1.5.0-rc.1+build.7" || patched["notes"] != "Candidate for the canaries." {
		t.Fatalf("patched release: %v", patched)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'release.update' AND entity_id = $1 AND details->'channel'->>'from' = 'beta'
		AND details ? 'notes' AND NOT details ? 'manifest' AND NOT details ? 'status'`, id); n != 1 {
		t.Fatal("patch release: audit row with the diff is missing")
	}
	c.must(200, "PATCH", "/releases/"+id, map[string]any{"channel": "canary"})
	if e.audits("release.update", id) != 1 {
		t.Fatal("a PATCH without a difference wrote an audit row")
	}
	for field, body := range map[string]map[string]any{
		"status":                          {"status": "gone"},
		"channel":                         {"channel": ""},
		"min_protocol":                    {"min_protocol": 2},
		"manifest_signature":              {"manifest_signature": "short"},
		"manifest.artifacts[0].signature": {"manifest": manifest(signedArtifact("1.5.0-rc.1+build.7", stranger, nil))},
	} {
		if status, out, raw := c.do("PATCH", "/releases/"+id, body); status != 400 || problemFields(out) != field {
			t.Errorf("patch release with invalid %s: %d %s", field, status, raw)
		}
	}
	// Before any rollout started the artifacts may still be replaced.
	c.must(200, "PATCH", "/releases/"+id, map[string]any{"manifest": manifest(rc(nil)), "manifest_signature": ""})

	// Validation of a rollout.
	for name, tc := range map[string]struct {
		body  map[string]any
		field string
	}{
		"no release":      {map[string]any{}, "release_id"},
		"unknown release": {map[string]any{"release_id": uuid.NewString()}, "release_id"},
		"percent high":    {map[string]any{"release_id": id, "percent": 101}, "percent"},
		"percent low":     {map[string]any{"release_id": id, "percent": -1}, "percent"},
		"failure share":   {map[string]any{"release_id": id, "max_failure_pct": 200}, "max_failure_pct"},
		"status":          {map[string]any{"release_id": id, "status": "paused"}, "status"},
		"group format":    {map[string]any{"release_id": id, "group_id": "canaries"}, "group_id"},
		"unknown group":   {map[string]any{"release_id": id, "group_id": uuid.NewString()}, "group_id"},
	} {
		status, out, raw := c.do("POST", "/rollouts", tc.body)
		if status != 400 || problemFields(out) != tc.field {
			t.Errorf("create rollout (%s): %d, fields %q, want %q: %s", name, status, problemFields(out), tc.field, raw)
		}
	}
	if status, _, raw := c.do("POST", "/rollouts", `{"release_id":"`+id+`","percent":12.5}`); status != 400 {
		t.Errorf("create rollout with a fractional percentage: %d %s", status, raw)
	}
	if n := e.count(`SELECT count(*) FROM agent_rollouts`); n != 0 {
		t.Fatalf("%d rollouts after refused creates", n)
	}

	ro := data(c.must(201, "POST", "/rollouts", map[string]any{"release_id": id, "group_id": group.String()}))
	rid := ro["id"].(string)
	if ro["status"] != "draft" || ro["group_missing"] != false || ro["percent"] != 0.0 || ro["max_failure_pct"] != 10.0 || ro["started_at"] != nil || ro["finished_at"] != nil ||
		ro["group_name"] != "Canary nodes" || ro["release_version"] != "1.5.0-rc.1+build.7" || ro["release_channel"] != "canary" || ro["created_by"] != c.id.String() {
		t.Fatalf("created rollout: %v", ro)
	}
	if e.audits("rollout.create", rid) != 1 {
		t.Fatal("create rollout: no audit row")
	}
	if status, _, raw := e.operator.do("PATCH", "/rollouts/"+rid, map[string]any{"status": "running"}); status != 403 {
		t.Fatalf("PATCH rollout as operator: %d %s", status, raw)
	}
	for _, to := range []string{"paused", "completed"} {
		c.must(409, "PATCH", "/rollouts/"+rid, map[string]any{"status": to})
	}
	for field, body := range map[string]map[string]any{"status": {"status": "stopped"}, "percent": {"percent": 150}, "max_failure_pct": {"max_failure_pct": -1}} {
		if status, out, raw := c.do("PATCH", "/rollouts/"+rid, body); status != 400 || problemFields(out) != field {
			t.Errorf("patch rollout with invalid %s: %d %s", field, status, raw)
		}
	}

	// Start, pause, resume, complete.
	step := func(body map[string]any, check func(r map[string]any) bool) map[string]any {
		t.Helper()
		got := data(c.must(200, "PATCH", "/rollouts/"+rid, body))
		if !check(got) {
			t.Fatalf("PATCH rollout %v: %v", body, got)
		}
		return got
	}
	started := step(map[string]any{"status": "running", "percent": 25}, func(r map[string]any) bool {
		return r["status"] == "running" && r["percent"] == 25.0 && r["started_at"] != nil && r["finished_at"] == nil
	})
	step(map[string]any{"status": "paused"}, func(r map[string]any) bool { return r["status"] == "paused" && r["finished_at"] == nil })
	c.must(409, "DELETE", "/rollouts/"+rid, nil)
	step(map[string]any{"status": "running"}, func(r map[string]any) bool {
		return r["status"] == "running" && r["started_at"] == started["started_at"]
	})
	step(map[string]any{"percent": 100, "max_failure_pct": 5}, func(r map[string]any) bool { return r["percent"] == 100.0 && r["max_failure_pct"] == 5.0 })
	c.must(409, "DELETE", "/rollouts/"+rid, nil)
	// A release in use stays, and its artifacts are fixed once a rollout started.
	c.must(409, "DELETE", "/releases/"+id, nil)
	c.must(409, "PATCH", "/releases/"+id, map[string]any{"manifest": manifest(rc(map[string]any{"size": 1}))})
	c.must(200, "PATCH", "/releases/"+id, map[string]any{"notes": "Notes can still change."})
	step(map[string]any{"status": "completed"}, func(r map[string]any) bool { return r["status"] == "completed" && r["finished_at"] != nil })
	c.must(409, "PATCH", "/rollouts/"+rid, map[string]any{"percent": 50})
	c.must(409, "PATCH", "/rollouts/"+rid, map[string]any{"status": "running"})
	if e.audits("rollout.update", rid) != 5 {
		t.Fatalf("%d audit rows for five changes of the rollout", e.audits("rollout.update", rid))
	}
	if got := data(e.analyst.must(200, "GET", "/releases/"+id, nil)); got["rollouts"] != 1.0 {
		t.Fatalf("release with a rollout: %v", got)
	}

	// Withdrawing a release aborts what is running or paused.
	running := data(c.must(201, "POST", "/rollouts", map[string]any{"release_id": id, "status": "running", "percent": 10}))["id"].(string)
	paused := data(c.must(201, "POST", "/rollouts", map[string]any{"release_id": id, "status": "running"}))["id"].(string)
	c.must(200, "PATCH", "/rollouts/"+paused, map[string]any{"status": "paused"})
	draft := data(c.must(201, "POST", "/rollouts", map[string]any{"release_id": id}))["id"].(string)
	e.analyst.counts(t, "/rollouts", map[string]int{"": 4, "?status=running": 1, "?status=draft,paused": 2, "?release=" + id: 4,
		"?release=" + fixture.String(): 0, "?group=" + group.String(): 1})
	e.analyst.refused(t, "/rollouts", "?status=stopped", "?release=x", "?group=x", "?cursor=x")
	if ids := e.analyst.pages(t, "/rollouts", 3, "id"); len(ids) != 4 || distinct(ids) != 4 || ids[0] != draft {
		t.Fatalf("rollout pages: %v", ids)
	}
	if got := data(e.analyst.must(200, "GET", "/rollouts/"+running, nil)); got["status"] != "running" || got["group_id"] != nil || got["group_name"] != nil {
		t.Fatalf("rollout to all nodes: %v", got)
	}
	withdrawn := data(c.must(200, "PATCH", "/releases/"+id, map[string]any{"status": "withdrawn"}))
	if withdrawn["status"] != "withdrawn" {
		t.Fatalf("withdrawn release: %v", withdrawn)
	}
	if n := e.count(`SELECT count(*) FROM agent_rollouts WHERE id = ANY($1::uuid[]) AND status = 'aborted' AND finished_at IS NOT NULL`, []string{running, paused}); n != 2 {
		t.Fatalf("%d rollouts aborted by the withdrawal, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'release.update' AND entity_id = $1 AND details->>'rollouts_aborted' = '2'`, id); n != 1 {
		t.Fatal("withdrawal: the audit row does not name the aborted rollouts")
	}
	c.must(409, "PATCH", "/rollouts/"+draft, map[string]any{"status": "running"})
	c.must(409, "POST", "/rollouts", map[string]any{"release_id": id})
	e.analyst.counts(t, "/releases", map[string]int{"?status=withdrawn": 1, "?status=available": 1})

	// Deleting.
	for _, x := range []string{rid, running, paused, draft} {
		c.must(204, "DELETE", "/rollouts/"+x, nil)
	}
	c.must(404, "DELETE", "/rollouts/"+rid, nil)
	c.must(404, "GET", "/rollouts/"+rid, nil)
	c.must(404, "PATCH", "/rollouts/"+uuid.NewString(), map[string]any{"percent": 1})
	if e.audits("rollout.delete", "") != 4 {
		t.Fatal("delete rollouts: audit rows missing")
	}
	c.must(204, "DELETE", "/releases/"+id, nil)
	c.must(404, "GET", "/releases/"+id, nil)
	c.must(404, "DELETE", "/releases/"+id, nil)
	c.must(404, "PATCH", "/releases/not-a-uuid", map[string]any{"notes": "x"})
	if e.audits("release.delete", id) != 1 || e.count(`SELECT count(*) FROM agent_releases`) != 1 {
		t.Fatal("delete release: row or audit row not as expected")
	}

	// A rollout whose group is deleted reaches nobody and says so; it does
	// not become a rollout to all nodes.
	gone := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO node_groups (id, slug, name) VALUES ($1, 'gone', 'Gone')`, gone)
	orphan := data(c.must(201, "POST", "/rollouts", map[string]any{"release_id": fixture.String(), "group_id": gone.String()}))["id"].(string)
	e.exec(`DELETE FROM node_groups WHERE id = $1`, gone)
	if got := data(e.analyst.must(200, "GET", "/rollouts/"+orphan, nil)); got["group_id"] != nil || got["group_missing"] != true {
		t.Fatalf("rollout of a deleted group: %v", got)
	}
}
