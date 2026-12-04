package adminapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/rules"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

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

const maxNodeTags = 32

// cleanTags lowercases, deduplicates and sorts node tags.
func cleanTags(field string, in []string) ([]string, error) {
	seen := map[string]bool{}
	tags := []string{}
	for _, t := range in {
		t = strings.ToLower(strings.TrimSpace(t))
		if len(t) == 0 || len(t) > 40 || strings.ContainsFunc(t, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':')
		}) {
			return nil, httpx.Validation("A tag is not valid.", httpx.Field(field, "each tag has 1 to 40 characters of a-z, 0-9, - _ . :"))
		}
		if !seen[t] {
			seen[t] = true
			tags = append(tags, t)
		}
	}
	if len(tags) > maxNodeTags {
		return nil, httpx.Validation("Too many tags.", httpx.Field(field, "at most "+strconv.Itoa(maxNodeTags)+" tags"))
	}
	sort.Strings(tags)
	return tags, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// ruleProblem turns a validation error of the rule compiler into a 400 that
// names the path of the bad node.
func ruleProblem(err error) error {
	var ve *rules.Error
	if errors.As(err, &ve) {
		return httpx.Validation("The rules are not valid: "+ve.Error()+".", httpx.Field(ve.Path, ve.Message))
	}
	return err
}

func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}
