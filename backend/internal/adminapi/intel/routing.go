package intel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

const tagRouting = "Routing"

// suspectedKinds are interpretations of what the collectors saw. The other
// kinds are plain observations.
var suspectedKinds = map[string]bool{"origin_change": true, "leak_suspected": true, "path_change": true}

const maxExpectedOrigins = 50

// AdminRoutingEvent is a notable routing event with what the public form
// leaves out.
type AdminRoutingEvent struct {
	contract.RoutingEventSummary
	IPVersion  int      `json:"ip_version"`
	ASPath     []int64  `json:"as_path"`
	Collectors []string `json:"collectors"`
	// Details is the details column when it holds a JSON object, else
	// {"text": "..."}.
	Details contract.Object `json:"details"`
}

// WatchlistEntry is a prefix the routing observatory watches.
type WatchlistEntry struct {
	ID              string  `json:"id"`
	Prefix          string  `json:"prefix"`
	ExpectedOrigins []int64 `json:"expected_origins"`
	Label           string  `json:"label"`
	// Origin is auto (derived from targets and node networks) or manual.
	Origin     string        `json:"origin"`
	EntityType string        `json:"entity_type"`
	EntityID   string        `json:"entity_id"`
	CreatedAt  contract.Time `json:"created_at"`
	UpdatedAt  contract.Time `json:"updated_at"`
}

// WatchlistCreate is the body of POST /routing/watchlist.
type WatchlistCreate struct {
	Prefix          string  `json:"prefix"`
	ExpectedOrigins []int64 `json:"expected_origins"`
	Label           string  `json:"label"`
}

// WatchlistPatch is the body of PATCH /routing/watchlist/{id}.
type WatchlistPatch struct {
	Prefix          *string  `json:"prefix"`
	ExpectedOrigins *[]int64 `json:"expected_origins"`
	Label           *string  `json:"label"`
}

func (a *API) mountRouting(rt *httpx.Router) {
	route(rt, "GET", "/routing/events", auth.PermRoutingRead, a.listRoutingEvents, httpx.Doc{Summary: "Notable routing events", Tag: tagRouting,
		Query:    []string{"kind", "severity", "rpki", "asn", "prefix", "range", "from", "to", "limit", "cursor"},
		Response: []AdminRoutingEvent{}})
	route(rt, "GET", "/routing/watchlist", auth.PermRoutingRead, a.listWatchlist, httpx.Doc{Summary: "List watched prefixes", Tag: tagRouting,
		Query: []string{"q", "origin", "prefix", "asn", "sort", "limit", "cursor"}, Sort: watchSorts.Values(), SortDefault: watchSorts.Default, Response: []WatchlistEntry{}})
	route(rt, "POST", "/routing/watchlist", auth.PermRoutingWrite, a.createWatch, httpx.Doc{Summary: "Watch a prefix", Tag: tagRouting,
		Body: WatchlistCreate{}, Response: WatchlistEntry{}, Status: 201})
	route(rt, "GET", "/routing/watchlist/{id}", auth.PermRoutingRead, a.getWatch, httpx.Doc{Summary: "Watched prefix", Tag: tagRouting,
		Response: WatchlistEntry{}})
	route(rt, "PATCH", "/routing/watchlist/{id}", auth.PermRoutingWrite, a.patchWatch, httpx.Doc{Summary: "Change a watched prefix", Tag: tagRouting,
		Body: WatchlistPatch{}, Response: WatchlistEntry{}})
	route(rt, "DELETE", "/routing/watchlist/{id}", auth.PermRoutingWrite, a.deleteWatch, httpx.Doc{Summary: "Stop watching a prefix", Tag: tagRouting,
		Status: 204})
}

// Address space that never appears in the global routing table and that
// netip does not classify itself.
var unroutable = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("240.0.0.0/4"),
}

// parsePrefix checks a prefix of the global routing table: canonical form
// (no host bits), a length between /8 and /32 (IPv4) or /16 and /128 (IPv6),
// and globally routable address space. The second result explains a refusal.
func parsePrefix(s string) (netip.Prefix, string) {
	p, err := netip.ParsePrefix(strings.TrimSpace(s))
	if err != nil {
		return netip.Prefix{}, "must be a prefix in CIDR notation, for example 192.0.2.0/24"
	}
	addr := p.Addr()
	if addr.Is4In6() || addr.Zone() != "" {
		return netip.Prefix{}, "must be a plain IPv4 or IPv6 prefix"
	}
	if p != p.Masked() {
		return netip.Prefix{}, "has host bits set. The network is " + p.Masked().String()
	}
	min := 16
	if addr.Is4() {
		min = 8
	}
	if p.Bits() < min {
		return netip.Prefix{}, "must be /" + strconv.Itoa(min) + " or longer"
	}
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() {
		return netip.Prefix{}, "must be globally routable address space"
	}
	for _, u := range unroutable {
		if u.Overlaps(p) {
			return netip.Prefix{}, "must be globally routable address space"
		}
	}
	return p, ""
}

// publicASN reports whether n can originate a prefix in the global routing
// table: not reserved, not AS_TRANS, not from the documentation or private
// ranges (RFC 5398, RFC 6996, RFC 7300).
func publicASN(n int64) bool {
	switch {
	case n < 1 || n > 4294967294:
		return false
	case n == 23456:
		return false
	case n >= 64496 && n <= 65551:
		return false
	case n >= 4200000000:
		return false
	}
	return true
}

func cleanOrigins(in []int64) ([]int64, string) {
	seen := map[int64]bool{}
	out := []int64{}
	for _, n := range in {
		if !publicASN(n) {
			return nil, "must contain public AS numbers (" + strconv.FormatInt(n, 10) + " is reserved, private or out of range)"
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) > maxExpectedOrigins {
		return nil, "accepts at most " + strconv.Itoa(maxExpectedOrigins) + " AS numbers"
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, ""
}

func routingDetails(s string) contract.Object {
	b := bytes.TrimSpace([]byte(s))
	if len(b) == 0 {
		return nil
	}
	if b[0] == '{' && json.Valid(b) {
		return contract.Object(b)
	}
	return contract.ObjectOf(map[string]string{"text": s})
}

// summaryTextOf reads the summary as a key with params from the details of
// a routing_notable row, nil for rows written before keys existed.
func summaryTextOf(details string) *contract.LocalizedText {
	var d struct {
		SummaryText json.RawMessage `json:"summary_text"`
	}
	if json.Unmarshal([]byte(details), &d) != nil {
		return nil
	}
	return loctext.Parse(d.SummaryText)
}

func (a *API) listRoutingEvents(w http.ResponseWriter, r *http.Request) error {
	if !a.ch.Ready() {
		return chq.ErrNotConnected
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	kinds := q.Strings("kind")
	sev := q.Enums("severity", severities...)
	rpki := q.Enums("rpki", "valid", "invalid", "not_found", "unknown")
	asns := q.Int64s("asn", 1, 4294967295)
	tr := q.Range(a.d.Clock(), "7d")
	prefix := ""
	if raw := q.String("prefix"); raw != "" {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			q.Fail("prefix", "must be a prefix in CIDR notation, for example 192.0.2.0/24")
		} else {
			prefix = p.Masked().String()
		}
	}
	if err := q.Err(); err != nil {
		return err
	}
	where := []string{"at >= fromUnixTimestamp64Milli(toInt64(@t_from))", "at < fromUnixTimestamp64Milli(toInt64(@t_to))"}
	args := []any{chq.Named("t_from", tr.From.UnixMilli()), chq.Named("t_to", tr.To.UnixMilli())}
	if len(kinds) > 0 {
		where = append(where, "kind IN @kinds")
		args = append(args, chq.Named("kinds", kinds))
	}
	if len(sev) > 0 {
		where = append(where, "severity IN @sevs")
		args = append(args, chq.Named("sevs", sev))
	}
	if len(rpki) > 0 {
		where = append(where, "rpki IN @rpki")
		args = append(args, chq.Named("rpki", rpki))
	}
	if len(asns) > 0 {
		list := make([]uint32, len(asns))
		for i, n := range asns {
			list[i] = uint32(n)
		}
		where = append(where, "(origin_asn IN @asns OR previous_origin_asn IN @asns)")
		args = append(args, chq.Named("asns", list))
	}
	if prefix != "" {
		where = append(where, "prefix = @prefix")
		args = append(args, chq.Named("prefix", prefix))
	}
	if cursor != "" {
		var at int64
		var cp, ck string
		if err := httpx.DecodeCursor(cursor, &at, &cp, &ck); err != nil {
			return err
		}
		where = append(where, "(at, prefix, kind) < (fromUnixTimestamp64Milli(toInt64(@c_at)), @c_prefix, @c_kind)")
		args = append(args, chq.Named("c_at", at), chq.Named("c_prefix", cp), chq.Named("c_kind", ck))
	}
	ctx := r.Context()
	rows, err := a.ch.Query(ctx, `SELECT at, toString(kind), prefix, ip_version, origin_asn, previous_origin_asn, as_path, collectors, peers_seen,
		toString(rpki), toString(severity), summary, details
		FROM routing_notable WHERE `+strings.Join(where, " AND ")+` ORDER BY at DESC, prefix DESC, kind DESC`+fmt.Sprintf(" LIMIT %d", limit+1), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	type row struct {
		AdminRoutingEvent
		atMilli int64
		prefix  string
	}
	var found []row
	var origins []int64
	for rows.Next() {
		var (
			e            row
			at           time.Time
			ipv          uint8
			origin, prev uint32
			path         []uint32
			peers        uint16
			rpki, detail string
		)
		if err := rows.Scan(&at, &e.Kind, &e.prefix, &ipv, &origin, &prev, &path, &e.Collectors, &peers, &rpki, &e.Severity, &e.Summary, &detail); err != nil {
			return chq.Err(err)
		}
		e.At, e.atMilli, e.Prefix, e.IPVersion, e.PeersSeen = contract.T(at), at.UnixMilli(), contract.SNE(e.prefix), int(ipv), int(peers)
		e.Suspected, e.Details = suspectedKinds[e.Kind], routingDetails(detail)
		e.SummaryText = summaryTextOf(detail)
		switch rpki {
		case "valid", "invalid", "not_found":
			e.RPKI = rpki
		default:
			e.RPKI = "unknown"
		}
		e.ASPath = make([]int64, len(path))
		for i, n := range path {
			e.ASPath[i] = int64(n)
		}
		if origin != 0 {
			e.OriginASN = contract.I(int64(origin))
			origins = append(origins, int64(origin))
		}
		if prev != 0 {
			e.PreviousOriginASN = contract.I(int64(prev))
		}
		found = append(found, e)
	}
	if err := rows.Err(); err != nil {
		return chq.Err(err)
	}
	next := ""
	if len(found) > limit {
		found = found[:limit]
		last := found[limit-1]
		next = httpx.EncodeCursor(last.atMilli, last.prefix, last.Kind)
	}
	type network struct{ name, country *string }
	networks := map[int64]network{}
	if a.d.Pool != nil && len(origins) > 0 {
		rs, err := a.d.Pool.Query(ctx, `SELECT asn, nullif(name, ''), country::text FROM autonomous_systems WHERE asn = ANY($1::bigint[])`, origins)
		if err != nil {
			return err
		}
		for rs.Next() {
			var asn int64
			var n network
			if err := rs.Scan(&asn, &n.name, &n.country); err != nil {
				rs.Close()
				return err
			}
			networks[asn] = n
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return err
		}
	}
	out := make([]AdminRoutingEvent, len(found))
	for i, e := range found {
		if e.OriginASN != nil {
			if n, ok := networks[*e.OriginASN]; ok {
				e.OriginName, e.Country = n.name, n.country
			}
		}
		out[i] = e.AdminRoutingEvent
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

const watchColumns = `id::text, prefix::text, expected_origins, label, origin, entity_type, entity_id, created_at, updated_at`

func scanWatch(row pgx.Row, extra ...any) (WatchlistEntry, error) {
	var x WatchlistEntry
	err := row.Scan(append([]any{&x.ID, &x.Prefix, &x.ExpectedOrigins, &x.Label, &x.Origin, &x.EntityType, &x.EntityID, &x.CreatedAt, &x.UpdatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, httpx.NotFound("Watchlist entry")
	}
	return x, err
}

func (x WatchlistEntry) audit() map[string]any {
	return map[string]any{"prefix": x.Prefix, "expected_origins": filled(x.ExpectedOrigins), "label": x.Label}
}

// watchSorts are the orders of GET /routing/watchlist. The prefix sorts in
// address order (cidr); its cursor value is the text form of the prefix.
var watchSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"prefix":     {Expr: "w.prefix", Kind: httpx.KeyText},
		"label":      {Expr: "w.label", Kind: httpx.KeyText},
		"origin":     {Expr: "w.origin", Kind: httpx.KeyText},
		"created_at": {Expr: "w.created_at", Kind: httpx.KeyTime},
		"updated_at": {Expr: "w.updated_at", Kind: httpx.KeyTime},
	},
	Default: "prefix",
	ID:      "w.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) listWatchlist(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	term := q.String("q")
	origins := q.Enums("origin", "auto", "manual")
	asns := q.Int64s("asn", 1, 4294967295)
	prefix := ""
	if raw := q.String("prefix"); raw != "" {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			q.Fail("prefix", "must be a prefix in CIDR notation, for example 192.0.2.0/24")
		} else {
			prefix = p.Masked().String()
		}
	}
	k := q.Keyset(watchSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if term != "" {
		p := like(term)
		c.add(`(label ILIKE ? ESCAPE '\' OR prefix::text ILIKE ? ESCAPE '\')`, p, p)
	}
	if len(origins) > 0 {
		c.add("origin = ANY(?)", origins)
	}
	if len(asns) > 0 {
		c.add("expected_origins && ?::bigint[]", asns)
	}
	// A prefix matches the entries that contain it or lie within it.
	if prefix != "" {
		c.add("(prefix >>= ?::cidr OR prefix << ?::cidr)", prefix, prefix)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	// The select list has prefix::text under the same name, so the sort
	// expressions name the columns of the table (w.): the prefix orders and
	// compares in cidr order. Its key is read as text, which is how the
	// cursor carries it.
	key := k.Expr()
	if k.Field == "prefix" {
		key = "w.prefix::text"
	}
	rows, err := pool.Query(r.Context(), `SELECT `+watchColumns+`, `+key+` FROM routing_watchlist w`+c.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return badCursor(err, cursor)
	}
	defer rows.Close()
	out := []WatchlistEntry{}
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		x, err := scanWatch(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, x), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return badCursor(err, cursor)
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getWatch(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Watchlist entry")
	if err != nil {
		return err
	}
	x, err := scanWatch(pool.QueryRow(r.Context(), `SELECT `+watchColumns+` FROM routing_watchlist WHERE id = $1`, id))
	if err != nil {
		return err
	}
	return httpx.OK(w, x, a.d.Meta())
}

const prefixTaken = "This prefix is already on the watchlist."

func (a *API) createWatch(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in WatchlistCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var fields []contract.ProblemField
	prefix, msg := parsePrefix(in.Prefix)
	if msg != "" {
		fieldErr(&fields, "prefix", msg)
	}
	origins, msg := cleanOrigins(in.ExpectedOrigins)
	if msg != "" {
		fieldErr(&fields, "expected_origins", msg)
	}
	label, err := cleanText("label", in.Label, 0, 200)
	if err != nil {
		fieldErr(&fields, "label", "must have at most 200 characters on one line")
	}
	if len(fields) > 0 {
		return httpx.Validation("The watchlist entry is not valid.", fields...)
	}
	var out WatchlistEntry
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		now := a.d.Clock()
		out, err = scanWatch(tx.QueryRow(ctx, `INSERT INTO routing_watchlist (id, prefix, expected_origins, label, origin, created_at, updated_at)
			VALUES ($1, $2::cidr, $3, $4, 'manual', $5, $5) ON CONFLICT (prefix) DO NOTHING RETURNING `+watchColumns,
			uuid.Must(uuid.NewV7()), prefix.String(), origins, label, now))
		if err != nil {
			var he *httpx.Error
			if errors.As(err, &he) && he.Status == http.StatusNotFound {
				return httpx.Conflict(prefixTaken)
			}
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "routing_watchlist.create", "routing_watchlist", out.ID, out.audit())
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) patchWatch(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Watchlist entry")
	if err != nil {
		return err
	}
	var in WatchlistPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var fields []contract.ProblemField
	var prefix netip.Prefix
	var origins []int64
	var label, msg string
	if in.Prefix != nil {
		if prefix, msg = parsePrefix(*in.Prefix); msg != "" {
			fieldErr(&fields, "prefix", msg)
		}
	}
	if in.ExpectedOrigins != nil {
		if origins, msg = cleanOrigins(*in.ExpectedOrigins); msg != "" {
			fieldErr(&fields, "expected_origins", msg)
		}
	}
	if in.Label != nil {
		if label, err = cleanText("label", *in.Label, 0, 200); err != nil {
			fieldErr(&fields, "label", "must have at most 200 characters on one line")
		}
	}
	if len(fields) > 0 {
		return httpx.Validation("The watchlist entry was not changed.", fields...)
	}
	var out WatchlistEntry
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		old, err := scanWatch(tx.QueryRow(ctx, `SELECT `+watchColumns+` FROM routing_watchlist WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		x := old
		if in.Prefix != nil {
			x.Prefix = prefix.String()
		}
		if in.ExpectedOrigins != nil {
			x.ExpectedOrigins = origins
		}
		if in.Label != nil {
			x.Label = label
		}
		diff := auth.Diff(old.audit(), x.audit())
		if len(diff) == 0 {
			out = old
			return nil
		}
		out, err = scanWatch(tx.QueryRow(ctx, `UPDATE routing_watchlist SET prefix = $2::cidr, expected_origins = $3, label = $4, updated_at = $5
			WHERE id = $1 RETURNING `+watchColumns, id, x.Prefix, filled(x.ExpectedOrigins), x.Label, a.d.Clock()))
		if pgCode(err) == pgUniqueViolation {
			return httpx.Conflict(prefixTaken)
		}
		if err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "routing_watchlist.update", "routing_watchlist", out.ID, diff)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteWatch(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Watchlist entry")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		old, err := scanWatch(tx.QueryRow(ctx, `DELETE FROM routing_watchlist WHERE id = $1 RETURNING `+watchColumns, id))
		if err != nil {
			return err
		}
		details := old.audit()
		details["origin"] = old.Origin
		return auth.AuditRequest(ctx, tx, r, "routing_watchlist.delete", "routing_watchlist", old.ID, details)
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
