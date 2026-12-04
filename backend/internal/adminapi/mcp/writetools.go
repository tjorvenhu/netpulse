package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// The tools that change something. Only a token of scope write lists and
// calls them (tools.go). Each one sends the request a click in the
// operations center sends, to the same admin route, in process and with the
// identity of the token (Server.write): the route checks the permission of
// the account, validates and writes the audit row, which names the token
// (auth.AuditRequest). The tools add their own checks on top where the
// route would accept more than the tool is meant for (set_setting), and
// they answer through the same last pass as the reading tools.
//
// Deliberately absent: deleting anything, accounts, roles and tokens,
// enrollment tokens, the emergency stop, retention, the blocklist, releases,
// revoking or quarantining nodes and agent updates.

// maxWriteIDs bounds the IDs of one call of review_targets and approve_nodes.
const maxWriteIDs = 100

// maxPendingPages bounds the pages of pending nodes approve_nodes reads.
const maxPendingPages = 25

// sourceIDRe is the pattern of a source ID, as the admin route checks it.
var sourceIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Settings no tool changes, even if they were editable through PATCH
// /settings: the emergency stop and the retention have routes of their own.
var protectedSettingPrefixes = []string{"scheduler.emergency_stop", "retention."}

var approvalBases = []string{"public_service", "operator_documented", "own_infrastructure", "explicit_permission", "community_submitted"}

func (s *Server) writeToolset() []*tool {
	return []*tool{
		{Name: "set_source_enabled", Title: "Switch a discovery source on or off", Write: true, Destructive: true, Idempotent: true,
			Description: "Changes the installation: switches one external discovery source (see list_sources) on or off. " +
				"A source that is off stops syncing and its data is no longer used. Whether a source may run is a licence decision " +
				"(commercial use, terms of the provider): switch one on only when the user asked for it. Needs the permission settings.write. " +
				"Written to the audit log as discovery.source_update.",
			Input: withRequired(object(map[string]any{
				"source":  strArg("Source ID from list_sources, e.g. peeringdb."),
				"enabled": boolArg("true switches the source on, false off."),
			}), "source", "enabled"), run: toolSetSourceEnabled},
		{Name: "sync_source", Title: "Sync a discovery source now", Write: true, Destructive: false, Idempotent: false,
			Description: "Changes the installation: starts a sync of one enabled external source now (the \"sync now\" button) and waits until " +
				"the run has finished, which can take minutes. The run imports or updates registry data and may propose targets for review. " +
				"Needs the permission discovery.sync. Written to the audit log as discovery.sync.",
			Input: withRequired(object(map[string]any{
				"source": strArg("Source ID from list_sources, e.g. peeringdb."),
			}), "source"), run: toolSyncSource},
		{Name: "review_targets", Title: "Approve or reject targets", Write: true, Destructive: true, Idempotent: false,
			Description: "Changes the installation: approves or rejects measurement targets, one review per target, as in the review queue " +
				"(list_targets with pending). An approved target is measured by nodes from their next plan on; a rejected one is not. " +
				"approve needs an approval basis, from the call or already on the target; reject needs a note of at least 3 characters. " +
				"Each target is decided on its own and reported with its result. Needs the permission targets.review. " +
				"Written to the audit log as target.approve or target.reject.",
			Input: withRequired(object(map[string]any{
				"ids":            map[string]any{"type": "array", "description": "Target IDs (UUID) from list_targets, 1 to 100.", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": maxWriteIDs},
				"action":         map[string]any{"type": "string", "description": "approve or reject.", "enum": []string{"approve", "reject"}},
				"approval_basis": map[string]any{"type": "string", "description": "Basis for measuring the targets, only with approve.", "enum": approvalBases},
				"note":           strArg("Reason for the decision, up to 500 characters. Required for reject (at least 3 characters)."),
			}), "ids", "action"), run: toolReviewTargets},
		{Name: "approve_nodes", Title: "Approve pending nodes", Write: true, Destructive: false, Idempotent: true,
			Description: "Changes the installation: approves registered nodes that wait for approval (status pending, see list_nodes), " +
				"in one transaction as on the registrations page. An approved node gets measurement plans from then on. IDs that are not " +
				"pending are left alone and reported with their status. Needs the permission nodes.write. Written to the audit log as node.approve.",
			Input: withRequired(object(map[string]any{
				"ids":    map[string]any{"type": "array", "description": "Node IDs (UUID) from list_nodes, 1 to 100.", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": maxWriteIDs},
				"reason": strArg("Reason recorded with the approval, up to 200 characters."),
			}), "ids"), run: toolApproveNodes},
		{Name: "set_setting", Title: "Change a runtime setting", Write: true, Destructive: true, Idempotent: true,
			Description: "Changes the installation: sets one runtime setting that get_settings lists as editable (scheduler on or off, bucket shares, " +
				"scheduler interval, public enrollment, heartbeat interval, privacy threshold). Settings marked affects_plans make every node fetch " +
				"a new plan. The emergency stop and the retention are not changed here. Needs the permission settings.write. " +
				"Written to the audit log as settings.update with the old and new value.",
			Input: withRequired(object(map[string]any{
				"key":   strArg("Key from get_settings, e.g. scheduler.interval_sec."),
				"value": map[string]any{"description": "New value in the type get_settings names: boolean, integer or object."},
			}), "key", "value"), run: toolSetSetting},
	}
}

// uuidArgs checks a list of IDs: 1 to maxWriteIDs UUIDs, duplicates
// dropped, order kept.
func uuidArgs(ids []string) ([]string, error) {
	if len(ids) == 0 || len(ids) > maxWriteIDs {
		return nil, &argError{msg: fmt.Sprintf("Invalid arguments: ids must list 1 to %d IDs.", maxWriteIDs)}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			return nil, &argError{msg: fmt.Sprintf("Invalid arguments: %q is not an ID (UUID).", raw)}
		}
		if !seen[id.String()] {
			seen[id.String()] = true
			out = append(out, id.String())
		}
	}
	return out, nil
}

func sourceArg(id string) (string, error) {
	if !sourceIDRe.MatchString(id) {
		return "", &argError{msg: "Invalid arguments: source must be a source ID from list_sources, e.g. peeringdb."}
	}
	return id, nil
}

// failureText is what a per-item result says about an error: the problem
// of the route, or a server failure with the request ID.
func (inv *invocation) failureText(err error) string {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.Error()
	}
	inv.s.logger(inv.ctx).ErrorContext(inv.ctx, "mcp write failed", "error", err)
	return "The change failed on the server. Request ID: " + httpx.RequestIDFrom(inv.ctx)
}

// ---------------------------------------------------------------------------
// set_source_enabled, sync_source
// ---------------------------------------------------------------------------

func (inv *invocation) findSource(id string) (*sourceOut, error) {
	var sources []sourceOut
	if _, err := inv.read("/discovery/sources", nil, &sources); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(sources))
	for i := range sources {
		if sources[i].ID == id {
			return &sources[i], nil
		}
		ids = append(ids, sources[i].ID)
	}
	return nil, &argError{msg: fmt.Sprintf("Invalid arguments: there is no source %q. Sources: %s.", id, strings.Join(ids, ", "))}
}

func toolSetSourceEnabled(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		Source  string `json:"source"`
		Enabled *bool  `json:"enabled"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	id, err := sourceArg(a.Source)
	if err != nil {
		return nil, err
	}
	if a.Enabled == nil {
		return nil, &argError{msg: "Invalid arguments: enabled is required."}
	}
	before, err := inv.findSource(id)
	if err != nil {
		return nil, err
	}
	var after sourceOut
	if err := inv.write(http.MethodPatch, "/discovery/sources/"+id, map[string]any{"enabled": *a.Enabled}, &after); err != nil {
		return nil, err
	}
	return struct {
		Changed bool      `json:"changed"`
		Source  sourceOut `json:"source"`
	}{Changed: before.Enabled != after.Enabled, Source: after}, nil
}

func toolSyncSource(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		Source string `json:"source"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	id, err := sourceArg(a.Source)
	if err != nil {
		return nil, err
	}
	var started struct {
		SourceID string `json:"source_id"`
		RunID    string `json:"run_id"`
	}
	if err := inv.write(http.MethodPost, "/discovery/sources/"+id+"/sync", nil, &started); err != nil {
		return nil, err
	}
	out := struct {
		SourceID string  `json:"source_id"`
		RunID    string  `json:"run_id"`
		Run      *runOut `json:"run"`
	}{SourceID: started.SourceID, RunID: started.RunID}
	var runs []runOut
	if _, err := inv.read("/discovery/runs", url.Values{"source": {id}, "limit": {"5"}}, &runs); err != nil {
		return nil, err
	}
	for i := range runs {
		if runs[i].ID == started.RunID {
			out.Run = &runs[i]
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// review_targets
// ---------------------------------------------------------------------------

type reviewResult struct {
	ID            string `json:"id"`
	OK            bool   `json:"ok"`
	Name          string `json:"name,omitempty"`
	Status        string `json:"status,omitempty"`
	ApprovalBasis string `json:"approval_basis,omitempty"`
	Error         string `json:"error,omitempty"`
}

func toolReviewTargets(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		IDs           []string `json:"ids"`
		Action        string   `json:"action"`
		ApprovalBasis string   `json:"approval_basis"`
		Note          string   `json:"note"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	ids, err := uuidArgs(a.IDs)
	if err != nil {
		return nil, err
	}
	switch a.Action {
	case "approve":
	case "reject":
		if a.ApprovalBasis != "" {
			return nil, &argError{msg: "Invalid arguments: approval_basis goes only with approve."}
		}
		if len([]rune(strings.TrimSpace(a.Note))) < 3 {
			return nil, &argError{msg: "Invalid arguments: reject needs a note of at least 3 characters."}
		}
	default:
		return nil, &argError{msg: "Invalid arguments: action must be approve or reject."}
	}
	body := map[string]any{"action": a.Action, "note": a.Note}
	if a.ApprovalBasis != "" {
		body["approval_basis"] = a.ApprovalBasis
	}
	out := struct {
		Action    string         `json:"action"`
		Succeeded int            `json:"succeeded"`
		Failed    int            `json:"failed"`
		Results   []reviewResult `json:"results"`
	}{Action: a.Action, Results: make([]reviewResult, 0, len(ids))}
	for _, id := range ids {
		var t struct {
			Name          string `json:"name"`
			Status        string `json:"status"`
			ApprovalBasis string `json:"approval_basis"`
		}
		res := reviewResult{ID: id}
		if err := inv.write(http.MethodPost, "/targets/"+id+"/review", body, &t); err != nil {
			res.Error = inv.failureText(err)
			out.Failed++
		} else {
			res.OK, res.Name, res.Status, res.ApprovalBasis = true, t.Name, t.Status, t.ApprovalBasis
			out.Succeeded++
		}
		out.Results = append(out.Results, res)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// approve_nodes
// ---------------------------------------------------------------------------

// nodeRef is what approve_nodes reads of a node: the status, and the names
// only to remove them from error texts.
type nodeRef struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	DisplayName *string `json:"display_name"`
	Status      string  `json:"status"`
}

func (inv *invocation) hideNode(n nodeRef) {
	inv.clean = inv.clean.withNames(n.Name)
	if n.DisplayName != nil {
		inv.clean = inv.clean.withNames(*n.DisplayName)
	}
}

type nodeSkipped struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func toolApproveNodes(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		IDs    []string `json:"ids"`
		Reason string   `json:"reason"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	ids, err := uuidArgs(a.IDs)
	if err != nil {
		return nil, err
	}
	if len([]rune(a.Reason)) > 200 {
		return nil, &argError{msg: "Invalid arguments: reason has at most 200 characters."}
	}
	pending := map[string]bool{}
	q := url.Values{"status": {"pending"}, "limit": {"200"}}
	for i := 0; i < maxPendingPages; i++ {
		var list []nodeRef
		pg, err := inv.read("/nodes", q, &list)
		if err != nil {
			return nil, err
		}
		for _, n := range list {
			pending[n.ID] = true
			inv.hideNode(n)
		}
		if pg == nil || pg.NextCursor == nil || *pg.NextCursor == "" {
			break
		}
		q.Set("cursor", *pg.NextCursor)
	}
	out := struct {
		Approved   []string      `json:"approved"`
		NotPending []nodeSkipped `json:"not_pending"`
	}{Approved: []string{}, NotPending: []nodeSkipped{}}
	var approve []string
	for _, id := range ids {
		if pending[id] {
			approve = append(approve, id)
			continue
		}
		var n nodeRef
		status := "unknown"
		if _, err := inv.read("/nodes/"+id, nil, &n); err == nil {
			inv.hideNode(n)
			status = n.Status
		} else if ae := (*apiError)(nil); !errors.As(err, &ae) || ae.Status != http.StatusNotFound {
			return nil, err
		}
		out.NotPending = append(out.NotPending, nodeSkipped{ID: id, Status: status})
	}
	if len(approve) == 0 {
		return out, nil
	}
	action := map[string]any{"action": "approve"}
	if a.Reason != "" {
		action["reason"] = a.Reason
	}
	var res struct {
		NodeIDs []string `json:"node_ids"`
	}
	if err := inv.write(http.MethodPost, "/nodes/bulk", map[string]any{"ids": approve, "action": action}, &res); err != nil {
		return nil, err
	}
	out.Approved = res.NodeIDs
	sort.Strings(out.Approved)
	return out, nil
}

// ---------------------------------------------------------------------------
// set_setting
// ---------------------------------------------------------------------------

func toolSetSetting(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if a.Key == "" {
		return nil, &argError{msg: "Invalid arguments: key is required."}
	}
	if len(a.Value) == 0 {
		return nil, &argError{msg: "Invalid arguments: value is required."}
	}
	if protectedSetting(a.Key) {
		return nil, &argError{msg: "Invalid arguments: " + a.Key + " is not changed through this tool. The emergency stop and the retention have their own controls in the Operations Center."}
	}
	var settings []settingOut
	if _, err := inv.read("/settings", nil, &settings); err != nil {
		return nil, err
	}
	var before *settingOut
	var editable []string
	for i := range settings {
		if settings[i].Editable && !protectedSetting(settings[i].Key) {
			editable = append(editable, settings[i].Key)
		}
		if settings[i].Key == a.Key {
			before = &settings[i]
		}
	}
	switch {
	case before == nil:
		return nil, &argError{msg: fmt.Sprintf("Invalid arguments: there is no setting %q. Editable: %s.", a.Key, strings.Join(editable, ", "))}
	case !before.Editable:
		return nil, &argError{msg: "Invalid arguments: " + a.Key + " cannot be changed here. " + before.ReadOnlyReason}
	}
	var after []settingOut
	if err := inv.write(http.MethodPatch, "/settings", map[string]json.RawMessage{a.Key: a.Value}, &after); err != nil {
		return nil, err
	}
	out := struct {
		Previous json.RawMessage `json:"previous"`
		Setting  *settingOut     `json:"setting"`
	}{Previous: before.Value}
	for i := range after {
		if after[i].Key == a.Key {
			out.Setting = &after[i]
		}
	}
	if out.Setting == nil {
		return nil, fmt.Errorf("mcp: setting %s missing after the change", a.Key)
	}
	return out, nil
}

func protectedSetting(key string) bool {
	for _, p := range protectedSettingPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}
