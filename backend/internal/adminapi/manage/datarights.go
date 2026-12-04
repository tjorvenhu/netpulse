package manage

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

const tagDataRights = "Data rights"

// adminErasuresPerHour bounds the erasures one staff member starts. Each
// one rewrites parts of the measurement store.
const adminErasuresPerHour = 30

// AccountDeletionExecuted is the answer to running a pending deletion now.
type AccountDeletionExecuted struct {
	NodesDetached        int   `json:"nodes_detached"`
	NodesRetired         int   `json:"nodes_retired"`
	OrganizationsDeleted int   `json:"organizations_deleted"`
	EnrollmentsRevoked   int64 `json:"enrollments_revoked"`
	MeasurementErasures  int   `json:"measurement_erasures"`
}

func (a *API) mountDataRights(rt *httpx.Router) {
	route(rt, "GET", "/account-deletions", auth.PermUsersRead, a.listAccountDeletions, httpx.Doc{Summary: "Accounts whose deletion is scheduled, soonest first",
		Tag: tagDataRights, Response: []datarights.PendingDeletion{}})
	route(rt, "POST", "/account-deletions/{id}/cancel", auth.PermUsersWrite, a.cancelAccountDeletion, httpx.Doc{Summary: "Cancel a scheduled account deletion: the paused nodes measure again and the user gets a mail",
		Tag: tagDataRights, Status: http.StatusNoContent})
	route(rt, "POST", "/account-deletions/{id}/execute", auth.PermUsersWrite, a.executeAccountDeletion, httpx.Doc{Summary: "Delete an account with a scheduled deletion now, without waiting for the grace period",
		Tag: tagDataRights, Response: AccountDeletionExecuted{}})
	route(rt, "GET", "/erasures", auth.PermNodesRead, a.listErasures, httpx.Doc{Summary: "Requests to delete stored measurements, newest first",
		Tag: tagDataRights, Query: []string{"kind", "status", "node", "limit", "cursor"}, Response: []datarights.MeasurementErasure{}})
	route(rt, "GET", "/erasures/{id}", auth.PermNodesRead, a.getErasure, httpx.Doc{Summary: "One request to delete stored measurements",
		Tag: tagDataRights, Response: datarights.MeasurementErasure{}})
	route(rt, "POST", "/nodes/{id}/erase-measurements", auth.PermNodesWrite, a.eraseNode, httpx.Doc{Summary: "Delete the stored measurements of a node from every table that carries its ID (30 per hour); a request that is still open is returned",
		Tag: tagDataRights, Response: datarights.MeasurementErasure{}, Status: http.StatusAccepted})
	route(rt, "POST", "/blocklist/{id}/erase-measurements", auth.PermBlocklistWrite, a.eraseBlocklisted, httpx.Doc{Summary: "Delete the stored measurements about the targets a blocklist entry covers, for a network that opted out (30 per hour)",
		Tag: tagDataRights, Response: datarights.MeasurementErasure{}, Status: http.StatusAccepted})
}

func (a *API) listAccountDeletions(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	list, err := datarights.ListPending(r.Context(), pool, 500)
	if err != nil {
		return err
	}
	return httpx.OK(w, list, a.d.Meta())
}

func (a *API) cancelAccountDeletion(w http.ResponseWriter, r *http.Request) error {
	svc, err := a.authSvc()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Account deletion")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var email string
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		cancelled, err := datarights.CancelDeletion(ctx, tx, id, a.d.Clock(), "admin", datarights.UserActor(auth.MustIdentity(r), httpx.ClientIP(r)))
		if err != nil {
			return err
		}
		if !cancelled {
			return httpx.NotFound("Account deletion")
		}
		return tx.QueryRow(ctx, `SELECT email::text FROM users WHERE id = $1`, id).Scan(&email)
	})
	if err != nil {
		return err
	}
	brand := svc.Options().BrandName
	svc.Mail(ctx, auth.Message{To: email, Subject: brand + ": account deletion cancelled",
		Text: "An administrator of " + brand + " cancelled the deletion of your account. The account stays and the nodes that were paused for the deletion measure again.\n\n" +
			"If you still want the account deleted, sign in and request it again, or reply to the operators of the installation.\n"})
	return httpx.NoContent(w)
}

func (a *API) executeAccountDeletion(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Account deletion")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var res datarights.Deleted
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var pending bool
		err := tx.QueryRow(ctx, `SELECT deletion_scheduled_at IS NOT NULL FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&pending)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !pending) {
			return httpx.NotFound("Account deletion")
		}
		if err != nil {
			return err
		}
		res, err = datarights.DeleteAccount(ctx, tx, id, a.d.Clock(), false, "admin", datarights.UserActor(auth.MustIdentity(r), httpx.ClientIP(r)))
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, AccountDeletionExecuted{NodesDetached: res.NodesDetached, NodesRetired: res.NodesRetired,
		OrganizationsDeleted: res.Organizations, EnrollmentsRevoked: res.Enrollments, MeasurementErasures: res.Erasures}, a.d.Meta())
}

func (a *API) listErasures(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	f := datarights.ErasureFilter{Limit: limit + 1, Status: q.Enums("status", datarights.StatusPending, datarights.StatusRunning, datarights.StatusDone, datarights.StatusFailed),
		NodeID: q.UUID("node")}
	f.Kind = q.Enum("kind", "", datarights.KindNode, datarights.KindNetwork)
	if err := q.Err(); err != nil {
		return err
	}
	if cursor != "" {
		var at time.Time
		var id uuid.UUID
		if err := httpx.DecodeCursor(cursor, &at, &id); err != nil {
			return err
		}
		f.BeforeAt, f.BeforeID = &at, id
	}
	list, err := datarights.ListErasures(r.Context(), pool, f)
	if err != nil {
		return err
	}
	next := ""
	if len(list) > limit {
		list = list[:limit]
		last := list[limit-1]
		next = httpx.EncodeCursor(last.CreatedAt.Time, uuid.MustParse(last.ID))
	}
	return httpx.List(w, list, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getErasure(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Erasure")
	if err != nil {
		return err
	}
	e, err := datarights.GetErasure(r.Context(), pool, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, e, a.d.Meta())
}

// eraseLimit counts the erasures a staff member starts.
func (a *API) eraseLimit(r *http.Request) error {
	if a.d.Auth == nil {
		return nil
	}
	if d := a.d.Auth.Limiter().Allow("admin-erase|"+auth.MustIdentity(r).UserID.String(), adminErasuresPerHour, time.Hour); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	return nil
}

func (a *API) eraseNode(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Node")
	if err != nil {
		return err
	}
	if err := a.eraseLimit(r); err != nil {
		return err
	}
	return a.queued(w, r, func(ctx context.Context, tx pgx.Tx, actor datarights.Actor) (datarights.MeasurementErasure, error) {
		e, _, err := datarights.QueueNodeErasure(ctx, tx, id, datarights.OriginAdmin, actor, a.d.Clock())
		return e, err
	})
}

// eraseBlocklisted queues the erasure for a blocklist entry. Its origin is
// opt_out when the entry was an opt-out, admin otherwise.
func (a *API) eraseBlocklisted(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Blocklist entry")
	if err != nil {
		return err
	}
	if err := a.eraseLimit(r); err != nil {
		return err
	}
	return a.queued(w, r, func(ctx context.Context, tx pgx.Tx, actor datarights.Actor) (datarights.MeasurementErasure, error) {
		ref := datarights.BlocklistRef{ID: id}
		var origin string
		err := tx.QueryRow(ctx, `SELECT kind, value, origin FROM target_blocklist WHERE id = $1`, id).Scan(&ref.Kind, &ref.Value, &origin)
		if errors.Is(err, pgx.ErrNoRows) {
			return datarights.MeasurementErasure{}, httpx.NotFound("Blocklist entry")
		}
		if err != nil {
			return datarights.MeasurementErasure{}, err
		}
		o := datarights.OriginAdmin
		if origin == "opt_out" {
			o = datarights.OriginOptOut
		}
		e, _, err := datarights.QueueNetworkErasure(ctx, tx, ref, o, actor, a.d.Clock())
		return e, err
	})
}

func (a *API) queued(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tx pgx.Tx, actor datarights.Actor) (datarights.MeasurementErasure, error)) error {
	ctx := r.Context()
	actor := datarights.UserActor(auth.MustIdentity(r), httpx.ClientIP(r))
	var out datarights.MeasurementErasure
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = fn(ctx, tx, actor)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.Data(w, http.StatusAccepted, out, a.d.Meta(), nil)
}
