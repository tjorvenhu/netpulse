package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/releases"
	"github.com/tjorvenhu/netpulse/protocol"
)

func (a *API) handleHeartbeat(w http.ResponseWriter, r *http.Request, n *authNode, body []byte) {
	var req protocol.HeartbeatRequest
	if err := json.Unmarshal(body, &req); err != nil {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "request is not valid JSON", 0)
		return
	}
	now := a.clock.Now()
	ctx := r.Context()

	// GeoIP may be a network call, so it happens before the transaction and
	// only when this connection comes from an address not seen before. A
	// node on the internal listener without a country is looked up again
	// now and then: it enrolls before the location databases of a new
	// installation are loaded, and its address does not change.
	var obs *nodes.Observation
	if ip := a.observedIP(ctx, n.ClientIP, n.Internal); ip.IsValid() {
		known := n.IPv6
		if ip.Is4() {
			known = n.IPv4
		}
		changed := known == nil || *known != ip
		recheck := !changed && n.Internal && !n.Located && a.recheckDue(n.ID, now)
		if changed || recheck {
			info, found := a.lookup(ctx, ip)
			obs = &nodes.Observation{IP: ip, Info: info, Found: found, Recheck: recheck}
		}
	}

	resp, row, err := a.applyHeartbeat(ctx, n, &req, obs, now)
	if err != nil {
		a.internalError(w, r, "heartbeat failed", err)
		return
	}
	a.metricsOut.add(row)
	a.m.heartbeats.Inc()
	a.writeJSON(w, http.StatusOK, resp)
}

func (a *API) applyHeartbeat(ctx context.Context, n *authNode, req *protocol.HeartbeatRequest, obs *nodes.Observation, now time.Time) (*protocol.HeartbeatResponse, metricsRow, error) {
	var (
		out     nodes.Outbox
		resp    *protocol.HeartbeatResponse
		row     metricsRow
		changes []releases.Change
	)
	err := pgx.BeginFunc(ctx, a.d.Pool, func(tx pgx.Tx) error {
		out = nodes.Outbox{}
		var (
			status, name, capsHash, planVersion, pendingKey string
			health, agentVersion                            string
			staleSince, lastHeartbeat, onlineSince          *time.Time
			pendingRaw                                      []byte
		)
		err := tx.QueryRow(ctx, `
			SELECT status, name, health, capabilities_hash, plan_version, plan_stale_since, last_heartbeat_at,
			       online_since, pending_commands, pending_name_key, agent_version
			FROM nodes WHERE id = $1 FOR UPDATE`, n.ID).Scan(
			&status, &name, &health, &capsHash, &planVersion, &staleSince, &lastHeartbeat, &onlineSince, &pendingRaw, &pendingKey, &agentVersion)
		if err != nil {
			return fmt.Errorf("load node: %w", err)
		}

		if obs != nil || pendingKey != "" {
			o := nodes.Observation{}
			if obs != nil {
				o = *obs
			}
			res, err := a.tracker.Observe(ctx, tx, &out, n.ID, o, now)
			if err != nil {
				return err
			}
			name = res.Name
			if res.PlanVersion != "" {
				planVersion = res.PlanVersion
			}
		}

		// Commands stay in the outbox until the agent lists them as applied.
		var pending []protocol.Command
		if err := json.Unmarshal(pendingRaw, &pending); err != nil {
			pending = nil
		}
		remaining := pending[:0:0]
		acked := map[string]bool{}
		for _, id := range req.AckedCommands {
			acked[id] = true
		}
		for _, c := range pending {
			if !acked[c.ID] {
				remaining = append(remaining, c)
			}
		}
		if remaining == nil {
			remaining = []protocol.Command{}
		}
		remainingRaw, err := json.Marshal(remaining)
		if err != nil {
			return err
		}

		if planVersion == "" {
			planVersion = nodes.NewPlanVersion()
		}
		inSync := req.PlanVersion == planVersion
		switch {
		case inSync:
			staleSince = nil
		case staleSince == nil:
			staleSince = &now
		}

		newStatus := status
		if status == string(protocol.NodeOffline) {
			newStatus = string(protocol.NodeOnline)
			if err := nodes.RecordStatusChange(ctx, tx, &out, n.ID, name,
				nodes.StatusDetails{From: status, To: newStatus, Health: health, Reason: "heartbeat received"}, now); err != nil {
				return err
			}
		}
		if (newStatus == string(protocol.NodeOnline) || newStatus == string(protocol.NodeDegraded)) && onlineSince == nil {
			onlineSince = &now
		}

		// Agent clock minus controller clock, as observed on this request. It
		// includes the one-way network delay, see docs/architecture/data-quality.md.
		offsetMs := n.TimestampMs - now.UnixMilli()
		metrics, err := json.Marshal(req.Metrics)
		if err != nil {
			return err
		}

		args := []any{
			n.ID, now, newStatus, onlineSince, remainingRaw, planVersion, clip(req.PlanVersion, 64), staleSince,
			offsetMs, metrics, clip(req.State, 32),
			clip(req.Agent.Version, 64), clip(req.Agent.OS, 32), clip(req.Agent.OSFamily, 32), clip(req.Agent.Arch, 32),
			clip(req.Agent.Runtime, 32), channel(req.Agent.Channel), req.Agent.AutoUpdate, profile(req.Agent.Profile, ""),
			n.Protocol,
		}
		sql := `
			UPDATE nodes SET
				last_heartbeat_at = $2, updated_at = $2,
				status = $3,
				status_changed_at = CASE WHEN status <> $3 THEN $2 ELSE status_changed_at END,
				status_reason = CASE WHEN status <> $3 THEN '' ELSE status_reason END,
				online_since = $4, pending_commands = $5, plan_version = $6, plan_version_reported = $7,
				plan_stale_since = $8, clock_offset_ms = $9, last_metrics = $10, agent_state = $11,
				agent_version = $12, agent_os = $13, agent_os_family = $14, agent_arch = $15, agent_runtime = $16,
				agent_channel = $17, agent_auto_update = $18,
				profile = CASE WHEN $19 = '' THEN profile ELSE $19 END,
				protocol_version = $20`
		if req.Capabilities != nil {
			caps, err := json.Marshal(req.Capabilities)
			if err != nil {
				return err
			}
			args = append(args, caps, clip(req.CapabilitiesHash, 128), req.Capabilities.IPv4, req.Capabilities.IPv6)
			sql += fmt.Sprintf(`, capabilities = $%d, capabilities_hash = $%d, has_ipv4 = has_ipv4 OR $%d, has_ipv6 = has_ipv6 OR $%d`,
				len(args)-3, len(args)-2, len(args)-1, len(args))
			if capsHash != "" && capsHash != req.CapabilitiesHash {
				if err := nodes.RecordEvent(ctx, tx, &out, bus.NodeEventCapabilities, nodes.Event{
					NodeID: n.ID, Name: name, At: now, Kind: nodes.KindCapabilitiesChange,
					Message: "The agent reports changed capabilities.",
				}); err != nil {
					return err
				}
			}
			capsHash = req.CapabilitiesHash
		}
		if v := clip(req.Agent.Version, 64); agentVersion != "" && v != agentVersion {
			out.Add(bus.NodeSubject(bus.NodeEventVersion), map[string]any{"node_id": n.ID, "name": name, "from": agentVersion, "to": v, "at": now})
		}
		if req.LocalLimits != nil {
			limits, err := json.Marshal(req.LocalLimits)
			if err != nil {
				return err
			}
			args = append(args, limits, visibility(req.LocalLimits.PublicVisibility, ""))
			sql += fmt.Sprintf(`, local_limits = $%d, public_visibility = CASE WHEN $%d = '' THEN public_visibility ELSE $%d END`,
				len(args)-1, len(args), len(args))
		}
		sql += " WHERE id = $1"
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			return fmt.Errorf("update node: %w", err)
		}
		if _, err := tx.Exec(ctx, "UPDATE node_identities SET last_used_at = $2 WHERE id = $1", n.IdentityID, now); err != nil {
			return fmt.Errorf("touch identity: %w", err)
		}
		offer, ch, err := a.releaseHeartbeat(ctx, tx, &out, n.ID, name, newStatus, req, now)
		if err != nil {
			return err
		}
		changes = ch

		commands := remaining
		if req.Capabilities == nil && req.CapabilitiesHash != capsHash {
			// The controller has other capabilities on file than the agent
			// runs with: ask for a full report. Not stored, so it needs no ack.
			commands = append(append([]protocol.Command{}, remaining...), protocol.Command{
				ID: "caps-" + clip(req.CapabilitiesHash, 32), Type: protocol.CmdReportCaps, Reason: "capabilities unknown to the controller",
			})
		}
		resp = &protocol.HeartbeatResponse{
			ServerTime: now, NodeID: n.ID.String(), Name: name, Status: protocol.NodeStatus(newStatus),
			PlanVersion: planVersion, HeartbeatIntervalSec: a.heartbeatIntervalSec(), ResultFlushSec: a.resultFlushSec(),
			Commands: commands,
		}
		if offer != nil {
			resp.Update = offer.Summary()
		}
		var gap time.Duration
		if lastHeartbeat != nil {
			gap = now.Sub(*lastHeartbeat)
		}
		row = newMetricsRow(n.ID, now, newStatus, req, offsetMs, gap, inSync)
		return nil
	})
	if err != nil {
		return nil, metricsRow{}, err
	}
	out.Flush(ctx, a.d.Events, a.logger)
	if len(changes) > 0 {
		// The heartbeat is committed: a client that hangs up now must not
		// keep a failure from being counted against the rollout.
		if err := a.d.Releases.Evaluate(context.WithoutCancel(ctx), a.d.Pool, changes); err != nil {
			a.logger.ErrorContext(ctx, "rollout not evaluated", "error", err)
		}
	}
	return resp, row, nil
}

func (a *API) handleControllerKeys(w http.ResponseWriter, r *http.Request, n *authNode, _ []byte) {
	now := a.clock.Now()
	signed, err := a.keys.SignKeyList(n.ID.String(), now)
	if err != nil {
		a.internalError(w, r, "sign key list", err)
		return
	}
	a.writeJSON(w, http.StatusOK, protocol.ControllerKeysResponse{ControllerKeys: a.keys.Public(), ServerTime: now, Signed: signed})
}

// handleDeregister retires the node at its own request. The identity is
// revoked, so the key can never be used again, its assignments end, the
// personal fields of the row are cleared, and the node keeps its history
// until the retention of each table ends.
func (a *API) handleDeregister(w http.ResponseWriter, r *http.Request, n *authNode, _ []byte) {
	now := a.clock.Now()
	var out nodes.Outbox
	err := pgx.BeginFunc(r.Context(), a.d.Pool, func(tx pgx.Tx) error {
		out = nodes.Outbox{}
		var status, health string
		if err := tx.QueryRow(r.Context(), "SELECT status, health FROM nodes WHERE id = $1 FOR UPDATE", n.ID).Scan(&status, &health); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `
			UPDATE nodes SET status = 'retired', status_reason = 'deregistered by the agent', status_changed_at = $2,
			       retired_at = $2, online_since = NULL, pending_commands = '[]', plan_version = $3, updated_at = $2
			WHERE id = $1`, n.ID, now, nodes.NewPlanVersion()); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `
			UPDATE node_identities SET revoked_at = $2, revoked_reason = 'deregistered by the agent'
			WHERE node_id = $1 AND revoked_at IS NULL`, n.ID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), "DELETE FROM node_claims WHERE node_id = $1 AND claimed_at IS NULL", n.ID); err != nil {
			return err
		}
		// The node leaves for good: nothing more is planned for it, and the
		// fields that point to its operator go now. The history rows expire
		// with the cleanup job (docs/architecture/data-retention.md).
		if _, err := nodes.StopWork(r.Context(), tx, now, n.ID); err != nil {
			return err
		}
		if _, err := nodes.ClearPersonal(r.Context(), tx, now, n.ID); err != nil {
			return err
		}
		if err := nodes.RecordStatusChange(r.Context(), tx, &out, n.ID, n.Name,
			nodes.StatusDetails{From: status, To: "retired", Health: health, Reason: "deregistered by the agent"}, now); err != nil {
			return err
		}
		out.Add(bus.NodeSubject(bus.NodeEventRetired), map[string]any{"node_id": n.ID, "name": n.Name, "at": now})
		return nil
	})
	if err != nil {
		a.internalError(w, r, "deregister failed", err)
		return
	}
	out.Flush(r.Context(), a.d.Events, a.logger)
	a.assignments.forget(n.ID)
	a.writeJSON(w, http.StatusOK, map[string]any{"status": protocol.NodeRetired, "server_time": now})
}

// metricsRow is one row of the ClickHouse table node_metrics.
type metricsRow struct {
	nodeID       uuid.UUID
	at           time.Time
	status       string
	agentState   string
	agentVersion string
	cpu, rss     float32
	queue        uint32
	dropped      uint64
	total        uint64
	ok, fail     uint64
	skip         uint64
	trafficHour  uint64
	trafficDay   uint64
	clockOffset  int32
	gapMs        uint32
	inSync       uint8
}

func newMetricsRow(id uuid.UUID, at time.Time, status string, req *protocol.HeartbeatRequest, offsetMs int64, gap time.Duration, inSync bool) metricsRow {
	m := req.Metrics
	row := metricsRow{
		nodeID: id, at: at, status: status, agentState: clip(req.State, 32), agentVersion: clip(req.Agent.Version, 64),
		cpu: float32(m.CPUPercent), rss: float32(m.MemoryRSSMB),
		queue: uint32(clampInt64(int64(m.QueueResults), 0, 1<<32-1)), dropped: nonNegative(m.QueueDropped),
		total: nonNegative(m.MeasurementsTotal), ok: nonNegative(m.MeasurementsOK), fail: nonNegative(m.MeasurementsFail),
		skip: nonNegative(m.MeasurementsSkip), trafficHour: nonNegative(m.TrafficBytesHour), trafficDay: nonNegative(m.TrafficBytesDay),
		clockOffset: int32(clampInt64(offsetMs, -1<<31, 1<<31-1)),
		gapMs:       uint32(clampInt64(gap.Milliseconds(), 0, 1<<32-1)),
	}
	if inSync {
		row.inSync = 1
	}
	return row
}

func clampInt64(v, lo, hi int64) int64 {
	return max(lo, min(v, hi))
}

func nonNegative(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}
