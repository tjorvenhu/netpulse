package account

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagSavedViews = "Saved views"

// Limits of the saved views of one account.
const (
	MaxSavedViews     = 50
	MaxSavedViewQuery = 8 << 10
	// maxViewValue bounds one string of a stored query.
	maxViewValue = 200
)

// SavedViewScopes are the tools a website account can save views of.
var SavedViewScopes = []string{"explore"}

// ExploreViewKeys are the keys a view of scope "explore" may store: the
// query parameters of GET /measurements and GET /timeseries
// (publicapi.exploreParams, compared in a test there) and "view", the tab
// of the Explore page.
var ExploreViewKeys = []string{"group_by", "metric", "sort", "limit", "range", "from", "to",
	"target", "category", "country", "asn", "ip_version", "type", "view"}

var savedViewSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":       {Expr: "lower(v.name)", Kind: httpx.KeyText},
		"created_at": {Expr: "v.created_at", Kind: httpx.KeyTime},
		"updated_at": {Expr: "v.updated_at", Kind: httpx.KeyTime},
	},
	Default: "name",
	ID:      "v.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) mountSavedViews(me *httpx.Router) {
	me.Get("/me/saved-views", a.listSavedViews, httpx.Doc{Summary: "Own saved views", Tag: tagSavedViews, Auth: httpx.AuthUser,
		Query: []string{"scope", "sort", "limit", "cursor"}, Sort: savedViewSorts.Values(), SortDefault: savedViewSorts.Default,
		Response: []contract.UserSavedView{}})
	me.Post("/me/saved-views", a.createSavedView, httpx.Doc{Summary: "Save a view (at most 50 per account, query at most 8 KiB)", Tag: tagSavedViews,
		Auth: httpx.AuthUser, Body: contract.UserSavedViewCreate{}, Response: contract.UserSavedView{}, Status: http.StatusCreated})
	me.Patch("/me/saved-views/{id}", a.patchSavedView, httpx.Doc{Summary: "Rename an own saved view or replace its query", Tag: tagSavedViews,
		Auth: httpx.AuthUser, Body: contract.UserSavedViewPatch{}, Response: contract.UserSavedView{}})
	me.Delete("/me/saved-views/{id}", a.deleteSavedView, httpx.Doc{Summary: "Delete an own saved view", Tag: tagSavedViews,
		Auth: httpx.AuthUser, Status: http.StatusNoContent})
}

// cleanViewQuery checks a stored query against the keys of its scope and
// returns it in a canonical form (keys sorted). Values are strings or lists
// of strings.
func cleanViewQuery(scope string, raw json.RawMessage) ([]byte, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, httpx.Validation("The query is not valid.", httpx.Field("query", "must be a JSON object"))
	}
	if len(raw) > MaxSavedViewQuery {
		return nil, httpx.Validation("The query is too large.", httpx.Field("query", "must be at most 8 KiB"))
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, httpx.Validation("The query is not valid.", httpx.Field("query", "must be a JSON object"))
	}
	keys := ExploreViewKeys
	clean := make(map[string]any, len(fields))
	var problems []contract.ProblemField
	for k, v := range fields {
		field := "query." + k
		if !slices.Contains(keys, k) {
			problems = append(problems, httpx.Field(field, "is not a parameter of "+scope+"; allowed: "+strings.Join(keys, ", ")))
			continue
		}
		var one string
		if err := json.Unmarshal(v, &one); err == nil {
			if !validViewValue(one) {
				problems = append(problems, httpx.Field(field, "must have at most "+strconv.Itoa(maxViewValue)+" characters on one line"))
				continue
			}
			clean[k] = one
			continue
		}
		var many []string
		if err := json.Unmarshal(v, &many); err != nil || many == nil || len(many) > httpx.MaxListValues {
			problems = append(problems, httpx.Field(field, "must be a string or a list of at most "+strconv.Itoa(httpx.MaxListValues)+" strings"))
			continue
		}
		if slices.ContainsFunc(many, func(s string) bool { return !validViewValue(s) }) {
			problems = append(problems, httpx.Field(field, "must contain strings of at most "+strconv.Itoa(maxViewValue)+" characters on one line"))
			continue
		}
		clean[k] = many
	}
	if len(problems) > 0 {
		slices.SortFunc(problems, func(a, b contract.ProblemField) int { return strings.Compare(a.Field, b.Field) })
		return nil, httpx.Validation("The query contains parameters that cannot be saved.", problems...)
	}
	out, err := json.Marshal(clean)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxSavedViewQuery {
		return nil, httpx.Validation("The query is too large.", httpx.Field("query", "must be at most 8 KiB"))
	}
	return out, nil
}

func validViewValue(s string) bool {
	return utf8.RuneCountInString(s) <= maxViewValue && !hasControl(s)
}

func checkViewScope(scope string) error {
	if !slices.Contains(SavedViewScopes, scope) {
		return httpx.Validation("The scope is not valid.", httpx.Field("scope", "must be one of: "+strings.Join(SavedViewScopes, ", ")))
	}
	return nil
}

func duplicateViewName() error {
	e := httpx.Conflict("You already have a view with this name. Choose another name.")
	e.Fields = []contract.ProblemField{httpx.Field("name", "is already used by another of your views")}
	return e
}

func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

const savedViewCols = `v.id, v.scope, v.name, v.query, v.created_at, v.updated_at`

func scanSavedView(row pgx.Row, extra ...any) (contract.UserSavedView, error) {
	var v contract.UserSavedView
	var id uuid.UUID
	err := row.Scan(append([]any{&id, &v.Scope, &v.Name, &v.Query, &v.CreatedAt, &v.UpdatedAt}, extra...)...)
	v.ID = id.String()
	return v, err
}

// savedViewsOf lists every view of an account, for the export.
func savedViewsOf(ctx context.Context, q auth.Querier, userID uuid.UUID) ([]contract.UserSavedView, error) {
	return collect(ctx, q, "website saved views", func(row pgx.Row) (contract.UserSavedView, error) { return scanSavedView(row) },
		`SELECT `+savedViewCols+` FROM user_saved_views v WHERE v.user_id = $1 ORDER BY v.created_at, v.id LIMIT $2`, userID, maxOwnedRows)
}

func (a *API) listSavedViews(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	scopes := q.Enums("scope", SavedViewScopes...)
	k := q.Keyset(savedViewSorts)
	if err := q.Err(); err != nil {
		return err
	}
	me := auth.MustIdentity(r).UserID
	var parts []string
	var args []any
	add := func(cond string, vals ...any) {
		for _, v := range vals {
			args = append(args, v)
			cond = strings.Replace(cond, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		parts = append(parts, cond)
	}
	add("v.user_id = ?", me)
	if len(scopes) > 0 {
		add("v.scope = ANY(?)", scopes)
	}
	if cursor != "" {
		if err := k.After(cursor, add); err != nil {
			return err
		}
	}
	args = append(args, limit+1)
	rows, err := a.d.Pool.Query(r.Context(), `SELECT `+savedViewCols+`, `+k.Expr()+` FROM user_saved_views v WHERE `+strings.Join(parts, " AND ")+
		` ORDER BY `+k.OrderBy()+` LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []contract.UserSavedView{}
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		v, err := scanSavedView(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, v), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], uuid.MustParse(out[limit-1].ID))
	}
	return httpx.List(w, out, a.meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) createSavedView(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	var in contract.UserSavedViewCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := checkViewScope(in.Scope); err != nil {
		return err
	}
	name, bad := cleanName("name", in.Name)
	if bad != nil {
		return httpx.Validation("The name is not valid.", *bad)
	}
	query, err := cleanViewQuery(in.Scope, in.Query)
	if err != nil {
		return err
	}
	me := auth.MustIdentity(r).UserID
	id, err := newID()
	if err != nil {
		return err
	}
	var out contract.UserSavedView
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := lockUser(ctx, tx, me); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_saved_views WHERE user_id = $1`, me).Scan(&n); err != nil {
			return err
		}
		if n >= MaxSavedViews {
			return httpx.Conflict("You have saved " + strconv.Itoa(MaxSavedViews) + " views, the most an account can keep. Delete one first.")
		}
		now := a.d.Clock()
		out, err = scanSavedView(tx.QueryRow(ctx, `INSERT INTO user_saved_views AS v (id, user_id, scope, name, query, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $6) ON CONFLICT DO NOTHING RETURNING `+savedViewCols, id, me, in.Scope, name, query, now))
		if errors.Is(err, pgx.ErrNoRows) {
			return duplicateViewName()
		}
		if err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "user_saved_view.create", "user_saved_view", out.ID, map[string]any{"scope": out.Scope, "name": out.Name})
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.meta())
}

func (a *API) patchSavedView(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	id, err := pathID(r, "Saved view")
	if err != nil {
		return err
	}
	var in contract.UserSavedViewPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var name *string
	if in.Name != nil {
		n, bad := cleanName("name", *in.Name)
		if bad != nil {
			return httpx.Validation("The name is not valid.", *bad)
		}
		name = &n
	}
	me := auth.MustIdentity(r).UserID
	var out contract.UserSavedView
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		// Ownership is part of the statement: another account's view is a 404.
		var scope string
		err := tx.QueryRow(ctx, `SELECT scope FROM user_saved_views WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, me).Scan(&scope)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Saved view")
		}
		if err != nil {
			return err
		}
		var query []byte
		if t := bytes.TrimSpace(in.Query); len(t) > 0 && string(t) != "null" {
			if query, err = cleanViewQuery(scope, in.Query); err != nil {
				return err
			}
		}
		out, err = scanSavedView(tx.QueryRow(ctx, `UPDATE user_saved_views v SET name = COALESCE($3, v.name),
				query = COALESCE($4::jsonb, v.query), updated_at = $5
			WHERE v.id = $1 AND v.user_id = $2 RETURNING `+savedViewCols, id, me, name, query, a.d.Clock()))
		if isUniqueViolation(err) {
			return duplicateViewName()
		}
		if err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "user_saved_view.update", "user_saved_view", out.ID,
			map[string]any{"name": out.Name, "query_replaced": query != nil})
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) deleteSavedView(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	id, err := pathID(r, "Saved view")
	if err != nil {
		return err
	}
	me := auth.MustIdentity(r).UserID
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		var name, scope string
		err := tx.QueryRow(r.Context(), `DELETE FROM user_saved_views WHERE id = $1 AND user_id = $2 RETURNING name, scope`, id, me).Scan(&name, &scope)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Saved view")
		}
		if err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "user_saved_view.delete", "user_saved_view", id.String(), map[string]any{"name": name, "scope": scope})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
