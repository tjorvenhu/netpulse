package manage

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagCommunity = "Community"

// PendingNode is a node that waits for approval.
type PendingNode struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	DisplayName     string        `json:"display_name"`
	Ownership       string        `json:"ownership"`
	Country         *string       `json:"country"`
	City            string        `json:"city"`
	ASN             *int64        `json:"asn"`
	ASName          string        `json:"as_name"`
	NetworkType     string        `json:"network_type"`
	AgentVersion    string        `json:"agent_version"`
	RegisteredAt    contract.Time `json:"registered_at"`
	EnrollmentLabel *string       `json:"enrollment_token_label"`
	OwnerEmail      *string       `json:"owner_email"`
	// ClaimState: claimed (an account took the node), open (a claim code is
	// valid), expired (the last code ran out), none (no code was issued).
	ClaimState string `json:"claim_state"`
}

// PendingAccount is an account that registered and has not confirmed its
// email address.
type PendingAccount struct {
	ID          string        `json:"id"`
	Email       string        `json:"email"`
	DisplayName string        `json:"display_name"`
	CreatedAt   contract.Time `json:"created_at"`
}

// Registrations is the registration queue. The page cursor walks Nodes;
// Accounts lists the newest 100 of the last 30 days.
type Registrations struct {
	Nodes    []PendingNode    `json:"nodes"`
	Accounts []PendingAccount `json:"accounts"`
}

// Report is an opt-out or abuse report.
type Report struct {
	ID          string        `json:"id"`
	Kind        string        `json:"kind"`
	Status      string        `json:"status"`
	Contact     string        `json:"contact"`
	Subject     string        `json:"subject"`
	Message     string        `json:"message"`
	Resolution  string        `json:"resolution"`
	HandledBy   *string       `json:"handled_by"`
	HandlerName *string       `json:"handler_name"`
	CreatedAt   contract.Time `json:"created_at"`
	UpdatedAt   contract.Time `json:"updated_at"`
}

// ReportPatch is the body of PATCH /reports/{id}.
type ReportPatch struct {
	Status     *string `json:"status"`
	Resolution *string `json:"resolution"`
}

// Trust is the trust overview.
type Trust struct {
	Levels []TrustLevelCount `json:"levels"`
	// Histogram of nodes.trust_score (0..100) in ten buckets, for nodes that
	// are not revoked or retired.
	ScoreHistogram []ScoreBucket `json:"score_histogram"`
	// NewestScoreAt is the time of the newest node_trust_scores row, null
	// when the trust engine has not written any.
	NewestScoreAt *contract.Time `json:"newest_score_at"`
	// Sybil indicators. They are reasons to look, not verdicts.
	SharedPrefixes     []PrefixCluster `json:"shared_prefixes"`
	ASNConcentration   []Concentration `json:"asn_concentration"`
	OwnerConcentration []Concentration `json:"owner_concentration"`
	Thresholds         TrustThresholds `json:"thresholds"`
	// SybilGroups are the groups the trust engine flagged in its last run,
	// hard flags first, at most 100.
	SybilGroups []SybilGroup `json:"sybil_groups"`
}

type TrustLevelCount struct {
	Level string `json:"level"`
	Nodes int    `json:"nodes"`
}

type ScoreBucket struct {
	From  int `json:"from"`
	To    int `json:"to"`
	Nodes int `json:"nodes"`
}

// PrefixCluster is a group of community nodes whose IPv4 addresses lie in
// the same /24.
type PrefixCluster struct {
	Prefix string   `json:"prefix"`
	Nodes  int      `json:"nodes"`
	Owners int      `json:"owners"`
	Names  []string `json:"names"` // at most 20
}

// Concentration is an ASN or owner that holds a large share of the
// community nodes.
type Concentration struct {
	Key   string  `json:"key"` // AS number, or owner account ID
	Label string  `json:"label"`
	Nodes int     `json:"nodes"`
	Share float64 `json:"share"`
}

// TrustThresholds are the limits the indicators use.
type TrustThresholds struct {
	SharedPrefixMinNodes  int     `json:"shared_prefix_min_nodes"`
	ConcentrationMinNodes int     `json:"concentration_min_nodes"`
	ConcentrationMinShare float64 `json:"concentration_min_share"`
}

var trustThresholds = TrustThresholds{SharedPrefixMinNodes: 2, ConcentrationMinNodes: 5, ConcentrationMinShare: 0.10}

func (a *API) mountCommunity(rt *httpx.Router) {
	route(rt, "GET", "/registrations", auth.PermCommunityRead, a.registrations, httpx.Doc{Summary: "Registration queue: nodes waiting for approval and unverified accounts",
		Tag: tagCommunity, Query: []string{"sort", "limit", "cursor"}, Sort: registrationSorts.Values(), SortDefault: registrationSorts.Default,
		Response: Registrations{}})
	route(rt, "GET", "/reports", auth.PermCommunityRead, a.listReports, httpx.Doc{Summary: "Opt-out and abuse reports", Tag: tagCommunity,
		Query: []string{"status", "kind", "q", "sort", "limit", "cursor"}, Sort: reportSorts.Values(), SortDefault: reportSorts.Default,
		Response: []Report{}})
	route(rt, "PATCH", "/reports/{id}", auth.PermReportsWrite, a.patchReport, httpx.Doc{Summary: "Set status and resolution of a report",
		Tag: tagCommunity, Body: ReportPatch{}, Response: Report{}})
	route(rt, "GET", "/trust", auth.PermCommunityRead, a.trust, httpx.Doc{Summary: "Trust overview: levels, score distribution and Sybil indicators",
		Tag: tagCommunity, Response: Trust{}})
}

// registrationSorts orders the nodes of the registration queue. The accounts
// keep their order, newest first.
var registrationSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"registered_at": {Expr: "n.registered_at", Kind: httpx.KeyTime},
		"name":          {Expr: "n.name", Kind: httpx.KeyText},
		"country":       {Expr: "n.country::text", Kind: httpx.KeyText, Nullable: true},
		"asn":           {Expr: "n.asn", Kind: httpx.KeyInt, Nullable: true},
		"network_type":  {Expr: "n.network_type", Kind: httpx.KeyText},
		"ownership":     {Expr: "n.ownership", Kind: httpx.KeyText},
		"agent_version": {Expr: "n.agent_version", Kind: httpx.KeyText},
	},
	Default: "-registered_at",
	ID:      "n.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) registrations(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	k := q.Keyset(registrationSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	c.add("n.status = 'pending'")
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	now := c.arg(a.d.Clock())
	rows, err := pool.Query(r.Context(), `SELECT n.id, n.name, n.display_name, n.ownership, n.country::text, n.city, n.asn, n.as_name,
		n.network_type, n.agent_version, n.registered_at, t.label, u.email::text,
		COALESCE((SELECT CASE WHEN c.claimed_at IS NOT NULL THEN 'claimed' WHEN c.expires_at > `+now+` THEN 'open' ELSE 'expired' END
			FROM node_claims c WHERE c.node_id = n.id ORDER BY c.claimed_at DESC NULLS LAST, c.created_at DESC LIMIT 1), 'none'), `+k.Expr()+`
		FROM nodes n LEFT JOIN enrollment_tokens t ON t.id = n.enrollment_token_id LEFT JOIN users u ON u.id = n.owner_user_id`+
		c.where()+` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := Registrations{Nodes: []PendingNode{}, Accounts: []PendingAccount{}}
	var keys []any
	for rows.Next() {
		var n PendingNode
		var id uuid.UUID
		key := k.NewKey()
		if err := rows.Scan(&id, &n.Name, &n.DisplayName, &n.Ownership, &n.Country, &n.City, &n.ASN, &n.ASName, &n.NetworkType,
			&n.AgentVersion, &n.RegisteredAt, &n.EnrollmentLabel, &n.OwnerEmail, &n.ClaimState, key); err != nil {
			return err
		}
		n.ID = id.String()
		out.Nodes, keys = append(out.Nodes, n), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out.Nodes) > limit {
		out.Nodes = out.Nodes[:limit]
		next = k.Cursor(keys[limit-1], out.Nodes[limit-1].ID)
	}
	if cursor == "" {
		acc, err := pool.Query(r.Context(), `SELECT id, email::text, display_name, created_at FROM users
			WHERE status = 'pending_verification' AND deleted_at IS NULL AND created_at > $1 ORDER BY created_at DESC, id DESC LIMIT 100`,
			a.d.Clock().Add(-30*24*time.Hour))
		if err != nil {
			return err
		}
		defer acc.Close()
		for acc.Next() {
			var p PendingAccount
			var id uuid.UUID
			if err := acc.Scan(&id, &p.Email, &p.DisplayName, &p.CreatedAt); err != nil {
				return err
			}
			p.ID = id.String()
			out.Accounts = append(out.Accounts, p)
		}
		if err := acc.Err(); err != nil {
			return err
		}
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

var (
	reportStatuses = []string{"open", "in_progress", "resolved", "rejected"}
	reportKinds    = []string{"opt_out", "abuse", "data_removal", "other"}
)

const reportCols = `a.id, a.kind, a.status, a.contact, a.subject, a.message, a.resolution, a.handled_by,
	COALESCE(NULLIF(h.display_name, ''), h.email::text), a.created_at, a.updated_at`

var reportSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"created_at": {Expr: "a.created_at", Kind: httpx.KeyTime},
		"updated_at": {Expr: "a.updated_at", Kind: httpx.KeyTime},
		"status":     {Expr: "a.status", Kind: httpx.KeyText},
		"kind":       {Expr: "a.kind", Kind: httpx.KeyText},
		"subject":    {Expr: "a.subject", Kind: httpx.KeyText},
		"contact":    {Expr: "a.contact", Kind: httpx.KeyText},
	},
	Default: "-created_at",
	ID:      "a.id",
	IDKind:  httpx.KeyUUID,
}

func scanReport(row pgx.Row, extra ...any) (Report, error) {
	var rp Report
	var id uuid.UUID
	var handler *uuid.UUID
	err := row.Scan(append([]any{&id, &rp.Kind, &rp.Status, &rp.Contact, &rp.Subject, &rp.Message, &rp.Resolution, &handler, &rp.HandlerName,
		&rp.CreatedAt, &rp.UpdatedAt}, extra...)...)
	rp.ID, rp.HandledBy = id.String(), uuidString(handler)
	return rp, err
}

func (a *API) listReports(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	statuses := q.Enums("status", reportStatuses...)
	kinds := q.Enums("kind", reportKinds...)
	term := q.String("q")
	k := q.Keyset(reportSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if len(statuses) > 0 {
		c.add("a.status = ANY(?)", statuses)
	}
	if len(kinds) > 0 {
		c.add("a.kind = ANY(?)", kinds)
	}
	if term != "" {
		p := like(term)
		c.add(`(a.subject ILIKE ? ESCAPE '\' OR a.contact ILIKE ? ESCAPE '\' OR a.message ILIKE ? ESCAPE '\')`, p, p, p)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT `+reportCols+`, `+k.Expr()+` FROM abuse_reports a LEFT JOIN users h ON h.id = a.handled_by`+
		c.where()+` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Report{}
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		rp, err := scanReport(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, rp), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) patchReport(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Report")
	if err != nil {
		return err
	}
	var in ReportPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Status == nil && in.Resolution == nil {
		return httpx.Validation("Nothing to change.")
	}
	if in.Status != nil && !slices.Contains(reportStatuses, *in.Status) {
		return httpx.Validation("The status is not valid.", httpx.Field("status", "must be one of: open, in_progress, resolved, rejected"))
	}
	if in.Resolution != nil && len([]rune(*in.Resolution)) > 5000 {
		return httpx.Validation("The resolution is too long.", httpx.Field("resolution", "must have at most 5000 characters"))
	}
	actor := auth.MustIdentity(r)
	var out Report
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		var status, resolution string
		err := tx.QueryRow(ctx, `SELECT status, resolution FROM abuse_reports WHERE id = $1 FOR UPDATE`, id).Scan(&status, &resolution)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Report")
		}
		if err != nil {
			return err
		}
		before := map[string]any{"status": status, "resolution": resolution}
		if in.Status != nil {
			status = *in.Status
		}
		if in.Resolution != nil {
			resolution = *in.Resolution
		}
		if (status == "resolved" || status == "rejected") && resolution == "" {
			return httpx.Validation("A closed report needs a resolution.", httpx.Field("resolution", "say what was done or why not"))
		}
		if _, err := tx.Exec(ctx, `UPDATE abuse_reports SET status = $2, resolution = $3, handled_by = $4, updated_at = $5 WHERE id = $1`,
			id, status, resolution, actor.UserID, a.d.Clock()); err != nil {
			return err
		}
		if out, err = scanReport(tx.QueryRow(ctx, `SELECT `+reportCols+` FROM abuse_reports a LEFT JOIN users h ON h.id = a.handled_by WHERE a.id = $1`, id)); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "report.update", "abuse_report", id.String(),
			auth.Diff(before, map[string]any{"status": status, "resolution": resolution}))
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) trust(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	ctx := r.Context()
	out := Trust{Levels: []TrustLevelCount{}, ScoreHistogram: []ScoreBucket{}, SharedPrefixes: []PrefixCluster{},
		ASNConcentration: []Concentration{}, OwnerConcentration: []Concentration{}, Thresholds: trustThresholds, SybilGroups: []SybilGroup{}}
	const inService = `status NOT IN ('revoked', 'retired')`

	rows, err := pool.Query(ctx, `SELECT trust_level, count(*) FROM nodes WHERE `+inService+` GROUP BY trust_level`)
	if err != nil {
		return err
	}
	byLevel := map[string]int{}
	for rows.Next() {
		var l string
		var n int
		if err := rows.Scan(&l, &n); err != nil {
			rows.Close()
			return err
		}
		byLevel[l] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, l := range []string{"pending", "trusted", "reduced", "quarantined", "revoked"} {
		out.Levels = append(out.Levels, TrustLevelCount{Level: l, Nodes: byLevel[l]})
	}

	hist := make([]int, 10)
	rows, err = pool.Query(ctx, `SELECT LEAST(GREATEST(floor(trust_score / 10)::int, 0), 9), count(*) FROM nodes WHERE `+inService+` GROUP BY 1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var b, n int
		if err := rows.Scan(&b, &n); err != nil {
			rows.Close()
			return err
		}
		hist[b] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i, n := range hist {
		out.ScoreHistogram = append(out.ScoreHistogram, ScoreBucket{From: i * 10, To: i*10 + 10, Nodes: n})
	}
	if err := pool.QueryRow(ctx, `SELECT max(computed_at) FROM node_trust_scores`).Scan(&out.NewestScoreAt); err != nil {
		return err
	}

	const community = `ownership = 'community' AND ` + inService
	rows, err = pool.Query(ctx, `SELECT network(set_masklen(ipv4, 24))::text, count(*), count(DISTINCT owner_user_id),
		(array_agg(name ORDER BY name))[1:20]
		FROM nodes WHERE `+community+` AND ipv4 IS NOT NULL AND family(ipv4) = 4
		GROUP BY 1 HAVING count(*) >= $1 ORDER BY count(*) DESC, 1 LIMIT 50`, trustThresholds.SharedPrefixMinNodes)
	if err != nil {
		return err
	}
	for rows.Next() {
		var c PrefixCluster
		if err := rows.Scan(&c.Prefix, &c.Nodes, &c.Owners, &c.Names); err != nil {
			rows.Close()
			return err
		}
		out.SharedPrefixes = append(out.SharedPrefixes, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	conc := func(sql string) ([]Concentration, error) {
		rows, err := pool.Query(ctx, sql, trustThresholds.ConcentrationMinNodes, trustThresholds.ConcentrationMinShare)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		list := []Concentration{}
		for rows.Next() {
			var c Concentration
			if err := rows.Scan(&c.Key, &c.Label, &c.Nodes, &c.Share); err != nil {
				return nil, err
			}
			list = append(list, c)
		}
		return list, rows.Err()
	}
	if out.ASNConcentration, err = conc(`WITH c AS (SELECT * FROM nodes WHERE ` + community + `), t AS (SELECT count(*)::float8 AS n FROM c)
		SELECT c.asn::text, max(c.as_name), count(*), count(*) / t.n FROM c, t WHERE c.asn IS NOT NULL
		GROUP BY c.asn, t.n HAVING count(*) >= $1 AND count(*) / t.n >= $2 ORDER BY count(*) DESC, 1 LIMIT 50`); err != nil {
		return err
	}
	if out.OwnerConcentration, err = conc(`WITH c AS (SELECT * FROM nodes WHERE ` + community + `), t AS (SELECT count(*)::float8 AS n FROM c)
		SELECT c.owner_user_id::text, COALESCE(max(u.email::text), ''), count(*), count(*) / t.n
		FROM c JOIN users u ON u.id = c.owner_user_id, t
		GROUP BY c.owner_user_id, t.n HAVING count(*) >= $1 AND count(*) / t.n >= $2 ORDER BY count(*) DESC, 1 LIMIT 50`); err != nil {
		return err
	}
	if out.SybilGroups, err = sybilGroups(ctx, pool); err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}
