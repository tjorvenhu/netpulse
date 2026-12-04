package publicapi

import (
	"math"
	"strconv"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// The public grid (docs/api/privacy-aggregation.md). Nodes are never
// published individually: every public position is the centre of one of
// these cells.
const (
	// DefaultMinCellNodes is used when system_settings has no row
	// "public.min_cell_nodes".
	DefaultMinCellNodes = 3
	// minCellNodesFloor is the smallest threshold the API accepts: a cell of
	// one node would be that node.
	minCellNodesFloor = 2

	cellPrefixFine    = "g1-" // 1 degree
	cellPrefixCoarse  = "g5-" // 5 degrees
	cellPrefixCountry = "cc-" // country centroid
)

// Cell levels, from precise to coarse.
const (
	CellLevelFine    = 1
	CellLevelCoarse  = 5
	CellLevelCountry = 0
)

func validPosition(lat, lon float64) bool {
	return !math.IsNaN(lat) && !math.IsNaN(lon) && !math.IsInf(lat, 0) && !math.IsInf(lon, 0) &&
		lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}

// gridIndex returns row and column of the cell of the given size (in
// degrees) that contains the position. The pole belongs to the last row, and
// longitude wraps at the date line: 180 is the same meridian as -180.
func gridIndex(lat, lon float64, size int) (row, col int) {
	rows, cols := 180/size, 360/size
	row = int(math.Floor((lat + 90) / float64(size)))
	row = min(max(row, 0), rows-1)
	lon = math.Mod(lon+180, 360)
	if lon < 0 {
		lon += 360
	}
	col = int(math.Floor(lon / float64(size)))
	col = min(max(col, 0), cols-1)
	return row, col
}

// CellIndex returns the number of the 1 degree cell that contains the
// position: row*360 + column, rows counted from the south pole, columns from
// the date line eastwards (0..64799). It is the value stored in
// coverage_snapshots.cells. ok is false for a position that is not on Earth.
func CellIndex(lat, lon float64) (index uint32, ok bool) {
	if !validPosition(lat, lon) {
		return 0, false
	}
	row, col := gridIndex(lat, lon, 1)
	return uint32(row*360 + col), true
}

// CellIndexCenter returns the centre of a 1 degree cell.
func CellIndexCenter(index uint32) (lat, lon float64, ok bool) {
	if index >= 180*360 {
		return 0, 0, false
	}
	return float64(index/360) - 90 + 0.5, float64(index%360) - 180 + 0.5, true
}

func fineCellID(lat, lon float64) string {
	row, col := gridIndex(lat, lon, 1)
	return cellPrefixFine + strconv.Itoa(row*360+col)
}

func coarseCellID(lat, lon float64) string {
	row, col := gridIndex(lat, lon, 5)
	return cellPrefixCoarse + strconv.Itoa(row*72+col)
}

func countryCellID(country string) string { return cellPrefixCountry + country }

// CellCenter resolves a public cell id to its level and centre. Country
// cells resolve through the country table. ok is false for an id this
// package did not produce.
func CellCenter(id string) (level int, lat, lon float64, ok bool) {
	switch {
	case strings.HasPrefix(id, cellPrefixFine):
		n, err := strconv.Atoi(id[len(cellPrefixFine):])
		if err != nil || n < 0 || n >= 180*360 {
			return 0, 0, 0, false
		}
		return CellLevelFine, float64(n/360) - 90 + 0.5, float64(n%360) - 180 + 0.5, true
	case strings.HasPrefix(id, cellPrefixCoarse):
		n, err := strconv.Atoi(id[len(cellPrefixCoarse):])
		if err != nil || n < 0 || n >= 36*72 {
			return 0, 0, 0, false
		}
		return CellLevelCoarse, float64(n/72)*5 - 90 + 2.5, float64(n%72)*5 - 180 + 2.5, true
	case strings.HasPrefix(id, cellPrefixCountry):
		c, found := countryTable[id[len(cellPrefixCountry):]]
		if !found {
			return 0, 0, 0, false
		}
		return CellLevelCountry, c.Lat, c.Lon, true
	}
	return 0, 0, 0, false
}

// Placement is one node (or one group of nodes that already share a 1 degree
// cell) to be placed on the public grid.
type Placement struct {
	Lat, Lon float64
	// HasPosition is false when no coordinates are known.
	HasPosition bool
	// Country is the ISO 3166-1 alpha-2 code, "" if unknown.
	Country string
	// Hidden nodes (public_visibility = 'hidden') are placed nowhere.
	Hidden bool
	// Weight is the number of nodes this placement stands for. 0 means 1.
	Weight int
	// Community is how many of these nodes are not owned by the platform,
	// and Operators are the distinct operators of those
	// (package privacy). A cell needs no operators when it holds platform
	// nodes only.
	Community int
	Operators []string
}

func (p Placement) weight() int {
	if p.Weight <= 0 {
		return 1
	}
	return p.Weight
}

// cellCount is what one candidate cell would hold.
type cellCount struct {
	nodes, community int
	operators        map[string]struct{}
}

func (c *cellCount) add(p Placement) {
	if c.operators == nil {
		c.operators = map[string]struct{}{}
	}
	c.nodes += p.weight()
	c.community += p.Community
	for _, op := range p.Operators {
		c.operators[op] = struct{}{}
	}
}

func (c *cellCount) passes(minNodes, minGroup int) bool {
	return c != nil && c.nodes >= minNodes && privacy.Passes(minGroup, c.community, len(c.operators))
}

// AssignCells places nodes on the public grid and returns one cell id per
// placement, "" for a node that appears in no cell. A cell is published when
// it holds at least minNodes nodes and, unless all of them belong to the
// platform, at least minGroup community nodes of at least minGroup distinct
// operators (privacy.Passes).
//
//  1. A node goes into its 1 degree cell if that cell passes.
//  2. The others go into their 5 degree cell if the remaining nodes of that
//     cell pass.
//  3. What is still left goes to the centroid of its country if the nodes
//     left in that country pass the group rule. minNodes does not apply
//     there: the country names no place.
//
// Hidden nodes get no cell and do not count towards any threshold. A node
// without a position skips the grid and goes to its country. A node that
// fits nowhere gets no cell. Every node is in at most one cell, so counts of
// different cells never overlap and cannot be subtracted from each other to
// isolate a node.
func AssignCells(nodes []Placement, minNodes, minGroup int) []string {
	if minNodes < minCellNodesFloor {
		minNodes = minCellNodesFloor
	}
	minGroup = privacy.Normalize(minGroup)
	out := make([]string, len(nodes))
	placed := make([]bool, len(nodes))
	onGrid := func(i int) bool {
		p := nodes[i]
		return !p.Hidden && p.HasPosition && validPosition(p.Lat, p.Lon)
	}
	place := func(minNodes int, cellOf func(i int) string) {
		count := map[string]*cellCount{}
		for i := range nodes {
			if id := cellOf(i); id != "" {
				c := count[id]
				if c == nil {
					c = &cellCount{}
					count[id] = c
				}
				c.add(nodes[i])
			}
		}
		for i := range nodes {
			if id := cellOf(i); id != "" && count[id].passes(minNodes, minGroup) {
				out[i], placed[i] = id, true
			}
		}
	}
	for _, grid := range []func(lat, lon float64) string{fineCellID, coarseCellID} {
		place(minNodes, func(i int) string {
			if placed[i] || !onGrid(i) {
				return ""
			}
			return grid(nodes[i].Lat, nodes[i].Lon)
		})
	}
	// A country cell needs no node count of its own: it names no place
	// finer than the country, whose own group decides.
	place(1, func(i int) string {
		p := nodes[i]
		if placed[i] || p.Hidden {
			return ""
		}
		if _, known := countryTable[p.Country]; !known {
			return ""
		}
		return countryCellID(p.Country)
	})
	return out
}

// withheldCells counts the groups that AssignCells left out: one per
// country (or one for nodes without a known country) that has visible nodes
// in no cell.
func withheldCells(nodes []Placement, ids []string) int {
	seen := map[string]bool{}
	for i, p := range nodes {
		if ids[i] == "" && !p.Hidden {
			seen[p.Country] = true
		}
	}
	return len(seen)
}

// cityPrecision rounds a coordinate to one decimal (about 11 km), which names
// the city an anchor is in but not the building.
func cityPrecision(v float64) float64 { return math.Round(v*10) / 10 }
