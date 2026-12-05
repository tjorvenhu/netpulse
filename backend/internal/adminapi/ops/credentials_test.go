package ops

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

type recordingSyncer struct{ started chan string }

func (s recordingSyncer) SyncSource(_ context.Context, id string) (uuid.UUID, error) {
	s.started <- id
	return uuid.Must(uuid.NewV7()), nil
}

func credentialOf(t *testing.T, rows []any, slot string) map[string]any {
	t.Helper()
	for _, r := range rows {
		m := r.(map[string]any)
		if m["source_id"].(string)+"/"+m["key"].(string) == slot {
			return m
		}
	}
	t.Fatalf("no credential %s in %v", slot, rows)
	return nil
}

const (
	radarToken = "cf-radar-token-0123456789-WXYZ"
	envPDBKey  = "env-pdb-key-abcdefgh-1234"
)

// Credentials are write-only: set and list answer with origin and hint, the
// value is in no response and in no audit row, the environment is the
// fallback, and only administrators change them.
func TestSourceCredentials(t *testing.T) {
	syncer := recordingSyncer{started: make(chan string, 4)}
	env := map[string]string{"NETPULSE_PEERINGDB_API_KEY": envPDBKey}
	e := newEnv(t, withDeps(func(d *core.Deps) {
		d.Options.Getenv = func(k string) string { return env[k] }
		d.Discovery = syncer
	}))
	analyst, operator, admin := e.signIn(auth.RoleAnalyst), e.signIn(auth.RoleOperator), e.signIn(auth.RoleAdministrator)
	e.exec(`INSERT INTO external_sources (id, name, kind, url, license, license_url, attribution, commercial_use, enabled, sync_interval_sec, health, last_error)
		VALUES ('cloudflare_radar', 'Cloudflare Radar', 'outage', 'https://radar.cloudflare.com', 'CC BY-NC 4.0', '', '', 'forbidden', true, 3600, 'unknown',
		'not configured: NETPULSE_CLOUDFLARE_RADAR_TOKEN is not set')`)

	rows := list(analyst.must(200, "GET", "/discovery/credentials", nil))
	if len(rows) != 4 {
		t.Fatalf("%d credentials", len(rows))
	}
	pdb := credentialOf(t, rows, "peeringdb/api_key")
	if pdb["origin"] != "environment" || pdb["set"] != true || pdb["hint"] != "…1234" || pdb["value"] != nil ||
		pdb["env"] != "NETPULSE_PEERINGDB_API_KEY" || pdb["env_set"] != true || pdb["secret"] != true || pdb["updated_at"] != nil {
		t.Fatalf("peeringdb from the environment: %v", pdb)
	}
	radar := credentialOf(t, rows, "cloudflare_radar/api_token")
	if radar["origin"] != "unset" || radar["set"] != false || radar["env_set"] != false || radar["hint"] != nil || radar["required"] != true {
		t.Fatalf("radar unset: %v", radar)
	}
	if rv := credentialOf(t, rows, "routeviews/collectors"); rv["secret"] != false || rv["applies"] != "next_poll" || rv["value"] != nil {
		t.Fatalf("routeviews unset: %v", rv)
	}

	path := "/discovery/sources/cloudflare_radar/credentials/api_token"
	body := map[string]any{"value": radarToken}
	for _, c := range []*client{analyst, operator} {
		if status, _, _ := c.do("PUT", path, body); status != 403 {
			t.Errorf("%s: PUT status %d", c.email, status)
		}
		if status, _, _ := c.do("DELETE", path, nil); status != 403 {
			t.Errorf("%s: DELETE status %d", c.email, status)
		}
	}
	for _, c := range []struct {
		path  string
		value string
		want  int
	}{
		{"/discovery/sources/cloudflare_radar/credentials/nope", radarToken, 404},
		{"/discovery/sources/nope/credentials/api_token", radarToken, 404},
		{path, "short", 400},
		{path, "with space inside", 400},
		{path, "line\nbreak-inside", 400},
		{"/discovery/sources/routeviews/credentials/collectors", "rrc00", 400},
	} {
		status, out, raw := admin.do("PUT", c.path, map[string]any{"value": c.value})
		if status != c.want {
			t.Errorf("PUT %s %q: status %d, want %d: %s", c.path, c.value, status, c.want, raw)
		}
		if c.want == 400 && problemFields(out) != "value" {
			t.Errorf("PUT %q: fields %s", c.value, problemFields(out))
		}
		if strings.Contains(raw, c.value) && c.value != "rrc00" {
			t.Errorf("the problem repeats the value: %s", raw)
		}
	}

	status, out, raw := admin.do("PUT", path, map[string]any{"value": "  " + radarToken + "\n"})
	if status != 200 {
		t.Fatalf("PUT: %d %s", status, raw)
	}
	if strings.Contains(raw, radarToken) || strings.Contains(raw, "0123456789") {
		t.Fatalf("the answer contains the token: %s", raw)
	}
	cred := data(out)["credential"].(map[string]any)
	if cred["origin"] != "stored" || cred["hint"] != "…WXYZ" || cred["value"] != nil || cred["updated_at"] == nil ||
		cred["updated_by"].(map[string]any)["id"] != admin.id.String() || data(out)["sync_started"] != true {
		t.Fatalf("after PUT: %s", raw)
	}
	select {
	case id := <-syncer.started:
		if id != "cloudflare_radar" {
			t.Fatalf("sync started for %s", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no sync after the token of a waiting source was set")
	}

	// Replacing it does not start another sync: the source is not waiting
	// once the runner has seen the token (here: last_error cleared).
	e.exec(`UPDATE external_sources SET last_error = '' WHERE id = 'cloudflare_radar'`)
	admin.must(200, "PUT", path, map[string]any{"value": radarToken + "-2"})
	select {
	case id := <-syncer.started:
		t.Fatalf("unexpected sync of %s", id)
	case <-time.After(100 * time.Millisecond):
	}

	_, _, raw = analyst.do("GET", "/discovery/credentials", nil)
	if strings.Contains(raw, radarToken) {
		t.Fatalf("the list contains the token: %s", raw)
	}
	if n := e.audits("discovery.credential.set", "cloudflare_radar"); n != 2 {
		t.Fatalf("%d set audits", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE details::text LIKE '%' || $1 || '%'`, "0123456789"); n != 0 {
		t.Fatal("an audit row contains the token")
	}
	if got := e.text(`SELECT details->>'slot' || ' ' || (details->>'sync_requested') FROM audit_logs WHERE action = 'discovery.credential.set' ORDER BY at LIMIT 1`); got != "cloudflare_radar/api_token true" {
		t.Fatalf("audit details %q", got)
	}

	// PeeringDB: the stored key wins over the environment, removing it brings the environment back.
	pdbPath := "/discovery/sources/peeringdb/credentials/api_key"
	cred = data(admin.must(200, "PUT", pdbPath, map[string]any{"value": "gui-pdb-key-abcdefgh-9876"}))["credential"].(map[string]any)
	if cred["origin"] != "stored" || cred["hint"] != "…9876" {
		t.Fatalf("stored over environment: %v", cred)
	}
	admin.must(204, "DELETE", pdbPath, nil)
	admin.must(204, "DELETE", pdbPath, nil) // nothing stored: still 204, no audit row
	pdb = credentialOf(t, list(analyst.must(200, "GET", "/discovery/credentials", nil)), "peeringdb/api_key")
	if pdb["origin"] != "environment" || pdb["hint"] != "…1234" || pdb["updated_by"] != nil {
		t.Fatalf("after DELETE: %v", pdb)
	}
	if n := e.audits("discovery.credential.clear", "peeringdb"); n != 1 {
		t.Fatalf("%d clear audits", n)
	}

	// The collector list is not secret: it is returned and audited in full.
	rvPath := "/discovery/sources/routeviews/credentials/collectors"
	cred = data(admin.must(200, "PUT", rvPath, map[string]any{"value": "route-views2, route-views.linx"}))["credential"].(map[string]any)
	if cred["value"] != "route-views.linx,route-views2" || cred["hint"] != nil || cred["origin"] != "stored" {
		t.Fatalf("collectors: %v", cred)
	}
	if got := e.text(`SELECT details->>'value' FROM audit_logs WHERE action = 'discovery.credential.set' AND entity_id = 'routeviews'`); got != "route-views.linx,route-views2" {
		t.Fatalf("collector audit value %q", got)
	}
	if n := e.count(`SELECT count(*) FROM source_credentials`); n != 2 {
		t.Fatalf("%d stored rows", n)
	}
}

// Without a usable secret key nothing can be stored; the list still works.
func TestSourceCredentialsWithoutKey(t *testing.T) {
	e := newEnv(t, withDeps(func(d *core.Deps) { d.Options.SecretKey = nil }))
	admin := e.signIn(auth.RoleAdministrator)
	admin.must(200, "GET", "/discovery/credentials", nil)
	admin.must(503, "PUT", "/discovery/sources/peeringdb/credentials/api_key", map[string]any{"value": "gui-pdb-key-abcdefgh-9876"})
}
