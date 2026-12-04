package coverage

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/geo"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// Deps are the dependencies of the coverage service.
type Deps struct {
	Pool *pgxpool.Pool
	// ClickHouse is optional. Without it no snapshots are written.
	ClickHouse driver.Conn
	Logger     *slog.Logger
	// Now is the clock. nil selects time.Now.
	Now func() time.Time
	// Grid is the grid of the public map. The zero value selects
	// geo.DefaultGrid.
	Grid geo.Grid
	// K is the smallest number of nodes a published cell may hold. Values
	// below 2 select geo.DefaultK.
	K int
}

// Service reads the node fleet and computes coverage.
type Service struct {
	pool *pgxpool.Pool
	ch   driver.Conn
	log  *slog.Logger
	now  func() time.Time
	grid geo.Grid
	k    int
}

// New creates the coverage service.
func New(deps Deps) *Service {
	s := &Service{pool: deps.Pool, ch: deps.ClickHouse, log: deps.Logger, now: deps.Now, grid: deps.Grid, k: deps.K}
	if s.log == nil {
		s.log = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.grid.SizeDeg == 0 {
		s.grid = geo.DefaultGrid
	}
	if s.k < 2 {
		s.k = geo.DefaultK
	}
	return s
}

// SnapshotInterval is how often Run writes a snapshot.
const SnapshotInterval = 5 * time.Minute

// ErrNoClickHouse is returned by WriteSnapshot when the service has no
// ClickHouse connection.
var ErrNoClickHouse = errors.New("coverage: no ClickHouse connection")

// The fleet is every node that was accepted and not taken out: nodes that
// are pending, quarantined, revoked or retired are neither counted nor shown.
// A node counts as online while it reports: status online or degraded. Nodes
// that are offline, in maintenance or updating are part of the fleet but not
// online.
var nodeSQL = `
SELECT id::text, status, coalesce(country::text, ''), coalesce(continent::text, ''), latitude, longitude,
       coalesce(asn, 0), as_name, network_type, has_ipv6,
       public_visibility = 'hidden', ownership = 'platform' AND role = 'anchor',
       ` + privacy.OperatorSQL("nodes") + `, ` + privacy.PlatformSQL("nodes") + `, ` + privacy.MemberSQL("nodes", "$1") + `
FROM nodes
WHERE status NOT IN ('pending', 'quarantined', 'revoked', 'retired')
ORDER BY id`

func (s *Service) loadNodes(ctx context.Context) ([]Node, error) {
	rows, err := s.pool.Query(ctx, nodeSQL, s.now().Add(-privacy.MemberWindow))
	if err != nil {
		return nil, fmt.Errorf("coverage: load nodes: %w", err)
	}
	defer rows.Close()
	var nodes []Node
	for rows.Next() {
		var n Node
		var status string
		var lat, lon *float64
		if err := rows.Scan(&n.ID, &status, &n.Country, &n.Continent, &lat, &lon, &n.ASN, &n.ASName, &n.NetworkType, &n.HasIPv6, &n.Hidden, &n.Anchor,
			&n.Operator, &n.Platform, &n.Member); err != nil {
			return nil, fmt.Errorf("coverage: load nodes: %w", err)
		}
		n.Online = status == "online" || status == "degraded"
		if lat != nil && lon != nil && geo.ValidCoordinates(*lat, *lon) {
			n.Lat, n.Lon, n.HasLocation = *lat, *lon, true
		}
		if n.Continent == "" {
			n.Continent = geo.ContinentOf(n.Country)
		}
		nodes = append(nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("coverage: load nodes: %w", err)
	}
	return nodes, nil
}

// LoadInput reads what Compute needs: the fleet, the measurable targets with
// their online observers, and the access networks of the countries.
func (s *Service) LoadInput(ctx context.Context) (Input, error) {
	var in Input
	var err error
	if in.Nodes, err = s.loadNodes(ctx); err != nil {
		return in, err
	}

	rows, err := s.pool.Query(ctx, `
SELECT t.id::text, t.name, t.min_nodes,
       count(DISTINCT a.node_id) FILTER (WHERE n.status IN ('online', 'degraded'))
FROM targets t
LEFT JOIN measurement_assignments a ON a.target_id = t.id AND a.active
LEFT JOIN nodes n ON n.id = a.node_id
WHERE t.status = 'approved' AND t.enabled AND t.validation_status <> 'failing' AND t.merged_into IS NULL
GROUP BY t.id
ORDER BY t.name, t.id`)
	if err != nil {
		return in, fmt.Errorf("coverage: load targets: %w", err)
	}
	for rows.Next() {
		var t TargetObservation
		if err := rows.Scan(&t.ID, &t.Name, &t.Wanted, &t.Observers); err != nil {
			rows.Close()
			return in, fmt.Errorf("coverage: load targets: %w", err)
		}
		in.Targets = append(in.Targets, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return in, fmt.Errorf("coverage: load targets: %w", err)
	}

	// The largest access networks of each country, by announced IPv4 prefixes.
	rows, err = s.pool.Query(ctx, `
SELECT country::text, asn, name, network_type, prefixes_v4 FROM (
  SELECT country, asn, name, network_type, coalesce(prefixes_v4, 0) AS prefixes_v4,
         row_number() OVER (PARTITION BY country ORDER BY coalesce(prefixes_v4, 0) DESC, asn) AS rank
  FROM autonomous_systems
  WHERE network_type IN ('RES', 'MOB') AND country IS NOT NULL AND coalesce(prefixes_v4, 0) > 0
) ranked
WHERE rank <= $1
ORDER BY country, rank`, EyeballASNsPerCountry)
	if err != nil {
		return in, fmt.Errorf("coverage: load access networks: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a AccessNetwork
		if err := rows.Scan(&a.Country, &a.ASN, &a.Name, &a.NetworkType, &a.PrefixesV4); err != nil {
			return in, fmt.Errorf("coverage: load access networks: %w", err)
		}
		in.AccessNetworks = append(in.AccessNetworks, a)
	}
	if err := rows.Err(); err != nil {
		return in, fmt.Errorf("coverage: load access networks: %w", err)
	}
	return in, nil
}

// Report computes the coverage report from the current state.
func (s *Service) Report(ctx context.Context) (Report, error) {
	in, err := s.LoadInput(ctx)
	if err != nil {
		return Report{}, err
	}
	return Compute(in), nil
}

// MapCell is one cell of the public map: at least K nodes and what may be
// said about them. NodeIDs is for joining measurement results on the server.
// It must never leave the controller.
type MapCell struct {
	Cell         geo.Cell       `json:"cell"`
	Country      string         `json:"country"` // "" when the nodes of the cell are in several countries
	Nodes        int            `json:"nodes"`
	Online       int            `json:"online"`
	IPv6         int            `json:"ipv6"`
	NetworkTypes map[string]int `json:"network_types"`
	NodeIDs      []string       `json:"-"`
}

// Map is the fleet placed on the grid under k-anonymity.
type Map struct {
	Cells []MapCell `json:"cells"`
	// Hidden is the number of nodes that are in no cell, because fewer than
	// K of them share a cell or a country. They count in totals only.
	Hidden int `json:"hidden"`
	K      int `json:"k"`
}

// BuildMap places nodes on the grid. Every cell of the result holds at least
// k nodes. Hidden nodes and anchors are left out: they are in no cell and do
// not count towards any. It is pure.
func BuildMap(nodes []Node, grid geo.Grid, k int) Map {
	if k < 2 {
		k = 2
	}
	placed := make([]*Node, 0, len(nodes))
	points := make([]geo.Point, 0, len(nodes))
	for i := range nodes {
		if nodes[i].Hidden || nodes[i].Anchor {
			continue
		}
		placed = append(placed, &nodes[i])
		points = append(points, geo.Point{Lat: nodes[i].Lat, Lon: nodes[i].Lon, HasLocation: nodes[i].HasLocation, Country: nodes[i].Country})
	}
	groups, suppressed := grid.Anonymize(points, k)
	m := Map{Cells: make([]MapCell, 0, len(groups)), Hidden: len(suppressed), K: k}
	for _, g := range groups {
		cell := MapCell{Cell: g.Cell, Nodes: len(g.Members), NetworkTypes: map[string]int{}}
		countries := map[string]bool{}
		for _, i := range g.Members {
			n := placed[i]
			cell.NodeIDs = append(cell.NodeIDs, n.ID)
			countries[n.Country] = true
			cell.NetworkTypes[n.NetworkType]++
			if n.Online {
				cell.Online++
				if n.HasIPv6 {
					cell.IPv6++
				}
			}
		}
		if len(countries) == 1 {
			cell.Country = placed[g.Members[0]].Country
		}
		sort.Strings(cell.NodeIDs)
		m.Cells = append(m.Cells, cell)
	}
	return m
}

// Map returns the fleet on the grid of the public map.
func (s *Service) Map(ctx context.Context) (Map, error) {
	nodes, err := s.loadNodes(ctx)
	if err != nil {
		return Map{}, err
	}
	return BuildMap(nodes, s.grid, s.k), nil
}

// SnapshotPrivacyVersion marks rows that carry community counts and
// operator tokens (ClickHouse migration 0011). Rows without them are 0.
const SnapshotPrivacyVersion = 1

// SnapshotRow is one row of the ClickHouse table coverage_snapshots: the
// nodes of one country and network type.
type SnapshotRow struct {
	Country     string
	Continent   string
	NetworkType string
	NodesOnline uint32
	NodesTotal  uint32
	NodesIPv6   uint32
	ASNs        uint32
	// Cells are 1 degree cells (geo.CellIndex) and CellCounts the number of
	// online nodes of the row in each, raw and without any merge. Hidden
	// nodes, anchors and nodes without a position are in no cell. The public
	// API runs these counts through its privacy merge before it publishes
	// them (docs/api/privacy-aggregation.md), so the table itself is not
	// public output.
	Cells      []uint32
	CellCounts []uint16
	// CommunityNodes are the members of the row the platform does not own,
	// Operators the tokens of their distinct operators. CellCommunity and
	// CellOperators are the same per cell, parallel to Cells. A token is a
	// keyed hash of the operator with a key drawn for each snapshot
	// (OperatorToken), so tokens of two snapshots cannot be matched.
	PrivacyVersion uint8
	CommunityNodes uint32
	Operators      []uint64
	CellCommunity  []uint16
	CellOperators  [][]uint64
}

// OperatorToken is the token of an operator under the key of one snapshot.
func OperatorToken(key []byte, operator string) uint64 {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(operator))
	return binary.BigEndian.Uint64(mac.Sum(nil))
}

func sortedTokens(set map[uint64]bool) []uint64 {
	out := make([]uint64, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

// BuildSnapshot groups the fleet by country and network type. key is the
// key of the operator tokens of this snapshot. It is pure.
func BuildSnapshot(nodes []Node, key []byte) []SnapshotRow {
	type gkey struct{ country, networkType string }
	type cell struct {
		count, community int
		operators        map[uint64]bool
	}
	type group struct {
		row       SnapshotRow
		asns      map[int64]bool
		cells     map[uint32]*cell
		operators map[uint64]bool
	}
	groups := map[gkey]*group{}
	for i := range nodes {
		n := &nodes[i]
		k := gkey{n.Country, n.NetworkType}
		g := groups[k]
		if g == nil {
			g = &group{row: SnapshotRow{Country: n.Country, Continent: n.Continent, NetworkType: n.NetworkType, PrivacyVersion: SnapshotPrivacyVersion},
				asns: map[int64]bool{}, cells: map[uint32]*cell{}, operators: map[uint64]bool{}}
			groups[k] = g
		}
		g.row.NodesTotal++
		community := n.Member && !n.Platform
		if community {
			g.row.CommunityNodes++
			g.operators[OperatorToken(key, n.Operator)] = true
		}
		if !n.Online {
			continue
		}
		g.row.NodesOnline++
		if n.HasIPv6 {
			g.row.NodesIPv6++
		}
		if n.ASN > 0 {
			g.asns[n.ASN] = true
		}
		if n.Hidden || n.Anchor || !n.HasLocation {
			continue
		}
		if idx, ok := geo.CellIndex(n.Lat, n.Lon); ok {
			c := g.cells[idx]
			if c == nil {
				c = &cell{operators: map[uint64]bool{}}
				g.cells[idx] = c
			}
			c.count++
			if !n.Platform {
				c.community++
				c.operators[OperatorToken(key, n.Operator)] = true
			}
		}
	}
	rows := make([]SnapshotRow, 0, len(groups))
	for _, g := range groups {
		g.row.ASNs = uint32(len(g.asns))
		g.row.Operators = sortedTokens(g.operators)
		nums := make([]uint32, 0, len(g.cells))
		for num := range g.cells {
			nums = append(nums, num)
		}
		sort.Slice(nums, func(a, b int) bool { return nums[a] < nums[b] })
		g.row.Cells = nums
		g.row.CellCounts = make([]uint16, len(nums))
		g.row.CellCommunity = make([]uint16, len(nums))
		g.row.CellOperators = make([][]uint64, len(nums))
		for i, num := range nums {
			c := g.cells[num]
			g.row.CellCounts[i] = uint16(min(c.count, 65535))
			g.row.CellCommunity[i] = uint16(min(c.community, 65535))
			g.row.CellOperators[i] = sortedTokens(c.operators)
		}
		rows = append(rows, g.row)
	}
	sort.Slice(rows, func(a, b int) bool {
		if rows[a].Country != rows[b].Country {
			return rows[a].Country < rows[b].Country
		}
		return rows[a].NetworkType < rows[b].NetworkType
	})
	return rows
}

// WriteSnapshot writes the current fleet to coverage_snapshots, one row per
// country and network type, and returns the number of rows.
func (s *Service) WriteSnapshot(ctx context.Context) (int, error) {
	if s.ch == nil {
		return 0, ErrNoClickHouse
	}
	nodes, err := s.loadNodes(ctx)
	if err != nil {
		return 0, err
	}
	// The key of the operator tokens lives for this snapshot only.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return 0, fmt.Errorf("coverage: snapshot key: %w", err)
	}
	rows := BuildSnapshot(nodes, key)
	if len(rows) == 0 {
		return 0, nil
	}
	at := s.now().UTC().Truncate(time.Second)
	batch, err := s.ch.PrepareBatch(ctx, `INSERT INTO coverage_snapshots (at, country, continent, network_type, nodes_online, nodes_total, nodes_ipv6, asns, cells, cell_counts,
		privacy_version, community_nodes, operators, cell_community, cell_operators)`)
	if err != nil {
		return 0, fmt.Errorf("coverage: snapshot: %w", err)
	}
	for _, r := range rows {
		if err := batch.Append(at, r.Country, r.Continent, r.NetworkType, r.NodesOnline, r.NodesTotal, r.NodesIPv6, r.ASNs, r.Cells, r.CellCounts,
			r.PrivacyVersion, r.CommunityNodes, r.Operators, r.CellCommunity, r.CellOperators); err != nil {
			_ = batch.Abort()
			return 0, fmt.Errorf("coverage: snapshot: %w", err)
		}
	}
	if err := batch.Send(); err != nil {
		return 0, fmt.Errorf("coverage: snapshot: %w", err)
	}
	return len(rows), nil
}

// Run writes a snapshot at the start and then every SnapshotInterval until
// ctx ends. Without ClickHouse it returns at once. A failed snapshot is
// logged and the next one is tried: history with a hole is better than a
// controller that stops.
func (s *Service) Run(ctx context.Context) error {
	if s.ch == nil {
		s.log.Info("coverage: no ClickHouse connection, snapshots are off")
		return nil
	}
	ticker := time.NewTicker(SnapshotInterval)
	defer ticker.Stop()
	for {
		if n, err := s.WriteSnapshot(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Error("coverage: snapshot failed", "error", err)
		} else {
			s.log.Debug("coverage: snapshot written", "rows", n)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
