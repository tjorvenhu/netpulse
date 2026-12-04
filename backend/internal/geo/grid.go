package geo

import (
	"fmt"
	"math"
	"sort"
)

// Grid divides the globe into cells. At level 0 a cell is SizeDeg degrees of
// latitude high; every level doubles the size. A cell is as wide as it is
// high near the equator and wider toward the poles, where a degree of
// longitude is short: twice as wide from 60°, four times from 75°, eight
// times from 82° (measured at the edge of the row that is nearer the
// equator). That keeps the area of the cells within the same order of
// magnitude, so a cell near the pole does not single out a node.
type Grid struct {
	SizeDeg float64
}

// DefaultGrid is the grid of the public map: 2° cells, about 220 km high.
var DefaultGrid = Grid{SizeDeg: 2}

const (
	// MaxLevel is the coarsest grid level: cells of 8 times the base size.
	MaxLevel = 3
	// LevelCountry marks a cell that stands for a whole country.
	LevelCountry = 15
	// DefaultK is the smallest number of nodes a published cell may hold.
	DefaultK = 3
)

// Cell is one cell of the grid, or a whole country (Level == LevelCountry).
type Cell struct {
	// ID is stable for a grid size: "g1-48-97" (level, row, column) or
	// "cc-DE".
	ID string `json:"id"`
	// Num is the same identity as a number, for ClickHouse arrays.
	Num   uint32 `json:"num"`
	Level int    `json:"level"`
	// Lat and Lon are the centre of the cell. For a country cell they are the
	// centre of the coarsest grid cell most of its points fall into, and
	// HasCenter is false when no point has a position.
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	HasCenter bool    `json:"has_center"`
	// HeightDeg and WidthDeg are the extent of a grid cell. Zero for a
	// country cell.
	HeightDeg float64 `json:"height_deg"`
	WidthDeg  float64 `json:"width_deg"`
	Country   string  `json:"country,omitempty"`
}

func (g Grid) size() float64 {
	if g.SizeDeg < 1 || math.IsNaN(g.SizeDeg) {
		return 1
	}
	if g.SizeDeg > 20 {
		return 20
	}
	return g.SizeDeg
}

// lonFactor is how many times wider than high a cell of the row is.
func lonFactor(rowMinAbsLat float64) float64 {
	switch {
	case rowMinAbsLat >= 82:
		return 8
	case rowMinAbsLat >= 75:
		return 4
	case rowMinAbsLat >= 60:
		return 2
	}
	return 1
}

func clampLevel(level int) int {
	if level < 0 {
		return 0
	}
	if level > MaxLevel {
		return MaxLevel
	}
	return level
}

// CellAt returns the cell of the level that contains the point. Latitudes
// outside -90..90 are clamped, longitudes are wrapped into -180..180.
func (g Grid) CellAt(lat, lon float64, level int) Cell {
	level = clampLevel(level)
	height := g.size() * float64(int(1)<<level)
	if math.IsNaN(lat) {
		lat = 0
	}
	if math.IsNaN(lon) || math.IsInf(lon, 0) {
		lon = 0
	}
	lat = math.Max(-90, math.Min(90, lat))
	lon = math.Mod(lon+180, 360)
	if lon < 0 {
		lon += 360
	}
	rows := int(math.Ceil(180 / height))
	row := int((lat + 90) / height)
	if row >= rows {
		row = rows - 1
	}
	south := -90 + float64(row)*height
	north := math.Min(90, south+height)
	minAbs := math.Min(math.Abs(south), math.Abs(north))
	if south < 0 && north > 0 {
		minAbs = 0
	}
	width := math.Min(360, height*lonFactor(minAbs))
	cols := int(math.Ceil(360 / width))
	col := int(lon / width)
	if col >= cols {
		col = cols - 1
	}
	west := -180 + float64(col)*width
	east := math.Min(180, west+width)
	return Cell{
		ID:    fmt.Sprintf("g%d-%d-%d", level, row, col),
		Num:   uint32(level)<<28 | uint32(row)<<14 | uint32(col),
		Level: level,
		Lat:   (south + north) / 2, Lon: (west + east) / 2, HasCenter: true,
		HeightDeg: north - south, WidthDeg: east - west,
	}
}

// CountryCell returns the cell that stands for a whole country.
func CountryCell(code string) Cell {
	c := Cell{ID: "cc-" + code, Level: LevelCountry, Country: code}
	if len(code) == 2 {
		c.Num = uint32(LevelCountry)<<28 | uint32(code[0])<<8 | uint32(code[1])
	}
	return c
}

// Point is a position to place on the grid. Country is used when the grid
// cannot hide the point.
type Point struct {
	Lat, Lon    float64
	HasLocation bool
	Country     string
}

// Group is a published cell and the points in it, as indexes into the input.
type Group struct {
	Cell    Cell
	Members []int
}

// Anonymize places points into cells so that every cell holds at least k of
// them (k-anonymity). k below 2 is raised to 2.
//
// Points start in level 0 cells. Points whose cell holds fewer than k move to
// the next coarser level, where they are grouped again, up to MaxLevel. What
// is left is grouped by country. Points that are still fewer than k in their
// country, or have no country, are returned as suppressed: they must not
// appear on a public map at all, only in totals.
//
// Every point is in exactly one group or suppressed. Groups are ordered by
// cell ID and members by index, so the result is the same for the same
// input.
func (g Grid) Anonymize(points []Point, k int) (groups []Group, suppressed []int) {
	if k < 2 {
		k = 2
	}
	var rest, noLocation []int
	for i := range points {
		if points[i].HasLocation {
			rest = append(rest, i)
		} else {
			noLocation = append(noLocation, i)
		}
	}
	for level := 0; level <= MaxLevel && len(rest) > 0; level++ {
		buckets := map[string]*Group{}
		for _, i := range rest {
			cell := g.CellAt(points[i].Lat, points[i].Lon, level)
			b := buckets[cell.ID]
			if b == nil {
				b = &Group{Cell: cell}
				buckets[cell.ID] = b
			}
			b.Members = append(b.Members, i)
		}
		rest = rest[:0]
		for _, b := range buckets {
			if len(b.Members) >= k {
				groups = append(groups, *b)
			} else {
				rest = append(rest, b.Members...)
			}
		}
	}

	// Country level: the points the grid could not hide, and the points
	// without a position.
	byCountry := map[string][]int{}
	for _, i := range append(rest, noLocation...) {
		byCountry[points[i].Country] = append(byCountry[points[i].Country], i)
	}
	for code, members := range byCountry {
		if code == "" || len(members) < k {
			suppressed = append(suppressed, members...)
			continue
		}
		sort.Ints(members)
		cell := CountryCell(code)
		// A coarse position for the map: the coarsest cell most members share.
		counts := map[string]int{}
		centers := map[string]Cell{}
		best := ""
		for _, i := range members {
			if !points[i].HasLocation {
				continue
			}
			c := g.CellAt(points[i].Lat, points[i].Lon, MaxLevel)
			counts[c.ID]++
			centers[c.ID] = c
			if best == "" || counts[c.ID] > counts[best] || (counts[c.ID] == counts[best] && c.ID < best) {
				best = c.ID
			}
		}
		if best != "" {
			cell.Lat, cell.Lon, cell.HasCenter = centers[best].Lat, centers[best].Lon, true
		}
		groups = append(groups, Group{Cell: cell, Members: members})
	}
	for i := range groups {
		sort.Ints(groups[i].Members)
	}
	sort.Slice(groups, func(a, b int) bool { return groups[a].Cell.ID < groups[b].Cell.ID })
	sort.Ints(suppressed)
	return groups, suppressed
}

// CellIndexCount is the number of 1 degree cells: 180 rows of 360 columns.
const CellIndexCount = 180 * 360

// CellIndex returns the number of the plain 1 degree cell that contains the
// position: row*360 + column, rows counted from the south pole, columns from
// the date line eastwards (0..64799). The pole belongs to the last row and
// longitude 180 to column 0. This is the cell number of
// coverage_snapshots.cells and the same function as publicapi.CellIndex
// (docs/api/privacy-aggregation.md); it is independent of Grid, whose cells
// widen toward the poles. ok is false for a position that is not on Earth.
// Unlike ValidCoordinates, 0,0 is a position here: callers decide whether
// they treat it as unset.
func CellIndex(lat, lon float64) (index uint32, ok bool) {
	if !(lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180) {
		return 0, false
	}
	row := min(max(int(math.Floor(lat+90)), 0), 179)
	lon = math.Mod(lon+180, 360)
	if lon < 0 {
		lon += 360
	}
	col := min(max(int(math.Floor(lon)), 0), 359)
	return uint32(row*360 + col), true
}

// CellIndexCenter returns the centre of a 1 degree cell numbered by
// CellIndex.
func CellIndexCenter(index uint32) (lat, lon float64, ok bool) {
	if index >= CellIndexCount {
		return 0, 0, false
	}
	return float64(index/360) - 90 + 0.5, float64(index%360) - 180 + 0.5, true
}
