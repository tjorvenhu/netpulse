// Package intel serves the intelligence (incidents, anomalies, routing) and
// operations (releases, rollouts, pipeline, storage)
// areas of the admin API. adminapi mounts it on its router.
package intel

import (
	"context"
	"errors"
	"net/http"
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
	a.mountIncidents(rt)
	a.mountIntelligence(rt)
	a.mountRouting(rt)
	a.mountReleases(rt)
	a.mountPipeline(rt)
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

// inTx runs fn in a transaction: a mutation and its audit row commit together.
func (a *API) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return core.InTx(ctx, a.d.Pool, fn)
}

// pathID parses the {id} segment. Anything that is not a UUID cannot exist.
func pathID(r *http.Request, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return uuid.Nil, httpx.NotFound(what)
	}
	return id, nil
}

// badCursor turns the data error of a cursor key that does not cast (a
// prefix that is not one, from a cursor this API did not write) into a
// validation problem.
func badCursor(err error, cursor string) error {
	var pgErr *pgconn.PgError
	if cursor != "" && errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "22") {
		return httpx.Validation("The cursor is not valid.", httpx.Field("cursor", "must be a next_cursor value returned by this endpoint"))
	}
	return err
}

// rankExpr is the 1-based position of col in values, for sorting a text
// column by a fixed order instead of alphabetically. The values are constants
// of this package, never request text.
func rankExpr(col string, values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return "COALESCE(array_position(ARRAY[" + strings.Join(quoted, ",") + "]::text[], " + col + "), 0)::bigint"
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

func hasControl(s string, allowNewline bool) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		if allowNewline && (r == '\n' || r == '\r' || r == '\t') {
			return false
		}
		return r < 0x20 || r == 0x7f
	})
}

// cleanText trims a one-line text and checks its length. min 0 allows empty.
func cleanText(field, s string, min, max int) (string, error) {
	s = strings.TrimSpace(s)
	if n := len([]rune(s)); n < min || n > max || hasControl(s, false) {
		return "", httpx.Validation("A field is not valid.", httpx.Field(field,
			"must have "+strconv.Itoa(min)+" to "+strconv.Itoa(max)+" characters on one line"))
	}
	return s, nil
}

// cleanBlock is cleanText for texts that may span lines.
func cleanBlock(field, s string, min, max int) (string, error) {
	s = strings.TrimSpace(s)
	if n := len([]rune(s)); n < min || n > max || hasControl(s, true) {
		return "", httpx.Validation("A field is not valid.", httpx.Field(field,
			"must have "+strconv.Itoa(min)+" to "+strconv.Itoa(max)+" characters"))
	}
	return s, nil
}

func oneOf(s string, allowed []string) bool {
	for _, a := range allowed {
		if a == s {
			return true
		}
	}
	return false
}

// pgCode returns the SQLSTATE of a PostgreSQL error, "" for any other error.
func pgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

const (
	pgUniqueViolation     = "23505"
	pgForeignKeyViolation = "23503"
)
