package privacy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// MemberWindow is how long a node that stopped reporting still counts as a
// member of its groups. A node that has been silent for longer would make a
// group look larger than the set of nodes that can stand behind its numbers.
const MemberWindow = 30 * 24 * time.Hour

// OperatorSQL is the SQL expression of the operator of the node with the
// given table alias. Nodes of one organization share an operator, then
// nodes of one owner. An unclaimed node is grouped with the other unclaimed
// nodes of its /24 (IPv4) or /48 (IPv6), the way the trust engine groups
// perspectives: two such nodes are likely one household. The address enters
// only as a hash and the value never leaves the process.
func OperatorSQL(alias string) string {
	return strings.ReplaceAll(`(CASE
		WHEN n.organization_id IS NOT NULL THEN 'o:' || n.organization_id::text
		WHEN n.owner_user_id IS NOT NULL THEN 'u:' || n.owner_user_id::text
		WHEN n.ipv4 IS NOT NULL THEN 'p4:' || md5(host(network(set_masklen(n.ipv4, 24))))
		WHEN n.ipv6 IS NOT NULL THEN 'p6:' || md5(host(network(set_masklen(n.ipv6, 48))))
		ELSE 'n:' || n.id::text END)`, "n.", alias+".")
}

// PlatformSQL is true for a node owned by the platform.
func PlatformSQL(alias string) string { return "(" + alias + ".ownership = 'platform')" }

// MemberSQL is true for a node that counts as a member of its groups:
// accepted, not quarantined or taken out, and reporting now or within
// MemberWindow. param is the placeholder of the cutoff (now - MemberWindow).
func MemberSQL(alias, param string) string {
	return strings.NewReplacer("n.", alias+".", "$cutoff", param).Replace(
		`coalesce(n.status NOT IN ('pending', 'quarantined', 'revoked', 'retired') AND
		(n.status IN ('online', 'degraded') OR n.last_heartbeat_at >= $cutoff OR n.last_result_at >= $cutoff), false)`)
}

// Querier is what LoadFleet needs of a pool or a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LoadFleet reads the members of the fleet at now.
func LoadFleet(ctx context.Context, q Querier, now time.Time) ([]Node, error) {
	rows, err := q.Query(ctx, `SELECT n.id::text, `+OperatorSQL("n")+`, `+PlatformSQL("n")+`,
			coalesce(n.country::text, ''), coalesce(n.continent::text, ''), n.region_code, coalesce(n.asn, 0), n.network_type
		FROM nodes n WHERE `+MemberSQL("n", "$1"), now.Add(-MemberWindow))
	if err != nil {
		return nil, fmt.Errorf("privacy: load fleet: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Node, error) {
		var n Node
		err := row.Scan(&n.ID, &n.Operator, &n.Platform, &n.Country, &n.Continent, &n.Region, &n.ASN, &n.NetworkType)
		n.Country, n.Continent = strings.TrimSpace(n.Country), strings.TrimSpace(n.Continent)
		return n, err
	})
	if err != nil {
		return nil, fmt.Errorf("privacy: load fleet: %w", err)
	}
	return out, nil
}

// LoadGate reads the fleet and builds its gate.
func LoadGate(ctx context.Context, q Querier, now time.Time, k int) (*Gate, error) {
	nodes, err := LoadFleet(ctx, q, now)
	if err != nil {
		return nil, err
	}
	return FromNodes(k, nodes), nil
}
