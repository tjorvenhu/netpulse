// Package ops serves the measurement (plans, scheduler, jobs, campaigns,
// live results) and target (registry, review, blocklist, discovery)
// areas of the admin API. adminapi mounts it on its router.
//
// State lives in the rows of targets and plans (status, enabled), not in the
// assignments: disabling a target or pausing a plan keeps its assignments and
// gives the assigned nodes a fresh plan version, so the plan they fetch next
// leaves the tasks out. Whoever builds a node's plan therefore includes an
// assignment only while its target is approved and enabled, its plan is
// active and the emergency stop is off. The blocklist is the exception: a new
// entry also deactivates the assignments of the targets it matches.
package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// API holds the handlers of this part of the admin API.
type API struct {
	d  core.Deps
	ch *chq.Client
}

// New returns the handlers. All dependencies may be nil (see core.Deps).
func New(d core.Deps) *API {
	d.Fill()
	return &API{d: d, ch: chq.New(d.CH, chq.AdminLimits)}
}

// Mount registers the routes on rt, the admin router that already applies
// the session of scope admin and CSRF. Every route adds its own
// auth.Require(permission).
func (a *API) Mount(rt *httpx.Router) {
	a.mountTargets(rt)
	a.mountProviders(rt)
	a.mountBlocklist(rt)
	a.mountDiscovery(rt)
	a.mountPlans(rt)
	a.mountScheduler(rt)
	a.mountMeasurements(rt)
	a.mountJobs(rt)
	a.mountCampaigns(rt)
}

// route registers one handler behind a permission.
func route(rt *httpx.Router, method, path, permission string, h httpx.HandlerFunc, doc httpx.Doc) {
	doc.Auth, doc.Permission = httpx.AuthPermission, permission
	rt.With(auth.Require(permission)).Handle(method, path, h, doc)
}

func (a *API) pool() (*pgxpool.Pool, error) {
	if a.d.Pool == nil {
		return nil, core.NoDatabase("PostgreSQL")
	}
	return a.d.Pool, nil
}

// inTx runs fn in a transaction: a mutation, the plan version bump and the
// audit row commit together.
// inTx runs a write of this package. Every one of them can change what the
// scheduler assigns, so a committed write asks it to plan again.
func (a *API) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	if err := core.InTx(ctx, a.d.Pool, fn); err != nil {
		return err
	}
	if a.d.OnPlanChange != nil {
		a.d.OnPlanChange("plan_change")
	}
	return nil
}

// pathID parses the {id} segment. Anything that is not a UUID cannot exist.
func pathID(r *http.Request, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return uuid.Nil, httpx.NotFound(what)
	}
	return id, nil
}

// conds collects WHERE conditions with numbered parameters. Conditions are
// written with "?" for each parameter; the text never comes from a request.
type conds struct {
	parts []string
	args  []any
}

func (c *conds) add(cond string, args ...any) {
	for _, a := range args {
		c.args = append(c.args, a)
		cond = strings.Replace(cond, "?", "$"+strconv.Itoa(len(c.args)), 1)
	}
	c.parts = append(c.parts, cond)
}

// where returns " WHERE a AND b" or "".
func (c *conds) where() string {
	if len(c.parts) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(c.parts, " AND ")
}

// arg adds a parameter that is not part of a condition (LIMIT) and returns
// its placeholder.
func (c *conds) arg(v any) string {
	c.args = append(c.args, v)
	return "$" + strconv.Itoa(len(c.args))
}

// like escapes a search term for ILIKE ... ESCAPE '\' and wraps it in %.
func like(term string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(term) + "%"
}

// marks returns "$from, $from+1, ..." for n parameters.
func marks(from, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("$" + strconv.Itoa(from+i))
	}
	return b.String()
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func uuidString(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

// problems collects the invalid fields of a body, so that one response names
// all of them.
type problems []contract.ProblemField

func (p *problems) add(field, message string) {
	*p = append(*p, httpx.Field(field, message))
}

func (p problems) err(detail string) error {
	if len(p) == 0 {
		return nil
	}
	return httpx.Validation(detail, p...)
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// text trims a one-line text and records a problem when its length is
// outside min..max. min 0 allows empty.
func (p *problems) text(field string, s *string, min, max int) {
	*s = strings.TrimSpace(*s)
	if n := len([]rune(*s)); n < min || n > max || hasControl(*s) {
		p.add(field, "must have "+strconv.Itoa(min)+" to "+strconv.Itoa(max)+" characters on one line")
	}
}

func (p *problems) intRange(field string, v, min, max int) {
	if v < min || v > max {
		p.add(field, "must be between "+strconv.Itoa(min)+" and "+strconv.Itoa(max))
	}
}

func (p *problems) oneOf(field, v string, allowed []string) {
	if !contains(allowed, v) {
		p.add(field, "must be one of: "+strings.Join(allowed, ", "))
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// readObject reads the request body, which must be one JSON object.
func readObject(w http.ResponseWriter, r *http.Request) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := httpx.Decode(w, r, &raw); err != nil {
		return nil, err
	}
	if b := bytes.TrimSpace(raw); len(b) == 0 || b[0] != '{' {
		return nil, httpx.Validation("The request body must be a JSON object.")
	}
	return raw, nil
}

// apply writes the fields named in raw over dst. This is how a PATCH works
// here: dst holds the stored row, fields that are absent keep their value,
// null clears a nullable field, an array replaces the stored one.
func apply(raw json.RawMessage, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			return httpx.Validation("A field has the wrong type.", httpx.Field(te.Field, "has the wrong type"))
		}
		return httpx.Validation("The request body is not valid for this endpoint.")
	}
	return nil
}

// named reports which top-level fields a body names.
func named(raw json.RawMessage) map[string]bool {
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	out := make(map[string]bool, len(keys))
	for k := range keys {
		out[k] = true
	}
	return out
}

// snapshot returns the fields of a struct under their JSON names as plain
// JSON values, zero values included. Audit diffs compare two snapshots. The
// copy is deep: apply may reuse the arrays of the struct it writes into.
func snapshot(v any) map[string]any {
	rv := reflect.Indirect(reflect.ValueOf(v))
	rt := rv.Type()
	fields := make(map[string]any, rt.NumField())
	for i := 0; i < rt.NumField(); i++ {
		name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fields[name] = rv.Field(i).Interface()
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return map[string]any{}
	}
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return out
}

// sortDef is one whitelisted sort order of a list: the SQL expression and the
// type its cursor key is cast back to.
type sortDef struct{ expr, cast string }

// listSort is the resolved ?sort= of a request with keyset pagination: the
// cursor carries the sort key and the ID of the last row, so a page costs the
// same at any depth.
type listSort struct {
	field string
	desc  bool
	def   sortDef
	idCol string
}

func parseSort(q *httpx.Query, def string, sorts map[string]sortDef, idCol string) listSort {
	allowed := make(map[string]string, len(sorts))
	for k, d := range sorts {
		allowed[k] = d.expr
	}
	field, _, desc := q.Sort(def, allowed)
	return listSort{field: field, desc: desc, def: sorts[field], idCol: idCol}
}

// keyColumn is selected last: the sort key of the row as text.
func (s listSort) keyColumn() string { return "(" + s.def.expr + ")::text" }

func (s listSort) orderBy() string {
	dir := " ASC"
	if s.desc {
		dir = " DESC"
	}
	return " ORDER BY " + s.def.expr + dir + ", " + s.idCol + dir
}

func (s listSort) cursor(key string, id uuid.UUID) string {
	return httpx.EncodeCursor(s.field, s.desc, key, id)
}

// after adds the condition "rows behind the cursor in this order".
func (s listSort) after(cursor string, c *conds) error {
	var field, key string
	var desc bool
	var id uuid.UUID
	if err := httpx.DecodeCursor(cursor, &field, &desc, &key, &id); err != nil {
		return err
	}
	if field != s.field || desc != s.desc {
		return httpx.Validation("The cursor is not valid.", httpx.Field("cursor", "must be a next_cursor value returned by this endpoint with the same sort"))
	}
	op := ">"
	if s.desc {
		op = "<"
	}
	c.add("("+s.def.expr+", "+s.idCol+") "+op+" (?::"+s.def.cast+", ?)", key, id)
	return nil
}
