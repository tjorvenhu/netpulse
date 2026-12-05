package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/rules"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/geo"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	bulkMaxNodes = 500
	// A node that sent a heartbeat within this time is put back as online
	// when it leaves maintenance, quarantine or pending, otherwise as
	// offline. The next heartbeat corrects it either way.
	backOnlineWithin = 3 * time.Minute
	// A diagnostic job that the node did not pick up within this time is
	// worthless: the situation it was meant to look at has passed.
	diagnosticValidity = 10 * time.Minute
	diagnosticPriority = 80
)

// NodeActionRequest is the body of POST /nodes/{id}/actions: the union
// NodeAction of types.ts. Which fields are read depends on Action.
type NodeActionRequest struct {
	Action      string   `json:"action"`
	DisplayName *string  `json:"display_name,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	Enabled     *bool    `json:"enabled,omitempty"`
	Country     string   `json:"country,omitempty"`
	City        string   `json:"city,omitempty"`
	Latitude    *float64 `json:"latitude,omitempty"`
	Longitude   *float64 `json:"longitude,omitempty"`
	// CityID is a GeoNames id from GET /geo/cities. With it, set_location
	// takes country, city, region and coordinates from the gazetteer and
	// ignores the other location fields.
	CityID *int64 `json:"city_id,omitempty"`
	Role   string `json:"role,omitempty"`
	// Ownership is the new ownership of set_ownership: platform or
	// community. Enterprise nodes belong to an organization and are moved
	// by their token, not by this action.
	Ownership       string `json:"ownership,omitempty"`
	MeasurementType string `json:"measurement_type,omitempty"`
	TargetID        string `json:"target_id,omitempty"`

	// regionName is the first-level subdivision of the gazetteer entry.
	regionName string
}

// NodeActionResult is the answer to a node action: the node as it is now
// and, for a diagnostic, the ID of the queued job.
type NodeActionResult struct {
	Node  contract.AdminNode `json:"node"`
	JobID *string            `json:"job_id"`
}

// NodeBulkRequest is the body of POST /nodes/bulk.
type NodeBulkRequest struct {
	IDs    []string          `json:"ids"`
	Action NodeActionRequest `json:"action"`
}

// NodeBulkResult is the answer to a bulk action. The action applied to all
// nodes or to none.
type NodeBulkResult struct {
	Action  string   `json:"action"`
	Applied int      `json:"applied"`
	NodeIDs []string `json:"node_ids"`
}

func (a *API) mountNodeActions(rt *httpx.Router) {
	route(rt, "POST", "/nodes/{id}/actions", auth.PermNodesWrite, a.nodeAction, httpx.Doc{Summary: "Run an action on a node (rename, pause, quarantine, approve, revoke, diagnostic, ...)",
		Tag: tagNodes, Body: NodeActionRequest{}, Response: NodeActionResult{}})
	route(rt, "POST", "/nodes/bulk", auth.PermNodesWrite, a.nodeBulk, httpx.Doc{Summary: "Run one action on up to 500 nodes in one transaction",
		Tag: tagNodes, Body: NodeBulkRequest{}, Response: NodeBulkResult{}})
}

// actionDef describes one action: which states allow it and what it does.
type actionDef struct {
	// bulk: allowed in POST /nodes/bulk.
	bulk bool
	// bump: the action changes what the node may measure.
	bump bool
	// regroup: the action changes a field that rules of dynamic groups read.
	regroup  bool
	severity string
	// allowed returns "" or why the node cannot take the action now.
	allowed func(n *nodeState, in *NodeActionRequest) string
	message func(in *NodeActionRequest) string
}

func statusIn(n *nodeState, statuses ...protocol.NodeStatus) bool {
	for _, s := range statuses {
		if n.Status == string(s) {
			return true
		}
	}
	return false
}

func always(*nodeState, *NodeActionRequest) string { return "" }

func withReason(text string) func(in *NodeActionRequest) string {
	return func(in *NodeActionRequest) string {
		if in.Reason == "" {
			return text + "."
		}
		return text + ": " + in.Reason
	}
}

var nodeActions = map[string]actionDef{
	"rename":   {severity: "info", allowed: always, message: func(in *NodeActionRequest) string { return "Display name changed by an operator." }},
	"set_tags": {bulk: true, bump: true, regroup: true, severity: "info", allowed: always, message: func(*NodeActionRequest) string { return "Tags changed by an operator." }},
	"pause": {bulk: true, bump: true, severity: "info", message: withReason("Paused by an operator"), allowed: func(n *nodeState, _ *NodeActionRequest) string {
		if n.Paused {
			return "is already paused"
		}
		return ""
	}},
	"resume": {bulk: true, bump: true, severity: "info", message: withReason("Resumed by an operator"), allowed: func(n *nodeState, _ *NodeActionRequest) string {
		if !n.Paused {
			return "is not paused"
		}
		return ""
	}},
	"maintenance": {bulk: true, bump: true, severity: "info",
		message: func(in *NodeActionRequest) string {
			if *in.Enabled {
				return "Maintenance started by an operator."
			}
			return "Maintenance ended by an operator."
		},
		allowed: func(n *nodeState, in *NodeActionRequest) string {
			switch {
			case *in.Enabled && statusIn(n, protocol.NodeMaintenance):
				return "is already in maintenance"
			case *in.Enabled && !statusIn(n, protocol.NodeOnline, protocol.NodeDegraded, protocol.NodeOffline, protocol.NodeUpdating):
				return "is " + n.Status + " and cannot enter maintenance"
			case !*in.Enabled && !statusIn(n, protocol.NodeMaintenance):
				return "is not in maintenance"
			}
			return ""
		}},
	"quarantine": {bulk: true, bump: true, regroup: true, severity: "warning", message: withReason("Quarantined by an operator"), allowed: func(n *nodeState, _ *NodeActionRequest) string {
		if statusIn(n, protocol.NodeQuarantined) {
			return "is already quarantined"
		}
		return ""
	}},
	"release_quarantine": {bulk: true, bump: true, regroup: true, severity: "info", message: withReason("Released from quarantine by an operator"), allowed: func(n *nodeState, _ *NodeActionRequest) string {
		if !statusIn(n, protocol.NodeQuarantined) {
			return "is not quarantined"
		}
		return ""
	}},
	"approve": {bulk: true, bump: true, regroup: true, severity: "info", message: withReason("Approved by an operator"), allowed: func(n *nodeState, _ *NodeActionRequest) string {
		if !statusIn(n, protocol.NodePending) {
			return "is " + n.Status + ", only a pending node can be approved"
		}
		return ""
	}},
	"revoke":       {bulk: true, bump: true, regroup: true, severity: "critical", allowed: always, message: withReason("Revoked by an operator")},
	"retire":       {bulk: true, bump: true, severity: "warning", allowed: always, message: withReason("Retired by an operator")},
	"refresh_plan": {bulk: true, bump: true, severity: "info", allowed: always, message: withReason("Plan refresh requested by an operator")},
	"set_location": {bump: true, regroup: true, severity: "info", allowed: always, message: func(*NodeActionRequest) string { return "Location corrected by an operator." }},
	"set_role":     {bulk: true, bump: true, regroup: true, severity: "info", allowed: always, message: func(in *NodeActionRequest) string { return "Role set to " + in.Role + " by an operator." }},
	"set_ownership": {bulk: true, bump: true, regroup: true, severity: "warning", message: func(in *NodeActionRequest) string { return "Ownership set to " + in.Ownership + " by an operator." },
		allowed: func(n *nodeState, in *NodeActionRequest) string {
			switch {
			case n.Ownership == "enterprise":
				return "belongs to an organization, its ownership is not changed here"
			case n.Ownership == in.Ownership:
				return "is already " + in.Ownership
			}
			return ""
		}},
	"diagnostic": {severity: "info", message: func(in *NodeActionRequest) string {
		return "Diagnostic " + in.MeasurementType + " measurement queued by an operator."
	},
		allowed: func(n *nodeState, _ *NodeActionRequest) string {
			switch {
			case !statusIn(n, protocol.NodeOnline, protocol.NodeDegraded):
				return "is " + n.Status + " and cannot run a job now"
			case n.Paused:
				return "is paused and cannot run a job now"
			}
			return ""
		}},
}

func actionNames() string {
	names := make([]string, 0, len(nodeActions))
	for n := range nodeActions {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// normalize checks the fields the action reads and brings them into their
// stored form.
func (in *NodeActionRequest) normalize() error {
	if _, ok := nodeActions[in.Action]; !ok {
		return httpx.Validation("The action is not known.", httpx.Field("action", "must be one of: "+actionNames()))
	}
	missing := func(field string) error {
		return httpx.Validation("The action "+in.Action+" needs "+field+".", httpx.Field(field, "is required for "+in.Action))
	}
	var err error
	switch in.Action {
	case "rename":
		if in.DisplayName == nil {
			return missing("display_name")
		}
		name, err := cleanText("display_name", *in.DisplayName, 0, 80)
		if err != nil {
			return err
		}
		in.DisplayName = &name
	case "set_tags":
		if in.Tags == nil {
			return missing("tags")
		}
		if in.Tags, err = cleanTags("tags", in.Tags); err != nil {
			return err
		}
	case "quarantine", "revoke":
		if in.Reason, err = cleanText("reason", in.Reason, 1, 200); err != nil {
			return httpx.Validation("The action "+in.Action+" needs a reason.", httpx.Field("reason", "must have 1 to 200 characters on one line"))
		}
	case "pause", "resume", "release_quarantine", "approve", "retire", "refresh_plan":
		if in.Reason, err = cleanText("reason", in.Reason, 0, 200); err != nil {
			return err
		}
	case "maintenance":
		if in.Enabled == nil {
			return missing("enabled")
		}
	case "set_location":
		if in.CityID != nil {
			c, ok := geo.CityByID(*in.CityID)
			if !ok {
				return httpx.Validation("The city is not known.", httpx.Field("city_id", "must be the id of a place from GET /geo/cities"))
			}
			lat, lon := c.Latitude, c.Longitude
			in.Country, in.City, in.Latitude, in.Longitude, in.regionName = c.Country, c.Name, &lat, &lon, c.Admin1
			return nil
		}
		if in.Latitude == nil {
			return missing("latitude")
		}
		if in.Longitude == nil {
			return missing("longitude")
		}
		in.Country = strings.ToUpper(strings.TrimSpace(in.Country))
		if len(in.Country) != 2 || in.Country[0] < 'A' || in.Country[0] > 'Z' || in.Country[1] < 'A' || in.Country[1] > 'Z' {
			return httpx.Validation("The country is not valid.", httpx.Field("country", "must be an ISO 3166-1 alpha-2 country code"))
		}
		if in.City, err = cleanText("city", in.City, 0, 100); err != nil {
			return err
		}
		if *in.Latitude < -90 || *in.Latitude > 90 {
			return httpx.Validation("The latitude is not valid.", httpx.Field("latitude", "must be between -90 and 90"))
		}
		if *in.Longitude < -180 || *in.Longitude > 180 {
			return httpx.Validation("The longitude is not valid.", httpx.Field("longitude", "must be between -180 and 180"))
		}
	case "set_role":
		if in.Role != "probe" && in.Role != "anchor" {
			return httpx.Validation("The role is not valid.", httpx.Field("role", "must be probe or anchor"))
		}
	case "set_ownership":
		if in.Ownership != "platform" && in.Ownership != "community" {
			return httpx.Validation("The ownership is not valid.", httpx.Field("ownership", "must be platform or community"))
		}
	case "diagnostic":
		known := false
		for _, t := range protocol.AllTypes {
			known = known || string(t) == in.MeasurementType
		}
		if !known {
			return httpx.Validation("The measurement type is not valid.", httpx.Field("measurement_type", "must be a measurement type of the protocol"))
		}
		if _, err := uuid.Parse(in.TargetID); err != nil {
			return httpx.Validation("The target is not valid.", httpx.Field("target_id", "must be a UUID"))
		}
	}
	return nil
}

// nodeState is what the actions read of a node and what the audit diff shows.
type nodeState struct {
	ID           uuid.UUID `json:"-"`
	Name         string    `json:"-"`
	DisplayName  string    `json:"display_name"`
	Status       string    `json:"status"`
	StatusReason string    `json:"status_reason"`
	Paused       bool      `json:"paused"`
	PausedReason string    `json:"paused_reason"`
	Tags         []string  `json:"tags"`
	Role         string    `json:"role"`
	Ownership    string    `json:"ownership"`
	OwnerUserID  *string   `json:"owner_user_id"`
	TrustLevel   string    `json:"trust_level"`
	Country      *string   `json:"country"`
	City         string    `json:"city"`
	Latitude     *float64  `json:"latitude"`
	Longitude    *float64  `json:"longitude"`

	capabilities, localLimits []byte
	heartbeatFresh            bool
}

func (n *nodeState) fields() map[string]any {
	b, _ := json.Marshal(n)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return out
}

// loadNodeStates reads the nodes in ID order, locking them when lock is set.
// The fixed order keeps two bulk actions from deadlocking.
func loadNodeStates(ctx context.Context, q auth.Querier, ids []uuid.UUID, lock bool) (map[uuid.UUID]*nodeState, error) {
	sql := `SELECT id, name, display_name, status, status_reason, paused, paused_reason, tags, role, ownership, owner_user_id::text, trust_level, country::text, city,
		latitude, longitude, capabilities, local_limits, COALESCE(last_heartbeat_at > now() - make_interval(secs => $2), false)
		FROM nodes WHERE id = ANY($1) ORDER BY id`
	if lock {
		sql += " FOR UPDATE"
	}
	rows, err := q.Query(ctx, sql, ids, backOnlineWithin.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[uuid.UUID]*nodeState, len(ids))
	for rows.Next() {
		n := &nodeState{}
		if err := rows.Scan(&n.ID, &n.Name, &n.DisplayName, &n.Status, &n.StatusReason, &n.Paused, &n.PausedReason, &n.Tags, &n.Role, &n.Ownership, &n.OwnerUserID, &n.TrustLevel,
			&n.Country, &n.City, &n.Latitude, &n.Longitude, &n.capabilities, &n.localLimits, &n.heartbeatFresh); err != nil {
			return nil, err
		}
		out[n.ID] = n
	}
	return out, rows.Err()
}

// runNodeAction applies one action to the nodes in the transaction: checks
// every node, changes them together, then writes one node event and one
// audit row per node. It fails as a whole when one node cannot take the
// action.
func (a *API) runNodeAction(ctx context.Context, tx pgx.Tx, r *http.Request, in *NodeActionRequest, ids []uuid.UUID, bulk bool) (jobID *uuid.UUID, err error) {
	def := nodeActions[in.Action]
	before, err := loadNodeStates(ctx, tx, ids, true)
	if err != nil {
		return nil, err
	}
	var missing, refused []string
	for _, id := range ids {
		n := before[id]
		switch {
		case n == nil:
			missing = append(missing, id.String())
		case statusIn(n, protocol.NodeRevoked, protocol.NodeRetired):
			refused = append(refused, n.Name+" is "+n.Status+" and takes no more actions")
		default:
			if why := def.allowed(n, in); why != "" {
				refused = append(refused, n.Name+" "+why)
			}
		}
	}
	if len(missing) > 0 {
		if !bulk {
			return nil, httpx.NotFound("Node")
		}
		return nil, httpx.Validation("Some nodes do not exist: "+shortList(missing)+".", httpx.Field("ids", "contains unknown nodes"))
	}
	if len(refused) > 0 {
		return nil, httpx.Conflict("The action " + in.Action + " is not possible: " + shortList(refused) + ".")
	}

	actor := auth.MustIdentity(r).UserID
	details := map[string]any{"action": in.Action}
	if in.Reason != "" {
		details["reason"] = in.Reason
	}
	if in.Action == "set_location" && in.CityID != nil {
		details["city_id"] = *in.CityID
	}
	fresh, stale := []uuid.UUID{}, []uuid.UUID{}
	for _, id := range ids {
		if before[id].heartbeatFresh {
			fresh = append(fresh, id)
		} else {
			stale = append(stale, id)
		}
	}
	// backToService puts nodes back under the status their heartbeat implies.
	backToService := func(reason string) error {
		if err := nodectl.SetStatus(ctx, tx, protocol.NodeOnline, reason, fresh...); err != nil {
			return err
		}
		return nodectl.SetStatus(ctx, tx, protocol.NodeOffline, reason, stale...)
	}

	switch in.Action {
	case "rename":
		_, err = tx.Exec(ctx, `UPDATE nodes SET display_name = $2, updated_at = now() WHERE id = ANY($1)`, ids, *in.DisplayName)
	case "set_tags":
		_, err = tx.Exec(ctx, `UPDATE nodes SET tags = $2, updated_at = now() WHERE id = ANY($1)`, ids, in.Tags)
	case "pause":
		err = nodectl.Pause(ctx, tx, true, in.Reason, ids...)
	case "resume":
		err = nodectl.Pause(ctx, tx, false, "", ids...)
	case "maintenance":
		if *in.Enabled {
			err = nodectl.SetStatus(ctx, tx, protocol.NodeMaintenance, "Maintenance set by an operator", ids...)
		} else {
			err = backToService("")
		}
	case "quarantine":
		err = nodectl.SetStatus(ctx, tx, protocol.NodeQuarantined, in.Reason, ids...)
	case "release_quarantine":
		if err = backToService(in.Reason); err == nil {
			// The trust engine decides when the node is fully trusted again.
			_, err = tx.Exec(ctx, `UPDATE nodes SET trust_level = 'reduced' WHERE id = ANY($1) AND trust_level = 'quarantined'`, ids)
		}
	case "approve":
		if err = backToService(in.Reason); err == nil {
			_, err = tx.Exec(ctx, `UPDATE nodes SET approved_at = now(),
				trust_level = CASE WHEN trust_level = 'pending' THEN 'reduced' ELSE trust_level END WHERE id = ANY($1)`, ids)
		}
	case "revoke":
		err = nodectl.SetStatus(ctx, tx, protocol.NodeRevoked, in.Reason, ids...)
	case "retire":
		reason := in.Reason
		if reason == "" {
			reason = "Retired by an operator"
		}
		err = nodectl.SetStatus(ctx, tx, protocol.NodeRetired, reason, ids...)
	case "refresh_plan":
		reason := in.Reason
		if reason == "" {
			reason = "Requested by an operator"
		}
		if _, err = nodectl.QueueCommand(ctx, tx, protocol.CmdRefreshPlan, reason, ids...); err == nil {
			_, err = nodectl.BumpPlan(ctx, tx, ids...)
		}
	case "set_location":
		err = setNodeLocation(ctx, tx, in, ids)
	case "set_role":
		_, err = tx.Exec(ctx, `UPDATE nodes SET role = $2, updated_at = now() WHERE id = ANY($1)`, ids, in.Role)
	case "set_ownership":
		// A platform node has no community owner: the owner would otherwise
		// keep seeing it under "my nodes" and could rename or remove it. The
		// previous owner stays in the audit diff.
		_, err = tx.Exec(ctx, `UPDATE nodes SET ownership = $2,
			owner_user_id = CASE WHEN $2 = 'platform' THEN NULL ELSE owner_user_id END, updated_at = now() WHERE id = ANY($1)`, ids, in.Ownership)
	case "diagnostic":
		var id uuid.UUID
		if id, err = a.queueDiagnostic(ctx, tx, in, before[ids[0]], actor); err == nil {
			jobID = &id
			details["job_id"], details["measurement_type"], details["target_id"] = id.String(), in.MeasurementType, in.TargetID
		}
	}
	if err != nil {
		return nil, err
	}
	// The nodectl helpers bump the plan version themselves; the plain
	// updates above do not.
	switch in.Action {
	case "set_tags", "set_location", "set_role", "set_ownership":
		if _, err := nodectl.BumpPlan(ctx, tx, ids...); err != nil {
			return nil, err
		}
	}
	if def.regroup {
		if _, err := rules.RematerializeNodes(ctx, tx, ids...); err != nil {
			return nil, err
		}
	}

	after, err := loadNodeStates(ctx, tx, ids, false)
	if err != nil {
		return nil, err
	}
	if bulk {
		details["bulk"] = len(ids)
	}
	for _, id := range ids {
		d := map[string]any{"changes": auth.Diff(before[id].fields(), after[id].fields())}
		for k, v := range details {
			d[k] = v
		}
		if err := nodectl.Event(ctx, tx, id, "admin_action", def.severity, def.message(in), d, &actor); err != nil {
			return nil, err
		}
		if err := auth.AuditRequest(ctx, tx, r, "node."+in.Action, "node", id.String(), d); err != nil {
			return nil, err
		}
	}
	return jobID, nil
}

func shortList(items []string) string {
	const max = 5
	if len(items) <= max {
		return strings.Join(items, "; ")
	}
	return strings.Join(items[:max], "; ") + "; and " + strconv.Itoa(len(items)-max) + " more"
}

// setNodeLocation stores an operator correction of the location. The region
// name comes from the gazetteer when the city was picked from it, otherwise
// the old region is cleared. The continent comes from the country table, and
// for a code it does not know from what the registry knows about the country.
func setNodeLocation(ctx context.Context, tx pgx.Tx, in *NodeActionRequest, ids []uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE nodes n SET country = $2, city = $3, latitude = $4, longitude = $5, region_code = '', region_name = $6,
			continent = COALESCE(NULLIF($7, ''), (SELECT o.continent FROM nodes o WHERE o.country = $2 AND o.continent IS NOT NULL LIMIT 1),
				(SELECT t.continent FROM targets t WHERE t.country = $2 AND t.continent IS NOT NULL LIMIT 1)),
			location_override = true, geo_source = 'operator', geo_confidence = 1, geo_accuracy_km = NULL, geo_updated_at = now(), updated_at = now()
		WHERE n.id = ANY($1)`, ids, in.Country, in.City, *in.Latitude, *in.Longitude, in.regionName, geo.ContinentOf(in.Country)); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.Exec(ctx, `INSERT INTO node_locations (id, node_id, country, continent, city, latitude, longitude, confidence, source, timezone)
			SELECT $1, n.id, n.country, n.continent, n.city, n.latitude, n.longitude, 1, 'operator', n.timezone FROM nodes n WHERE n.id = $2`,
			uuid.Must(uuid.NewV7()), id); err != nil {
			return err
		}
	}
	return nil
}

// queueDiagnostic inserts one measurement job for the node. It is plain data
// access: the agent API leases the job to the node with its next plan.
func (a *API) queueDiagnostic(ctx context.Context, tx pgx.Tx, in *NodeActionRequest, n *nodeState, actor uuid.UUID) (uuid.UUID, error) {
	mtype := protocol.MeasurementType(in.MeasurementType)
	targetID := uuid.MustParse(in.TargetID)
	var (
		name, host, status string
		enabled, anchor    bool
		merged             *uuid.UUID
		asn                *int64
		ipVersion          int
		protocols          []string
		ports              []int32
		config             []byte
	)
	err := tx.QueryRow(ctx, `SELECT name, host, status, enabled, is_anchor, merged_into, asn, ip_version, protocols, ports, measurement_config
		FROM targets WHERE id = $1`, targetID).Scan(&name, &host, &status, &enabled, &anchor, &merged, &asn, &ipVersion, &protocols, &ports, &config)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, httpx.Validation("The target does not exist.", httpx.Field("target_id", "must be a target of the registry"))
	}
	if err != nil {
		return uuid.Nil, err
	}
	refuse := func(msg string) (uuid.UUID, error) {
		return uuid.Nil, httpx.Conflict("The diagnostic is not possible: " + msg)
	}
	if status != "approved" || !enabled || merged != nil {
		return refuse("the target " + name + " is not approved and enabled.")
	}
	blocked, err := targetBlocked(ctx, tx, host, asn)
	if err != nil {
		return uuid.Nil, err
	}
	if blocked != "" {
		return refuse("the target " + name + " is on the blocklist (" + blocked + ").")
	}
	has := func(list []string) bool {
		for _, v := range list {
			if v == in.MeasurementType {
				return true
			}
		}
		return false
	}
	if !has(protocols) {
		return refuse("the target " + name + " may not be measured with " + in.MeasurementType + ".")
	}
	var caps struct {
		Types []string `json:"types"`
	}
	var limits struct {
		AllowedTypes []string `json:"allowed_types"`
	}
	_ = json.Unmarshal(n.capabilities, &caps)
	_ = json.Unmarshal(n.localLimits, &limits)
	if !has(caps.Types) {
		return refuse("the node " + n.Name + " does not report the capability " + in.MeasurementType + ".")
	}
	if len(limits.AllowedTypes) > 0 && !has(limits.AllowedTypes) {
		return refuse("the operator of " + n.Name + " does not allow " + in.MeasurementType + " measurements.")
	}
	// The agent refuses any port outside this list for a target that is not
	// an anchor, so a job without an allowed port could never run.
	if allowed, limited := protocol.AllowedPorts[mtype]; limited && !anchor {
		ok := false
		for _, p := range ports {
			for _, ap := range allowed {
				ok = ok || int(p) == ap
			}
		}
		if !ok {
			return refuse("the target " + name + " has no port that " + in.MeasurementType + " measurements may use.")
		}
	}

	// Parameters: what this node already measures on the target, else what
	// the target configures for the type, else the active plan of the type.
	var params []byte
	err = tx.QueryRow(ctx, `SELECT params FROM (
			SELECT 1 AS pref, params FROM measurement_assignments
				WHERE node_id = $1 AND target_id = $2 AND measurement_type = $3 AND active AND params <> '{}'::jsonb
			UNION ALL SELECT 2, $4::jsonb -> $3 -> 'params' WHERE jsonb_typeof($4::jsonb -> $3 -> 'params') = 'object'
			UNION ALL (SELECT 3, params FROM measurement_plans WHERE measurement_type = $3 AND status = 'active' ORDER BY priority DESC, id LIMIT 1)
		) p ORDER BY pref LIMIT 1`, n.ID, targetID, in.MeasurementType, config).Scan(&params)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, err
	}
	if len(params) == 0 {
		params = []byte(`{}`)
	}
	version := protocol.CurrentConfigVersion[mtype]
	if version == 0 {
		version = 1
	}
	id := uuid.Must(uuid.NewV7())
	_, err = tx.Exec(ctx, `INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, config_version, params, ip_version, priority,
			status, not_before, not_after, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'queued', now(), now() + make_interval(secs => $9), $10)`,
		id, n.ID, targetID, in.MeasurementType, version, params, ipVersion, diagnosticPriority, diagnosticValidity.Seconds(), actor)
	return id, err
}

// targetBlocked reports the blocklist entry that covers the host or ASN of a
// target, "" when none does.
func targetBlocked(ctx context.Context, q auth.Querier, host string, asn *int64) (string, error) {
	rows, err := q.Query(ctx, `SELECT kind, value FROM target_blocklist WHERE expires_at IS NULL OR expires_at > now()`)
	if err != nil {
		return "", err
	}
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	ip, ipErr := netip.ParseAddr(host)
	hit := ""
	var kind, value string
	_, err = pgx.ForEachRow(rows, []any{&kind, &value}, func() error {
		v := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(value), "."))
		match := false
		switch kind {
		case "hostname":
			match = v == host
		case "domain_suffix":
			v = strings.TrimPrefix(v, ".")
			match = ipErr != nil && v != "" && (host == v || strings.HasSuffix(host, "."+v))
		case "cidr":
			if p, err := netip.ParsePrefix(v); err == nil && ipErr == nil {
				match = p.Contains(ip)
			} else if a, err := netip.ParseAddr(v); err == nil && ipErr == nil {
				match = a == ip
			}
		case "asn":
			n, err := strconv.ParseInt(strings.TrimPrefix(v, "as"), 10, 64)
			match = err == nil && asn != nil && n == *asn
		}
		if match && hit == "" {
			hit = kind + " " + value
		}
		return nil
	})
	return hit, err
}

func (a *API) nodeByID(ctx context.Context, id uuid.UUID) (contract.AdminNode, error) {
	n, err := scanNode(a.d.Pool.QueryRow(ctx, `SELECT `+nodeCols+nodeFrom+` WHERE n.id = $1`, id), a.d.Clock())
	if errors.Is(err, pgx.ErrNoRows) {
		return n.AdminNode, httpx.NotFound("Node")
	}
	if err != nil {
		return n.AdminNode, err
	}
	err = a.enrichLive(ctx, a.d.Pool, []*contract.AdminNode{&n.AdminNode})
	return n.AdminNode, err
}

func (a *API) nodeAction(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Node")
	if err != nil {
		return err
	}
	var in NodeActionRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := in.normalize(); err != nil {
		return err
	}
	var jobID *uuid.UUID
	if err := a.inTx(r.Context(), func(tx pgx.Tx) error {
		jobID, err = a.runNodeAction(r.Context(), tx, r, &in, []uuid.UUID{id}, false)
		return err
	}); err != nil {
		return err
	}
	res := NodeActionResult{}
	if res.Node, err = a.nodeByID(r.Context(), id); err != nil {
		return err
	}
	if jobID != nil {
		s := jobID.String()
		res.JobID = &s
	}
	return httpx.OK(w, res, a.d.Meta())
}

func (a *API) nodeBulk(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in NodeBulkRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in.IDs) == 0 || len(in.IDs) > bulkMaxNodes {
		return httpx.Validation("A bulk action takes 1 to 500 nodes.", httpx.Field("ids", "must contain 1 to "+strconv.Itoa(bulkMaxNodes)+" node IDs"))
	}
	seen := map[uuid.UUID]bool{}
	ids := make([]uuid.UUID, 0, len(in.IDs))
	for _, s := range in.IDs {
		id, err := uuid.Parse(s)
		if err != nil {
			return httpx.Validation("A node ID is not valid.", httpx.Field("ids", "must contain UUIDs"))
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if err := in.Action.normalize(); err != nil {
		return err
	}
	if !nodeActions[in.Action.Action].bulk {
		return httpx.Validation("The action "+in.Action.Action+" works on one node at a time.", httpx.Field("action.action", "is not available as a bulk action"))
	}
	if err := a.inTx(r.Context(), func(tx pgx.Tx) error {
		_, err := a.runNodeAction(r.Context(), tx, r, &in.Action, ids, true)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, NodeBulkResult{Action: in.Action.Action, Applied: len(ids), NodeIDs: uuidStrings(ids)}, a.d.Meta())
}
