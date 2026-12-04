package adminapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/protocol"
)

// NodeCommand is a command the controller queued for a node (pause, resume,
// refresh_plan, emergency_stop, ...). The node fetches the queue with its
// next heartbeat, which empties it.
type NodeCommand struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Reason string `json:"reason"`
}

func (a *API) mountNodeCommands(rt *httpx.Router) {
	route(rt, "GET", "/nodes/{id}/commands", auth.PermNodesRead, a.nodeCommands, httpx.Doc{
		Summary: "Commands queued for a node that it has not fetched yet, oldest first", Tag: tagNodes, Response: []NodeCommand{}})
}

func (a *API) nodeCommands(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Node")
	if err != nil {
		return err
	}
	var raw []byte
	err = pool.QueryRow(r.Context(), `SELECT pending_commands FROM nodes WHERE id = $1`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("Node")
	}
	if err != nil {
		return err
	}
	var queued []protocol.Command
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &queued); err != nil {
			return fmt.Errorf("adminapi: decode pending commands: %w", err)
		}
	}
	out := make([]NodeCommand, 0, len(queued))
	for _, c := range queued {
		out = append(out, NodeCommand{ID: c.ID, Type: string(c.Type), Reason: c.Reason})
	}
	// nodectl keeps at most 32 entries per node, so the queue is always one page.
	total := int64(len(out))
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(32, "", &total))
}
