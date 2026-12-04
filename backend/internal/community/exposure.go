package community

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// exposureJSON lists the groups in which the contributor is the only
// operator of community nodes (threat C-5). The public lists of countries
// and networks would tie every node of such a group to the profile, so the
// website asks before it switches them on.
type exposureJSON struct {
	Countries []string `json:"countries"`
	Networks  []asRef  `json:"networks"`
}

// listedNode is a node of the contributor as the public profile lists it.
type listedNode struct {
	country, asName, operator string
	asn                       int64
}

// exposure computes the groups of one for the contributor. It looks at the
// nodes the public profile would list and at the members of the fleet as the
// privacy gate counts them. Platform nodes do not keep a group from being a
// group of one: they are not someone else who could have run the nodes.
func (s *Service) exposure(ctx context.Context, userID string) (*exposureJSON, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT COALESCE(n.country::text,''), COALESCE(n.asn,0), n.as_name, `+privacy.OperatorSQL("n")+`
		FROM nodes n JOIN node_contributions nc ON nc.node_id = n.id
		WHERE n.owner_user_id = $1::uuid AND nc.counted AND n.public_visibility <> 'hidden' AND n.status <> 'retired'`, userID)
	if err != nil {
		return nil, fmt.Errorf("community: exposure: %w", err)
	}
	var own []listedNode
	for rows.Next() {
		var n listedNode
		if err := rows.Scan(&n.country, &n.asn, &n.asName, &n.operator); err != nil {
			rows.Close()
			return nil, fmt.Errorf("community: exposure: %w", err)
		}
		n.country = strings.TrimSpace(n.country)
		own = append(own, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("community: exposure: %w", err)
	}
	fleet, err := privacy.LoadFleet(ctx, s.pool, s.now())
	if err != nil {
		return nil, fmt.Errorf("community: exposure: %w", err)
	}
	return groupsOfOne(own, fleet), nil
}

// groupsOfOne is the pure part of exposure.
func groupsOfOne(own []listedNode, fleet []privacy.Node) *exposureJSON {
	mine := map[string]bool{}
	for _, n := range own {
		mine[n.operator] = true
	}
	others := map[privacy.Key]bool{}
	for _, n := range fleet {
		if n.Platform || mine[n.Operator] {
			continue
		}
		if n.Country != "" {
			others[privacy.Country(n.Country)] = true
		}
		if n.ASN != 0 {
			others[privacy.ASN(n.ASN)] = true
		}
	}
	out := &exposureJSON{Countries: []string{}, Networks: []asRef{}}
	seenC, seenA := map[string]bool{}, map[int64]bool{}
	for _, n := range own {
		if n.country != "" && !seenC[n.country] && !others[privacy.Country(n.country)] {
			out.Countries = append(out.Countries, n.country)
		}
		seenC[n.country] = true
		if n.asn != 0 && !seenA[n.asn] && !others[privacy.ASN(n.asn)] {
			out.Networks = append(out.Networks, asRef{n.asn, n.asName})
		}
		seenA[n.asn] = true
	}
	sort.Strings(out.Countries)
	sort.Slice(out.Networks, func(i, j int) bool { return out.Networks[i].ASN < out.Networks[j].ASN })
	return out
}
