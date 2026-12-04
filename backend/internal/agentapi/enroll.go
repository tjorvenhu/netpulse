package agentapi

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// ClaimValidity is how long a claim code can be used.
const ClaimValidity = 24 * time.Hour

// maxOpenClaims bounds the unused claim codes kept per node. Every enrollment
// of an unclaimed node issues a fresh code and older ones stay valid until
// they expire, so an agent restart does not void the code an operator has
// just written down.
const maxOpenClaims = 5

var errTokenInvalid = errors.New("enrollment token is not valid")

// errLocalNodeActive: the token of the built-in node was presented while a
// node enrolled with such a token is still active.
var errLocalNodeActive = errors.New("a built-in node is enrolled already")

// purposeLocalNode is enrollment_tokens.purpose of the token of the built-in
// node (localnode.Purpose).
const purposeLocalNode = "local_node"

// localNodeLockKey serializes enrollments with the token of the built-in node,
// so that two at once cannot both find no active node.
const localNodeLockKey = 0x4e505f4c4e4f4445 // "NP_LNODE"

type enrollToken struct {
	id             uuid.UUID
	organizationID *uuid.UUID
	ownerUserID    *uuid.UUID
	ownership      string
	autoApprove    bool
	isAnchor       bool
	tags           []string
}

func (a *API) publicEnrollmentEnabled() bool {
	return a.d.Settings.Bool(platform.SettingPublicEnrollment, a.cfg.PublicEnrollment)
}

func (a *API) handleEnroll(w http.ResponseWriter, r *http.Request) {
	now := a.clock.Now()
	ip := a.clientIP(r)
	internal := isInternal(r)
	if !ip.IsValid() {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "source address could not be determined", 0)
		return
	}
	perMin := a.cfg.Limits.EnrollRequestsPerIPMinute
	if ok, wait := a.allowEnrollRequest(ip.String(), perMin, now); !ok {
		a.m.enrollments.WithLabelValues("rate_limited").Inc()
		a.writeError(w, http.StatusTooManyRequests, CodeRateLimited, "too many enrollment requests from this address", retrySeconds(wait))
		return
	}

	raw, err := readWire(w, r, maxEnrollBytes)
	if err != nil {
		a.bodyError(w, err)
		return
	}
	body, err := decodeBody(raw, r.Header.Get("Content-Encoding"), maxEnrollBytes)
	if err != nil {
		a.bodyError(w, err)
		return
	}
	var req protocol.EnrollRequest
	if err := json.Unmarshal(body, &req); err != nil {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "request is not valid JSON", 0)
		return
	}
	if req.ProtocolVersion < protocol.MinSupportedVersion || req.ProtocolVersion > protocol.Version {
		a.writeError(w, http.StatusBadRequest, CodeUnsupported,
			fmt.Sprintf("protocol version not supported, this controller speaks %d to %d", protocol.MinSupportedVersion, protocol.Version), 0)
		return
	}
	pub, err := protocol.DecodePublicKey(req.PublicKey)
	if err != nil {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "public_key is not an Ed25519 key", 0)
		return
	}
	if skew := now.Sub(time.UnixMilli(req.Timestamp)); skew > protocol.MaxClockSkew || skew < -protocol.MaxClockSkew {
		a.writeError(w, http.StatusUnauthorized, CodeClockSkew, "request timestamp is too far from controller time, adjust the clock using server_time", 0)
		return
	}
	if len(req.Nonce) < 8 || len(req.Nonce) > 64 {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "nonce is missing or malformed", 0)
		return
	}
	proof := protocol.EnrollProofMessage(a.cfg.Audience, req.PublicKey, req.Timestamp, req.Nonce)
	if protocol.Verify(pub, proof, req.Proof) != nil {
		a.writeError(w, http.StatusUnauthorized, CodeBadSignature, "proof of possession does not verify for this controller", 0)
		return
	}
	switch err := a.addNonce(r.Context(), "enroll:"+req.PublicKey, req.Nonce, now); {
	case errors.Is(err, errReplay):
		a.writeError(w, http.StatusUnauthorized, CodeReplay, "this enrollment request was already received", 0)
		return
	case err != nil:
		a.writeError(w, http.StatusTooManyRequests, CodeRateLimited, "too many requests", 30)
		return
	}

	// The same key always maps to the same node.
	resp, found, err := a.enrollExisting(r.Context(), pub, &req, now)
	if errors.Is(err, errIdentityRevoked) {
		a.writeError(w, http.StatusForbidden, CodeRevoked, "the identity of this node was revoked", 0)
		return
	}
	if errors.Is(err, errIdentityReplaced) {
		a.writeError(w, http.StatusUnauthorized, CodeKeyReplaced, "this key was replaced by a key rotation, enroll with the new key", 0)
		return
	}
	if err != nil {
		a.internalError(w, r, "enrollment lookup failed", err)
		return
	}
	if found {
		a.m.enrollments.WithLabelValues("existing").Inc()
		a.writeJSON(w, http.StatusOK, resp)
		return
	}

	var taken []windowLimit
	refundable := false
	if req.EnrollmentToken == "" {
		if !a.publicEnrollmentEnabled() {
			a.m.enrollments.WithLabelValues("denied").Inc()
			a.writeError(w, http.StatusForbidden, CodeInvalid, "public enrollment is disabled on this controller, an enrollment token is required", 0)
			return
		}
		taken = []windowLimit{
			{"ip:" + ip.String(), a.cfg.Limits.NewPerIPHour},
			{"net:" + platform.RateLimitPrefix(ip).String(), a.cfg.Limits.NewPerPrefixHour},
			{"global", a.cfg.Limits.NewGlobalHour},
		}
		ok, wait, canRefund := a.takeNewNode(now, taken)
		refundable = canRefund
		if !ok {
			a.m.enrollments.WithLabelValues("rate_limited").Inc()
			a.logger.WarnContext(r.Context(), "public enrollment limit reached", "network", platform.RateLimitPrefix(ip).String())
			a.writeError(w, http.StatusTooManyRequests, CodeRateLimited, "too many new nodes from this network, try again later", retrySeconds(wait))
			return
		}
	}

	seen := a.observedIP(r.Context(), ip, internal)
	info, geoFound := geoip.Info{IP: seen, NetworkType: protocol.NetUnknown}, false
	if seen.IsValid() {
		info, geoFound = a.lookup(r.Context(), seen)
	}
	resp, err = a.enrollNew(r.Context(), pub, &req, seen, internal, info, geoFound, now)
	switch {
	case err == nil:
		outcome := "public"
		if req.EnrollmentToken != "" {
			outcome = "token"
		}
		a.m.enrollments.WithLabelValues(outcome).Inc()
		a.writeJSON(w, http.StatusOK, resp)
	case errors.Is(err, errTokenInvalid):
		a.m.enrollments.WithLabelValues("denied").Inc()
		a.writeError(w, http.StatusForbidden, CodeInvalid, "enrollment token is unknown, expired, revoked or used up", 0)
	case errors.Is(err, errLocalNodeActive):
		a.m.enrollments.WithLabelValues("denied").Inc()
		a.logger.WarnContext(r.Context(), "built-in node refused: another node enrolled with its token is still active, retire it to enroll this one")
		a.writeError(w, http.StatusConflict, CodeInvalid,
			"a built-in node is enrolled already: retire it in the operations center to enroll this one", 0)
	case nodes.IsUniqueViolation(err, "node_identities_public_key_key"):
		// The same key enrolled concurrently and the other request won.
		if refundable {
			a.enrollWindow.refund(taken...)
		}
		resp, found, err := a.enrollExisting(r.Context(), pub, &req, now)
		if err != nil || !found {
			a.internalError(w, r, "enrollment lookup after conflict failed", err)
			return
		}
		a.m.enrollments.WithLabelValues("existing").Inc()
		a.writeJSON(w, http.StatusOK, resp)
	default:
		if refundable {
			a.enrollWindow.refund(taken...)
		}
		a.internalError(w, r, "enrollment failed", err)
	}
}

func retrySeconds(d time.Duration) int {
	return max(1, int((d+time.Second-1)/time.Second))
}

// lookup asks GeoIP about an address. An unknown address is not an error: the
// node is then named XX-UNK-UNK until more is known.
func (a *API) lookup(ctx context.Context, ip netip.Addr) (geoip.Info, bool) {
	if a.d.GeoIP == nil {
		return geoip.Info{IP: ip, NetworkType: protocol.NetUnknown}, false
	}
	c, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	info, err := a.d.GeoIP.Lookup(c, ip)
	if err != nil {
		if !errors.Is(err, geoip.ErrNotFound) {
			a.logger.WarnContext(ctx, "geoip lookup failed", "error", err)
		}
		return geoip.Info{IP: ip, NetworkType: protocol.NetUnknown}, false
	}
	return info, true
}

var (
	errIdentityRevoked = errors.New("identity revoked")
	// errIdentityReplaced: the key was given up in a rotation. The node
	// lives on under its new key, so the old key neither gets the node back
	// nor makes a new one.
	errIdentityReplaced = errors.New("identity replaced by a key rotation")
)

// enrollExisting answers an enrollment whose key is already registered.
func (a *API) enrollExisting(ctx context.Context, pub ed25519.PublicKey, req *protocol.EnrollRequest, now time.Time) (*protocol.EnrollResponse, bool, error) {
	var (
		nodeID     uuid.UUID
		revokedAt  *time.Time
		name       string
		publicID   string
		status     string
		ownerID    *uuid.UUID
		tokenID    *uuid.UUID
		identityID uuid.UUID
		replacedBy *uuid.UUID
	)
	err := a.d.Pool.QueryRow(ctx, `
		SELECT n.id, i.id, i.revoked_at, i.replaced_by, n.name, n.public_id, n.status, n.owner_user_id, n.enrollment_token_id
		FROM node_identities i JOIN nodes n ON n.id = i.node_id
		WHERE i.public_key = $1`, []byte(pub)).Scan(&nodeID, &identityID, &revokedAt, &replacedBy, &name, &publicID, &status, &ownerID, &tokenID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if status == string(protocol.NodeRevoked) || status == string(protocol.NodeRetired) {
		return nil, false, errIdentityRevoked
	}
	if replacedBy != nil {
		return nil, false, errIdentityReplaced
	}
	if revokedAt != nil {
		return nil, false, errIdentityRevoked
	}
	resp := &protocol.EnrollResponse{
		NodeID: nodeID.String(), Name: name, PublicID: publicID, Status: protocol.NodeStatus(status),
		ControllerKeys: a.keys.Public(), HeartbeatIntervalSec: a.heartbeatIntervalSec(), ServerTime: now,
	}
	err = pgx.BeginFunc(ctx, a.d.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE node_identities SET last_used_at = $2 WHERE id = $1", identityID, now); err != nil {
			return err
		}
		if ownerID == nil && tokenID == nil {
			code, err := issueClaim(ctx, tx, nodeID, now)
			if err != nil {
				return err
			}
			resp.ClaimCode, resp.ClaimURL = code, a.claimURL(code)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return resp, true, nil
}

func (a *API) claimURL(code string) string {
	return a.cfg.PublicURL + "/claim?code=" + url.QueryEscape(code)
}

// issueClaim stores a new one-time claim code (hashed) and returns it.
func issueClaim(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, now time.Time) (string, error) {
	if _, err := tx.Exec(ctx, `
		DELETE FROM node_claims
		WHERE node_id = $1 AND claimed_at IS NULL
		  AND (expires_at <= $2 OR id NOT IN (
		        SELECT id FROM node_claims WHERE node_id = $1 AND claimed_at IS NULL
		        ORDER BY created_at DESC LIMIT $3))`, nodeID, now, maxOpenClaims-1); err != nil {
		return "", fmt.Errorf("prune claims: %w", err)
	}
	code := nodes.NewClaimCode()
	if _, err := tx.Exec(ctx, `
		INSERT INTO node_claims (id, node_id, code_hash, expires_at, created_at) VALUES ($1, $2, $3, $4, $5)`,
		platform.NewID(), nodeID, nodes.HashClaimCode(code), now.Add(ClaimValidity), now); err != nil {
		return "", fmt.Errorf("insert claim: %w", err)
	}
	return code, nil
}

// consumeToken checks an enrollment token and counts one use, atomically.
// The token of the built-in node counts only on the internal listener, and
// only while no node enrolled with such a token is active (not revoked, not
// retired): it enrolls one node, and another one again once an operator
// retired that. The caller holds localNodeLockKey for internal requests.
func consumeToken(ctx context.Context, tx pgx.Tx, token string, internal bool, now time.Time) (*enrollToken, error) {
	var (
		t       enrollToken
		purpose string
	)
	err := tx.QueryRow(ctx, `
		UPDATE enrollment_tokens SET uses = uses + 1
		WHERE token_hash = $1 AND revoked_at IS NULL
		  AND (expires_at IS NULL OR expires_at > $2)
		  AND (max_uses IS NULL OR uses < max_uses)
		  AND (purpose = '' OR (purpose = $4 AND $3))
		RETURNING id, organization_id, owner_user_id, ownership, auto_approve, is_anchor, default_tags, purpose`,
		platform.HashToken(token), now, internal, purposeLocalNode).Scan(
		&t.id, &t.organizationID, &t.ownerUserID, &t.ownership, &t.autoApprove, &t.isAnchor, &t.tags, &purpose)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errTokenInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("consume token: %w", err)
	}
	if purpose == purposeLocalNode {
		var active bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM nodes n JOIN enrollment_tokens t ON t.id = n.enrollment_token_id
			               WHERE t.purpose = $1 AND n.status NOT IN ('revoked', 'retired'))`, purposeLocalNode).Scan(&active); err != nil {
			return nil, fmt.Errorf("consume token: active built-in node: %w", err)
		}
		if active {
			return nil, errLocalNodeActive
		}
	}
	return &t, nil
}

// enrollNew creates the node, its identity and its history rows in one
// transaction. A failure leaves nothing behind, including the running number
// of the name and the use of the token.
func (a *API) enrollNew(ctx context.Context, pub ed25519.PublicKey, req *protocol.EnrollRequest, ip netip.Addr, internal bool, info geoip.Info, geoFound bool, now time.Time) (*protocol.EnrollResponse, error) {
	var (
		out  nodes.Outbox
		resp *protocol.EnrollResponse
	)
	err := pgx.BeginFunc(ctx, a.d.Pool, func(tx pgx.Tx) error {
		out = nodes.Outbox{}
		n := newNode{
			id: platform.NewID(), publicID: nodes.NewPublicID(),
			status: string(protocol.NodePending), trust: "pending", ownership: "community", role: "probe",
			tags: []string{},
		}
		if req.EnrollmentToken != "" {
			if internal {
				if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(localNodeLockKey)); err != nil {
					return fmt.Errorf("lock built-in node enrollment: %w", err)
				}
			}
			t, err := consumeToken(ctx, tx, req.EnrollmentToken, internal, now)
			if err != nil {
				return err
			}
			n.tokenID, n.ownerUserID, n.organizationID = &t.id, t.ownerUserID, t.organizationID
			n.ownership = t.ownership
			if t.tags != nil {
				n.tags = t.tags
			}
			if t.isAnchor {
				n.role = "anchor"
			}
			if t.autoApprove {
				n.status, n.trust, n.approved = string(protocol.NodeOnline), "trusted", true
			}
		}
		key := a.tracker.InitialNameKey(info, geoFound)
		name, err := nodes.WithAllocatedName(ctx, tx, key, func(ctx context.Context, sp pgx.Tx, name string) error {
			return insertNode(ctx, sp, &n, name, key, req, now)
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO node_identities (id, node_id, public_key, fingerprint, created_at, last_used_at)
			VALUES ($1, $2, $3, $4, $5, $5)`,
			platform.NewID(), n.id, []byte(pub), protocol.KeyFingerprint(pub), now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO node_name_history (id, node_id, name, valid_from, reason) VALUES ($1, $2, $3, $4, $5)`,
			platform.NewID(), n.id, name, now, nodes.ReasonRegistered); err != nil {
			return fmt.Errorf("insert name history: %w", err)
		}
		if _, err := a.tracker.Observe(ctx, tx, &out, n.id, nodes.Observation{IP: ip, Info: info, Found: geoFound, Initial: true}, now); err != nil {
			return err
		}
		origin := "public"
		if n.tokenID != nil {
			origin = "token"
		}
		if err := nodes.RecordEvent(ctx, tx, &out, bus.NodeEventRegistered, nodes.Event{
			NodeID: n.id, Name: name, At: now, Kind: nodes.KindRegistered,
			Message: "Node registered.",
			Details: map[string]any{"origin": origin, "status": n.status, "ownership": n.ownership, "role": n.role, "agent_version": clip(req.Agent.Version, 64)},
		}); err != nil {
			return err
		}
		resp = &protocol.EnrollResponse{
			NodeID: n.id.String(), Name: name, PublicID: n.publicID, Status: protocol.NodeStatus(n.status),
			ControllerKeys: a.keys.Public(), HeartbeatIntervalSec: a.heartbeatIntervalSec(), ServerTime: now,
		}
		if n.ownerUserID == nil && n.tokenID == nil {
			code, err := issueClaim(ctx, tx, n.id, now)
			if err != nil {
				return err
			}
			resp.ClaimCode, resp.ClaimURL = code, a.claimURL(code)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out.Flush(ctx, a.d.Events, a.logger)
	return resp, nil
}

type newNode struct {
	id             uuid.UUID
	publicID       string
	status, trust  string
	ownership      string
	role           string
	tags           []string
	approved       bool
	tokenID        *uuid.UUID
	ownerUserID    *uuid.UUID
	organizationID *uuid.UUID
}

func insertNode(ctx context.Context, tx pgx.Tx, n *newNode, name string, key nodes.NameKey, req *protocol.EnrollRequest, now time.Time) error {
	caps, err := json.Marshal(req.Capabilities)
	if err != nil {
		return err
	}
	limits, err := json.Marshal(req.LocalLimits)
	if err != nil {
		return err
	}
	var approvedAt, onlineSince *time.Time
	if n.approved {
		approvedAt, onlineSince = &now, &now
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO nodes (
			id, name, public_id, status, status_changed_at, ownership, owner_user_id, organization_id,
			enrollment_token_id, role, trust_level, public_visibility, tags, location_code, network_type,
			agent_version, agent_os, agent_os_family, agent_arch, agent_runtime, agent_channel, agent_auto_update,
			profile, protocol_version, capabilities, local_limits, has_ipv4, has_ipv6, plan_version,
			registered_at, approved_at, last_heartbeat_at, online_since, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15,
		        $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29,
		        $5, $30, $5, $31, $5)`,
		n.id, name, n.publicID, n.status, now, n.ownership, n.ownerUserID, n.organizationID,
		n.tokenID, n.role, n.trust, visibility(req.LocalLimits.PublicVisibility, "aggregate"), n.tags, key.Location, key.NetworkType,
		clip(req.Agent.Version, 64), clip(req.Agent.OS, 32), clip(req.Agent.OSFamily, 32), clip(req.Agent.Arch, 32),
		clip(req.Agent.Runtime, 32), channel(req.Agent.Channel), req.Agent.AutoUpdate,
		profile(req.Agent.Profile, "balanced"), req.ProtocolVersion, caps, limits,
		req.Capabilities.IPv4, req.Capabilities.IPv6, nodes.NewPlanVersion(),
		approvedAt, onlineSince)
	return err
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 { // do not cut inside a UTF-8 sequence
		n--
	}
	return s[:n]
}

func profile(p protocol.Profile, fallback string) string {
	switch p {
	case protocol.ProfileMinimal, protocol.ProfileBalanced, protocol.ProfileHighPerformance, protocol.ProfileAnchor, protocol.ProfileCustom:
		return string(p)
	}
	return fallback
}

func channel(c string) string {
	switch c {
	case "stable", "beta", "canary":
		return c
	}
	return "stable"
}

func visibility(v, fallback string) string {
	switch v {
	case "aggregate", "hidden":
		return v
	}
	return fallback
}
