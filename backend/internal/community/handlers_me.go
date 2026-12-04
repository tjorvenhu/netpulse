package community

// Routes under /api/v1/me/contributor. Every statement that touches a node
// carries the owner in its WHERE clause: ownership is never checked after
// loading.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

type nodeStatsJSON struct {
	Uptime30d       *float64 `json:"uptime_30d"`
	Measurements24h *int64   `json:"measurements_24h"`
	Measurements30d *int64   `json:"measurements_30d"`
	SuccessRate30d  *float64 `json:"success_rate_30d"`
	TrafficBytes24h *int64   `json:"traffic_bytes_24h"`
	TrafficBytes30d *int64   `json:"traffic_bytes_30d"`
	CPUPercent      *float64 `json:"cpu_percent"`
	MemoryRSSMB     *float64 `json:"memory_rss_mb"`
	Assignments     int      `json:"assignments"`
}

type nodeContributionJSON struct {
	Counted          bool     `json:"counted"`
	NotCountedReason *string  `json:"not_counted_reason"`
	Rarity           float64  `json:"rarity"`
	RarityReasons    []Reason `json:"rarity_reasons"`
	IsRepresentative bool     `json:"is_representative"`
}

type nodeJSON struct {
	ID                  string               `json:"id"`
	Name                string               `json:"name"`
	DisplayName         string               `json:"display_name"`
	Status              string               `json:"status"`
	StatusReason        string               `json:"status_reason"`
	TrustLevel          string               `json:"trust_level"`
	TrustScore          float64              `json:"trust_score"`
	Paused              bool                 `json:"paused"`
	PublicVisibility    string               `json:"public_visibility"`
	Country             *string              `json:"country"`
	RegionName          string               `json:"region_name"`
	City                string               `json:"city"`
	LocationOverride    bool                 `json:"location_override"`
	ASN                 *int64               `json:"asn"`
	ASName              string               `json:"as_name"`
	NetworkType         string               `json:"network_type"`
	HasIPv4             bool                 `json:"has_ipv4"`
	HasIPv6             bool                 `json:"has_ipv6"`
	AgentVersion        string               `json:"agent_version"`
	UpdateAvailable     *string              `json:"update_available"`
	Profile             string               `json:"profile"`
	RegisteredAt        time.Time            `json:"registered_at"`
	LastHeartbeatAt     *time.Time           `json:"last_heartbeat_at"`
	Types               []string             `json:"types"`
	MissingCapabilities map[string]string    `json:"missing_capabilities"`
	Stats               nodeStatsJSON        `json:"stats"`
	Contribution        nodeContributionJSON `json:"contribution"`
	LocalLimits         json.RawMessage      `json:"local_limits"`
	History             []series             `json:"history,omitempty"`

	channel   string
	volumeAll uint64
	ok30      uint64
	hasVolume bool
	uptimeRaw float64 // unrounded, so that the mean over nodes is rounded once
}

// ownNodes loads the nodes of one owner as the owner sees them. nodeID
// narrows the result to one node; the owner condition stays in the statement.
func (s *Service) ownNodes(ctx context.Context, userID, nodeID string) ([]nodeJSON, error) {
	sql := `SELECT n.id::text, n.name, n.display_name, n.status, n.status_reason, n.trust_level, n.trust_score, n.paused,
			n.public_visibility, n.country::text, n.region_name, n.city, n.location_override, n.asn, n.as_name, n.network_type,
			n.has_ipv4, n.has_ipv6, n.agent_version, n.agent_channel, n.profile, n.registered_at, n.last_heartbeat_at,
			n.capabilities, n.local_limits, n.last_metrics,
			c.node_id IS NOT NULL, COALESCE(c.counted,false), COALESCE(c.not_counted_reason,''), COALESCE(c.rarity,0),
			COALESCE(c.rarity_reasons,'[]'::jsonb), COALESCE(c.is_representative,true), c.uptime_30d,
			(SELECT count(*) FROM measurement_assignments a WHERE a.node_id = n.id AND a.active)
		FROM nodes n LEFT JOIN node_contributions c ON c.node_id = n.id
		WHERE n.owner_user_id = $1::uuid AND n.status <> 'retired'`
	args := []any{userID}
	if nodeID != "" {
		sql += ` AND n.id = $2::uuid`
		args = append(args, nodeID)
	}
	sql += ` ORDER BY n.registered_at, n.id`
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("community: own nodes: %w", err)
	}
	defer rows.Close()
	out := []nodeJSON{}
	for rows.Next() {
		var n nodeJSON
		var trust, rarity float32
		var up *float32
		var caps, limits, metrics, reasons []byte
		var computed bool
		var notCounted string
		if err := rows.Scan(&n.ID, &n.Name, &n.DisplayName, &n.Status, &n.StatusReason, &n.TrustLevel, &trust, &n.Paused,
			&n.PublicVisibility, &n.Country, &n.RegionName, &n.City, &n.LocationOverride, &n.ASN, &n.ASName, &n.NetworkType,
			&n.HasIPv4, &n.HasIPv6, &n.AgentVersion, &n.channel, &n.Profile, &n.RegisteredAt, &n.LastHeartbeatAt,
			&caps, &limits, &metrics, &computed, &n.Contribution.Counted, &notCounted, &rarity, &reasons,
			&n.Contribution.IsRepresentative, &up, &n.Stats.Assignments); err != nil {
			return nil, fmt.Errorf("community: own nodes: %w", err)
		}
		n.TrustScore = round1(float64(trust))
		n.Contribution.Rarity = round4(float64(rarity))
		if up != nil {
			n.uptimeRaw = float64(*up)
			v := round4(n.uptimeRaw)
			n.Stats.Uptime30d = &v
		}
		if n.Country != nil {
			c := strings.TrimSpace(*n.Country)
			n.Country = &c
		}
		var c struct {
			Types   []string          `json:"types"`
			Missing map[string]string `json:"missing"`
		}
		_ = json.Unmarshal(caps, &c)
		n.Types, n.MissingCapabilities = c.Types, c.Missing
		if n.Types == nil {
			n.Types = []string{}
		}
		if n.MissingCapabilities == nil {
			n.MissingCapabilities = map[string]string{}
		}
		var m struct {
			CPU *float64 `json:"cpu_percent"`
			RSS *float64 `json:"memory_rss_mb"`
		}
		_ = json.Unmarshal(metrics, &m)
		n.Stats.CPUPercent, n.Stats.MemoryRSSMB = m.CPU, m.RSS
		n.LocalLimits = json.RawMessage(limits)
		if len(limits) == 0 {
			n.LocalLimits = json.RawMessage("{}")
		}
		_ = json.Unmarshal(reasons, &n.Contribution.RarityReasons)
		if n.Contribution.RarityReasons == nil {
			n.Contribution.RarityReasons = []Reason{}
		}
		switch {
		case !computed:
			t := "The contribution of this node has not been computed yet."
			n.Contribution.NotCountedReason = &t
		case !n.Contribution.Counted && notCounted != "":
			n.Contribution.NotCountedReason = &notCounted
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("community: own nodes: %w", err)
	}
	if len(out) == 0 {
		return out, nil
	}

	// Newer agent release on the channel of the node.
	latest := map[string]string{}
	rel, err := s.pool.Query(ctx, `SELECT DISTINCT ON (channel) channel, version FROM agent_releases WHERE status = 'available' ORDER BY channel, released_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("community: releases: %w", err)
	}
	for rel.Next() {
		var ch, v string
		if err := rel.Scan(&ch, &v); err != nil {
			rel.Close()
			return nil, fmt.Errorf("community: releases: %w", err)
		}
		latest[ch] = v
	}
	rel.Close()
	for i := range out {
		if v := latest[out[i].channel]; v != "" && out[i].AgentVersion != "" && compareVersions(v, out[i].AgentVersion) > 0 {
			v := v
			out[i].UpdateAvailable = &v
		}
	}

	// Volumes from ClickHouse. Without it, or for a node without any rollup
	// row, the fields stay null.
	if s.ch != nil {
		ids := make([]string, len(out))
		for i := range out {
			ids[i] = out[i].ID
		}
		vols, err := s.chOwnerVolumes(ctx, ids, s.now())
		if err != nil {
			s.log.Warn("volumes unavailable", "error", err)
		} else {
			for i := range out {
				v, ok := vols[out[i].ID]
				if !ok {
					continue
				}
				m24, m30, b24, b30 := int64(v.M24), int64(v.M30), int64(v.B24), int64(v.B30)
				st := &out[i].Stats
				st.Measurements24h, st.Measurements30d, st.TrafficBytes24h, st.TrafficBytes30d = &m24, &m30, &b24, &b30
				if v.M30 > 0 {
					sr := round4(float64(v.OK30) / float64(v.M30))
					st.SuccessRate30d = &sr
				}
				out[i].volumeAll, out[i].ok30 = v.MAll, v.OK30
				out[i].hasVolume = true
			}
		}
	}
	return out, nil
}

func (s *Service) handleMyNodes(w http.ResponseWriter, r *http.Request, u User) {
	nodes, err := s.ownNodes(r.Context(), u.ID, "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, nodes, nil)
}

func (s *Service) handleMyNode(w http.ResponseWriter, r *http.Request, u User) {
	id, ok := validUUID(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	ctx := r.Context()
	nodes, err := s.ownNodes(ctx, u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(nodes) == 0 {
		notFound(w)
		return
	}
	n := nodes[0]
	now := s.now()
	today := dayOf(now)

	// Uptime per day, 90 days, from the copied heartbeat history. The owner
	// is part of the statement.
	up := map[string]float64{}
	rows, err := s.pool.Query(ctx, `SELECT d.day::text, d.slots_up, d.slots_expected FROM node_uptime_daily d
		JOIN nodes n ON n.id = d.node_id
		WHERE d.node_id = $1::uuid AND n.owner_user_id = $2::uuid AND d.day > $3 AND d.slots_expected > 0`, id, u.ID, today.AddDate(0, 0, -90))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for rows.Next() {
		var day string
		var a, b int
		if err := rows.Scan(&day, &a, &b); err != nil {
			rows.Close()
			s.fail(w, r, err)
			return
		}
		up[day] = round4(float64(a) / float64(b))
	}
	rows.Close()
	n.History = []series{daySeries("uptime", "Uptime per day", "ratio", today.AddDate(0, 0, -89), today, up)}
	if s.ch != nil {
		from := today.AddDate(0, 0, -29)
		if days, err := s.chNodeDaily(ctx, id, from); err != nil {
			s.log.Warn("node history unavailable", "error", err)
		} else {
			n.History = append(n.History, daySeries("measurements", "Measurements per day", "count", from, today, days))
		}
	}
	s.writeJSON(w, http.StatusOK, n, nil)
}

type nodePatch struct {
	DisplayName      *string         `json:"display_name"`
	Paused           *bool           `json:"paused"`
	PublicVisibility *string         `json:"public_visibility"`
	Location         json.RawMessage `json:"location"`
}

type locationPatch struct {
	Country    string `json:"country"`
	RegionName string `json:"region_name"`
	City       string `json:"city"`
}

func (s *Service) handlePatchNode(w http.ResponseWriter, r *http.Request, u User) {
	id, ok := validUUID(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	var in nodePatch
	if !decodeBody(w, r, &in) {
		return
	}
	var errs []fieldError
	if in.DisplayName != nil {
		v, ok := cleanText(*in.DisplayName, false)
		if !ok || utf8.RuneCountInString(v) > 60 {
			errs = append(errs, fieldError{"display_name", "The name must be plain text with at most 60 characters."})
		}
		in.DisplayName = &v
	}
	if in.PublicVisibility != nil && *in.PublicVisibility != "aggregate" && *in.PublicVisibility != "hidden" {
		errs = append(errs, fieldError{"public_visibility", "Allowed values are aggregate and hidden."})
	}
	var loc *locationPatch
	clearLocation := false
	if len(in.Location) > 0 {
		if string(in.Location) == "null" {
			clearLocation = true
		} else {
			loc = &locationPatch{}
			if err := json.Unmarshal(in.Location, loc); err != nil {
				errs = append(errs, fieldError{"location", "The location must be an object with country, region_name and city."})
				loc = nil
			} else {
				loc.Country = strings.ToUpper(strings.TrimSpace(loc.Country))
				var okR, okC bool
				loc.RegionName, okR = cleanText(loc.RegionName, false)
				loc.City, okC = cleanText(loc.City, false)
				if _, known := countryByCode(loc.Country); !known {
					errs = append(errs, fieldError{"location.country", "The country must be an ISO 3166-1 alpha-2 code."})
				}
				if !okR || !okC || utf8.RuneCountInString(loc.RegionName) > 80 || utf8.RuneCountInString(loc.City) > 80 {
					errs = append(errs, fieldError{"location", "Region and city must be plain text with at most 80 characters."})
				}
			}
		}
	}
	if len(errs) > 0 {
		invalid(w, "The change is not valid.", errs...)
		return
	}
	if in.DisplayName == nil && in.Paused == nil && in.PublicVisibility == nil && loc == nil && !clearLocation {
		invalid(w, "The request does not change anything.")
		return
	}

	ctx := r.Context()
	now := s.now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	// Pausing and a corrected location change what the node should measure,
	// so the plan version moves in the same statement.
	planChange := in.Paused != nil || loc != nil || clearLocation
	var locCountry, locRegion, locCity *string
	if loc != nil {
		locCountry, locRegion, locCity = &loc.Country, &loc.RegionName, &loc.City
	}
	var changedID string
	err = tx.QueryRow(ctx, `UPDATE nodes SET
			display_name = COALESCE($3, display_name),
			paused = COALESCE($4, paused),
			paused_reason = CASE WHEN $4::boolean IS NULL THEN paused_reason WHEN $4 THEN 'Paused by the operator' ELSE '' END,
			public_visibility = COALESCE($5, public_visibility),
			country = COALESCE($6, country),
			region_name = COALESCE($7, region_name),
			region_code = CASE WHEN $6::text IS NULL THEN region_code ELSE '' END,
			city = COALESCE($8, city),
			location_override = CASE WHEN $6::text IS NOT NULL THEN true WHEN $9 THEN false ELSE location_override END,
			geo_source = CASE WHEN $6::text IS NOT NULL THEN 'operator' ELSE geo_source END,
			geo_updated_at = CASE WHEN $6::text IS NOT NULL THEN $10::timestamptz ELSE geo_updated_at END,
			plan_version = CASE WHEN $11 THEN $12 ELSE plan_version END,
			updated_at = $10
		WHERE id = $1::uuid AND owner_user_id = $2::uuid AND status NOT IN ('retired','revoked')
		RETURNING id::text`,
		id, u.ID, in.DisplayName, in.Paused, in.PublicVisibility, locCountry, locRegion, locCity, clearLocation, now,
		planChange, newID()).Scan(&changedID)
	if errors.Is(err, pgx.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	details := map[string]any{"by": "owner"}
	kind, msg := "config_change", "The operator changed the node settings."
	if in.DisplayName != nil {
		details["display_name"] = *in.DisplayName
	}
	if in.PublicVisibility != nil {
		details["public_visibility"] = *in.PublicVisibility
	}
	if in.Paused != nil {
		details["paused"] = *in.Paused
		msg = "The operator resumed the node."
		if *in.Paused {
			msg = "The operator paused the node."
		}
	}
	if loc != nil {
		kind, msg = "location_change", "The operator corrected the location."
		details["country"], details["region_name"], details["city"] = loc.Country, loc.RegionName, loc.City
		if _, err := tx.Exec(ctx, `INSERT INTO node_locations (id, node_id, observed_at, country, region_name, city, confidence, source)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, 1, 'operator')`, newID(), id, now, loc.Country, loc.RegionName, loc.City); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if clearLocation {
		kind, msg = "location_change", "The operator removed the location correction."
		details["location_override"] = false
	}
	if err := insertNodeEvent(ctx, tx, id, u.ID, kind, "info", msg, details, now); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(ctx, r, "community.node.update", "node", id, details)
	nodes, err := s.ownNodes(ctx, u.ID, id)
	if err != nil || len(nodes) == 0 {
		s.fail(w, r, fmt.Errorf("community: reload node: %w", err))
		return
	}
	s.writeJSON(w, http.StatusOK, nodes[0], nil)
}

func insertNodeEvent(ctx context.Context, tx pgx.Tx, nodeID, actorID, kind, severity, message string, details map[string]any, now time.Time) error {
	raw, _ := json.Marshal(details)
	if details == nil {
		raw = []byte("{}")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO node_events (id, node_id, at, kind, severity, message, details, actor_user_id)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, NULLIF($8,'')::uuid)`,
		newID(), nodeID, now, kind, severity, message, string(raw), actorID); err != nil {
		return fmt.Errorf("community: node event: %w", err)
	}
	return nil
}

// handleDeleteNode deletes a node as docs/privacy.md, "Deleting a node",
// describes, in one transaction: status retired, identities revoked, a
// "revoked" command queued for the agent, a new plan version, assignments
// deactivated and open jobs cancelled, the personal fields of the row
// cleared, the history rows deleted and one final node event. The row stays
// with its name, country and network, and the measurements in ClickHouse
// stay pseudonymous under the node ID unless the owner asks to erase them as
// well (?erase_measurements=true).
func (s *Service) handleDeleteNode(w http.ResponseWriter, r *http.Request, u User) {
	id, ok := validUUID(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	ctx := r.Context()
	now := s.now()
	const reason = "Retired by the operator"
	cmd, _ := json.Marshal([]map[string]string{{"id": newID(), "type": "revoked", "reason": reason}})
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	var retired string
	err = tx.QueryRow(ctx, `UPDATE nodes SET status = 'retired', status_reason = $3, status_changed_at = $4, retired_at = $4, online_since = NULL,
			plan_version = $5, pending_commands = pending_commands || $6::jsonb, updated_at = $4
		WHERE id = $1::uuid AND owner_user_id = $2::uuid AND status <> 'retired'
		RETURNING id::text`, id, u.ID, reason, now, newID(), string(cmd)).Scan(&retired)
	if errors.Is(err, pgx.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE node_identities SET revoked_at = $2, revoked_reason = $3 WHERE node_id = $1::uuid AND revoked_at IS NULL`,
		id, now, reason); err != nil {
		s.fail(w, r, err)
		return
	}
	nodeID := uuid.MustParse(id)
	if _, err := nodes.StopWork(ctx, tx, now, nodeID); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := nodes.ClearPersonal(ctx, tx, now, nodeID); err != nil {
		s.fail(w, r, err)
		return
	}
	// Claim codes go with the history: an open one would let somebody else
	// take over the retired node.
	if err := nodes.DeleteHistory(ctx, tx, nodeID); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := insertNodeEvent(ctx, tx, id, u.ID, "status_change", "warning", "The operator deleted the node.",
		map[string]any{"to": "retired", "by": "owner", "personal_data": "deleted"}, now); err != nil {
		s.fail(w, r, err)
		return
	}
	// ?erase_measurements=true also deletes the stored measurements of the
	// node: the request is recorded here, the data rights worker clears the
	// measurement store.
	erase := r.URL.Query().Get("erase_measurements") == "true"
	if erase {
		uid, err := uuid.Parse(u.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if _, _, err := datarights.QueueNodeErasure(ctx, tx, nodeID, datarights.OriginOwner,
			datarights.Actor{Type: "user", ID: &uid, Label: u.Email}, now); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	s.cache.clear()
	if s.deps.Events != nil {
		// The scheduler plans again without the node; the assignments are
		// already inactive.
		if err := s.deps.Events.Publish(ctx, bus.NodeSubject(bus.NodeEventRetired), map[string]any{"node_id": id, "at": now}); err != nil {
			s.log.Warn("retired event not published", "error", err)
		}
	}
	s.audit(ctx, r, "community.node.retire", "node", id, map[string]any{"by": "owner", "personal_data": "deleted", "erase_measurements": erase})
	w.WriteHeader(http.StatusNoContent)
}

// normalizeClaimCode makes "ab12-cd34 ef" and "AB12CD34EF" the same code:
// upper case, letters and digits only.
func normalizeClaimCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// groupClaimCode writes a normalized code in groups of four, joined by "-".
func groupClaimCode(norm string) string {
	var b strings.Builder
	for i, r := range norm {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// claimHashes returns the hashes of the spellings an issuer may have stored.
// The controller issues codes as groups of four separated by "-" and stores
// the hash of the trimmed upper-case code (nodes.HashClaimCode), so a code
// typed without separators, with spaces or in lower case is put back into
// that form. The other spellings are kept for codes issued otherwise.
func claimHashes(code string) [][]byte {
	trimmed := strings.TrimSpace(code)
	norm := normalizeClaimCode(code)
	seen := map[string]bool{}
	var out [][]byte
	for _, v := range []string{groupClaimCode(norm), norm, trimmed, strings.ToUpper(trimmed), strings.ToLower(norm)} {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, platform.HashToken(v))
	}
	return out
}

func (s *Service) handleClaim(w http.ResponseWriter, r *http.Request, u User) {
	var in struct {
		Code string `json:"code"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	// One answer for a wrong, a used and an expired code, and for a node
	// that already has an owner.
	refuse := func() {
		invalid(w, "The code is not valid or has expired.", fieldError{"code", "The code is not valid or has expired."})
	}
	norm := normalizeClaimCode(in.Code)
	if len(norm) < 6 || len(in.Code) > 128 {
		refuse()
		return
	}
	ctx := r.Context()
	now := s.now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	var nodeID string
	err = tx.QueryRow(ctx, `WITH c AS (
			SELECT nc.id, nc.node_id FROM node_claims nc JOIN nodes n ON n.id = nc.node_id
			WHERE nc.code_hash = ANY($1::bytea[]) AND nc.claimed_at IS NULL AND nc.expires_at > $2
				AND n.owner_user_id IS NULL AND n.status NOT IN ('retired','revoked')
			ORDER BY nc.created_at LIMIT 1
			FOR UPDATE OF nc, n
		), used AS (
			UPDATE node_claims SET claimed_by = $3::uuid, claimed_at = $2 FROM c WHERE node_claims.id = c.id RETURNING c.node_id
		)
		UPDATE nodes SET owner_user_id = $3::uuid, ownership = 'community', updated_at = $2
		FROM used WHERE nodes.id = used.node_id AND nodes.owner_user_id IS NULL
		RETURNING nodes.id::text`, claimHashes(in.Code), now, u.ID).Scan(&nodeID)
	if errors.Is(err, pgx.ErrNoRows) {
		refuse()
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := insertNodeEvent(ctx, tx, nodeID, u.ID, "claim", "info", "The node was attached to an operator account.", map[string]any{"by": "claim_code"}, now); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(ctx, r, "community.node.claim", "node", nodeID, nil)
	nodes, err := s.ownNodes(ctx, u.ID, nodeID)
	if err != nil || len(nodes) == 0 {
		s.fail(w, r, fmt.Errorf("community: reload node: %w", err))
		return
	}
	s.writeJSON(w, http.StatusCreated, nodes[0], nil)
}

// ---------------------------------------------------------------------------
// Pledges
// ---------------------------------------------------------------------------

type pledgeJSON struct {
	Need      needJSON  `json:"need"`
	CreatedAt time.Time `json:"created_at"`
	Status    string    `json:"status"`
}

func (s *Service) handleCreatePledge(w http.ResponseWriter, r *http.Request, u User) {
	var in struct {
		NeedID string `json:"need_id"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	needID, ok := validUUID(in.NeedID)
	if !ok {
		invalid(w, "The pledge is not valid.", fieldError{"need_id", "The need does not exist."})
		return
	}
	ctx := r.Context()
	now := s.now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM coverage_pledges WHERE user_id = $1::uuid AND status = 'open' AND need_id <> $2::uuid`, u.ID, needID).Scan(&open); err != nil {
		s.fail(w, r, err)
		return
	}
	if open >= maxOpenPledges {
		writeProblem(w, http.StatusConflict, "conflict", fmt.Sprintf("An account can hold at most %d open pledges.", maxOpenPledges))
		return
	}
	var createdAt time.Time
	err = tx.QueryRow(ctx, `INSERT INTO coverage_pledges AS p (id, user_id, need_id, status, created_at)
		SELECT $1::uuid, $2::uuid, n.id, 'open', $4 FROM coverage_needs n WHERE n.id = $3::uuid AND n.status = 'open'
		ON CONFLICT (user_id, need_id) DO UPDATE SET status = 'open',
			created_at = CASE WHEN p.status = 'open' THEN p.created_at ELSE EXCLUDED.created_at END,
			fulfilled_at = NULL, fulfilled_node_id = NULL
		RETURNING created_at`, newID(), u.ID, needID, now).Scan(&createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		invalid(w, "The pledge is not valid.", fieldError{"need_id", "The need does not exist or is closed."})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	needs, err := queryNeeds(ctx, tx, `WHERE id = $1::uuid`, needID)
	if err != nil || len(needs) != 1 {
		s.fail(w, r, fmt.Errorf("community: reload need: %w", err))
		return
	}
	counts, err := pledgeCounts(ctx, tx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	s.cache.clear()
	g, err := s.gate(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, pledgeJSON{Need: needView(needs[0], counts, map[string]bool{needID: true}, g), CreatedAt: createdAt, Status: "open"}, nil)
}

func (s *Service) handleDeletePledge(w http.ResponseWriter, r *http.Request, u User) {
	needID, ok := validUUID(r.PathValue("need_id"))
	if !ok {
		notFound(w)
		return
	}
	tag, err := s.pool.Exec(r.Context(), `UPDATE coverage_pledges SET status = 'withdrawn'
		WHERE user_id = $1::uuid AND need_id = $2::uuid AND status = 'open'`, u.ID, needID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		notFound(w)
		return
	}
	s.cache.clear()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) ownPledges(ctx context.Context, userID string, counts map[string]int, g *privacy.Gate) ([]pledgeJSON, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+needCols("n.")+`, p.created_at, p.status
		FROM coverage_pledges p JOIN coverage_needs n ON n.id = p.need_id
		WHERE p.user_id = $1::uuid ORDER BY p.created_at DESC LIMIT 100`, userID)
	if err != nil {
		return nil, fmt.Errorf("community: own pledges: %w", err)
	}
	defer rows.Close()
	out := []pledgeJSON{}
	for rows.Next() {
		var p pledgeJSON
		need, err := scanNeed(rows, &p.CreatedAt, &p.Status)
		if err != nil {
			return nil, fmt.Errorf("community: own pledges: %w", err)
		}
		p.Need = needView(need, counts, map[string]bool{need.ID: p.Status == "open"}, g)
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Dashboard
// ---------------------------------------------------------------------------

type totalsJSON struct {
	NodesTotal        int            `json:"nodes_total"`
	NodesOnline       int            `json:"nodes_online"`
	NodesPending      int            `json:"nodes_pending"`
	Countries         int            `json:"countries"`
	ASNs              int            `json:"asns"`
	NetworkTypes      map[string]int `json:"network_types"`
	IPv6Nodes         int            `json:"ipv6_nodes"`
	Measurements24h   *int64         `json:"measurements_24h"`
	Measurements30d   *int64         `json:"measurements_30d"`
	MeasurementsTotal *int64         `json:"measurements_total"`
	SuccessRate30d    *float64       `json:"success_rate_30d"`
	Uptime30d         *float64       `json:"uptime_30d"`
	TrafficBytes30d   *int64         `json:"traffic_bytes_30d"`
	NetworkShare30d   *float64       `json:"network_share_30d"`
}

type rankJSON struct {
	Overall     *int32 `json:"overall"`
	Reliability *int32 `json:"reliability"`
	Coverage    *int32 `json:"coverage"`
	Of          int    `json:"of"`
}

type asRef struct {
	ASN  int64  `json:"asn"`
	Name string `json:"name"`
}

type impactJSON struct {
	OnlyNodeInCountries []string   `json:"only_node_in_countries"`
	OnlyNodeInASNs      []asRef    `json:"only_node_in_asns"`
	NeedsClosed         []needJSON `json:"needs_closed"`
}

type dashboardJSON struct {
	Profile      *profileJSON          `json:"profile"`
	Totals       totalsJSON            `json:"totals"`
	Score        scoreJSON             `json:"score"`
	Rank         *rankJSON             `json:"rank"`
	Nodes        []nodeJSON            `json:"nodes"`
	Achievements []awardJSON           `json:"achievements"`
	Progress     []AchievementProgress `json:"progress"`
	Impact       impactJSON            `json:"impact"`
	Suggestions  []needJSON            `json:"suggestions"`
	Pledges      []pledgeJSON          `json:"pledges"`
	History      []series              `json:"history"`
	// Exposure names the groups in which the contributor is the only
	// operator: the website warns before the profile lists them.
	Exposure *exposureJSON `json:"exposure"`
}

func (s *Service) handleDashboard(w http.ResponseWriter, r *http.Request, u User) {
	d, err := s.dashboard(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, d, nil)
}

func (s *Service) dashboard(ctx context.Context, userID string) (*dashboardJSON, error) {
	now := s.now()
	st, err := s.loadSettings(ctx)
	if err != nil {
		return nil, err
	}
	d := &dashboardJSON{}
	if d.Profile, err = s.loadProfile(ctx, s.pool, userID, st, false); err != nil {
		return nil, err
	}
	if d.Exposure, err = s.exposure(ctx, userID); err != nil {
		return nil, err
	}
	if d.Nodes, err = s.ownNodes(ctx, userID, ""); err != nil {
		return nil, err
	}
	var stored *storedScore
	if d.Score, stored, err = s.loadScore(ctx, s.pool, userID); err != nil {
		return nil, err
	}
	d.Score.NodesTotal = len(d.Nodes)
	if len(d.Nodes) == 0 && stored == nil {
		reason := "No node counts toward the score yet."
		d.Score.NotEligibleReason = &reason
	}

	// Totals.
	t := &d.Totals
	t.NetworkTypes = map[string]int{}
	countries, asns := map[string]bool{}, map[int64]bool{}
	var upSum float64
	var upN int
	var m24, m30, mAll, ok30, b30 uint64
	haveVolume := false
	for i := range d.Nodes {
		n := &d.Nodes[i]
		t.NodesTotal++
		if n.Status == "online" || n.Status == "degraded" {
			t.NodesOnline++
		}
		if n.Status == "pending" || n.TrustLevel == "pending" {
			t.NodesPending++
		}
		if n.Country != nil && *n.Country != "" {
			countries[*n.Country] = true
		}
		if n.ASN != nil {
			asns[*n.ASN] = true
		}
		t.NetworkTypes[n.NetworkType]++
		if n.HasIPv6 {
			t.IPv6Nodes++
		}
		if n.Stats.Uptime30d != nil {
			upSum += n.uptimeRaw
			upN++
		}
		if n.hasVolume {
			haveVolume = true
			m24 += uint64(*n.Stats.Measurements24h)
			m30 += uint64(*n.Stats.Measurements30d)
			b30 += uint64(*n.Stats.TrafficBytes30d)
			mAll += n.volumeAll
			ok30 += n.ok30
		}
	}
	t.Countries, t.ASNs = len(countries), len(asns)
	if upN > 0 {
		v := round4(upSum / float64(upN))
		t.Uptime30d = &v
	}
	if haveVolume {
		a, b, c, e := int64(m24), int64(m30), int64(mAll), int64(b30)
		t.Measurements24h, t.Measurements30d, t.MeasurementsTotal, t.TrafficBytes30d = &a, &b, &c, &e
		if m30 > 0 {
			sr := round4(float64(ok30) / float64(m30))
			t.SuccessRate30d = &sr
		}
		if total, err := s.chNetworkTotal(ctx, now.Add(-30*24*time.Hour)); err != nil {
			s.log.Warn("network total unavailable", "error", err)
		} else if total > 0 {
			share := round4(float64(m30) / float64(total))
			t.NetworkShare30d = &share
		}
	}

	// Rank, only for contributors who are listed.
	if stored != nil && stored.Listed && stored.RankOverall != nil {
		var of int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM contributor_scores WHERE listed`).Scan(&of); err != nil {
			return nil, fmt.Errorf("community: rank: %w", err)
		}
		d.Rank = &rankJSON{Overall: stored.RankOverall, Reliability: stored.RankReliability, Coverage: stored.RankCoverage, Of: of}
	}

	// Distinctions and the way to the next grade.
	awards, err := loadAwards(ctx, s.pool, []string{userID}, false)
	if err != nil {
		return nil, err
	}
	d.Achievements = highestAwards(awards, ownerView)
	held := map[string]int{}
	for _, a := range d.Achievements {
		held[a.Key] = a.Grade
	}
	facts, err := s.operatorFacts(ctx, userID)
	if err != nil {
		return nil, err
	}
	d.Progress = Progress(facts, st, now, held)

	// Impact.
	d.Impact = impactJSON{OnlyNodeInCountries: []string{}, OnlyNodeInASNs: []asRef{}, NeedsClosed: []needJSON{}}
	cutoff := now.Add(-activeWindow)
	rows, err := s.pool.Query(ctx, `SELECT n.country::text, count(*), count(*) FILTER (WHERE n.owner_user_id = $1::uuid)
		FROM nodes n WHERE `+sqlActive("$2")+` AND n.country IS NOT NULL
			AND n.country IN (SELECT country FROM nodes WHERE owner_user_id = $1::uuid AND country IS NOT NULL)
		GROUP BY n.country ORDER BY n.country`, userID, cutoff)
	if err != nil {
		return nil, fmt.Errorf("community: impact: %w", err)
	}
	for rows.Next() {
		var c string
		var all, own int
		if err := rows.Scan(&c, &all, &own); err != nil {
			rows.Close()
			return nil, fmt.Errorf("community: impact: %w", err)
		}
		if own > 0 && own == all {
			d.Impact.OnlyNodeInCountries = append(d.Impact.OnlyNodeInCountries, strings.TrimSpace(c))
		}
	}
	rows.Close()
	rows, err = s.pool.Query(ctx, `SELECT n.asn, max(n.as_name), count(*), count(*) FILTER (WHERE n.owner_user_id = $1::uuid)
		FROM nodes n WHERE `+sqlActive("$2")+` AND n.asn IS NOT NULL
			AND n.asn IN (SELECT asn FROM nodes WHERE owner_user_id = $1::uuid AND asn IS NOT NULL)
		GROUP BY n.asn ORDER BY n.asn`, userID, cutoff)
	if err != nil {
		return nil, fmt.Errorf("community: impact: %w", err)
	}
	for rows.Next() {
		var a asRef
		var all, own int
		if err := rows.Scan(&a.ASN, &a.Name, &all, &own); err != nil {
			rows.Close()
			return nil, fmt.Errorf("community: impact: %w", err)
		}
		if own > 0 && own == all {
			d.Impact.OnlyNodeInASNs = append(d.Impact.OnlyNodeInASNs, a)
		}
	}
	rows.Close()

	counts, err := pledgeCounts(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	mine, err := myPledges(ctx, s.pool, userID)
	if err != nil {
		return nil, err
	}
	g, err := s.gate(ctx)
	if err != nil {
		return nil, err
	}
	closed, err := queryNeeds(ctx, s.pool, `WHERE status = 'closed' AND closed_by_node_id IN (SELECT id FROM nodes WHERE owner_user_id = $1::uuid)
		ORDER BY closed_at DESC LIMIT 50`, userID)
	if err != nil {
		return nil, err
	}
	d.Impact.NeedsClosed = needViews(closed, counts, mine, g)

	// Suggestions: own countries first, then near, then the top priorities.
	open, err := queryNeeds(ctx, s.pool, `WHERE status = 'open'`)
	if err != nil {
		return nil, err
	}
	own := make([]string, 0, len(countries))
	for c := range countries {
		own = append(own, c)
	}
	sort.Strings(own)
	d.Suggestions = needViews(SuggestNeeds(open, own, 8), counts, mine, g)
	if d.Pledges, err = s.ownPledges(ctx, userID, counts, g); err != nil {
		return nil, err
	}

	// History, 90 days.
	today := dayOf(now)
	from := today.AddDate(0, 0, -89)
	meas, uptime, score := map[string]float64{}, map[string]float64{}, map[string]float64{}
	rows, err = s.pool.Query(ctx, `SELECT day::text, measurements, has_measurements, uptime_ratio, score
		FROM contributor_stats_daily WHERE user_id = $1::uuid AND day >= $2`, userID, from)
	if err != nil {
		return nil, fmt.Errorf("community: history: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var day string
		var m int64
		var has bool
		var up, sc *float32
		if err := rows.Scan(&day, &m, &has, &up, &sc); err != nil {
			return nil, fmt.Errorf("community: history: %w", err)
		}
		if has {
			meas[day] = float64(m)
		}
		if up != nil {
			uptime[day] = round4(float64(*up))
		}
		if sc != nil {
			score[day] = round1(float64(*sc))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("community: history: %w", err)
	}
	d.History = []series{
		daySeries("measurements", "Measurements per day", "count", from, today, meas),
		daySeries("uptime", "Uptime per day", "ratio", from, today, uptime),
		daySeries("score", "Contribution score", "count", from, today, score),
	}
	return d, nil
}

// operatorFacts loads what the distinctions need for one operator from the
// state the last recomputation stored.
func (s *Service) operatorFacts(ctx context.Context, userID string) (OperatorFacts, error) {
	f := OperatorFacts{UserID: userID, Counted: map[string]bool{}}
	loaded, err := s.loadNodes(ctx, userID)
	if err != nil {
		return f, err
	}
	for i := range loaded {
		f.Nodes = append(f.Nodes, loaded[i].NodeFacts)
	}
	rows, err := s.pool.Query(ctx, `SELECT c.node_id::text FROM node_contributions c WHERE c.owner_user_id = $1::uuid AND c.counted`, userID)
	if err != nil {
		return f, fmt.Errorf("community: counted nodes: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return f, fmt.Errorf("community: counted nodes: %w", err)
		}
		f.Counted[id] = true
	}
	rows.Close()
	var num *int32
	err = s.pool.QueryRow(ctx, `SELECT member_number, first_node_at FROM contributor_accounts WHERE user_id = $1::uuid`, userID).Scan(&num, &f.FirstNodeAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return f, fmt.Errorf("community: account: %w", err)
	}
	if num != nil {
		v := int(*num)
		f.MemberNumber = &v
	}
	if f.Firsts, err = loadFirsts(ctx, s.pool, userID); err != nil {
		return f, err
	}
	closures, err := loadClosures(ctx, s.pool, userID)
	if err != nil {
		return f, err
	}
	f.Closures = closures[userID]
	return f, nil
}

// ---------------------------------------------------------------------------
// Export
// ---------------------------------------------------------------------------

// handleExport returns everything this package stores about the contributor,
// plus the contributor's nodes.
func (s *Service) handleExport(w http.ResponseWriter, r *http.Request, u User) {
	ctx := r.Context()
	st, err := s.loadSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := map[string]any{"exported_at": s.now(), "user_id": u.ID}
	if out["profile"], err = s.loadProfile(ctx, s.pool, u.ID, st, false); err != nil {
		s.fail(w, r, err)
		return
	}
	if out["nodes"], err = s.ownNodes(ctx, u.ID, ""); err != nil {
		s.fail(w, r, err)
		return
	}
	// Tables are exported row by row as JSON, so that a new column appears
	// in the export without a code change.
	tables := []struct{ name, sql string }{
		{"account", `SELECT to_jsonb(a) FROM contributor_accounts a WHERE a.user_id = $1::uuid`},
		{"score", `SELECT to_jsonb(s) FROM contributor_scores s WHERE s.user_id = $1::uuid`},
		{"node_addresses", `SELECT jsonb_build_object('node_id', n.id, 'name', n.name, 'ipv4', host(n.ipv4), 'ipv6', host(n.ipv6),
			'latitude', n.latitude, 'longitude', n.longitude, 'registered_at', n.registered_at, 'status', n.status)
			FROM nodes n WHERE n.owner_user_id = $1::uuid ORDER BY n.registered_at`},
		{"node_contributions", `SELECT to_jsonb(c) FROM node_contributions c WHERE c.owner_user_id = $1::uuid ORDER BY c.node_id`},
		{"node_uptime_daily", `SELECT to_jsonb(d) FROM node_uptime_daily d JOIN nodes n ON n.id = d.node_id WHERE n.owner_user_id = $1::uuid ORDER BY d.day, d.node_id`},
		{"stats_daily", `SELECT to_jsonb(d) FROM contributor_stats_daily d WHERE d.user_id = $1::uuid ORDER BY d.day`},
		{"achievements", `SELECT to_jsonb(a) - 'awarded_by' - 'revoked_by' FROM contributor_achievements a WHERE a.user_id = $1::uuid ORDER BY a.awarded_at`},
		{"firsts", `SELECT to_jsonb(f) FROM coverage_firsts f WHERE f.user_id = $1::uuid ORDER BY f.at`},
		{"pledges", `SELECT to_jsonb(p) FROM coverage_pledges p WHERE p.user_id = $1::uuid ORDER BY p.created_at`},
		{"events", `SELECT to_jsonb(e) FROM community_events e WHERE e.user_id = $1::uuid ORDER BY e.at`},
		{"released_handles", `SELECT to_jsonb(h) FROM handle_quarantine h WHERE h.user_id = $1::uuid ORDER BY h.released_at`},
	}
	for _, t := range tables {
		rows, err := s.pool.Query(ctx, t.sql, u.ID)
		if err != nil {
			s.fail(w, r, fmt.Errorf("community: export %s: %w", t.name, err))
			return
		}
		list := []json.RawMessage{}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				rows.Close()
				s.fail(w, r, fmt.Errorf("community: export %s: %w", t.name, err))
				return
			}
			list = append(list, json.RawMessage(raw))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			s.fail(w, r, fmt.Errorf("community: export %s: %w", t.name, err))
			return
		}
		out[t.name] = list
	}
	s.audit(ctx, r, "community.export", "user", u.ID, nil)
	w.Header().Set("Content-Disposition", `attachment; filename="contributor-export.json"`)
	s.writeJSON(w, http.StatusOK, out, nil)
}
