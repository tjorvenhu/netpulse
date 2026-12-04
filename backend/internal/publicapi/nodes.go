package publicapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// pubNode is what the public API reads of a node. Nothing of it is ever
// serialized: handlers only publish what nodeView derives from many nodes.
// publicID, displayName and city are only loaded for platform anchors.
type pubNode struct {
	id            uuid.UUID
	status        string
	anchor        bool
	hidden        bool
	country       string
	asn           int64
	netType       string
	ipv6          bool
	lat, lon      float64
	hasPos        bool
	lastResult    time.Time
	statusChanged time.Time
	regionCode    string
	regionName    string
	publicID      string
	displayName   string
	city          string
	cell          string
	// operator, platform and member feed the privacy gate (package
	// privacy). member is false for a node that is quarantined or has been
	// silent for longer than privacy.MemberWindow: it is in no group and on
	// no cell.
	operator string
	platform bool
	member   bool
}

func (n pubNode) online() bool { return n.status == "online" || n.status == "degraded" }

type nodeTotals struct {
	Total, Online, IPv6Online int
	Countries, ASNs           int
	Residential, Mobile       int
	// WentOffline counts nodes that changed to offline within massOfflineWindow.
	WentOffline int
}

type regionNodes struct {
	Name          string
	Total, Online int
}

type countryNodes struct {
	Total, Online, IPv6Online int
	ASNsOnline                map[int64]int
	ASNsAll                   map[int64]bool
	TypesOnline               map[string]int
	Regions                   map[string]*regionNodes
}

type asnNodes struct {
	Total, Online, IPv6Online int
}

// nodeView is the aggregated picture of the node fleet at one moment.
type nodeView struct {
	At      time.Time
	MinCell int
	// Gate decides which groups of the fleet may be published, and
	// CellsWithheld is the number of groups the grid left out.
	Gate          *privacy.Gate
	CellsWithheld int
	Cells         []contract.ProbeCell
	CellNodes     map[string]int
	Anchors       []contract.GlobePoint
	Totals        nodeTotals
	Countries     map[string]*countryNodes
	ASNs          map[int64]*asnNodes
	// nodes stay inside the package: they carry node IDs.
	nodes []pubNode
}

const massOfflineWindow = 10 * time.Minute

// buildNodeView aggregates nodes. It is a pure function of its arguments.
// Hidden nodes count in every total but are in no cell. Platform anchors are
// listed on their own at city precision and are in no cell either. minGroup
// is the privacy threshold k (package privacy).
func buildNodeView(nodes []pubNode, minCell, minGroup int, now time.Time) *nodeView {
	v := &nodeView{At: now, MinCell: max(minCell, minCellNodesFloor), CellNodes: map[string]int{},
		Countries: map[string]*countryNodes{}, ASNs: map[int64]*asnNodes{}, nodes: nodes, Gate: privacy.NewGate(minGroup)}

	place := make([]Placement, len(nodes))
	for i, n := range nodes {
		place[i] = Placement{Lat: n.lat, Lon: n.lon, HasPosition: n.hasPos, Country: n.country, Hidden: n.hidden || n.anchor || !n.member}
		if !n.platform {
			place[i].Community, place[i].Operators = 1, []string{n.operator}
		}
		if n.member {
			v.Gate.AddNode(privacy.Node{ID: n.id.String(), Operator: n.operator, Platform: n.platform, Country: n.country,
				Continent: continentOf(n.country), Region: n.regionCode, ASN: n.asn, NetworkType: n.netType})
		}
	}
	cellIDs := AssignCells(place, v.MinCell, v.Gate.K())
	v.CellsWithheld = withheldCells(place, cellIDs)

	type cellAgg struct {
		cell       contract.ProbeCell
		country    string
		mixed      bool
		lastResult time.Time
	}
	cells := map[string]*cellAgg{}
	asnsOnline := map[int64]bool{}
	for i := range nodes {
		n := &nodes[i]
		n.cell = cellIDs[i]
		online := n.online()

		v.Totals.Total++
		c := v.Countries[n.country]
		if c == nil && n.country != "" {
			c = &countryNodes{ASNsOnline: map[int64]int{}, ASNsAll: map[int64]bool{}, TypesOnline: map[string]int{}, Regions: map[string]*regionNodes{}}
			v.Countries[n.country] = c
		}
		var as *asnNodes
		if n.asn > 0 {
			if as = v.ASNs[n.asn]; as == nil {
				as = &asnNodes{}
				v.ASNs[n.asn] = as
			}
			as.Total++
		}
		var reg *regionNodes
		if c != nil {
			c.Total++
			if n.asn > 0 {
				c.ASNsAll[n.asn] = true
			}
			if n.regionCode != "" {
				if reg = c.Regions[n.regionCode]; reg == nil {
					reg = &regionNodes{Name: n.regionName}
					c.Regions[n.regionCode] = reg
				}
				reg.Total++
			}
		}
		if online {
			v.Totals.Online++
			switch n.netType {
			case "RES":
				v.Totals.Residential++
			case "MOB":
				v.Totals.Mobile++
			}
			if n.ipv6 {
				v.Totals.IPv6Online++
			}
			if n.asn > 0 {
				asnsOnline[n.asn] = true
				as.Online++
				if n.ipv6 {
					as.IPv6Online++
				}
			}
			if c != nil {
				c.Online++
				c.TypesOnline[n.netType]++
				if n.ipv6 {
					c.IPv6Online++
				}
				if n.asn > 0 {
					c.ASNsOnline[n.asn]++
				}
			}
			if reg != nil {
				reg.Online++
			}
		} else if n.status == "offline" && now.Sub(n.statusChanged) <= massOfflineWindow {
			v.Totals.WentOffline++
		}

		if n.anchor {
			if n.hasPos && validPosition(n.lat, n.lon) {
				v.Anchors = append(v.Anchors, anchorPoint(*n))
			}
			continue
		}
		if n.cell == "" {
			continue
		}
		a := cells[n.cell]
		if a == nil {
			_, lat, lon, _ := CellCenter(n.cell)
			a = &cellAgg{cell: contract.ProbeCell{ID: n.cell, Lat: lat, Lon: lon, NetworkTypes: map[string]int{}}, country: n.country}
			cells[n.cell] = a
		}
		if a.country != n.country {
			a.mixed = true
		}
		a.cell.Nodes++
		a.cell.NetworkTypes[n.netType]++
		if online {
			a.cell.Online++
			if n.ipv6 {
				a.cell.IPv6++
			}
		}
		if n.lastResult.After(a.lastResult) {
			a.lastResult = n.lastResult
		}
	}
	v.Totals.ASNs = len(asnsOnline)
	for _, c := range v.Countries {
		if c.Online > 0 {
			v.Totals.Countries++
		}
	}
	for id, a := range cells {
		if !a.mixed && a.country != "" {
			a.cell.Country = contract.S(a.country)
		}
		// The age of the newest result of a cell below the threshold would be
		// the reporting rhythm of one or two nodes.
		if a.cell.Nodes >= v.MinCell && !a.lastResult.IsZero() {
			a.cell.LastResultAgeSec = contract.I(max(int64(now.Sub(a.lastResult).Seconds()), 0))
		}
		v.CellNodes[id] = a.cell.Nodes
		v.Cells = append(v.Cells, a.cell)
	}
	sort.Slice(v.Cells, func(i, j int) bool { return v.Cells[i].ID < v.Cells[j].ID })
	sort.Slice(v.Anchors, func(i, j int) bool { return v.Anchors[i].ID < v.Anchors[j].ID })
	return v
}

func anchorPoint(n pubNode) contract.GlobePoint {
	name := n.displayName
	if name == "" {
		name = "Anchor"
		if n.city != "" {
			name += " " + n.city
		}
	}
	state := contract.StateUnknown
	switch n.status {
	case "online":
		state = contract.StateOperational
	case "degraded":
		state = contract.StateDegraded
	case "offline":
		state = contract.StateOutage
	}
	return contract.GlobePoint{ID: n.publicID, Kind: "anchor", Name: name, Lat: cityPrecision(n.lat), Lon: cityPrecision(n.lon),
		Country: contract.SNE(n.country), State: state}
}

// coverage is the coverage summary of the fleet itself: online nodes, their
// networks and countries.
func (v *nodeView) coverage() contract.CoverageSummary {
	return chq.CoverageOf(v.Totals.Online, v.Totals.ASNs, v.Totals.Countries)
}

// loadNodes reads the registered nodes. Names and public IDs of community
// nodes are not even selected. The operator is an opaque key that stays in
// the process (privacy.OperatorSQL).
func (a *API) loadNodes(ctx context.Context, now time.Time) ([]pubNode, error) {
	rows, err := a.d.Pool.Query(ctx, `
		SELECT id, status, (ownership = 'platform' AND role = 'anchor') AS anchor, public_visibility = 'hidden',
			coalesce(country::text, ''), coalesce(asn, 0), network_type, has_ipv6, latitude, longitude,
			last_result_at, status_changed_at, region_code, region_name,
			CASE WHEN ownership = 'platform' AND role = 'anchor' THEN public_id ELSE '' END,
			CASE WHEN ownership = 'platform' AND role = 'anchor' THEN display_name ELSE '' END,
			CASE WHEN ownership = 'platform' AND role = 'anchor' THEN city ELSE '' END,
			`+privacy.OperatorSQL("nodes")+`, `+privacy.PlatformSQL("nodes")+`, `+privacy.MemberSQL("nodes", "$1")+`
		FROM nodes WHERE status NOT IN ('pending', 'revoked', 'retired')`, now.Add(-privacy.MemberWindow))
	if err != nil {
		return nil, fmt.Errorf("publicapi: load nodes: %w", err)
	}
	defer rows.Close()
	var out []pubNode
	for rows.Next() {
		var n pubNode
		var lat, lon *float64
		var lastResult *time.Time
		if err := rows.Scan(&n.id, &n.status, &n.anchor, &n.hidden, &n.country, &n.asn, &n.netType, &n.ipv6, &lat, &lon,
			&lastResult, &n.statusChanged, &n.regionCode, &n.regionName, &n.publicID, &n.displayName, &n.city,
			&n.operator, &n.platform, &n.member); err != nil {
			return nil, fmt.Errorf("publicapi: scan node: %w", err)
		}
		if lat != nil && lon != nil {
			n.lat, n.lon, n.hasPos = *lat, *lon, true
		}
		if lastResult != nil {
			n.lastResult = *lastResult
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// maxCellLatencyNodes bounds the node list sent to ClickHouse for the cell
// latencies. Beyond it the latencies are left out rather than made expensive.
const maxCellLatencyNodes = 20000

// cellLatencies returns the median latency per cell over the current and the
// previous hour, from the per-node hourly rollup. Only cells with at least
// chq.MinNodes nodes are asked for.
func (a *API) cellLatencies(ctx context.Context, v *nodeView, now time.Time) (map[string]*float64, error) {
	var ids, cells []string
	for _, n := range v.nodes {
		if n.cell != "" && !n.anchor && v.CellNodes[n.cell] >= chq.MinNodes {
			ids = append(ids, n.id.String())
			cells = append(cells, n.cell)
		}
	}
	out := map[string]*float64{}
	if len(ids) == 0 || len(ids) > maxCellLatencyNodes {
		return out, nil
	}
	rows, err := a.ch.Query(ctx, `SELECT transform(toString(node_id), @ids, @cells, '') AS cell, quantilesTDigestMerge(0.5, 0.95)(latency)[1] AS p50
		FROM agg_node_1h WHERE bucket >= toDateTime(@t_from, 'UTC') AND node_id IN (SELECT toUUID(arrayJoin(@ids)))
		GROUP BY cell LIMIT 70000`,
		chq.Named("ids", ids), chq.Named("cells", cells), chq.Named("t_from", now.Add(-time.Hour).Truncate(time.Hour).Unix()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cell string
		var p50 float32
		if err := rows.Scan(&cell, &p50); err != nil {
			return nil, chq.Err(err)
		}
		if f := float64(p50); cell != "" && !math.IsNaN(f) && !math.IsInf(f, 0) {
			out[cell] = r2(&f)
		}
	}
	return out, chq.Err(rows.Err())
}

// nodeView returns the current view of the fleet, shared by all routes for a
// few seconds.
func (a *API) nodeView(ctx context.Context) (*nodeView, error) {
	if err := a.needPool(); err != nil {
		return nil, err
	}
	v, err := a.cache.Do(ctx, "~nodes", 10*time.Second, func(ctx context.Context) (any, error) {
		now := a.now()
		minCell, err := a.minCellNodes(ctx)
		if err != nil {
			return nil, fmt.Errorf("publicapi: read public.min_cell_nodes: %w", err)
		}
		nodes, err := a.loadNodes(ctx, now)
		if err != nil {
			return nil, err
		}
		view := buildNodeView(nodes, minCell, a.d.Options.MinGroup, now)
		if a.ch.Ready() {
			// A failing rollup query leaves the latencies unknown. The cells
			// themselves come from PostgreSQL and are still correct.
			if lat, err := a.cellLatencies(ctx, view, now); err == nil {
				for i := range view.Cells {
					view.Cells[i].MedianLatencyMs = lat[view.Cells[i].ID]
				}
			} else {
				a.d.Logger.Warn("cell latencies unavailable", "error", err)
			}
		}
		return view, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*nodeView), nil
}

// fleetResult wraps data that describes the fleet with the matching meta.
func (a *API) fleetResult(ctx context.Context, v *nodeView, data any) (httpx.Result, error) {
	now := a.now()
	m := a.meta(now)
	cov := v.coverage()
	m.Coverage = &cov
	if a.ch.Ready() {
		f, err := a.freshness(ctx, now)
		if err != nil {
			return httpx.Result{}, err
		}
		m.Freshness = &f
	}
	return httpx.Result{Data: data, Meta: m}, nil
}

func (a *API) probes(ctx context.Context, _ *http.Request) (httpx.Result, error) {
	v, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	res, err := a.fleetResult(ctx, v, v.Cells)
	withholding(&res.Meta, v.Gate.K(), v.CellsWithheld)
	return res, err
}

func (a *API) anchors(ctx context.Context, _ *http.Request) (httpx.Result, error) {
	v, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	return a.fleetResult(ctx, v, v.Anchors)
}
