package adminapi

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// NodeNetworkObservation is one row of the address history of a node
// (node_networks). Personal data: kept 90 days, cleared when the node is
// deleted by its owner (docs/privacy.md).
type NodeNetworkObservation struct {
	ID          string        `json:"id"`
	ObservedAt  contract.Time `json:"observed_at"`
	IPVersion   int           `json:"ip_version"`
	IP          string        `json:"ip"`
	Prefix      *string       `json:"prefix"`
	ASN         *int64        `json:"asn"`
	ASName      string        `json:"as_name"`
	ISP         string        `json:"isp"`
	NetworkType string        `json:"network_type"`
	Source      string        `json:"source"`
}

// NodeLocationObservation is one row of the location history of a node
// (node_locations). Kept 400 days, the newest row of a node always.
type NodeLocationObservation struct {
	ID         string        `json:"id"`
	ObservedAt contract.Time `json:"observed_at"`
	Country    *string       `json:"country"`
	Continent  *string       `json:"continent"`
	RegionCode string        `json:"region_code"`
	RegionName string        `json:"region_name"`
	City       string        `json:"city"`
	Latitude   *float64      `json:"latitude"`
	Longitude  *float64      `json:"longitude"`
	AccuracyKm *int          `json:"accuracy_km"`
	Confidence float64       `json:"confidence"`
	Source     string        `json:"source"`
	Timezone   string        `json:"timezone"`
}

func (a *API) mountNodeHistory(rt *httpx.Router) {
	route(rt, "GET", "/nodes/{id}/networks", auth.PermNodesRead, a.nodeNetworks, httpx.Doc{Summary: "Address history of a node, newest first",
		Tag: tagNodes, Query: []string{"limit", "cursor"}, Response: []NodeNetworkObservation{}})
	route(rt, "GET", "/nodes/{id}/locations", auth.PermNodesRead, a.nodeLocations, httpx.Doc{Summary: "Location history of a node, newest first",
		Tag: tagNodes, Query: []string{"limit", "cursor"}, Response: []NodeLocationObservation{}})
}

func (a *API) nodeNetworks(w http.ResponseWriter, r *http.Request) error {
	var (
		row    NodeNetworkObservation
		ip     string
		prefix *string
	)
	return a.nodeHistory(w, r, `SELECT h.id, h.observed_at, h.ip_version, host(h.ip), h.prefix::text, h.asn, h.as_name, h.isp, h.network_type, h.source
		FROM node_networks h`,
		[]any{&row.IPVersion, &ip, &prefix, &row.ASN, &row.ASName, &row.ISP, &row.NetworkType, &row.Source},
		func(id uuid.UUID, at time.Time) any {
			out := row
			out.ID, out.ObservedAt, out.IP, out.Prefix = id.String(), contract.T(at), ip, prefix
			row, prefix = NodeNetworkObservation{}, nil
			return out
		})
}

func (a *API) nodeLocations(w http.ResponseWriter, r *http.Request) error {
	var (
		row        NodeLocationObservation
		confidence float32
	)
	return a.nodeHistory(w, r, `SELECT h.id, h.observed_at, h.country, h.continent, h.region_code, h.region_name, h.city,
			h.latitude, h.longitude, h.accuracy_km, h.confidence, h.source, h.timezone
		FROM node_locations h`,
		[]any{&row.Country, &row.Continent, &row.RegionCode, &row.RegionName, &row.City, &row.Latitude, &row.Longitude, &row.AccuracyKm,
			&confidence, &row.Source, &row.Timezone},
		func(id uuid.UUID, at time.Time) any {
			out := row
			out.ID, out.ObservedAt, out.Confidence = id.String(), contract.T(at), float64(confidence)
			row = NodeLocationObservation{}
			return out
		})
}

// nodeHistory serves a history table of a node with the alias h, newest
// first, paged by (observed_at, id). The query selects id and observed_at
// first, then the columns scanned into dest; emit builds a row from them.
func (a *API) nodeHistory(w http.ResponseWriter, r *http.Request, query string, dest []any, emit func(uuid.UUID, time.Time) any) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	if err := q.Err(); err != nil {
		return err
	}
	node, err := requireNode(r.Context(), pool, r)
	if err != nil {
		return err
	}
	c := &conds{}
	c.add("h.node_id = ?", node)
	if cursor != "" {
		var at, last string
		if err := httpx.DecodeCursor(cursor, &at, &last); err != nil {
			return err
		}
		c.add("(h.observed_at, h.id) < (?::timestamptz, ?::uuid)", at, last)
	}
	rows, err := pool.Query(r.Context(), query+c.where()+` ORDER BY h.observed_at DESC, h.id DESC LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	var (
		id      uuid.UUID
		at      time.Time
		next    string
		lastAt  time.Time
		lastRow uuid.UUID
	)
	out := make([]any, 0, limit)
	if _, err := pgx.ForEachRow(rows, append([]any{&id, &at}, dest...), func() error {
		if len(out) == limit {
			next = httpx.EncodeCursor(lastAt.UTC().Format(cursorTime), lastRow.String())
			return nil
		}
		out = append(out, emit(id, at))
		lastAt, lastRow = at, id
		return nil
	}); err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
