package publicapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// Replay is GET /replay: the globe and the platform statistics as of a past
// time. Cells and node counts come from the fleet snapshot the coverage
// engine writes every five minutes (coverage_snapshots), incidents from
// incident_snapshots, measured values from the rollups.
type Replay struct {
	At contract.Time `json:"at"`
	// SnapshotAt is the time of the fleet snapshot used, null when there is
	// none within replaySnapshotTolerance before At. Without a snapshot the
	// cells are empty and the node counts of Stats are 0 and mean "unknown".
	SnapshotAt *contract.Time         `json:"snapshot_at"`
	Globe      contract.GlobeData     `json:"globe"`
	Stats      contract.OverviewStats `json:"stats"`
}

const (
	replayMaxAge            = 90 * day
	replaySnapshotTolerance = 30 * time.Minute
)

type snapCountry struct {
	Online, Total, IPv6, ASNs int
	// Community nodes and the tokens of their operators.
	Community int
	Operators map[string]bool
}

type snapCell struct {
	index     uint32
	country   string
	netType   string
	count     int
	community int
	operators []string
}

// fleetSnap is one snapshot of coverage_snapshots.
type fleetSnap struct {
	At                  time.Time
	Online, Total, IPv6 int
	Countries           map[string]*snapCountry
	cells               []snapCell
	// Legacy is true when a row predates the privacy columns (ClickHouse
	// migration 0011). Such a snapshot cannot tell operators apart, so its
	// cells and its counts per country are not published.
	Legacy bool
}

// gate is the privacy gate over the countries of the snapshot.
func (s *fleetSnap) gate(k int) *privacy.Gate {
	g := privacy.NewGate(k)
	for code, c := range s.Countries {
		if code == "" {
			continue
		}
		ops := make([]string, 0, len(c.Operators))
		for op := range c.Operators {
			ops = append(ops, op)
		}
		g.AddCounts(privacy.Country(code), max(c.Total-c.Community, 0), c.Community, ops)
	}
	return g
}

func tokenStrings(tokens []uint64) []string {
	out := make([]string, len(tokens))
	for i, t := range tokens {
		out[i] = strconv.FormatUint(t, 16)
	}
	return out
}

// fleetSnapshot returns the newest fleet snapshot in [at-tolerance, at], nil
// when there is none.
func (a *API) fleetSnapshot(ctx context.Context, at time.Time, tolerance time.Duration) (*fleetSnap, error) {
	rows, err := a.ch.Query(ctx, `SELECT at, toString(country), toString(network_type), nodes_online, nodes_total, nodes_ipv6, asns, cells, cell_counts,
			privacy_version, community_nodes, operators, cell_community, cell_operators
		FROM coverage_snapshots WHERE at = (SELECT max(at) FROM coverage_snapshots
			WHERE at <= toDateTime(@t_at, 'UTC') AND at >= toDateTime(@t_min, 'UTC')) AND at >= toDateTime(@t_min, 'UTC') LIMIT 5000`,
		chq.Named("t_at", at.Unix()), chq.Named("t_min", at.Add(-tolerance).Unix()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var s *fleetSnap
	for rows.Next() {
		var (
			t                         time.Time
			country, ntype            string
			online, total, ipv6, asns uint32
			cells                     []uint32
			counts                    []uint16
			version                   uint8
			community                 uint32
			operators                 []uint64
			cellCommunity             []uint16
			cellOperators             [][]uint64
		)
		if err := rows.Scan(&t, &country, &ntype, &online, &total, &ipv6, &asns, &cells, &counts,
			&version, &community, &operators, &cellCommunity, &cellOperators); err != nil {
			return nil, chq.Err(err)
		}
		if s == nil {
			s = &fleetSnap{At: t.UTC(), Countries: map[string]*snapCountry{}}
		}
		s.Online, s.Total, s.IPv6 = s.Online+int(online), s.Total+int(total), s.IPv6+int(ipv6)
		c := s.Countries[country]
		if c == nil {
			c = &snapCountry{Operators: map[string]bool{}}
			s.Countries[country] = c
		}
		c.Online, c.Total, c.IPv6, c.ASNs = c.Online+int(online), c.Total+int(total), c.IPv6+int(ipv6), c.ASNs+int(asns)
		if version == 0 || len(cellCommunity) != len(cells) || len(cellOperators) != len(cells) {
			s.Legacy = true
			continue
		}
		c.Community += int(community)
		for _, op := range tokenStrings(operators) {
			c.Operators[op] = true
		}
		for i, idx := range cells {
			if i < len(counts) && counts[i] > 0 {
				s.cells = append(s.cells, snapCell{index: idx, country: country, netType: ntype, count: int(counts[i]),
					community: int(cellCommunity[i]), operators: tokenStrings(cellOperators[i])})
			}
		}
	}
	return s, chq.Err(rows.Err())
}

// probeCells runs the snapshot through the privacy merge. A snapshot stores
// counts, community counts and operator tokens per 1 degree cell, so those go
// through the same steps as live nodes. What a snapshot does not hold per
// cell (IPv6, result age, latency) stays empty. The second result counts the
// groups left out. A legacy snapshot has no cells.
func (s *fleetSnap) probeCells(minCell, minGroup int) ([]contract.ProbeCell, int) {
	if s.Legacy {
		return []contract.ProbeCell{}, len(s.Countries)
	}
	place := make([]Placement, 0, len(s.cells))
	kept := make([]snapCell, 0, len(s.cells))
	for _, c := range s.cells {
		lat, lon, ok := CellIndexCenter(c.index)
		if !ok {
			continue
		}
		place = append(place, Placement{Lat: lat, Lon: lon, HasPosition: true, Country: c.country, Weight: c.count,
			Community: c.community, Operators: c.operators})
		kept = append(kept, c)
	}
	ids := AssignCells(place, minCell, minGroup)
	type agg struct {
		cell    contract.ProbeCell
		country string
		mixed   bool
	}
	cells := map[string]*agg{}
	for i, c := range kept {
		id := ids[i]
		if id == "" {
			continue
		}
		a := cells[id]
		if a == nil {
			_, lat, lon, _ := CellCenter(id)
			a = &agg{cell: contract.ProbeCell{ID: id, Lat: lat, Lon: lon, NetworkTypes: map[string]int{}}, country: c.country}
			cells[id] = a
		}
		if a.country != c.country {
			a.mixed = true
		}
		a.cell.Nodes += c.count
		a.cell.Online += c.count
		a.cell.NetworkTypes[c.netType] += c.count
	}
	out := make([]contract.ProbeCell, 0, len(cells))
	for _, a := range cells {
		if !a.mixed && a.country != "" {
			a.cell.Country = contract.S(a.country)
		}
		out = append(out, a.cell)
	}
	sortCells(out)
	return out, withheldCells(place, ids)
}

type incidentAt struct {
	status, severity string
	countries        []string
}

// incidentsAt returns the public incidents that were open at the given time,
// with the state they had then.
func (a *API) incidentsAt(ctx context.Context, at time.Time) ([]contract.GlobeIncident, error) {
	rows, err := a.ch.Query(ctx, `SELECT incident_id, argMax(toString(status), at), argMax(toString(severity), at), argMax(countries, at)
		FROM incident_snapshots WHERE at <= toDateTime(@t_at, 'UTC') AND at >= toDateTime(@t_min, 'UTC') GROUP BY incident_id LIMIT 2000`,
		chq.Named("t_at", at.Unix()), chq.Named("t_min", at.Add(-replayMaxAge).Unix()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	state := map[uuid.UUID]incidentAt{}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		var s incidentAt
		if err := rows.Scan(&id, &s.status, &s.severity, &s.countries); err != nil {
			return nil, chq.Err(err)
		}
		if s.status != "resolved" && s.status != "false_positive" {
			state[id] = s
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, chq.Err(err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	prows, err := a.d.Pool.Query(ctx, `SELECT i.id, i.public_id, i.title, i.analysis->'title_text' FROM incidents i WHERE `+incidentPublic+` AND i.id = ANY($1) ORDER BY i.started_at DESC, i.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("publicapi: replay incidents: %w", err)
	}
	var out []contract.IncidentSummary
	var id uuid.UUID
	var publicID, title string
	var titleText *contract.LocalizedText
	_, err = pgx.ForEachRow(prows, []any{&id, &publicID, &title, &titleText}, func() error {
		st := state[id]
		out = append(out, contract.IncidentSummary{ID: id.String(), PublicID: publicID, Title: title, TitleText: titleText, Severity: st.severity,
			Status: st.status, AffectedCountries: st.countries})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("publicapi: replay incidents: %w", err)
	}
	return globeIncidents(out), nil
}

func (a *API) replay(ctx context.Context, r *http.Request) (httpx.Result, error) {
	now := a.now()
	q := httpx.Q(r)
	atp := q.Time("at")
	if atp == nil && !q.Has("at") {
		q.Fail("at", "is required (RFC 3339 timestamp)")
	}
	if atp != nil && (atp.After(now) || now.Sub(*atp) > replayMaxAge) {
		q.Fail("at", "must lie within the last 90 days")
	}
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	at := *atp
	out := Replay{At: contract.T(at)}

	snap, err := a.fleetSnapshot(ctx, at, replaySnapshotTolerance)
	if err != nil {
		return httpx.Result{}, err
	}
	res := chq.Pick(at.Add(-nowWindow), at, now, chq.MaxPoints)
	from := at.Add(-max(nowWindow, 3*res.Step()))
	byCountry, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: at, GroupBy: []chq.Dim{chq.DimCountry}, Limit: 400})
	if err != nil {
		return httpx.Result{}, err
	}
	reporting, err := a.ch.One(ctx, res, from, at, chq.Filter{}, false)
	if err != nil {
		return httpx.Result{}, err
	}
	if out.Globe.Incidents, err = a.incidentsAt(ctx, at); err != nil {
		return httpx.Result{}, err
	}
	incidents := map[string]int{}
	for _, i := range out.Globe.Incidents {
		for _, c := range i.Countries {
			incidents[c]++
		}
	}
	rowOf := map[string]chq.Row{}
	for _, row := range byCountry {
		if row.Country != "" {
			rowOf[row.Country] = row
		}
	}
	// The groups of the past are judged by the snapshot of that time, not
	// by the fleet of today (threat B8-2). Without a snapshot nothing is
	// known about them, and a measured value needs k nodes behind it.
	k := a.d.Options.MinGroup
	gate := privacy.NewGate(k)
	if snap != nil && !snap.Legacy {
		gate = snap.gate(k)
	}
	note := privacy.Note{}
	states := map[string]contract.CountryState{}
	for code, row := range rowOf {
		states[code] = countryState(gate, code, nil, row, incidents[code])
	}
	if snap != nil {
		minCell, err := a.minCellNodes(ctx)
		if err != nil {
			return httpx.Result{}, fmt.Errorf("publicapi: read public.min_cell_nodes: %w", err)
		}
		out.SnapshotAt = contract.TP(&snap.At)
		var withheld int
		out.Globe.Cells, withheld = snap.probeCells(minCell, k)
		note.Add(withheld)
		out.Stats.NodesOnline, out.Stats.NodesTotal = snap.Online, snap.Total
		out.Stats.IPv6NodeShare = ratio(snap.IPv6, snap.Online)
		for code, c := range snap.Countries {
			if c.Online > 0 {
				out.Stats.CountriesCovered++
			}
			if code == "" || snap.Legacy {
				continue
			}
			s := countryState(gate, code, nil, rowOf[code], incidents[code])
			if !s.Suppressed {
				s.NodesOnline, s.ASNs, s.IPv6NodeShare = c.Online, c.ASNs, ratio(c.IPv6, c.Online)
			}
			states[code] = s
		}
	}
	picture := &countryPicture{States: states}
	for _, s := range states {
		if s.Suppressed {
			note.Withhold()
		}
	}
	out.Globe.Countries = picture.sorted()
	// Networks and targets as the rollups saw them: distinct networks that
	// reported and distinct targets measured in the hour before At.
	hourRes := chq.Pick(at.Add(-time.Hour), at, now, chq.MaxPoints)
	hourRow, err := a.ch.One(ctx, hourRes, at.Add(-max(time.Hour, 2*hourRes.Step())), at, chq.Filter{}, false)
	if err != nil {
		return httpx.Result{}, err
	}
	out.Stats.NetworksObserved = hourRow.ASNs
	const rateWindow = 5 * time.Minute
	last, err := a.ch.Global(ctx, at.Add(-rateWindow), at)
	if err != nil {
		return httpx.Result{}, err
	}
	if last.Total > 0 {
		out.Stats.MeasurementsPerSec = r2(contract.F(float64(last.Total) / rateWindow.Seconds()))
	}
	hour, err := a.ch.Global(ctx, at.Add(-time.Hour), at)
	if err != nil {
		return httpx.Result{}, err
	}
	out.Stats.TargetsMonitored = hour.Targets
	if hour.Total > 0 {
		out.Stats.ObservedAvailability = r4(contract.F(float64(hour.OK) / float64(hour.Total)))
	}
	today, err := a.ch.Global(ctx, at.Truncate(day), at)
	if err != nil {
		return httpx.Result{}, err
	}
	if today.Total > 0 {
		out.Stats.MeasurementsToday = contract.I(int64(today.Total))
	}

	var linksWithheld int
	if out.Globe.Links, linksWithheld, err = a.globeLinks(ctx, now, from, at, gate, linkOrigins(out.Globe.Cells, out.Globe.Anchors)); err != nil {
		return httpx.Result{}, err
	}
	note.Add(linksWithheld)
	if out.Globe.Facilities, err = a.globeFacilities(ctx, now, &at); err != nil {
		return httpx.Result{}, err
	}
	if out.Globe.BGP, err = a.globeBGP(ctx, at.Add(-day), at); err != nil {
		return httpx.Result{}, err
	}

	// Freshness of a replay is relative to the replayed moment: how old the
	// newest ingested data before At was.
	m := a.meta(now)
	cov := reporting.Coverage()
	m.Coverage = &cov
	var newest time.Time
	var buckets uint64
	if err := a.ch.Scan(ctx, `SELECT max(bucket), count() FROM agg_global_1m WHERE bucket >= toDateTime(@t_from, 'UTC') AND bucket <= toDateTime(@t_at, 'UTC')`,
		[]any{chq.Named("t_from", at.Add(-2*day).Unix()), chq.Named("t_at", at.Unix())}, &newest, &buckets); err != nil {
		return httpx.Result{}, err
	}
	f := chq.FreshnessOf(at, nil)
	if buckets > 0 {
		f = chq.FreshnessOf(at, &newest)
	}
	m.Freshness = &f
	withholding(&m, gate.K(), note.Suppressed)
	return httpx.Result{Data: out, Meta: m}, nil
}
