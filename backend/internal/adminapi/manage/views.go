package manage

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagViews = "Saved views"

// SavedView is a stored table filter or Explore query. A user sees the own
// views and the views others shared; only the owner changes or deletes one.
type SavedView struct {
	ID        string          `json:"id"`
	Scope     string          `json:"scope"`
	Name      string          `json:"name"`
	Query     contract.Object `json:"query"`
	Shared    bool            `json:"shared"`
	Own       bool            `json:"own"`
	OwnerName string          `json:"owner_name"`
	CreatedAt contract.Time   `json:"created_at"`
}

// SavedViewCreate is the body of POST /saved-views.
type SavedViewCreate struct {
	Scope  string          `json:"scope"`
	Name   string          `json:"name"`
	Query  json.RawMessage `json:"query"`
	Shared bool            `json:"shared"`
}

// SavedViewPatch is the body of PATCH /saved-views/{id}.
type SavedViewPatch struct {
	Name   *string         `json:"name"`
	Query  json.RawMessage `json:"query"`
	Shared *bool           `json:"shared"`
}

const (
	maxViewsPerUser = 100
	maxViewQuery    = 16 << 10
)

// viewScopes are the tables and tools a view can belong to.
var viewScopes = []string{"admin.nodes", "admin.targets", "admin.incidents", "admin.measurements", "admin.anomalies",
	"admin.audit", "admin.users", "explore"}

func (a *API) mountViews(rt *httpx.Router) {
	// Analysts hold views.write on purpose: a saved filter is the user's own
	// working state, not a change to the system.
	p := auth.PermViewsWrite
	route(rt, "GET", "/saved-views", p, a.listViews, httpx.Doc{Summary: "Own saved views and views shared by others", Tag: tagViews,
		Query: []string{"scope", "sort"}, Sort: viewSorts.Values(), Response: []SavedView{}})
	route(rt, "POST", "/saved-views", p, a.createView, httpx.Doc{Summary: "Save a view", Tag: tagViews, Body: SavedViewCreate{},
		Response: SavedView{}, Status: 201})
	route(rt, "PATCH", "/saved-views/{id}", p, a.patchView, httpx.Doc{Summary: "Change an own saved view", Tag: tagViews,
		Body: SavedViewPatch{}, Response: SavedView{}})
	route(rt, "DELETE", "/saved-views/{id}", p, a.deleteView, httpx.Doc{Summary: "Delete an own saved view", Tag: tagViews, Status: 204})
}

func checkViewQuery(raw json.RawMessage) ([]byte, error) {
	bad := httpx.Validation("The query is not valid.", httpx.Field("query", "must be a JSON object of at most 16 KiB"))
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return []byte("{}"), nil
	}
	if len(raw) > maxViewQuery || raw[0] != '{' || !json.Valid(raw) {
		return nil, bad
	}
	return raw, nil
}

const viewCols = `v.id, v.scope, v.name, v.query, v.shared, v.user_id = $1, COALESCE(NULLIF(u.display_name, ''), u.email::text), v.created_at`

func scanView(row pgx.Row) (SavedView, error) {
	var v SavedView
	var id uuid.UUID
	err := row.Scan(&id, &v.Scope, &v.Name, &v.Query, &v.Shared, &v.Own, &v.OwnerName, &v.CreatedAt)
	v.ID = id.String()
	return v, err
}

// viewSorts orders the saved views. The list is not paginated (at most 1000
// views); without ?sort= it is ordered by scope, then name.
var viewSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":       {Expr: "lower(v.name)", Kind: httpx.KeyText},
		"scope":      {Expr: "v.scope", Kind: httpx.KeyText},
		"created_at": {Expr: "v.created_at", Kind: httpx.KeyTime},
	},
	Default: "name",
	ID:      "v.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) listViews(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	scopes := q.Enums("scope", viewScopes...)
	order := "v.scope, lower(v.name), v.id"
	if q.Has("sort") {
		order = q.Keyset(viewSorts).OrderBy()
	}
	if err := q.Err(); err != nil {
		return err
	}
	me := auth.MustIdentity(r).UserID
	rows, err := pool.Query(r.Context(), `SELECT `+viewCols+` FROM saved_views v JOIN users u ON u.id = v.user_id
		WHERE (v.user_id = $1 OR v.shared) AND (cardinality($2::text[]) = 0 OR v.scope = ANY($2))
		ORDER BY `+order+` LIMIT 1000`, me, append([]string{}, scopes...))
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []SavedView{}
	for rows.Next() {
		v, err := scanView(rows)
		if err != nil {
			return err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) createView(w http.ResponseWriter, r *http.Request) error {
	var in SavedViewCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if !slices.Contains(viewScopes, in.Scope) {
		return httpx.Validation("The scope is not valid.", httpx.Field("scope", "must be one of: "+strings.Join(viewScopes, ", ")))
	}
	name, err := cleanText("name", in.Name, 1, 80)
	if err != nil {
		return err
	}
	query, err := checkViewQuery(in.Query)
	if err != nil {
		return err
	}
	me := auth.MustIdentity(r).UserID
	var out SavedView
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		// The row lock serializes the creates of one user, so the cap holds.
		var n int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, me).Scan(&n); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM saved_views WHERE user_id = $1`, me).Scan(&n); err != nil {
			return err
		}
		if n >= maxViewsPerUser {
			return httpx.Conflict("You have the maximum number of saved views. Delete one first.")
		}
		id := uuid.Must(uuid.NewV7())
		if out, err = scanView(tx.QueryRow(ctx, `WITH v AS (INSERT INTO saved_views (id, user_id, scope, name, query, shared, created_at)
			VALUES ($2, $1, $3, $4, $5, $6, $7) RETURNING *)
			SELECT `+viewCols+` FROM v JOIN users u ON u.id = v.user_id`, me, id, in.Scope, name, query, in.Shared, a.d.Clock())); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "saved_view.create", "saved_view", id.String(),
			map[string]any{"scope": in.Scope, "name": name, "shared": in.Shared})
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) patchView(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Saved view")
	if err != nil {
		return err
	}
	var in SavedViewPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var name *string
	if in.Name != nil {
		n, err := cleanText("name", *in.Name, 1, 80)
		if err != nil {
			return err
		}
		name = &n
	}
	var query []byte
	if len(in.Query) > 0 {
		if query, err = checkViewQuery(in.Query); err != nil {
			return err
		}
	}
	me := auth.MustIdentity(r).UserID
	var out SavedView
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		// Ownership is part of the statement: another user's view is a 404.
		out, err = scanView(tx.QueryRow(ctx, `WITH v AS (UPDATE saved_views SET name = COALESCE($3, name),
				query = COALESCE($4::jsonb, query), shared = COALESCE($5, shared)
			WHERE id = $2 AND user_id = $1 RETURNING *)
			SELECT `+viewCols+` FROM v JOIN users u ON u.id = v.user_id`, me, id, name, query, in.Shared))
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Saved view")
		}
		if err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "saved_view.update", "saved_view", id.String(),
			map[string]any{"name": out.Name, "shared": out.Shared, "query_replaced": query != nil})
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteView(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Saved view")
	if err != nil {
		return err
	}
	me := auth.MustIdentity(r).UserID
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		var name, scope string
		err := tx.QueryRow(r.Context(), `DELETE FROM saved_views WHERE id = $2 AND user_id = $1 RETURNING name, scope`, me, id).Scan(&name, &scope)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Saved view")
		}
		if err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "saved_view.delete", "saved_view", id.String(), map[string]any{"name": name, "scope": scope})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
