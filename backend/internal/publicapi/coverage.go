package publicapi

import (
	"context"
	"fmt"
	"net/http"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

const (
	// overrepresentedShare is the share of all online nodes above which a
	// single network is listed as overrepresented.
	overrepresentedShare = 0.10
	maxGapEntries        = 200
)

// mainNetworkTypes are the kinds of access a country should be seen through.
var mainNetworkTypes = []string{"RES", "MOB", "DC"}

// coverageFacts fills what the API reads directly from the data: the totals
// and three kinds of gaps. Score, components and the gaps that need a notion
// of what coverage is wanted are left to the scorer.
func (a *API) coverageFacts(ctx context.Context, view *nodeView) (contract.CoverageReport, error) {
	t := view.Totals
	rep := contract.CoverageReport{Totals: contract.CoverageTotals{NodesOnline: t.Online, Countries: t.Countries, ASNs: t.ASNs,
		IPv6Nodes: t.IPv6Online, ResidentialNodes: t.Residential, MobileNodes: t.Mobile}}

	var over []int64
	for asn, as := range view.ASNs {
		if t.Online > 0 && as.Online >= 2 && float64(as.Online)/float64(t.Online) > overrepresentedShare {
			over = append(over, asn)
		}
	}
	info, err := a.asInfo(ctx, over)
	if err != nil {
		return rep, err
	}
	for _, asn := range over {
		rep.Gaps.OverrepresentedASNs = append(rep.Gaps.OverrepresentedASNs, contract.OverrepresentedASN{ASN: asn, Name: info[asn].Name,
			Share: *ratio(view.ASNs[asn].Online, t.Online)})
	}
	sort.Slice(rep.Gaps.OverrepresentedASNs, func(i, j int) bool {
		x, y := rep.Gaps.OverrepresentedASNs[i], rep.Gaps.OverrepresentedASNs[j]
		if x.Share != y.Share {
			return x.Share > y.Share
		}
		return x.ASN < y.ASN
	})

	for code, c := range view.Countries {
		if c.Online == 0 {
			continue
		}
		for _, nt := range mainNetworkTypes {
			if c.TypesOnline[nt] == 0 {
				rep.Gaps.MissingNetworkTypes = append(rep.Gaps.MissingNetworkTypes, contract.MissingNetworkType{Country: code, NetworkType: nt})
			}
		}
	}
	sort.Slice(rep.Gaps.MissingNetworkTypes, func(i, j int) bool {
		x, y := rep.Gaps.MissingNetworkTypes[i], rep.Gaps.MissingNetworkTypes[j]
		if x.Country != y.Country {
			return x.Country < y.Country
		}
		return x.NetworkType < y.NetworkType
	})
	if len(rep.Gaps.MissingNetworkTypes) > maxGapEntries {
		rep.Gaps.MissingNetworkTypes = rep.Gaps.MissingNetworkTypes[:maxGapEntries]
	}

	rows, err := a.d.Pool.Query(ctx, `SELECT t.id::text, t.name, count(DISTINCT m.node_id)::int, t.min_nodes
		FROM targets t LEFT JOIN measurement_assignments m ON m.target_id = t.id AND m.active
		WHERE `+targetPublic+` GROUP BY t.id HAVING count(DISTINCT m.node_id) < t.min_nodes
		ORDER BY count(DISTINCT m.node_id), t.name, t.id`+fmt.Sprintf(` LIMIT %d`, maxGapEntries))
	if err != nil {
		return rep, fmt.Errorf("publicapi: under-observed targets: %w", err)
	}
	rep.Gaps.TargetsUnderObserved, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.TargetUnderObserved, error) {
		var u contract.TargetUnderObserved
		return u, row.Scan(&u.TargetID, &u.Name, &u.Nodes, &u.Wanted)
	})
	if err != nil {
		return rep, fmt.Errorf("publicapi: under-observed targets: %w", err)
	}
	return rep, nil
}

func (a *API) coverage(ctx context.Context, _ *http.Request) (httpx.Result, error) {
	// The score is the coverage engine's to compute. Without it there is no
	// report: totals next to a made-up or missing score would mislead.
	if a.d.Coverage == nil {
		return httpx.Result{}, httpx.Unavailable("The coverage engine is not available.")
	}
	view, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	rep, err := a.coverageFacts(ctx, view)
	if err != nil {
		return httpx.Result{}, err
	}
	if err := a.d.Coverage.Score(ctx, &rep); err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: coverage score: %w", err)
	}
	withheld := gateGaps(view.Gate, &rep.Gaps)
	res, err := a.fleetResult(ctx, view, rep)
	withholding(&res.Meta, view.Gate.K(), withheld)
	return res, err
}

// gateGaps removes the entries of the gap lists that describe a group the
// gate withholds, whoever computed them, and returns how many groups that
// were. A small country stays out of the lists entirely: naming the network
// types it lacks would say that it has nodes.
func gateGaps(gate *privacy.Gate, gaps *contract.CoverageGaps) int {
	withheld := map[privacy.Key]bool{}
	under := gaps.UnderrepresentedCountries[:0]
	for _, c := range gaps.UnderrepresentedCountries {
		if key := privacy.Country(c.Code); !gate.Allows(key) {
			withheld[key] = true
			continue
		}
		under = append(under, c)
	}
	gaps.UnderrepresentedCountries = under
	over := gaps.OverrepresentedASNs[:0]
	for _, o := range gaps.OverrepresentedASNs {
		if key := privacy.ASN(o.ASN); !gate.Allows(key) {
			withheld[key] = true
			continue
		}
		over = append(over, o)
	}
	gaps.OverrepresentedASNs = over
	missing := gaps.MissingNetworkTypes[:0]
	for _, m := range gaps.MissingNetworkTypes {
		if key := privacy.Country(m.Country); !gate.Allows(key) {
			withheld[key] = true
			continue
		}
		missing = append(missing, m)
	}
	gaps.MissingNetworkTypes = missing
	return len(withheld)
}
