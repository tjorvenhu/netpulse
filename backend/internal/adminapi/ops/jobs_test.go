package ops

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
)

func onlineNodes(w *testworld.World, country string) []testworld.Node {
	var out []testworld.Node
	for _, n := range w.Nodes {
		if n.Online() && (country == "" || n.Country == country) {
			out = append(out, n)
		}
	}
	return out
}

func TestMeasurements(t *testing.T) {
	e := newEnv(t, withWorld())
	analyst := e.signIn(auth.RoleAnalyst)
	node := onlineNodes(e.world, "DE")[0]

	// Cursor pagination over one node's last hour: 5 assignments, one row
	// every 5 minutes, so 60 rows, each exactly once and newest first.
	seen := map[string]bool{}
	var last time.Time
	path := "/measurements?node=" + node.ID.String() + "&limit=7"
	for pages := 0; path != ""; pages++ {
		if pages > 20 {
			t.Fatal("pagination does not end")
		}
		res := analyst.must(200, "GET", path, nil)
		for _, raw := range list(res) {
			row := raw.(map[string]any)
			id := row["result_id"].(string)
			if seen[id] {
				t.Fatalf("row %s returned twice", id)
			}
			seen[id] = true
			at, err := time.Parse(time.RFC3339, row["started_at"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if !last.IsZero() && at.After(last) {
				t.Fatalf("rows not newest first: %s after %s", at, last)
			}
			last = at
			if n := row["node"].(map[string]any); n["id"] != node.ID.String() || n["name"] != node.Name {
				t.Fatalf("node of row: %v", n)
			}
		}
		path = ""
		if c := nextCursor(res); c != "" {
			path = "/measurements?node=" + node.ID.String() + "&limit=7&cursor=" + url.QueryEscape(c)
		}
	}
	if len(seen) != 60 {
		t.Fatalf("walked %d rows, want 60", len(seen))
	}

	// Filters: the failing Quad9 rows from German nodes.
	quad9 := e.world.Target("quad9-dns")
	res := analyst.must(200, "GET", "/measurements?target="+quad9.ID.String()+"&country=DE&success=false&error_class=timeout&limit=200", nil)
	rows := list(res)
	if len(rows) == 0 {
		t.Fatal("no failing Quad9 rows")
	}
	for _, raw := range rows {
		row := raw.(map[string]any)
		if row["success"] != false || row["error_class"] != "timeout" || row["type"] != "dns" || row["latency_ms"] != nil ||
			row["target"].(map[string]any)["name"] != quad9.Name {
			t.Fatalf("filtered row: %v", row)
		}
	}
	if res := analyst.must(200, "GET", "/measurements?type=http&country=JP&limit=200", nil); len(list(res)) == 0 {
		t.Fatal("no http rows from Japan")
	} else {
		for _, raw := range list(res) {
			if raw.(map[string]any)["type"] != "http" {
				t.Fatalf("type filter: %v", raw)
			}
		}
	}

	// The window: rows 24 hours back are outside the default hour, a window
	// over 24 hours is refused before ClickHouse is asked.
	from := e.now.Add(-27 * time.Hour).Format(time.RFC3339)
	to := e.now.Add(-23 * time.Hour).Format(time.RFC3339)
	if res := analyst.must(200, "GET", "/measurements?node="+node.ID.String()+"&from="+from+"&to="+to+"&limit=200", nil); len(list(res)) != 60 {
		t.Fatalf("day-old window: %d rows, want 60", len(list(res)))
	}
	from = e.now.Add(-25 * time.Hour).Format(time.RFC3339)
	if res := analyst.must(400, "GET", "/measurements?from="+from, nil); problemFields(res) != "from" {
		t.Fatalf("window over 24 hours: %v", res)
	}
	if res := analyst.must(400, "GET", "/measurements?error_class=x'%20OR%201=1", nil); problemFields(res) != "error_class" {
		t.Fatalf("bad error class: %v", res)
	}
	analyst.must(400, "GET", "/measurements?limit=201", nil)
	analyst.must(400, "GET", "/measurements?cursor=garbage", nil)
}

func TestJobs(t *testing.T) {
	e := newEnv(t, withWorld())
	op := e.signIn(auth.RoleOperator)
	analyst := e.signIn(auth.RoleAnalyst)
	de := onlineNodes(e.world, "DE")
	cf := e.world.Target("cloudflare-dns")
	var quarantined uuid.UUID
	for _, n := range e.world.Nodes {
		if n.Status == "quarantined" {
			quarantined = n.ID
		}
	}
	body := func(mod func(m map[string]any)) map[string]any {
		m := map[string]any{"node_ids": []string{de[0].ID.String(), de[1].ID.String()}, "target_id": cf.ID.String(),
			"measurement_type": "dns", "params": map[string]any{"qname": "example.com", "qtype": "A"}}
		if mod != nil {
			mod(m)
		}
		return m
	}

	// Caps and refusals.
	many := make([]string, maxJobNodes+1)
	for i := range many {
		many[i] = uuid.NewString()
	}
	for name, c := range map[string]struct {
		mod   func(m map[string]any)
		field string
	}{
		"too many nodes":      {func(m map[string]any) { m["node_ids"] = many }, "node_ids"},
		"no nodes":            {func(m map[string]any) { m["node_ids"] = []string{} }, "node_ids"},
		"not after too far":   {func(m map[string]any) { m["not_after"] = e.now.Add(2 * time.Hour).Format(time.RFC3339) }, "not_after"},
		"repeat":              {func(m map[string]any) { m["repeat"] = maxJobRepeat + 1 }, "repeat"},
		"retries":             {func(m map[string]any) { m["max_retries"] = maxJobRetries + 1 }, "max_retries"},
		"bad type":            {func(m map[string]any) { m["measurement_type"] = "shell" }, "measurement_type"},
		"bad params":          {func(m map[string]any) { m["params"] = map[string]any{"qname": "example.com", "qtype": "ANY"} }, "params"},
		"ip version":          {func(m map[string]any) { m["ip_version"] = 5 }, "ip_version"},
		"pending target":      {func(m map[string]any) { m["target_id"] = e.world.Target("pending-target").ID.String() }, "target_id"},
		"disabled target":     {func(m map[string]any) { m["target_id"] = e.world.Target("disabled-target").ID.String() }, "target_id"},
		"type not offered":    {func(m map[string]any) { m["target_id"] = e.world.Target("aws-eu-central-1").ID.String() }, "target_id"},
		"unknown node":        {func(m map[string]any) { m["node_ids"] = []string{uuid.NewString()} }, "node_ids"},
		"capability missing":  {func(m map[string]any) { m["measurement_type"] = "traceroute"; m["params"] = map[string]any{} }, "node_ids"},
		"quarantined node":    {func(m map[string]any) { m["node_ids"] = []string{quarantined.String()} }, "node_ids"},
		"bad idempotency key": {func(m map[string]any) { m["idempotency_key"] = "a b" }, "idempotency_key"},
	} {
		res := op.must(400, "POST", "/jobs", body(c.mod))
		if !strings.Contains(problemFields(res), c.field) {
			t.Errorf("%s: fields %q, want %s: %v", name, problemFields(res), c.field, res)
		}
	}
	if n := e.count(`SELECT count(*) FROM measurement_jobs`); n != 0 {
		t.Fatalf("refused requests created %d jobs", n)
	}

	// A valid request: one job per node, plan bumps for exactly those nodes,
	// one audit row.
	before := e.planVersions()
	audits := e.auditTotal()
	res := op.must(201, "POST", "/jobs", body(func(m map[string]any) { m["idempotency_key"] = "check-1"; m["repeat"] = 2 }))
	jobs := list(res)
	if len(jobs) != 2 {
		t.Fatalf("jobs: %v", res)
	}
	for _, raw := range jobs {
		j := raw.(map[string]any)
		if j["status"] != "queued" || j["measurement_type"] != "dns" || j["target"].(map[string]any)["id"] != cf.ID.String() ||
			j["repeat"] != float64(2) || j["created_by"] != op.id.String() {
			t.Fatalf("job: %v", j)
		}
		notAfter, _ := time.Parse(time.RFC3339, j["not_after"].(string))
		if d := notAfter.Sub(e.now); d != defaultJobValidity {
			t.Fatalf("default validity %s", d)
		}
	}
	e.bumped("job create", before, map[uuid.UUID]bool{de[0].ID: true, de[1].ID: true})
	if e.auditTotal() != audits+1 || e.audits("job.create", cf.ID.String()) != 1 {
		t.Fatal("job create must write one audit row")
	}

	// The same idempotency key returns the first jobs and creates nothing.
	res = op.must(200, "POST", "/jobs", body(func(m map[string]any) { m["idempotency_key"] = "check-1" }))
	if len(list(res)) != 2 || e.count(`SELECT count(*) FROM measurement_jobs`) != 2 {
		t.Fatalf("idempotent replay: %v", res)
	}

	// List and filters.
	if res := analyst.must(200, "GET", "/jobs?node="+de[0].ID.String(), nil); len(list(res)) != 1 {
		t.Fatalf("jobs of one node: %v", res)
	}
	if res := analyst.must(200, "GET", "/jobs?status=queued&type=dns&limit=1", nil); len(list(res)) != 1 || nextCursor(res) == "" {
		t.Fatalf("first page: %v", res)
	} else if res2 := analyst.must(200, "GET", "/jobs?status=queued&type=dns&limit=1&cursor="+url.QueryEscape(nextCursor(res)), nil); len(list(res2)) != 1 ||
		list(res2)[0].(map[string]any)["id"] == list(res)[0].(map[string]any)["id"] || nextCursor(res2) != "" {
		t.Fatalf("second page: %v", res2)
	}
	analyst.must(403, "POST", "/jobs", body(nil))

	// Cancel: once, and only while open.
	id := jobs[0].(map[string]any)["id"].(string)
	node := uuid.MustParse(jobs[0].(map[string]any)["node"].(map[string]any)["id"].(string))
	before = e.planVersions()
	if j := data(op.must(200, "POST", "/jobs/"+id+"/cancel", nil)); j["status"] != "cancelled" || j["completed_at"] == nil {
		t.Fatalf("cancelled job: %v", j)
	}
	e.bumped("job cancel", before, map[uuid.UUID]bool{node: true})
	op.must(409, "POST", "/jobs/"+id+"/cancel", nil)
	op.must(404, "POST", "/jobs/"+uuid.NewString()+"/cancel", nil)
	if e.audits("job.cancel", id) != 1 {
		t.Fatal("cancel must write an audit row")
	}

	// The per-node cap of open jobs.
	e.exec(`INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, config_version, params, status, not_before, not_after)
		SELECT gen_random_uuid(), $1, $2, 'dns', 1, '{}', 'queued', now(), now() + interval '30 minutes' FROM generate_series(1, $3)`,
		de[2].ID, cf.ID, maxOpenJobsPerNode)
	res = op.must(400, "POST", "/jobs", body(func(m map[string]any) { m["node_ids"] = []string{de[2].ID.String()} }))
	if !strings.Contains(fmt.Sprint(res["errors"]), "open jobs") {
		t.Fatalf("open job cap: %v", res)
	}

	// No jobs while the emergency stop holds.
	e.exec(`INSERT INTO system_settings (key, value) VALUES ('scheduler.emergency_stop', 'true')
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)
	op.must(409, "POST", "/jobs", body(nil))
}

func TestCampaigns(t *testing.T) {
	e := newEnv(t, withWorld())
	op := e.signIn(auth.RoleOperator)
	analyst := e.signIn(auth.RoleAnalyst)
	quad9, cf := e.world.Target("quad9-dns"), e.world.Target("cloudflare-dns")
	ends := e.now.Add(48 * time.Hour).Format(time.RFC3339)
	body := func(mod func(m map[string]any)) map[string]any {
		m := map[string]any{"name": "Resolver check", "measurement_type": "dns", "params": map[string]any{"qname": "example.com"},
			"target_ids": []string{quad9.ID.String(), cf.ID.String()}, "node_selector": map[string]any{"countries": []string{"DE"}},
			"ends_at": ends}
		if mod != nil {
			mod(m)
		}
		return m
	}
	for name, c := range map[string]struct {
		mod   func(m map[string]any)
		field string
	}{
		"too long":        {func(m map[string]any) { m["ends_at"] = e.now.Add(8 * 24 * time.Hour).Format(time.RFC3339) }, "ends_at"},
		"no end":          {func(m map[string]any) { delete(m, "ends_at") }, "ends_at"},
		"too many jobs":   {func(m map[string]any) { m["max_jobs"] = maxCampaignJobs + 1 }, "max_jobs"},
		"no targets":      {func(m map[string]any) { m["target_ids"] = []string{} }, "target_ids"},
		"pending target":  {func(m map[string]any) { m["target_ids"] = []string{e.world.Target("pending-target").ID.String()} }, "target_ids"},
		"unknown kind":    {func(m map[string]any) { m["kind"] = "forever" }, "kind"},
		"unknown country": {func(m map[string]any) { m["node_selector"] = map[string]any{"countries": []string{"Germany"}} }, "node_selector.countries"},
		"incident":        {func(m map[string]any) { m["incident_id"] = uuid.NewString() }, "incident_id"},
	} {
		res := op.must(400, "POST", "/campaigns", body(c.mod))
		if !strings.Contains(problemFields(res), c.field) {
			t.Errorf("%s: fields %q, want %s: %v", name, problemFields(res), c.field, res)
		}
	}
	analyst.must(403, "POST", "/campaigns", body(nil))

	created := data(op.must(201, "POST", "/campaigns", body(func(m map[string]any) { m["incident_id"] = e.world.Incidents[0].ID.String() })))
	id := created["id"].(string)
	if created["status"] != "scheduled" || created["kind"] != "manual" || created["max_jobs"] != float64(defaultCampaignJobs) ||
		len(created["targets"].([]any)) != 2 || created["live"].(map[string]any)["jobs"] != float64(0) {
		t.Fatalf("created campaign: %v", created)
	}
	if e.audits("campaign.create", id) != 1 {
		t.Fatal("create must write an audit row")
	}

	if res := analyst.must(200, "GET", "/campaigns", nil); len(list(res)) != 2 {
		t.Fatalf("campaigns: %v", res)
	}
	if res := analyst.must(200, "GET", "/campaigns?status=running&kind=diagnostic", nil); len(list(res)) != 1 {
		t.Fatalf("filtered campaigns: %v", res)
	}
	if c := data(analyst.must(200, "GET", "/campaigns/"+id, nil)); c["name"] != "Resolver check" || c["incident_id"] != e.world.Incidents[0].ID.String() {
		t.Fatalf("campaign: %v", c)
	}
	analyst.must(404, "GET", "/campaigns/"+uuid.NewString(), nil)

	// Edits: rename, pause; the type stays; jobs of a paused campaign move the
	// plan of the nodes that hold them.
	if c := data(op.must(200, "PATCH", "/campaigns/"+id, map[string]any{"name": "Resolver check 2", "max_jobs": 300})); c["name"] != "Resolver check 2" || c["max_jobs"] != float64(300) {
		t.Fatalf("renamed: %v", c)
	}
	op.must(400, "PATCH", "/campaigns/"+id, map[string]any{"measurement_type": "ping"})
	op.must(400, "PATCH", "/campaigns/"+id, map[string]any{"status": "running"})
	node := onlineNodes(e.world, "DE")[0]
	e.exec(`INSERT INTO measurement_jobs (id, campaign_id, node_id, target_id, measurement_type, config_version, params, status, not_before, not_after)
		VALUES (gen_random_uuid(), $1, $2, $3, 'dns', 1, '{}', 'queued', now(), now() + interval '30 minutes')`, uuid.MustParse(id), node.ID, quad9.ID)
	before := e.planVersions()
	if c := data(op.must(200, "PATCH", "/campaigns/"+id, map[string]any{"status": "paused"})); c["status"] != "paused" || c["live"].(map[string]any)["jobs"] != float64(1) {
		t.Fatalf("paused: %v", c)
	}
	e.bumped("campaign pause", before, map[uuid.UUID]bool{node.ID: true})

	// Cancel ends the open jobs; a cancelled campaign does not change again.
	c := data(op.must(200, "PATCH", "/campaigns/"+id, map[string]any{"status": "cancelled"}))
	if c["status"] != "cancelled" || c["live"].(map[string]any)["by_status"].(map[string]any)["cancelled"] != float64(1) {
		t.Fatalf("cancelled: %v", c)
	}
	op.must(409, "PATCH", "/campaigns/"+id, map[string]any{"name": "again"})
	if n := e.audits("campaign.update", id); n != 3 {
		t.Fatalf("update audit rows: %d, want 3", n)
	}

	// A running campaign is not deleted; a cancelled one goes with its jobs.
	running := e.text(`SELECT id::text FROM measurement_campaigns WHERE status = 'running'`)
	op.must(409, "DELETE", "/campaigns/"+running, nil)
	op.must(204, "DELETE", "/campaigns/"+id, nil)
	if e.count(`SELECT count(*) FROM measurement_jobs WHERE campaign_id = $1`, uuid.MustParse(id)) != 0 || e.audits("campaign.delete", id) != 1 {
		t.Fatal("delete must remove the jobs and write an audit row")
	}
	op.must(404, "DELETE", "/campaigns/"+id, nil)
}
