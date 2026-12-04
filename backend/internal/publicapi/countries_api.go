package publicapi

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// countryPicture is the state of all countries at one moment: node counts
// from the fleet, measured values from the rollups of the last nowWindow
// (measurements made by nodes in the country).
type countryPicture struct {
	States map[string]contract.CountryState
	Rows   map[string]chq.Row
	// Total is the aggregate over all countries.
	Total chq.Row
	// Withheld are the countries that hold too few nodes or operators to be
	// described (privacy.Gate). They are in States with Suppressed set.
	Withheld int
}

// sorted lists the countries that may be described. The others are left
// out: Withheld counts them.
func (p *countryPicture) sorted() []contract.CountryState {
	out := make([]contract.CountryState, 0, len(p.States))
	for _, s := range p.States {
		if !s.Suppressed {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NodesOnline != out[j].NodesOnline {
			return out[i].NodesOnline > out[j].NodesOnline
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// countryState builds the state of one country. c may be nil (no nodes). A
// country the gate withholds keeps only its code and its incidents, which
// describe the Internet and not the nodes.
func countryState(gate *privacy.Gate, code string, c *countryNodes, row chq.Row, incidents int) contract.CountryState {
	if !gate.Allows(privacy.Country(code)) {
		return suppressedCountry(code, incidents)
	}
	n := gatedNumbers(gate, privacy.Country(code), row, false)
	s := contract.CountryState{Code: code, State: n.State, MedianLatencyMs: n.P50, LossPct: n.Loss, Incidents: incidents}
	if c != nil {
		s.NodesOnline, s.ASNs, s.IPv6NodeShare = c.Online, len(c.ASNsOnline), ratio(c.IPv6Online, c.Online)
	}
	return s
}

func suppressedCountry(code string, incidents int) contract.CountryState {
	return contract.CountryState{Code: code, State: contract.StateInsufficient, Incidents: incidents, Suppressed: true}
}

func (a *API) countryPicture(ctx context.Context) (*countryPicture, error) {
	v, err := a.cache.Do(ctx, "~countries", 10*time.Second, func(ctx context.Context) (any, error) {
		now := a.now()
		view, err := a.nodeView(ctx)
		if err != nil {
			return nil, err
		}
		res, from, to := window(now, nowWindow)
		rows, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, GroupBy: []chq.Dim{chq.DimCountry}, Limit: 400})
		if err != nil {
			return nil, err
		}
		total, err := a.ch.One(ctx, res, from, to, chq.Filter{}, false)
		if err != nil {
			return nil, err
		}
		open, err := a.openIncidents(ctx)
		if err != nil {
			return nil, err
		}
		incidents := map[string]int{}
		for _, i := range open {
			for _, c := range i.AffectedCountries {
				incidents[c]++
			}
		}
		p := &countryPicture{States: map[string]contract.CountryState{}, Rows: map[string]chq.Row{}, Total: total}
		for _, r := range rows {
			if r.Country != "" {
				p.Rows[r.Country] = r
			}
		}
		for code, c := range view.Countries {
			p.States[code] = countryState(view.Gate, code, c, p.Rows[code], incidents[code])
		}
		for code, r := range p.Rows {
			if _, ok := p.States[code]; !ok {
				p.States[code] = countryState(view.Gate, code, nil, r, incidents[code])
			}
		}
		for _, s := range p.States {
			if s.Suppressed {
				p.Withheld++
			}
		}
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*countryPicture), nil
}

func countrySummary(s contract.CountryState, c *countryNodes, row chq.Row) contract.CountrySummary {
	if s.Suppressed {
		c, row = nil, chq.Row{}
	}
	out := contract.CountrySummary{CountryState: s, Name: countryName(s.Code), Continent: continentOf(s.Code),
		CoverageLevel: chq.CoverageOf(row.Nodes, row.ASNs, row.Countries).Level}
	if c != nil {
		out.Networks = len(c.ASNsAll)
	}
	return out
}

func (a *API) countries(ctx context.Context, _ *http.Request) (httpx.Result, error) {
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	view, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	p, err := a.countryPicture(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	states := p.sorted()
	out := make([]contract.CountrySummary, 0, len(states))
	for _, s := range states {
		out = append(out, countrySummary(s, view.Countries[s.Code], p.Rows[s.Code]))
	}
	m, err := a.aggMeta(ctx, a.now(), p.Total.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	withholding(&m, view.Gate.K(), p.Withheld)
	return httpx.Result{Data: out, Meta: m}, nil
}

// asRow is the registry entry of a network.
type asRow struct {
	ASN         int64
	Name        string
	OrgName     string
	Country     string
	NetworkType string
}

// asInfo loads the registry entries of some networks.
func (a *API) asInfo(ctx context.Context, asns []int64) (map[int64]asRow, error) {
	out := map[int64]asRow{}
	if len(asns) == 0 {
		return out, nil
	}
	rows, err := a.d.Pool.Query(ctx, `SELECT asn, name, org_name, coalesce(country::text, ''), network_type FROM autonomous_systems WHERE asn = ANY($1)`, asns)
	if err != nil {
		return nil, fmt.Errorf("publicapi: load networks: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (asRow, error) {
		var r asRow
		return r, row.Scan(&r.ASN, &r.Name, &r.OrgName, &r.Country, &r.NetworkType)
	})
	for _, r := range list {
		out[r.ASN] = r
	}
	return out, err
}

func validCountryCode(code string) bool {
	return len(code) == 2 && code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z'
}

func (a *API) countryDetail(ctx context.Context, r *http.Request) (httpx.Result, error) {
	code := strings.ToUpper(strings.TrimSpace(r.PathValue("code")))
	if !validCountryCode(code) {
		return httpx.Result{}, httpx.Validation("Invalid country code.", httpx.Field("code", "must be an ISO 3166-1 alpha-2 country code"))
	}
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	now := a.now()
	view, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	p, err := a.countryPicture(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	gate, note := view.Gate, privacy.Note{}
	c, row := view.Countries[code], p.Rows[code]
	state, ok := p.States[code]
	if !ok {
		// A country nobody measures from: the state is unknown, not an error.
		state = countryState(gate, code, nil, chq.Row{}, 0)
	}
	if state.Suppressed {
		// Too few nodes or operators: nothing below the country is said
		// either, and meta.coverage must not count them.
		c, row = nil, chq.Row{}
		note.Withhold()
	}
	d := contract.CountryDetail{CountrySummary: countrySummary(state, c, row)}

	if c != nil {
		for rc, reg := range c.Regions {
			// A region with fewer nodes than a cell may hold would point at
			// them, and so would one with too few operators.
			if reg.Total >= view.MinCell && gate.Allows(privacy.Region(code, rc)) {
				d.Regions = append(d.Regions, contract.CountryRegion{Code: rc, Name: reg.Name, NodesOnline: reg.Online})
			} else {
				note.Withhold()
			}
		}
		sort.Slice(d.Regions, func(i, j int) bool { return d.Regions[i].Code < d.Regions[j].Code })

		asns := make([]int64, 0, len(c.ASNsAll))
		for asn := range c.ASNsAll {
			asns = append(asns, asn)
		}
		info, err := a.asInfo(ctx, asns)
		if err != nil {
			return httpx.Result{}, err
		}
		res, from, to := window(now, statsWindow)
		rows, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, Filter: chq.Filter{Countries: []string{code}},
			GroupBy: []chq.Dim{chq.DimASN}, Limit: 2000})
		if err != nil {
			return httpx.Result{}, err
		}
		byASN := map[int64]chq.Row{}
		for _, r := range rows {
			byASN[int64(r.ASN)] = r
		}
		for _, asn := range asns {
			key := privacy.CountryASN(code, asn)
			if !gate.Allows(key) {
				note.Withhold()
				continue
			}
			n := gatedNumbers(gate, key, byASN[asn], true)
			name, ntype := info[asn].Name, info[asn].NetworkType
			if ntype == "" {
				ntype = "UNK"
			}
			d.Providers = append(d.Providers, contract.CountryProvider{ASN: asn, Name: name, NodesOnline: c.ASNsOnline[asn], NetworkType: ntype,
				MedianLatencyMs: n.P50, LossPct: n.Loss})
		}
		sort.Slice(d.Providers, func(i, j int) bool {
			if d.Providers[i].NodesOnline != d.Providers[j].NodesOnline {
				return d.Providers[i].NodesOnline > d.Providers[j].NodesOnline
			}
			return d.Providers[i].ASN < d.Providers[j].ASN
		})
		if len(d.Providers) > 100 {
			d.Providers = d.Providers[:100]
		}
	}

	dns, err := a.loadTargets(ctx, "t.category = ANY($1::text[])", "t.priority DESC, t.name, t.id", 20, dnsListCategories)
	if err != nil {
		return httpx.Result{}, err
	}
	if !state.Suppressed {
		all, _, err := a.targetStats(ctx, now, dns, []string{code})
		if err != nil {
			return httpx.Result{}, err
		}
		// A resolver measured by fewer than k nodes of the country is the
		// view of those nodes.
		for _, s := range all {
			if gate.AllowsMeasured(privacy.Country(code), s.NodesReporting) {
				d.DNS = append(d.DNS, s)
			} else if s.Measurements > 0 {
				note.Withhold()
			}
		}
	}
	if d.IncidentsOpen, err = a.queryIncidents(ctx, incidentOpen+" AND $1 = ANY(i.affected_countries)", incidentBySever, 20, code); err != nil {
		return httpx.Result{}, err
	}
	if d.IncidentsRecent, err = a.queryIncidents(ctx, "NOT ("+incidentOpen+") AND $1 = ANY(i.affected_countries) AND i.started_at >= $2",
		incidentByStart, 10, code, now.Add(-30*day)); err != nil {
		return httpx.Result{}, err
	}
	m, err := a.aggMeta(ctx, now, chq.CoverageOf(row.Nodes, row.ASNs, row.Countries))
	if err != nil {
		return httpx.Result{}, err
	}
	withholding(&m, gate.K(), note.Suppressed)
	return httpx.Result{Data: d, Meta: m}, nil
}
