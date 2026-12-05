package adminapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/updater"
)

// TestServerUpdate covers GET and POST /system/update with a host updater
// directory: who may read and request, the audit row, the request file, the
// refusal of a second request and the overview alert.
func TestServerUpdate(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{updater.StateDir, updater.RequestDir} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var e *env
	e = newEnv(t, withDeps(func(d *Deps) {
		d.Updater = updater.New(updater.Deps{Dir: dir, Version: "v1.2.3", Clock: func() time.Time { return e.now }})
	}))
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, updater.StateDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(updater.UpdaterFile, `{"updater_version":1,"heartbeat_at":"`+e.now.Add(-time.Hour).Format(time.RFC3339)+`","host_version":"1.2.3"}`)
	write(updater.AvailableFile, `{"version":"1.3.0","published_at":"2026-12-01T08:00:00Z","html_url":"https://github.com/o/r/releases/tag/v1.3.0","notes":"Fixes.","verified":true}`)

	var st contract.ServerUpdateStatus
	e.get("/system/update").data(t, &st)
	if !st.Enabled || !st.UpdaterInstalled || st.InstalledVersion != "1.2.3" || !st.UpdateAvailable || !st.CanRequest || st.Available == nil {
		t.Fatalf("status: %+v", st)
	}

	var ov contract.AdminOverview
	e.get("/overview").data(t, &ov)
	found := false
	for _, a := range ov.Alerts {
		if a.Code == "update_available" {
			found = a.Params["version"] == "1.3.0" && a.Params["installed"] == "1.2.3" && a.Href != nil && *a.Href == "/update"
		}
	}
	if !found {
		t.Fatalf("no update_available alert in %+v", ov.Alerts)
	}

	body := contract.ServerUpdateRequest{Version: "1.3.0"}
	for _, role := range []auth.Role{auth.RoleAnalyst, auth.RoleOperator, auth.RoleAdministrator} {
		if res := e.do("POST", "/system/update", role, body); res.status != 403 {
			t.Errorf("%s: %d %s", role, res.status, res.raw)
		}
	}
	if res := e.do("POST", "/system/update", auth.RoleSuperAdmin, contract.ServerUpdateRequest{Version: "9.9.9"}); res.status != 400 {
		t.Fatalf("unknown version: %d %s", res.status, res.raw)
	}
	res := e.do("POST", "/system/update", auth.RoleSuperAdmin, body)
	if res.status != 202 {
		t.Fatalf("request: %d %s", res.status, res.raw)
	}
	var job contract.ServerUpdateJob
	res.data(t, &job)
	if job.State != updater.StateRequested || job.Version != "1.3.0" {
		t.Fatalf("job: %+v", job)
	}
	if n := e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = 'system.update_request' AND entity_id = $1 AND details->>'version' = '1.3.0'`, job.ID); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
	raw, err := os.ReadFile(filepath.Join(dir, updater.RequestDir, updater.RequestFile))
	if err != nil {
		t.Fatal(err)
	}
	var req map[string]string
	if err := json.Unmarshal(raw, &req); err != nil || req["id"] != job.ID || req["version"] != "1.3.0" {
		t.Fatalf("request file %s", raw)
	}
	if res := e.do("POST", "/system/update", auth.RoleSuperAdmin, body); res.status != 409 {
		t.Fatalf("second request: %d %s", res.status, res.raw)
	}
	e.get("/system/update").data(t, &st)
	if st.Job == nil || st.Job.ID != job.ID || st.CanRequest || st.BlockedReason == nil || *st.BlockedReason != updater.BlockRunning {
		t.Fatalf("status after the request: %+v", st)
	}
}

// TestServerUpdateDisabled: without a directory the route reports the
// feature as off and refuses requests.
func TestServerUpdateDisabled(t *testing.T) {
	e := newEnv(t)
	var st contract.ServerUpdateStatus
	e.get("/system/update").data(t, &st)
	if st.Enabled || st.CanRequest || st.BlockedReason == nil || *st.BlockedReason != updater.BlockDisabled || st.InstalledVersion != "1.2.3" {
		t.Fatalf("%+v", st)
	}
	if res := e.do("POST", "/system/update", auth.RoleSuperAdmin, contract.ServerUpdateRequest{Version: "1.3.0"}); res.status != 409 {
		t.Fatalf("request: %d %s", res.status, res.raw)
	}
}
