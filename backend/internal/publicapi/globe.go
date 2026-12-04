package publicapi

import (
	"context"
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

var globeLayers = []string{"nodes", "anchors", "incidents", "links", "facilities", "countries", "bgp"}

const (
	maxGlobeLinks      = 300
	maxGlobeFacilities = 2000
	maxGlobeBGP        = 100
)

func globeIncidents(open []contract.IncidentSummary) []contract.GlobeIncident {
	out := make([]contract.GlobeIncident, 0, len(open))
	for _, i := range open {
		g := contract.GlobeIncident{ID: i.ID, PublicID: i.PublicID, Title: i.Title, TitleText: i.TitleText, Severity: i.Severity, Status: i.Status,
			Countries: i.AffectedCountries}
		// The marker sits at the centre of the first affected country. An
		// extent is not known, so there is no radius.
		for _, c := range i.AffectedCountries {
			if info, ok := countryTable[c]; ok {
				g.Lat, g.Lon = contract.F(info.Lat), contract.F(info.Lon)
				break
			}
		}
		out = append(out, g)
	}
	return out
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// linkOrigin is where the node end of the links of one country is drawn.
type linkOrigin struct {
	Lat, Lon float64
	weight   int
	anchor   bool
	id       string
}

// better reports whether o is a better marker for the node end than b: more
// online nodes, then an anchor before a cell (anchors are never merged into
// clusters by the globe), then the smaller ID, so the choice is stable.
func (o linkOrigin) better(b linkOrigin) bool {
	if o.weight != b.weight {
		return o.weight > b.weight
	}
	if o.anchor != b.anchor {
		return o.anchor
	}
	return o.id < b.id
}

// linkOrigins picks, per country, the published marker the node end of its
// links starts at: the anchor or probe cell of that country with the most
// online nodes. The rollups know only the country of a measurement, so the
// end stands for all nodes of the country. Drawn at the centre of the
// country it would float next to the markers, hundreds of kilometres away.
// Only positions the globe publishes anyway are used (anchors at city
// precision, cells after the privacy merge), so no node becomes more exact.
// A cell shared by several countries belongs to none of them.
func linkOrigins(cells []contract.ProbeCell, anchors []contract.GlobePoint) map[string]linkOrigin {
	out := map[string]linkOrigin{}
	offer := func(country string, o linkOrigin) {
		if country == "" {
			return
		}
		if cur, ok := out[country]; !ok || o.better(cur) {
			out[country] = o
		}
	}
	for _, p := range anchors {
		if p.Country == nil {
			continue
		}
		o := linkOrigin{Lat: p.Lat, Lon: p.Lon, anchor: true, id: p.ID}
		if p.State == contract.StateOperational || p.State == contract.StateDegraded {
			o.weight = 1
		}
		offer(*p.Country, o)
	}
	for _, c := range cells {
		if c.Country == nil {
			continue
		}
		offer(*c.Country, linkOrigin{Lat: c.Lat, Lon: c.Lon, weight: c.Online, id: c.ID})
	}
	return out
}

// globeLinks returns measured relations between the nodes of a country and a
// target with a known location, over [from, to). The node end is the marker
// linkOrigins picks for the country from the published cells and anchors,
// and the centre of the country for a country without a marker of its own.
// A link of a country the gate withholds, or one measured by fewer than k
// nodes, is left out; the second result counts those.
func (a *API) globeLinks(ctx context.Context, now, from, to time.Time, gate *privacy.Gate, origins map[string]linkOrigin) ([]contract.GlobeLink, int, error) {
	targets, err := a.loadTargets(ctx, "t.latitude IS NOT NULL AND t.longitude IS NOT NULL AND NOT t.anycast", "t.priority DESC, t.id", 500)
	if err != nil {
		return nil, 0, err
	}
	if len(targets) == 0 {
		return nil, 0, nil
	}
	by := map[uuid.UUID]pubTarget{}
	ids := make([]uuid.UUID, len(targets))
	for i, t := range targets {
		by[t.ID], ids[i] = t, t.ID
	}
	rows, err := a.ch.Aggregate(ctx, chq.Query{Res: chq.Pick(from, to, now, chq.MaxPoints), From: from, To: to, Filter: chq.Filter{Targets: ids},
		GroupBy: []chq.Dim{chq.DimCountry, chq.DimTarget}, Limit: maxGlobeLinks})
	if err != nil {
		return nil, 0, err
	}
	var out []contract.GlobeLink
	withheld := 0
	for _, r := range rows {
		c, ok := countryTable[r.Country]
		t := by[r.Target]
		if !ok || t.Lat == nil || t.Lon == nil {
			continue
		}
		if !gate.AllowsMeasured(privacy.Country(r.Country), r.Nodes) {
			withheld++
			continue
		}
		lat, lon := c.Lat, c.Lon
		if o, ok := origins[r.Country]; ok {
			lat, lon = o.Lat, o.Lon
		}
		n := numbersOf(r, false)
		out = append(out, contract.GlobeLink{
			From: contract.GlobeLinkEnd{Lat: lat, Lon: lon, Label: c.Name},
			To:   contract.GlobeLinkEnd{Lat: round2(*t.Lat), Lon: round2(*t.Lon), Label: t.Name},
			Kind: "measurement", MedianLatencyMs: n.P50, LossPct: n.Loss, State: n.State, Samples: int64(r.Total)})
	}
	return out, withheld, nil
}

var facilityKinds = []string{"datacenter", "ixp", "cloud_region"}

// globeFacilities lists registry entities with a location. Their state is
// that of the public targets that belong to them, unknown without any.
func (a *API) globeFacilities(ctx context.Context, now time.Time, createdBefore *time.Time) ([]contract.GlobePoint, error) {
	args := []any{facilityKinds}
	where := "e.kind = ANY($1::text[]) AND e.latitude IS NOT NULL AND e.longitude IS NOT NULL"
	if createdBefore != nil {
		where += " AND e.created_at <= $2"
		args = append(args, *createdBefore)
	}
	list, err := a.loadEntities(ctx, where, "e.kind, e.name, e.id", maxGlobeFacilities, args...)
	if err != nil {
		return nil, err
	}
	states := map[uuid.UUID]string{}
	if createdBefore == nil && len(list) > 0 {
		ids := make([]uuid.UUID, len(list))
		for i, e := range list {
			ids[i] = e.uuid
		}
		targets, err := a.loadTargets(ctx, "t.entity_id = ANY($1)", "t.id", 2000, ids)
		if err != nil {
			return nil, err
		}
		stats, _, err := a.targetStats(ctx, now, targets, nil)
		if err != nil {
			return nil, err
		}
		for i, t := range targets {
			states[*t.EntityID] = worstState(states[*t.EntityID], stats[i].State)
		}
	}
	out := make([]contract.GlobePoint, 0, len(list))
	for _, e := range list {
		p := contract.GlobePoint{ID: e.ID, Kind: e.Kind, Name: e.Name, Lat: *e.Lat, Lon: *e.Lon, Country: e.Country, State: contract.StateUnknown}
		if s := states[e.uuid]; s != "" {
			p.State = s
		}
		if e.Kind == "ixp" {
			p.Href = contract.S("/ixps/" + e.Slug)
		}
		out = append(out, p)
	}
	return out, nil
}

// globeBGP places notable routing events at the centre of the country the
// origin network is registered in. That is an estimate and marked as one.
func (a *API) globeBGP(ctx context.Context, from, to time.Time) ([]contract.GlobeBgpEvent, error) {
	events, _, err := a.routingEvents(ctx, routingQuery{From: from, To: to, Limit: maxGlobeBGP})
	if err != nil {
		return nil, err
	}
	out := make([]contract.GlobeBgpEvent, 0, len(events))
	for _, e := range events {
		if e.Prefix == nil || e.OriginASN == nil {
			continue
		}
		g := contract.GlobeBgpEvent{At: e.At, Kind: e.Kind, Prefix: *e.Prefix, OriginASN: *e.OriginASN, Estimated: true}
		if e.Country != nil {
			if c, ok := countryTable[*e.Country]; ok {
				g.Lat, g.Lon = contract.F(c.Lat), contract.F(c.Lon)
			}
		}
		out = append(out, g)
	}
	return out, nil
}

func (a *API) globe(ctx context.Context, r *http.Request) (httpx.Result, error) {
	q := httpx.Q(r)
	layers := q.Enums("layers", globeLayers...)
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	if len(layers) == 0 {
		layers = globeLayers
	}
	want := map[string]bool{}
	for _, l := range layers {
		want[l] = true
	}
	now := a.now()
	view, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	var g contract.GlobeData
	note := privacy.Note{}
	if want["nodes"] {
		g.Cells = view.Cells
		note.Add(view.CellsWithheld)
	}
	if want["anchors"] {
		g.Anchors = view.Anchors
	}
	if want["incidents"] {
		open, err := a.openIncidents(ctx)
		if err != nil {
			return httpx.Result{}, err
		}
		g.Incidents = globeIncidents(open)
	}
	if want["links"] {
		var withheld int
		if g.Links, withheld, err = a.globeLinks(ctx, now, now.Add(-nowWindow), now, view.Gate, linkOrigins(view.Cells, view.Anchors)); err != nil {
			return httpx.Result{}, err
		}
		note.Add(withheld)
	}
	if want["facilities"] {
		if g.Facilities, err = a.globeFacilities(ctx, now, nil); err != nil {
			return httpx.Result{}, err
		}
	}
	p, err := a.countryPicture(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	if want["countries"] {
		g.Countries = p.sorted()
		note.Add(p.Withheld)
	}
	if want["bgp"] {
		if g.BGP, err = a.globeBGP(ctx, now.Add(-day), now); err != nil {
			return httpx.Result{}, err
		}
	}
	m, err := a.aggMeta(ctx, now, p.Total.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	withholding(&m, view.Gate.K(), note.Suppressed)
	return httpx.Result{Data: g, Meta: m}, nil
}

func sortCells(cells []contract.ProbeCell) {
	sort.Slice(cells, func(i, j int) bool { return cells[i].ID < cells[j].ID })
}
