package ops

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagBlocklist = "Blocklist"

var (
	blockKinds = []string{"cidr", "hostname", "domain_suffix", "asn"}
	// The origin system is written by the platform itself, not through this API.
	blockOrigins    = []string{"admin", "opt_out", "abuse_report"}
	blockOriginsAll = []string{"admin", "opt_out", "abuse_report", "system"}
)

// BlocklistEntry is one row of the blocklist. See blockEntry for how the
// kinds match.
type BlocklistEntry struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"`
	Value       string         `json:"value"`
	Reason      string         `json:"reason"`
	RequestedBy string         `json:"requested_by"`
	Origin      string         `json:"origin"`
	CreatedBy   *string        `json:"created_by"`
	CreatedAt   contract.Time  `json:"created_at"`
	ExpiresAt   *contract.Time `json:"expires_at"`
	// InForce is false for an entry whose expiry has passed.
	InForce bool `json:"in_force"`
}

// BlocklistInput is the body of POST /blocklist and PATCH /blocklist/{id}.
// Kind, value and origin of an existing entry cannot change: delete the
// entry and create another one.
type BlocklistInput struct {
	Kind        string         `json:"kind"`
	Value       string         `json:"value"`
	Reason      string         `json:"reason"`
	RequestedBy string         `json:"requested_by,omitempty"`
	Origin      string         `json:"origin,omitempty"`
	ExpiresAt   *contract.Time `json:"expires_at,omitempty"`
}

// BlocklistEffect says what an entry switched off when it came into force.
type BlocklistEffect struct {
	TargetsDisabled        int   `json:"targets_disabled"`
	AssignmentsDeactivated int64 `json:"assignments_deactivated"`
	JobsCancelled          int64 `json:"jobs_cancelled"`
	// NodesBumped counts the nodes that got a new plan version: all that can
	// still fetch one, because every plan carries the blocklist.
	NodesBumped int64 `json:"nodes_bumped"`
}

// BlocklistResult is the answer to creating or changing an entry.
type BlocklistResult struct {
	BlocklistEntry
	Effect BlocklistEffect `json:"effect"`
}

func (a *API) mountBlocklist(rt *httpx.Router) {
	route(rt, "GET", "/blocklist", auth.PermTargetsRead, a.listBlocklist, httpx.Doc{Summary: "List blocklist entries, newest first unless sorted", Tag: tagBlocklist,
		Query: []string{"q", "kind", "origin", "in_force", "sort", "limit", "cursor"}, Sort: blockSorts.Values(), SortDefault: blockSorts.Default, Response: []BlocklistEntry{}})
	route(rt, "POST", "/blocklist", auth.PermBlocklistWrite, a.createBlock, httpx.Doc{Summary: "Block a prefix, host, domain or network at once: matching targets are switched off and every node fetches a new plan",
		Tag: tagBlocklist, Body: BlocklistInput{}, Response: BlocklistResult{}, Status: 201})
	route(rt, "PATCH", "/blocklist/{id}", auth.PermBlocklistWrite, a.updateBlock, httpx.Doc{Summary: "Change reason, requester or expiry of a blocklist entry",
		Tag: tagBlocklist, Body: BlocklistInput{}, Response: BlocklistResult{}})
	route(rt, "DELETE", "/blocklist/{id}", auth.PermBlocklistWrite, a.deleteBlock, httpx.Doc{Summary: "Remove a blocklist entry (targets it switched off stay off until they are approved again)",
		Tag: tagBlocklist, Status: 204})
}

const (
	blockCols   = `SELECT b.id, b.kind, b.value, b.reason, b.requested_by, b.origin, b.created_by, b.created_at, b.expires_at`
	blockFrom   = ` FROM target_blocklist b`
	blockSelect = blockCols + blockFrom
)

var blockSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"created_at": {Expr: "b.created_at", Kind: httpx.KeyTime},
		"expires_at": {Expr: "b.expires_at", Kind: httpx.KeyTime, Nullable: true},
		"kind":       {Expr: "b.kind", Kind: httpx.KeyText},
		"value":      {Expr: "b.value", Kind: httpx.KeyText},
		"origin":     {Expr: "b.origin", Kind: httpx.KeyText},
	},
	Default: "-created_at", ID: "b.id", IDKind: httpx.KeyUUID,
}

func (a *API) scanBlock(row pgx.Row, extra ...any) (BlocklistEntry, error) {
	var e BlocklistEntry
	var id uuid.UUID
	var createdBy *uuid.UUID
	if err := row.Scan(append([]any{&id, &e.Kind, &e.Value, &e.Reason, &e.RequestedBy, &e.Origin, &createdBy, &e.CreatedAt, &e.ExpiresAt}, extra...)...); err != nil {
		return e, err
	}
	e.ID, e.CreatedBy = id.String(), uuidString(createdBy)
	e.InForce = e.ExpiresAt == nil || e.ExpiresAt.After(a.d.Clock())
	return e, nil
}

func (a *API) listBlocklist(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	if term := q.String("q"); term != "" {
		p := like(term)
		c.add(`(b.value ILIKE ? ESCAPE '\' OR b.reason ILIKE ? ESCAPE '\')`, p, p)
	}
	if v := q.Enums("kind", blockKinds...); len(v) > 0 {
		c.add("b.kind = ANY(?)", v)
	}
	if v := q.Enums("origin", blockOriginsAll...); len(v) > 0 {
		c.add("b.origin = ANY(?)", v)
	}
	if v := q.Bool("in_force"); v != nil {
		if *v {
			c.add("(b.expires_at IS NULL OR b.expires_at > ?)", a.d.Clock())
		} else {
			c.add("b.expires_at <= ?", a.d.Clock())
		}
	}
	k := q.Keyset(blockSorts)
	if err := q.Err(); err != nil {
		return err
	}
	out, _, next, err := keysetPage(r.Context(), pool, blockCols, blockFrom, c, k, cursor, limit, func(row pgx.Row, key any) (BlocklistEntry, uuid.UUID, error) {
		e, err := a.scanBlock(row, key)
		return e, idOf(e.ID), err
	})
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

// enforceBlock makes an entry take effect at once: targets it matches leave
// the registry of measurable targets, their assignments stop, their open
// jobs are cancelled. The caller bumps the plan versions.
func (a *API) enforceBlock(ctx context.Context, tx pgx.Tx, r *http.Request, entryID uuid.UUID, e blockEntry, origin string) (BlocklistEffect, error) {
	var effect BlocklistEffect
	rows, err := tx.Query(ctx, `SELECT id, host, asn, status FROM targets`)
	if err != nil {
		return effect, err
	}
	var (
		id       uuid.UUID
		host     string
		asn      *int64
		status   string
		matched  []uuid.UUID
		statuses = map[uuid.UUID]string{}
	)
	if _, err := pgx.ForEachRow(rows, []any{&id, &host, &asn, &status}, func() error {
		if e.matches(host, asn) {
			matched = append(matched, id)
			statuses[id] = status
		}
		return nil
	}); err != nil {
		return effect, err
	}
	if len(matched) == 0 {
		return effect, nil
	}
	newStatus := "disabled"
	if origin == "opt_out" {
		newStatus = "opted_out"
	}
	rows, err = tx.Query(ctx, `UPDATE targets SET status = $2, updated_at = now() WHERE id = ANY($1) AND status IN ('approved', 'pending_review') RETURNING id`, matched, newStatus)
	if err != nil {
		return effect, err
	}
	changed, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return effect, err
	}
	effect.TargetsDisabled = len(changed)
	for _, targetID := range changed {
		if err := writeReview(ctx, tx, targetID, actorID(r), newStatus, "Blocklist entry "+e.Kind+" "+e.Value, map[string]any{
			"status": map[string]any{"from": statuses[targetID], "to": newStatus}, "blocklist_id": entryID.String()}); err != nil {
			return effect, err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE measurement_assignments SET active = false, updated_at = now() WHERE target_id = ANY($1) AND active`, matched)
	if err != nil {
		return effect, err
	}
	effect.AssignmentsDeactivated = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `UPDATE measurement_jobs SET status = 'cancelled' WHERE target_id = ANY($1) AND status IN ('queued', 'leased')`, matched)
	if err != nil {
		return effect, err
	}
	effect.JobsCancelled = tag.RowsAffected()
	return effect, nil
}

func (e BlocklistEffect) details() map[string]any {
	return map[string]any{"targets_disabled": e.TargetsDisabled, "assignments_deactivated": e.AssignmentsDeactivated,
		"jobs_cancelled": e.JobsCancelled, "nodes_bumped": e.NodesBumped}
}

func (a *API) createBlock(w http.ResponseWriter, r *http.Request) error {
	in := BlocklistInput{Origin: "admin"}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var p problems
	p.oneOf("kind", in.Kind, blockKinds)
	value, msg := normalizeBlockValue(in.Kind, in.Value)
	if msg != "" && contains(blockKinds, in.Kind) {
		p.add("value", msg)
	}
	p.oneOf("origin", in.Origin, blockOrigins)
	p.text("reason", &in.Reason, 3, 500)
	p.text("requested_by", &in.RequestedBy, 0, 200)
	now := a.d.Clock()
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		p.add("expires_at", "must be in the future")
	}
	if err := p.err("The blocklist entry is not valid."); err != nil {
		return err
	}
	in.Value = value
	ctx := r.Context()
	var out BlocklistResult
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM target_blocklist WHERE kind = $1 AND value = $2)`, in.Kind, in.Value).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return httpx.Conflict("The blocklist already holds " + in.Kind + " " + in.Value + ".")
		}
		id := core.NewID()
		var expires *time.Time
		if in.ExpiresAt != nil {
			expires = &in.ExpiresAt.Time
		}
		if _, err := tx.Exec(ctx, `INSERT INTO target_blocklist (id, kind, value, reason, requested_by, origin, created_by, expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			id, in.Kind, in.Value, in.Reason, in.RequestedBy, in.Origin, actorID(r), expires); err != nil {
			if isUniqueViolation(err) {
				return httpx.Conflict("The blocklist already holds " + in.Kind + " " + in.Value + ".")
			}
			return err
		}
		effect, err := a.enforceBlock(ctx, tx, r, id, blockEntry{Kind: in.Kind, Value: in.Value}, in.Origin)
		if err != nil {
			return err
		}
		if effect.NodesBumped, err = nodectl.BumpAllPlans(ctx, tx); err != nil {
			return err
		}
		details := snapshot(in)
		details["effect"] = effect.details()
		if err := auth.AuditRequest(ctx, tx, r, "blocklist.create", "blocklist", id.String(), details); err != nil {
			return err
		}
		out.Effect = effect
		out.BlocklistEntry, err = a.scanBlock(tx.QueryRow(ctx, blockSelect+` WHERE b.id = $1`, id))
		return err
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) updateBlock(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Blocklist entry")
	if err != nil {
		return err
	}
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out BlocklistResult
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var in BlocklistInput
		err := tx.QueryRow(ctx, `SELECT kind, value, reason, requested_by, origin, expires_at FROM target_blocklist WHERE id = $1 FOR UPDATE`, id).
			Scan(&in.Kind, &in.Value, &in.Reason, &in.RequestedBy, &in.Origin, &in.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Blocklist entry")
		}
		if err != nil {
			return err
		}
		// apply writes through the pointers of in, so the old expiry is copied.
		cur, before := in, snapshot(in)
		if in.ExpiresAt != nil {
			old := *in.ExpiresAt
			cur.ExpiresAt = &old
		}
		if err := apply(raw, &in); err != nil {
			return err
		}
		var p problems
		if in.Kind != cur.Kind {
			p.add("kind", "cannot change")
		}
		if value, _ := normalizeBlockValue(cur.Kind, in.Value); value != cur.Value && strings.TrimSpace(in.Value) != cur.Value {
			p.add("value", "cannot change")
		}
		if in.Origin != cur.Origin {
			p.add("origin", "cannot change")
		}
		in.Value = cur.Value
		p.text("reason", &in.Reason, 3, 500)
		p.text("requested_by", &in.RequestedBy, 0, 200)
		now := a.d.Clock()
		expiryChanged := (in.ExpiresAt == nil) != (cur.ExpiresAt == nil) || (in.ExpiresAt != nil && !in.ExpiresAt.Equal(cur.ExpiresAt.Time))
		if expiryChanged && in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
			p.add("expires_at", "must be in the future")
		}
		if err := p.err("The blocklist entry is not valid."); err != nil {
			return err
		}
		diff := auth.Diff(before, snapshot(in))
		if len(diff) > 0 {
			var expires *time.Time
			if in.ExpiresAt != nil {
				expires = &in.ExpiresAt.Time
			}
			if _, err := tx.Exec(ctx, `UPDATE target_blocklist SET reason = $2, requested_by = $3, expires_at = $4 WHERE id = $1`, id, in.Reason, in.RequestedBy, expires); err != nil {
				return err
			}
			// A new expiry changes when the entry is part of the plans, and an
			// entry that had run out is in force again.
			if expiryChanged {
				if out.Effect, err = a.enforceBlock(ctx, tx, r, id, blockEntry{Kind: in.Kind, Value: in.Value}, in.Origin); err != nil {
					return err
				}
				if out.Effect.NodesBumped, err = nodectl.BumpAllPlans(ctx, tx); err != nil {
					return err
				}
				diff["effect"] = out.Effect.details()
			}
			if err := auth.AuditRequest(ctx, tx, r, "blocklist.update", "blocklist", id.String(), diff); err != nil {
				return err
			}
		}
		out.BlocklistEntry, err = a.scanBlock(tx.QueryRow(ctx, blockSelect+` WHERE b.id = $1`, id))
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteBlock(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Blocklist entry")
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var kind, value, origin string
		err := tx.QueryRow(ctx, `DELETE FROM target_blocklist WHERE id = $1 RETURNING kind, value, origin`, id).Scan(&kind, &value, &origin)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Blocklist entry")
		}
		if err != nil {
			return err
		}
		nodes, err := nodectl.BumpAllPlans(ctx, tx)
		if err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "blocklist.delete", "blocklist", id.String(),
			map[string]any{"kind": kind, "value": value, "origin": origin, "nodes_bumped": nodes})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
