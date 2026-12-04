// Package testworld seeds a small but realistic NetPulse world into the
// throwaway databases of an integration test: contributors, nodes in several
// countries and networks, anchors, targets, plans, assignments, incidents,
// routing events and a few thousand measurements, so that the rollups of
// ClickHouse fill through their materialized views.
//
// The world is deterministic apart from the generated UUIDs. Tests of the
// public API use World.Secrets to assert that nothing private leaks.
package testworld

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Owner is a contributor account that owns nodes.
type Owner struct {
	ID    uuid.UUID
	Email string
}

// Node is a seeded node.
type Node struct {
	ID          uuid.UUID
	Name        string
	DisplayName string
	PublicID    string
	Status      string
	Ownership   string
	Role        string
	Visibility  string
	Owner       *Owner
	Country     string
	City        string
	ASN         int64
	NetworkType string
	IPv4, IPv6  string
	PrefixV4    string
	Lat, Lon    float64
	HasIPv6     bool
}

// Online reports whether the node is seeded as online.
func (n Node) Online() bool { return n.Status == "online" }

// Target is a seeded target.
type Target struct {
	ID       uuid.UUID
	Slug     string
	Name     string
	Category string
	Host     string
	Provider string
	Status   string
}

// Incident is a seeded incident.
type Incident struct {
	ID         uuid.UUID
	PublicID   string
	Title      string
	Status     string
	Visibility string
}

// World is everything Seed created.
type World struct {
	Now          time.Time
	Owners       []Owner
	Nodes        []Node
	Targets      []Target
	Plans        []uuid.UUID
	Incidents    []Incident
	GroupStatic  uuid.UUID
	GroupDynamic uuid.UUID
	Measurements int
}

// Secret is a string that must never appear in a public response.
type Secret struct {
	Kind  string
	Value string
}

// InternalIncidentMarker is part of the title of the incident with internal
// visibility.
const InternalIncidentMarker = "INTERNAL-ONLY-MARKER"

// Secrets lists what the public API must not reveal: addresses and prefixes
// of every node, and for community nodes also the UUID, the internal name,
// the operator-chosen name, the exact coordinates and the owner. Anchors are
// platform infrastructure: their identity may show, their exact position and
// addresses may not.
func (w *World) Secrets() []Secret {
	var out []Secret
	add := func(kind, v string) {
		if v != "" {
			out = append(out, Secret{kind, v})
		}
	}
	for _, n := range w.Nodes {
		add("node IPv4", n.IPv4)
		add("node IPv6", n.IPv6)
		add("node prefix", n.PrefixV4)
		add("exact latitude", fmt.Sprintf("%.4f", n.Lat))
		add("exact longitude", fmt.Sprintf("%.4f", n.Lon))
		if n.Ownership != "community" {
			continue
		}
		add("node UUID", n.ID.String())
		add("internal node name", n.Name)
		add("node display name", n.DisplayName)
	}
	for _, o := range w.Owners {
		add("owner email", o.Email)
		add("owner user ID", o.ID.String())
	}
	add("internal incident", InternalIncidentMarker)
	return out
}

// Node returns the node with the given internal name.
func (w *World) Node(name string) Node {
	for _, n := range w.Nodes {
		if n.Name == name {
			return n
		}
	}
	panic("testworld: no node " + name)
}

// Target returns the target with the given slug.
func (w *World) Target(slug string) Target {
	for _, t := range w.Targets {
		if t.Slug == slug {
			return t
		}
	}
	panic("testworld: no target " + slug)
}

// NodesOf returns the nodes owned by an owner.
func (w *World) NodesOf(o Owner) []Node {
	var out []Node
	for _, n := range w.Nodes {
		if n.Owner != nil && n.Owner.ID == o.ID {
			out = append(out, n)
		}
	}
	return out
}

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

type asInfo struct {
	asn     int64
	name    string
	country string
	ntype   string
}

var asns = []asInfo{
	{3320, "Deutsche Telekom AG", "DE", "RES"}, {6805, "Telefonica Germany", "DE", "MOB"}, {24940, "Hetzner Online GmbH", "DE", "DC"},
	{3215, "Orange S.A.", "FR", "RES"}, {12322, "Free SAS", "FR", "RES"}, {16276, "OVH SAS", "FR", "DC"},
	{7922, "Comcast Cable", "US", "RES"}, {701, "Verizon Business", "US", "RES"}, {16509, "Amazon.com, Inc.", "US", "DC"},
	{4713, "NTT Communications", "JP", "RES"}, {2516, "KDDI Corporation", "JP", "MOB"}, {28573, "Claro NXT", "BR", "RES"},
	{13335, "Cloudflare, Inc.", "US", "DC"}, {15169, "Google LLC", "US", "DC"}, {19281, "Quad9", "US", "DC"},
}

func asName(asn int64) (string, string) {
	for _, a := range asns {
		if a.asn == asn {
			return a.name, a.ntype
		}
	}
	return "", "UNK"
}

type nodeSpec struct {
	country, continent, city, loc string
	lat, lon                      float64
	asn                           int64
	owner                         int // index into owners, -1 platform
	status                        string
	ipv6                          bool
	visibility                    string
	role                          string
}

// The node set. Cells (1 degree): Frankfurt has five community nodes in three
// networks (one of them hidden), so it is published at full grid precision.
// Berlin and Munich have two each, Paris four, New York three, Seattle two,
// Tokyo two and Sao Paulo a single one: those exercise the merge into coarser
// cells and into the country centroid.
var nodeSpecs = []nodeSpec{
	{"DE", "EU", "Frankfurt am Main", "FRA", 50.1109, 8.6821, 3320, 0, "online", true, "aggregate", "probe"},
	{"DE", "EU", "Frankfurt am Main", "FRA", 50.1246, 8.6583, 6805, 0, "online", false, "aggregate", "probe"},
	{"DE", "EU", "Frankfurt am Main", "FRA", 50.0987, 8.7012, 24940, 1, "online", true, "aggregate", "probe"},
	{"DE", "EU", "Frankfurt am Main", "FRA", 50.1433, 8.6394, 3320, 1, "online", true, "aggregate", "probe"},
	{"DE", "EU", "Frankfurt am Main", "FRA", 50.1672, 8.6129, 6805, 1, "online", true, "hidden", "probe"},
	{"DE", "EU", "Berlin", "BER", 52.5244, 13.4105, 3320, 0, "online", true, "aggregate", "probe"},
	{"DE", "EU", "Berlin", "BER", 52.4912, 13.3688, 6805, 1, "online", false, "aggregate", "probe"},
	{"DE", "EU", "Munich", "MUC", 48.1374, 11.5755, 3320, 0, "online", true, "aggregate", "probe"},
	{"DE", "EU", "Munich", "MUC", 48.1763, 11.5512, 24940, 1, "offline", true, "aggregate", "probe"},
	{"FR", "EU", "Paris", "PAR", 48.8566, 2.3522, 3215, 0, "online", true, "aggregate", "probe"},
	{"FR", "EU", "Paris", "PAR", 48.8719, 2.3317, 12322, 1, "online", true, "aggregate", "probe"},
	{"FR", "EU", "Paris", "PAR", 48.8337, 2.3741, 16276, 1, "online", false, "aggregate", "probe"},
	{"FR", "EU", "Paris", "PAR", 48.8893, 2.3189, 3215, 1, "online", true, "aggregate", "probe"},
	{"US", "NA", "New York", "NYC", 40.7128, -74.0060, 7922, 0, "online", true, "aggregate", "probe"},
	{"US", "NA", "New York", "NYC", 40.7306, -73.9866, 701, 1, "online", false, "aggregate", "probe"},
	{"US", "NA", "New York", "NYC", 40.7484, -73.9857, 16509, 1, "online", true, "aggregate", "probe"},
	{"US", "NA", "Seattle", "SEA", 47.6062, -122.3321, 7922, 0, "online", true, "aggregate", "probe"},
	{"US", "NA", "Seattle", "SEA", 47.6205, -122.3493, 701, 1, "quarantined", false, "aggregate", "probe"},
	{"JP", "AS", "Tokyo", "TYO", 35.6762, 139.6503, 4713, 0, "online", true, "aggregate", "probe"},
	{"JP", "AS", "Tokyo", "TYO", 35.6895, 139.6917, 2516, 1, "online", false, "aggregate", "probe"},
	{"BR", "SA", "Sao Paulo", "SAO", -23.5505, -46.6333, 28573, 0, "online", false, "aggregate", "probe"},
	{"BR", "SA", "Rio de Janeiro", "RIO", -22.9068, -43.1729, 28573, 1, "pending", false, "aggregate", "probe"},
	// Platform anchors.
	{"DE", "EU", "Frankfurt am Main", "FRA", 50.1188, 8.7353, 24940, -1, "online", true, "aggregate", "anchor"},
	{"US", "NA", "Ashburn", "IAD", 39.0438, -77.4874, 16509, -1, "online", true, "aggregate", "anchor"},
}

type targetSpec struct {
	slug, name, category, host, provider string
	asn                                  int64
	country                              string
	lat, lon                             float64
	anycast                              bool
	protocols                            []string
	ports                                []int32
	status                               string
	enabled                              bool
}

var targetSpecs = []targetSpec{
	{"cloudflare-dns", "Cloudflare DNS", "dns_resolver", "1.1.1.1", "cloudflare", 13335, "", 0, 0, true, []string{"dns", "ping"}, []int32{53, 443}, "approved", true},
	{"google-dns", "Google Public DNS", "dns_resolver", "8.8.8.8", "google", 15169, "", 0, 0, true, []string{"dns", "ping"}, []int32{53, 443}, "approved", true},
	{"quad9-dns", "Quad9", "dns_resolver", "9.9.9.9", "quad9", 19281, "", 0, 0, true, []string{"dns", "ping"}, []int32{53, 853}, "approved", true},
	{"a-root", "A Root Server", "dns_root", "a.root-servers.net", "", 0, "", 0, 0, true, []string{"dns"}, []int32{53}, "approved", true},
	{"aws-eu-central-1", "AWS eu-central-1", "cloud", "ec2.eu-central-1.amazonaws.com", "aws", 16509, "DE", 50.11, 8.68, false, []string{"http", "tcp", "tls"}, []int32{443}, "approved", true},
	{"aws-us-east-1", "AWS us-east-1", "cloud", "ec2.us-east-1.amazonaws.com", "aws", 16509, "US", 39.04, -77.49, false, []string{"http", "tcp", "tls"}, []int32{443}, "approved", true},
	{"example-service", "Example Service", "service", "www.example.org", "", 0, "US", 0, 0, false, []string{"http", "tls"}, []int32{443}, "approved", true},
	{"pending-target", "Submitted Resolver", "dns_resolver", "resolver.example.net", "", 0, "FR", 0, 0, false, []string{"dns"}, []int32{53}, "pending_review", true},
	{"disabled-target", "Retired Service", "service", "old.example.org", "", 0, "US", 0, 0, false, []string{"http"}, []int32{443}, "disabled", false},
}

// Seed fills both databases and returns the world. now is the reference time:
// the newest measurement is 30 seconds older.
func Seed(t testing.TB, pool *pgxpool.Pool, ch driver.Conn, now time.Time) *World {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	now = now.UTC()
	w := &World{Now: now}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("testworld: %v\n%s", err, sql)
		}
	}
	js := func(v any) []byte { b, _ := json.Marshal(v); return b }

	// Accounts.
	for _, email := range []string{"alice.owner@example.org", "bob.owner@example.net"} {
		o := Owner{ID: newID(), Email: email}
		exec(`INSERT INTO users (id, email, display_name, role, status, email_verified_at) VALUES ($1, $2, $3, 'contributor', 'active', $4)`,
			o.ID, o.Email, "Owner "+email[:3], now.Add(-90*24*time.Hour))
		w.Owners = append(w.Owners, o)
	}

	// Networks and providers.
	providers := map[string]uuid.UUID{}
	for _, p := range []struct{ slug, name, kind string }{{"cloudflare", "Cloudflare", "dns"}, {"google", "Google", "dns"},
		{"quad9", "Quad9", "dns"}, {"aws", "Amazon Web Services", "cloud"}} {
		providers[p.slug] = newID()
		exec(`INSERT INTO providers (id, slug, name, kind, website) VALUES ($1, $2, $3, $4, $5)`, providers[p.slug], p.slug, p.name, p.kind, "https://"+p.slug+".example")
	}
	for _, a := range asns {
		exec(`INSERT INTO autonomous_systems (asn, name, org_name, country, rir, network_type, network_type_source, website, prefixes_v4, prefixes_v6, source)
			VALUES ($1, $2, $2, $3, 'ripencc', $4, 'peeringdb', '', 120, 14, 'peeringdb')`, a.asn, a.name, a.country, a.ntype)
	}
	exec(`INSERT INTO external_sources (id, name, kind, url, license, attribution, enabled, health, last_sync_at, last_success_at) VALUES
		('dbip', 'DB-IP Lite', 'geoip', 'https://db-ip.com', 'CC BY 4.0', 'IP Geolocation by DB-IP', true, 'ok', $1, $1),
		('peeringdb', 'PeeringDB', 'registry', 'https://www.peeringdb.com', 'PeeringDB AUP', 'PeeringDB', true, 'degraded', $1, $2)`,
		now.Add(-time.Hour), now.Add(-26*time.Hour))
	for i, st := range []string{"success", "failed"} {
		exec(`INSERT INTO source_sync_runs (id, source_id, started_at, finished_at, status, items_seen, items_created, items_updated, error)
			VALUES ($1, 'peeringdb', $2, $3, $4, 1200, 12, 40, $5)`, newID(), now.Add(-time.Duration(26-i*25)*time.Hour),
			now.Add(-time.Duration(26-i*25)*time.Hour).Add(time.Minute), st, map[bool]string{true: "upstream timeout", false: ""}[st == "failed"])
	}

	// Nodes.
	seq := map[string]int{}
	planVersion := newID().String()
	for i, s := range nodeSpecs {
		asn, ntype := asName(s.asn)
		key := s.country + "-" + s.loc + "-" + ntype
		seq[key]++
		n := Node{
			ID: newID(), Name: fmt.Sprintf("%s-%03d", key, seq[key]), PublicID: "np-" + randHex(5),
			Status: s.status, Ownership: "community", Role: s.role, Visibility: s.visibility,
			Country: s.country, City: s.city, ASN: s.asn, NetworkType: ntype, Lat: s.lat, Lon: s.lon, HasIPv6: s.ipv6,
			IPv4: fmt.Sprintf("198.51.%d.%d", 100+i/8, 10+i*7), PrefixV4: fmt.Sprintf("198.51.%d.0/24", 100+i/8),
		}
		if s.ipv6 {
			n.IPv6 = fmt.Sprintf("2001:db8:%x:1::%x", 0x100+i, 0x10+i)
		}
		var ownerID *uuid.UUID
		if s.owner >= 0 {
			o := w.Owners[s.owner]
			n.Owner, ownerID = &o, &o.ID
			n.DisplayName = fmt.Sprintf("%s-homelab-%02d", o.Email[:3], i)
		} else {
			n.Ownership = "platform"
			n.DisplayName = "Anchor " + s.city
		}
		trust, level := 82.5, "trusted"
		switch s.status {
		case "quarantined":
			trust, level = 21, "quarantined"
		case "pending":
			trust, level = 0, "pending"
		}
		var heartbeat, lastResult, onlineSince *time.Time
		if s.status == "online" {
			heartbeat, lastResult, onlineSince = tp(now.Add(-20*time.Second)), tp(now.Add(-30*time.Second)), tp(now.Add(-72*time.Hour))
		} else if s.status == "offline" {
			heartbeat, lastResult = tp(now.Add(-9*time.Hour)), tp(now.Add(-9*time.Hour))
		}
		var ipv6 any
		if n.IPv6 != "" {
			ipv6 = n.IPv6
		}
		caps := map[string]any{"types": []string{"ping", "dns", "http", "tcp", "tls"}, "ipv4": true, "ipv6": s.ipv6, "icmp": true,
			"tcp": true, "udp": true, "dns": true, "cpu_cores": 4, "memory_mb": 2048, "missing": map[string]string{"icmp_raw": "CAP_NET_RAW not granted"}}
		limits := map[string]any{"max_concurrent": 8, "max_traffic_mb_day": 500, "allow_node_to_node": false, "allow_throughput": false}
		metrics := map[string]any{"uptime_sec": 259200, "cpu_percent": 1.5 + float64(i%5), "memory_rss_mb": 38.0 + float64(i),
			"queue_results": i % 3, "traffic_bytes_day": 48_000_000 + i*1_000_000, "measurements_total": 90000, "measurements_ok": 88000, "measurements_fail": 2000}
		exec(`INSERT INTO nodes (id, name, display_name, public_id, status, status_reason, health, ownership, owner_user_id, role, trust_level, trust_score,
				public_visibility, tags, country, continent, region_code, region_name, city, location_code, latitude, longitude, geo_accuracy_km,
				geo_confidence, geo_source, timezone, network_type, asn, as_name, isp, ipv4, ipv6, prefix_v4, has_ipv4, has_ipv6,
				agent_version, agent_os, agent_os_family, agent_arch, agent_runtime, profile, capabilities, local_limits, last_metrics, clock_offset_ms,
				plan_version, plan_version_reported, registered_at, approved_at, last_heartbeat_at, last_result_at, online_since)
			VALUES ($1,$2,$3,$4,$5,'',$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,'','',$16,$17,$18,$19,20,0.8,'dbip','UTC',$20,$21,$22,$22,$23::inet,$24::inet,$25::cidr,true,$26,
				$27,'linux','debian','amd64','docker',$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39)`,
			n.ID, n.Name, n.DisplayName, n.PublicID, s.status, map[bool]string{true: "ok", false: "unknown"}[s.status == "online"], n.Ownership, ownerID,
			s.role, level, trust, s.visibility, []string{"fixture", map[bool]string{true: "ipv6", false: "v4only"}[s.ipv6]},
			s.country, s.continent, s.city, s.loc, s.lat, s.lon, ntype, s.asn, asn, n.IPv4, ipv6, n.PrefixV4, s.ipv6,
			map[bool]string{true: "1.4.2", false: "1.3.0"}[i%4 != 0], map[bool]string{true: "anchor", false: "balanced"}[s.role == "anchor"],
			js(caps), js(limits), js(metrics), int64(i%7-3), planVersion, map[bool]string{true: planVersion, false: "stale"}[i%6 != 5],
			now.Add(-time.Duration(30+i)*24*time.Hour), now.Add(-time.Duration(29+i)*24*time.Hour), heartbeat, lastResult, onlineSince)
		pub := make([]byte, 32)
		_, _ = rand.Read(pub)
		exec(`INSERT INTO node_identities (id, node_id, public_key, fingerprint, created_at, last_used_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			newID(), n.ID, pub, "SHA256:"+hex.EncodeToString(pub[:8]), now.Add(-time.Duration(30+i)*24*time.Hour), heartbeat)
		exec(`INSERT INTO node_name_history (id, node_id, name, valid_from, reason) VALUES ($1, $2, $3, $4, 'registered')`,
			newID(), n.ID, n.Name, now.Add(-time.Duration(30+i)*24*time.Hour))
		exec(`INSERT INTO node_events (id, node_id, at, kind, severity, message, details) VALUES ($1, $2, $3, 'registered', 'info', 'Node registered', '{}'),
			($4, $2, $5, 'status_change', 'info', 'Node came online', '{"from":"pending","to":"online"}')`,
			newID(), n.ID, now.Add(-time.Duration(30+i)*24*time.Hour), newID(), now.Add(-72*time.Hour))
		exec(`INSERT INTO node_trust_scores (id, node_id, computed_at, score, level, components) VALUES ($1, $2, $3, $4, $5, $6)`,
			newID(), n.ID, now.Add(-time.Hour), trust, level, js(map[string]float64{"uptime": 0.9, "agreement": 0.85, "age": 0.7}))
		w.Nodes = append(w.Nodes, n)
	}

	// Groups and policies.
	w.GroupStatic, w.GroupDynamic = newID(), newID()
	exec(`INSERT INTO node_groups (id, slug, name, kind, rules) VALUES ($1, 'canaries', 'Canaries', 'static', '{}'),
		($2, 'de-residential', 'Germany residential', 'dynamic', $3)`, w.GroupStatic, w.GroupDynamic,
		js(map[string]any{"all": []any{map[string]any{"field": "country", "op": "eq", "value": "DE"}, map[string]any{"field": "network_type", "op": "eq", "value": "RES"}}}))
	exec(`INSERT INTO node_group_members (group_id, node_id, source) VALUES ($1, $2, 'static'), ($1, $3, 'static')`, w.GroupStatic, w.Nodes[0].ID, w.Nodes[9].ID)
	exec(`INSERT INTO node_policies (id, name, group_id, priority, settings) VALUES
		($1, 'Default limits', NULL, 10, '{"max_requests_per_min": 60, "max_traffic_mb_day": 200, "update_channel": "stable"}'),
		($2, 'Canary channel', $3, 50, '{"update_channel": "canary", "max_requests_per_min": 90}')`, newID(), newID(), w.GroupStatic)

	// Targets.
	for _, s := range targetSpecs {
		tg := Target{ID: newID(), Slug: s.slug, Name: s.name, Category: s.category, Host: s.host, Provider: s.provider, Status: s.status}
		var provider any
		if s.provider != "" {
			provider = providers[s.provider]
		}
		var country, asn, lat, lon any
		if s.country != "" {
			country = s.country
		}
		if s.asn != 0 {
			asn = s.asn
		}
		if s.lat != 0 {
			lat, lon = s.lat, s.lon
		}
		basis := "public_service"
		if s.status == "pending_review" {
			basis = "community_submitted"
		}
		exec(`INSERT INTO targets (id, slug, name, category, provider_id, host, asn, country, latitude, longitude, scope, anycast, protocols, ports,
				measurement_config, priority, max_requests_per_min, max_nodes, min_nodes, status, approval_basis, approval_note, source_url, enabled, tags)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,'{"dns":{"interval_sec":120}}',60,120,50,3,$15,$16,'Documented public service',$17,$18,'{fixture}')`,
			tg.ID, s.slug, s.name, s.category, provider, s.host, asn, country, lat, lon, map[bool]string{true: "global", false: "regional"}[s.anycast],
			s.anycast, s.protocols, s.ports, s.status, basis, "https://"+s.host+"/about", s.enabled)
		exec(`INSERT INTO target_reviews (id, target_id, at, action, note) VALUES ($1, $2, $3, 'submitted', 'seed')`, newID(), tg.ID, now.Add(-40*24*time.Hour))
		w.Targets = append(w.Targets, tg)
	}
	exec(`INSERT INTO target_blocklist (id, kind, value, reason, origin) VALUES ($1, 'domain_suffix', 'optout.example', 'Operator asked not to be measured', 'opt_out')`, newID())

	// Plans, assignments, scheduler runs.
	dnsPlan, httpPlan := newID(), newID()
	w.Plans = []uuid.UUID{dnsPlan, httpPlan}
	exec(`INSERT INTO measurement_plans (id, name, description, status, measurement_type, params, interval_sec, bucket, target_selector, node_selector, built_in) VALUES
		($1, 'Public resolvers', 'DNS resolution against public resolvers', 'active', 'dns', '{"qname":"example.com","qtype":"A"}', 300, 'global_reference', '{"categories":["dns_resolver","dns_root"]}', '{}', true),
		($2, 'Cloud endpoints', 'HTTPS reachability of cloud regions', 'active', 'http', '{}', 300, 'regional', '{"categories":["cloud","service"]}', '{"min_trust":"trusted"}', false)`,
		dnsPlan, httpPlan)
	runID := newID()
	exec(`INSERT INTO scheduler_runs (id, started_at, finished_at, trigger, status, nodes_considered, targets_considered, assignments_total, assignments_added, assignments_removed, rate_limited)
		VALUES ($1, $2, $3, 'interval', 'success', 22, 7, 140, 6, 2, 1), ($4, $5, $6, 'manual', 'success', 22, 7, 138, 0, 0, 0)`,
		runID, now.Add(-10*time.Minute), now.Add(-10*time.Minute).Add(3*time.Second), newID(), now.Add(-70*time.Minute), now.Add(-70*time.Minute).Add(2*time.Second))
	type assign struct {
		node   Node
		target Target
		mtype  string
		task   uuid.UUID
	}
	var assigns []assign
	measured := []struct{ slug, mtype string }{{"cloudflare-dns", "dns"}, {"google-dns", "dns"}, {"quad9-dns", "dns"}, {"aws-eu-central-1", "http"}, {"aws-us-east-1", "http"}}
	for _, n := range w.Nodes {
		if !n.Online() {
			continue
		}
		for _, m := range measured {
			tg := w.Target(m.slug)
			plan := dnsPlan
			if m.mtype == "http" {
				plan = httpPlan
			}
			a := assign{node: n, target: tg, mtype: m.mtype, task: newID()}
			exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, ip_version, interval_sec, timeout_ms, priority, bucket, score, reasons, distance_km, scheduler_run_id)
				VALUES ($1, $2, $3, $4, $5, 4, 300, 5000, 60, $6, 0.8, $7, 420, $8)`, a.task, n.ID, tg.ID, plan, m.mtype,
				map[bool]string{true: "global_reference", false: "regional"}[m.mtype == "dns"],
				js([]map[string]any{{"code": "regional_coverage", "text": "Target is within the regional coverage area.", "weight": 0.5},
					{"code": "asn_diversity", "text": "Adds a network that does not measure this target yet.", "weight": 0.3}}), runID)
			assigns = append(assigns, a)
		}
	}
	exec(`INSERT INTO measurement_campaigns (id, name, kind, status, measurement_type, target_ids, starts_at, ends_at, max_jobs)
		VALUES ($1, 'Quad9 diagnosis', 'diagnostic', 'running', 'dns', $2, $3, $4, 50)`, newID(), []uuid.UUID{w.Target("quad9-dns").ID}, now.Add(-time.Hour), now.Add(time.Hour))

	// Incidents.
	quad9 := w.Target("quad9-dns")
	addIncident := func(title, category, status, severity, visibility string, started time.Time, resolved *time.Time, countries []string, asnList []int64, provs []string, targets []uuid.UUID) Incident {
		inc := Incident{ID: newID(), PublicID: fmt.Sprintf("NP-%d-%06d", now.Year(), len(w.Incidents)+1), Title: title, Status: status, Visibility: visibility}
		if countries == nil {
			countries = []string{}
		}
		if asnList == nil {
			asnList = []int64{}
		}
		if provs == nil {
			provs = []string{}
		}
		if targets == nil {
			targets = []uuid.UUID{}
		}
		var confirmed *time.Time
		if status == "confirmed" || status == "resolved" {
			confirmed = tp(started.Add(10 * time.Minute))
		}
		exec(`INSERT INTO incidents (id, public_id, title, summary, category, status, severity, impact, confidence, visibility, origin, started_at, detected_at,
				confirmed_at, resolved_at, updated_at, affected_countries, affected_asns, affected_providers, affected_targets, nodes_affected, nodes_observing, asns_affected, analysis, correlation_key)
			VALUES ($1,$2,$3,$4,$5,$6,$7,'degraded',0.82,$8,'automatic',$9,$10,$11,$12,$13,$14,$15,$16,$17,6,8,3,$18,$19)`,
			inc.ID, inc.PublicID, title, "Summary of "+title, category, status, severity, visibility, started, started.Add(4*time.Minute), confirmed, resolved,
			started.Add(20*time.Minute), countries, asnList, provs, targets,
			js(map[string]any{"observations": []string{"DNS queries time out from 6 of 8 nodes."}, "hypotheses": []string{"Anycast site unreachable."},
				"confirmed_cause": nil, "explanation": []string{"success rate below baseline in 3 networks"}}), "seed-"+inc.PublicID)
		exec(`INSERT INTO incident_events (id, incident_id, at, kind, from_value, to_value, message, public) VALUES
			($1, $2, $3, 'detected', '', 'suspected', 'Anomalies correlated into an incident.', true),
			($4, $2, $5, 'note', '', '', 'Operator note for the team only.', false)`, newID(), inc.ID, started.Add(4*time.Minute), newID(), started.Add(6*time.Minute))
		exec(`INSERT INTO incident_evidence (id, incident_id, at, kind, classification, summary, data) VALUES ($1, $2, $3, 'measurement_summary', 'observation', 'Success rate fell to 31 %.', '{"success_rate":0.31,"nodes":8}')`,
			newID(), inc.ID, started.Add(5*time.Minute))
		for _, c := range countries {
			exec(`INSERT INTO incident_entities (incident_id, entity_type, entity_id, label, role) VALUES ($1, 'country', $2, $2, 'affected')`, inc.ID, c)
		}
		for _, tid := range targets {
			exec(`INSERT INTO incident_entities (incident_id, entity_type, entity_id, label, role) VALUES ($1, 'target', $2, 'Quad9', 'affected')`, inc.ID, tid.String())
		}
		w.Incidents = append(w.Incidents, inc)
		return inc
	}
	main := addIncident("Quad9 resolution failures from Germany", "dns_resolver_outage", "confirmed", "major", "public", now.Add(-55*time.Minute), nil,
		[]string{"DE"}, []int64{3320, 6805}, []string{"quad9"}, []uuid.UUID{quad9.ID})
	addIncident("Elevated latency in France", "elevated_latency", "investigating", "minor", "public", now.Add(-3*time.Hour), nil, []string{"FR"}, []int64{3215}, nil, nil)
	addIncident("AWS us-east-1 connectivity", "cloud_region_outage", "resolved", "moderate", "public", now.Add(-30*time.Hour), tp(now.Add(-28*time.Hour)), []string{"US"}, []int64{16509}, []string{"aws"}, nil)
	addIncident("Ingest lag "+InternalIncidentMarker, "measurement_infrastructure", "investigating", "minor", "internal", now.Add(-2*time.Hour), nil, nil, nil, nil, nil)
	addIncident("Suspected outage in Japan", "regional_internet_outage", "false_positive", "minor", "public", now.Add(-50*time.Hour), tp(now.Add(-49*time.Hour)), []string{"JP"}, nil, nil, nil)
	for i, k := range []string{"dns_failure", "latency_shift", "node_dropout"} {
		var incID any
		if i == 0 {
			incID = main.ID
		}
		exec(`INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, metric, scope_type, scope_id, observed, baseline, deviation, severity,
				nodes_affected, nodes_observing, asns_affected, countries_affected, status, incident_id, fingerprint)
			VALUES ($1, $2, $3, $2, $4, 'success_rate', 'target', $5, 0.31, 0.99, 8.4, 'major', 6, 8, 3, 1, $6, $7, $8)`,
			newID(), now.Add(-time.Duration(50-i*10)*time.Minute), now.Add(-time.Duration(60-i*10)*time.Minute), k, quad9.ID.String(),
			map[bool]string{true: "open", false: "closed"}[i < 2], incID, fmt.Sprintf("%s|target|%s|%d", k, quad9.ID, i))
	}
	exec(`INSERT INTO external_status_events (id, provider_id, external_id, title, status, impact, url, started_at) VALUES ($1, $2, 'ext-1', 'Elevated DNS errors in Frankfurt', 'investigating', 'minor', 'https://status.quad9.example/1', $3)`,
		newID(), providers["quad9"], now.Add(-40*time.Minute))
	exec(`INSERT INTO routing_watchlist (id, prefix, expected_origins, label, origin) VALUES ($1, '9.9.9.0/24', '{19281}', 'Quad9 anycast', 'manual')`, newID())
	exec(`INSERT INTO agent_releases (id, version, channel, notes, released_at) VALUES ($1, '1.4.2', 'stable', 'Fixture release', $2)`, newID(), now.Add(-10*24*time.Hour))
	exec(`INSERT INTO abuse_reports (id, kind, contact, subject, message) VALUES ($1, 'opt_out', 'noc@optout.example', 'optout.example', 'Please stop measuring us.')`, newID())
	exec(`INSERT INTO enrollment_tokens (id, token_hash, label, ownership, max_uses, uses, expires_at) VALUES ($1, $2, 'Fixture token', 'platform', 10, 2, $3)`,
		newID(), []byte(randHex(32)), now.Add(30*24*time.Hour))

	// Measurements: every assignment every 5 minutes over 3 hours, plus a
	// thinner slice 24 to 27 hours ago for day-over-day comparisons. Quad9
	// fails from German nodes during the last hour (the incident above).
	batch, err := ch.PrepareBatch(ctx, `INSERT INTO measurements (result_id, node_id, target_id, task_id, job_id, type, scheduled_at, started_at, received_at,
		duration_ms, success, error_class, ip_version, node_country, node_continent, node_asn, node_network_type, node_ownership, node_trust,
		target_category, target_provider, target_country, bucket, quality, latency_ms, loss_pct, bytes_sent, bytes_received)`)
	if err != nil {
		t.Fatalf("testworld: prepare batch: %v", err)
	}
	add := func(a assign, at time.Time, i int) {
		base := 12.0 + float64(a.node.ASN%23) + float64(len(a.target.Slug)%7)*3
		if a.node.Country != "DE" && a.node.Country != "FR" {
			base += 60
		}
		lat := float32(base + float64((i*7+int(a.node.ASN))%11))
		success, errClass := uint8(1), ""
		var latency, loss *float32
		latency = &lat
		if a.mtype == "dns" {
			zero := float32(0)
			loss = &zero
		}
		if a.target.Slug == "quad9-dns" && a.node.Country == "DE" && now.Sub(at) < time.Hour && i%4 != 0 {
			success, errClass, latency = 0, "timeout", nil
			full := float32(100)
			loss = &full
		} else if (i+int(a.node.ASN))%41 == 0 {
			success, errClass, latency = 0, "connection_refused", nil
		}
		ipv := uint8(4)
		if a.node.HasIPv6 && i%3 == 0 {
			ipv = 6
		}
		if err := batch.Append(newID(), a.node.ID, a.target.ID, a.task, uuid.Nil, a.mtype, at, at, at.Add(2*time.Second),
			lat+1, success, errClass, ipv, a.node.Country, continentOf(a.node.Country), uint32(a.node.ASN), a.node.NetworkType, a.node.Ownership, "trusted",
			a.target.Category, a.target.Provider, "", "regional", uint8(100), latency, loss, uint32(180), uint32(420)); err != nil {
			t.Fatalf("testworld: append: %v", err)
		}
		w.Measurements++
	}
	for _, a := range assigns {
		for i := 0; i < 36; i++ {
			add(a, now.Add(-30*time.Second).Add(-time.Duration(i)*5*time.Minute), i)
		}
		for i := 0; i < 12; i++ {
			add(a, now.Add(-24*time.Hour).Add(-time.Duration(i)*15*time.Minute), 100+i)
		}
	}
	if err := batch.Send(); err != nil {
		t.Fatalf("testworld: send measurements: %v", err)
	}

	// Routing.
	rb, err := ch.PrepareBatch(ctx, `INSERT INTO routing_notable (at, kind, prefix, ip_version, origin_asn, previous_origin_asn, as_path, collectors, peers_seen, rpki, severity, summary, details)`)
	if err != nil {
		t.Fatalf("testworld: prepare routing batch: %v", err)
	}
	for i, r := range []struct {
		kind, prefix, rpki, sev, summary string
		origin, prev                     uint32
	}{
		{"origin_change", "9.9.9.0/24", "invalid", "major", "9.9.9.0/24 is announced by AS64500 instead of AS19281.", 64500, 19281},
		{"rpki_invalid", "203.0.113.0/24", "invalid", "minor", "RPKI-invalid announcement of 203.0.113.0/24.", 3215, 0},
		{"mass_withdrawal", "", "unknown", "moderate", "AS28573 withdrew 420 prefixes within two minutes.", 28573, 0},
	} {
		if err := rb.Append(now.Add(-time.Duration(20+i*40)*time.Minute), r.kind, r.prefix, uint8(4), r.origin, r.prev, []uint32{3320, 1299, r.origin},
			[]string{"rrc00", "rrc12"}, uint16(14+i), r.rpki, r.sev, r.summary, "{}"); err != nil {
			t.Fatalf("testworld: append routing: %v", err)
		}
	}
	if err := rb.Send(); err != nil {
		t.Fatalf("testworld: send routing: %v", err)
	}
	eb, err := ch.PrepareBatch(ctx, `INSERT INTO routing_events (at, source, collector, peer_asn, peer_ip, type, prefix, prefix_len, ip_version, origin_asn, as_path, as_path_len, rpki, watched)`)
	if err != nil {
		t.Fatalf("testworld: prepare routing events: %v", err)
	}
	for i := 0; i < 120; i++ {
		typ := "announcement"
		if i%5 == 0 {
			typ = "withdrawal"
		}
		if err := eb.Append(now.Add(-time.Duration(i)*30*time.Second), "ris_live", "rrc00", uint32(1299+i%3), "192.0.2.1", typ, fmt.Sprintf("203.0.%d.0/24", i%40),
			uint8(24), uint8(4), uint32(64500+i%9), []uint32{1299, uint32(64500 + i%9)}, uint8(2), "unknown", uint8(0)); err != nil {
			t.Fatalf("testworld: append routing event: %v", err)
		}
	}
	if err := eb.Send(); err != nil {
		t.Fatalf("testworld: send routing events: %v", err)
	}
	return w
}

func tp(t time.Time) *time.Time { return &t }

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func continentOf(country string) string {
	switch country {
	case "DE", "FR":
		return "EU"
	case "US":
		return "NA"
	case "JP":
		return "AS"
	case "BR":
		return "SA"
	}
	return ""
}
