package manage

import (
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagLogs = "Logs"

// LogEntry is an audit log row or a node event.
type LogEntry struct {
	ID       string          `json:"id"`
	At       contract.Time   `json:"at"`
	Source   string          `json:"source"`   // audit, node
	Severity string          `json:"severity"` // info, warning, critical. Audit rows are info.
	Kind     string          `json:"kind"`     // audit action, or node event kind
	Message  string          `json:"message"`
	Actor    string          `json:"actor"`
	NodeID   *string         `json:"node_id"`
	NodeName *string         `json:"node_name"`
	Details  contract.Object `json:"details"`
}

// Logs is the answer of GET /logs.
type Logs struct {
	Entries []LogEntry `json:"entries"`
	// Notes say what this view does not contain.
	Notes []string `json:"notes"`
}

var logNotes = []string{
	"This view merges the audit log and node events. Application logs of the server processes are not available through the API: read them where the deployment collects them.",
}

func (a *API) mountLogs(rt *httpx.Router) {
	route(rt, "GET", "/logs", auth.PermSystemRead, a.logs, httpx.Doc{Summary: "Recent audit log entries and node events, newest first",
		Tag: tagLogs, Query: []string{"source", "severity", "node", "from", "to", "limit", "cursor"}, Response: Logs{}})
}

func (a *API) logs(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	sources := q.Enums("source", "audit", "node")
	sevs := q.Enums("severity", "info", "warning", "critical")
	node := q.UUID("node")
	from, to := q.Time("from"), q.Time("to")
	if err := q.Err(); err != nil {
		return err
	}
	var curAt *time.Time
	var curID *uuid.UUID
	if cursor != "" {
		var at time.Time
		var id uuid.UUID
		if err := httpx.DecodeCursor(cursor, &at, &id); err != nil {
			return err
		}
		curAt, curID = &at, &id
	}
	wantAudit := (len(sources) == 0 || slices.Contains(sources, "audit")) && (len(sevs) == 0 || slices.Contains(sevs, "info"))
	wantNode := len(sources) == 0 || slices.Contains(sources, "node")
	var nodeText *string
	if node != nil {
		s := node.String()
		nodeText = &s
	}
	// Each side is cut to one page by its own index (audit_logs_at_idx,
	// node_events_at_idx) before the merge, so the cost does not grow with
	// the tables.
	rows, err := pool.Query(r.Context(), `
		(SELECT l.id, l.at, 'audit', 'info', l.action, l.entity_type || ' ' || l.entity_id, l.actor_label,
			CASE WHEN l.entity_type = 'node' THEN l.entity_id END, NULL::text, l.details
		 FROM audit_logs l
		 WHERE $1 AND ($3::text IS NULL OR (l.entity_type = 'node' AND l.entity_id = $3))
		   AND ($5::timestamptz IS NULL OR l.at >= $5) AND ($6::timestamptz IS NULL OR l.at < $6)
		   AND ($7::timestamptz IS NULL OR (l.at, l.id) < ($7, $8::uuid))
		 ORDER BY l.at DESC, l.id DESC LIMIT $9)
		UNION ALL
		(SELECT e.id, e.at, 'node', e.severity, e.kind, e.message, COALESCE(u.email::text, ''), e.node_id::text, n.name, e.details
		 FROM node_events e JOIN nodes n ON n.id = e.node_id LEFT JOIN users u ON u.id = e.actor_user_id
		 WHERE $2 AND ($3::text IS NULL OR e.node_id = $3::uuid) AND (cardinality($4::text[]) = 0 OR e.severity = ANY($4))
		   AND ($5::timestamptz IS NULL OR e.at >= $5) AND ($6::timestamptz IS NULL OR e.at < $6)
		   AND ($7::timestamptz IS NULL OR (e.at, e.id) < ($7, $8::uuid))
		 ORDER BY e.at DESC, e.id DESC LIMIT $9)
		ORDER BY 2 DESC, 1 DESC LIMIT $9`,
		wantAudit, wantNode, nodeText, append([]string{}, sevs...), from, to, curAt, curID, limit+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := Logs{Entries: []LogEntry{}, Notes: logNotes}
	for rows.Next() {
		var e LogEntry
		var id uuid.UUID
		if err := rows.Scan(&id, &e.At, &e.Source, &e.Severity, &e.Kind, &e.Message, &e.Actor, &e.NodeID, &e.NodeName, &e.Details); err != nil {
			return err
		}
		e.ID = id.String()
		out.Entries = append(out.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out.Entries) > limit {
		out.Entries = out.Entries[:limit]
		last := out.Entries[limit-1]
		next = httpx.EncodeCursor(last.At.Time, last.ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
