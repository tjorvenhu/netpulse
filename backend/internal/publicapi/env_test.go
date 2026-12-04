package publicapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// env is the seeded fixture world with both databases. The tests of this
// package only read it, so one world serves all of them: every test builds
// its own API on top (own cache, own limiter, own clock).
type env struct {
	pool  *pgxpool.Pool
	ch    driver.Conn
	world *testworld.World
	now   time.Time
	auth  *auth.Service
	// ixpSlug is a registry entity added by seedExtras.
	ixpSlug string
}

// Organizations of the fixture: the name of the private one must never appear
// in a public answer.
const (
	publicOrgSlug  = "example-club"
	privateOrgSlug = "quiet-circle-7k"
	privateOrgName = "Quiet Circle Seven"
)

func newTestEnv(t *testing.T) *env {
	t.Helper()
	pool, ch := testdb.Postgres(t), testdb.ClickHouse(t)
	now := time.Now().UTC().Truncate(time.Second)
	e := &env{pool: pool, ch: ch, now: now, world: testworld.Seed(t, pool, ch, now), ixpSlug: "example-ix-frankfurt"}
	svc, err := auth.New(auth.Deps{Pool: pool, Clock: func() time.Time { return now }, Options: auth.Options{
		PublicURL: "https://netpulse.example", AdminURL: "https://admin.netpulse.example", SecretKey: bytes.Repeat([]byte{9}, 32),
		Argon2: auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}}})
	if err != nil {
		t.Fatalf("auth service: %v", err)
	}
	e.auth = svc
	e.seedExtras(t)
	return e
}

// seedExtras adds what the fixture world lacks for the public routes: registry
// entities with a target, and the snapshots the replay reads.
func (e *env) seedExtras(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	ixp, dc := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(ctx, `INSERT INTO infrastructure_entities (id, kind, slug, name, asn, country, continent, city, latitude, longitude, website, source_id) VALUES
		($1, 'ixp', $3, 'Example-IX Frankfurt', 64496, 'DE', 'EU', 'Frankfurt am Main', 50.1, 8.74, 'https://ix.example', 'peeringdb'),
		($2, 'datacenter', 'example-dc-ashburn', 'Example DC Ashburn', NULL, 'US', 'NA', 'Ashburn', 39.02, -77.46, '', 'peeringdb')`, ixp, dc, e.ixpSlug); err != nil {
		t.Fatalf("seed entities: %v", err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO targets (id, slug, name, category, entity_id, host, country, protocols, ports, status, approval_basis, enabled)
		VALUES ($1, 'example-ix-rs1', 'Example-IX route server', 'ixp', $2, 'rs1.ix.example', 'DE', '{ping}', '{}', 'approved', 'operator_documented', true)`,
		uuid.Must(uuid.NewV7()), ixp); err != nil {
		t.Fatalf("seed ixp target: %v", err)
	}
	// Organizations: one shows its name, one does not. Both have a node.
	pub, priv := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(ctx, `INSERT INTO organizations (id, slug, name, is_public) VALUES ($1, $3, 'Example Club', true), ($2, $4, $5, false)`,
		pub, priv, publicOrgSlug, privateOrgSlug, privateOrgName); err != nil {
		t.Fatalf("seed organizations: %v", err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE nodes SET organization_id = CASE WHEN id = $3 THEN $1::uuid ELSE $2::uuid END WHERE id IN ($3, $4)`,
		pub, priv, e.world.Nodes[0].ID, e.world.Nodes[1].ID); err != nil {
		t.Fatalf("seed organization nodes: %v", err)
	}

	// Fleet snapshots as the coverage engine writes them: per country and
	// network type, online visible nodes counted per 1 degree cell.
	type key struct{ country, ntype string }
	type row struct {
		online, total, ipv6 uint32
		asns                map[int64]bool
		cells               map[uint32]uint16
		community           uint32
		operators           map[uint64]bool
		cellCommunity       map[uint32]uint16
		cellOperators       map[uint32]map[uint64]bool
	}
	// Operator tokens as the coverage engine draws them: one per owner.
	token := func(n testworld.Node) uint64 {
		if n.Owner == nil {
			return 0
		}
		return binary.BigEndian.Uint64(n.Owner.ID[:8])
	}
	tokens := func(set map[uint64]bool) []uint64 {
		out := make([]uint64, 0, len(set))
		for t := range set {
			out = append(out, t)
		}
		slices.Sort(out)
		return out
	}
	rows := map[key]*row{}
	for _, n := range e.world.Nodes {
		if n.Status == "pending" || n.Role == "anchor" {
			continue
		}
		k := key{n.Country, n.NetworkType}
		r := rows[k]
		if r == nil {
			r = &row{asns: map[int64]bool{}, cells: map[uint32]uint16{}, operators: map[uint64]bool{},
				cellCommunity: map[uint32]uint16{}, cellOperators: map[uint32]map[uint64]bool{}}
			rows[k] = r
		}
		r.total++
		community := n.Ownership != "platform" && n.Status != "quarantined"
		if community {
			r.community++
			r.operators[token(n)] = true
		}
		if !n.Online() {
			continue
		}
		r.online++
		r.asns[n.ASN] = true
		if n.HasIPv6 {
			r.ipv6++
		}
		if n.Visibility != "hidden" {
			idx, _ := CellIndex(n.Lat, n.Lon)
			r.cells[idx]++
			if n.Ownership != "platform" {
				r.cellCommunity[idx]++
				if r.cellOperators[idx] == nil {
					r.cellOperators[idx] = map[uint64]bool{}
				}
				r.cellOperators[idx][token(n)] = true
			}
		}
	}
	for _, at := range []time.Time{e.now.Add(-10 * time.Minute), e.now.Add(-24*time.Hour - 10*time.Minute)} {
		for k, r := range rows {
			var cells []uint32
			var counts, community []uint16
			var operators [][]uint64
			for idx, c := range r.cells {
				cells, counts = append(cells, idx), append(counts, c)
				community, operators = append(community, r.cellCommunity[idx]), append(operators, tokens(r.cellOperators[idx]))
			}
			if err := e.ch.Exec(ctx, `INSERT INTO coverage_snapshots (at, country, continent, network_type, nodes_online, nodes_total, nodes_ipv6, asns, cells, cell_counts,
					privacy_version, community_nodes, operators, cell_community, cell_operators)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`, at, k.country, continentOf(k.country), k.ntype, r.online, r.total, r.ipv6, uint32(len(r.asns)), cells, counts,
				r.community, tokens(r.operators), community, operators); err != nil {
				t.Fatalf("seed coverage snapshot: %v", err)
			}
		}
	}
	for _, inc := range e.world.Incidents {
		if inc.Status == "resolved" || inc.Status == "false_positive" {
			continue
		}
		if err := e.ch.Exec(ctx, `INSERT INTO incident_snapshots (at, incident_id, status, severity, category, confidence, nodes_affected, nodes_observing, asns_affected, countries, asns)
			VALUES (?, ?, ?, 'major', 'dns_resolver_outage', 0.8, 6, 8, 3, ?, ?)`, e.now.Add(-30*time.Minute), inc.ID, inc.Status, []string{"DE"}, []uint32{3320}); err != nil {
			t.Fatalf("seed incident snapshot: %v", err)
		}
	}
}

// api builds an API on the fixture. mod may change the dependencies.
func (e *env) api(t *testing.T, mod func(*Deps)) (*API, http.Handler) {
	t.Helper()
	d := Deps{Pool: e.pool, CH: e.ch, Clock: func() time.Time { return e.now }, Options: Options{
		PublicURL: "https://netpulse.example", AdminURL: "https://admin.netpulse.example", APIURL: "https://api.netpulse.example",
		AgentURL: "https://agent.netpulse.example", BrandName: "NetPulse", AgentImage: "ghcr.io/example/netpulse-agent",
		AnonRatePerMin: 1_000_000, MinGroup: 2}}
	if mod != nil {
		mod(&d)
	}
	a := New(d)
	mux := http.NewServeMux()
	a.Mount(mux)
	t.Cleanup(a.d.Broker.Close)
	return a, mux
}

// request sends a GET. headers are name, value pairs.
func request(h http.Handler, target string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = "203.0.113.77:40000"
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// get expects 200 and decodes the envelope into data.
func get[T any](t *testing.T, h http.Handler, target string, headers ...string) (T, contract.Meta) {
	t.Helper()
	var env struct {
		Data T              `json:"data"`
		Meta contract.Meta  `json:"meta"`
		Page *contract.Page `json:"page"`
	}
	rec := request(h, target, headers...)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", target, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("GET %s: decode: %v\n%s", target, err, rec.Body.String())
	}
	return env.Data, env.Meta
}

// problem expects an error response and returns it.
func problem(t *testing.T, h http.Handler, status int, target string, headers ...string) contract.Problem {
	t.Helper()
	rec := request(h, target, headers...)
	var p contract.Problem
	if rec.Code != status {
		t.Fatalf("GET %s = %d, want %d: %s", target, rec.Code, status, rec.Body.String())
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("GET %s: content type %q", target, rec.Header().Get("Content-Type"))
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("GET %s: decode problem: %v", target, err)
	}
	return p
}

func path(p string) string { return Prefix + p }
