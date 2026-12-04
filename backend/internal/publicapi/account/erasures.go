package account

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// erasuresPerHour bounds the erasure requests of one account. Each one
// rewrites parts of the measurement store.
const erasuresPerHour = 10

func (a *API) mountErasures(me *httpx.Router) {
	me.Get("/me/erasures", a.listOwnErasures, httpx.Doc{Summary: "Requests to delete the stored measurements of own nodes, newest first", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: []datarights.MeasurementErasure{}})
	me.Post("/me/nodes/{id}/erase-measurements", a.eraseOwnNode, httpx.Doc{Summary: "Delete the stored measurements of an own node from the measurement store (10 per hour); a request that is still open is returned", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: datarights.MeasurementErasure{}, Status: http.StatusAccepted})
}

func (a *API) listOwnErasures(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	list, err := datarights.ListErasures(r.Context(), a.d.Pool, datarights.ErasureFilter{Owner: &id.UserID, Limit: 200})
	if err != nil {
		return err
	}
	for i := range list {
		list[i] = list[i].ForOwner()
	}
	return httpx.OK(w, list, a.meta())
}

// eraseOwnNode queues the erasure of a node the user owns. A foreign and an
// unknown node are the same 404. Retired nodes stay owned and can still be
// erased.
func (a *API) eraseOwnNode(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	nodeID, err := pathID(r, "Node")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	if d := a.lim.Allow("erase-measurements|"+id.UserID.String(), erasuresPerHour, time.Hour); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	var out datarights.MeasurementErasure
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM nodes WHERE id = $1 AND owner_user_id = $2 FOR UPDATE`, nodeID, id.UserID).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Node")
		}
		if err != nil {
			return err
		}
		out, _, err = datarights.QueueNodeErasure(ctx, tx, nodeID, datarights.OriginOwner, datarights.UserActor(id, httpx.ClientIP(r)), a.d.Clock())
		return err
	})
	if err != nil {
		return err
	}
	return httpx.Data(w, http.StatusAccepted, out.ForOwner(), a.meta(), nil)
}
