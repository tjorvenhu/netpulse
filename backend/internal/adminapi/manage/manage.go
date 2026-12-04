// Package manage serves the administration (users, roles, API keys, audit
// log, notifications, settings, saved views), community and logs areas of
// the admin API. adminapi mounts it on its router.
package manage

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// API holds the handlers of this part of the admin API.
type API struct {
	d core.Deps
	// box is nil without a valid secret key: the channel routes answer 503.
	box auth.ChannelSealer
}

// New returns the handlers. All dependencies may be nil (see core.Deps).
func New(d core.Deps) *API {
	d.Fill()
	a := &API{d: d}
	if box, err := auth.NewChannelSealer(d.Options.SecretKey, d.Options.PreviousSecretKeys...); err == nil {
		a.box = box
	}
	return a
}

// Mount registers the routes on rt, the admin router that already applies
// the session of scope admin and CSRF. Every route adds its own
// auth.Require(permission).
func (a *API) Mount(rt *httpx.Router) {
	a.mountUsers(rt)
	a.mountKeys(rt)
	a.mountAudit(rt)
	a.mountNotifications(rt)
	a.mountChannelTest(rt)
	a.mountSettings(rt)
	a.mountViews(rt)
	a.mountCommunity(rt)
	a.mountLogs(rt)
	a.mountOrganizations(rt)
	a.mountDataRights(rt)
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

func (a *API) authSvc() (*auth.Service, error) {
	if a.d.Auth == nil {
		return nil, httpx.Unavailable("The account service is not connected.")
	}
	return a.d.Auth, nil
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

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// cleanText trims a one-line text and checks its length. min 0 allows empty.
func cleanText(field, s string, min, max int) (string, error) {
	s = strings.TrimSpace(s)
	if n := len([]rune(s)); n < min || n > max || hasControl(s) {
		return "", httpx.Validation("A field is not valid.", httpx.Field(field,
			"must have "+strconv.Itoa(min)+" to "+strconv.Itoa(max)+" characters on one line"))
	}
	return s, nil
}

func uuidString(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}
