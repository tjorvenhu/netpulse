package community

// JSON shapes of packages/api-client/src/types-community.ts and the queries
// that fill them. Shared by the public, signed-in and admin handlers.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// SQL conditions on the alias n of table nodes. They mirror
// NodeFacts.Validated and NodeFacts.Active.
const sqlValidated = `(n.trust_level IN ('trusted','reduced') AND n.status NOT IN ('pending','quarantined','revoked','retired') AND n.last_heartbeat_at IS NOT NULL)`

// sqlActive needs the cutoff (now minus activeWindow) as the given parameter.
func sqlActive(param string) string {
	return `(` + sqlValidated + ` AND n.last_heartbeat_at >= ` + param + `)`
}

type pgQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type scoreJSON struct {
	Score             float64          `json:"score"`
	Eligible          bool             `json:"eligible"`
	NotEligibleReason *string          `json:"not_eligible_reason"`
	Components        []ScoreComponent `json:"components"`
	Perspectives      int              `json:"perspectives"`
	NodesCounted      int              `json:"nodes_counted"`
	NodesTotal        int              `json:"nodes_total"`
	ComputedAt        time.Time        `json:"computed_at"`
}

type awardJSON struct {
	Key       string         `json:"key"`
	Grade     int            `json:"grade"`
	AwardedAt time.Time      `json:"awarded_at"`
	Context   map[string]any `json:"context"`
}

type needJSON struct {
	ID           string   `json:"id"`
	ScopeType    string   `json:"scope_type"`
	Country      *string  `json:"country"`
	RegionName   string   `json:"region_name"`
	ASN          *int64   `json:"asn"`
	ASName       string   `json:"as_name"`
	NetworkType  string   `json:"network_type"`
	Level        string   `json:"level"`
	Priority     int      `json:"priority"`
	ReasonCode   string   `json:"reason_code"`
	NodesCurrent int      `json:"nodes_current"`
	NodesWanted  int      `json:"nodes_wanted"`
	Pledges      int      `json:"pledges"`
	Lat          *float64 `json:"lat"`
	Lon          *float64 `json:"lon"`
	PledgedByMe  *bool    `json:"pledged_by_me,omitempty"`
	// Suppressed is true when the nodes of the scope are a group below the
	// minimum (package privacy): nodes_current is then 0 and means withheld.
	Suppressed bool `json:"suppressed,omitempty"`
}

// needGroup is the privacy group of the scope of a need.
func needGroup(r NeedRow) privacy.Key {
	switch r.ScopeType {
	case "region":
		return privacy.Region(r.Country, r.RegionCode)
	case "asn":
		if r.Country == "" {
			return privacy.ASN(r.ASN)
		}
		return privacy.CountryASN(r.Country, r.ASN)
	case "access_type":
		return privacy.CountryType(r.Country, r.NetworkType)
	}
	return privacy.Country(r.Country)
}

// needView converts a row. mine is nil for anonymous callers. g withholds
// the node count of a scope below the minimum group; nil shows everything
// (admin).
func needView(r NeedRow, pledges map[string]int, mine map[string]bool, g *privacy.Gate) needJSON {
	n := needJSON{
		ID: r.ID, ScopeType: r.ScopeType, RegionName: r.RegionName, ASName: r.ASName, NetworkType: r.NetworkType,
		Level: r.Level, Priority: r.Priority, ReasonCode: r.ReasonCode, NodesCurrent: r.NodesCurrent,
		NodesWanted: r.NodesWanted, Pledges: pledges[r.ID], Lat: r.Lat, Lon: r.Lon,
	}
	if r.NodesCurrent > 0 && !g.Allows(needGroup(r)) {
		n.NodesCurrent, n.Suppressed = 0, true
	}
	if r.Country != "" {
		c := r.Country
		n.Country = &c
	}
	if r.ASN != 0 {
		a := r.ASN
		n.ASN = &a
	}
	if mine != nil {
		v := mine[r.ID]
		n.PledgedByMe = &v
	}
	return n
}

func needViews(rows []NeedRow, pledges map[string]int, mine map[string]bool, g *privacy.Gate) []needJSON {
	out := make([]needJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, needView(r, pledges, mine, g))
	}
	return out
}

// gate loads the privacy gate of the fleet as it is now.
func (s *Service) gate(ctx context.Context) (*privacy.Gate, error) {
	g, err := privacy.LoadGate(ctx, s.pool, s.now(), s.opts.MinGroup)
	if err != nil {
		return nil, fmt.Errorf("community: %w", err)
	}
	return g, nil
}

// pledgeCounts returns the number of open pledges per need.
func pledgeCounts(ctx context.Context, q pgQuerier) (map[string]int, error) {
	rows, err := q.Query(ctx, `SELECT need_id::text, count(*) FROM coverage_pledges WHERE status = 'open' GROUP BY need_id`)
	if err != nil {
		return nil, fmt.Errorf("community: pledge counts: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("community: pledge counts: %w", err)
		}
		out[id] = n
	}
	return out, rows.Err()
}

// myPledges returns the needs the user has an open pledge for.
func myPledges(ctx context.Context, q pgQuerier, userID string) (map[string]bool, error) {
	rows, err := q.Query(ctx, `SELECT need_id::text FROM coverage_pledges WHERE user_id = $1::uuid AND status = 'open'`, userID)
	if err != nil {
		return nil, fmt.Errorf("community: own pledges: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("community: own pledges: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// loadScore returns the stored score of a user, or a zero score when nothing
// was computed yet.
func (s *Service) loadScore(ctx context.Context, q pgQuerier, userID string) (scoreJSON, *storedScore, error) {
	var st storedScore
	var comps []byte
	var score float32
	var up *float32
	err := q.QueryRow(ctx, `SELECT score, components, perspectives, nodes_counted, nodes_total, countries, asns, rank_overall,
			rank_reliability, rank_coverage, eligible, computed_at, not_eligible_reason, uptime_30d, ipv6_nodes, listed, flags
		FROM contributor_scores WHERE user_id = $1::uuid`, userID).Scan(&score, &comps, &st.Perspectives, &st.NodesCounted,
		&st.NodesTotal, &st.Countries, &st.ASNs, &st.RankOverall, &st.RankReliability, &st.RankCoverage, &st.Eligible,
		&st.ComputedAt, &st.NotEligibleReason, &up, &st.IPv6Nodes, &st.Listed, &st.flagsRaw)
	if err == pgx.ErrNoRows {
		reason := "The score has not been computed yet."
		return scoreJSON{Components: parseComponents(nil), NotEligibleReason: &reason, ComputedAt: s.now()}, nil, nil
	}
	if err != nil {
		return scoreJSON{}, nil, fmt.Errorf("community: load score: %w", err)
	}
	st.Score = round1(float64(score))
	st.Components = parseComponents(comps)
	st.Uptime30d = f64(up)
	out := scoreJSON{Score: st.Score, Eligible: st.Eligible, Components: st.Components, Perspectives: st.Perspectives,
		NodesCounted: st.NodesCounted, NodesTotal: st.NodesTotal, ComputedAt: st.ComputedAt}
	if !st.Eligible && st.NotEligibleReason != "" {
		r := st.NotEligibleReason
		out.NotEligibleReason = &r
	}
	return out, &st, nil
}

type storedScore struct {
	Score             float64
	Components        []ScoreComponent
	Perspectives      int
	NodesCounted      int
	NodesTotal        int
	Countries         int
	ASNs              int
	RankOverall       *int32
	RankReliability   *int32
	RankCoverage      *int32
	Eligible          bool
	ComputedAt        time.Time
	NotEligibleReason string
	Uptime30d         *float64
	IPv6Nodes         int
	Listed            bool
	flagsRaw          []byte
}

// contextFilter says which facts of an award may be shown.
type contextFilter struct {
	all           bool // owner and administrators see everything
	showCountries bool
	showNetworks  bool
	showSince     bool
}

var ownerView = contextFilter{all: true}

// Keys of an award context that never name a place or a network.
var neutralContextKeys = map[string]bool{
	"member_number": true, "firsts": true, "days": true, "closed": true, "need": true, "networks": true,
	"countries": true, "uptime_percent": true, "network_type": true, "key": true, "grade": true,
	"reason_code": true, "scope_type": true, "nodes": true,
}

// filterContext removes what the viewer may not see. anon marks facts that
// belong to a node its owner hides from public views.
func filterContext(ctx map[string]any, f contextFilter, anon bool) map[string]any {
	out := map[string]any{}
	for k, v := range ctx {
		if strings.HasPrefix(k, "_") {
			continue
		}
		switch v.(type) {
		case string, float64, int, int64, json.Number:
		default:
			continue // the contract allows strings and numbers only
		}
		switch {
		case f.all, neutralContextKeys[k]:
			out[k] = v
		case k == "country":
			if f.showCountries && !anon {
				out[k] = v
			}
		case k == "asn" || k == "as_name":
			if f.showNetworks && !anon {
				out[k] = v
			}
		case k == "since":
			if f.showSince {
				out[k] = v
			}
		}
	}
	return out
}

type awardRow struct {
	awardJSON
	UserID     string
	Origin     string
	Note       string
	RevokedAt  *time.Time
	Reason     string
	nodeHidden bool
}

// loadAwards returns the award rows of the given users, newest first.
func loadAwards(ctx context.Context, q pgQuerier, userIDs []string, includeRevoked bool) ([]awardRow, error) {
	sql := `SELECT a.user_id::text, a.achievement_key, a.grade, a.awarded_at, a.context, a.origin, a.note, a.revoked_at,
			a.revoked_reason, COALESCE(n.public_visibility = 'hidden', false)
		FROM contributor_achievements a LEFT JOIN nodes n ON n.id = a.node_id
		WHERE a.user_id = ANY($1::uuid[])`
	if !includeRevoked {
		sql += ` AND a.revoked_at IS NULL`
	}
	sql += ` ORDER BY a.awarded_at DESC, a.achievement_key, a.grade DESC`
	rows, err := q.Query(ctx, sql, userIDs)
	if err != nil {
		return nil, fmt.Errorf("community: load awards: %w", err)
	}
	defer rows.Close()
	var out []awardRow
	for rows.Next() {
		var a awardRow
		var raw []byte
		var grade int16
		if err := rows.Scan(&a.UserID, &a.Key, &grade, &a.AwardedAt, &raw, &a.Origin, &a.Note, &a.RevokedAt, &a.Reason, &a.nodeHidden); err != nil {
			return nil, fmt.Errorf("community: load awards: %w", err)
		}
		a.Grade = int(grade)
		_ = json.Unmarshal(raw, &a.Context)
		out = append(out, a)
	}
	return out, rows.Err()
}

// Limited distinctions come first wherever only a few can be shown.
var awardOrder = map[string]int{"founding_contributor": 0, "early_adopter": 1}

// highestAwards keeps the highest grade per distinction that is not revoked
// and filters the contexts. The result is ordered: limited distinctions,
// then higher grades, then newer awards.
func highestAwards(rows []awardRow, f contextFilter) []awardJSON {
	best := map[string]awardRow{}
	for _, a := range rows {
		if a.RevokedAt != nil {
			continue
		}
		if b, ok := best[a.Key]; !ok || a.Grade > b.Grade {
			best[a.Key] = a
		}
	}
	out := make([]awardJSON, 0, len(best))
	for _, a := range best {
		out = append(out, awardJSON{Key: a.Key, Grade: a.Grade, AwardedAt: a.AwardedAt, Context: filterContext(a.Context, f, a.nodeHidden)})
	}
	sort.Slice(out, func(i, j int) bool {
		oi, oki := awardOrder[out[i].Key]
		oj, okj := awardOrder[out[j].Key]
		switch {
		case oki != okj:
			return oki
		case oki && oi != oj:
			return oi < oj
		case out[i].Grade != out[j].Grade:
			return out[i].Grade > out[j].Grade
		case !out[i].AwardedAt.Equal(out[j].AwardedAt):
			return out[i].AwardedAt.After(out[j].AwardedAt)
		}
		return out[i].Key < out[j].Key
	})
	return out
}

type point struct {
	T time.Time `json:"t"`
	V *float64  `json:"v"`
}

type series struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	Unit   string  `json:"unit"`
	Points []point `json:"points"`
}

// daySeries builds a series with one point per UTC day. Days without a value
// carry null.
func daySeries(key, label, unit string, from, to time.Time, values map[string]float64) series {
	s := series{Key: key, Label: label, Unit: unit}
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		p := point{T: d}
		if v, ok := values[d.Format(dayFormat)]; ok {
			v := v
			p.V = &v
		}
		s.Points = append(s.Points, p)
	}
	return s
}

// compareVersions orders dotted versions ("1.4.2", "v1.10.0-beta"). It
// returns a positive number when a is newer than b.
func compareVersions(a, b string) int {
	parse := func(v string) []int {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if i := strings.IndexAny(v, "-+"); i >= 0 {
			v = v[:i]
		}
		var out []int
		for _, p := range strings.Split(v, ".") {
			n, err := strconv.Atoi(p)
			if err != nil {
				n = 0
			}
			out = append(out, n)
		}
		return out
	}
	pa, pb := parse(a), parse(b)
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x - y
		}
	}
	return 0
}
